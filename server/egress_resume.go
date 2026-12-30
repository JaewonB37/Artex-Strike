package server

// 대상 연속 도달 불가의 「백오프 자동 재시도」(v0.12.19).
//
// v0.12.18의 차단기는 일시 중지하면 영영 멈춰 작업이 버려졌다. 이 파일은 일시 중지를 백오프로 바꾼다:
// 5m → 15m → 30m → 60m → 120m(상한), 시간이 되면 자동 재개하고 실패 창을 0으로 해 다시 시도.
// 여전히 도달 불가면 다시 일시 중지하고 다음 단계로. 사용자의 수동 일시 중지/계속이 박자를 가져가며
// 백오프 단계를 초기화.

import (
	"fmt"
	"log"
	"time"
)

var egressResumeBackoff = []time.Duration{
	5 * time.Minute, 15 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour,
}

// egressResumeDelay는 level번째 백오프의 대기 시간을 반환(level은 1부터, 넘으면 마지막 단계).
func egressResumeDelay(level int) time.Duration {
	if level < 1 {
		level = 1
	}
	if level > len(egressResumeBackoff) {
		level = len(egressResumeBackoff)
	}
	return egressResumeBackoff[level-1]
}

type egressResumeState struct {
	timer *time.Timer
	level int
}

// scheduleEgressResume은 작업의 다음 자동 재개를 예약하고 대기 시간과 이번 백오프 단계를 반환.
// 같은 작업의 반복 일시 중지는 timer 하나만 남기며 단계는 계속 오른다.
func (s *Server) scheduleEgressResume(taskID string) (time.Duration, int) {
	if s == nil || taskID == "" {
		return 0, 0
	}
	s.egressMu.Lock()
	if s.egressResume == nil {
		s.egressResume = map[string]*egressResumeState{}
	}
	st := s.egressResume[taskID]
	if st == nil {
		if len(s.egressResume) >= 512 {
			for k, old := range s.egressResume {
				if old.timer != nil {
					old.timer.Stop()
				}
				delete(s.egressResume, k)
				break
			}
		}
		st = &egressResumeState{}
		s.egressResume[taskID] = st
	}
	st.level++
	if st.timer != nil {
		st.timer.Stop()
	}
	delay := egressResumeDelay(st.level)
	level := st.level
	st.timer = time.AfterFunc(delay, func() { s.fireEgressResume(taskID, level) })
	s.egressMu.Unlock()
	log.Printf("[egress] task %s 일시 중지됨, %s 후 자동 복구(%d번째 백오프)", taskID, delay, level)
	return delay, level
}

// fireEgressResume은 시간이 되면 작업 재개. 작업이 종료 상태, 사람이 재개/중지했거나 삭제되면 이번 재개 포기.
func (s *Server) fireEgressResume(taskID string, level int) {
	s.egressMu.Lock()
	st := s.egressResume[taskID]
	if st == nil || st.level != level {
		s.egressMu.Unlock()
		return
	}
	st.timer = nil
	s.egressMu.Unlock()

	t, ok := s.m.Task(taskID)
	if !ok {
		s.cancelEgressResume(taskID)
		return
	}
	lc := t.lifecycleSnapshot()
	if isTerminalStatus(lc.Status) || !lc.Paused {
		// 이미 끝났거나 사용자가 수동 재개/중지: 플랫폼은 더 개입하지 않고 백오프 단계 초기화.
		s.cancelEgressResume(taskID)
		return
	}
	s.engine.ForgetEgress(taskID) // 실패 창을 0으로 해 대상에게 깨끗한 관찰 기간을 줌
	if _, err := s.applyTaskControlWithCause(t, "resume", nil); err != nil {
		log.Printf("[egress] task %s 자동 복구 실패(%d번째 백오프): %v", taskID, level, err)
		s.cancelEgressResume(taskID)
		return
	}
	log.Printf("[egress] task %s 자동 복구됨(%d번째 백오프), 대상 재시도", taskID, level)
	s.engine.EmitSystemActivity(t, fmt.Sprintf(
		"대상 연속 도달 불가 차단: 백오프에 따라 자동 복구하고 대상을 재시도함(%d번째, 쿨다운 %s). 여전히 도달 불가하면 다음 백오프 뒤 다시 재시도.",
		level, egressResumeDelay(level).Round(time.Second)))
}

// cancelEgressResume은 작업의 자동 재개를 멈추고 비움(사용자 수동 제어/작업 종료/종료 처리).
func (s *Server) cancelEgressResume(taskID string) {
	if s == nil || taskID == "" {
		return
	}
	s.egressMu.Lock()
	if st := s.egressResume[taskID]; st != nil {
		if st.timer != nil {
			st.timer.Stop()
		}
		delete(s.egressResume, taskID)
	}
	s.egressMu.Unlock()
}

// stopAllEgressResumes는 Server.Close 때 모든 백오프 timer를 멈춰 DB를 닫은 뒤 콜백이 돌지 않게 함.
func (s *Server) stopAllEgressResumes() {
	if s == nil {
		return
	}
	s.egressMu.Lock()
	for id, st := range s.egressResume {
		if st.timer != nil {
			st.timer.Stop()
		}
		delete(s.egressResume, id)
	}
	s.egressMu.Unlock()
}
