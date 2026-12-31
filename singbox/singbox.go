// Package singbox는 로컬 sing-box 프록시 코어를 관리한다.
//
// 유료 VPN 구독이나 vmess/vless/trojan/ss/hysteria2/tuic/wireguard 노드를
// 로컬 mixed(HTTP+SOCKS5) 포트로 열어 Artex Strike 프록시 풀의 일반 HTTP 상위로 붙인다.
// sing-box JSON 설정을 그대로 받거나, Clash YAML 구독을 자동 변환해 실행한다.
package singbox

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultStartTimeout = 20 * time.Second
	downloadLimit       = 200 << 20 // 200MB
	MaxDelayNodes       = 300
	DelayConcurrency    = 16
	defaultDelayTarget  = "https://www.gstatic.com/generate_204"
	defaultDelayTimeout = 5 * time.Second
)

type Status struct {
	Running        bool     `json:"running"`
	Installed      bool     `json:"installed"`
	Port           int      `json:"port"`
	PID            int      `json:"pid"`
	Binary         string   `json:"binary"`
	ConfigPath     string   `json:"config_path"`
	LogPath        string   `json:"log_path"`
	StartedAt      string   `json:"started_at,omitempty"`
	Version        string   `json:"version,omitempty"`
	LastError      string   `json:"last_error,omitempty"`
	Outbound       string   `json:"outbound,omitempty"`
	Mode           string   `json:"mode,omitempty"`
	Nodes          []string `json:"nodes,omitempty"`
	ControllerPort int      `json:"controller_port,omitempty"`
}

type InstallResult struct {
	Path             string `json:"path"`
	Version          string `json:"version"`
	SHA256           string `json:"sha256"`
	SourceURL        string `json:"source_url"`
	ChecksumVerified bool   `json:"checksum_verified"`
}

type StartOptions struct {
	Preferred string   `json:"preferred,omitempty"`
	Mode      string   `json:"mode,omitempty"`
	Nodes     []string `json:"nodes,omitempty"`
}

type DelayResult struct {
	Name    string `json:"name"`
	DelayMS int    `json:"delay_ms"`
	OK      bool   `json:"ok"`
	Error   string `json:"error,omitempty"`
}

