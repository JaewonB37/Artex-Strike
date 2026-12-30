package agent

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
)

// 증분 없음 자동 마무리(idle-stop): worker가 연속 여러 라운드 동안 아무것도 기록하지 않으면
// 실경과 시간 예산이 소진되어 강제로 끊기기를 기다리지 않고 이번 run을 능동적으로 끝낸다.
//
// ## 왜 필요한가
//
// 현재 구조는 「목표 한정 → 시간 제한 → 시간이 되면 강제 요약 → planner가 다시 배정」이다. 이 구조에는
// 실측으로 드러난 문제가 세 가지 있다:
//
//  1. **마무리가 수동적이다**: worker는 「이제 손을 떼야 한다」는 것은 모르고 「시간이 다 됐으니 빨리 써야 한다」는 것만 안다.
//     운영 환경 실측으로 인텐트 summary는 평균 737자, 최장 2267자다. 가진 것을 모두 쏟아내는데,
//     마감이 그렇게 하도록 강제하기 때문이다.
//  2. **소진이 완료보다 훨씬 많다**: 운영 환경의 인텐트 종료 상태 분포는 done 18 / exhausted 99 /
//     blocked 82다. exhausted가 done의 5.5배이니, 절대다수의 탐지는 **끊긴 것**이지
//     끝까지 수행된 것이 아니다.
//  3. **연속 체인의 양성 피드백**: planner가 exhausted를 볼 때의 지시는 「돌파 직전에 예산으로 끊김 →
//     『지난 진행 상황에 이어 계속』을 배정」이다. 그런데 「돌파 직전」은 planner가 판단하고, planner가 볼 수 있는 것은
//     summary 한 문장과 trace뿐이다. summary가 길수록 planner는 「거의 다 됐으니 한 번 더
//     기회를 주자」고 느낀다. 긴 summary → 재배정 → 더 긴 인텐트 → 더 긴 summary.
//
// 운영 환경에서 3세대 연속 체인을 실측했다: #635 → #578 → #660. 요약은 「백엔드 재시작으로 두 번
// 중단된 #635/#578에 이어 ZStack 관리 API 자격 증명이라는 핵심 체인을 계속 공략(#635는 지난 라운드에 이미
// 56라운드/28분까지 진행)」이라고 말하고 있었다.
//
// ## 판단 기준: 시간이 아니라 산출률
//
// 마무리 판단 기준으로 시간이 아니라 「연속 N라운드 동안 fact/asset/finding을 하나도 기록하지 않음」을 쓴다.
// 시간은 노이즈다. worker가 10라운드 연속 같은 포트들을 스캔하고 기록하지 않으면 산출이 없는 것이다. 반면
// 매 라운드 새 자산을 기록하는 worker라면 30분을 꽉 채워 돌아도 잘라서는 안 된다.
//
// 산출률은 「이 방향에 아직 가치가 있는가」와 직접 대응하지만, 시간은 그렇지 않다.
//
// ## 어느 훅에 거는가(2026-10-21 수정)
//
// 원래는 **Stop** hook에만 걸었고, 주석에는 「harness.HookRunner.Stop은 매
// assistant 턴 뒤에 호출된다」고 적혀 있었다. **이 전제는 틀렸다**. SDK는 실제로
// `len(toolUses) == 0`(모델이 그 라운드에 도구를 하나도 호출하지 않음)일 때만 Stop을 호출한다
// (harness/query.go:466). 그래서:
//
//	계속 일하는 worker(매 라운드 도구 호출) → Stop이 영원히 호출되지 않음
//	→ 공회전 판단 기준이 유명무실
//
// 운영 환경 실측: 작업 5의 인텐트 5개가 34~58라운드를 돌면서 **한 번도 기록하지 않았는데도** 끝내
// 종료되지 않았고, journal에 「증분 없음 자동 종료」는 한 건도 없었다.
//
// 이제는 **두 곳 모두에 건다**:
//   - **PreToolUse**(harness/tools.go:78, 도구 호출마다 직전에 호출됨): 주 판단 기준.
//     임계값에 도달하면 **이번 도구 호출을 막고** 「확인된 내용을 기록하고 손을 떼라」를
//     모델에 돌려준다(steer_work의 교정 메커니즘과 같은 패턴: block=true + message).
//     계속 일하는 worker가 거치는 길이 바로 이쪽이므로 확실히 멈출 수 있다.
//   - **Stop**(모델이 그 라운드에 도구를 호출하지 않았을 때): 유지하며, 「모델이 그냥 말만 하려는」 상황을 커버한다.
//
// ## 왜 「깊이 우선」에 영향을 주지 않는가
//
// 깊이 우선(가치 높은 진입점을 찾으면 깊게 뚫음)과 「시간 제한」은 정면으로 충돌한다. 여기의
// 판단 기준은 이 충돌을 우회한다. **그 방향이 더 이상 산출하지 않을 때만 거둔다**. 계속 산출하는
// worker는 이 메커니즘에 끊기지 않는다. 깊이 탐색은 영향을 받지 않고, 끊기는 것은 공회전뿐이다.

