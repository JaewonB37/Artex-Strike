package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	actool "github.com/Autumn-27/norma/tool"

	"github.com/chu0119/pojun/db"
	"os"
	"path/filepath"
)

// 자격 증명 재사용 도구: 「자산에 이미 등록된 자격 증명」을 「바로 실행할 수 있는 인증 요청」으로 바꾼다.
//
// ## 왜 필요한가
//
// 자산 테이블에는 `auth` 필드(username / password / token / type / description)가 있고
// `list_assets`로도 읽을 수 있다. 하지만 **읽어 낸 것은 텍스트일 뿐이다**. 모델은 어느 자격 증명이
// 어느 사이트에 해당하는지, 계정·비밀번호인지 token인지, Cookie에 넣을지 Authorization 헤더에 넣을지 직접 판단하고
// curl을 손으로 써야 한다. 형식이 한 군데만 틀려도(`token`을 `Cookie: token=xxx`에 넣을지
// `Authorization: Bearer xxx`에 넣을지) 요청은 401이 되고, 모델은 「자격 증명이 무효」라고 오판한다.
//
// 게다가 수평 테스트에서 **권한 우회를 찾는 전제가 바로 「두 개의 신원」이다**. A의 자격 증명으로 B의 객체에 접근하는 것이다.
// 이 도구가 없으면 모델은 자격 증명 문자열을 손으로 옮길 수밖에 없어 틀리기 쉽고 증거도 남지 않는다.
//
// ## 설계 원칙
//
// **명령만 조립하고 직접 요청을 보내지 않는다**. scan_with_nuclei와 같은 패턴이다. 명령을 Bash
// 도구에 넘겨 실행하므로 트래픽 녹화, 승인 통제, 감사가 모두 자동으로 적용된다. 플랫폼이 직접 요청을 보내면
// 통제 체인 전체를 우회하게 된다.
//
// **자격 증명 값은 기본적으로 반환하지 않는다**. 도구가 반환하는 것은 **실행 가능한 명령**이며, 자격 증명 자체는 shell 변수
// 형태로 명령에 나타나지만(실행해야 하므로 모델은 볼 수 있음) 구조화된 반환의
// 필드에는 나타나지 않는다. 자격 증명이 fact/보고서/그래프에 기록되는 것을 막기 위함이다.
//
// **추측하지 않고 보완하지 않는다**. 자산에 없는 자격 증명은 생성하지도, 사용자에게 추측하라고 하지도 않고 사실대로
// 「이 자산에는 등록된 자격 증명이 없음」이라고만 말한다.

// authEntry는 자산에 있는 자격 증명 기록 하나다(구조는 db.Asset.Auth와 일치).
type authEntry struct {
	Type        string `json:"type"`
	Username    string `json:"username"`
	Password    string `json:"password"`
	Token       string `json:"token"`
	Description string `json:"description"`
}

