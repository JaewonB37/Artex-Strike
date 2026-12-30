package llmrec

import (
	"strings"
	"testing"
)

// 이미지 base64는 감사에 들어가면 안 됨: 스크린샷 하나가 ~1MB라 저장하면 llm_records가 터지고
// 작업 삭제 때 청소도 느림. 정리는 all body modes(full 포함) 전에 일어나야 함.
func TestApplyBodyModeScrubsImageBase64(t *testing.T) {
	b64 := strings.Repeat("A", 4096)
	anthropic := `{"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + b64 + `"}}]}]}`
	openai := `{"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,` + b64 + `"}}]}]}`

	for _, raw := range []string{anthropic, openai} {
		req, resp, rawReq, rawResp := applyBodyMode("full", "ok", raw, raw, raw, raw)
		for name, body := range map[string]string{"req": req, "resp": resp, "raw_req": rawReq, "raw_resp": rawResp} {
			if strings.Contains(body, b64) {
				t.Fatalf("%s 未清洗 base64（长度 %d）", name, len(body))
			}
			if !strings.Contains(body, "omitted") && !strings.Contains(body, "省略") {
				t.Fatalf("%s 缺少省略标记: %q", name, body)
			}
		}
	}
}

// 작은 그림(64×64 탐지 그림 등)의 base64도 몇백 자일 수 있음: image 블록의
// data 필드면 「길이 ≥512」 문턱으로 통과시키지 말고 정리해야 함.
func TestScrubImageB64SmallImageBlock(t *testing.T) {
	short := strings.Repeat("C", 120)
	for _, raw := range []string{
		`{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + short + `"}}`,
		`{"type":"image_url","image_url":{"url":"data:image/png;base64,` + short + `"}}`,
	} {
		got := scrubImageB64(raw)
		if strings.Contains(got, short) {
			t.Fatalf("小图 base64 未清洗: %q", got)
		}
		if !strings.Contains(got, "omitted") {
			t.Fatalf("缺少省略标记: %q", got)
		}
		// payload만 치환: 블록 유형과 미디어 유형은 읽을 수 있어야 함. 아니면 감사 로그의 장애 분석 가치 상실.
		if strings.Contains(raw, `"type":"image"`) {
			if !strings.Contains(got, `"type":"image"`) || !strings.Contains(got, "image/png") {
				t.Fatalf("清洗破坏了图片块的元数据: %q", got)
			}
		}
	}
}

// 일반 텍스트와 짧은 데이터는 해치면 안 됨(문턱 512자). decoded 길이도 marker에 있음.
func TestScrubImageB64LeavesTextAlone(t *testing.T) {
	text := `{"type":"text","text":"hello world"}`
	if got := scrubImageB64(text); got != text {
		t.Fatalf("纯文本被改写: %q", got)
	}
	short := `{"data":"abc"}`
	if got := scrubImageB64(short); got != short {
		t.Fatalf("短字段被改写: %q", got)
	}
	long := `{"data":"` + strings.Repeat("B", 600) + `"}`
	got := scrubImageB64(long)
	if strings.Contains(got, strings.Repeat("B", 600)) {
		t.Fatal("长 base64 未清洗")
	}
	if !strings.Contains(got, "image omitted 600 bytes") {
		t.Fatalf("省略标记应带长度: %q", got)
	}
}
