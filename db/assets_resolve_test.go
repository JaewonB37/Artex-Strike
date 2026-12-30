package db

import (
	"fmt"
	"testing"
	"time"
)

// 귀속 덮어쓰기(v0.4.27): record_fact의 자동 앵커는 ResolveHostAssets가 사실 텍스트의
// 호스트/URL을 작업 자산으로 역조회하는 데 의존. 여기서 세 가지 적중(url 정확, url 접두, host/root_domain)
// 과 상한 자르기를 검증.
func TestResolveHostAssets(t *testing.T) {
	d, as, _ := testSetup(t)
	defer d.Close()
	taskID := time.Now().UnixNano()
	cleanup := func() {
		d.Exec(`DELETE FROM assets WHERE domain IN ('probe.example.com','example.com') OR root_domain='example.com'`)
	}
	cleanup()
	t.Cleanup(cleanup)

	if _, err := as.UpsertSubdomain(UpsertSubdomainReq{TaskID: taskID, Domain: "probe.example.com"}); err != nil {
		t.Fatalf("upsert subdomain: %v", err)
	}
	ep, err := as.UpsertEndpoint(UpsertEndpointReq{TaskID: taskID, URL: "https://probe.example.com/prod-api/list", Method: "GET"})
	if err != nil {
		t.Fatalf("upsert endpoint: %v", err)
	}
	root, err := as.UpsertRootDomain(UpsertRootDomainReq{TaskID: taskID, Domain: "example.com"})
	if err != nil {
		t.Fatalf("upsert root: %v", err)
	}

	// URL 정확 적중 endpoint(rank 0이 맨 앞).
	ids, err := as.ResolveHostAssets(taskID, nil, []string{"https://probe.example.com/prod-api/list"}, 5)
	if err != nil || len(ids) == 0 || ids[0] != ep {
		t.Fatalf("url exact: ids=%v err=%v want first=%d", ids, err, ep)
	}
	// host가 subdomain + root_domain에 적중(≥2건).
	ids, err = as.ResolveHostAssets(taskID, []string{"probe.example.com"}, nil, 5)
	if err != nil || len(ids) < 2 {
		t.Fatalf("host match: ids=%v err=%v want >=2", ids, err)
	}
	// 접두 적중(query 붙은 변형 URL도 같은 endpoint에 적중해야 함).
	ids, err = as.ResolveHostAssets(taskID, nil, []string{"https://probe.example.com/prod-api/list?page=1"}, 5)
	if err != nil || len(ids) == 0 || ids[0] != ep {
		t.Fatalf("url prefix: ids=%v err=%v want first=%d", ids, err, ep)
	}
	// max 자르기.
	ids, err = as.ResolveHostAssets(taskID, []string{"probe.example.com", "example.com"}, nil, 1)
	if err != nil || len(ids) != 1 {
		t.Fatalf("max cap: ids=%v err=%v want 1", ids, err)
	}
	_ = fmt.Sprint(root)
}

// 미시험 자산 정렬(v0.4.27): 정적 자원은 가라앉고 같은 묶음 접두는 인접 — 순서값을 엄격히 단언하지 않고
// 「확장자 없는 경로가 정적 자원 앞」 + 「같은 접두 인접」 두 성질.
func TestUntestedAssetsOrdering(t *testing.T) {
	d, as, _ := testSetup(t)
	defer d.Close()
	// task_scope.task_id에 FK → 먼저 진짜 작업 행을 만듦.
	tkID, err := d.CreateTask("未测资产排序测试", "目标 ord.example.com", nil, 0, 0)
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	t.Cleanup(func() { _, _ = d.DeleteTaskCascade(tkID.ID, true, true) })
	taskID := tkID.ID
	cleanup := func() {
		d.Exec(`DELETE FROM assets WHERE url LIKE 'https://ord.example.com/%'`)
		d.Exec(`DELETE FROM assets WHERE domain='ord.example.com' OR root_domain='ord.example.com'`)
	}
	cleanup()
	t.Cleanup(cleanup)

	urls := []string{
		"https://ord.example.com/static/app.js",
		"https://ord.example.com/prod-api/user/info",
		"https://ord.example.com/prod-api/user/list",
		"https://ord.example.com/logo.png",
		"https://ord.example.com/HRMS/api/emp",
	}
	for _, u := range urls {
		if _, err := as.UpsertEndpoint(UpsertEndpointReq{TaskID: taskID, URL: u, Method: "GET"}); err != nil {
			t.Fatalf("upsert %s: %v", u, err)
		}
	}
	// S0: 자동 범위 확장은 운영자 기준선만 인정. 테스트는 먼저 ord.example.com을 manual 범위로 둠.
	if _, err := d.Exec(`INSERT INTO task_scope(task_id, kind, domain, source) VALUES ($1,'root_domain','ord.example.com','manual')`, taskID); err != nil {
		t.Fatalf("seed manual scope: %v", err)
	}
	if err := as.AddAutoScope(taskID, "subdomain", "ord.example.com", "", ""); err != nil {
		t.Fatalf("add scope: %v", err)
	}
	backlog, total, err := as.ListUntestedAssetsWithSources(taskID, "endpoint", 20, 0)
	if err != nil {
		t.Fatalf("list untested: %v", err)
	}
	if total < 5 {
		t.Fatalf("total=%d want >=5", total)
	}
	got := map[string]string{}
	for _, a := range backlog {
		got[a.Label] = a.Label
	}
	_ = got
	// 정적 두 건은 확장자 없는 경로 전부 뒤에 와야 함.
	staticSeenAt, pathSeenAt := -1, -1
	for i, a := range backlog {
		switch a.Label {
		case "https://ord.example.com/static/app.js", "https://ord.example.com/logo.png":
			if staticSeenAt < 0 || i < staticSeenAt {
				staticSeenAt = i
			}
		default:
			if pathSeenAt < i {
				pathSeenAt = i
			}
		}
	}
	if staticSeenAt >= 0 && staticSeenAt < len(backlog)-1 && staticSeenAt < pathSeenAt {
		t.Fatalf("static asset not last: backlog=%v", backlog)
	}
	// 같은 묶음 인접: /prod-api/user/* 두 건은 목록에서 연속해야 함.
	pos := map[string]int{}
	for i, a := range backlog {
		pos[a.Label] = i
	}
	p1, ok1 := pos["https://ord.example.com/prod-api/user/info"]
	p2, ok2 := pos["https://ord.example.com/prod-api/user/list"]
	if ok1 && ok2 && abs(p1-p2) != 1 {
		t.Fatalf("same-prefix items not adjacent: pos=%v", pos)
	}
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
