package singbox

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/JaewonB37/Artex-Strike/proxyprobe"
)

const (
	singboxReleaseAPI = "https://api.github.com/repos/SagerNet/sing-box/releases/latest"
	installAPITimeout = 30 * time.Second
)

// DefaultMirrors는 GitHub 자산 가속 미러 접두 목록(기본은 빈 슬라이스 = GitHub 직접 접속).
var DefaultMirrors = []string{}

func ParseMirrors(raw string) []string {
	var out []string
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == '\n' || r == '\r' || r == '\t' || r == ' '
	}) {
		p := strings.TrimSpace(part)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func applyMirrorPrefix(prefix, assetURL string) string {
	p := strings.TrimSpace(prefix)
	if p == "" {
		return assetURL
	}
	if strings.Contains(p, "{url}") {
		return strings.ReplaceAll(p, "{url}", assetURL)
	}
	if !strings.HasSuffix(p, "/") {
		p += "/"
	}
	return p + assetURL
}

func installClient(proxyURL string) (*http.Client, error) {
	return proxyprobe.ClientFor(strings.TrimSpace(proxyURL), 0)
}

func (m *Manager) ensureWritable() error {
	if err := os.MkdirAll(m.dir, 0o755); err != nil {
		return fmt.Errorf("sing-box 디렉터리 생성 실패(%s): %w", m.dir, err)
	}
	probe, err := os.CreateTemp(m.dir, ".install-probe-*")
	if err != nil {
		return fmt.Errorf("sing-box 디렉터리에 쓸 수 없음(%s): %w", m.dir, err)
	}
	name := probe.Name()
	_ = probe.Close()
	_ = os.Remove(name)
	return nil
}

func (m *Manager) Install(ctx context.Context, proxyURL string, mirrors []string) (InstallResult, error) {
	if err := m.ensureWritable(); err != nil {
		return InstallResult{}, err
	}
	client, err := installClient(proxyURL)
	if err != nil {
		return InstallResult{}, err
	}
	apiCtx, cancel := context.WithTimeout(ctx, installAPITimeout)
	defer cancel()
	raw, err := downloadText(apiCtx, client, singboxReleaseAPI)
	if err != nil {
		return InstallResult{}, fmt.Errorf("sing-box 최신 릴리스 조회 실패: %w", err)
	}
	var rel struct {
		TagName string         `json:"tag_name"`
		Assets  []releaseAsset `json:"assets"`
	}
	if err := json.Unmarshal(raw, &rel); err != nil {
		return InstallResult{}, fmt.Errorf("sing-box 릴리스 JSON 파싱 실패: %w", err)
	}
	asset, err := pickAsset(rel.Assets, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return InstallResult{}, err
	}
	wantSHA := ""
	if strings.HasPrefix(asset.Digest, "sha256:") {
		wantSHA = strings.TrimPrefix(asset.Digest, "sha256:")
	}

	candidates := []string{asset.URL}
	if wantSHA != "" {
		for _, p := range mirrors {
			candidates = append(candidates, applyMirrorPrefix(p, asset.URL))
		}
	}
	var lastErr error
	for _, u := range candidates {
		res, ierr := m.InstallFromURL(ctx, u, wantSHA, proxyURL)
		if ierr == nil {
			res.Version = rel.TagName
			return res, nil
		}
		lastErr = ierr
	}
	return InstallResult{}, lastErr
}

// InstallFromURL은 sha256을 반드시 요구한다. 검증 없이 받은 바이너리는 설치 직후 버전 확인에서 실행된다.
// sha256은 받은 패키지(공식 릴리스가 공개하는 값) 또는 압축을 푼 실행 파일의 값 중 하나와 맞으면 된다.
func (m *Manager) InstallFromURL(ctx context.Context, rawURL, wantSHA, proxyURL string) (InstallResult, error) {
	wantSHA = strings.TrimSpace(wantSHA)
	if wantSHA == "" {
		return InstallResult{}, errors.New("원격 설치에는 sha256(64자리 16진수)이 필요합니다. 오프라인이면 「서버 파일에서 설치」를 사용하세요")
	}
	if err := m.ensureWritable(); err != nil {
		return InstallResult{}, err
	}
	client, err := installClient(proxyURL)
	if err != nil {
		return InstallResult{}, err
	}
	rawURL = strings.TrimSpace(rawURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return InstallResult{}, err
	}
	req.Header.Set("User-Agent", "artex-strike-singbox-installer/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return InstallResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return InstallResult{}, fmt.Errorf("다운로드 실패: HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, downloadLimit))
	if err != nil {
		return InstallResult{}, err
	}
	sum := sha256.Sum256(data)
	if strings.EqualFold(wantSHA, hex.EncodeToString(sum[:])) {
		wantSHA = "" // 패키지 전체가 검증됨
	}
	payload, err := payloadFromArchive(urlBaseName(rawURL), data)
	if err != nil {
		return InstallResult{}, err
	}
	return m.saveInstalledBinary(payload, "", rawURL, wantSHA, true)
}

