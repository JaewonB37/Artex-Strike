package db

// 의도 정체 감지(v0.12.80, 의도 정체 워치독의 데이터 계층).
//
// 「공회전」의 원인 중 하나: running 의도가 LLM 멈춤/반복 재시도에 빠지면 회수 장치가 전혀 없다
// (운영 실측: running 정체 33건, 다수가 tool_calls=0인 채 3~15h). 워치독은 기존 장부에서
// 최근 진전을 도출한다(새 기록 없음):
//   최근 진전 = max(llm_usage.ts, tool_usage.ts) (intent_id 기준),
//   기록이 한 번도 없으면 exploration_nodes.updated_at(가져간 시각)으로 대신한다.
// 정체가 임계값 초과 → 경고 활동 + steer 알림. 의도 임대와 직교한다(임대가 켜져 있으면 임대 우선).

import (
	"time"
)

// StalledIntent는 「running이지만 오랫동안 진전이 없는」 의도다.
type StalledIntent struct {
	IntentID      int64
	ExplorationID int64
	TaskID        int64
	LastProgress  time.Time
}

// StalledRunningIntents는 state=running이고 최근 진전이 cutoff보다 이른 의도를 반환한다.
// 큰 테이블의 작은 집합(running 의도는 보통 수십 건)만 보고 ANY($1)로 집계해 max를 구한다 —
// intent_id에 인덱스가 없을 때의 전체 스캔 상관 서브쿼리를 피한다.
func (d *DB) StalledRunningIntents(cutoff time.Time) ([]StalledIntent, error) {
	type row struct {
		id, expID, taskID int64
		updatedAt         time.Time
	}
	rows, err := d.Query(`
SELECT n.id, n.exploration_id, COALESCE(t.id, 0), n.updated_at
FROM exploration_nodes n
LEFT JOIN tasks t ON t.exploration_id = n.exploration_id
WHERE n.kind='intent' AND n.state='running'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []row
	ids := make([]int64, 0, 64)
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.expID, &r.taskID, &r.updatedAt); err != nil {
			return nil, err
		}
		list = append(list, r)
		ids = append(ids, r.id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, nil
	}
	lastLLM := map[int64]time.Time{}
	lastTool := map[int64]time.Time{}
	if r2, err := d.Query(`SELECT intent_id, max(ts) FROM llm_usage WHERE intent_id = ANY($1) GROUP BY intent_id`, ids); err != nil {
		return nil, err
	} else {
		for r2.Next() {
			var id int64
			var ts time.Time
			if err := r2.Scan(&id, &ts); err != nil {
				_ = r2.Close()
				return nil, err
			}
			lastLLM[id] = ts
		}
		_ = r2.Close()
	}
	if r3, err := d.Query(`SELECT intent_id, max(ts) FROM tool_usage WHERE intent_id = ANY($1) GROUP BY intent_id`, ids); err != nil {
		return nil, err
	} else {
		for r3.Next() {
			var id int64
			var ts time.Time
			if err := r3.Scan(&id, &ts); err != nil {
				_ = r3.Close()
				return nil, err
			}
			lastTool[id] = ts
		}
		_ = r3.Close()
	}
	out := make([]StalledIntent, 0, 8)
	for _, r := range list {
		last := r.updatedAt
		if t := lastLLM[r.id]; t.After(last) {
			last = t
		}
		if t := lastTool[r.id]; t.After(last) {
			last = t
		}
		if last.Before(cutoff) {
			out = append(out, StalledIntent{IntentID: r.id, ExplorationID: r.expID, TaskID: r.taskID, LastProgress: last})
		}
	}
	return out, nil
}
