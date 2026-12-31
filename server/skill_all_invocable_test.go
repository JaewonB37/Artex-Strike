package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/JaewonB37/Artex-Strike/agent"
)

// 배포되는 모든 스킬이 LLM까지 실제로 이어지는지 끝까지 확인한다:
// 기본 바인딩 → system prompt 빠른 참조 블록에 이름 노출 → Skill 메타 도구 목록 → 호출 시 본문 주입.
// 바인딩 행만 검사하면 frontmatter 이름 불일치나 로드 실패를 놓친다.
func TestEveryShippedSkillIsInvocableByItsAgents(t *testing.T) {
	skillDir := filepath.Join("..", "skills")
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Skipf("postgres unavailable (%v)", err)
	}
	defer m.Close()
	// 새 설치 재현: reporter/retester는 DB Open 뒤에 생기므로 연결 행이 없는 상태에서 서버가 시작된다.
	if _, err := m.pg.Exec(`DELETE FROM agent_skill_visibility WHERE agent_id IN
		(SELECT id FROM agents WHERE key IN ('reporter','retester'))`); err != nil {
		t.Fatal(err)
	}
	s := newTestServer(t, context.Background(), m, skillDir, t.TempDir(), t.TempDir())
	defer s.Close()

	shipped := map[string]bool{}
	entries, err := os.ReadDir(skillDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() {
			shipped[e.Name()] = true
		}
	}
	if len(shipped) == 0 {
		t.Fatal("skills 디렉터리가 비어 있습니다")
	}

	agents, err := m.pg.ListAgents()
	if err != nil {
		t.Fatal(err)
	}
	invoked := map[string]bool{}
	calls := 0
	for _, a := range agents {
		names, err := m.pg.AgentSkillNames(a.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(names) == 0 {
			continue
		}
		block := agent.SkillIndexBlock(a.Key)
		extra, _, cleanup := agent.ToolAugment(context.Background(), a.Key)
		var tool actool.CoreTool
		for _, x := range extra {
			if x.Name() == "Skill" {
				tool = x
			}
		}
		if tool == nil {
			cleanup()
			t.Errorf("agent %s: 바인딩 %d개가 있으나 Skill 도구가 없습니다", a.Key, len(names))
			continue
		}
		for _, n := range names {
			if !shipped[n] {
				continue // 다른 테스트가 공유 DB에 남긴 fixture
			}
			if !strings.Contains(block, "- "+n) {
				t.Errorf("agent %s: system prompt에 스킬 %s가 없습니다", a.Key, n)
			}
			in, _ := json.Marshal(map[string]string{"name": n})
			res, err := tool.Call(context.Background(), in, nil)
			if err != nil || res.IsError || len(res.Extra) == 0 {
				t.Errorf("agent %s: Skill(%s) 호출 실패: err=%v result=%+v", a.Key, n, err, res)
				continue
			}
			body, _ := json.Marshal(res.Extra[0])
			if len(body) < 200 || !utf8.Valid(body) {
				t.Errorf("agent %s: Skill(%s) 본문이 비정상입니다(%d바이트)", a.Key, n, len(body))
			}
			invoked[n] = true
			calls++
		}
		cleanup()
	}
	for _, key := range []string{"reporter", "retester"} {
		a, err := m.pg.GetAgentByKey(key)
		if err != nil || a == nil {
			t.Fatalf("agent %s가 없습니다: %v", key, err)
		}
		if names, _ := m.pg.AgentSkillNames(a.ID); len(names) == 0 {
			t.Errorf("agent %s: 첫 실행에서 스킬이 연결되지 않았습니다", key)
		}
	}
	for n := range shipped {
		if !invoked[n] {
			t.Errorf("스킬 %s를 호출할 수 있는 에이전트가 없습니다", n)
		}
	}
	t.Logf("스킬 %d/%d개, 에이전트×스킬 %d회 호출 확인", len(invoked), len(shipped), calls)
}
