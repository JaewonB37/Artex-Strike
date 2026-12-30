package db

import (
	"fmt"
	"strings"
	"testing"
)

// TestStripHostPort covers the ip:port / [ipv6]:port stripping used by the
// ip/cidr scope path so a target like "10.0.188.136:3000" no longer 404s.
func TestStripHostPort(t *testing.T) {
	cases := []struct{ in, want string }{
		{"10.0.188.136:3000", "10.0.188.136"},       // the reported IP case
		{"10.0.188.136", "10.0.188.136"},            // bare IPv4 unchanged
		{"[2001:db8::1]:8080", "2001:db8::1"},       // bracketed IPv6 + port
		{"2001:db8::1", "2001:db8::1"},              // bare IPv6 unchanged (has colons)
		{" 1.2.3.4:80 ", "1.2.3.4"},                 // trims surrounding space
		{"example.com:443", "example.com"},          // domain + port → bare host
		{"api.example.com:8080", "api.example.com"}, // subdomain + port
		{"example.com", "example.com"},              // bare domain unchanged
	}
	for _, c := range cases {
		if got := stripHostPort(c.in); got != c.want {
			t.Errorf("stripHostPort(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// v0.4.40 회사 자동 귀속: 분포 통계 + company scope 쓰기 + 자산 스냅샷.
func TestScopeCompanyAttribution(t *testing.T) {
	d, as, cs := testSetup(t)
	defer d.Close()
	tk, err := d.CreateTask("自动归属测试", "目标", nil, 0, 0)
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	t.Cleanup(func() { _, _ = d.DeleteTaskCascade(tk.ID, true, true) })

	// 회사를 만들고 자산을 걸기
	comp, _, err := cs.UpsertCompany("归属测试公司", "")
	if err != nil {
		t.Fatalf("create company: %v", err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM companies WHERE id=$1`, comp) })
	for i := 0; i < 3; i++ {
		dom := fmt.Sprintf("attr-%d.example.com", i)
		if _, err := as.UpsertSubdomain(UpsertSubdomainReq{TaskID: tk.ID, Domain: dom}); err != nil {
			t.Fatalf("upsert sub: %v", err)
		}
		if _, err := d.Exec(`UPDATE assets SET company_id=$1 WHERE domain=$2`, comp, dom); err != nil {
			t.Fatalf("attach company: %v", err)
		}
	}
	// subdomain scope를 추가해 범위 안 자산을 회사에 귀속 가능하게
	if _, err := d.Exec(`INSERT INTO task_scope(task_id, kind, domain, source, reason)
VALUES ($1, 'root_domain', 'example.com', 'auto', '测试用') ON CONFLICT DO NOTHING`, tk.ID); err != nil {
		t.Fatalf("add scope: %v", err)
	}

	dist, total, err := d.ScopeCompanyDistribution(tk.ID)
	if err != nil || total < 3 {
		t.Fatalf("dist=%v total=%d err=%v", dist, total, err)
	}
	// 느슨한 단언: 회사 자산 3개 이상(범용 해석/IP류 미귀속 자산의 잡음은 허용).
	if dist[comp] < 3 {
		t.Fatalf("归属公司资产不足: dist=%v total=%d", dist, total)
	}
	if has, _ := d.HasCompanyScope(tk.ID); has {
		t.Fatal("初始不应有 company scope")
	}
	if n, _ := d.CompanyScopeAssetCount(comp); n < 3 {
		t.Fatalf("company assets=%d want>=3", n)
	}
	if err := d.AddCompanyScopeAuto(tk.ID, comp, "测试自动归属"); err != nil {
		t.Fatalf("add auto scope: %v", err)
	}
	if has, _ := d.HasCompanyScope(tk.ID); !has {
		t.Fatal("auto scope 未写入")
	}
	// 스냅샷: 회사 자산이 작업에 들어가야 함
	var linked int
	if err := d.QueryRow(`SELECT count(*) FROM task_asset_links WHERE task_id=$1 AND source='auto'`, tk.ID).Scan(&linked); err != nil || linked < 3 {
		t.Fatalf("task_asset_links=%d err=%v", linked, err)
	}
}

// 자동 범위 편입은 기준선 귀속(같은 루트 도메인 / 기준 대역 안)이어야 하며 공용 기반 시설은 절대 자동 확장 안 함.
func TestAutoScopeAttribution(t *testing.T) {
	d, as, _ := testSetup(t)
	t.Cleanup(func() { _ = d.Close() })
	tk, err := d.CreateTask("归属校验", "目标 example.com", nil, 0, 0)
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	t.Cleanup(func() { _, _ = d.DeleteTaskCascade(tk.ID, true, true) })

	// 기준선: 루트 도메인 example.com + 대역 10.0.0.0/24(source=manual)
	if _, err := d.Exec(`INSERT INTO task_scope(task_id, kind, domain, source) VALUES ($1,'root_domain','example.com','manual')`, tk.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO task_scope(task_id, kind, net, source) VALUES ($1,'cidr','10.0.0.0/24','manual')`, tk.ID); err != nil {
		t.Fatal(err)
	}
	count := func() int {
		var n int
		_ = d.QueryRow(`SELECT count(*) FROM task_scope WHERE task_id=$1 AND source='auto'`, tk.ID).Scan(&n)
		return n
	}
	cases := []struct {
		name      string
		assetType string
		domain    string
		ip        string
		want      bool
	}{
		{"same root", "subdomain", "api.example.com", "", true},
		{"other domain", "subdomain", "evil.org", "", false},
		{"infra minio", "subdomain", "play.min.io", "", false},
		{"infra github", "service", "api.github.com", "", false},
		{"ip in baseline", "ip", "", "10.0.0.5", true},
		{"ip outside", "ip", "", "8.8.8.8", false},
	}
	for i, c := range cases {
		before := count()
		if err := as.AddAutoScope(tk.ID, c.assetType, c.domain, "", c.ip); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		got := count() > before
		if got != c.want {
			t.Fatalf("%s: allowed=%v want %v (case %d)", c.name, got, c.want, i)
		}
	}

	// S0: 기준선(운영자 승인 범위)이 없으면 더는 범위를 자동 편입하지 않음.
	tk2, err := d.CreateTask("无基线", "目标", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.DeleteTaskCascade(tk2.ID, true, true) })
	if err := as.AddAutoScope(tk2.ID, "subdomain", "whatever.example.net", "", ""); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = d.QueryRow(`SELECT count(*) FROM task_scope WHERE task_id=$1 AND source='auto'`, tk2.ID).Scan(&n)
	if n != 0 {
		t.Fatalf("empty baseline must not auto-expand scope, got %d", n)
	}
}

// 기존 범위 이탈 감사: 규칙만 재생하고 데이터는 안 지움. 나쁜 행은 사유를 표시해야 함.
func TestAuditAutoScopeReportsLegacyRows(t *testing.T) {
	d, as, _ := testSetup(t)
	t.Cleanup(func() { _ = d.Close() })
	tk, err := d.CreateTask("审计任务", "目标", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.DeleteTaskCascade(tk.ID, true, true) })
	if _, err := d.Exec(`INSERT INTO task_scope(task_id, kind, domain, source) VALUES ($1,'root_domain','example.com','manual')`, tk.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO task_scope(task_id, kind, net, source) VALUES ($1,'cidr','10.0.0.0/24','manual')`, tk.ID); err != nil {
		t.Fatal(err)
	}
	// v0.9.14 이전 자동 확장된 이탈 행 모사(새 코드는 더 안 쓰지만 기존에 있음).
	legacy := []struct {
		kind, domain, net, reason string
	}{
		{"subdomain", "api.example.com", "", "ok"},
		{"subdomain", "evil.org", "", "outside-baseline"},
		{"subdomain", "play.min.io", "", "infra-blacklist"},
		{"ip", "", "8.8.8.8", "outside-baseline"},
	}
	for _, l := range legacy {
		if _, err := d.Exec(`INSERT INTO task_scope(task_id, kind, domain, net, source) VALUES ($1,$2,NULLIF($3,''),NULLIF($4,'')::inet,'auto')`,
			tk.ID, l.kind, l.domain, l.net); err != nil {
			t.Fatalf("insert %s %s: %v", l.kind, l.domain+l.net, err)
		}
	}
	// 기준선 없는 옛 작업: 감사는 호환 의미대로 통과.
	tk2, err := d.CreateTask("无基线", "目标", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.DeleteTaskCascade(tk2.ID, true, true) })
	if _, err := d.Exec(`INSERT INTO task_scope(task_id, kind, domain, source) VALUES ($1,'subdomain','whatever.example.net','auto')`, tk2.ID); err != nil {
		t.Fatal(err)
	}

	items, err := as.AuditAutoScope()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]AutoScopeAudit{}
	for _, it := range items {
		if it.TaskID != tk.ID {
			continue
		}
		key := it.Domain
		if key == "" {
			key = strings.TrimSuffix(it.Net, "/32")
		}
		got[key] = it
	}
	for _, l := range legacy {
		key := l.domain
		if key == "" {
			key = l.net
		}
		it, ok := got[key]
		if !ok {
			t.Fatalf("审计缺少 %s", key)
		}
		if it.Reason != l.reason {
			t.Fatalf("%s reason=%s want %s", key, it.Reason, l.reason)
		}
		if l.reason == "ok" && !it.Allowed {
			t.Fatalf("%s 应保留", key)
		}
		if l.reason != "ok" && it.Allowed {
			t.Fatalf("%s 不应保留", key)
		}
	}
}

func TestScopeAllowsHost(t *testing.T) {
	d, as, _ := testSetup(t)
	t.Cleanup(func() { _ = d.Close() })
	tk, err := d.CreateTask("scope host 匹配", "目标", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.DeleteTaskCascade(tk.ID, true, true) })

	// 빈 작업: hasScope=false, 이탈 경고 안 냄.
	if allowed, has, err := as.ScopeAllowsHost(tk.ID, "anything.example.net"); err != nil || !allowed || has {
		t.Fatalf("empty scope: allowed=%v has=%v err=%v", allowed, has, err)
	}
	for _, stmt := range []string{
		`INSERT INTO task_scope(task_id, kind, domain, source, reason) VALUES ($1,'root_domain','example.com','manual','t')`,
		`INSERT INTO task_scope(task_id, kind, net, source, reason) VALUES ($1,'cidr','10.0.0.0/8','manual','t')`,
		`INSERT INTO task_scope(task_id, kind, value, source, reason) VALUES ($1,'ip','192.0.2.5','manual','t')`,
		`INSERT INTO task_scope(task_id, kind, net, source, reason) VALUES ($1,'ip','198.51.100.7','manual','t')`,
	} {
		if _, err := d.Exec(stmt, tk.ID); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		host string
		want bool
	}{
		{"api.example.com", true},
		{"example.com", true},
		{"evil-example.com", false},
		{"other.example.net", false},
		{"10.1.2.3", true},
		{"192.0.2.5", true},
		{"192.0.2.6", false},
		{"198.51.100.7", true}, // ip 행의 주소가 net 열에 있어도 적중해야 함(A5)
		{"203.0.113.9", false},
	} {
		allowed, has, err := as.ScopeAllowsHost(tk.ID, c.host)
		if err != nil {
			t.Fatalf("%s: %v", c.host, err)
		}
		if !has {
			t.Fatalf("%s: hasScope=false", c.host)
		}
		if allowed != c.want {
			t.Fatalf("%s: allowed=%v want %v", c.host, allowed, c.want)
		}
	}
}

// IP/CIDR만 선언한 작업에서 자동 발견한 도메인은 인가 범위에 없음(「도메인 기준선 없음」을 빌려
// 임의의 제3자 도메인을 scope에 넣을 수 없음).
func TestAutoScopeDomainDeniedForIPOnlyBaseline(t *testing.T) {
	d, as, _ := testSetup(t)
	t.Cleanup(func() { _ = d.Close() })
	tk, err := d.CreateTask("仅 IP 范围", "目标", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.DeleteTaskCascade(tk.ID, true, true) })
	if _, err := d.Exec(`INSERT INTO task_scope(task_id, kind, net, source) VALUES ($1,'cidr','10.0.0.0/24','manual')`, tk.ID); err != nil {
		t.Fatal(err)
	}
	if err := as.AddAutoScope(tk.ID, "subdomain", "evil.org", "", ""); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = d.QueryRow(`SELECT count(*) FROM task_scope WHERE task_id=$1 AND source='auto'`, tk.ID).Scan(&n)
	if n != 0 {
		t.Fatalf("IP-only 基线不应自动扩域名，got %d 条", n)
	}
}

// TestRegisterTaskScopesAcceptsHostMaskIP 명시 대상 목록과 재실행 복원은 모두
// 단일 IP를 /32(IPv6 /128)로 바꿔 등록 입구에 넘김. 여기서 「호스트 마스크는 ip로 수용」
// 계약을 잠가 IP 하나 때문에 일괄 원자 등록이 실패하지 않게.
func TestRegisterTaskScopesAcceptsHostMaskIP(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	tk, err := d.CreateTask("IP 范围注册", "https://ip-scope.example", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.DeleteTaskCascade(tk.ID, true, true) })
	if _, err := d.Assets().RegisterTaskAssetScopes(tk.ID, []ScopeInput{
		{Kind: "ip", Value: "192.0.2.77/32"},
		{Kind: "domain", Value: "ip-scope.example"},
	}); err != nil {
		t.Fatalf("register host-mask ip: %v", err)
	}
	var kind, net string
	if err := d.QueryRow(`SELECT kind, net::text FROM task_scope WHERE task_id=$1 AND kind='ip'`, tk.ID).Scan(&kind, &net); err != nil {
		t.Fatal(err)
	}
	if kind != "ip" || net != "192.0.2.77/32" {
		t.Fatalf("scope = kind %q net %q, want ip 192.0.2.77/32", kind, net)
	}
}