// authRequest는 인증이 포함된 요청 명령 하나를 조립한다.
func (t *ToolSet) authRequest() actool.CoreTool {
	return readTool(
		"auth_request",
		"【자산에 등록된 자격 증명】으로 인증이 붙은 HTTP 요청 명령을 조립해 Bash에 넘겨 실행합니다"+
			"(이 도구는 명령만 조립하고 실행하지 않습니다).\n"+
			"상황: 측면 테스트와 권한 우회 검증 — 한 신원을 가지고 있으면서 **다른** 신원(자산에 등록된 것)으로"+
			"같은 자원에 접근해 대조하려 할 때, 또는 발견한 token을 재사용해 세션이 아직 유효한지 검증할 때.\n"+
			"asset_id(자격 증명이 등록된 자산) + url(접근할 주소) + 선택적 method/"+
			"body/header/auth_index(어느 자격 증명을 쓸지)를 입력합니다.\n"+
			"Bash에 바로 붙여 실행할 수 있는 curl 명령을 반환합니다. **명령에 원문 자격 증명이 들어 있으므로** 실행 후"+
			"명령 원문을 fact나 보고서에 쓰지 마세요(자격 증명은 「자산#123의 token」처럼 지칭).\n"+
			"자격 증명이 없는 자산은 「자격 증명 미등록」이라고 분명히 알리며 대신 추측하지 않습니다.",
		obj(map[string]any{
			"asset_id":   intp("자격 증명이 등록된 자산(list_assets가 반환한 service 유형 자산 id)"),
			"url":        str("접근할 URL(절대 주소)"),
			"method":     str("HTTP 메서드, 기본 GET"),
			"body":       str("요청 본문(선택, POST/PUT 등)"),
			"header":     str("추가 요청 헤더(선택, 형식 'Key: Value', 여러 줄은 \\n으로 구분)"),
			"auth_index": intp("이 자산의 몇 번째 자격 증명을 쓸지(0부터; 생략하면 첫 번째 사용 가능한 자격 증명)"),
		}, "asset_id", "url"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			if t.as == nil {
				return actool.Errorf("auth_request 비활성: AssetStore가 초기화되지 않았습니다"), nil
			}
			var a struct {
				AssetID   int64  `json:"asset_id"`
				URL       string `json:"url"`
				Method    string `json:"method"`
				Body      string `json:"body"`
				Header    string `json:"header"`
				AuthIndex int    `json:"auth_index"`
			}
			_ = json.Unmarshal(in, &a)
			if a.AssetID <= 0 {
				return actool.Errorf("asset_id는 양의 정수여야 합니다"), nil
			}
			if strings.TrimSpace(a.URL) == "" {
				return actool.Errorf("url은 비어 있을 수 없습니다"), nil
			}
			if !strings.HasPrefix(a.URL, "http://") && !strings.HasPrefix(a.URL, "https://") {
				return actool.Errorf("url은 절대 주소여야 합니다(http:// 또는 https://로 시작)"), nil
			}

			// 자산을 가져온다(이 작업 범위로 한정. 다른 작업의 자격 증명을 가져올 수 없음).
			assets, err := t.as.GetByIDsInScope(t.taskID, []int64{a.AssetID})
			if err != nil {
				return actool.Errorf("자산 읽기 실패: " + err.Error()), nil
			}
			if len(assets) == 0 {
				return actool.Errorf(fmt.Sprintf("자산 %d이(가) 이 작업 범위에 없습니다(또는 존재하지 않음)", a.AssetID)), nil
			}
			asset := assets[0]

			entries := parseAuthEntries(asset.Auth)
			if len(entries) == 0 {
				return actool.Errorf(fmt.Sprintf(
					"자산 %d에 등록된 자격 증명이 없습니다 — 먼저 인증 정보를 수집했는지 확인하세요. 이 도구는 자격 증명을 추측하거나 생성하지 않습니다",
					a.AssetID)), nil
			}
			idx := a.AuthIndex
			if idx < 0 {
				// 감사 F1: 인덱스를 주지 않으면 첫 번째 【유효한】 자격 증명을 고른다(기존 동작의 편의성 유지).
				first := -1
				for i, e := range entries {
					if e.valid() {
						first = i
						break
					}
				}
				if first < 0 {
					return actool.Errorf(fmt.Sprintf(
						"자산 %d에 유효한 자격 증명 항목이 없습니다(자리표시자 %d개)", a.AssetID, len(entries))), nil
				}
				idx = first
			}
			if idx >= len(entries) {
				return actool.Errorf(fmt.Sprintf(
					"자산 %d에는 자격 증명이 %d개뿐이라 auth_index=%d은(는) 범위를 벗어납니다", a.AssetID, len(entries), idx)), nil
			}
			entry := entries[idx]
			if !entry.valid() {
				return actool.Errorf(fmt.Sprintf(
					"자산 %d의 auth_index=%d은(는) 유효한 자격 증명 항목이 아닙니다. 유효 인덱스: %s", a.AssetID, idx, validAuthIndices(entries))), nil
			}

			method := strings.ToUpper(strings.TrimSpace(a.Method))
			if method == "" {
				method = "GET"
			}
			cmd, err := buildAuthCurl(a.URL, method, a.Body, a.Header, entry)
			if err != nil {
				return actool.Errorf("명령 조립 실패: " + err.Error()), nil
			}
			return jsonResult(map[string]any{
				"run_with_bash": cmd,
				"auth_kind":     authKind(entry),
				"auth_source":   fmt.Sprintf("자산#%d의 %d번째 자격 증명", a.AssetID, idx),
				"note": "Bash 도구로 위 명령을 실행하세요. **명령에 원문 자격 증명이 들어 있으므로** 명령 원문을" +
					"fact/보고서에 쓰지 말고 「자산#<id>의 <유형> 자격 증명」으로 지칭하세요. 응답이 401/403이면" +
					"자격 증명이나 인증 방식이 틀린 것이니 자산의 다른 자격 증명(auth_index)으로 시도하세요.",
			})
		},
	)
}

