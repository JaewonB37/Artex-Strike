package agent

// SRC/크라우드 테스트 program profile의 런타임 지원(v0.4.112).
//
// profile은 작업 단위 메타데이터다: 플랫폼/handle, 공개 scope/excluded, 허용된 스캐너,
// 대상 RPS, dry-run/allow_race. 승인 범위를 대신하지 않으며(실제 범위는 여전히
// task_scope/task_constraints가 정한다) 세 가지만 한다:
//   1. program 제약을 planner/worker/mainagent의 system prompt에 렌더링한다;
//   2. 네이티브 HTTP 도구(http_request/session_login)에 X-Bug-Bounty를 주입한다;
//   3. 네이티브 HTTP 도구에 RPS 기준으로 프로세스 내 토큰 버킷 속도 제한을 건다. dry-run은 http_request의
//      상태 변경 메서드를 거부한다(session_login은 여전히 허용한다. 그러지 않으면 로그인 상태를 검증할 수 없다).
//
// Bash/MCP는 이 계층의 하드 속도 제한/하드 차단 범위에 들지 않는다: 통일된 요청 입구가 없어, 절반만 덮는
// “하드 경계”를 만들면 오해를 부른다. 프롬프트가 이 점을 명확히 설명하여 존재하지 않는 보장을 주장하지 않게 한다.

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/chu0119/pojun/db"
)