// idleStopDefaults는 증분 없음 마무리의 기본 파라미터다.
const (
	// idleStopRounds는 「몇 라운드 연속 기록이 없으면 종료하는가」이다.
	//
	// 3라운드의 유래: worker의 정상 리듬은 「탐지 → 기록 → 탐지 → 기록」이다. 가끔
	// 1-2라운드 탐지만 하고 기록하지 않는 것은 정상이다(예: 다단계 익스플로잇 체인의 중간 단계를 준비 중).
	// 3라운드 연속 아무 기록이 없으면 그 방향은 경계에 닿았거나 빗나갔다고 대체로 판정할 수 있다.
	//
	// 1로 하지 않는 이유: 한 라운드 기록이 없는 것은 너무 흔해서(기록 전에 결론을 먼저 정리해야 함) 정상 worker를 잘못 죽인다.
	// 5로 하지 않는 이유: 실측상 공회전하는 worker는 5라운드에 LLM 시간을 몇 분이나 태울 수 있는데, 그 시간은
	// 쓸 만한 산출을 전혀 만들지 않는다.
	idleStopRounds = 3

	// idleStopMinElapsed는 「최소 얼마나 돌아야 증분 없음 종료를 허용하는가」이다.
	//
	// 존재 이유: worker가 막 시작한 처음 몇 라운드는 준비 작업(작업 디렉터리 생성, 이전
	// 사실 읽기, 대상 정보 가져오기)일 수 있어 이 라운드들에 기록이 없는 것은 정상이다. 출발 유예 기간을 주어
	// 시작하자마자 공회전으로 판정되는 것을 막는다. v0.4.105부터 기준선은 300s다. 가치 점수가 높은 방향은
	// 동적으로 연장되고, 가치가 낮은 방향은 여전히 3라운드에 먼저 SOFT_WARN할 수 있으므로 유예 기간을 줄여 시간을 벌지 않는다.
	idleStopMinElapsed = 5 * time.Minute

	// idleStopPreventRounds는 「안내 후에도 기록이 없을 때」 얼마나 지나야 실제로 종료하는가이다.
	//
	// nudge 라운드 수와 분리했다(issue #2의 핵심 요구). 3라운드 기록이 없으면 먼저 안내하고(모델에 기록할
	// 기회 제공), 안내 후 2라운드를 더 준다. 그래도 기록이 없으면 이번 라운드를 끝낸다. 예전처럼 도구
	// 호출마다 blocked되면서도 run은 끝나지 않아 모델이 hook과 라운드마다 논쟁하며 token을 태우는 일이 없도록 한다(운영 환경 실측:
	// 단일 인텐트가 「연속 20라운드」까지 차단된 뒤에야 끝났고, journal에 종료 로그가 2583건 있었다).
	idleStopPreventRounds = 5

	// v0.4.105 가치 점수 임계값(P1-2). 가치 점수는 「최근 도구 행동의 산출 기대치」이지
	// 모델의 자기 진술이 아니다. 기록/심층 검증/고가치 자산 적중은 가점, 도구 실패/연속 공회전은 감쇠.
	//
	//   score >= 2.0 → 임계값을 3에서 5라운드로 연장(깊게 파는 중이니 시간을 준다)
	//   score >= 5.0 → 임계값을 7라운드로 연장(고가치 체인이니 돌파 직전에 끊지 않는다)
	//   실패율 >= 60% 이고 score < 1.0 → 임계값을 2라운드로 단축(도구/환경이 망가지는 중이니 먼저 거둔다)
	idleStopValueExtend  = 2.0
	idleStopValueHigh    = 5.0
	idleStopValueLow     = 1.0
	idleStopLowFailRatio = 0.6
	idleStopLowFailMin   = 3
	idleStopHighRounds   = 5
	idleStopMaxRounds    = 7
)