// parseAuthEntries는 자산의 auth 필드를 구조화된 자격 증명 목록으로 변환한다.
//
// 자산의 auth는 []map[string]any다(키 이름이 고정되어 있지 않으며 과거에 username/
// password/token/type/description을 사용). 여기서는 느슨하게 파싱한다. 아는 키는 쓰고 모르는
// 키는 무시하지만, **쓸 수 있는 필드가 최소 하나는 있어야** 자격 증명 하나로 친다.
// parseAuthEntries는 자산 auth 배열을 【원본 배열과 길이와 순서가 같은】 자격 증명 목록으로 변환한다.
//
// 감사 F1: 이전에는 빈 항목을 걸러 내고 token을 우선해 재정렬했다. list_assets가 모델에 보여 주는 것은 원본
// 배열 순서인데 session_login/auth_request는 parseAuthEntries의 인덱스로 꺼내므로, 둘이
// 어긋나면 모델이 고른 자격 증명과 실제로 보낸 것이 달라진다(자격 증명 무효 오판, 로그인 회로 차단 오집계).
// 지금은 원래 순서를 유지한다. 무효 항목은 제로 값으로 자리를 채우고, 호출 측이 authEntry.valid()로 판단해 오류를 낸다.
func parseAuthEntries(raw []map[string]any) []authEntry {
	out := make([]authEntry, 0, len(raw))
	for _, m := range raw {
		var e authEntry
		if m == nil {
			out = append(out, e)
			continue
		}
		for k, v := range m {
			s, _ := v.(string)
			s = strings.TrimSpace(s)
			switch strings.ToLower(k) {
			case "type", "kind", "auth_type":
				e.Type = s
			case "username", "user", "account", "login":
				e.Username = s
			case "password", "pass", "pwd":
				e.Password = s
			case "token", "session", "cookie", "jwt", "bearer":
				e.Token = s
			case "description", "desc", "note", "comment":
				e.Description = s
			}
		}
		out = append(out, e)
	}
	return out
}

// valid는 이 자격 증명에 쓸 수 있는 필드가 최소 하나 있는지 판단한다.
func (e authEntry) valid() bool {
	return e.Username != "" || e.Password != "" || e.Token != ""
}

// validAuthIndices는 유효한 자격 증명의 인덱스 목록을 반환한다(자산 auth 배열의 원본 인덱스와 일치).
// 오류 안내에서 모델이 다른 것을 고르도록 이끄는 데 쓴다.
func validAuthIndices(entries []authEntry) string {
	ids := make([]string, 0, len(entries))
	for i, e := range entries {
		if e.valid() {
			ids = append(ids, strconv.Itoa(i))
		}
	}
	return strings.Join(ids, ",")
}

// authKind는 이 자격 증명의 형태를 설명한다(반환 결과의 설명용, 자격 증명 값 미포함).
func authKind(e authEntry) string {
	switch {
	case e.Token != "":
		if e.Type != "" {
			return e.Type + "(token)"
		}
		return "token"
	case e.Username != "" && e.Password != "":
		if e.Type != "" {
			return e.Type + "(계정 비밀번호)"
		}
		return "계정 비밀번호"
	case e.Username != "":
		return "사용자 이름만"
	default:
		return "알 수 없는 형태"
	}
}

