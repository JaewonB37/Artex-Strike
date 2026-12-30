package server

import "testing"

// 규칙의 timeout_action은 allow|deny로 검증해야 함.
//
// 2026-10-22부터 규칙의 timeout_enabled/seconds/action이 **실제 적용**(규칙 자체 선언이
// 전역 judge 설정보다 우선). 그래서 timeout_action이 「DB에 저장된 문자열」에서
// 「타임아웃 뒤 통과할지 거부할지의 실제 스위치」가 됨 —
// `dec.TimeoutAction == "allow"` 판정은 "allow" 아닌 값을 모두 거부로 보는데
// 화면은 그 엉터리 문자열을 표시. 사용자는 「타임아웃 후 → 엉터리 값」을 보고 실제
// 동작은 「거부」라 안 맞음.
func TestValidateInterceptRuleReqTimeoutAction(t *testing.T) {
	base := interceptRuleReq{
		Name:           "测试规则",
		MatchTarget:    "tool_input",
		MatchType:      "regex",
		Pattern:        "abc",
		Action:         "judge",
		Message:        "x",
		TimeoutEnabled: true,
		TimeoutSeconds: 90,
	}

	cases := []struct {
		name    string
		action  string
		wantErr bool
	}{
		{"allow 合法", "allow", false},
		{"deny 合法", "deny", false},
		{"空串非法", "", true},
		{"乱写非法", "maybe", true},
		{"大小写不同非法", "ALLOW", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := base
			req.TimeoutAction = c.action
			err := validateInterceptRuleReq(req)
			if c.wantErr && err == nil {
				t.Errorf("timeout_action=%q 应报错，实际通过了", c.action)
			}
			if !c.wantErr && err != nil {
				t.Errorf("timeout_action=%q 不该报错: %v", c.action, err)
			}
		})
	}
}

// 타임아웃을 켜면 timeout_seconds는 양수여야 함 — 0이면 HandleAsk가 「60s 기본」
// 암묵 경로를 타 화면은 0인데 실제는 60이라 안 맞음.
func TestValidateInterceptRuleReqTimeoutSeconds(t *testing.T) {
	req := interceptRuleReq{
		Name:           "测试规则",
		MatchTarget:    "tool_input",
		MatchType:      "regex",
		Pattern:        "abc",
		Action:         "judge",
		Message:        "x",
		TimeoutEnabled: true,
		TimeoutSeconds: 0,
		TimeoutAction:  "allow",
	}
	if err := validateInterceptRuleReq(req); err == nil {
		t.Error("启用超时时 timeout_seconds=0 应报错")
	}

	// 타임아웃을 안 켜면 seconds 0 허용(그때는 안 씀).
	req.TimeoutEnabled = false
	if err := validateInterceptRuleReq(req); err != nil {
		t.Errorf("未启用超时时不应因 seconds=0 报错: %v", err)
	}
}
