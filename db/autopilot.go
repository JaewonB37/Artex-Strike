package db

import (
	"database/sql"
	"errors"
	"time"
)

// 자율 추진(Autopilot)의 영속 계층: 스위치, deadline 자동 연장 횟수, 이벤트 기록.
// 설계는 docs/自主推进.md / 계획 파일 참고. 여기에는 순수 SQL만 두고 판정 로직은 server/autopilot.go에 있다.

// AutopilotTaskState는 워치독 스캔 한 번에 필요한 모든 신호다(N×3 왕복을 피하려고 단일 질의).
type AutopilotTaskState struct {
	TaskID         string
	IdleRounds     int
	LastRoundAt    time.Time // task_progress의 마지막 계획 회차 시각. 기록이 없으면 = 작업 생성 시각
	Facts          int64
	Findings       int64
	Assets         int64 // 작업에 연결된 자산 수(워치독은 순수 사실 수가 아니라 「새 자산/새 취약점」으로 진전을 판단한다)
	GoalsTotal     int
	GoalsMet       int
	OpenIntents    int
	RunningIntents int
}

// Unmet은 목표가 아직 모두 달성되지 않았음을 뜻한다. total=0은 미달성으로 본다(목표가 없으면 완료가 아니다).
func (s AutopilotTaskState) Unmet() bool { return s.GoalsMet < s.GoalsTotal || s.GoalsTotal == 0 }

// AutopilotTaskStates는 「자율 추진 중」인 작업을 모두 스캔한다. autopilot 표시가 있고
// 실행 중이며 일시 중지/대기/삭제가 아닌 작업만 반환한다. 워치독 후보 조건과 일치한다.
func (d *DB) AutopilotTaskStates() (map[string]AutopilotTaskState, error) {
	rows, err := d.Query(`
SELECT t.id::text,
       COALESCE(p.idle_rounds,0),
       COALESCE(p.updated_at, t.created_at),
       COALESCE(p.fact_count,0),
       COALESCE(p.finding_count,0),
       COALESCE(a.cnt,0),
       COALESCE(g.total,0), COALESCE(g.met,0),
       COALESCE(i.open,0), COALESCE(i.running,0)
FROM tasks t
LEFT JOIN task_progress p ON p.task_id = t.id::text
LEFT JOIN LATERAL (
    SELECT count(*) AS cnt FROM task_asset_links l WHERE l.task_id = t.id
) a ON true
LEFT JOIN LATERAL (
    SELECT count(*) AS total, count(*) FILTER (WHERE n.state='met') AS met
    FROM exploration_nodes n
    WHERE n.exploration_id = t.exploration_id AND n.kind='goal'
) g ON true
LEFT JOIN LATERAL (
    SELECT count(*) FILTER (WHERE n.state='open')    AS open,
           count(*) FILTER (WHERE n.state='running') AS running
    FROM exploration_nodes n
    WHERE n.exploration_id = t.exploration_id AND n.kind='intent'
) i ON true
WHERE t.deleted_at IS NULL AND t.autopilot
  AND t.status='running' AND NOT t.paused AND NOT t.queued`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]AutopilotTaskState{}
	for rows.Next() {
		var s AutopilotTaskState
		if err := rows.Scan(&s.TaskID, &s.IdleRounds, &s.LastRoundAt, &s.Facts, &s.Findings, &s.Assets,
			&s.GoalsTotal, &s.GoalsMet, &s.OpenIntents, &s.RunningIntents); err != nil {
			return nil, err
		}
		out[s.TaskID] = s
	}
	return out, rows.Err()
}

// SetTaskAutopilot은 작업별 스위치를 저장한다.
func (d *DB) SetTaskAutopilot(id int64, on bool) error {
	res, err := d.Exec(`UPDATE tasks SET autopilot=$2 WHERE id=$1 AND deleted_at IS NULL`, id, on)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// ExtendTaskDeadline은 「아직 실행 중, 일시 중지 아님, autopilot, 연장 횟수 남음」 가드 아래에서
// deadline을 seconds초 뒤로 미루고 횟수를 누적한다. 새 deadline, 사용 횟수, 성공 여부를 반환한다.
//
// 읽고 쓰는 대신 가드가 걸린 UPDATE 한 번을 쓴다: 재시작 후 옛 조정기와 새 조정기가 동시에 만료될 수 있으며
// 하나만 성공하게 해 같은 작업이 두 번 연장되지 않게 한다.
func (d *DB) ExtendTaskDeadline(id int64, seconds int, maxExtensions int) (time.Time, int, bool, error) {
	if seconds <= 0 || maxExtensions <= 0 {
		return time.Time{}, 0, false, nil
	}
	var deadline time.Time
	var used int
	// GREATEST(deadline_at, now()): 원래 deadline에 더하기만 한다. 30분 남은 예산을
	// now+15로 되돌리면 안 된다. 옛 구현은 now()+ext를 썼는데, worker의 TaskClock은
	// run 시작 때 스냅샷하므로 deadline이 되돌려지면 긴 연쇄가 일찍 끊겼다(실측에서 「실행 시간 초과」 다수).
	err := d.QueryRow(`
UPDATE tasks
SET deadline_at = GREATEST(deadline_at, now()) + make_interval(secs => $2::double precision),
    autopilot_extensions = autopilot_extensions + 1
WHERE id=$1 AND deleted_at IS NULL AND status='running' AND NOT paused
  AND autopilot AND autopilot_extensions < $3
RETURNING deadline_at, autopilot_extensions`, id, float64(seconds), maxExtensions).Scan(&deadline, &used)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, 0, false, nil
	}
	if err != nil {
		return time.Time{}, 0, false, err
	}
	return deadline, used, true, nil
}

// AutopilotEvent는 자율 추진의 의사 결정 기록이다(작업 상세 화면/문제 해결용).
type AutopilotEvent struct {
	ID        int64     `json:"id"`
	TaskID    string    `json:"task_id"`
	Kind      string    `json:"kind"`
	Detail    string    `json:"detail"`
	CreatedAt time.Time `json:"created_at"`
}

// InsertAutopilotEvent는 이벤트 한 건을 기록한다. 실패해도 주 흐름을 막지 않는다(호출자는 로그만 남긴다).
func (d *DB) InsertAutopilotEvent(taskID, kind, detail string) error {
	_, err := d.Exec(`INSERT INTO autopilot_events(task_id,kind,detail) VALUES($1,$2,$3)`,
		taskID, kind, detail)
	return err
}

// ListAutopilotEvents는 작업의 이벤트를 시간 역순으로 읽는다.
func (d *DB) ListAutopilotEvents(taskID string, limit int) ([]AutopilotEvent, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := d.Query(`SELECT id, task_id, kind, detail, created_at
FROM autopilot_events WHERE task_id=$1 ORDER BY id DESC LIMIT $2`, taskID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AutopilotEvent
	for rows.Next() {
		var e AutopilotEvent
		if err := rows.Scan(&e.ID, &e.TaskID, &e.Kind, &e.Detail, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// DeleteAutopilotEvents는 작업 영구 삭제 시 정리한다.
func (d *DB) DeleteAutopilotEvents(taskID string) error {
	_, err := d.Exec(`DELETE FROM autopilot_events WHERE task_id=$1`, taskID)
	return err
}