func (m *Manager) InstallFromFile(localPath string) (InstallResult, error) {
	if err := m.ensureWritable(); err != nil {
		return InstallResult{}, err
	}
	p := strings.TrimSpace(localPath)
	data, err := os.ReadFile(p)
	if err != nil {
		return InstallResult{}, fmt.Errorf("로컬 파일 읽기 실패: %w", err)
	}
	payload, err := payloadFromArchive(filepath.Base(p), data)
	if err != nil {
		return InstallResult{}, err
	}
	return m.saveInstalledBinary(payload, "", "file://"+p, "", false)
}

func (m *Manager) saveInstalledBinary(payload []byte, version, source, wantSHA string, checksumVerified bool) (InstallResult, error) {
	if len(payload) == 0 {
		return InstallResult{}, errors.New("설치 패키지 압축 해제 후 비어 있음")
	}
	sum := sha256.Sum256(payload)
	sha := hex.EncodeToString(sum[:])
	if wantSHA != "" && !strings.EqualFold(wantSHA, sha) {
		return InstallResult{}, fmt.Errorf("SHA-256 검증 실패: 기대 %s, 실제 %s", strings.ToLower(wantSHA), sha)
	}
	exe := "sing-box"
	if runtime.GOOS == "windows" {
		exe = "sing-box.exe"
	}
	bin := filepath.Join(m.dir, exe)
	tmp := bin + ".new"
	if err := os.WriteFile(tmp, payload, 0o755); err != nil {
		return InstallResult{}, fmt.Errorf("sing-box 쓰기 실패: %w", err)
	}
	if err := os.Rename(tmp, bin); err != nil {
		_ = os.Remove(tmp)
		return InstallResult{}, fmt.Errorf("sing-box 교체 실패: %w", err)
	}
	_ = os.Chmod(bin, 0o755)
	if version == "" {
		version = detectVersion(bin)
	}
	m.mu.Lock()
	m.binary = bin
	m.version = version
	m.lastErr = ""
	m.mu.Unlock()
	return InstallResult{
		Path:             bin,
		Version:          version,
		SHA256:           sha,
		SourceURL:        source,
		ChecksumVerified: checksumVerified,
	}, nil
}

func pickAsset(assets []releaseAsset, goos, goarch string) (releaseAsset, error) {
	suffix := fmt.Sprintf("-%s-%s.tar.gz", goos, goarch)
	if goos == "windows" {
		suffix = fmt.Sprintf("-%s-%s.zip", goos, goarch)
	}
	for _, a := range assets {
		low := strings.ToLower(a.Name)
		if strings.HasPrefix(low, "sing-box-") && strings.HasSuffix(low, suffix) {
			return a, nil
		}
	}
	return releaseAsset{}, fmt.Errorf("현재 플랫폼(%s/%s)에 맞는 sing-box 릴리스 자산을 찾지 못했습니다", goos, goarch)
}

func urlBaseName(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.Path != "" {
		return filepath.Base(u.Path)
	}
	return filepath.Base(raw)
}

func payloadFromArchive(name string, data []byte) ([]byte, error) {
	lower := strings.ToLower(name)
	switch {
	case strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz"):
		return untarGzBinary(data)
	case strings.HasSuffix(lower, ".zip"):
		return unzipBinary(data)
	case strings.HasSuffix(lower, ".gz"):
		return gunzip(data)
	default:
		return data, nil
	}
}

func untarGzBinary(data []byte) ([]byte, error) {
	gr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer gr.Close()
	tr := tar.NewReader(gr)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		base := strings.ToLower(filepath.Base(hdr.Name))
		if base == "sing-box" || base == "sing-box.exe" {
			return io.ReadAll(io.LimitReader(tr, downloadLimit))
		}
	}
	return nil, errors.New("tar.gz 내부에서 sing-box 실행 파일을 찾지 못했습니다")
}

func unzipBinary(data []byte) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	for _, f := range zr.File {
		base := strings.ToLower(filepath.Base(f.Name))
		if base == "sing-box" || base == "sing-box.exe" {
			rc, err := f.Open()
			if err != nil {
				return nil, err
			}
			defer rc.Close()
			return io.ReadAll(io.LimitReader(rc, downloadLimit))
		}
	}
	return nil, errors.New("zip 내부에서 sing-box 실행 파일을 찾지 못했습니다")
}

func gunzip(data []byte) ([]byte, error) {
	gr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer gr.Close()
	return io.ReadAll(io.LimitReader(gr, downloadLimit))
}
