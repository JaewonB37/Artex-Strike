package db

import (
	"context"
	"strings"
	"time"
)

// ScopeViolation은 범위 관문이 막은 시도 한 건이다(S2 4번 관문: 범위 이탈 기록).
// 표시/교정용이며 인가 판정에는 쓰지 않는다. 차단 자체는 각 관문이 한다.
type ScopeViolation struct {
	ID          int64     `json:"id"`
	TaskID      int64     `json:"task_id"`
	Kind        string    `json:"kind"`
	Target      string    `json:"target"`
	OwnerTaskID int64     `json:"owner_task_id,omitempty"`
	Detail      string    `json:"detail"`
	CreatedAt   time.Time `json:"created_at"`
}

const (
	ScopeViolationEgress     = "egress_gate"
	ScopeViolationHTTP       = "http_scope"
	ScopeViolationQuarantine = "asset_quarantine"
	ScopeViolationAnchor     = "intent_anchor"
)

func clipRunes(s string, max int) string {
	s = strings.TrimSpace(s)
	if max <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

// RecordScopeViolation은 범위 이탈 기록을 쓴다. 실패는 기록에만 영향이 있고 이미 일어난 차단에는
// 영향이 없으므로 호출 측은 오류를 무시할 수 있다(메서드 자체는 테스트 단언용으로 error를 반환).
func (s *AssetStore) RecordScopeViolation(ctx context.Context, taskID int64, kind, target string, ownerTaskID int64, detail string) error {
	if s == nil || s.db == nil || taskID <= 0 {
		return nil
	}
	kind = clipRunes(kind, 32)
	target = clipRunes(target, 512)
	if kind == "" || target == "" {
		return nil
	}
	var owner any
	if ownerTaskID > 0 {
		owner = ownerTaskID
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO scope_violations(task_id, kind, target, owner_task_id, detail)
VALUES ($1,$2,$3,$4,$5)`, taskID, kind, target, owner, clipRunes(detail, 1000))
	return err
}

// RecordScopeViolationBestEffort는 차단 핫 경로용이다: 최대 2초 기다리고 실패하면 버린다.
func (s *AssetStore) RecordScopeViolationBestEffort(taskID int64, kind, target string, ownerTaskID int64, detail string) {
	if s == nil || s.db == nil || taskID <= 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = s.RecordScopeViolation(ctx, taskID, kind, target, ownerTaskID, detail)
}

// CountScopeViolationsSince는 창 안의 범위 이탈 횟수를 반환하며 planner가 라운드마다 교정에 쓴다.
func (s *AssetStore) CountScopeViolationsSince(taskID int64, since time.Time) (int, error) {
	if s == nil || s.db == nil || taskID <= 0 {
		return 0, nil
	}
	var n int
	err := s.db.QueryRow(`SELECT count(*) FROM scope_violations WHERE task_id=$1 AND created_at >= $2`, taskID, since).Scan(&n)
	return n, err
}

// ListScopeViolations는 최근 범위 이탈 기록을 반환한다(최신 우선).
func (s *AssetStore) ListScopeViolations(taskID int64, limit int) ([]ScopeViolation, error) {
	if s == nil || s.db == nil || taskID <= 0 {
		return []ScopeViolation{}, nil
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.Query(`
SELECT id, task_id, kind, target, COALESCE(owner_task_id,0), detail, created_at
FROM scope_violations WHERE task_id=$1 ORDER BY id DESC LIMIT $2`, taskID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ScopeViolation{}
	for rows.Next() {
		var v ScopeViolation
		if err := rows.Scan(&v.ID, &v.TaskID, &v.Kind, &v.Target, &v.OwnerTaskID, &v.Detail, &v.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
