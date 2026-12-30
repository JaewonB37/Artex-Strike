package server

// 자율 추진(Autopilot): 버튼 하나로 작업을 시스템에 맡겨 완료까지 스스로 밀고 가게 함.
//
// 다리 셋(설계는 계획 파일 / docs):
//  1. (공개판은 승인을 자동 통과시키지 않음: 승인 게이트와 차단 규칙은 그대로이며, 프롬프트는 agent에게 사람 승인이 필요한 동작을 우회하라고 요구)
//  2. 정체 감시견: 이 파일이 60s마다 「자율 추진 중」 작업을 훑어, 오래 진전이 없으면 planner를 깨워 재계획,
//     계속 진전이 없으면 deadline을 연장(횟수는 DB 저장, 상한 있음)
//  3. 완료 우선: auto_finish의 idle/coverage 판정은 autopilot 작업에 적용 안 함(auto_finish.go 참조),
//     goal_met만 자연 마무리. auto_rounds(비용 강한 상한)와 timeout(연장 소진)은 억제 없이 그대로 마무리.
//
// 핵심 사실(함정 주의):
//   - engine.LastActivity는 planner 심박(≥600s 한 라운드)에 갱신되므로 정체 판정에 못 쓴다.
//     여기서는 「그래프의 사실/취약점 수」를 진행 지문으로 쓴다(auto_finish의 idle 기준과 동일).
//   - 정체 깨움은 독립 trigger kind(autopilot_stall)를 써야 하며 hint 재사용 불가 —
//     hint는 freshDirection이 새 방향으로 보고 idle 카운트를 초기화해 마무리 판정을 오염시킨다.
//   - 억제한 마무리 원인은 Task에서 지우고 이번 라운드가 계획을 계속하게 해야 한다. 아니면 plannerLoop이
//     「대기 마무리 있음」 분기에서 무조건 return해 작업 전체가 멈춘다.

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/chu0119/pojun/db"
)

const (
	settingAutopilotDefault       = "autopilot_default"
	settingAutopilotStallMinutes  = "autopilot_stall_minutes"
	settingAutopilotMaxExtensions = "autopilot_max_extensions"

	defaultAutopilotStallMinutes = 8
	// v0.6.12: 기본 10(원래 2). relentless 모드의 의미는 「할 일이 있는 한 계속」이며, deadline 연장 횟수가
	// 2에 머물면 긴 작업이 중간에 timeout으로 거둬진다. 상한은 여전히 ExtendTaskDeadline이 지키며
	// 설정 페이지에서 0–10으로 조정.
	defaultAutopilotMaxExtensions = 10

	// 연장 한 번은 최소 15분. 원래 예산의 절반만큼 연장. 1회 상한 6시간으로 밤새 늘어나는 것 방지.
	autopilotExtendFloor = 15 * time.Minute
	autopilotExtendCap   = 6 * time.Hour

	// 연속 몇 번의 정체 깨움에 진전이 없으면 예산 연장 한 번을 발동할지.
	autopilotNudgesBeforeExtend = 2
)

type autopilotConfig struct {
	Default       bool
	StallMinutes  int
	MaxExtensions int
}

// autopilotConfigFromPG는 전역 설정을 읽어 안전 범위로 조임. DB 읽기 실패는 기본값이며
// 설정 조회 실패로 감시견이 멈춰서는 안 된다.
func autopilotConfigFromPG(pg *db.DB) autopilotConfig {
	c := autopilotConfig{
		Default:       true,
		StallMinutes:  defaultAutopilotStallMinutes,
		MaxExtensions: defaultAutopilotMaxExtensions,
	}
	if pg == nil {
		return c
	}
	// 기본 끔(issue #147): 새 작업의 자율 추진은 명시적으로 켜거나(작업 페이지 스위치) 설정 페이지에서
	// 기본 켬으로 명시해야 함. 예전의 fallback true는 DB 쪽 `autopilot DEFAULT false`의 실제 동작과
	// 안 맞았고 설정 페이지가 「기본 켜짐」을 보여 순전히 오도였다.
	c.Default = pg.GetBool(settingAutopilotDefault, false)
	if n, ok := settingInt(pg, settingAutopilotStallMinutes); ok {
		c.StallMinutes = clampInt(n, 3, 120)
	}
	if n, ok := settingInt(pg, settingAutopilotMaxExtensions); ok {
		c.MaxExtensions = clampInt(n, 0, 10)
	}
	return c
}

// autopilotTrack은 작업 하나의 감시견 메모리 상태(재시작 시 초기화, 허용 가능).
type autopilotTrack struct {
	lastProgressAt time.Time
	lastNudgeAt    time.Time
	nudges         int
	baseline       int64 // facts+findings 지문
}

// trackFor는 작업의 감시견 상태를 가져오거나 만든다(tick 고루틴만 접근해 추가 잠금 불필요).
func (e *Engine) trackFor(taskID string) *autopilotTrack {
	v, _ := e.autoTrack.LoadOrStore(taskID, &autopilotTrack{})
	return v.(*autopilotTrack)
}