// ProgramProfileBlock은 program profile 프롬프트 블록을 렌더링한다. profile이 비어 있으면 빈 문자열을 반환하여,
// profile을 설정하지 않은 작업의 프롬프트가 글자 하나 바뀌지 않도록 보장한다.
func ProgramProfileBlock(p *db.ProgramProfile) string {
	if p == nil || p.IsZero() {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n【SRC/크라우드 테스트 Program Profile(작업 수준 메타데이터; 인가 범위를 대체하지 않음)】")
	if p.Platform != "" || p.Handle != "" {
		b.WriteString("\n- Program: ")
		if p.Platform != "" {
			b.WriteString(p.Platform)
		}
		if p.Handle != "" {
			if p.Platform != "" {
				b.WriteString(" / ")
			}
			b.WriteString(p.Handle)
		}
	}
	if p.RPS > 0 {
		b.WriteString(fmt.Sprintf("\n- 대상 속도 상한: %.2f req/s(네이티브 http_request/session_login은 이미 이 값으로 강제 제한; Bash/MCP는 강제 제한을 받지 않으므로 같은 속도로 스스로 지키고 버스트하지 마세요).", p.RPS))
	}
	if p.DryRun {
		b.WriteString("\n- **dry-run**: 읽기 전용 검증만 하고 상태 변경은 실행하지 않습니다. 네이티브 http_request의 POST/PUT/PATCH/DELETE는 거부됩니다(세션 수립용 session_login은 예외). Bash/MCP는 강제 차단 범위 밖이므로 쓰기/삭제/수정을 스스로 피해야 합니다.")
	}
	if p.AllowRace {
		b.WriteString("\n- 이 program은 경쟁/조건 경쟁 유형 검증을 허용합니다. 그래도 요청량을 통제하고 재현 가능한 증거를 남기세요.")
	} else {
		b.WriteString("\n- 경쟁 허용이 선언되지 않음: 동시성 경쟁이나 부작용이 있는 요청의 중복 제출을 일부러 만들지 마세요.")
	}
	if len(p.Scope) > 0 {
		b.WriteString("\n- Program 공개 scope(맥락용일 뿐이며 실제 테스트 가능 범위는 여전히 task_scope 기준):")
		for i, s := range p.Scope {
			if i >= 30 {
				b.WriteString(fmt.Sprintf("\n  - …%d건 더 있음(작업 profile 참조)", len(p.Scope)-i))
				break
			}
			b.WriteString("\n  - " + s)
		}
	}
	if len(p.Excluded) > 0 {
		b.WriteString("\n- **절대 테스트 불가(excluded)**:")
		for i, s := range p.Excluded {
			if i >= 30 {
				b.WriteString(fmt.Sprintf("\n  - …%d건 더 있음(작업 profile 참조)", len(p.Excluded)-i))
				break
			}
			b.WriteString("\n  - " + s)
		}
		b.WriteString("\n  task_scope에 excluded와 일치하는 자산이 있더라도 테스트하거나 그것을 위해 의도를 배정하면 안 됩니다.")
	}
	if len(p.AllowedHosts) > 0 {
		b.WriteString("\n- 네이티브 HTTP 출구 allowlist(host): " + strings.Join(p.AllowedHosts, ", ") +
			". 나열되지 않은 host는 강제로 거부됩니다(Bash/MCP는 강제 경계 밖).")
	}
	if len(p.DeniedHosts) > 0 {
		b.WriteString("\n- 네이티브 HTTP 출구 denylist(host): " + strings.Join(p.DeniedHosts, ", ") +
			". deny가 allow보다 우선하며 일치하면 거부됩니다.")
	}
	if p.WindowStart != "" && p.WindowEnd != "" {
		tz := p.Timezone
		if tz == "" {
			tz = "서버 로컬 시간대"
		}
		b.WriteString(fmt.Sprintf("\n- 테스트 허용 시간 창: %s-%s(%s). 창 밖의 네이티브 HTTP 요청은 거부되며, Bash/MCP는 자율 준수 안내만 합니다.",
			p.WindowStart, p.WindowEnd, tz))
	}
	if p.MaxConcurrent > 0 {
		b.WriteString(fmt.Sprintf("\n- 네이티브 HTTP 동시 실행 상한: %d(초과하면 대기하며 요청을 버리지 않음).", p.MaxConcurrent))
	}
	if len(p.ScannersAllowed) > 0 {
		b.WriteString("\n- 허용된 스캐너/도구 계열: " + strings.Join(p.ScannersAllowed, ", ") +
			". 나열되지 않은 스캐너는 일부러 쓰지 마세요(수동 curl/단일 요청 검증은 이 제한을 받지 않지만 속도와 범위 제약은 여전히 적용).")
	}
	return b.String()
}

// ---- 네이티브 HTTP 출구 하드 경계(P2-4 1차분) ----

// hostMatchesPattern matches an exact host or a leading "*." wildcard. Host is
// already lowercased and port-stripped by the caller.
func hostMatchesPattern(host, pattern string) bool {
	pattern = strings.ToLower(strings.TrimSpace(pattern))
	if pattern == "" {
		return false
	}
	if strings.HasPrefix(pattern, "*.") {
		suffix := strings.TrimPrefix(pattern, "*")
		return strings.HasSuffix(host, suffix)
	}
	return host == pattern
}

func hostInList(host string, list []string) bool {
	for _, p := range list {
		if hostMatchesPattern(host, p) {
			return true
		}
	}
	return false
}

// checkProgramEgress applies the native-HTTP host allow/deny lists and the time
// window. It is called in doHTTP before any request bytes are sent. Empty
// profile fields mean “no restriction”.
func checkProgramEgress(host string, now time.Time, allowed, denied []string, start, end string, loc *time.Location) error {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "" {
		return fmt.Errorf("대상 host가 비어 있습니다")
	}
	if hostInList(host, denied) {
		return fmt.Errorf("대상 host %s이(가) program denylist에 해당해 거부되었습니다(네이티브 HTTP 강제 경계)", host)
	}
	if len(allowed) > 0 && !hostInList(host, allowed) {
		return fmt.Errorf("대상 host %s이(가) program allowlist에 없어 거부되었습니다(네이티브 HTTP 강제 경계)", host)
	}
	if start != "" && end != "" {
		if loc == nil {
			loc = time.Local
		}
		if !inTimeWindow(now.In(loc), start, end) {
			return fmt.Errorf("현재 program이 허용한 테스트 시간 창 %s-%s(%s)이 아니므로 네이티브 HTTP 요청을 거부했습니다", start, end, loc.String())
		}
	}
	return nil
}

// inTimeWindow supports overnight windows (start > end), e.g. 22:00-06:00.
// start == end is treated as all-day.
func inTimeWindow(now time.Time, start, end string) bool {
	st, err1 := time.Parse("15:04", start)
	et, err2 := time.Parse("15:04", end)
	if err1 != nil || err2 != nil {
		return true // 검증 계층이 이미 잘못된 값을 거부했다. 오차단하느니 통과시킨다
	}
	cur := now.Hour()*60 + now.Minute()
	s := st.Hour()*60 + st.Minute()
	e := et.Hour()*60 + et.Minute()
	if s == e {
		return true
	}
	if s < e {
		return cur >= s && cur < e
	}
	return cur >= s || cur < e
}

type programSemaphore struct {
	mu  sync.Mutex
	ch  chan struct{}
	max int
}

var programSemaphores sync.Map // int64 taskID -> *programSemaphore

// acquireProgramSlot limits concurrent native-HTTP requests per task. It waits
// (respecting ctx) instead of dropping the request. max<=0 = no limit.
func acquireProgramSlot(ctx context.Context, taskID int64, max int) (func(), error) {
	if taskID <= 0 || max <= 0 {
		return func() {}, nil
	}
	v, _ := programSemaphores.LoadOrStore(taskID, &programSemaphore{})
	sem := v.(*programSemaphore)
	sem.mu.Lock()
	if sem.ch == nil || sem.max != max {
		sem.ch = make(chan struct{}, max)
		sem.max = max
	}
	ch := sem.ch
	sem.mu.Unlock()
	select {
	case ch <- struct{}{}:
		return func() { <-ch }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// ---- 프로세스 내 RPS 토큰 버킷 ----

type programBucket struct {
	mu     sync.Mutex
	rps    float64
	tokens float64
	last   time.Time
}

var programBuckets sync.Map // int64 taskID -> *programBucket

// ConfigureProgramRPS updates the bucket for one task. rps<=0 removes the limit.
func ConfigureProgramRPS(taskID int64, rps float64) {
	if taskID <= 0 {
		return
	}
	if rps <= 0 {
		programBuckets.Delete(taskID)
		return
	}
	if v, ok := programBuckets.Load(taskID); ok {
		b := v.(*programBucket)
		b.mu.Lock()
		b.rps = rps
		b.last = time.Now()
		if b.tokens > 1 {
			b.tokens = 1
		}
		b.mu.Unlock()
		return
	}
	programBuckets.Store(taskID, &programBucket{rps: rps, tokens: 1, last: time.Now()})
}

// waitProgramRPS blocks until the task's next token is available. A missing
// bucket or rps<=0 returns immediately (zero behavior change).
func waitProgramRPS(ctx context.Context, taskID int64) error {
	if taskID <= 0 {
		return nil
	}
	v, ok := programBuckets.Load(taskID)
	if !ok {
		return nil
	}
	b := v.(*programBucket)
	for {
		b.mu.Lock()
		now := time.Now()
		if b.rps <= 0 {
			b.mu.Unlock()
			return nil
		}
		elapsed := now.Sub(b.last).Seconds()
		if elapsed > 0 {
			b.tokens += elapsed * b.rps
			if b.tokens > 1 {
				b.tokens = 1
			}
			b.last = now
		}
		if b.tokens >= 1 {
			b.tokens -= 1
			b.mu.Unlock()
			return nil
		}
		wait := time.Duration((1 - b.tokens) / b.rps * float64(time.Second))
		if wait < time.Millisecond {
			wait = time.Millisecond
		}
		b.mu.Unlock()
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// isSafeHTTPMethod는 dry-run에 쓴다: 이 메서드들만 대상 상태를 바꾸지 않는다.
func isSafeHTTPMethod(method string) bool {
	switch strings.ToUpper(strings.TrimSpace(method)) {
	case "", "GET", "HEAD", "OPTIONS", "TRACE":
		return true
	}
	return false
}

// CheckProgramEgressProfile is the exported policy check used by server-side
// replay/regression checks. It applies the same deny/allow/window semantics as
// native HTTP tools; empty fields mean no restriction.
func CheckProgramEgressProfile(host string, p *db.ProgramProfile, now time.Time) error {
	if p == nil {
		return nil
	}
	loc := time.Local
	if strings.TrimSpace(p.Timezone) != "" {
		if l, err := time.LoadLocation(strings.TrimSpace(p.Timezone)); err == nil {
			loc = l
		}
	}
	return checkProgramEgress(host, now, p.AllowedHosts, p.DeniedHosts, p.WindowStart, p.WindowEnd, loc)
}
