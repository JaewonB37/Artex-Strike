package db

import (
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"
)

// TaskAuthConfig는 작업의 「대상 로그인 자격 증명」 설정(v0.4.8, Shannon의 authentication
// 모델 차용)이다: worker가 이를 받아 먼저 로그인한 뒤 세션 안에서 테스트한다. 생성 후 로그인
// 자가 점검을 한 번 실행해, 자격 증명을 못 쓰면 worker가 헛되이 탐색하기 전에 스캔 시작 시 알 수 있다.
//
// 보안 경계: Password / TOTPSecret은 json:"-"로 표시 — 어떤 API 응답도 비밀을 돌려주지 않는다.
// DB 입출력은 DBValue(명시적으로 비밀 포함)를 쓴다. HasPassword/HasTOTP는 읽기 전용 파생 표시로,
// 프런트엔드가 내용 노출 없이 "비밀번호를 설정했음"을 알게 한다.
type TaskAuthConfig struct {
	Enabled         bool              `json:"enabled"`
	LoginURL        string            `json:"login_url"`
	Method          string            `json:"method"`       // POST|GET
	ContentType     string            `json:"content_type"` // json|form
	UsernameField   string            `json:"username_field,omitempty"`
	PasswordField   string            `json:"password_field,omitempty"`
	Username        string            `json:"username,omitempty"`
	Password        string            `json:"-"`
	HasPassword     bool              `json:"has_password,omitempty"`
	AuthMode        string            `json:"auth_mode,omitempty"` // form|json|basic|bearer|cookie；空=form
	Token           string            `json:"-"`
	HasToken        bool              `json:"has_token,omitempty"`
	TOTPSecret      string            `json:"-"`
	HasTOTP         bool              `json:"has_totp,omitempty"`
	ExtraFields     map[string]string `json:"extra_fields,omitempty"`
	Headers         map[string]string `json:"headers,omitempty"`
	SuccessStatus   int               `json:"success_status,omitempty"`   // 0=상태 코드 검사 안 함
	SuccessContains string            `json:"success_contains,omitempty"` // 응답 본문에 포함되면 성공으로 봄
}

// authWire는 DB 저장 형태다: TaskAuthConfig의 json:"-"는 API용이며, DB는 password /
// totp_secret 두 비밀 필드를 명시적으로 담아야 한다.
type authWire struct {
	TaskAuthConfig
	Password   string `json:"password,omitempty"`
	TOTPSecret string `json:"totp_secret,omitempty"`
	Token      string `json:"token,omitempty"`
}

// DBValue는 비밀 필드를 포함한 JSON을 직렬화한다(tasks.auth_config 기록).
func (a *TaskAuthConfig) DBValue() ([]byte, error) {
	if a == nil {
		return nil, nil
	}
	return json.Marshal(authWire{TaskAuthConfig: *a, Password: a.Password, TOTPSecret: a.TOTPSecret, Token: a.Token})
}

// ParseTaskAuth는 DB의 auth_config를 해석한다. 비거나 nil이면 nil. 해석에 성공하면 프런트엔드
// 표시용 HasPassword/HasTOTP를 파생한다.
func ParseTaskAuth(raw []byte) *TaskAuthConfig {
	raw = []byte(strings.TrimSpace(string(raw)))
	if len(raw) == 0 || string(raw) == "null" || string(raw) == "{}" {
		return nil
	}
	// Use a fresh alias (not TaskAuthConfig, which has a custom UnmarshalJSON) so
	// DB storage can carry the secret fields explicitly without double-decoding.
	type authPlain TaskAuthConfig
	var w struct {
		authPlain
		Password   string `json:"password,omitempty"`
		TOTPSecret string `json:"totp_secret,omitempty"`
		Token      string `json:"token,omitempty"`
	}
	if err := json.Unmarshal(raw, &w); err != nil {
		return nil
	}
	a := TaskAuthConfig(w.authPlain)
	a.Password = w.Password
	a.TOTPSecret = w.TOTPSecret
	a.Token = w.Token
	a.HasPassword = a.Password != ""
	a.HasTOTP = a.TOTPSecret != ""
	a.HasToken = a.Token != ""
	return &a
}

