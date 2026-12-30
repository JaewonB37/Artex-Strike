package db

import (
	"encoding/json"
	"testing"
	"time"
)

// MCP 상태 필드는 v0.4.107에 추가한 mcp_servers 열: last_ok NULL=미검사,
// 실패는 옛 tool_count 보존, 성공만 덮음.
func TestMCPHealthRoundTrip(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable: %v", err)
	}
	defer d.Close()

	name := "t-health-" + time.Now().Format("150405.000000000")
	d.Exec(`DELETE FROM mcp_servers WHERE name=$1`, name)
	t.Cleanup(func() { d.Exec(`DELETE FROM mcp_servers WHERE name=$1`, name) })

	id, err := d.SaveMCP(&MCPServer{
		Name: name, Transport: "stdio", Command: "true",
		Args: json.RawMessage(`[]`), Env: json.RawMessage(`{}`), Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	load := func() *MCPServer {
		all, err := d.ListMCP()
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range all {
			if m.ID == id {
				return m
			}
		}
		t.Fatalf("mcp %d not found", id)
		return nil
	}

	// 검사한 적 없음: LastOK는 nil이어야 함(프론트가 이것으로 "이상"이 아닌 "미검사" 표시).
	if m := load(); m.LastOK != nil || m.LastCheckAt != nil {
		t.Fatalf("new mcp should be unchecked: ok=%v at=%v", m.LastOK, m.LastCheckAt)
	}

	// 실패: 오류 저장, 지연 저장, 옛 tool_count는 0으로 안 됨.
	if err := d.SaveMCPHealth(id, false, 120*time.Millisecond, "连接超时", 0); err != nil {
		t.Fatal(err)
	}
	m := load()
	if m.LastOK == nil || *m.LastOK {
		t.Fatalf("last_ok = %v, want false", m.LastOK)
	}
	if m.LastError != "连接超时" || m.LastLatencyMS != 120 {
		t.Fatalf("health = %q/%d", m.LastError, m.LastLatencyMS)
	}
	if m.LastCheckAt == nil {
		t.Fatal("last_check_at should be set")
	}

	// 성공: 오류 지우고 tool_count 기록.
	if err := d.SaveMCPHealth(id, true, 80*time.Millisecond, "ignored", 7); err != nil {
		t.Fatal(err)
	}
	m = load()
	if m.LastOK == nil || !*m.LastOK {
		t.Fatalf("last_ok = %v, want true", m.LastOK)
	}
	if m.LastError != "" || m.ToolCount != 7 || m.LastLatencyMS != 80 {
		t.Fatalf("health after success = %q/%d/%d", m.LastError, m.ToolCount, m.LastLatencyMS)
	}

	// 이후 실패: 오류 설정, 다만 지난 성공의 tool_count는 보존(UI가 "이전에 도구 7개" 표시 가능).
	if err := d.SaveMCPHealth(id, false, 50*time.Millisecond, "network down", 0); err != nil {
		t.Fatal(err)
	}
	m = load()
	if m.LastOK == nil || *m.LastOK || m.ToolCount != 7 {
		t.Fatalf("failure should keep tool_count: ok=%v count=%d", m.LastOK, m.ToolCount)
	}
}