// idleStopper는 worker run 한 번 안에서 「연속으로 기록이 없는 라운드 수」를 추적하고, 임계값에 이르면 종료를 요구한다.
//
// 집계 기준: **Stop 콜백 한 번을 한 라운드로 센다**. Stop은 매 assistant 턴 뒤에 호출되므로
// 한 라운드 ≈ 「모델 사고 + 도구 호출 한 묶음」 한 번이다.
type idleStopper struct {
	// writes는 이 run의 기록 카운터를 가리킨다(ToolSet.Writes의 출처).
	writes func() WriteCounts

	// rounds는 연속으로 기록이 없는 라운드 수다.
	rounds int
	// lastWrites는 직전에 본 기록 총량으로, 「이번 라운드에 증가분이 있는지」 판단하는 데 쓴다.
	lastWrites int
	// start는 이 run의 시작점으로, 출발 유예 기간에 쓴다.
	start time.Time
	// stopped는 이미 종료를 요구했는지 표시한다(한 번만 요구).
	stopped bool
	// nudged는 「기록하고 손을 떼라」는 안내를 이미 했는지 기록한다. 한 번 안내한 뒤에도 멈추지 않으면
	// 그다음에 실제로 종료한다. idleStopHooks.nudged와 같은 일을 센 두 벌의 카운트이며, stopper
	// 쪽의 것은 「기록이 생기면 초기화」에 쓴다(회복 후 다시 한 번 안내할 수 있게 함).
	nudged bool
	// nudgedRound는 첫 nudge 시점의 rounds 스냅샷이다. 같은 라운드의 동시 도구 호출(assistant 턴
	// 하나가 tool_use를 여러 개 내는 것은 정상이며 권장되는 행동)은 차례로 PreToolUse의 nudge/prevent
	// 분기에 들어간다. prevent는 **nudge 이후 최소 한 라운드가 더 진행되었을 것을 추가로 요구**해야 한다. 그러지 않으면 두 번째 도구 호출이
	// 「첫 안내」에서 곧바로 「이미 여러 번 안내함, 이번 라운드 종료」로 건너뛰어 worker가 기록할 기회도 없이 종료된다
	// (issue #8 실측: 확인된 RCE 결과를 기록하던 라운드가 이렇게 끊겨 결과가 영구히 유실됨).
	nudgedRound int
	// mu는 동시 접근을 보호한다(Stop이 도구 실행과 동시에 일어날 수 있음).
	mu sync.Mutex
	// reason은 종료 이유를 기록하며, 로그/DB 저장에 쓴다.
	reason string
	// value는 이 run의 가치 점수(v0.4.105)로, 공회전 임계값을 연장할지 단축할지 결정한다.
	value valueTracker
}

// valueTracker는 최근 도구 행동을 감쇠가 있는 가치 점수로 환산한다.
//
// 모델이 무엇을 말했는지는 일부러 보지 않고(모델은 "곧 돌파한다"고 자칭할 수 있음) 대조 가능한 신호만 본다:
//   - 기록: record_fact / report_finding / save_evidence / insert_assets
//   - 심층 검증: audit_finding, verification_strategy가 있는 finding
//   - 고가치 적중: 고권한/데이터 플레인/민감 포트의 자산 또는 진입점
//   - 도구 성공률: 연속 실패는 환경/경로가 망가지고 있다는 뜻이므로 token을 더 태우는 것은 의미가 없다.
//
// 점수는 도구를 실행할 때마다 10% 감쇠하므로(observe 내부) 총산출이 아니라 "최근의 산출 기대치"를
// 측정한다.
type valueTracker struct {
	score         float64
	success       int
	failure       int
	depthProgress int
	highValueHits int
}

func (v *valueTracker) observe(name string, input []byte, isErr bool) {
	v.decay()
	if isErr {
		v.failure++
		v.score -= 0.6
	} else {
		v.success++
		v.score += 0.05
		switch name {
		case "record_fact":
			v.score += 1.2
		case "report_finding":
			v.score += 2.4
			low := strings.ToLower(string(input))
			if strings.Contains(low, "critical") || strings.Contains(low, `"high"`) {
				v.score += 0.8
			}
			if strings.Contains(low, "verification_strategy") {
				v.score += 0.8
				v.depthProgress++
			}
		case "save_evidence":
			v.score += 0.9
		case "insert_assets":
			v.score += 0.7
			if n := highValueAssetHits(input); n > 0 {
				v.score += float64(n) * 0.4
				v.highValueHits += n
			}
		case "audit_finding":
			v.score += 2.5
			v.depthProgress++
		case "search_experience":
			v.score += 0.5
		case "http_request", "session_login", "Bash", "WebFetch":
			v.score += 0.1
		case "graph_overview", "list_facts", "list_findings", "node_detail", "get_worker_output", "get_worker_trace":
			v.score += 0.05
		}
		// 탐지 입력에 고권한/데이터 플레인 진입점이 나오면 약간의 양성 신호를 준다. "새 적중"의 처음
		// 5회에만 가점한다. 그러지 않으면 같은 admin 경로들을 반복 스캔하면서 키워드로 가치 점수를 끌어올려, 하필
		// 가장 먼저 거둬야 할 공회전 스캔을 보호하게 된다.
		if v.highValueHits < 5 && name != "insert_assets" && name != "report_finding" && inputHighValue(string(input)) {
			v.score += 0.4
			v.highValueHits++
		}
	}
	if v.score < 0 {
		v.score = 0
	}
	if v.score > 20 {
		v.score = 20
	}
}

func (v *valueTracker) decay() { v.score *= 0.9 }

func (v *valueTracker) failRatio() float64 {
	total := v.success + v.failure
	if total == 0 {
		return 0
	}
	return float64(v.failure) / float64(total)
}

// highValueAssetHits는 insert_assets 입력 인자에서 고가치 자산(고권한/데이터 플레인/민감 포트)을 센다.
func highValueAssetHits(input []byte) int {
	low := strings.ToLower(string(input))
	if !inputHighValue(low) {
		return 0
	}
	if strings.Contains(low, "admin") || strings.Contains(low, "manage") ||
		strings.Contains(low, "export") || strings.Contains(low, "upload") {
		return 2
	}
	return 1
}

