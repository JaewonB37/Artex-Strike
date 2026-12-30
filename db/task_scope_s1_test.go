package db

import "testing"

// S1: agent 새 신청은 먼저 pending, 승인 전 불통과. 승인 후에야 인가 화이트리스트.
func TestAgentScopePendingUntilApproved(t *testing.T) {
	d := openTestDB(t)
	task, err := d.CreateTask("scope-s1-approval", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	as := d.Assets()

	pending, err := as.AddAgentScope(task.ID, "root_domain", "s1-pending.example", "discovered via CNAME", "agent")
	if err != nil {
		t.Fatal(err)
	}
	if pending.State != StateScopePending || pending.ID == 0 {
		t.Fatalf("agent scope must be pending with an id, got %+v", pending)
	}
	if allowed, has, err := as.ScopeAllowsHost(task.ID, "s1-pending.example"); err != nil || !has || allowed {
		t.Fatalf("pending scope must not authorize: allowed=%v has=%v err=%v", allowed, has, err)
	}

	approved, err := as.SetTaskScopeState(task.ID, pending.ID, StateScopeApproved, "tester")
	if err != nil {
		t.Fatal(err)
	}
	if approved.State != StateScopeApproved {
		t.Fatalf("approve state=%q", approved.State)
	}
	if allowed, _, err := as.ScopeAllowsHost(task.ID, "s1-pending.example"); err != nil || !allowed {
		t.Fatalf("approved scope must authorize: allowed=%v err=%v", allowed, err)
	}

	// 승인된 행의 재승인은 충돌이며 중복 전이 불가.
	if _, err := as.SetTaskScopeState(task.ID, pending.ID, StateScopeRejected, "tester"); err == nil {
		t.Fatal("non-pending row must reject state transitions")
	}

	// rejected 후 같은 값 재신청은 명확히 오류를 내야 하며 몰래 pending으로 돌아가면 안 됨.
	rejected, err := as.AddAgentScope(task.ID, "root_domain", "s1-reject.example", "reason", "agent")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := as.SetTaskScopeState(task.ID, rejected.ID, StateScopeRejected, "tester"); err != nil {
		t.Fatal(err)
	}
	if _, err := as.AddAgentScope(task.ID, "root_domain", "s1-reject.example", "retry", "agent"); err == nil {
		t.Fatal("re-applying a rejected scope must return an error")
	}
}

// 자동 발견은 coverage로만 치고 인가 화이트리스트에 안 들어감.
func TestAutoScopeIsCoverageNotAuthorization(t *testing.T) {
	d := openTestDB(t)
	task, err := d.CreateTask("scope-s1-auto", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	as := d.Assets()
	if _, err := as.RegisterTaskAssetScopes(task.ID, []ScopeInput{{Kind: "domain", Value: "s1-auto.example"}}); err != nil {
		t.Fatal(err)
	}
	// 기준선(manual/approved)이 있으면 자동 발견한 같은 루트 도메인은 coverage로 씀.
	if err := as.AddAutoScope(task.ID, "subdomain", "api.s1-auto.example", "", ""); err != nil {
		t.Fatal(err)
	}
	rows, err := as.ListTaskScope(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	var autoState string
	for _, r := range rows {
		if r.Source == "auto" && r.Domain == "api.s1-auto.example" {
			autoState = r.State
		}
	}
	if autoState != StateScopeCoverage {
		t.Fatalf("auto scope state=%q, want coverage", autoState)
	}
	// agent가 같은 자동 범위를 명시 신청하면 pending으로 승격해 승인 큐에 들어가야 함.
	up, err := as.AddAgentScope(task.ID, "subdomain", "api.s1-auto.example", "please approve", "agent")
	if err != nil {
		t.Fatal(err)
	}
	if up.State != StateScopePending {
		t.Fatalf("coverage→pending upgrade failed: %+v", up)
	}
}

// openTestDB는 내부판 테스트의 별칭: 공개판은 testSetup으로 통일.
func openTestDB(t *testing.T) *DB {
	d, _, _ := testSetup(t)
	return d
}

// 업그레이드 호환 기준: coverage/auto 행만 있는(명시 인가나 신청이 한 번도 없는) 작업은 미설정으로
// 통과시켜 업그레이드가 진행 중 작업의 원 대상을 모두 막지 않음. pending/rejected 행이 생기면
// 작업이 명시 인가 흐름에 들어가 강제 모드 적용(pending은 인가 아님).
func TestScopeAllowsHostLegacyCompat(t *testing.T) {
	d := openTestDB(t)
	task, err := d.CreateTask("scope-legacy-compat", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	as := d.Assets()

	// auto/coverage 행만: 호환 통과.
	if err := as.AddAutoScope(task.ID, "subdomain", "api.legacy-compat.example", "", ""); err != nil {
		t.Fatal(err)
	}
	if allowed, has, err := as.ScopeAllowsHost(task.ID, "api.legacy-compat.example"); err != nil || !allowed || has {
		t.Fatalf("legacy coverage-only must compat-allow: allowed=%v has=%v err=%v", allowed, has, err)
	}

	// agent 신청이 pending: 강제 모드 진입, pending은 인가 아님.
	pending, err := as.AddAgentScope(task.ID, "root_domain", "pending-compat.example", "discovered", "agent")
	if err != nil {
		t.Fatal(err)
	}
	if allowed, has, err := as.ScopeAllowsHost(task.ID, "pending-compat.example"); err != nil || allowed || !has {
		t.Fatalf("pending must not authorize: allowed=%v has=%v err=%v", allowed, has, err)
	}
	if allowed, has, err := as.ScopeAllowsHost(task.ID, "api.legacy-compat.example"); err != nil || allowed {
		t.Fatalf("explicit flow must enforce: allowed=%v has=%v err=%v", allowed, has, err)
	}

	// 운영자 승인 후 통과.
	if _, err := as.SetTaskScopeState(task.ID, pending.ID, StateScopeApproved, "tester"); err != nil {
		t.Fatal(err)
	}
	if allowed, _, err := as.ScopeAllowsHost(task.ID, "pending-compat.example"); err != nil || !allowed {
		t.Fatalf("approved must authorize: allowed=%v err=%v", allowed, err)
	}
}
