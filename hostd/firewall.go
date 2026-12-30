package hostd

// 방화벽 임시 허용(ACME HTTP-01/TLS-ALPN-01용).
//
// 설계 요점:
//   - 80/443/TCP만 건드리며 「원래 허용이 없던」 경우에만 추가하고 쓰고 나면 바로 철회한다.
//     원래 열려 있던 포트는 건드리지 않는다(changed=false, lease 없음).
//   - firewalld는 runtime 규칙(--permanent 안 씀)이라 재부팅하면 사라진다. ufw의 allow는 영속이라
//     lease를 저장해 hostd 재시작 후 남은 규칙을 먼저 철회한다.
//   - 클라우드 보안 그룹은 로컬이 아니라 바꿀 수 없다. 상태 API가 안내해 사용자가 직접 연다.
//   - hostd의 systemd 유닛은 CAP_NET_ADMIN과 AF_NETLINK가 있어야 하며 아니면 ufw/nft가 모두 실패.

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	fwLeaseTTLMax   = 30 * time.Minute
	fwLeaseTTLMin   = time.Minute
	fwLeaseStateDir = "/var/lib/pojun-hostd"
	fwLeaseFileName = "firewall-leases.json"
)

type fwLease struct {
	ID        string    `json:"id"`
	Port      int       `json:"port"`
	Proto     string    `json:"proto"`
	Backend   string    `json:"backend"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	// State가 opening이면 규칙이 이미 쓰였을 수 있으나 미확인이다. 복구 때도 똑같이 철회해야 한다.
	State string `json:"state"`
}

type firewallManager struct {
	mu      sync.Mutex
	leases  map[string]*fwLease
	path    string
	backend string // ufw | firewalld | ""
	active  bool
	// runCmd는 주입 가능(테스트용): 기본은 로컬의 ufw/firewall-cmd 실행.
	runCmd func(ctx context.Context, name string, args ...string) (string, error)
}

func newFirewallManager() *firewallManager {
	f := &firewallManager{leases: map[string]*fwLease{}}
	dir := fwLeaseStateDir
	if err := os.MkdirAll(dir, 0o700); err != nil {
		dir = "/run/pojun"
	}
	f.path = filepath.Join(dir, fwLeaseFileName)
	f.detect()
	f.recover()
	return f
}

// detect는 로컬 방화벽 백엔드와 활성 상태를 식별한다.
func (f *firewallManager) detect() {
	f.backend, f.active = "", false
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ufwInstalled := false
	if _, err := exec.LookPath("ufw"); err == nil {
		ufwInstalled = true
		if out, err := f.run(ctx, "ufw", "status"); err == nil && strings.Contains(out, "Status: active") {
			f.backend, f.active = "ufw", true
			return
		}
	}
	// ufw가 설치됐지만 비활성이면 firewalld를 계속 본다. 그러지 않으면 둘 다 설치한 장비에서
	// “활성 방화벽 없음”으로 오판해 ACME 80/443이 임시 허용되지 않는다.
	if _, err := exec.LookPath("firewall-cmd"); err == nil {
		if out, err := f.run(ctx, "firewall-cmd", "--state"); err == nil && strings.TrimSpace(out) == "running" {
			f.backend, f.active = "firewalld", true
			return
		}
	}
	if ufwInstalled {
		f.backend, f.active = "ufw", false
	}
}

func (f *firewallManager) run(ctx context.Context, name string, args ...string) (string, error) {
	c, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if f.runCmd != nil {
		return f.runCmd(c, name, args...)
	}
	cmd := exec.CommandContext(c, name, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// status는 주 서비스/프런트엔드에 돌려줄 상태다.
func (f *firewallManager) status() map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	leases := make([]map[string]any, 0, len(f.leases))
	for _, l := range f.leases {
		leases = append(leases, map[string]any{
			"id": l.ID, "port": l.Port, "proto": l.Proto,
			"backend": l.Backend, "expires_at": l.ExpiresAt,
		})
	}
	sort.Slice(leases, func(i, j int) bool { return leases[i]["port"].(int) < leases[j]["port"].(int) })
	hint := ""
	if f.backend == "" {
		hint = "ufw/firewalld가 감지되지 않음: 이 머신에 관리 가능한 방화벽이 없음, 클라우드 보안 그룹이 차단하면 직접 80/443을 허용하세요"
	} else if !f.active {
		hint = f.backend + " 미활성화: 포트가 기본적으로 도달 가능, 프로그램이 방화벽을 변경하지 않음"
	}
	return map[string]any{
		"available": f.backend != "",
		"backend":   f.backend,
		"active":    f.active,
		"leases":    leases,
		"hint":      hint,
	}
}

func validFirewallPort(port int) error {
	if port != 80 && port != 443 {
		return fmt.Errorf("80/443(ACME 챌린지 포트) 임시 허용만 가능, %d 받음", port)
	}
	return nil
}

// open은 port/tcp를 임시 허용한다. changed=false면 원래 허용이라 아무것도 바꾸지 않았다.
func (f *firewallManager) open(ctx context.Context, port int, ttl time.Duration) (string, bool, error) {
	if err := validFirewallPort(port); err != nil {
		return "", false, err
	}
	if ttl < fwLeaseTTLMin {
		ttl = fwLeaseTTLMin
	}
	if ttl > fwLeaseTTLMax {
		ttl = fwLeaseTTLMax
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.backend == "" || !f.active {
		// 시작 때 방화벽이 설치/활성화되지 않았을 수 있어 요청 전에 다시 탐지한다(방금 ufw를 켠 경우 등).
		f.detect()
	}
	if f.backend == "" || !f.active {
		// 활성 방화벽 없음: 포트는 원래 열려 있어 바꿀 필요가 없다.
		return "", false, nil
	}
	allowed, err := f.allowedLocked(ctx, port)
	if err != nil {
		return "", false, err
	}
	if allowed {
		// 같은 포트에 우리 임시 임대가 이미 있으면 갱신해, 먼저 만료되는 lease가 뒤의 ACME 챌린지가 아직 쓰는
		// 규칙을 철회하지 않게 한다. 관리자가 직접 연 규칙은 lease가 없으므로 여기서 건드리지 않는다.
		for _, l := range f.leases {
			if l.Port == port && l.Proto == "tcp" && l.State == "open" {
				l.ExpiresAt = time.Now().UTC().Add(ttl)
				_ = f.persistLocked()
				return l.ID, false, nil
			}
		}
		return "", false, nil
	}
	lease := &fwLease{
		ID:        newID(),
		Port:      port,
		Proto:     "tcp",
		Backend:   f.backend,
		CreatedAt: time.Now().UTC(),
		ExpiresAt: time.Now().UTC().Add(ttl),
		State:     "opening",
	}
	// 먼저 저장하고 규칙을 바꾼다: 죽은 뒤 재시작해야 무엇을 철회할지 안다.
	f.leases[lease.ID] = lease
	if err := f.persistLocked(); err != nil {
		delete(f.leases, lease.ID)
		return "", false, fmt.Errorf("방화벽 임대 기록 실패(규칙 미변경): %w", err)
	}
	if err := f.addLocked(ctx, port); err != nil {
		// add는 “일부만 적용”될 수 있어(v4 성공/v6 실패, 명령 타임아웃) 먼저 철회를 시도하고,
		// 안 되면 임대를 남겨 recover/TTL이 계속 처리한다.
		if rmErr := f.removeBackendLocked(ctx, lease.Backend, port); rmErr != nil {
			lease.State = "opening"
			lease.ExpiresAt = time.Now().UTC().Add(5 * time.Minute)
			_ = f.persistLocked()
			time.AfterFunc(5*time.Minute, func() { f.expire(context.Background(), lease.ID) })
		} else {
			delete(f.leases, lease.ID)
			_ = f.persistLocked()
		}
		if fwPermissionError(err) {
			return "", false, fmt.Errorf("%w(도우미에 CAP_NET_ADMIN/AF_NETLINK 없음: hostd를 재시작하세요; 그래도 안 되면 install.sh를 다시 실행해 유닛을 업데이트)", err)
		}
		return "", false, err
	}
	lease.State = "open"
	_ = f.persistLocked()
	f.logf("%d/tcp 임시 허용(%s, %s 만료) lease=%s", port, f.backend, lease.ExpiresAt.Format(time.RFC3339), lease.ID)
	time.AfterFunc(time.Until(lease.ExpiresAt), func() { f.expire(context.Background(), lease.ID) })
	return lease.ID, true, nil
}

// release는 lease 하나를 철회한다. 멱등: 없는 lease는 nil.
func (f *firewallManager) release(ctx context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	lease, ok := f.leases[id]
	if !ok {
		return nil
	}
	if lease.State == "open" || lease.State == "opening" {
		backend := lease.Backend
		if backend == "" {
			backend = f.backend
		}
		if err := f.removeBackendLocked(ctx, backend, lease.Port); err != nil {
			// 규칙 삭제에 실패하면 임대를 지우면 안 된다: ufw allow는 영속 규칙이라 기록을 잃으면
			// 영원히 열린 채 아무도 추적하지 않는다. 남겨 두고 5분 뒤 재시도.
			if lease.ExpiresAt.Before(time.Now().UTC()) || lease.ExpiresAt.Equal(time.Now().UTC()) {
				lease.ExpiresAt = time.Now().UTC().Add(5 * time.Minute)
			}
			_ = f.persistLocked()
			time.AfterFunc(5*time.Minute, func() { f.expire(context.Background(), lease.ID) })
			f.logf("%d/tcp 철회 실패(임대 유지하고 재시도): %v", lease.Port, err)
			return err
		}
	}
	delete(f.leases, id)
	_ = f.persistLocked()
	f.logf("%d/tcp 임시 허용 철회함 lease=%s", lease.Port, id)
	return nil
}

// expire는 TTL 만료를 처리한다: 임대는 같은 포트 갱신으로 연장됐을 수 있어, 옛 timer가 만료됐다고
// 바로 release하면 아직 쓰는 규칙을 앞당겨 철회한다.
func (f *firewallManager) expire(ctx context.Context, id string) {
	f.mu.Lock()
	lease, ok := f.leases[id]
	if !ok {
		f.mu.Unlock()
		return
	}
	wait := time.Until(lease.ExpiresAt)
	if wait > 0 {
		f.mu.Unlock()
		// 다시 계시할 때는 독립 ctx: 호출 측(HTTP 요청/옛 임대 갱신)의 ctx는 이미 취소됐을 수 있다.
		time.AfterFunc(wait, func() { f.expire(context.Background(), id) })
		return
	}
	f.mu.Unlock()
	_ = f.release(ctx, id)
}

// recover는 hostd 재시작을 처리한다: 저장된 lease를 모두 철회(규칙이 남아 있을 수 있음).
func (f *firewallManager) recover() {
	b, err := os.ReadFile(f.path)
	if err != nil {
		return
	}
	var saved []*fwLease
	if json.Unmarshal(b, &saved) != nil {
		return
	}
	ctx := context.Background()
	now := time.Now()
	for _, l := range saved {
		if l == nil || l.Port == 0 || l.ID == "" {
			continue
		}
		// 80/443만 처리: 임대 파일이 변조됐거나 다른 버전 것이면 임의 포트로 ufw delete /
		// firewall-cmd --remove-port를 하면 관리자의 규칙을 지울 수 있다.
		if validFirewallPort(l.Port) != nil {
			f.logf("복구: 잘못된 포트의 임대 %s 무시(port=%d)", l.ID, l.Port)
			continue
		}
		// 만료되지 않았고 규칙 기록이 확인됨: 임대를 넘겨받아 계속 유효하게 두고 만료 때 철회한다.
		// 그래야 hostd 자체 재시작(유닛 수정 등)이 진행 중인 ACME 챌린지를 끊지 않는다.
		if l.State == "open" && l.ExpiresAt.After(now) {
			f.mu.Lock()
			f.leases[l.ID] = l
			f.mu.Unlock()
			time.AfterFunc(time.Until(l.ExpiresAt), func() { f.expire(context.Background(), l.ID) })
			f.logf("복구: 만료되지 않은 %d/tcp 임시 허용 인수(%s 만료)", l.Port, l.ExpiresAt.Format(time.RFC3339))
			continue
		}
		if f.backend != "" && f.active {
			backend := l.Backend
			if backend == "" {
				backend = f.backend
			}
			if err := f.removeBackendLocked(ctx, backend, l.Port); err != nil {
				// 철회 실패: 규칙이 영원히 남지 않게 메모리에 두고 TTL 후 재시도.
				f.mu.Lock()
				l.State = "open"
				l.ExpiresAt = time.Now().UTC().Add(5 * time.Minute)
				f.leases[l.ID] = l
				f.mu.Unlock()
				f.logf("복구 시 %d/tcp 철회 실패: %v", l.Port, err)
				time.AfterFunc(5*time.Minute, func() { f.expire(context.Background(), l.ID) })
				continue
			}
			f.logf("복구: 지난번 남은 %d/tcp 임시 허용을 철회함", l.Port)
		}
	}
	f.mu.Lock()
	// 백엔드 사용 가능이 확인되고 철회할 항목이 없을 때만 기록을 지운다. 백엔드 탐지에 실패하면 파일을
	// 남겨 다음 시작 때 재시도해 “아직 열려 있을 수 있는 포트”를 영원히 잊지 않는다.
	// 백엔드가 비활성이면 파일을 지우면 안 된다: 규칙이 영속 규칙(ufw)일 수 있어 다음에 백엔드를 쓸 수
	// 있을 때 철회한다. 임대가 비었고 백엔드가 active임을 확인해야 정리한다.
	if len(f.leases) == 0 && f.backend != "" && f.active {
		_ = os.Remove(f.path)
	}
	f.mu.Unlock()
}

func (f *firewallManager) allowedLocked(ctx context.Context, port int) (bool, error) {
	switch f.backend {
	case "ufw":
		out, err := f.run(ctx, "ufw", "status")
		if err != nil {
			return false, err
		}
		return ufwAllows(out, port), nil
	case "firewalld":
		_, err := f.run(ctx, "firewall-cmd", fmt.Sprintf("--query-port=%d/tcp", port))
		if err == nil {
			return true, nil
		}
		// query 종료 코드 1 = 허용 안 됨이지 장애가 아니다.
		if strings.Contains(err.Error(), "exit status 1") {
			return false, nil
		}
		return false, err
	}
	return false, fmt.Errorf("지원되지 않는 방화벽 백엔드")
}

func (f *firewallManager) addLocked(ctx context.Context, port int) error {
	switch f.backend {
	case "ufw":
		_, err := f.run(ctx, "ufw", "allow", fmt.Sprintf("%d/tcp", port))
		return err
	case "firewalld":
		_, err := f.run(ctx, "firewall-cmd", fmt.Sprintf("--add-port=%d/tcp", port))
		return err
	}
	return fmt.Errorf("지원되지 않는 방화벽 백엔드")
}

func (f *firewallManager) removeLocked(ctx context.Context, port int) error {
	return f.removeBackendLocked(ctx, f.backend, port)
}

func (f *firewallManager) removeBackendLocked(ctx context.Context, backend string, port int) error {
	switch backend {
	case "ufw":
		_, err := f.run(ctx, "ufw", "delete", "allow", fmt.Sprintf("%d/tcp", port))
		if err != nil && strings.Contains(err.Error(), "Could not delete non-existent rule") {
			return nil
		}
		return err
	case "firewalld":
		_, err := f.run(ctx, "firewall-cmd", fmt.Sprintf("--remove-port=%d/tcp", port))
		if err != nil && strings.Contains(err.Error(), "NOT_ENABLED") {
			return nil
		}
		return err
	}
	return fmt.Errorf("지원되지 않는 방화벽 백엔드")
}

func (f *firewallManager) persistLocked() error {
	if len(f.leases) == 0 {
		_ = os.Remove(f.path)
		return nil
	}
	list := make([]*fwLease, 0, len(f.leases))
	for _, l := range f.leases {
		list = append(list, l)
	}
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp := f.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		f.logf("lease 파일 쓰기 실패: %v", err)
		return err
	}
	if err := os.Rename(tmp, f.path); err != nil {
		f.logf("lease 파일 교체 실패: %v", err)
		return err
	}
	return nil
}

func (f *firewallManager) logf(format string, args ...any) {
	log.Printf("[hostd/firewall] "+format, args...)
}

// ufwAllows는 `ufw status` 출력을 해석해 port/tcp 허용 여부를 판단한다.
// `80/tcp`, `80`, `80,443/tcp`, `8000:8100/tcp`, `80/tcp (v6)`를 지원.
func ufwAllows(status string, port int) bool {
	for _, line := range strings.Split(status, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "Status:") || strings.HasPrefix(line, "To ") || strings.HasPrefix(line, "--") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		to, action := fields[0], fields[1]
		if !strings.EqualFold(action, "ALLOW") {
			continue
		}
		// “출처 Anywhere” 허용만 열린 것으로 친다: 출처를 제한한 규칙은 Let's Encrypt를 막지 못한다.
		if len(fields) < 3 || !strings.HasPrefix(fields[2], "Anywhere") {
			continue
		}
		// 프로토콜 접미는 쉼표 목록 전체에 적용되므로(`9000,9001/udp`는 UDP 포트 두 개)
		// 먼저 떼고 쉼표로 나눠야 한다. 아니면 첫 항목이 TCP로 오판된다.
		proto := ""
		if i := strings.Index(to, "/"); i >= 0 {
			proto = to[i+1:]
			to = to[:i]
		}
		if proto != "" && proto != "tcp" {
			continue
		}
		for _, item := range strings.Split(to, ",") {
			item = strings.TrimSpace(item)
			if strings.Contains(item, ":") {
				parts := strings.SplitN(item, ":", 2)
				lo, err1 := strconv.Atoi(parts[0])
				hi, err2 := strconv.Atoi(parts[1])
				if err1 == nil && err2 == nil && port >= lo && port <= hi {
					return true
				}
				continue
			}
			if n, err := strconv.Atoi(item); err == nil && n == port {
				return true
			}
		}
	}
	return false
}

// fwPermissionError는 capability/주소 계열 제한 때문에 방화벽 명령이 실패했는지 판단한다.
func fwPermissionError(err error) bool {
	if err == nil {
		return false
	}
	m := strings.ToLower(err.Error())
	return strings.Contains(m, "operation not permitted") ||
		strings.Contains(m, "permission denied") ||
		strings.Contains(m, "address family not supported") ||
		strings.Contains(m, "eafnosupport")
}
