package db

// 장부류 세 테이블(llm_usage / activity / tool_usage)의 시간 기준 보존(엔지니어링 검토 1차
// A2, 내부판 v0.12.78에서 가져옴. v0.12.79에서 삭제를 이 파일의 「기본키 커서 전진」 형태로 바꿨다).
//
// 이 세 테이블은 장기 실행 인스턴스에서 무한히 늘어난다(내부판 운영 실측: 24h에 LLM 호출 50만 회면
// llm_usage 50만 행, activity 620만 행, tool_usage 91만 행 — DB가 22GB로 부푼 주원인 중 하나).
// server_logs와 llm_records는 자체 보존이 있고, 여기서는 세 테이블도 통합 회수에 넣어
// `storage_ledger_keep_days`(기본 14일, 0=끔)로 실행한다.
//
// activity는 「작업 세션 재생」의 제품 데이터이기도 해서 장부처럼 시간으로 일괄 자를 수 없다:
//   - usage 행(공개판 세션 재생은 보여주지 않으며 쿼리가 kind IN ('usage','result')로 거른다.
//     thinking 행은 공개판이 현재 쓰지 않는다)은 짧은 보존으로 회수한다. 대개 용량의 대부분이다;
//   - 나머지 활동 행: 「종료 상태이고 완료가 보존 기간보다 이른」 작업만 회수한다(실행 중/일시정지/
//     최근 작업의 이력은 온전히 보존. transcript 파일은 영향 없음).
//
// 삭제는 모두 기본키 id 커서를 전진시킨다(id는 단조 증가, 한 회차에 테이블을 한 번만 훑고 시간
// 인덱스에 의존하지 않는다 — 공개판에는 아직 내부판 v0.12.79의 perf-index 기반이 없어 퇴화 경로가 마침 안전한 기본값이다).

import (
	"context"
	"time"
)

// activityNoiseKinds는 세션 재생에 안 보이고 짧게 보존해도 되는 활동 행 유형이다.
const activityNoiseKinds = `('thinking','usage')`

// deleteBatchedBefore는 before보다 이른 행을 시간 기준으로 반복 삭제한다(배치당 ≤batch).
// 기본키 id 커서를 전진: id는 단조 증가라 배치마다 「이전 배치 수위 이후」만 훑어 한 회차에 한 번.
func (d *DB) deleteBatchedBefore(ctx context.Context, table, tsCol string, before time.Time, batch int) (int64, error) {
	if batch <= 0 {
		batch = 1000
	}
	var total int64
	var lastID int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		var n, maxID int64
		err := d.QueryRowContext(ctx, `WITH del AS (
	DELETE FROM `+table+`
	WHERE id IN (
		SELECT id FROM `+table+` WHERE id > $1 AND `+tsCol+` < $2 ORDER BY id LIMIT $3
	)
	RETURNING id
)
SELECT count(*), COALESCE(max(id),0) FROM del`, lastID, before, batch).Scan(&n, &maxID)
		if err != nil {
			return total, err
		}
		total += n
		if n < int64(batch) || maxID <= lastID {
			return total, nil
		}
		lastID = maxID
	}
}

// DeleteLLMUsageBefore는 before보다 이른 token 사용량 장부 행을 회수한다.
func (d *DB) DeleteLLMUsageBefore(ctx context.Context, before time.Time, batch int) (int64, error) {
	return d.deleteBatchedBefore(ctx, "llm_usage", "ts", before, batch)
}

// DeleteToolUsageBefore는 before보다 이른 도구 사용 집계 행을 회수한다.
func (d *DB) DeleteToolUsageBefore(ctx context.Context, before time.Time, batch int) (int64, error) {
	return d.deleteBatchedBefore(ctx, "tool_usage", "ts", before, batch)
}

// DeleteActivityNoiseBefore는 before보다 이른 thinking/usage 활동 행(세션 재생에 안 보임)을 회수한다.
func (d *DB) DeleteActivityNoiseBefore(ctx context.Context, before time.Time, batch int) (int64, error) {
	if batch <= 0 {
		batch = 1000
	}
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		var n int64
		err := d.QueryRowContext(ctx, `WITH del AS (
	DELETE FROM activity
	WHERE id IN (
		SELECT id FROM activity
		WHERE created_at < $1 AND kind IN `+activityNoiseKinds+`
		ORDER BY created_at, id LIMIT $2
	)
	RETURNING id
)
SELECT count(*) FROM del`, before, batch).Scan(&n)
		if err != nil {
			return total, err
		}
		total += n
		if n < int64(batch) {
			return total, nil
		}
	}
}

// DeleteTerminalTaskActivityBefore는 「종료 상태이고 완료가 before보다 이른」 작업의 thinking/usage가
// 아닌 활동 행을 회수한다(작업 상세 「세션」에서 옛 작업의 이력이 더는 안 보인다. transcript 파일은
// 영향 없음). 실행 중/일시정지/최근 작업의 활동 행은 모두 남긴다.
func (d *DB) DeleteTerminalTaskActivityBefore(ctx context.Context, before time.Time, batch int) (int64, error) {
	if batch <= 0 {
		batch = 1000
	}
	rows, err := d.QueryContext(ctx, `SELECT DISTINCT exploration_id FROM tasks
		WHERE deleted_at IS NULL AND completed_at IS NOT NULL AND completed_at < $1
		  AND status IN ('done','failed','timeout')`, before)
	if err != nil {
		return 0, err
	}
	var expIDs []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return 0, err
		}
		expIDs = append(expIDs, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	_ = rows.Close()

	var total int64
	for _, expID := range expIDs {
		for {
			if err := ctx.Err(); err != nil {
				return total, err
			}
			var n int64
			err := d.QueryRowContext(ctx, `WITH del AS (
	DELETE FROM activity
	WHERE id IN (
		SELECT id FROM activity
		WHERE exploration_id = $1 AND kind NOT IN `+activityNoiseKinds+`
		ORDER BY created_at DESC LIMIT $2
	)
	RETURNING id
)
SELECT count(*) FROM del`, expID, batch).Scan(&n)
			if err != nil {
				return total, err
			}
			total += n
			if n < int64(batch) {
				break
			}
		}
	}
	return total, nil
}
