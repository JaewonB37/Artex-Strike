package db

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/skill"
)

// 내장 skill은 norma의 loader가 올바로 로드해야 함.
//
// 이 시험이 필요한 이유: skill의 frontmatter는 YAML이라 형식이 틀리면(설명에 줄바꿈,
// 따옴표 없는 콜론) **조용히** 해석 실패 — norma가 name/description을 못 받아
// skill이 표시도 안 되고 모델이 영영 못 봄. 이런 문제는 페이지에서 전혀 안 보임
// （페이지의 skill 목록은 DB 쪽 가시성 바인딩이라 파일 해석과 별개).
//
// 그래서 norma의 진짜 LoadDir로 저장소의 skills/ 디렉터리를 로드해 하나씩
// name/description이 잡혔는지 단언.
func TestShippedSkillsLoadWithNormaLoader(t *testing.T) {
	skillDir := shippedSkillDir(t)
	reg, err := skill.LoadDir(skillDir)
	if err != nil {
		t.Fatalf("加载 skill 目录失败: %v", err)
	}
	all := reg.List()
	if len(all) == 0 {
		t.Fatal("一个 skill 都没加载到")
	}
	for _, s := range all {
		if strings.TrimSpace(s.Name) == "" {
			t.Errorf("skill 缺少 name（frontmatter 解析失败）")
		}
		if strings.TrimSpace(s.Description) == "" {
			t.Errorf("skill %q 缺少 description——模型靠它判断要不要调用", s.Name)
		}
	}
}

// vuln-hunting은 로드돼야 하고 설명에 「언제 쓰나」가 분명해야 함 —
// 설명이 모델이 「이 skill을 열지」 결정하는 유일한 근거.
func TestVulnHuntingSkillIsLoadable(t *testing.T) {
	skillDir := shippedSkillDir(t)
	reg, err := skill.LoadDir(skillDir)
	if err != nil {
		t.Fatalf("加载 skill 目录失败: %v", err)
	}
	var found *skill.Skill
	for _, s := range reg.List() {
		if s.Name == "vuln-hunting" {
			cp := s
			found = &cp
			break
		}
	}
	if found == nil {
		t.Fatal("vuln-hunting skill 未被加载——frontmatter 解析失败或目录名不对")
	}
	// 설명에는 「언제 쓰나」의 발동 단서가 있어야 함. 아니면 모델이 쓸 생각을 못 함.
	for _, want := range []string{"발굴", "취약점"} {
		if !strings.Contains(found.Description, want) {
			t.Errorf("vuln-hunting 的描述缺少 %q: %s", want, found.Description)
		}
	}
}

// vuln-hunting의 reference.md는 skill 디렉터리에 있어야 함 — SKILL.md가 참조하므로
// 없으면 agent가 필요할 때 펼쳐도 내용을 못 찾음.
func TestVulnHuntingHasReferenceFile(t *testing.T) {
	skillDir := shippedSkillDir(t)
	p := filepath.Join(skillDir, "vuln-hunting", "reference.md")
	if _, err := os.Stat(p); err != nil {
		t.Errorf("vuln-hunting/reference.md 缺失: %v", err)
	}
}

// vuln-hunting은 planner와 worker에 바인딩해야 함 —
// planner는 「미지의 취약점 발굴」 의도를 내릴지 정하고 worker는 실행 때 방법론이 필요.
func TestVulnHuntingVisibilityBound(t *testing.T) {
	agents, ok := builtinSkillVisibility["vuln-hunting"]
	if !ok {
		t.Fatal("vuln-hunting 没有可见性绑定——谁都用不到它")
	}
	has := func(k string) bool {
		for _, a := range agents {
			if a == k {
				return true
			}
		}
		return false
	}
	if !has("planner") {
		t.Error("vuln-hunting 未绑给 planner——它没法据此派挖掘类意图")
	}
	if !has("worker") {
		t.Error("vuln-hunting 未绑给 worker——它执行挖掘意图时看不到方法论")
	}
}

// shippedSkillDir은 저장소의 skills/ 디렉터리를 찾음.
//
// 테스트는 db 패키지에서 돌고 skills/는 저장소 루트 — 상대 경로로 위로 탐색.
func shippedSkillDir(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		cand := filepath.Join(dir, "skills")
		if st, err := os.Stat(cand); err == nil && st.IsDir() {
			return cand
		}
		dir = filepath.Dir(dir)
	}
	t.Fatal("找不到仓库的 skills/ 目录")
	return ""
}