func inputHighValue(input string) bool {
	low := strings.ToLower(input)
	for _, kw := range []string{
		"admin", "manage", "internal", "export", "upload", "token", "jwt",
		"secret", "actuator", "swagger", "graphql", "debug", "/api/",
		":3306", ":6379", ":9200", ":27017", ":8080", ":8443",
	} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

func newIdleStopper(writes func() WriteCounts) *idleStopper {
	return &idleStopper{writes: writes, start: time.Now()}
}

// check는 이번 라운드 상황을 기록하고, 필요하면 prevent=true를 반환해 종료를 요구한다.
//
// messages 인자는 쓰지 않는다. 판단 기준은 기록 증가분만 보고 모델이 한 말은 보지 않는다. 텍스트를 보면 두 가지
// 폐해가 있다. 모델이 스스로 「탐색을 다 마쳤다」고 선언해 판단 기준을 속일 수 있고, 진지하게
// 다단계 익스플로잇 체인을 진행하는 worker는 말이 많아 「아직 산출 중」으로 오판된다.
//
// 「한 라운드」의 기준: **도구 실행 한 번**(PreToolUse 통과 → PostToolUse가 1회 기록).
// 초기 버전은 「한 라운드」를 assistant 턴으로 정의했지만, SDK는 「그 라운드에 도구를 호출하지 않았을」 때만
// Stop을 호출하므로 그 기준은 계속 일하는 worker에서 영원히 진행되지 않는다(파일 머리 주석 참고).
func (s *idleStopper) check() (prevent bool, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// 먼저 새 기록이 있는지 본다. 있으면 0으로 초기화한다(이번 라운드는 산출이 있었음).
	if s.refreshLocked() {
		return false, ""
	}
	// 이번 라운드가 지나갔으므로 카운트 +1.
	s.rounds++
	s.value.decay()
	// 출발 유예 기간 안에는 종료하지 않는다.
	if time.Since(s.start) < idleStopMinElapsed {
		return false, ""
	}
	if s.rounds < s.thresholdLocked() {
		return false, ""
	}
	// 이미 임계값에 도달한 적이 있음: 계속 prevent를 반환한다.
	if s.stopped {
		return true, s.reason
	}
	s.stopped = true
	s.reason = s.reasonLocked()
	return true, s.reason
}

// peek는 「지금 이미 종료해야 할 만큼 공회전 중인가」를 판단하며 **카운트를 진행시키지 않는다**.
//
// peek를 따로 두는 이유: check()의 의미는 「호출 즉시 한 라운드 진행」이다(Stop 경로는 이것으로
// 진행). 그런데 PreToolUse도 도구 실행 직전에 호출된다. 여기서도 check()를 쓰면
// 같은 라운드가 두 번 진행되어(PreToolUse 한 번, 이어지는 Stop 한 번) 임계값이
// 「연속 3라운드」에서 「연속 1.5라운드」로 줄어든다. 너무 공격적이라 기록을 준비 중인 worker를 잘못 죽인다.
func (s *idleStopper) peek() (prevent bool, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refreshLocked() {
		return false, ""
	}
	if s.stopped {
		return true, s.reason
	}
	if time.Since(s.start) < idleStopMinElapsed {
		return false, ""
	}
	if s.rounds < s.thresholdLocked() {
		return false, ""
	}
	return true, s.reasonLocked()
}

// advance는 한 라운드가 지나갔음을 기록한다(도구 실행 한 번).
//
// 카운트는 PostToolUse가 진행시킨다. **매 라운드 도구를 호출하는 worker**가 거치는 유일한 경로다.
// Stop 경로에는 별도의 진행이 한 번 있다(check 참고). 둘은 상호 배타적이다. 한 턴은 도구를 호출했거나
// (PostToolUse가 진행, Stop은 호출되지 않음) 호출하지 않았거나(Stop이 진행) 둘 중 하나라 중복 집계되지 않는다.
func (s *idleStopper) advance() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refreshLocked() {
		// 이번 라운드에 산출 있음 → refreshLocked가 이미 0으로 초기화했으므로 +1하지 않는다.
		return
	}
	s.rounds++
}

// observeTool은 도구 실행 한 번의 산출 신호(성공/실패, 기록, 심층 검증, 고가치 적중)를 기록한다.
// rounds와 분리되어 있다. 기록류 도구도 관찰하지만 공회전 카운트는 진행시키지 않는다.
func (s *idleStopper) observeTool(name string, input []byte, isErr bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.value.observe(name, input, isErr)
}

// thresholdLocked는 가치 점수에 따라 「몇 라운드 연속 기록이 없어야 SOFT_WARN에 들어가는가」를 결정한다.
// 고가치 방향은 동적으로 연장하고, 도구가 계속 실패하는 저가치 방향은 단축한다. 호출 측이 s.mu를 보유한다.
func (s *idleStopper) thresholdLocked() int {
	th := idleStopRounds
	switch {
	case s.value.score >= idleStopValueHigh:
		th = idleStopMaxRounds
	case s.value.score >= idleStopValueExtend:
		th = idleStopHighRounds
	}
	if s.value.failure >= idleStopLowFailMin && s.value.failRatio() >= idleStopLowFailRatio && s.value.score < idleStopValueLow {
		if th > 2 {
			th = 2
		}
	}
	return th
}

