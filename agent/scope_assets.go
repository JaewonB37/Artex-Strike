package agent

import (
	"fmt"

	"github.com/chu0119/pojun/db"
)

// S1b: 자산 DB 저장 전 범위 판정. 작업에 승인된 범위가 있으면 범위를 벗어난 자산은 전역 자산으로만 등록하고
// (TaskID=0) 격리 구역에 기록한다. 범위 행이 없는 기존 작업은 호환을 위해 그대로 통과시킨다.
func (t *ToolSet) scopedTaskID(tool string, domains, ips, urls []string, companyID int64) (taskID int64, quarantined bool, reason string) {
	if t.as == nil || t.taskID <= 0 {
		return t.taskID, false, ""
	}
	allowed, hasScope, why, err := t.as.CandidatesInApprovedScope(t.taskID, domains, ips, urls, companyID)
	if err != nil {
		// 검증 실패는 범위 밖으로 처리한다. DB 장애를 저장 허용으로 해석해서는 안 된다.
		return 0, true, "범위 검사 실패: " + err.Error()
	}
	if !hasScope {
		return t.taskID, false, ""
	}
	if allowed {
		return t.taskID, false, ""
	}
	if why == "" {
		why = "이 작업의 승인된 범위에 없음"
	}
	return 0, true, why
}

func (t *ToolSet) quarantineAsset(taskID, assetID int64, tool, reason string) {
	if t.as == nil || assetID <= 0 || taskID <= 0 {
		return
	}
	_ = t.as.AddAssetQuarantine(taskID, assetID, tool, reason)
	t.noteScopeViolation(db.ScopeViolationQuarantine, fmt.Sprintf("asset:%d", assetID), 0, reason)
}

// noteScopeViolation은 게이트 4의 기록 진입점이다. 기록만 하고 어떤 차단 판정도 바꾸지 않는다.
func (t *ToolSet) noteScopeViolation(kind, target string, ownerTaskID int64, detail string) {
	if t.as == nil || t.taskID <= 0 || target == "" {
		return
	}
	t.as.RecordScopeViolationBestEffort(t.taskID, kind, target, ownerTaskID, detail)
}

func (t *ToolSet) upsertScopedRoot(tool string, req db.UpsertRootDomainReq) (int64, bool, string, error) {
	tid, q, reason := t.scopedTaskID(tool, []string{req.Domain}, nil, nil, 0)
	req.TaskID = tid
	id, err := t.as.UpsertRootDomain(req)
	if err == nil && q {
		t.quarantineAsset(t.taskID, id, tool, reason)
	}
	return id, q, reason, err
}

func (t *ToolSet) upsertScopedSubdomain(tool string, req db.UpsertSubdomainReq) (int64, bool, string, error) {
	tid, q, reason := t.scopedTaskID(tool, []string{req.Domain}, nil, nil, 0)
	req.TaskID = tid
	id, err := t.as.UpsertSubdomain(req)
	if err == nil && q {
		t.quarantineAsset(t.taskID, id, tool, reason)
	}
	return id, q, reason, err
}

func (t *ToolSet) upsertScopedIP(tool string, req db.UpsertIPReq) (int64, bool, string, error) {
	// 승인된 도메인이 해석된 IP는 그 도메인의 공격 표면에 속한다(insert_assets가 bound_domains 전달):
	// 먼저 bound_domains로 범위를 평가해, IP가 「승인된 CIDR에 없음」으로 격리되지 않고 작업에 연결되게 한다.
	// 순수 IP 대상에 직접 접근하는 것은 여전히 ScopeAllowsHost의 제약을 받는다. (내부 버전 v0.12.70의 장점 도입, 7차 배치 A8.)
	tid, q, reason := t.scopedTaskID(tool, req.BoundDomains, []string{req.IP}, nil, 0)
	if !q && len(req.BoundDomains) > 0 {
		// 폴백: IP 자체가 명시적으로 승인된 CIDR 안에 있을 수 있다(bound_domains에 적중이 없을 때).
		if tid2, q2, reason2 := t.scopedTaskID(tool, nil, []string{req.IP}, nil, 0); q2 {
			tid, q, reason = tid2, q2, reason2
		}
	}
	req.TaskID = tid
	id, err := t.as.UpsertIP(req)
	if err == nil && q {
		t.quarantineAsset(t.taskID, id, tool, reason)
	}
	return id, q, reason, err
}

func (t *ToolSet) upsertScopedHTTPService(tool string, req db.UpsertHTTPServiceReq) (int64, bool, string, error) {
	var domains, ips, urls []string
	if req.URL != "" {
		urls = append(urls, req.URL)
	}
	if req.IP != "" {
		ips = append(ips, req.IP)
	}
	tid, q, reason := t.scopedTaskID(tool, domains, ips, urls, 0)
	req.TaskID = tid
	id, err := t.as.UpsertHTTPService(req)
	if err == nil && q {
		t.quarantineAsset(t.taskID, id, tool, reason)
	}
	return id, q, reason, err
}

func (t *ToolSet) upsertScopedOtherService(tool string, req db.UpsertOtherServiceReq) (int64, bool, string, error) {
	var domains, ips []string
	if req.Domain != "" {
		domains = append(domains, req.Domain)
	}
	if req.IP != "" {
		ips = append(ips, req.IP)
	}
	tid, q, reason := t.scopedTaskID(tool, domains, ips, nil, 0)
	req.TaskID = tid
	id, err := t.as.UpsertOtherService(req)
	if err == nil && q {
		t.quarantineAsset(t.taskID, id, tool, reason)
	}
	return id, q, reason, err
}

func (t *ToolSet) upsertScopedEndpoint(tool string, req db.UpsertEndpointReq) (int64, bool, string, error) {
	tid, q, reason := t.scopedTaskID(tool, nil, nil, []string{req.URL}, 0)
	req.TaskID = tid
	id, err := t.as.UpsertEndpoint(req)
	if err == nil && q {
		t.quarantineAsset(t.taskID, id, tool, reason)
	}
	return id, q, reason, err
}

func (t *ToolSet) upsertScopedApp(tool string, req db.UpsertAppReq) (int64, bool, string, error) {
	var companyID int64
	if req.CompanyID != nil {
		companyID = *req.CompanyID
	}
	tid, q, reason := t.scopedTaskID(tool, nil, nil, nil, companyID)
	req.TaskID = tid
	id, err := t.as.UpsertApp(req)
	if err == nil && q {
		t.quarantineAsset(t.taskID, id, tool, reason)
	}
	return id, q, reason, err
}

// requireAssetInApprovedScope는 add_intent 등 「기존 자산 참조」 진입점에 쓴다:
// 승인된 범위가 있을 때 범위를 벗어난 자산을 참조하면 바로 거부한다. 범위 행이 없는 기존 작업은 호환을 유지한다.
func (t *ToolSet) requireAssetInApprovedScope(ids []int64) string {
	if t.as == nil || t.taskID <= 0 || len(ids) == 0 {
		return ""
	}
	for _, id := range ids {
		allowed, hasScope, why, err := t.as.AssetInApprovedScope(t.taskID, id)
		if err != nil {
			return fmt.Sprintf("자산 %d 범위 검사 실패로 거부했습니다: %v", id, err)
		}
		if hasScope && !allowed {
			t.noteScopeViolation(db.ScopeViolationAnchor, fmt.Sprintf("asset:%d", id), 0, why)
			return fmt.Sprintf("자산 %d이(가) 이 작업의 승인된 범위(%s)에 없습니다: 먼저 운영자에게 작업 범위에서 승인을 받거나 승인된 자산을 쓰세요", id, why)
		}
	}
	return ""
}