// startAutopilotLoop는 감시견을 시작. 프로세스에 하나이며 server의 s.ctx를 따라 종료.
func (e *Engine) startAutopilotLoop(ctx context.Context) {
	const tick = 60 * time.Second
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			e.autopilotTick(now)
		}
	}
}

// autopilotTick은 완전한 훑기 한 번. now 주입 가능, 단위 테스트 용이.
func (e *Engine) autopilotTick(now time.Time) {
	pg := e.m.pg
	if pg == nil {
		return
	}
	states, err := pg.AutopilotTaskStates()
	if err != nil {
		log.Printf("[autopilot] 작업 스캔 실패: %v", err)
		return
	}
	cfg := autopilotConfigFromPG(pg)
	stall := time.Duration(cfg.StallMinutes) * time.Minute

	for id, st := range states {
		t, ok := e.m.Task(id)
		if !ok || t == nil || !t.AutopilotEnabled() {
			e.autoTrack.Delete(id)
			continue
		}
		// 예산이 절반 아래로 남으면 **미리** 연장: 실행 중 run의 TaskClock은 시작 시 스냅샷이라, 시한이 된
		// 뒤의 연장은 이미 MaxDuration이 0 근처로 조여진 worker를 살리지 못한다(그대로 마무리에 들어감).
		// 미리 연장 횟수도 autopilot_extensions가 지킨다.
		// v0.7.6: 문턱을 10%에서 50%로, 1회 연장을 절반 예산에서 전체 예산으로 — 30분 작업이 15분마다 실행 중
		// 긴 체인을 끊어 「실행 타임아웃(exhausted)」이 대량 발생함을 실측.
		if st.Unmet() && cfg.MaxExtensions > 0 && t.TimeoutSeconds > 0 {
			if dl := e.taskDeadline(t); dl > 0 {
				budget := time.Duration(t.TimeoutSeconds) * time.Second
				if time.Until(time.Unix(dl, 0)) < budget/2 {
					e.tryAutopilotExtend(t, cfg)
				}
			}
		}
		// v0.6.23: 실행 중 의도/LLM 호출이 있어도 일괄 건너뛰지 않음 — 느린 모델이나 멈춘 worker는 오래
		// 「실행 중이나 기록 0」일 수 있고, 옛 로직은 정체로 판정하지 않아 UI에서 작업이 영원히 멈춰 보였다
		// (전달 점검 실측: 무료 모델에서 의도 둘이 20분 넘게 새 기록 0, 새 디스패치 없음).
		// 이제: 실행 중이 없으면 stall 창으로 판정. 있으면 창을 2배로 넓혀(nmap급 긴 스캔 존중) planner가
		// 정세를 읽기만 하고 보충 디스패치/교정하며 worker는 끊지 않음.
		if !e.Started(id) || e.IsDeleting(id) || e.isSettling(id) {
			continue
		}
		// 정체 감시견은 일시 중지/대기 작업을 건너뜀(내부판 v0.12.69 장점, 6차 A13): 중지 중에는 정체 활동과
		// autopilot_events를 쓰지 않음(아니면 재개 후 가짜 정체 이력이 남음).
		if t.lifecycleSnapshot().Paused {
			continue
		}
		inflight := e.inflightCount(id) > 0 || e.ActiveLLMCalls(id) > 0
		if !st.Unmet() { // 목표 전부 달성: 감시견 퇴장
			e.autoTrack.Delete(id)
			continue
		}
		// 진행 지문 = 사실 + 취약점 + 자산. 사실 수만으로는 「되풀이/쪼개기」로 부풀릴 수 있고, 새 자산과 새
		// 취약점이 진짜 진전(v0.7.0).
		progress := st.Facts + st.Findings + st.Assets
		tr := e.trackFor(id)
		if tr.lastProgressAt.IsZero() || progress > tr.baseline {
			tr.baseline = progress
			tr.lastProgressAt = now
			tr.nudges = 0
			continue
		}
		if now.Sub(tr.lastProgressAt) < stall {
			continue
		}
		// v0.6.23: worker 실행 중에는 정체 창을 2배로 — 실행 중인 긴 스캔을 오판하지 않음.
		// 그러나 「실행 중인데 창 둘을 넘게 기록 0」은 헛돌거나 멈춘 것이므로 planner를 깨워야 함.
		if inflight && now.Sub(tr.lastProgressAt) < 2*stall {
			continue
		}
		if !tr.lastNudgeAt.IsZero() && now.Sub(tr.lastNudgeAt) < stall {
			continue // 쿨다운: 정체 창 하나에 한 번만 깨움
		}

		detail := fmt.Sprintf("%d분 동안 새 사실/새 취약점/새 자산이 없으며 목표가 아직 전부 달성되지 않았습니다(%d/%d). 즉시 다음 단계를 배정하거나 방향을 바꾸세요. 「탐색 완료/정보 부족」으로 끝내는 것은 금지입니다.",
			int(now.Sub(tr.lastProgressAt).Minutes()), st.GoalsMet, st.GoalsTotal)
		if inflight {
			detail = fmt.Sprintf("%d분 동안 새 사실/새 취약점/새 자산이 없으며(worker는 실행 중이나 기록된 산출이 없음) 목표가 아직 전부 달성되지 않았습니다(%d/%d). 실행 중 의도가 헛도는지 확인하세요: 즉시 방향을 보충하거나 실행 중 의도를 교정하거나 다음 단계를 배정하세요. 「탐색 완료/정보 부족」으로 끝내는 것은 금지입니다.",
				int(now.Sub(tr.lastProgressAt).Minutes()), st.GoalsMet, st.GoalsTotal)
		}
		t.NotifyAutopilotStall(detail)
		tr.lastNudgeAt = now
		tr.nudges++
		_ = pg.InsertAutopilotEvent(id, "stall_nudge", detail)
		e.emitActivity(t, db.Activity{Worker: "autopilot", Kind: "text",
			Summary: "자율 추진: 정체 감지, planner를 깨워 재계획함"})
		log.Printf("[autopilot] task %s 정체 %s 진전 없음 → planner 깨움(%d번째)",
			id, now.Sub(tr.lastProgressAt).Round(time.Minute), tr.nudges)

		// 계속 깨워도 진전 없음 → 예산 연장(상한 있음, 횟수 DB 저장, 1회 상한).
		if tr.nudges >= autopilotNudgesBeforeExtend {
			if e.tryAutopilotExtend(t, cfg) {
				tr.lastProgressAt = now // 새 예산에 온전한 창 하나를 줌
				tr.nudges = 0
			}
		}
	}
}