// preventRoundsLocked는 「안내 후에도 기록 없음」일 때 실제 종료하는 라운드다. 고가치 방향이 연장되면
// prevent도 함께 뒤로 밀려야 한다(최소 nudge+2). 그러지 않으면 nudge와 종료가 같은 라운드에 떨어진다.
func (s *idleStopper) preventRoundsLocked() int {
	if th := s.thresholdLocked(); th+2 > idleStopPreventRounds {
		return th + 2
	}
	return idleStopPreventRounds
}

func (s *idleStopper) reasonLocked() string {
	return fmt.Sprintf("연속 %d라운드 기록 없음(이번 라운드 기록 %d건, 산출률 0; 가치 점수 %.1f, 도구 성공 %d/실패 %d, 심층 %d, 고가치 적중 %d)",
		s.rounds, s.totalLocked(), s.value.score, s.value.success, s.value.failure, s.value.depthProgress, s.value.highValueHits)
}

// refreshLocked는 새 기록이 있으면 카운트를 0으로 초기화하고 「이번 라운드에 산출이 있었는지」를 반환한다.
// 호출 측은 반드시 s.mu를 보유해야 한다.
func (s *idleStopper) refreshLocked() bool {
	total := s.totalLocked()
	if total > s.lastWrites {
		s.lastWrites = total
		s.rounds = 0
		s.stopped = false
		s.nudged = false
		s.nudgedRound = 0
		return true
	}
	return false
}

// totalLocked는 현재 누적 기록 수를 읽는다. 호출 측은 반드시 s.mu를 보유해야 한다.
func (s *idleStopper) totalLocked() int {
	if s.writes == nil {
		return 0
	}
	return s.writes().Total()
}

// markNudged는 이번 nudge 시점의 rounds 스냅샷을 기록한다(호출 측이 idleStopHooks.mu 보유).
func (s *idleStopper) markNudged() {
	s.mu.Lock()
	s.nudgedRound = s.rounds
	s.mu.Unlock()
}

// advancedSinceNudge는 nudge 이후 도구 실행이 최소 한 라운드 더 진행되었는지 판단한다.
// 같은 라운드에서 동시에 나간 다른 도구 호출은 rounds가 그대로이므로 반드시 안내 단계에 머물러야 하며,
// 곧바로 종료로 격상되어서는 안 된다.
func (s *idleStopper) advancedSinceNudge() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rounds > s.nudgedRound
}

// currentRounds / preventRounds는 동시성에 안전한 읽기 전용 스냅샷이다(PreToolUse와 PostToolUse가
// 동시에 실행될 수 있어 s.rounds를 직접 읽으면 advance와 경쟁한다).
func (s *idleStopper) currentRounds() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rounds
}

func (s *idleStopper) preventRounds() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.preventRoundsLocked()
}

// idleStopHooks는 idleStopper를 harness의 hook 체인에 건다.
//
// **옆에서 관찰 + 종료 요청**의 조합이다:
//   - PreToolUse/PostToolUse: 그대로 inner에 전달한다(로그 계층은 차단하지 않음).
//   - Stop: inner의 Stop 이후 검사한다. inner가 멈추기로 하면 멈추고, inner에 의견이 없는데
//     산출률이 0이 되면 종료를 요구한다.
//
// 순서: 먼저 inner에 전달하고 나서 판단한다. inner는 차단 통제(guard)이므로 멈추라고 하면 반드시 멈춰야 한다.
// inner가 통과시켰고 이번 라운드에 실제로 산출이 없을 때만 「종료」 요구를 덧붙인다.
//
// ## 왜 바로 prevent하지 않고 blocking을 쓰는가
//
// harness의 Stop hook에는 두 가지 반환이 있다:
//   - prevent=true → run을 즉시 종료한다. 모델은 **기록할 기회가 없다**.
//   - blocking=[]string → SDK가 이 문자열들을 user 메시지로 주입하고 모델이 **한 라운드 더 돈다**.
//
// 여기서 필요한 것은 후자다. worker가 중간에 공회전으로 판정될 때 「찾아냈지만 아직
// 기록하지 않은」 것을 잔뜩 들고 있을 수 있다. 바로 prevent하면 그것을 모두 버리게 되고, 그것이야말로 진짜 낭비다. 그래서 흐름은:
//
//	1번째 발동 → blocking: 모델에 「이 방향에서는 새로운 것이 나오지 않으니 확인된 내용을 기록하고
//	                 한 문장으로 요약한 뒤 손을 떼라」고 알린다
//	2번째 발동 → prevent: 모델이 이미 요약을 내놓고도 멈추려 하지 않으면 실제로 종료한다
//
// stopHookActive 메커니즘이 무한 루프를 막는다. SDK는 blocking을 주입한 뒤 stopHookActive를
// 설정하고, 실제 도구 턴이 한 번 발생해야 해제한다.
type idleStopHooks struct {
	inner harness.HookRunner
	stop  *idleStopper
	// cancel은 이 run의 context를 취소한다(v0.4.62). 안내 후에도 기록이 없을 때 이것으로 실제 종료한다.
	// PreToolUse의 block은 도구 호출 한 번만 막을 뿐 run은 계속되어 모델이 라운드마다 논쟁한다.
	cancel func(err error)
	// onStop은 한 번 호출되며(종료 이유 포함) 로그/DB 저장에 쓴다.
	onStop func(reason string)
	// nudged는 blocking 안내를 이미 했는지 기록한다(안내한 뒤에만 prevent를 허용).
	nudged bool
	// mu는 nudged를 보호한다(Stop이 동시에 호출될 수 있음).
	mu sync.Mutex
}

