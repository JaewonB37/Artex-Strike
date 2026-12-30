package agent

import (
	"context"
	"encoding/json"
	"testing"

	actool "github.com/Autumn-27/norma/tool"
)

// 쓰기류 도구는 normalizeToolInput으로 모델이 비뚤게 쓴 입력을 고치며 전제는 harness가 schema
// 검증을 건너뜀(Spec.RawInput). 실행 때 untrustedTool/guardedTool 두 겹 감싸기도 있어 —
// AcceptsRawInput을 밖으로 전달해야 함. 아니면 관용 로직이 영영 실행 안 됨.
func TestRawInputOptOutSurvivesWrappers(t *testing.T) {
	run := func(context.Context, json.RawMessage) (actool.Result, error) { return actool.Result{}, nil }
	schema := map[string]any{"type": "object", "required": []any{"name"}}

	raw := rawWriteTool("raw", "d", schema, run)
	plain := writeTool("plain", "d", schema, run)
	if r, ok := raw.(interface{ AcceptsRawInput() bool }); !ok || !r.AcceptsRawInput() {
		t.Fatal("rawWriteTool must opt out of schema validation")
	}
	if r, ok := plain.(interface{ AcceptsRawInput() bool }); !ok || r.AcceptsRawInput() {
		t.Fatal("writeTool must keep schema validation")
	}
	wrapped := guardPanic(&untrustedTool{CoreTool: raw})
	if r, ok := wrapped.(interface{ AcceptsRawInput() bool }); !ok || !r.AcceptsRawInput() {
		t.Fatal("wrappers dropped the raw-input opt-out")
	}
	wrappedPlain := guardPanic(&untrustedTool{CoreTool: plain})
	if r, ok := wrappedPlain.(interface{ AcceptsRawInput() bool }); !ok || r.AcceptsRawInput() {
		t.Fatal("wrappers must not invent the opt-out for ordinary tools")
	}
}
