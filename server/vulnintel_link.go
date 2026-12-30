// 자산 그래프 연동의 server 쪽 배선: vulnintel 동기화 완료 후 새 CVE의 자산 지문 적중을
// hint 형태로 영향받는 작업의 탐색 그래프에 건다. manager.go에 섞지 않고 독립 파일.
package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/chu0119/pojun/db"
	"github.com/chu0119/pojun/vulnintel"
)

// linkVulnIntelAssets runs after each vulnintel sync pass: newly synced CVEs
// are matched against service assets' technology fingerprints; every affected
// task gets ONE hint per asset (aggregated CVE list), linked (anchored) to the
// asset so the planner reads it next round and the lineage is explicit.
// Best-effort: errors are logged, never fatal to the sync.
func (m *Manager) linkVulnIntelAssets() {
	m.mu.RLock()
	vi := m.vulnintel
	m.mu.RUnlock()
	if vi == nil {
		return
	}
	ctx := context.Background()
	since := time.Now().Add(-7 * 24 * time.Hour) // 증분 창과 겹쳐 누락 방지
	res, err := vi.LinkAssetsToVulns(ctx, since)
	if err != nil {
		log.Printf("[vulnintel] 자산 연동 쿼리 실패: %v", err)
		return
	}
	if len(res.Matches) == 0 {
		return
	}
	// task → asset → matches 집계. exploration id는 일괄로 가져옴.
	perTask := map[int64]map[int64][]vulnintel.AssetVulnMatch{}
	taskIDs := []int64{}
	seenTask := map[int64]bool{}
	for _, mt := range res.Matches {
		if mt.TaskID <= 0 {
			continue
		}
		if !seenTask[mt.TaskID] {
			seenTask[mt.TaskID] = true
			taskIDs = append(taskIDs, mt.TaskID)
		}
		if perTask[mt.TaskID] == nil {
			perTask[mt.TaskID] = map[int64][]vulnintel.AssetVulnMatch{}
		}
		perTask[mt.TaskID][mt.AssetID] = append(perTask[mt.TaskID][mt.AssetID], mt)
	}
	expOf := map[int64]int64{}
	rows, err := m.pg.Query(`SELECT id, exploration_id FROM tasks WHERE id = ANY($1)`, taskIDs)
	if err != nil {
		log.Printf("[vulnintel] 자산 연동 작업 가져오기 실패: %v", err)
		return
	}
	for rows.Next() {
		var id, exp int64
		if err := rows.Scan(&id, &exp); err == nil {
			expOf[id] = exp
		}
	}
	rows.Close()

	added := 0
	for taskID, perAsset := range perTask {
		exp, ok := expOf[taskID]
		if !ok || exp <= 0 {
			continue
		}
		ts := m.pg.Exploration(exp)
		// 디바운스: 6h마다 동기화 한 라운드라 같은 자산에 반복 적중 — 최근 24h의 hint에
		// 같은 자산 구간("资产(id=N)")이 있으면 더 안 검. hint 수는 작업별 통제 가능(상한 500).
		recent, err := ts.ListByKind(db.KindHint, 500)
		if err != nil {
			log.Printf("[vulnintel] 작업 %d hint 읽기 실패(디바운스 건너뜀): %v", taskID, err)
			recent = nil
		}
		alerted := map[int64]bool{}
		day := time.Now().Add(-24 * time.Hour)
		for _, n := range recent {
			var p struct {
				Text string `json:"text"`
			}
			_ = json.Unmarshal(n.Payload, &p)
			if !strings.HasPrefix(p.Text, intelHintPrefix) {
				continue
			}
			if !n.CreatedAt.IsZero() && n.CreatedAt.Before(day) {
				continue
			}
			for _, mt := range res.Matches {
				if strings.Contains(p.Text, assetTag(mt.AssetID)) {
					alerted[mt.AssetID] = true
				}
			}
		}
		for assetID, ms := range perAsset {
			if alerted[assetID] {
				continue
			}
			text := intelHintPrefix + vulnintel.FormatHint(ms, assetID)
			// "human" 작성자 = 플랫폼 주입 안내이며 UI 수동 add_hint와 같은 출처로 보임.
			if _, err := ts.AddNode(db.KindHint, map[string]any{"text": text}, 0, "active", "human", []int64{assetID}); err != nil {
				log.Printf("[vulnintel] 작업 %d에 정보 hint 걸기 실패: %v", taskID, err)
				continue
			}
			added++
		}
	}
	log.Printf("[vulnintel] 자산 연동: 자산 %d개 일치, hint %d건 걸림(작업 %d개)",
		res.MatchedAssets, added, len(perTask))
}

// intelHintPrefix는 연동 hint의 중복 판정 접두(FormatHint 본문은 "[情报联动]"으로 시작하며
// 접두를 같은 곳에 붙여 디바운스 매칭이 이를 사용).
const intelHintPrefix = "[정보 연동]"

// assetTag returns the substring FormatHint writes for one asset, used for
// dedup matching against existing hints' text.
func assetTag(assetID int64) string {
	return fmt.Sprintf("자산(id=%d)", assetID)
}