// PreToolUse는 공회전 판단 기준의 **주 연결 지점**이다. SDK는 도구 실행마다 직전에 이것을 호출하지만
// (harness/tools.go:78), Stop은 「그 라운드에 도구를 호출하지 않았을」 때만 호출한다.
//
// 임계값에 도달하면 이번 도구 호출을 막고 「확인된 결과를 기록한 뒤 손을 떼라」를
// 도구 결과로 모델에 돌려준다(block=true + message, steer_work 교정과 같은
// 패턴). 모델은 이를 받은 뒤 record_fact / report_finding / insert_assets로
// 성과를 기록할 수 있다. 이 셋은 이 훅을 **거치지 않는다**(일반 도구 호출이지만 기록 자체가
// 카운트를 0으로 되돌린다).
//
// 첫 차단은 안내이고, 모델이 그래도 멈추지 않으면(계속 도구를 호출하면서 여전히 기록 0) 두 번째에 실제로 종료한다.
func (h *idleStopHooks) PreToolUse(ctx context.Context, name string, input []byte) (bool, string, []byte) {
	// 기록류 도구는 바로 통과시킨다. worker가 성과를 DB에 저장하려는 순간 막는 것 = 성과를 버리는 것.
	if idleStopWriteTools[name] {
		if h.inner != nil {
			return h.inner.PreToolUse(ctx, name, input)
		}
		return false, "", nil
	}
	// inner(guard 통제 체인)를 먼저 거친다. 공회전 판단 기준이 차단 규칙을 우회해서는 안 된다.
	if h.inner != nil {
		if block, msg, updated := h.inner.PreToolUse(ctx, name, input); block {
			return block, msg, updated
		}
	}
	prevent, reason := h.stop.peek()
	if !prevent {
		return false, "", nil
	}
	// prevent 상태에서도 읽기 전용 컨텍스트 도구는 통과시킨다. 마무리 정리에는 증거/사실을 되짚어 봐야 정확히 쓸 수 있다(
	// idleStopReadonlyTools 주석 참고). guard 통제 체인은 그대로 거치므로 차단 규칙은 우회되지 않는다.
	if idleStopReadonlyTools[name] {
		if h.inner != nil {
			if block, msg, updated := h.inner.PreToolUse(ctx, name, input); block {
				return block, msg, updated
			}
		}
		return false, "", nil
	}
	h.mu.Lock()
	alreadyNudged := h.nudged
	h.nudged = true
	h.mu.Unlock()
	if !alreadyNudged {
		// 첫 번째: 이번 도구 호출을 막고 모델에 기록하고 손을 떼라고 안내한다(아직 성과를 저장할 기회가 있음).
		// nudge 시점의 rounds 스냅샷을 기록한다. 같은 라운드에서 동시에 나간 다른 tool_use는 반드시 안내 단계에 머물러야 한다.
		h.stop.markNudged()
		return true, idleStopMessage, nil
	}
	// 안내 후에도 기록 없음: idleStopPreventRounds 라운드의 기회를 더 주고, 시점이 되면 run context를 취소해
	// 실제로 종료한다(block은 도구 호출 한 번만 막으므로 cancel하지 않으면 모델이 라운드마다 hook과 논쟁한다).
	// **nudge 이후 반드시 도구 실행이 최소 한 라운드 진행되어야** 종료를 허용한다. 같은 라운드에서 동시 호출된 나머지
	// tool_use가 곧바로 종료로 건너뛰어서는 안 된다(issue #8).
	if h.stop.currentRounds() >= h.stop.preventRounds() && h.stop.advancedSinceNudge() {
		// 먼저 이유를 기록하고(로그/DB 저장 가능) 그다음 run context를 취소한다. cancel이 없으면
		// 차단만 하는 것으로 퇴화하며, Stop hook의 prevent 경로가 폴백으로 종료한다.
		if h.onStop != nil {
			h.onStop(reason)
		}
		if h.cancel != nil {
			h.cancel(AbortIdleStop)
		}
		return true, idleStopMessage + " (여러 번 안내했으나 마무리하지 않아 이번 라운드를 여기서 종료합니다)", nil
	}
	return true, idleStopMessage + " (즉시 기록하고 도구 호출을 멈추세요. 계속하면 이번 라운드가 종료됩니다)", nil
}