// 새 내장 skill은 업그레이드 때 자동 바인딩돼야 함 — 사용자가 페이지에서 손으로 켜게 하면 안 됨.
//
// seedBuiltinSkillVisibility는 flag 게이트 없이 시작마다 돌며 ON CONFLICT
// DO NOTHING으로 두 경우를 구분:
//   - 새 skill(충돌 행 없음) → 바인딩 삽입, 업그레이드로 바로 적용;
//   - 기존 skill(충돌 행 있음) → 사용자의 켜기/끄기 상태 보존, 사용자의 「끔」을 안 살림.
//
// 이 테스트는 「새 skill은 builtinSkillVisibility 표에 들어감」의 전제를 잠금 —
// 빠지면 새 skill은 영영 안 쓰임.
func TestNewBuiltinSkillsAreBoundByDefault(t *testing.T) {
	// skill마다 agent 하나 이상에 바인딩해야 함. 아니면 어떤 agent 도구에도 안 나타남.
	for name, agents := range builtinSkillVisibility {
		if len(agents) == 0 {
			t.Errorf("内置 skill %q 没有绑定任何 agent", name)
		}
	}
	// vuln-hunting은 내장 표에 있어야 함(파일에만 있으면 안 됨).
	if _, ok := builtinSkillVisibility["vuln-hunting"]; !ok {
		t.Error("vuln-hunting 不在 builtinSkillVisibility 里——升级后不会自动绑定，没人用得了")
	}
	// 반대: 표의 skill 이름마다 대응 디렉터리가 있어야 함(아니면 바인딩해도 로드할 파일 없음).
	skillDir := shippedSkillDir(t)
	for name := range builtinSkillVisibility {
		p := filepath.Join(skillDir, name, "SKILL.md")
		if _, err := os.Stat(p); err != nil {
			t.Errorf("内置 skill %q 有绑定但没有文件: %v", name, err)
		}
	}
}

// 가드 테스트(v0.4.56): 저장소에 배포하는 skill은 모두 기본 가시성 바인딩이 있어야 함.
// 아니면 「있는데 아무도 못 봄」 — 사용자가 2026-11-05에 지적한 문제:
// redteam-ops / playwright-cli 등을 써 놓고 어떤 agent에도 바인딩 안 함.
//
// 예외는 사유와 함께 여기에 명시해야 하며 새 skill의 바인딩을 잊으면 바로 빨강.
func TestEveryShippedSkillIsBoundOrExplicitlyOptOut(t *testing.T) {
	optOut := map[string]string{
		"rengine": "依赖外部 reNgine-ng 配置，按需开启",
	}
	dirs, err := os.ReadDir(filepath.Join("..", "skills"))
	if err != nil {
		t.Skip("找不到 skills 目录")
	}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		name := d.Name()
		if _, ok := optOut[name]; ok {
			continue
		}
		if len(builtinSkillVisibility[name]) == 0 {
			t.Errorf("skill %q 没有默认可见性绑定（也没在 optOut 里说明原因）——写了没人看得到", name)
		}
	}
	// 반대: 바인딩 표의 key는 실제 skill 디렉터리가 있어야 함(개명 후 옛 key가 매달리는 것 방지).
	for name := range builtinSkillVisibility {
		if _, err := os.Stat(filepath.Join("..", "skills", name, "SKILL.md")); err != nil {
			t.Errorf("可见性绑定的 skill %q 不存在于 skills/ 目录", name)
		}
	}
}

// src-hunting은 SRC 상황의 지식 베이스 입구: references/와 rules/가 패키지에 완전히 배포돼야 하며
// 아니면 SKILL.md의 색인이 전부 죽은 링크(모델이 파일 열기 실패, 방법론을 못 씀).
func TestSrcHuntingSkillShipsKnowledgeBase(t *testing.T) {
	base := filepath.Join("..", "skills", "src-hunting")
	entries, err := os.ReadDir(filepath.Join(base, "references"))
	if err != nil {
		t.Fatalf("src-hunting references 目录缺失: %v", err)
	}
	md := 0
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
			md++
			if info, err := e.Info(); err != nil || info.Size() < 100 {
				t.Errorf("references/%s 为空或过小", e.Name())
			}
		}
	}
	if md < 40 {
		t.Fatalf("知识库文件数 %d，少于预期 40+（分发不完整）", md)
	}
	rules, err := os.ReadDir(filepath.Join(base, "rules"))
	if err != nil {
		t.Fatalf("src-hunting rules 目录缺失: %v", err)
	}
	if len(rules) < 10 {
		t.Fatalf("规则文件数 %d，少于预期 10+", len(rules))
	}
	// 입구 필독 파일
	for _, f := range []string{"exploitation-cheat-sheet.md", "recon-methodology.md"} {
		if _, err := os.Stat(filepath.Join(base, "references", f)); err != nil {
			t.Errorf("缺少入口文件 references/%s", f)
		}
	}
}
