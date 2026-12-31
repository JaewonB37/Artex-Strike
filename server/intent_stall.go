package server

// 의도 정체 감시견(공학 검토 3차 B2, 내부판 v0.12.80 장점).
//
// 「헛돌기」의 근본 원인 중 하나: running 의도가 LLM 매달림/반복 재시도일 때 【시간 차원】의 회수 장치가
// 없음 — 공개판의 idle_stop은 「연속 기록 0」만 보고(모델이 라운드를 계속 돌면서 아무것도 안 써도 idle로
// 치지 않음), max_turns는 총량 경계다. 감시견이 시간 차원을 보충: 5분마다 running 의도를 훑어 기존
// 원장에서 최근 진전을 추론(db.StalledRunningIntents 참조, 새 기록 0)하고, 정체가 문턱
// (설정 intent_stall_minutes, 기본 120, 0=끔)을 넘으면 →
//   ① 보이는 경고 활동 하나 씀(kind=stall_watchdog, is_error)
//   ② SteerWork로 그 의도에 「먼저 기록하거나 끝내라」 알림
// 같은 의도는 시간당 최대 한 번.
//
// 내부판과 차이: 내부판은 intent_lease_enabled(의도 임대)가 켜지면 이 감시견을 건너뜀.
// 공개판은 임대 장치가 없어 이 감시견이 유일한 시간 차원 대비이며 건너뛰는 분기가 없음.

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"sync"
	"time"

	"github.com/JaewonB37/Artex-Strike/db"
)

const (
	defaultIntentStallMinutes = 120
	intentStallTickInterval   = 5 * time.Minute
	intentStallWarnEvery      = time.Hour

	settingIntentStallMinutes = "intent_stall_minutes"
)

var (
	stallWarnMu sync.Mutex
	stallWarned = map[int64]time.Time{}
)

// intentStallMinutes는 설정을 읽음(0=끔, 상한 1440).
func (e *Engine) intentStallMinutes() int {
	if e == nil || e.m == nil || e.m.pg == nil {
		return 0
	}
	if v, ok, err := e.m.pg.GetSetting(settingIntentStallMinutes); err == nil && ok {
		if n, err := strconv.Atoi(v); err == nil {
			if n < 0 {
				return 0
			}
			if n > 1440 {
				return 1440
			}
			return n
		}
	}
	return defaultIntentStallMinutes
}

// startIntentStallLoop 백그라운드 점검(Server.New가 시작).
func (e *Engine) startIntentStallLoop(ctx context.Context) {
	if e == nil {
		return
	}
	t := time.NewTicker(intentStallTickInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			e.intentStallTick(now)
		}
	}
}

// intentStallTick 점검 한 번. 이번에 새로 경고한 의도 수를 반환(테스트용).
func (e *Engine) intentStallTick(now time.Time) int {
	if e == nil || e.m == nil || e.m.pg == nil {
		return 0
	}
	mins := e.intentStallMinutes()
	if mins <= 0 {
		return 0
	}
	cutoff := now.Add(-time.Duration(mins) * time.Minute)
	stalled, err := e.m.pg.StalledRunningIntents(cutoff)
	if err != nil {
		log.Printf("[stall-watchdog] 조회 실패: %v", err)
		return 0
	}
	warnedNow := 0
	for _, s := range stalled {
		stallWarnMu.Lock()
		last, seen := stallWarned[s.IntentID]
		if seen && now.Sub(last) < intentStallWarnEvery {
			stallWarnMu.Unlock()
			continue
		}
		stallWarned[s.IntentID] = now
		stallWarnMu.Unlock()

		since := now.Sub(s.LastProgress)
		summary := fmt.Sprintf("의도 #%d이(가) %s 동안 진전 없음(최근 진전 %s, 임계값 %d분) — 플랫폼 정체 워치독",
			s.IntentID, since.Truncate(time.Minute), s.LastProgress.Format("01-02 15:04"), mins)
		log.Printf("[stall-watchdog] %s", summary)
		// ① 보이는 경고 활동
		if s.ExplorationID > 0 {
			es := e.m.pg.Exploration(s.ExplorationID)
			id := s.IntentID
			if _, err := es.AppendActivity(db.Activity{
				NodeID:  &id,
				Worker:  "system",
				Kind:    "stall_watchdog",
				IsError: true,
				Summary: summary,
				Detail:  "워치독은 알림만 보내고 강제 종료하지 않습니다. kill_work로 중단하거나 자체 기록을 기다릴 수 있습니다.",
			}); err != nil {
				log.Printf("[stall-watchdog] 경고 활동 기록 실패 intent=%d: %v", s.IntentID, err)
			}
		}
		// ② steer 알림(work가 실행 중이 아니면 무시 — 그런 running은 책갈피 잔류이며 기동 정리가 처리)
		if err := e.SteerWork(s.IntentID, "【플랫폼 정체 알림】이 의도는 상당 시간 모델/도구 진전이 없습니다. 확인된 결론을 즉시 기록(record_fact/report_finding)하거나 이 의도를 종료하세요. 같은 실패 방향을 계속 재시도하며 공회전하지 마세요."); err != nil {
			_ = err // work가 실행 중이 아님: 끊지 않음
		}
		warnedNow++
	}
	// 끝난 의도의 알림 기록을 정리(map 무한 증가 방지).
	stallWarnMu.Lock()
	if len(stallWarned) > 512 {
		for id, at := range stallWarned {
			if now.Sub(at) > 2*intentStallWarnEvery {
				delete(stallWarned, id)
			}
		}
	}
	stallWarnMu.Unlock()
	return warnedNow
}

// resetStallWarned 테스트 도우미: 중복 제거 표를 비움.
func resetStallWarned() {
	stallWarnMu.Lock()
	stallWarned = map[int64]time.Time{}
	stallWarnMu.Unlock()
}
