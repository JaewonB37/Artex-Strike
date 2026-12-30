package db

import (
	"database/sql"
	"errors"
	"time"
)

// TaskProgress는 작업의 자동 마무리 진행 스냅샷(v0.5.0)이다. 일반 계획 라운드마다 엔진이 한 번
// 기록하며, idle_rounds 연속 무증가가 임계값에 이르고 frontier가 소진되면 자동 마무리한다.
type TaskProgress struct {
	TaskID       string    `json:"task_id"`
	RoundNo      int64     `json:"round_no"`
	IdleRounds   int       `json:"idle_rounds"`
	FactCount    int64     `json:"fact_count"`
	FindingCount int64     `json:"finding_count"`
	TestedCount  int64     `json:"tested_count"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// RecordTaskProgress는 라운드 진행 하나를 기록한다. round는 단조 증가해야 한다: 늦게 온 옛 라운드
// (round <= 기록값)는 현재 idle을 그대로 반환하고 중복 계수하지 않는다. 수치 중 하나라도 늘면 idle → 0, 아니면 +1.
func (d *DB) RecordTaskProgress(taskID string, round, facts, findings, tested int64) (int, error) {
	var idle int
	err := d.QueryRow(`
INSERT INTO task_progress(task_id,round_no,idle_rounds,fact_count,finding_count,tested_count,updated_at)
VALUES($1,$2,0,$3,$4,$5,now())
ON CONFLICT (task_id) DO UPDATE SET
    idle_rounds = CASE
        WHEN EXCLUDED.round_no <= task_progress.round_no THEN task_progress.idle_rounds
        WHEN EXCLUDED.fact_count    > task_progress.fact_count
          OR EXCLUDED.finding_count > task_progress.finding_count
          OR EXCLUDED.tested_count  > task_progress.tested_count THEN 0
        ELSE task_progress.idle_rounds + 1
    END,
    fact_count = CASE
        WHEN EXCLUDED.round_no > task_progress.round_no
        THEN GREATEST(task_progress.fact_count, EXCLUDED.fact_count)
        ELSE task_progress.fact_count END,
    finding_count = CASE
        WHEN EXCLUDED.round_no > task_progress.round_no
        THEN GREATEST(task_progress.finding_count, EXCLUDED.finding_count)
        ELSE task_progress.finding_count END,
    tested_count = CASE
        WHEN EXCLUDED.round_no > task_progress.round_no
        THEN GREATEST(task_progress.tested_count, EXCLUDED.tested_count)
        ELSE task_progress.tested_count END,
    round_no = GREATEST(task_progress.round_no, EXCLUDED.round_no),
    updated_at = now()
RETURNING idle_rounds`, taskID, round, facts, findings, tested).Scan(&idle)
	return idle, err
}

// GetTaskProgress는 진행 스냅샷을 읽는다(없으면 nil, nil).
func (d *DB) GetTaskProgress(taskID string) (*TaskProgress, error) {
	var p TaskProgress
	err := d.QueryRow(`
SELECT task_id,round_no,idle_rounds,fact_count,finding_count,tested_count,updated_at
FROM task_progress WHERE task_id=$1`, taskID).
		Scan(&p.TaskID, &p.RoundNo, &p.IdleRounds, &p.FactCount, &p.FindingCount, &p.TestedCount, &p.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &p, nil
}

// ResetTaskProgress는 idle을 0으로 한다(목표/힌트 추가, 작업 부활 때 호출). 수치 기준선은 남겨,
// 다음 라운드에 증가가 없어도 0부터 다시 누적한다.
func (d *DB) ResetTaskProgress(taskID string) error {
	_, err := d.Exec(`UPDATE task_progress SET idle_rounds=0, updated_at=now() WHERE task_id=$1`, taskID)
	return err
}

// DeleteTaskProgress 작업 삭제 때 정리.
func (d *DB) DeleteTaskProgress(taskID string) error {
	_, err := d.Exec(`DELETE FROM task_progress WHERE task_id=$1`, taskID)
	return err
}

// CountExplorationProgress는 어떤 탐색 그래프의 fact/finding 수를 정확히 센다(목록 상한을 쓰지 않음).
func (d *DB) CountExplorationProgress(expID int64) (facts, findings int64, err error) {
	err = d.QueryRow(`
SELECT COUNT(*) FILTER (WHERE kind='fact'), COUNT(*) FILTER (WHERE kind='finding')
FROM exploration_nodes WHERE exploration_id=$1`, expID).Scan(&facts, &findings)
	return
}

// ResetPlannerRoundForRevival은 작업의 계획 라운드 번호를 0으로 한다(종료 상태 부활 전용).
// 메모리의 plannerRound는 부활 때 이미 0인데 task_progress.round_no가 전생의 값(예: 80)이면,
// RecordTaskProgress의 round_no<=옛값 가드 때문에 idle_rounds가 계속 0에 머물러
// auto_idle/auto_coverage가 부활 작업에서 옛 예산 주기 하나만큼 조용히 무효가 된다.
func (d *DB) ResetPlannerRoundForRevival(taskID string) error {
	_, err := d.Exec(`UPDATE task_progress SET round_no = 0 WHERE task_id = $1`, taskID)
	return err
}
