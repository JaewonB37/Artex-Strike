package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sync"
	"time"
)

// 사전 설정 자격 증명 로그인 회로 차단(issue #24).
//
// ## 왜 필요한가
//
// 작업에 사전 설정된 테스트 자격 증명의 비밀번호가 만료되거나 대상 관리자가 비밀번호를 바꾸면, 서로 다른 인텐트의 여러 worker가 각자
// session_login을 호출해 반복 시도한다. 대상 시스템의 연속 실패 잠금 정책은 고객의 테스트 계정은 물론
// 운영 계정까지 잠글 수 있다. 이는 권한 부여/컴플라이언스 차원의 사고다. 계정이 잠기면 작업을 계속할 수 없을 뿐 아니라 고객 관계도
// 손상된다. 모델 측 프롬프트로는 이런 폭풍을 막을 수 없으므로(각 worker는 자신의 401 한 번만 봄)
// 반드시 Go 실행 계층에서 결정적으로 회로를 차단해야 한다.
//
// ## 의미
//
//   - 【사전 설정 자격 증명】(자산에 등록되어 asset_id+auth_index로 참조되는 것)만 관리한다. username/password를 명시적으로
//     전달한 것은 모델의 일회성 수동 입력이라 「같은 자격 증명이 반복해서 쓰이는」 형태가 없으므로
//     회로 차단에 포함하지 않는다.
//   - 실패는 401/403(명확한 인증 거부)만 인정한다. 2xx는 성공으로 보고 카운트를 0으로 초기화한다. 나머지 상태 코드
//     (5xx, 기타 4xx, 3xx)는 중립 결과로, 실패로도 세지 않고 초기화도 하지 않아 대상의 간헐적 장애나
//     모델의 잘못된 파라미터가 카운트를 폭증시키는 것을 막는다.
//   - 401/403이 loginBreakerThreshold회 연속 → loginBreakerLockTTL 동안 회로 차단:
//     그동안 session_login은 이 자격 증명을 【로컬에서 바로 거부하고 네트워크 요청을 전혀 보내지 않는다】.
//     TTL이 만료되면 한 번 통과시킨다(half-open). 성공하면 복구하고, 여전히 401/403이면 다시 차단한다.
//     「대상 측에서 잠긴 계정을 나중에 관리자가 풀어 준」 상황을 커버해 자격 증명이 그대로여도 회복할 수 있다.
//   - 자격 증명 내용이 바뀌면(운영자가 자산에서 비밀번호/token을 교체) 자동 복구된다. 상태는 자격 증명 해시에
//     귀속되며, 해시가 다르면 새 자격 증명으로 본다.
//   - 전송 오류(연결 실패/프록시 장애)는 실패로 세지 않는다. 출구 문제이지 자격 증명 문제가 아니다.
//
// ## 왜 영속화하지 않는가
//
// 회로 차단 상태는 메모리에 있어 프로세스를 재시작하면 0으로 초기화되고 다시 센다. 사전 설정 자격 증명의 연속 실패 폭풍이 일어나는 구간은
// 작업 실행 기간이고 재시작 구간은 충분히 짧다. 영속화하면 오히려 「재시작 후 새 작업을 잘못 막는」 복잡성을 해결해야 한다.
const (
	loginBreakerThreshold = 2
	loginBreakerLockTTL   = 30 * time.Minute
)

// loginBreakerState는 사전 설정 자격 증명 하나의 회로 차단 상태다.
type loginBreakerState struct {
	SecretHash  string    // 현재 자격 증명 내용의 해시: 바뀜 = 운영자가 자격 증명을 수정함, 자동 복구
	Failures    int       // 연속 인증 실패 횟수(성공 시 0으로 초기화)
	LockedUntil time.Time // 0이 아님 = 회로 차단 중, 시점이 지나면 한 번 통과(half-open)
	LastStatus  int       // 가장 최근 실패의 HTTP 상태 코드
	UpdatedAt   time.Time
}

var (
	loginBreakerMu     sync.Mutex
	loginBreakerStates = map[string]*loginBreakerState{}
	loginBreakerNow    = time.Now // 테스트 주입용
)

// loginBreakerKey는 사전 설정 자격 증명 하나의 회로 차단 상태 키와 내용 해시를 반환한다. 키는 작업별로 격리되고
// (서로 다른 작업이 같은 자산에 시도해도 영향 없음), 해시에는 자격 증명 내용이 포함되어 비밀번호를 바꾸면 신원이 바뀐 것으로 본다.
func loginBreakerKey(taskID, assetID, authIndex int64, username, secret string) (key, secretHash string) {
	h := sha256.Sum256([]byte(fmt.Sprintf("%d|%d|%d|%s|%s", taskID, assetID, authIndex, username, secret)))
	return fmt.Sprintf("%d/%d/%d", taskID, assetID, authIndex), hex.EncodeToString(h[:12])
}