// PostToolUse는 「한 라운드」 카운트를 진행시킨다. 도구 실행 한 번 = 한 라운드.
//
// PreToolUse가 아니라 여기에 두는 이유: PreToolUse가 통과시킨 뒤에도 도구는 **실패할 수 있다**(명령
// 오류, 네트워크 불통). 그것도 「이번 라운드 산출 없음」이므로 세어야 한다. PostToolUse에 두면
// 성공한 도구 호출과 실패한 도구 호출을 모두 셀 수 있다.
func (h *idleStopHooks) PostToolUse(ctx context.Context, name string, input, result []byte, isErr bool) {
	if h.inner != nil {
		h.inner.PostToolUse(ctx, name, input, result, isErr)
	}
	// 가치 점수를 먼저 기록한다. 기록류 도구는 공회전 카운트를 진행시키지 않지만 그 산출 신호는 가치 점수에 반영해야 한다.
	h.stop.observeTool(name, input, isErr)
	// 기록류 도구는 카운트를 진행시키지 않는다(종료 동작이기 때문. idleStopWriteTools 설명 참고).
	if idleStopWriteTools[name] {
		return
	}
	// 도구 실행 한 번 = 한 라운드, 카운트를 진행시킨다.
	//
	// 여기서 진행시키는 이유: PreToolUse는 판단(peek)만 하고, Stop은 「그 라운드에 도구를 호출하지 않았을」
	// 때만 호출된다. 계속 일하는 worker가 거치는 길은 바로 「매 라운드 도구 호출」이다. 이 worker의
	// 라운드 카운트는 PostToolUse만 진행시킬 수 있으며, 그러지 않으면 카운트가 영원히 0에 머물러 공회전 판단 기준이 성립하지 않는다.
	h.stop.advance()
}

func (h *idleStopHooks) Stop(ctx context.Context, messages []llm.Message) (bool, []string, string) {
	if h.inner != nil {
		prevent, blocking, msg := h.inner.Stop(ctx, messages)
		if prevent {
			return prevent, blocking, msg
		}
	}
	prevent, reason := h.stop.check()
	if !prevent {
		return false, nil, ""
	}
	h.mu.Lock()
	alreadyNudged := h.nudged
	h.nudged = true
	rounds := h.stop.currentRounds()
	h.mu.Unlock()
	if !alreadyNudged {
		// 첫 발동: 모델에 확인된 결과를 기록할 기회를 한 번 준다.
		return false, []string{idleStopMessage}, ""
	}
	// 안내 후에도 기록 없음: prevent 라운드에 이르러야 실제로 종료한다(이르지 않았으면 알리기만 해서 Stop 경로가
	// PreToolUse보다 먼저 끊는 것을 막는다). prevent 라운드는 가치 점수에 따라 동적으로 뒤로 밀린다.
	if rounds < h.stop.preventRounds() {
		return false, []string{idleStopMessage + " (즉시 기록하고 도구 호출을 멈추세요. 계속하면 이번 라운드가 종료됩니다)"}, ""
	}
	if h.onStop != nil {
		h.onStop(reason)
	}
	return true, nil, reason
}

// wrapIdleStop은 idleStopper를 기존 hook 체인 바깥에 씌운다.
func wrapIdleStop(inner harness.HookRunner, writes func() WriteCounts, onStop func(string), cancel ...func(error)) *idleStopHooks {
	h := &idleStopHooks{inner: inner, stop: newIdleStopper(writes), onStop: onStop}
	if len(cancel) > 0 {
		h.cancel = cancel[0]
	}
	return h
}

// idleStopWriteTools는 「기록류」 도구다. 탐지 동작이 아니라 **종료 동작**이다.
//
// 공회전 판단 기준에 참여하지 않는 이유:
//   - 절대 막아서는 안 된다. worker가 성과를 잔뜩 모아 record_fact로 기록하려는 순간 막는 것 =
//     성과를 모두 버리는 것이며, 공회전보다 더 나쁘다.
//   - 카운트를 진행시키지 않는다. 기록하면 writes가 늘어 카운트는 refreshLocked가 자연히 0으로 초기화한다.
//     여기서 한 번 더 진행시키면 「산출이 있던」 한 라운드를 두 라운드로 세는 셈이 된다.
var idleStopWriteTools = map[string]bool{
	"record_fact":    true,
	"insert_assets":  true,
	"report_finding": true,
	// save_evidence: 증거 첨부=구체적 발견이 있다는 뜻(스크린샷/데이터 샘플/로그)이고, 마무리 동작이므로
	// 절대 막아서는 안 된다. 기록으로 집계하면 「무언가를 찾으면 먼저 증거를 저장」하는 것도 공회전 카운트를 초기화한다.
	"save_evidence": true,
}

