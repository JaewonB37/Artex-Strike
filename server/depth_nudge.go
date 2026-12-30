package server

import (
	"fmt"
	"log"
	"strconv"
	"time"

	"github.com/chu0119/pojun/agent"
	"github.com/chu0119/pojun/db"
)

// 깊이 빈틈 알림(v0.4.63).
//
// 현장 복기(작업 #8): 두 시간에 자산이 34에서 241로 늘었는데 high/critical finding은 여전히 0 —
// planner가 「면 넓히기」는 부지런하나 「검증한 단서를 L3 증거로 뚫기」가 부족. 목표에는
// 「서버 장악 / 데이터 확보 / 권한 획득」이라 적혀 있어 면만 넓혀서는 영원히 달성 못 한다.
//
// 프롬프트만으로는 완전히 제어 못 하므로(약한 모델은 여전히 정찰에 치우침) 엔진 쪽에 결정론 검사를
// 하나 더함: 자산이 이미 많고 고위험 finding이 0이면 planner에게 「새 면 넓히기를 멈추고 검증한 단서
// 1-2개를 골라 뚫으라」는 트리거를 보냄. 작업당 3시간에 최대 한 번으로 도배 방지.
const (
	depthNudgeMinAssets = 50
	depthNudgeThrottle  = 3 * time.Hour
)

// needsDepthNudge는 순수 판정: 자산은 많고 고위험 산출은 0.
func needsDepthNudge(assets, highFindings int) bool {
	return assets >= depthNudgeMinAssets && highFindings == 0
}

// nudgeDepthGaps는 의도가 끝난 뒤 호출(커버리지 알림과 같은 시점).
func (e *Engine) nudgeDepthGaps(t *Task) {
	if e.m.pg == nil || t == nil || t.Store == nil {
		return
	}
	if !e.m.pg.GetBool("depth_nudge_enabled", true) {
		return
	}
	tid := t.ID
	var assets int
	_ = e.m.pg.QueryRow(`SELECT count(*) FROM task_asset_links WHERE task_id=$1`, tid).Scan(&assets)
	var high int
	_ = e.m.pg.QueryRow(`SELECT count(*) FROM findings WHERE task_id=$1 AND severity IN ('critical','high')`, tid).Scan(&high)
	if !needsDepthNudge(assets, high) {
		return
	}
	goals, err := t.Store.ListByKind(db.KindGoal, 1000)
	if err != nil || len(goals) == 0 {
		return
	}
	key := fmt.Sprintf("depth_nudge_%s", tid)
	if v, ok, _ := e.m.pg.GetSetting(key); ok {
		if ts, err := strconv.ParseInt(v, 10, 64); err == nil && time.Since(time.Unix(ts, 0)) < depthNudgeThrottle {
			return
		}
	}
	_ = e.m.pg.SetSetting(key, strconv.FormatInt(time.Now().Unix(), 10))
	msg := fmt.Sprintf("심도 공백: 이 작업에 자산 %d개가 등록되었으나 high/critical 취약점이 여전히 0이며, 목표의 제어/데이터 탈취/권한 획득 어느 것도 L3 증거가 없습니다."+
		"이번 라운드는 **새 면 확장을 멈추고**(새 방향 최대 1건만), 기존의 미인증 접근, 설정 유출, 약한 비밀번호, 객체 스토리지, 디버그/관리 인터페이스 단서에서 1–2개를 골라 뚫으세요:"+
		"데이터 수집 샘플 / 백엔드 로그인 성공 / 명령 반향 / 접근 가능한 업로드 파일 중 하나를 얻어 finding으로 쓰세요(요청-응답 또는 명령 출력 증거 첨부);"+
		"확인된 단서가 모두 정말로 뚫리지 않을 때만 면 확장을 계속할 수 있으며, 먼저 각 단서가 왜 뚫리지 않는지 fact로 설명하세요.", assets)
	t.trigMu.Lock()
	t.pendingTriggers = append(t.pendingTriggers, agent.TriggerEvent{Kind: "depth_gap", Detail: msg})
	t.trigMu.Unlock()
	log.Printf("[depth] task %s 심도 공백 알림: 자산 %d, 고위험 0, 수렴·관통 요구", tid, assets)
	t.Notify()
}