// buildAuthCurl은 인증이 포함된 curl 명령 하나를 조립한다.
//
// 인증 방식 선택:
//   - token이 있음: 기본적으로 `Authorization: Bearer <token>`에 넣는다. type에
//     "cookie"가 나오면 `Cookie: <token>`에 넣는다(일부 시스템의 세션 값은 곧 cookie 값).
//   - 계정·비밀번호만 있음: `-u user:pass`를 쓴다(curl이 알아서 Basic/Digest/NTLM을 협상).
//
// 이스케이프: 자격 증명과 URL의 따옴표, 백슬래시, $를 모두 처리해야 한다. 자격 증명에 `'`나 `$`가 나오는 것은
// 흔한 일이며(비밀번호 생성기 산출물), 이스케이프하지 않으면 명령이 잘못 실행된다.
func buildAuthCurl(rawURL, method, body, extraHeader string, e authEntry) (string, error) {
	// 모든 값은 작은따옴표로 감싸고 내부 작은따옴표를 이스케이프한다(POSIX sh의 표준 방식:
	// ' -> '\''). 이렇게 하면 자격 증명의 $ ` " \가 shell에 해석되지 않는다.
	q := func(s string) string {
		return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	}
	method = strings.ToUpper(strings.TrimSpace(method))
	if method == "" {
		method = "GET"
	}
	parts := []string{"curl", "-sS", "-i", "--max-time", "20"}
	parts = append(parts, "-X", q(method))
	parts = append(parts, q(rawURL))

	if e.Token != "" {
		lowerType := strings.ToLower(e.Type)
		if strings.Contains(lowerType, "cookie") || strings.Contains(lowerType, "session") {
			parts = append(parts, "-H", q("Cookie: "+e.Token))
		} else if strings.Contains(lowerType, "basic") {
			parts = append(parts, "-u", q(e.Token))
		} else {
			parts = append(parts, "-H", q("Authorization: Bearer "+e.Token))
		}
	} else if e.Username != "" && e.Password != "" {
		parts = append(parts, "-u", q(e.Username+":"+e.Password))
	} else if e.Username != "" {
		parts = append(parts, "-u", q(e.Username))
	}

	// issue #52: header 값은 normalizeHeaderValue를 거친다(인쇄 가능한 ASCII + @ 접두사 거부).
	if strings.TrimSpace(extraHeader) != "" {
		for _, line := range strings.Split(extraHeader, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			if _, err := normalizeHeaderValue(line); err != nil {
				return "", fmt.Errorf("header 검사 실패: %v", err)
			}
			parts = append(parts, "-H", q(line))
		}
	}
	if strings.TrimSpace(body) != "" {
		parts = append(parts, "--data-raw", q(body))
	}
	return strings.Join(parts, " "), nil
}

// 컴파일 시점에 db 패키지가 쓰이는지 확인한다(authEntry의 필드는 db.Asset.Auth에 대응).
var _ = db.Asset{}

// sessionJarPath는 작업 수준 cookie jar 경로(tasks/<id>/shared/sessions/<name>.jar)를 반환한다.
// runDir이 비었거나 세션 이름이 잘못되면 빈 문자열을 반환한다. 인텐트 간에 같은 작업 디렉터리를 재사용하므로 한 번 로그인하면 여러 곳에서 쓸 수 있다.
// (레드팀 버전 v0.7.0과 같은 구현이며 http_request/session_login과 함께 하향 배포됨.)
func (t *ToolSet) sessionJarPath(name string) string {
	name = strings.TrimSpace(name)
	if name == "" || t.runDir == "" {
		return ""
	}
	clean := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			return r
		}
		return -1
	}, name)
	if clean == "" || len(clean) > 64 {
		return ""
	}
	root := filepath.Dir(t.runDir)
	if filepath.Base(root) == "shared" {
		root = filepath.Dir(root)
	}
	dir := filepath.Join(root, "shared", "sessions")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	return filepath.Join(dir, clean+".jar")
}
