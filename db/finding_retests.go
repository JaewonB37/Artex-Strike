package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const FindingRetestAgentKey = "retester"

var ErrRetestNotRunning = errors.New("이번 재검증이 끝났거나 아직 시작되지 않았습니다. 취약점 상세에서 새 재검증을 시작하세요")

// FindingRetest is an immutable historical test once its conversation turn ends.
// Snapshot is only loaded for the agent, never sent with the history list.
type FindingRetest struct {
	ID             int64           `json:"id"`
	FindingID      int64           `json:"finding_id"`
	ConversationID *int64          `json:"conversation_id"`
	Status         string          `json:"status"`
	Verdict        string          `json:"verdict"`
	Notes          string          `json:"notes"`
	Snapshot       json.RawMessage `json:"snapshot,omitempty"`
	Summary        string          `json:"summary"`
	Evidence       string          `json:"evidence"`
	Error          string          `json:"error"`
	CreatedAt      time.Time       `json:"created_at"`
	StartedAt      *time.Time      `json:"started_at"`
	FinishedAt     *time.Time      `json:"finished_at"`
}

const retestCols = `id, finding_id, conversation_id, status, verdict, notes, summary, evidence, error, created_at, started_at, finished_at`

// ActiveFindingRetest is the small status payload polled by the findings list.
// Finding IDs use the same string representation as the findings API.
type ActiveFindingRetest struct {
	ID             int64  `json:"id"`
	FindingID      int64  `json:"finding_id,string"`
	ConversationID int64  `json:"conversation_id"`
	Status         string `json:"status"`
}

func (d *DB) ListActiveFindingRetests(ctx context.Context) ([]ActiveFindingRetest, error) {
	rows, err := d.QueryContext(ctx, `SELECT id, finding_id, conversation_id, status FROM finding_retests
	WHERE status IN ('pending','running') AND conversation_id IS NOT NULL ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []ActiveFindingRetest{}
	for rows.Next() {
		var item ActiveFindingRetest
		if err := rows.Scan(&item.ID, &item.FindingID, &item.ConversationID, &item.Status); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func scanRetest(row interface{ Scan(...any) error }) (*FindingRetest, error) {
	r := &FindingRetest{}
	err := row.Scan(&r.ID, &r.FindingID, &r.ConversationID, &r.Status, &r.Verdict, &r.Notes,
		&r.Summary, &r.Evidence, &r.Error, &r.CreatedAt, &r.StartedAt, &r.FinishedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return r, err
}

// CreateFindingRetest atomically snapshots the source, creates its conversation
// and persists the first message. A finding row lock deduplicates simultaneous
// clicks across clients; an existing active run is returned without dispatching.
func (d *DB) CreateFindingRetest(ctx context.Context, findingID int64, notes string) (*FindingRetest, *Conversation, bool, error) {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, false, err
	}
	defer tx.Rollback()
	// duplicate 원본 기록(약한 키 병합의 산물)은 더 이상 재테스트를 시작하지 않는다: 재테스트가
	// fixed로 판정하면 fixed가 되면서 merged_into_id가 남아, 「duplicate는 병합 해제로만 복원한다」는 불변식이 깨진다.
	var dupStatus string
	if err := tx.QueryRowContext(ctx, `SELECT status FROM findings WHERE id=$1`, findingID).Scan(&dupStatus); err != nil {
		return nil, nil, false, err
	}
	if dupStatus == FindingDuplicate {
		return nil, nil, false, ErrRetestFindingDuplicate
	}
	var title string
	var snapshot []byte
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(NULLIF(f.name,''), NULLIF(f.vulnclass,''), '미분류'),
	jsonb_build_object('finding', to_jsonb(f),
	 'assets', COALESCE((SELECT jsonb_agg(to_jsonb(a)) FROM assets a WHERE f.asset_ids @> to_jsonb(ARRAY[a.id])), '[]'::jsonb),
	 'constraints', COALESCE((SELECT jsonb_agg(to_jsonb(c)) FROM task_constraints c JOIN tasks t ON t.exploration_id=c.exploration_id WHERE t.id=f.task_id), '[]'::jsonb))
	FROM findings f WHERE f.id=$1 FOR UPDATE OF f`, findingID).Scan(&title, &snapshot)
	if err != nil {
		return nil, nil, false, err
	}
	r, err := scanRetest(tx.QueryRowContext(ctx, `SELECT `+retestCols+` FROM finding_retests WHERE finding_id=$1 AND status IN ('pending','running')`, findingID))
	if err != nil {
		return nil, nil, false, err
	}
	if r != nil {
		return r, nil, false, nil
	}
	// Keep the title within the same limit as ordinary conversations.
	if runes := []rune(title); len(runes) > 100 {
		title = string(runes[:100])
	}
	c, err := scanConv(tx.QueryRowContext(ctx, `INSERT INTO conversations(agent_key,title) VALUES ($1,$2) RETURNING `+convCols,
		FindingRetestAgentKey, fmt.Sprintf("재검증 #%d · %s", findingID, title)))
	if err != nil {
		return nil, nil, false, err
	}
	r, err = scanRetest(tx.QueryRowContext(ctx, `INSERT INTO finding_retests(finding_id,conversation_id,notes,snapshot) VALUES ($1,$2,$3,$4) RETURNING `+retestCols,
		findingID, c.ID, strings.TrimSpace(notes), snapshot))
	if err != nil {
		return nil, nil, false, err
	}
	msg := r.InitialMessage()
	_, err = tx.ExecContext(ctx, `INSERT INTO conversation_activities(conversation_id,worker,kind,summary,detail) VALUES ($1,$2,'user',$3,$4)`,
		c.ID, FindingRetestAgentKey, fmt.Sprintf("취약점 #%d을(를) 재검증하세요", findingID), msg)
	if err != nil {
		return nil, nil, false, err
	}
	if err = tx.Commit(); err != nil {
		return nil, nil, false, err
	}
	return r, &c, true, nil
}

