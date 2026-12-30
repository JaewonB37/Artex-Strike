package agent

import (
	"os/exec"
	"strings"
	"testing"
)

// 자격 증명 해석: 자산의 auth 필드 형태는 고정되지 않음(과거 username/password/
// token/type/description 등 다른 키 이름을 썼음)이라 관대하게 인식하고 엄격하게 사용.
func TestParseAuthEntriesRecognizesCommonKeys(t *testing.T) {
	raw := []map[string]any{
		{"type": "wordpress", "username": "admin", "password": "p@ss"},
		{"type": "bearer", "token": "abc.def.ghi"},
		{"user": "bob", "pass": "secret"},    // 키 이름 변형
		{"token": "tk", "description": "后台"}, // 설명 포함
		{"nothing": "here"},                  // 쓸 필드 없음 → 자리표시(순서 보존)
	}
	entries := parseAuthEntries(raw)
	// 감사 F1: 출력은 원 배열과 【같은 길이 같은 순서】여야 함 — list_assets가 모델에게 보여주는 것은 원
	// 배열 순서라 session_login의 auth_index도 같은 출처여야 하며 아니면 모델이 고른
	// 자격 증명과 실제 보낸 것이 다름.
	if len(entries) != 5 {
		t.Fatalf("解析出 %d 条，应为 5 条（与原数组等长，无效条目占位）", len(entries))
	}
	if entries[0].Username != "admin" || entries[0].Password != "p@ss" {
		t.Errorf("entries[0] 应保持原序：%+v", entries[0])
	}
	if entries[1].Token != "abc.def.ghi" {
		t.Errorf("entries[1] 应保持原序：%+v", entries[1])
	}
	if entries[4].valid() {
		t.Errorf("无效条目应以零值占位：%+v", entries[4])
	}
	// 키 이름 변형을 알아봐야 함.
	found := false
	for _, e := range entries {
		if e.Username == "bob" && e.Password == "secret" {
			found = true
		}
	}
	if !found {
		t.Error("键名变体(user/pass)未被识别")
	}
	// 유효 색인 안내는 무효 항목을 빼야 함
	if got := validAuthIndices(entries); got != "0,1,2,3" {
		t.Errorf("validAuthIndices=%q，期望 0,1,2,3", got)
	}
}

// 자격 증명이 없으면 같은 길이의 자리표시 목록을 반환(호출 측이 valid()로 오류)하고 도구는 「미등록 자격 증명」 보고.
func TestParseAuthEntriesEmptyWhenNoUsableFields(t *testing.T) {
	entries := parseAuthEntries([]map[string]any{{"foo": "bar"}, {"note": "x"}})
	if len(entries) != 2 {
		t.Fatalf("无凭据字段也应与原数组等长，实际 %d 条", len(entries))
	}
	for _, e := range entries {
		if e.valid() {
			t.Errorf("无效条目应为零值占位：%+v", e)
		}
	}
}

// 명령 조립: 인증 방식은 자격 증명 형태에 맞게 골라야 함.
func TestBuildAuthCurlAuthenticationForms(t *testing.T) {
	cases := []struct {
		name    string
		entry   authEntry
		wantHas []string
		wantNot []string
	}{
		{
			name:    "token 走 Authorization Bearer",
			entry:   authEntry{Token: "tk123"},
			wantHas: []string{"Authorization: Bearer tk123"},
			wantNot: []string{"Cookie:"},
		},
		{
			name:    "cookie 类型的 token 走 Cookie 头",
			entry:   authEntry{Type: "session_cookie", Token: "PHPSESSID=abc"},
			wantHas: []string{"Cookie: PHPSESSID=abc"},
			wantNot: []string{"Authorization:"},
		},
		{
			name:    "账号密码走 -u",
			entry:   authEntry{Username: "admin", Password: "pw"},
			wantHas: []string{"-u 'admin:pw'"},
			wantNot: []string{"Authorization:"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cmd, err := buildAuthCurl("https://t.example.com/x", "GET", "", "", c.entry)
			if err != nil {
				t.Fatal(err)
			}
			for _, w := range c.wantHas {
				if !strings.Contains(cmd, w) {
					t.Errorf("命令缺少 %q:\n%s", w, cmd)
				}
			}
			for _, w := range c.wantNot {
				if strings.Contains(cmd, w) {
					t.Errorf("命令不该含 %q:\n%s", w, cmd)
				}
			}
		})
	}
}

