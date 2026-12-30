package server

import (
	"database/sql"
	"fmt"
	"log"
	"strconv"
	"time"
)

// 빈 보고서 보충 작성(v0.4.63: 시작 스캔 + 상주 순찰).
//
// 운영에서 두 번 겪음: reporter가 보고서를 쓰는 중에 백엔드가 재시작(원클릭 업데이트/배포)돼 세션이 끊기고
// finding의 보고서가 비어 남음 — 작업 #5의 finding#24가 그랬다(로그 「실행 중단: 백엔드 프로세스
// 종료 중. 모델 출력 단계에서 멈춤」). 트리거 방식 reporter는 report_finding 그 순간에만 대기열에 들어가고
// 재시작 뒤에는 이 취약점에 보고서가 빠진 것을 아무도 기억 못 한다. 실행 중 reporter 붕괴/모델 빈 답도 빈 채로 남음.
//
// 시작 45초 후 한 번 훑고 이후 15분마다 한 라운드: 「보고서가 비고 작업이 삭제 안 됐으며 생성 20분 초과」
// finding을 하나씩 새 세션으로 reporter를 다시 깨움. 같은 finding은 지수 백오프(1/2/4/8h)로
// 깨우고 최대 reportRecoverMaxTries번(settings에 횟수와 마지막 시간 기록), 재시작 폭풍의 도배를 피함.
// 초과하면 자동 재시도를 멈추고 한 번 경보(v0.4.63).

// reportRecoverMaxTries는 finding 하나의 자동 보충 작성 시도 상한.
const reportRecoverMaxTries = 6

func (s *Server) recoverEmptyFindingReports() {
	if s.m == nil || s.m.pg == nil {
		return
	}
	// 엔진이 작업을 복구하고 스케줄러가 준비되길 기다려 시작 단계와 자원을 다투지 않음. Shutdown이 ctx를 취소하면 즉시 종료.
	select {
	case <-s.ctx.Done():
		return
	case <-time.After(45 * time.Second):
	}
	for {
		s.recoverEmptyReportsOnce()
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(15 * time.Minute):
			// 상주 순찰: 시작 때만 보충하지 않음 — reporter가 실행 중 붕괴, 모델 빈 답, 사용자의 보고서 삭제가 있을 수 있어
			// 15분마다 대비(같은 finding은 1시간 안에 다시 안 깨움).
		}
	}
}

func (s *Server) recoverEmptyReportsOnce() {
	rows, err := s.m.pg.Query(`
SELECT f.id, f.node_id, f.severity, left(f.name, 80), f.task_id
FROM findings f JOIN tasks t ON t.id = f.task_id
WHERE length(f.report) = 0 AND t.deleted_at IS NULL
  AND f.created_at > now() - interval '7 days'
  -- 「정말로 끊긴」 것만 보완: 20분 이내의 새 취약점은 트리거형 reporter가 작성 중일 수 있으니 중복 깨우지 않음
  AND f.created_at < now() - interval '20 minutes'
ORDER BY f.created_at DESC LIMIT 20`)
	if err != nil {
		log.Printf("[reporter] 빈 보고서 보완 작성: 조회 실패: %v", err)
		return
	}
	type item struct {
		findingID int64
		// nodeID는 NULL일 수 있음: 탐색 노드가 삭제되면 findings.node_id가 비워짐(ON DELETE SET NULL).
		// 이런 취약점도 보고서는 보충해야 하며 깨울 때 노드 ID만 안 넘김.
		nodeID   sql.NullInt64
		taskID   int64
		severity string
		name     string
	}
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.findingID, &it.nodeID, &it.severity, &it.name, &it.taskID); err != nil {
			log.Printf("[reporter] 빈 보고서 보완 작성: 행 스캔 실패: %v", err)
			continue
		}
		items = append(items, it)
	}
	_ = rows.Close()
	triggered := 0
	for _, it := range items {
		nodeID := it.nodeID.Int64
		key := fmt.Sprintf("report_recover_%d", it.findingID)
		triesKey := fmt.Sprintf("report_recover_tries_%d", it.findingID)
		tries := 0
		if v, ok, _ := s.m.pg.GetSetting(triesKey); ok {
			tries, _ = strconv.Atoi(v)
		}
		// v0.4.63: 시도 상한 + 지수 백오프. 운영 실측(finding#143): LLM 설정이 고장 난 동안
		// 매시간 한 번씩 깨워 연속 약 20회가 모두 token 낭비였고 모델이 고쳐지자 스스로 보충했다.
		// 6회 상한 + 1/2/4/8h 백오프. 초과하면 자동 보충을 멈추고 한 번 경보해 사람에게 넘김.
		if tries >= reportRecoverMaxTries {
			if tries == reportRecoverMaxTries {
				log.Printf("[reporter] finding #%d 자동 보완 작성이 상한 %d회에 도달, 자동 재시도 중지(보고서가 여전히 비어 있음, 모델 설정을 수동 점검하거나 직접 보완 작성하세요)", it.findingID, tries)
				_ = s.m.pg.SetSetting(triesKey, strconv.Itoa(tries+1)) // 한 번만 경보
			}
			continue
		}
		backoff := time.Hour << uint(min(tries, 3)) // 1h → 2h → 4h → 8h 상한
		if v, ok, _ := s.m.pg.GetSetting(key); ok {
			if ts, err := strconv.ParseInt(v, 10, 64); err == nil && time.Since(time.Unix(ts, 0)) < backoff {
				continue
			}
		}
		_ = s.m.pg.SetSetting(key, strconv.FormatInt(time.Now().Unix(), 10))
		_ = s.m.pg.SetSetting(triesKey, strconv.Itoa(tries+1))
		where := fmt.Sprintf("finding #%d", it.findingID)
		if nodeID > 0 {
			where = fmt.Sprintf("finding #%d, 탐색 노드 %d", it.findingID, nodeID)
		}
		msg := fmt.Sprintf("【보고서 보완 작성】취약점 %s(%s)의 보고서가 여전히 비어 있음 — 지난 작성이 중단됨(백엔드 재시작/세션 크래시)."+
			"기존 증거/트래픽을 확인하고 update_finding_report(finding_id=%d, report=<완전한 Markdown>)을 호출해 작성을 완료하세요;"+
			"증거가 부족해도 작성을 완료하고 「미검증 범위」에 사실대로 표기하세요.",
			it.severity, where, it.findingID)
		triggered++
		log.Printf("[reporter] 빈 보고서 보완 작성: finding #%d(node %d)", it.findingID, nodeID)
		// 공개판 StartTriggeredRun은 findingNodeID 인자가 없음: finding 앵커는 이미 message에 적혀 있고
		// （update_finding_report는 finding_id만 인식) 트리거 방식 reporter는 finding_id로 작성하면 된다.
		s.StartTriggeredRun("reporter", fmt.Sprintf("보고서 보완 작성 · finding#%d", it.findingID), msg, it.taskID, false, "", "")
	}
	if len(items) > 0 {
		log.Printf("[reporter] 빈 보고서 순찰: 후보 %d건, 이번 깨움 %d건", len(items), triggered)
	}
}
