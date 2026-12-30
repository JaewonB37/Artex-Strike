package db

import (
	"errors"
	"testing"
)

// S1b: Agent가 제출한 기업 범위는 먼저 pending이며 귀속에 참여 안 함. 운영자가 승인해야 적용.
func TestCompanyScopePendingUntilApproved(t *testing.T) {
	d := openTestDB(t)
	cs := d.Companies()
	name := "S1b Pending Company " + t.Name()
	companyID, _, err := cs.UpsertCompany(name, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.DeleteCompany(companyID) })

	added, _, invalid, errs, err := cs.AddScopeInputsPending(companyID, []ScopeInput{
		{Kind: "domain", Value: "company-pending-s1b.example"},
	}, "test")
	if err != nil || added != 1 || invalid != 0 {
		t.Fatalf("pending add: added=%d invalid=%d errs=%v err=%v", added, invalid, errs, err)
	}
	scope, err := cs.GetScope(companyID)
	if err != nil || len(scope) != 1 {
		t.Fatalf("scope: %+v err=%v", scope, err)
	}
	if scope[0].State != StateScopePending {
		t.Fatalf("state=%q want pending", scope[0].State)
	}
	if cid, err := cs.ResolveCompanyWithICP("company-pending-s1b.example", "", ""); err != nil || cid != nil {
		t.Fatalf("pending scope must not attribute: cid=%v err=%v", cid, err)
	}
	if _, err := cs.SetScopeState(companyID, scope[0].ID, StateScopeApproved, "tester"); err != nil {
		t.Fatal(err)
	}
	cid, err := cs.ResolveCompanyWithICP("company-pending-s1b.example", "", "")
	if err != nil || cid == nil || *cid != companyID {
		t.Fatalf("approved scope should attribute: cid=%v err=%v", cid, err)
	}
	// 중복 승인: 처리된 것은 ErrCompanyScopeNotPending, 없으면 ErrRecordNotFound.
	if _, err := cs.SetScopeState(companyID, scope[0].ID, StateScopeApproved, "tester"); !errors.Is(err, ErrCompanyScopeNotPending) {
		t.Fatalf("repeat approve err=%v want ErrCompanyScopeNotPending", err)
	}
	if _, err := cs.SetScopeState(companyID, -1, StateScopeRejected, "tester"); !errors.Is(err, ErrRecordNotFound) {
		t.Fatalf("missing scope err=%v want ErrRecordNotFound", err)
	}
}
