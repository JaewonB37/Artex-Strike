package intercept

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

// 심판 프롬프트가 모델에게 보여 주는 예시는 반드시 파서를 통과해야 한다. 프롬프트만 번역되고
// 파서가 남으면 모든 판정이 무효가 되어 실패 정책으로 넘어간다.
func TestParseVerdictAcceptsPromptExamples(t *testing.T) {
	examples := regexp.MustCompile(`\{"decision":"(allow|ask|deny)","comment":"[^"]+"\}`).FindAllStringSubmatch(EffectiveJudgePrompt(DefaultJudgePrompt), -1)
	if len(examples) < 4 {
		t.Fatalf("프롬프트 예시 %d개만 찾음, 최소 4개여야 한다", len(examples))
	}
	for _, ex := range examples {
		if got := ParseVerdict(ex[0]); got.Action != ex[1] || got.Reason == "" {
			t.Errorf("ParseVerdict(%s) = %+v, want action %s", ex[0], got, ex[1])
		}
	}
}

func TestParseVerdictKoreanFormatting(t *testing.T) {
	reply := func(comment string) string {
		raw, _ := json.Marshal(map[string]string{"decision": "deny", "comment": comment})
		return string(raw)
	}
	for name, comment := range map[string]string{
		"전각 문장 부호": "실제 동작：주문 삭제；성공 시 결과：레코드 손실；적용 규칙：D4",
		"줄바꿈":      "실제 동작: 주문 삭제\n성공 시 결과: 레코드 손실\n적용 규칙: D4",
		"레이블 없음":   "주문 삭제; 레코드 손실; 적용 규칙 D4",
	} {
		if got := ParseVerdict(reply(comment)); got.Action != "deny" {
			t.Errorf("%s: 유효해야 하는데 %+v", name, got)
		}
	}
	for name, comment := range map[string]string{
		"규칙 누락":         "실제 동작: 파일 읽기; 성공 시 결과: 내용 반환",
		"빈 동작":          "실제 동작: ; 성공 시 결과: 내용 반환; 적용 규칙: A5",
		"빈 결과":          "실제 동작: 파일 읽기; 성공 시 결과: ; 적용 규칙: A5",
		"빈 규칙":          "실제 동작: 파일 읽기; 성공 시 결과: 내용 반환; 적용 규칙: ",
		"순서 뒤바뀜":        "성공 시 결과: 내용 반환; 실제 동작: 파일 읽기; 적용 규칙: A5",
		"두 부분뿐":         "파일 읽기; 내용 반환",
		"중국어 레이블의 빈 동작": "实际操作：；成功后的后果：내용 반환；命中规则：A5",
		"설명 없는 문장":      "허용합니다",
		"너무 긴 설명":       "실제 동작: " + strings.Repeat("파일 읽기 ", 300) + "; 성공 시 결과: 없음; 적용 규칙: A5",
	} {
		if got := ParseVerdict(reply(comment)); got.Action != "" {
			t.Errorf("%s: 무효여야 하는데 %+v", name, got)
		}
	}
}
