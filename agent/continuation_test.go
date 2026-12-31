package agent

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/JaewonB37/Artex-Strike/db"
)

// summary 길이 상한: 초장문은 잘라야 하며 머리(목표+무엇을 할지가 앞)를 유지.
func TestClampIntentSummaryTruncates(t *testing.T) {
	long := strings.Repeat("探测目标主机的登录面并尝试默认口令", 60)
	got := clampIntentSummary(long)
	if utf8.RuneCountInString(got) > maxIntentSummaryRunes+40 {
		t.Fatalf("截断后仍过长: %d rune", utf8.RuneCountInString(got))
	}
	if !strings.Contains(got, "잘림") {
		t.Errorf("截断后应有标记: %q", got[:min(80, len(got))])
	}
	// 머리는 반드시 유지 — 목표+무엇을 할지가 앞에 있음.
	if !strings.HasPrefix(got, "探测目标主机") {
		t.Errorf("头部未保留: %q", got[:min(40, len(got))])
	}
}

// 정상 길이는 바꾸면 안 됨.
func TestClampIntentSummaryKeepsShort(t *testing.T) {
	short := "对 10.10.47.11 用已拿到的 root 提取 ZStack 管理 API 凭据"
	if got := clampIntentSummary(short); got != short {
		t.Fatalf("短 summary 不该被改: got %q", got)
	}
}

// 빈 summary는 여전히 불법.
func TestClampIntentSummaryEmpty(t *testing.T) {
	if got := clampIntentSummary("   "); got != "" {
		t.Fatalf("空白应被清成空串: %q", got)
	}
}

// 이어가기 세대: 한 이어가기 사슬의 세대가 올바로 누적돼야 함.
func TestContinuationDepthAccumulates(t *testing.T) {
	// 옛 노드(continuation_depth 필드 없음)는 첫 탐색으로 침.
	old := &db.Node{Kind: db.KindIntent, Payload: json.RawMessage(`{"summary":"x"}`)}
	if got := continuationDepthOf(old); got != 1 {
		t.Fatalf("无字段的旧意图应算 1 代,got %d", got)
	}
	// 명시 기록한 세대.
	n2 := &db.Node{Kind: db.KindIntent, Payload: json.RawMessage(`{"summary":"x","continuation_depth":2}`)}
	if got := continuationDepthOf(n2); got != 2 {
		t.Fatalf("应读出 2 代,got %d", got)
	}
	// 불법 값은 1로 되돌림.
	bad := &db.Node{Kind: db.KindIntent, Payload: json.RawMessage(`{"summary":"x","continuation_depth":0}`)}
	if got := continuationDepthOf(bad); got != 1 {
		t.Fatalf("非法代数应退回 1,got %d", got)
	}
	// nil 안전.
	if got := continuationDepthOf(nil); got != 1 {
		t.Fatalf("nil 应返回 1,got %d", got)
	}
	// payload가 합법 JSON이 아니어도 안전.
	broken := &db.Node{Kind: db.KindIntent, Payload: json.RawMessage(`not json`)}
	if got := continuationDepthOf(broken); got != 1 {
		t.Fatalf("坏 payload 应返回 1,got %d", got)
	}
}

// 이어가기 세대 상한은 3이어야 함 — 2는 너무 빡빡(정당한 심층 탐구를 잘못 죽임), 4+는 너무 느슨(무한 이어가기를 못 막음).
func TestMaxContinuationDepthValue(t *testing.T) {
	if maxContinuationDepth != 3 {
		t.Fatalf("接续代数上限应为 3,got %d", maxContinuationDepth)
	}
}

// intentItem은 continues 필드를 해석할 수 있어야 함.
func TestIntentItemParsesContinues(t *testing.T) {
	var it intentItem
	in := `{"summary":"接续 #578 继续挖","continues":[578],"parent_ids":[558],"asset_ids":[12]}`
	if err := json.Unmarshal([]byte(in), &it); err != nil {
		t.Fatal(err)
	}
	if got := pidList(it.Continues); len(got) != 1 || got[0] != 578 {
		t.Fatalf("continues 解析错误: %v", got)
	}
	if got := pidList(it.ParentIDs); len(got) != 1 || got[0] != 558 {
		t.Fatalf("parent_ids 解析错误: %v", got)
	}
}

// continues를 안 주면 비어 있음(0 원소에 0이 있는 것이 아님).
func TestIntentItemWithoutContinues(t *testing.T) {
	var it intentItem
	if err := json.Unmarshal([]byte(`{"summary":"全新方向"}`), &it); err != nil {
		t.Fatal(err)
	}
	if got := pidList(it.Continues); len(got) != 0 {
		t.Fatalf("未给 continues 应为空: %v", got)
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