// Normalize는 검사하고 기본값을 채운다. 활성 설정만 검사한다: 꺼진 설정은 그대로 둔다
// (사용자가 초안을 저장해 두고 나중에 켜기 좋게).
func (a *TaskAuthConfig) Normalize() error {
	if a == nil || !a.Enabled {
		return nil
	}
	u, err := url.Parse(strings.TrimSpace(a.LoginURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("로그인 주소는 완전한 http/https URL이어야 합니다")
	}
	a.LoginURL = strings.TrimSpace(a.LoginURL)
	a.Method = strings.ToUpper(strings.TrimSpace(a.Method))
	if a.Method == "" {
		a.Method = "POST"
	}
	if a.Method != "POST" && a.Method != "GET" {
		return fmt.Errorf("로그인 메서드는 POST / GET만 지원합니다")
	}
	a.ContentType = strings.ToLower(strings.TrimSpace(a.ContentType))
	if a.ContentType == "" {
		a.ContentType = "json"
	}
	if a.ContentType != "json" && a.ContentType != "form" {
		return fmt.Errorf("로그인 요청 본문은 json / form만 지원합니다")
	}
	if strings.TrimSpace(a.UsernameField) == "" {
		a.UsernameField = "username"
	}
	if strings.TrimSpace(a.PasswordField) == "" {
		a.PasswordField = "password"
	}
	a.AuthMode = strings.ToLower(strings.TrimSpace(a.AuthMode))
	if a.AuthMode == "" {
		a.AuthMode = "form"
	}
	switch a.AuthMode {
	case "form", "json":
		if strings.TrimSpace(a.Username) == "" || a.Password == "" {
			return fmt.Errorf("form/json 모드는 사용자 이름과 비밀번호가 필요합니다")
		}
	case "basic":
		if (strings.TrimSpace(a.Username) == "" || a.Password == "") && strings.TrimSpace(a.Token) == "" {
			return fmt.Errorf("basic 모드는 사용자 이름+비밀번호 또는 token이 필요합니다")
		}
	case "bearer", "cookie":
		if strings.TrimSpace(a.Token) == "" {
			return fmt.Errorf("%s 모드는 token이 필요합니다", a.AuthMode)
		}
	default:
		return fmt.Errorf("auth_mode는 form / json / basic / bearer / cookie만 지원합니다")
	}
	if a.SuccessStatus != 0 && (a.SuccessStatus < 100 || a.SuccessStatus > 599) {
		return fmt.Errorf("성공 상태 코드는 100–599 사이여야 합니다(0은 검증 안 함)")
	}
	a.HasPassword = a.Password != ""
	a.HasTOTP = strings.TrimSpace(a.TOTPSecret) != ""
	a.HasToken = a.Token != ""
	return nil
}

// PromptBlock은 worker system prompt에 주입할 텍스트 블록을 렌더한다. 중립적으로 서술하고 비밀번호
// 평문은 출력하지 않는다 — 자격 증명은 「필드 목록 + 값」 형태로 주며 worker가 그대로 로그인에 쓴다.
func (a *TaskAuthConfig) PromptBlock() string {
	if a == nil || !a.Enabled {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n━━ 대상 로그인 자격 증명(작업 단위 설정)━━\n")
	b.WriteString("대상 사이트에 로그인 자격 증명이 설정되어 있습니다. 테스트 전에 먼저 로그인하고 세션 안에서 인증 상태를 유지하세요; 보고서에 비밀번호나 TOTP 키를 쓰지 마세요.\n")
	b.WriteString("로그인 주소: " + a.LoginURL + "\n")
	b.WriteString("요청 메서드: " + a.Method + ", 요청 본문 형식: " + a.ContentType + "\n")
	b.WriteString("사용자 이름 필드: " + a.UsernameField + " = " + a.Username + "\n")
	b.WriteString("비밀번호 필드: " + a.PasswordField + " = " + a.Password + "\n")
	if a.HasTOTP {
		b.WriteString("TOTP 키(Base32): " + a.TOTPSecret + "(현재 시간으로 6자리 동적 코드를 생성해 동적 코드 필드에 입력)\n")
	}
	if len(a.ExtraFields) > 0 {
		keys := make([]string, 0, len(a.ExtraFields))
		for k := range a.ExtraFields {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteString("추가 폼 필드: ")
		for i, k := range keys {
			if i > 0 {
				b.WriteString("，")
			}
			b.WriteString(k + "=" + a.ExtraFields[k])
		}
		b.WriteString("\n")
	}
	if len(a.Headers) > 0 {
		b.WriteString("추가 요청 헤더: ")
		first := true
		for k, v := range a.Headers {
			if !first {
				b.WriteString("，")
			}
			first = false
			b.WriteString(k + ": " + v)
		}
		b.WriteString("\n")
	}
	if a.SuccessStatus > 0 {
		b.WriteString(fmt.Sprintf("성공 판정: 응답 상태 코드 %d", a.SuccessStatus))
		if a.SuccessContains != "" {
			b.WriteString(fmt.Sprintf(", 그리고 응답 본문에 %q 포함", a.SuccessContains))
		}
		b.WriteString("\n")
	} else if a.SuccessContains != "" {
		b.WriteString(fmt.Sprintf("성공 판정: 응답 본문에 %q 포함\n", a.SuccessContains))
	}
	b.WriteString("로그인 성공 후 응답 헤더/응답 본문에서 세션 자격 증명(Set-Cookie/token)을 추출해 이후 요청에 실으세요. 로그인 실패 시 실패 원인을 사실대로 기록하고 다른 자격 증명을 추측하지 마세요.")
	return b.String()
}

// UnmarshalJSON accepts the write-only secret fields (password/token/totp_secret)
// from API requests while keeping them out of API responses (the struct tags are
// json:"-"). DBValue/ParseTaskAuth remain the explicit storage path.
func (a *TaskAuthConfig) UnmarshalJSON(data []byte) error {
	if a == nil {
		return nil
	}
	type plain TaskAuthConfig
	var w struct {
		plain
		Password   string `json:"password"`
		Token      string `json:"token"`
		TOTPSecret string `json:"totp_secret"`
	}
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	*a = TaskAuthConfig(w.plain)
	a.Password = w.Password
	a.Token = w.Token
	a.TOTPSecret = w.TOTPSecret
	a.HasPassword = a.Password != ""
	a.HasToken = a.Token != ""
	a.HasTOTP = a.TOTPSecret != ""
	return nil
}