func (r *FindingRetest) InitialMessage() string {
	msg := fmt.Sprintf("취약점 #%d을(를) 재검증하세요. 먼저 get_finding_retest_context를 호출해 이 세션에 연결된 원본 증거와 제약을 읽은 뒤 표적 검증을 수행하고, 마지막에 record_finding_retest_result를 호출해 결론을 저장하세요.", r.FindingID)
	if r.Notes != "" {
		msg += "\n\n이번 재검증 보충 설명:\n" + r.Notes
	}
	return msg
}

func (d *DB) ListFindingRetests(findingID int64) ([]*FindingRetest, error) {
	rows, err := d.Query(`SELECT `+retestCols+` FROM finding_retests WHERE finding_id=$1 ORDER BY id DESC`, findingID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*FindingRetest{}
	for rows.Next() {
		r, err := scanRetest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (d *DB) FindingRetestForConversation(ctx context.Context, conversationID int64) (*FindingRetest, error) {
	r, err := scanRetest(d.QueryRowContext(ctx, `SELECT `+retestCols+` FROM finding_retests WHERE conversation_id=$1`, conversationID))
	if err != nil || r == nil {
		return r, err
	}
	err = d.QueryRowContext(ctx, `SELECT snapshot FROM finding_retests WHERE id=$1`, r.ID).Scan(&r.Snapshot)
	return r, err
}

// FailPendingRetestForConversation seals a conversation's unfinished retest when
// the runner could not even load it — the retest ID is unknown on that path, so
// the conversation ID is the only handle. Without it a transient read error
// leaves the row 'pending' forever: the findings list keeps showing 复测中 and
// every later 发起复测 is deduped against a run that is not happening, with only
// a process restart (RecoverFindingRetests) able to clear it.
func (d *DB) FailPendingRetestForConversation(conversationID int64, reason string) error {
	_, err := d.Exec(`UPDATE finding_retests SET status='failed', error=$2, finished_at=now()
		WHERE conversation_id=$1 AND status IN ('pending','running')`, conversationID, reason)
	return err
}

func (d *DB) StartFindingRetest(ctx context.Context, id int64) (bool, error) {
	res, err := d.ExecContext(ctx, `UPDATE finding_retests SET status='running', started_at=now() WHERE id=$1 AND status='pending'`, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// RecordFindingRetestResult never accepts a finding ID: ownership comes from the
// runtime conversation. Identical retries are safe; a second verdict is refused.
func (d *DB) RecordFindingRetestResult(ctx context.Context, conversationID int64, verdict, summary, evidence string) error {
	if verdict != "reproduced" && verdict != "fixed" && verdict != "inconclusive" {
		return errors.New("verdict는 reproduced / fixed / inconclusive여야 합니다")
	}
	summary, evidence = strings.TrimSpace(summary), strings.TrimSpace(evidence)
	if summary == "" || evidence == "" {
		return errors.New("summary와 evidence는 비어 있을 수 없습니다; 확인할 수 없으면 실제 점검과 차단 원인을 설명하세요")
	}
	if len(summary) > 16000 || len(evidence) > 128000 {
		return errors.New("재검증 결론이 너무 깁니다(summary ≤ 16KB, evidence ≤ 128KB)")
	}
	res, err := d.ExecContext(ctx, `UPDATE finding_retests SET verdict=$2,summary=$3,evidence=$4
	WHERE conversation_id=$1 AND status='running' AND (verdict='' OR (verdict=$2 AND summary=$3 AND evidence=$4))`, conversationID, verdict, summary, evidence)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrRetestNotRunning
	}
	return nil
}

// ErrRetestFindingDuplicate: 재테스트 대상이 이미 병합된 중복 기록(status=duplicate)이며,
// 주 기록에 대해 시작해야 한다. (내부판 v0.12.64에서 가져옴: duplicate 원본 기록을 재테스트해 fixed가
// 되면 merged_into_id를 지닌 채 fixed가 되어 「duplicate는 병합 해제로만 복원한다」는 불변식이 깨진다.)
var ErrRetestFindingDuplicate = errors.New("이 기록은 이미 병합된 중복 기록입니다. 주 기록에 대해 재검증을 시작하세요")

// retestMayMarkFixed는 재테스트가 「수정됨」으로 판정할 때 취약점 상태를 바꿀 수 있는지 결정한다:
// 아직 처리 흐름에 있는 pending/in_progress/confirmed만 바꾼다. 오탐/무시/위험 수용은 운영자가
// 사유를 붙인 수동 결론이고, resolved와 fixed는 이미 종료 상태이며, duplicate는 다른 기록에 병합된
// 원본이다 — 재테스트 결론이 이것들을 이유 없이 「수정됨」으로 바꿔서는 안 된다
// (내보내기가 그에 따라 오탐을 고객 보고서에 다시 넣고, duplicate는 merged_into_id를 지닌 채
// fixed가 되어 불변식이 깨진다). 결론 자체는 평소처럼 재테스트 기록에 남는다.
func retestMayMarkFixed(status string) bool {
	switch status {
	case FindingPending, FindingInProgress, FindingConfirmed:
		return true
	}
	return false
}

// FinishFindingRetest seals the result. Cancellation/failure takes precedence
// over a staged verdict so an interrupted test cannot appear successfully fixed.
// Only a newly completed fixed verdict updates triage, in the same transaction.
func (d *DB) FinishFindingRetest(id int64, status, reason string) error {
	if status != "completed" && status != "failed" && status != "stopped" {
		return errors.New("invalid terminal retest status")
	}
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Lock the finding before the retest, matching creation and cascading deletion.
	var findingID int64
	var findingStatus string
	err = tx.QueryRow(`SELECT f.id, f.status FROM findings f WHERE f.id=(SELECT finding_id FROM finding_retests WHERE id=$1) FOR UPDATE OF f`, id).Scan(&findingID, &findingStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // Finding/retest already deleted.
	}
	if err != nil {
		return err
	}
	if findingStatus == FindingDuplicate {
		return ErrRetestFindingDuplicate
	}
	var finalStatus, verdict string
	err = tx.QueryRow(`UPDATE finding_retests SET
	status=CASE WHEN $2='completed' AND verdict='' THEN 'failed' ELSE $2 END,
	error=CASE WHEN $2='completed' AND verdict='' THEN 'Agent가 재검증 결론을 저장하지 않음, 세션을 확인한 뒤 다시 재검증하세요' ELSE $3 END,
	finished_at=now() WHERE id=$1 AND status IN ('pending','running') RETURNING status,verdict`, id, status, reason).Scan(&finalStatus, &verdict)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // A replay must not overwrite a later manual triage decision.
	}
	if err != nil {
		return err
	}
	// 재테스트 결론은 수동 처리 결론을 덮어쓰지 않는다(내부판 v0.12.64에서 가져옴): fixed는 아직 처리
	// 흐름에 있는 상태만 진행시키며, 오탐/무시/위험 수용/resolved/fixed는 수동 또는 종료 결론이라
	// 재테스트의 fixed 판정이 이유 없이 「수정됨」으로 바꿀 수 없다. 결론 자체는 재테스트 행에 기록된다.
	if finalStatus == "completed" && verdict == "fixed" && retestMayMarkFixed(findingStatus) {
		// 알림이 따라가는 버전을 써서, 상세 페이지에서 사람이 상태를 바꿀 때와 같은 의미를 공유한다.
		//
		// 이전에는 맨 UPDATE였다: 재테스트가 「수정됨」으로 판정하면 상태는 바뀌었지만
		// on_status_change를 설정한 채널은 알림을 전혀 받지 못했다 — 화면에서 조용히 상태가 바뀌어
		// 운영자가 플랫폼을 열어야 알 수 있었다. 상태 갱신과 알림 이벤트는 함께 저장해야 하며,
		// 「상태가 안 바뀌면 등록하지 않음」 같은 세부는 SetFindingStatusTx 안에서 처리한다.
		// context.Background()를 쓰는 이유: 이 함수 전체가 ctx 없는 옛 방식(d.Begin()/
		// tx.QueryRow/tx.Exec)이라 전달할 취소 신호가 없고, ctx 파라미터를 억지로 더하면
		// server 쪽 호출 지점과 여러 테스트에 영향이 가 이번 변경 범위를 넘는다.
		if _, _, _, _, err := SetFindingStatusTx(context.Background(), tx, findingID, FindingFixed); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (d *DB) RecoverFindingRetests() error {
	_, err := d.Exec(`UPDATE finding_retests SET status='stopped', error='서비스 재시작, 재검증이 중단됨, 다시 시작하세요', finished_at=now() WHERE status IN ('pending','running')`)
	return err
}

// RetestCandidate is one finding eligible for a (re)test run: still pending and
// without an active retest. 일괄 재테스트(v0.4.27)가 「테스트해야 하는데 안 한」 목록을 뽑는 데 쓴다.
type RetestCandidate struct {
	ID        int64  `json:"id"`
	VulnClass string `json:"vulnclass"`
	Name      string `json:"name"`
	Severity  string `json:"severity"`
	Summary   string `json:"summary"`
}

// RetestCandidates lists the task's pending findings of the given severities
// (empty = all) that have no active (pending/running) retest, ordered
// critical→high→… then oldest first. limit<=0 means 100.
func (d *DB) RetestCandidates(taskID int64, severities []string, limit int) ([]RetestCandidate, error) {
	if limit <= 0 {
		limit = 100
	}
	sevFilter := ""
	args := []any{taskID}
	if len(severities) > 0 {
		sevFilter = ` AND f.severity = ANY($2)`
		args = append(args, severities)
	}
	args = append(args, limit)
	pos := len(args)
	rows, err := d.Query(`
SELECT f.id, f.vulnclass, COALESCE(f.name,''), f.severity, COALESCE(f.summary,'')
FROM findings f
WHERE f.task_id=$1 AND f.status='pending'`+sevFilter+`
  AND NOT EXISTS (SELECT 1 FROM finding_retests r WHERE r.finding_id=f.id AND r.status IN ('pending','running'))
ORDER BY CASE f.severity WHEN 'critical' THEN 0 WHEN 'high' THEN 1 WHEN 'medium' THEN 2 ELSE 3 END, f.id
LIMIT $`+fmt.Sprintf("%d", pos), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RetestCandidate{}
	for rows.Next() {
		var c RetestCandidate
		if err := rows.Scan(&c.ID, &c.VulnClass, &c.Name, &c.Severity, &c.Summary); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// RetestState is the latest retest outcome for one finding (A9 batch view:
// 목록/보고서가 이를 근거로 「재테스트함/안 함」을 표시한다).
type RetestState struct {
	FindingID int64  `json:"finding_id"`
	Status    string `json:"status"`
	Verdict   string `json:"verdict"`
}

// RetestStatesByTask maps each of the task's findings to its latest retest
// (id DESC = newest first via DISTINCT ON). Findings absent from the result
// have never been retested.
func (d *DB) RetestStatesByTask(taskID int64) (map[int64]RetestState, error) {
	rows, err := d.Query(`
SELECT DISTINCT ON (r.finding_id) r.finding_id, r.status, COALESCE(r.verdict,'')
FROM finding_retests r
JOIN findings f ON f.id=r.finding_id
WHERE f.task_id=$1
ORDER BY r.finding_id, r.id DESC`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]RetestState{}
	for rows.Next() {
		var s RetestState
		if err := rows.Scan(&s.FindingID, &s.Status, &s.Verdict); err != nil {
			return nil, err
		}
		out[s.FindingID] = s
	}
	return out, rows.Err()
}
