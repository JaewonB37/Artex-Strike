package db

import "testing"

func TestNormalizeVulnClass(t *testing.T) {
	cases := []struct{ in, want string }{
		// 별칭 표: 중영 변형을 표준 분류로 접음
		{"SQLi", "Injection"}, {"sql_injection", "Injection"}, {"SQL注入", "Injection"},
		{"idor", "Unauthorized Access"}, {"IDOR", "Unauthorized Access"}, {"水平越权", "Unauthorized Access"},
		{"WeakPassword", "Weak Password"}, {"默认凭据", "Weak Password"},
		{"path traversal", "Arbitrary File Read"}, {"LFI", "Arbitrary File Read"},
		{"RCE", "RCE"}, {"远程代码执行", "RCE"}, {"cmd_injection", "Injection"},
		{"SSRF", "SSRF"}, {"永恒之蓝", "Known Vulnerability"}, {"CVE-2017-0144", "Known Vulnerability"},
		// 대소문자/공백/구분자 무시
		{"XSS", "XSS"}, {" xss ", "XSS"},
		// 화이트리스트 원소는 그대로(표준 표기는 자기 자신)
		{"注入", "Injection"}, {"未授权访问", "Unauthorized Access"}, {"其他", "Other"}, {"기타", "Other"},
		{"Injection", "Injection"}, {"Unauthorized Access", "Unauthorized Access"}, {"Other", "Other"},
		// 미적중: TrimSpace한 원 값 보존(정보를 안 없앰)
		{"永恒蓝屏", "永恒蓝屏"}, {"自定义类别", "自定义类别"},
		// 비어 있음
		{"", ""}, {"  ", ""},
	}
	for _, c := range cases {
		if got := NormalizeVulnClass(c.in); got != c.want {
			t.Errorf("NormalizeVulnClass(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