// tryAutopilotExtend는 작업의 절대 deadline을 뒤로 미룬다. true는 연장했음.
//
// 「시간 예산이 있고 deadline이 찍힌」 작업에만 적용: deadline 없는 작업은 원래 타임아웃이 없어 연장 불필요.
// 횟수는 DB의 autopilot_extensions가 지켜 재시작을 거쳐도 무한 연장되지 않는다.
func (e *Engine) tryAutopilotExtend(t *Task, cfg autopilotConfig) bool {
	if t == nil || cfg.MaxExtensions <= 0 || t.TimeoutSeconds <= 0 {
		return false
	}
	old := e.taskDeadline(t)
	if old <= 0 {
		return false
	}
	// v0.7.6: 작업 예산 전체만큼 연장(옛 구현은 절반). 절반 예산은 긴 체인 한 번의 중간만 덮어 작업이
	// 곧 다시 시한에 닿는다. 전체 예산이면 리필 후 worker가 악용 체인을 끝낼 온전한 창을 갖는다.
	ext := time.Duration(t.TimeoutSeconds) * time.Second
	if ext < autopilotExtendFloor {
		ext = autopilotExtendFloor
	}
	if ext > autopilotExtendCap {
		ext = autopilotExtendCap
	}
	id, err := parseTaskID(t.ID)
	if err != nil {
		return false
	}
	dl, used, ok, err := e.m.pg.ExtendTaskDeadline(id, int(ext.Seconds()), cfg.MaxExtensions)
	if err != nil {
		log.Printf("[autopilot] task %s deadline 연장 실패: %v", t.ID, err)
		return false
	}
	if !ok {
		return false
	}
	e.deadline.Store(t.ID, dl.Unix())
	t.updateLifecycle(func(s *taskLifecycleState) { s.DeadlineAt = dl.Unix() })
	detail := fmt.Sprintf("목표 미달성이고 연속으로 진전이 없어 deadline을 자동으로 %s 연장(%d/%d번째) → %s",
		ext.Round(time.Minute), used, cfg.MaxExtensions, dl.Format("15:04:05"))
	_ = e.m.pg.InsertAutopilotEvent(t.ID, "deadline_extended", detail)
	e.emitActivity(t, db.Activity{Worker: "autopilot", Kind: "text", Summary: "자율 추진: " + detail})
	log.Printf("[autopilot] task %s %s", t.ID, detail)
	return true
}

// suppressAutopilotSettle은 어떤 마무리 원인을 자율 추진이 억제해야 하는지 판단.
// 「진전 없음」류 판정(auto_idle / auto_coverage)만 억제. goal_met /
// timeout(연장 소진) / manual_finish / auto_rounds는 그대로.
// auto_rounds는 비용 강한 상한(내부판 #106 실측: 목표 달성 불가에 deadline 없는 autopilot 작업이
// 4시간, 약 8억 input token을 돌고도 자연 종료 안 함 — 이를 약한 제약으로 계속 억제하면 작업이
// LLM을 무한히 태운다. 상한을 아예 없애려면 auto_finish_max_rounds를 0으로).
func suppressAutopilotSettle(t *Task, reason string) bool {
	if t == nil || !t.AutopilotEnabled() {
		return false
	}
	if reason == "manual_finish" {
		// 사람의 명시적 종료(내부판 v0.12.66 장점): 운영자의 마무리 지시는 자율 추진이 억제하지 않음.
		// 아니면 목표가 외부 조건에 막힐 때 작업이 영원히 종료되지 않고 LLM을 무한히 태운다.
		return false
	}
	switch reason {
	case "auto_idle", "auto_coverage":
		return true
	}
	return false
}