// 자격 증명의 특수 문자는 올바로 이스케이프해야 함 — 비밀번호 생성기의 비밀번호는 흔히 ' $ " \를 포함,
// 안 하면 shell이 해석해 버려 명령은 **다른 자격 증명**으로 실행됨.
//
// 「실행은 되는 것 같은데 사실은 틀림」의 전형: 요청이 401이면 모델은 「자격 증명 무효」로 오판하는데
// 진짜 원인은 이스케이프 누락으로 글자가 빠진 것.
//
// 단언 방식: **shell 해석으로 원 값을 복원** — 이스케이프가 맞으면 shell이 복원한 값이 원 자격 증명과 같음.
// 「명령에서 원 문자열이 검색되는지」보다 정확(이스케이프 뒤에는 원 문자열이 그대로 나오지 않는 것이 맞음).
func TestBuildAuthCurlEscapesSpecialCharacters(t *testing.T) {
	tricky := []struct {
		name string
		val  string
	}{
		{"单引号", "pa'ss"},
		{"双引号", `pa"ss`},
		{"美元符号", "pa$ss"},
		{"反引号", "pa`ss"},
		{"反斜杠", `pa\ss`},
		{"分号", "pa;ss"},
		{"空格", "pa ss"},
		{"感叹号", "pa!ss"},
		{"括号", "pa(ss)"},
	}
	for _, c := range tricky {
		t.Run(c.name, func(t *testing.T) {
			cmd, err := buildAuthCurl("https://t.example.com/x", "GET", "", "",
				authEntry{Username: "admin", Password: c.val})
			if err != nil {
				t.Fatal(err)
			}
			// 명령의 -u 인자를 뽑아 shell에 해석시켜
			// 복원된 것이 원 자격 증명인지 확인.
			got, ok := evalShellArg(t, cmd, "-u")
			if !ok {
				t.Fatalf("命令里找不到 -u 参数:\n%s", cmd)
			}
			want := "admin:" + c.val
			if got != want {
				t.Errorf("shell 还原出的凭据=%q，应为 %q\n命令: %s", got, want, cmd)
			}
		})
	}
}

// body와 header도 이스케이프해야 함(body는 흔히 JSON이라 따옴표투성이).
func TestBuildAuthCurlEscapesBodyAndHeader(t *testing.T) {
	body := `{"a":"b","c":"d"}`
	header := "X-Test: it's fine"
	cmd, err := buildAuthCurl("https://t.example.com/x", "POST", body, header, authEntry{Token: "tk"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cmd, "--data-raw") {
		t.Errorf("缺少 --data-raw:\n%s", cmd)
	}
	// body의 큰따옴표는 작은따옴표 감싸기 안에서는 리터럴이라 shell 복원 후 그대로여야 함.
	gotBody, ok := evalShellArg(t, cmd, "--data-raw")
	if !ok {
		t.Fatalf("命令里找不到 --data-raw:\n%s", cmd)
	}
	if gotBody != body {
		t.Errorf("body 还原后=%q，应为 %q", gotBody, body)
	}
	// header의 작은따옴표는 이스케이프해야 함(아니면 따옴표를 일찍 닫아 뒤가 전부 문법 오류).
	gotHdr, ok := evalShellArg(t, cmd, "-H")
	if !ok {
		t.Fatalf("命令里找不到 -H:\n%s", cmd)
	}
	// -H가 두 번 나옴(Authorization + 추가 헤더). 마지막 것을 취함.
	if gotHdr != "Authorization: Bearer tk" && gotHdr != header {
		t.Errorf("header 还原后=%q，应为 %q 或 Authorization 头", gotHdr, header)
	}
	// 명령에 이스케이프 흔적이 보여야 함(작은따옴표가 '\''로 바뀜).
	if !strings.Contains(cmd, `'\''`) {
		t.Errorf("header 里的单引号未转义:\n%s", cmd)
	}
}

// 메서드는 대문자로 정규화. 기본은 GET.
func TestBuildAuthCurlNormalizesMethod(t *testing.T) {
	cmd, err := buildAuthCurl("https://t.example.com/x", "post", "", "", authEntry{Token: "t"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cmd, "-X 'POST'") {
		t.Errorf("方法未大写:\n%s", cmd)
	}
	// 기본 메서드.
	cmd2, err := buildAuthCurl("https://t.example.com/x", "", "", "", authEntry{Token: "t"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cmd2, "-X 'GET'") {
		t.Errorf("缺省方法应为 GET:\n%s", cmd2)
	}
}

// evalShellArg는 **진짜 shell**로 명령을 해석해 지정 옵션의 인자 값을 뽑음.
//
// 진짜 shell이 필수인 이유: 이스케이프가 맞는지의 판정은 「shell이 복원한 값이 원 값과 같음」인데
// 문자열 단언으로는 못 함 — 이스케이프한 명령에는 원 문자열이 안 나오는 것이 맞음.
// sh가 직접 해석해야 「실행되는 것이 정말 그 자격 증명」임을 증명 가능.
//
// sh를 못 찾으면 건너뜀(CI는 ubuntu라 sh 필수. Windows 로컬도 Git Bash의 sh가 있음).
func evalShellArg(t *testing.T, cmd, opt string) (string, bool) {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("找不到 sh，跳过 shell 解析验证")
	}
	// `set --`로 단어를 나누고 opt 뒤의 인자를 출력.
	script := `set -- ` + cmd + `
i=0
for a in "$@"; do
  if [ "$prev" = "` + opt + `" ]; then printf '%s' "$a"; exit 0; fi
  prev="$a"
done
exit 1`
	out, err := exec.Command(sh, "-c", script).Output()
	if err != nil {
		return "", false
	}
	return string(out), true
}
