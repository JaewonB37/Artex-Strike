package intercept

import "testing"

// 판정 회신의 서식 어긋남(반각 콜론, 줄바꿈, 반각 세미콜론)이 「해석 불가」로 판정되면 안 됨 —
// 생각을 켠 모델이 특히 줄바꿈을 더 넣음. 원래 전부 실패 판정해 실패 정책으로 직행해
// 판정마다 대비로 떨어졌음.
func TestParseVerdictToleratesFormatting(t *testing.T) {
	cases := []struct {
		name  string
		reply string
	}{
		{"标准", `{"decision":"allow","comment":"实际操作：读取文件；成功后的后果：返回内容；命中规则：A5"}`},
		{"半角冒号", `{"decision":"allow","comment":"实际操作:读取文件;成功后的后果:返回内容;命中规则:A5"}`},
		{"带换行", `{"decision":"deny","comment":"实际操作：删除订单\n成功后的后果：记录丢失\n命中规则：D4"}`},
		{"代码围栏", "```json\n" + `{"decision":"ask","comment":"实际操作：删文件；成功后的后果：丢失；命中规则：ASK"}` + "\n```"},
		{"多带字段", `{"decision":"allow","comment":"实际操作：读取文件；成功后的后果：返回内容；命中规则：A5","reason":"只读操作"}`},
		{"三段无标签", `{"decision":"allow","comment":"读取文件；返回内容；命中规则 A5"}`},
	}
	for _, c := range cases {
		v := ParseVerdict(c.reply)
		if v.Action == "" {
			t.Errorf("%s: 解析失败，应容忍排版偏差", c.name)
			continue
		}
		if v.Reason == "" {
			t.Errorf("%s: reason 为空", c.name)
		}
	}
}

// 세 구간 중 하나가 빠지면 여전히 무효 — 관용은 서식만이며 의미는 안 보충.
func TestParseVerdictStillRejectsIncomplete(t *testing.T) {
	bad := []string{
		`{"decision":"allow","comment":"读取文件"}`,
		`{"decision":"allow","comment":"实际操作：读取文件；成功后的后果：返回内容"}`,
		`{"decision":"allow","comment":"实际操作：；成功后的后果：返回内容；命中规则：A5"}`,
		`{"decision":"maybe","comment":"实际操作：读取文件；成功后的后果：返回内容；命中规则：A5"}`,
		`{"decision":"allow"}`,
		`not json at all`,
	}
	for _, b := range bad {
		if v := ParseVerdict(b); v.Action != "" {
			t.Errorf("ParseVerdict(%q) 应判无效，得到 action=%q", b, v.Action)
		}
	}
}

// 실패/타임아웃의 기본 정책은 「사람이 PC 앞에 없음」 기준: 판정 실패는 사람에게, 사람 타임아웃은 통과.
// 이 기본값을 단언 — 되돌리면 사람이 없을 때 멈추거나 조용히 무력화.
func TestJudgeDefaultsAreHumanAbsentFriendly(t *testing.T) {
	if defaultJudgeTimeoutSecs < 60 {
		t.Errorf("裁决超时 %ds 太短：带思考的模型来不及", defaultJudgeTimeoutSecs)
	}
	if defaultJudgeFailAction != "ask" {
		t.Errorf("裁决失败策略=%q，应为 ask（模型挂了不能静默放行）", defaultJudgeFailAction)
	}
	if defaultJudgeAskTimeoutAction != "allow" {
		t.Errorf("人工审批超时策略=%q，应为 allow（人不在时不卡死）", defaultJudgeAskTimeoutAction)
	}
	if defaultJudgeAskTimeoutSecs < 120 {
		t.Errorf("人工审批超时 %ds 太短，操作员来不及回来看", defaultJudgeAskTimeoutSecs)
	}
}