// loginBreakerCheck는 로그인 요청을 보내기 전에 호출한다. (locked, message)를 반환하며,
// locked=true이면 호출 측은 반드시 로컬에서 거부하고 어떤 네트워크 요청도 보내서는 안 된다.
func loginBreakerCheck(key, secretHash string) (bool, string) {
	loginBreakerMu.Lock()
	defer loginBreakerMu.Unlock()
	st, ok := loginBreakerStates[key]
	if !ok {
		return false, ""
	}
	if st.SecretHash != secretHash {
		// 운영자가 자격 증명을 갱신함: 기존 회로 차단 상태를 폐기하고 새 자격 증명으로 본다.
		delete(loginBreakerStates, key)
		return false, ""
	}
	now := loginBreakerNow()
	if !st.LockedUntil.IsZero() {
		if now.Before(st.LockedUntil) {
			remain := st.LockedUntil.Sub(now).Round(time.Second)
			return true, fmt.Sprintf(
				"이 사전 설정 자격 증명이 연속 %d회 인증에 실패했습니다(최근 HTTP %d). 약 %s 동안 차단됩니다: 로컬에서 바로 거부하며 대상에 로그인 요청을 더 보내지 않아, 대상 계정 잠금 정책으로 고객 계정이 잠기는 것을 막습니다. 미인증 공격면을 테스트하거나, 운영자에게 자산의 해당 자격 증명 갱신/재설정을 요청하세요(갱신 후 자동 복구).",
				st.Failures, st.LastStatus, remain)
		}
		// TTL 경과: half-open으로 한 번 통과시킨다. 누적 상태는 유지하므로 이번에도 실패하면 즉시 다시 차단된다.
		st.LockedUntil = time.Time{}
	}
	return false, ""
}

// loginBreakerRecordFailure는 인증 실패를 한 번 기록한다. 비어 있지 않은 message는 임계값에 도달해
// 회로 차단에 들어갔다는 뜻이며, 호출 측은 이를 도구 반환에 붙여 모델에 알려야 한다.
func loginBreakerRecordFailure(key, secretHash string, status int) string {
	loginBreakerMu.Lock()
	defer loginBreakerMu.Unlock()
	now := loginBreakerNow()
	st, ok := loginBreakerStates[key]
	if !ok || st.SecretHash != secretHash {
		st = &loginBreakerState{SecretHash: secretHash}
		loginBreakerStates[key] = st
	}
	// half-open 통과 후 다시 실패: 누적 카운트를 유지하고(이미 >= 임계값) 바로 다시 차단한다.
	st.Failures++
	st.LastStatus = status
	st.UpdatedAt = now
	if st.Failures >= loginBreakerThreshold {
		st.LockedUntil = now.Add(loginBreakerLockTTL)
		return fmt.Sprintf(
			"⚠️ 이 사전 설정 자격 증명이 연속 %d회 인증에 실패해(HTTP %d) %s 동안 차단되었습니다: 이후 이 자격 증명을 참조하는 session_login은 로컬에서 거부되고 요청을 보내지 않아, 대상 계정 잠금 정책으로 고객 계정이 잠기는 것을 막습니다. 자산의 다른 자격 증명(auth_index)으로 바꾸거나, 미인증 공격면을 테스트하거나, 운영자에게 해당 자격 증명 갱신/재설정을 요청하세요.",
			st.Failures, status, loginBreakerLockTTL)
	}
	return fmt.Sprintf("이 사전 설정 자격 증명이 연속 %d회 인증에 실패했습니다(HTTP %d). %d회 더 실패하면 차단되어 대상에 더 이상 로그인 요청을 보내지 않습니다. 우선 auth_index를 바꾸거나 미인증 공격면을 테스트하세요.",
		st.Failures, status, loginBreakerThreshold-st.Failures)
}

// loginBreakerRecordSuccess는 로그인 성공을 한 번 기록한다. 카운트를 0으로 초기화하고 회로 차단을 해제한다.
func loginBreakerRecordSuccess(key, secretHash string) {
	loginBreakerMu.Lock()
	defer loginBreakerMu.Unlock()
	st, ok := loginBreakerStates[key]
	if !ok || st.SecretHash != secretHash {
		return
	}
	delete(loginBreakerStates, key)
}

// resetLoginBreakers는 모든 회로 차단 상태를 비운다(테스트 전용).
func resetLoginBreakers() {
	loginBreakerMu.Lock()
	defer loginBreakerMu.Unlock()
	loginBreakerStates = map[string]*loginBreakerState{}
}

// classifyLoginOutcome은 로그인 응답 하나를 success / failure / neutral로 분류한다.
// 401/403은 명확한 인증 거부, 2xx는 성공, 나머지(5xx, 기타 4xx, 3xx)는 중립이다.
func classifyLoginOutcome(status int) string {
	switch {
	case status == 401 || status == 403:
		return "failure"
	case status >= 200 && status < 300:
		return "success"
	}
	return "neutral"
}