// idleStopReadonlyTools: prevent 상태에서도 통과시키는 **읽기 전용** 컨텍스트 도구(내부 버전 v0.12.55와
// 같은 감사). 공회전 마무리의 본뜻은 「모델이 확인된 결과를 정리해 기록하도록 몰아가는 것」이다. 그런데 정리해 기록하기
// 전에 모델은 증거/사실/trace를 되짚어 봐야 정확히 쓸 수 있다. 읽기 전용 도구까지 함께 막으면 「눈먼 마무리」가 된다.
// 모델이 컨텍스트를 얻지 못함 → 쓰지 못함 → 빈손으로 종료, 보고서는 컨텍스트를 잃고 성사율이 떨어진다
// (Kali 포렌식: 정리성 조회 약 150회가 이 hook에 차단됨). 읽기 전용 호출은 새로운
// 네트워크 행동/실행 부작용을 만들지 않으므로 통과시켜도 공회전 판단 기준은 바뀌지 않는다. PostToolUse는 그대로 라운드를 진행시키고
// preventRounds에 이르면 여전히 강제 종료하므로 무한 논쟁은 없다.
var idleStopReadonlyTools = map[string]bool{
	"list_facts":               true,
	"list_findings":            true,
	"list_assets":              true,
	"list_untested_assets":     true,
	"node_detail":              true,
	"graph_overview":           true,
	"get_worker_trace":         true,
	"search_all_worker_traces": true,
	"get_worker_output":        true,
	"traffic_get":              true,
	"traffic_search":           true,
	"search_vulns":             true,
	"get_vuln":                 true,
	"get_poc":                  true,
	"get_task_graph":           true,
	"search_tools":             true,
	"search_experience":        true,
	"read_output":              true,
	// 내부 버전 v0.12.58 화이트리스트 보완(B3 장점 도입): 작업 수준 읽기 전용 뷰와 콜드 영역 펼치기.
	// prevent 상태의 정리성 마무리에 자주 필요하며, 빠지면 맹목적으로 차단된다.
	"list_task_findings":     true,
	"get_task_node_detail":   true,
	"search_recent_critical": true,
	"get_finding_traffic":    true,
	"list_artifacts":         true,
	"list_goals":             true,
	"expand_digest":          true,
	"list_skills":            true,
}

// idleStopMessage는 종료 시 모델에 주는 설명이다.
//
// 「왜 거두는가」를 분명히 말하는 것이 중요하다. 모델이 「예산 소진으로 종료됨」을 보면 벌을 받는다고 여겨
// 아직 검증하지 않은 것까지 결론으로 쓰려는 경향이 생긴다. 「이 방향에는 새 산출이 없으니 확인된 내용을
// 기록하고 멈춰라」를 보면 확인된 것을 올바르게 갈무리한다.
const idleStopMessage = "이번 라운드는 여러 라운드 연속으로 아무것도 기록하지 않았습니다 — 이 방향에서는 당분간 새로운 것을 찾을 수 없습니다. 즉시 도구 호출을 멈추고 마무리로 전환하세요:\n\n" +
	"1. **이미 확인된** 결과를 기록합니다(이 네 가지 모두 산출이며, 기록하면 카운트가 초기화됩니다):\n" +
	"   - 결론/관찰/배제 → record_fact(**부정적 결과도 포함**: 「X를 테스트했고 Y는 없었으며 현상은 Z」도 하나의 사실입니다)\n" +
	"   - 새 자산 → insert_assets; 확인된 취약점 → report_finding; 현장 증거 → save_evidence\n" +
	"2. 기록을 마친 뒤 무엇을 알아냈고 어디서 막혔는지 한 문장의 일반 텍스트로 요약하고 이번 라운드를 끝냅니다.\n\n" +
	"3. 이번 라운드에 이미 고가치 검증 결과(critical/high, audit 통과, 데이터 샘플 확보)가 있다면 **먼저 report_finding + save_evidence, 그다음 record_fact**를 하세요 — 텍스트 요약만 남기면 저장된 것이 아닙니다.\n\n" +
	"이것은 벌칙이 아니라 성과를 저장할 기회입니다 — 이미 기록된 내용은 모두 보존됩니다. 「산출」을 위해 검증되지 않은 추측을 사실로 쓰지 마세요."

// logIdleStop은 종료 로그를 한 건 기록한다(형식을 통일해 사후 집계가 쉽도록).
func logIdleStop(worker string, taskID int64, intentID int64, reason string) {
	log.Printf("[worker %s] task %d intent #%d 증분 없음 자동 종료: %s", worker, taskID, intentID, reason)
}

// summarizeWriteDelta는 한 라운드의 기록 증가분을 설명한다(디버깅/로그용).
func summarizeWriteDelta(cur, prev WriteCounts) string {
	return fmt.Sprintf("사실+%d 자산+%d 취약점+%d",
		cur.Facts-prev.Facts, cur.Assets-prev.Assets, cur.Findings-prev.Findings)
}

// idleStopStateText는 planner에게 보여 주는 한 문장 설명이다(인텐트의 중지 이유에 기록).
//
// planner는 이것으로 두 종류의 exhausted를 구분한다:
//   - 「실경과 시간에 끊김」(명확한 다음 단계가 있고 시간만 없었음)
//   - 「경계에 도달」(그 방향 자체에 더 이상 아무것도 없음)
//
// 이 둘은 planner의 의사결정에서 정반대다. 섞이면 「같은 방향을 계속 재배정」하게 된다.
func idleStopStateText(reason string) string {
	return strings.TrimSpace(reason)
}
