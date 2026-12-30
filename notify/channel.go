package notify

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"
)

// Channel은 알림 채널 하나의 어댑터다. 구현은 **상태가 없어야** 한다: 같은 인스턴스를 여러 채널
// 설정이 동시에 재사용하며 자격 증명은 항상 cfg 인자로 넘어온다.
type Channel interface {
	// Kind는 채널 유형 식별자를 반환하며 레지스트리의 키와 일치해야 한다.
	Kind() string
	// Validate는 설정 저장 때 호출해 필수 필드와 형식을 검사한다. 반환 오류는 설정자에게 그대로 보이므로
	// 막연한 「설정 무효」가 아니라 「어느 필드가 빠졌는지」를 말해야 한다.
	Validate(cfg map[string]any) error
	// Send는 메시지를 한 번 전달하고 **실제 전달된 항목 수**와 오류를 반환한다.
	//
	// 건수를 반환하는 이유: 플랫폼마다 메시지 길이 상한이 있어 요약 메시지에 배치 전체가 안 들어가면 잘린다.
	// 호출 측이 배치 전체를 전달 완료로 표시하면 잘린 항목이 사라진다 — 메시지에 안 보이고 전달 이력은
	// 성공이라 취약점이 한 번도 안 나간 것을 어디서도 알 수 없다. kept를 반환하면 호출 측은 앞 kept건만
	// 표시하고 나머지는 다음 배치로 남긴다.
	//
	// 오류 반환은 전달 실패이며 *PermanentError는 재시도하지 말아야 한다.
	// 실패 때 kept는 의미가 없어 호출 측은 무시해야 한다.
	Send(ctx context.Context, cfg map[string]any, m Message) (int, error)
	// DefaultRatePerMin은 이 채널의 공식 권장 분당 전달 상한을 반환하며 새 채널 인스턴스의 기본
	// 속도 제한값이 된다. 0은 알려진 제한 없음.
	DefaultRatePerMin() int
	// SecretKeys는 채널 설정 중 자격 증명에 속하는 키 이름을 반환한다. API 응답 때 이 키의 값은
	// 마스킹하고, 갱신 때 마스킹 값을 받으면 DB의 원래 값을 유지한다. 어떤 필드가 자격 증명인지는
	// 구현만 알기 때문에(Slack/Discord/Teams는 Webhook 주소 전체가 자격 증명)
	// 채널이 제공해야 하며 상위에서 추측할 수 없다.
	SecretKeys() []string
	// DestinationKeys는 채널 설정 중 「메시지를 어디로 보낼지」를 정하는 키 이름을 반환한다.
	//
	// SecretKeys처럼 보안과 관련된다: 대상 주소와 자격 증명은 독립된 필드라, 「주소만 바꾸고 자격 증명은
	// 그대로」를 허용하면 채널 설정을 고칠 수 있는 누구든 DB의 실제 자격 증명을 자기 서버로 보낼 수 있어
	// 마스킹이 완전히 무의미해진다. PrepareConfigUpdate 참조.
	DestinationKeys() []string
}

// registry는 채널 레지스트리다. init() 자기 등록이 아니라 명시 리터럴을 쓰는 것은 의도적이다:
// 「어떤 채널이 있는지」가 한 곳에서 다 보이고, 새 채널의 누락이 런타임 부작용이 아니라 컴파일 때 드러난다.
var registry = map[string]Channel{
	KindSlack:    slackChannel{},
	KindDiscord:  discordChannel{},
	KindTeams:    teamsChannel{},
	KindWebhook:  webhookChannel{},
	KindTelegram: telegramChannel{},
	KindEmail:    emailChannel{},
}

// Get은 유형으로 채널 구현을 가져온다.
func Get(kind string) (Channel, bool) {
	c, ok := registry[kind]
	return c, ok
}

// ValidKind는 kind가 지원하는 채널 유형인지 알려준다.
func ValidKind(kind string) bool {
	_, ok := registry[kind]
	return ok
}

// Kinds는 지원하는 모든 채널 유형을 사전순으로 반환한다(UI 드롭다운 안정 표시).
func Kinds() []string {
	out := make([]string, 0, len(registry))
	for k := range registry {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// PermanentError는 재시도하면 안 되는 전달 실패를 표시한다: 자격 증명 오류, 대상 거부, 잘못된 요청 본문 등.
// 재시도는 일시 장애(네트워크 흔들림, 속도 제한, 상대 5xx)에만 의미가 있다. 영구 실패를 반복 백오프하면
// 성공하지도 못하고 진짜 오류가 재시도 로그에 묻힌다.
type PermanentError struct{ Err error }

func (e *PermanentError) Error() string { return e.Err.Error() }
func (e *PermanentError) Unwrap() error { return e.Err }

// Permanent는 err를 영구 실패로 표시한다. err가 nil이면 nil을 반환해
// `return Permanent(someCheck())`처럼 쓰기 쉽다.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return &PermanentError{Err: err}
}

// IsPermanent는 err 사슬에 영구 실패 표시가 있는지 알려준다.
func IsPermanent(err error) bool {
	var pe *PermanentError
	return errors.As(err, &pe)
}

// ---- 설정 읽기 helper ----
//
// 채널 설정은 DB의 JSONB 열에서 오며 encoding/json으로 역직렬화하면 map[string]any이고
// 숫자는 모두 float64, 배열은 []any다. 아래 helper가 이 변환을 통일하고, UI에서 빈칸으로 둔 탓에
// 생긴 타입 편차(포트를 문자열로 넣는 등)를 허용한다.

// cfgString은 문자열 설정 항목을 가져오며 앞뒤 공백을 모두 잘라낸다 — 웹 폼에서 복사해 붙이면 섞이기 쉽다.
func cfgString(cfg map[string]any, key string) string {
	v, ok := cfg[key]
	if !ok {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

// cfgInt는 정수 설정 항목을 가져오며 float64(JSON 기본)와 문자열 두 출처를 모두 지원.
func cfgInt(cfg map[string]any, key string) int {
	switch v := cfg[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return 0
		}
		return n
	default:
		return 0
	}
}

// cfgBool은 불 설정 항목을 가져오며 문자열 "true"/"1"을 지원.
func cfgBool(cfg map[string]any, key string) bool {
	switch v := cfg[key].(type) {
	case bool:
		return v
	case string:
		s := strings.ToLower(strings.TrimSpace(v))
		return s == "true" || s == "1" || s == "yes"
	default:
		return false
	}
}

// cfgStrings는 문자열 배열 설정 항목을 가져오며 공백을 자르고 빈 문자열은 버린다.
func cfgStrings(cfg map[string]any, key string) []string {
	raw, ok := cfg[key].([]any)
	if !ok {
		// 단일 문자열도 받는다. 값이 하나일 때의 폼 제출이 편하도록.
		if s := cfgString(cfg, key); s != "" {
			return []string{s}
		}
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		s, ok := v.(string)
		if !ok {
			continue
		}
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// cfgMap은 문자열 매핑 설정 항목(사용자 정의 HTTP 헤더 등)을 가져오며 키·값 공백을 자르고 빈 키는 버린다.
func cfgMap(cfg map[string]any, key string) map[string]string {
	raw, ok := cfg[key].(map[string]any)
	if !ok {
		return nil
	}
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		s, ok := v.(string)
		if !ok {
			continue
		}
		out[k] = s
	}
	return out
}