type releaseAsset struct {
	Name   string `json:"name"`
	URL    string `json:"browser_download_url"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
}

type Manager struct {
	mu         sync.Mutex
	startMu    sync.Mutex
	dir        string
	binary     string
	port       int
	configPath string
	logPath    string
	startedAt  time.Time
	version    string
	lastErr    string
	cmd        *exec.Cmd
	done       chan struct{} // cmd가 종료되면 닫힌다
	ctrlAddr   string
	ctrlSecret string
	outbound   string
	mode       string
	nodes      []string
}

func New(dataDir string) *Manager {
	dir := filepath.Join(dataDir, "singbox")
	return &Manager{
		dir:        dir,
		configPath: filepath.Join(dir, "config.json"),
		logPath:    filepath.Join(dir, "singbox.log"),
	}
}

func (m *Manager) Dir() string { return m.dir }

func NormalizeDelayTimeout(d time.Duration) time.Duration {
	if d <= 0 {
		return defaultDelayTimeout
	}
	if d < time.Second {
		return time.Second
	}
	if d > 30*time.Second {
		return 30 * time.Second
	}
	return d
}

// FindBinary는 「명시 설정 → 환경 변수 → data/singbox → data/tools → PATH」 순서로 sing-box를 찾는다.
func (m *Manager) FindBinary(configured string) (string, error) {
	exe := "sing-box"
	if runtime.GOOS == "windows" {
		exe = "sing-box.exe"
	}
	var candidates []string
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p != "" {
			candidates = append(candidates, p)
		}
	}
	add(configured)
	add(os.Getenv("ARTEX_SINGBOX_BIN"))
	add(filepath.Join(m.dir, exe))
	add(filepath.Join(filepath.Dir(m.dir), "tools", exe))
	if found, err := exec.LookPath(exe); err == nil {
		add(found)
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c, nil
		}
	}
	return "", errors.New("sing-box 바이너리를 찾을 수 없습니다. 먼저 「sing-box 설치」를 실행하거나 경로를 지정하세요")
}

func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()

	bin := m.binary
	installed := false
	if bin != "" {
		if info, err := os.Stat(bin); err == nil && !info.IsDir() {
			installed = true
		}
	}
	if !installed {
		if found, err := m.FindBinary(""); err == nil {
			bin = found
			installed = true
		}
	}

	running := m.cmd != nil && m.cmd.Process != nil // 종료되면 Wait 고루틴이 cmd를 비운다
	pid := 0
	if running {
		pid = m.cmd.Process.Pid
	}
	ctrlPort := 0
	if m.ctrlAddr != "" {
		if _, ps, err := net.SplitHostPort(m.ctrlAddr); err == nil {
			ctrlPort, _ = strconv.Atoi(ps)
		}
	}
	st := Status{
		Running:        running,
		Installed:      installed,
		Port:           m.port,
		PID:            pid,
		Binary:         bin,
		ConfigPath:     m.configPath,
		LogPath:        m.logPath,
		Version:        m.version,
		LastError:      m.lastErr,
		Outbound:       m.outbound,
		Mode:           m.mode,
		Nodes:          append([]string(nil), m.nodes...),
		ControllerPort: ctrlPort,
	}
	if !m.startedAt.IsZero() && running {
		st.StartedAt = m.startedAt.UTC().Format(time.RFC3339)
	}
	return st
}

func (m *Manager) Start(ctx context.Context, rawConfig, configuredBin string, preferredPort int, opts StartOptions) (Status, error) {
	m.startMu.Lock()
	defer m.startMu.Unlock()

	bin, err := m.FindBinary(configuredBin)
	if err != nil {
		m.setErr(err)
		return m.Status(), err
	}
	if err := m.Stop(); err != nil {
		return m.Status(), err
	}
	if err := os.MkdirAll(m.dir, 0o755); err != nil {
		m.setErr(err)
		return m.Status(), err
	}

	port := preferredPort
	if port > 0 && port <= 65535 && !portFree(port) {
		err := fmt.Errorf("포트 %d이(가) 이미 사용 중입니다", port)
		m.setErr(err)
		return m.Status(), err
	}
	if port <= 0 || port > 65535 {
		port, err = freePort()
		if err != nil {
			m.setErr(err)
			return m.Status(), err
		}
	}
	ctrlPort, err := freePort()
	if err != nil {
		m.setErr(err)
		return m.Status(), err
	}
	ctrlAddr := fmt.Sprintf("127.0.0.1:%d", ctrlPort)
	ctrlSecret := randomSecret(16)

	cfgBytes, outbound, mode, nodes, err := prepareSingBoxConfig(rawConfig, port, ctrlAddr, ctrlSecret, opts)
	if err != nil {
		m.setErr(err)
		return m.Status(), err
	}
	if err := os.WriteFile(m.configPath, cfgBytes, 0o600); err != nil {
		m.setErr(err)
		return m.Status(), fmt.Errorf("sing-box 설정 저장 실패: %w", err)
	}
	return m.startProcess(ctx, bin, port, ctrlAddr, ctrlSecret, outbound, mode, nodes)
}

// RestartFromConfig는 죽은 코어를 마지막 설정으로 다시 띄운다. 살아 있으면 건드리지 않는다.
func (m *Manager) RestartFromConfig(ctx context.Context, preferredPort int) (Status, error) {
	if st := m.Status(); st.Running {
		return st, nil
	}
	raw, err := os.ReadFile(m.configPath)
	if err != nil {
		return m.Status(), fmt.Errorf("기존 sing-box 설정 읽기 실패: %w", err)
	}
	m.mu.Lock()
	bin := m.binary // 사용자가 지정한 경로로 띄웠을 수 있다
	m.mu.Unlock()
	return m.Start(ctx, string(raw), bin, preferredPort, StartOptions{})
}

func (m *Manager) startProcess(ctx context.Context, bin string, port int, ctrlAddr, ctrlSecret, outbound, mode string, nodes []string) (Status, error) {
	logFile, err := os.OpenFile(m.logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		m.setErr(err)
		return m.Status(), err
	}
	cmd := exec.Command(bin, "run", "-c", m.configPath)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		m.setErr(err)
		return m.Status(), fmt.Errorf("sing-box 실행 실패: %w", err)
	}

	ver := detectVersion(bin)
	done := make(chan struct{})
	m.mu.Lock()
	m.binary = bin
	m.port = port
	m.cmd = cmd
	m.done = done
	m.startedAt = time.Now()
	m.version = ver
	m.lastErr = ""
	m.ctrlAddr = ctrlAddr
	m.ctrlSecret = ctrlSecret
	m.outbound = outbound
	m.mode = mode
	m.nodes = nodes
	m.mu.Unlock()

	go func() {
		waitErr := cmd.Wait()
		_ = logFile.Close()
		m.mu.Lock()
		if m.cmd == cmd {
			m.cmd = nil
			m.port = 0
			m.ctrlAddr = ""
			m.ctrlSecret = ""
			if waitErr != nil && m.lastErr == "" {
				m.lastErr = waitErr.Error()
			}
		}
		m.mu.Unlock()
		close(done)
	}()

	addr := fmt.Sprintf("127.0.0.1:%d", port)
	if err := waitPortOpen(ctx, addr, defaultStartTimeout, done); err != nil {
		_ = m.Stop()
		err = fmt.Errorf("sing-box가 포트 %s에서 시작되지 않음: %w; 로그 끝부분: %s", addr, err, logTail(m.logPath, 2048))
		m.setErr(err)
		return m.Status(), err
	}
	return m.Status(), nil
}

func (m *Manager) Stop() error {
	m.mu.Lock()
	cmd, done := m.cmd, m.done
	m.cmd = nil
	m.port = 0
	m.ctrlAddr = ""
	m.ctrlSecret = ""
	m.mu.Unlock()

	if cmd == nil || cmd.Process == nil {
		return nil
	}
	_ = cmd.Process.Kill()
	// 끝날 때까지 기다려야 같은 포트로 바로 다시 시작할 수 있다.
	select {
	case <-done:
		return nil
	case <-time.After(5 * time.Second):
		return errors.New("sing-box 프로세스가 종료되지 않습니다")
	}
}

func portFree(port int) bool {
	l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return false
	}
	_ = l.Close()
	return true
}

func logTail(path string, n int) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	if len(b) > n {
		b = b[len(b)-n:]
	}
	return strings.TrimSpace(strings.ToValidUTF8(string(b), ""))
}

func (m *Manager) setErr(err error) {
	m.mu.Lock()
	if err != nil {
		m.lastErr = err.Error()
	} else {
		m.lastErr = ""
	}
	m.mu.Unlock()
}

// Delay는 sing-box 내장 experimental.clash_api의 /proxies/{name}/delay 엔드포인트로 노드 지연을 측정한다.
func (m *Manager) Delay(ctx context.Context, names []string, target string, timeout time.Duration) ([]DelayResult, error) {
	m.mu.Lock()
	ctrlAddr := m.ctrlAddr
	ctrlSecret := m.ctrlSecret
	allNodes := append([]string(nil), m.nodes...)
	m.mu.Unlock()

	if ctrlAddr == "" {
		return nil, errors.New("sing-box가 실행 중이 아닙니다")
	}
	if len(names) == 0 {
		names = allNodes
	}
	if len(names) > MaxDelayNodes {
		names = names[:MaxDelayNodes]
	}
	if strings.TrimSpace(target) == "" {
		target = defaultDelayTarget
	}
	timeout = NormalizeDelayTimeout(timeout)

	results := make([]DelayResult, len(names))
	sem := make(chan struct{}, DelayConcurrency)
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Add(1)
		go func(idx int, node string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[idx] = probeNodeDelay(ctx, ctrlAddr, ctrlSecret, node, target, timeout)
		}(i, name)
	}
	wg.Wait()
	return results, nil
}

func probeNodeDelay(ctx context.Context, ctrlAddr, secret, name, target string, timeout time.Duration) DelayResult {
	res := DelayResult{Name: name}
	params := url.Values{}
	params.Set("url", target)
	params.Set("timeout", strconv.Itoa(int(timeout/time.Millisecond)))
	endpoint := fmt.Sprintf("http://%s/proxies/%s/delay?%s", ctrlAddr, url.PathEscape(name), params.Encode())
	client := &http.Client{Timeout: timeout + 3*time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	resp, err := client.Do(req)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		res.Error = strings.TrimSpace(string(body))
		if res.Error == "" {
			res.Error = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return res
	}
	var payload struct {
		Delay int `json:"delay"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		res.Error = err.Error()
		return res
	}
	res.DelayMS = payload.Delay
	res.OK = payload.Delay > 0
	return res
}

func detectVersion(bin string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "version").Output()
	if err != nil {
		return ""
	}
	first := strings.TrimSpace(strings.Split(string(out), "\n")[0])
	return first
}

func waitPortOpen(ctx context.Context, addr string, timeout time.Duration, exited <-chan struct{}) error {
	deadline := time.Now().Add(timeout)
	for {
		c, err := net.DialTimeout("tcp", addr, 500*time.Millisecond)
		if err == nil {
			_ = c.Close()
			return nil
		}
		if time.Now().After(deadline) {
			return err
		}
		select {
		case <-exited:
			return errors.New("시작 직후 종료됨")
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

func randomSecret(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func downloadText(ctx context.Context, client *http.Client, rawURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "artex-strike-singbox-installer/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 4<<20))
}

func compactJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
