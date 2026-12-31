package db

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/skill"
)

// rea 스킬 라인(issue #119) 가드 테스트: 스킬 라인 셋은 morluto/rea(MIT) 방법론 번역이며
// norma가 로드할 수 있고 기본 가시성 바인딩이 있고 출처 표시를 유지하며 패키지에
// 중국어 참고 문서와 업스트림 원문 미러를 모두 담고 버전 기록(pin)이 완전해야 함 — 하나라도 끊기면 스킬이
// 「있는데 못 쓰거나 / 쓰는데 출처를 말 못 함」.

var reaSkills = map[string]struct {
	descKeywords []string // description의 발동 단서(모델이 이것으로 열지 결정)
}{
	"rea-binary-reversing": {
		descKeywords: []string{"바이너리", "ELF", "리버싱"},
	},
	"rea-app-behavior-analysis": {
		descKeywords: []string{"런타임 행위", "Hook", "인스트루멘테이션"},
	},
	"rea-vuln-verification": {
		descKeywords: []string{"검증", "재계산", "PoC"},
	},
}

// rea skill 셋은 norma의 LoadDir로 정상 로드돼야 하며
// description에 발동 단서가 충분해야 함(형식 오류 = 조용히 사라짐, skill_visibility_test.go의 교훈).
func TestReaSkillsLoadWithNormaLoader(t *testing.T) {
	reg, err := skill.LoadDir(shippedSkillDir(t))
	if err != nil {
		t.Fatalf("加载 skill 目录失败: %v", err)
	}
	byName := map[string]*skill.Skill{}
	for _, s := range reg.List() {
		cp := s
		byName[s.Name] = &cp
	}
	for name, want := range reaSkills {
		s, ok := byName[name]
		if !ok {
			t.Errorf("rea skill %q 未被加载——frontmatter 解析失败或目录名不对", name)
			continue
		}
		if strings.TrimSpace(s.Description) == "" {
			t.Errorf("rea skill %q 缺少 description", name)
			continue
		}
		for _, kw := range want.descKeywords {
			if !strings.Contains(s.Description, kw) {
				t.Errorf("rea skill %q 的 description 缺少触发线索 %q: %s", name, kw, s.Description)
			}
		}
	}
}

// 가시성 바인딩(issue #119 요구: 실행류는 worker/pentest에, 방향류는 planner에도):
// 바이너리 역분석과 역분석 후 검증은 실행면 수법. App 행위 분석은 API/행위 단서를 내
// planner가 「이 방향에 투자」를 판단할 수 있어야 함.
func TestReaSkillsVisibilityBound(t *testing.T) {
	want := map[string][]string{
		"rea-binary-reversing":      {"pentest", "worker"},
		"rea-app-behavior-analysis": {"planner", "pentest", "worker"},
		"rea-vuln-verification":     {"pentest", "worker"},
	}
	for name, agents := range want {
		got, ok := builtinSkillVisibility[name]
		if !ok {
			t.Errorf("%s 没有可见性绑定——谁都用不到它", name)
			continue
		}
		if len(got) != len(agents) {
			t.Errorf("%s 绑定 %v，期望 %v", name, got, agents)
			continue
		}
		has := map[string]bool{}
		for _, a := range got {
			has[a] = true
		}
		for _, a := range agents {
			if !has[a] {
				t.Errorf("%s 缺绑定 %s（实际 %v）", name, a, got)
			}
		}
	}
}

// 라이선스 준수(품질 문턱): rea는 MIT이며 Artex Strike skill로 번역하면 출처 표시를 유지해야 함.
func TestReaSkillsKeepUpstreamAttribution(t *testing.T) {
	skillDir := shippedSkillDir(t)
	for name := range reaSkills {
		raw, err := os.ReadFile(filepath.Join(skillDir, name, "SKILL.md"))
		if err != nil {
			t.Fatalf("读 %s/SKILL.md 失败: %v", name, err)
		}
		for _, want := range []string{"morluto/rea", "MIT"} {
			if !strings.Contains(string(raw), want) {
				t.Errorf("%s/SKILL.md 缺少出处标注 %q（许可合规要求）", name, want)
			}
		}
	}
}

// 스킬 라인 셋은 패키지에 함께 담아야 함: 중국어 참고 문서(손 번역) + 업스트림 원문 미러(스크립트 동기화),
// 미러 파일 머리에는 스크립트가 만든 출처 머리말.
func TestReaSkillsShipReferencesAndUpstreamMirrors(t *testing.T) {
	skillDir := shippedSkillDir(t)
	zhRefs := map[string]string{
		"rea-binary-reversing":      "references/native-and-artifacts.zh.md",
		"rea-app-behavior-analysis": "references/runtime-observation.zh.md",
		"rea-vuln-verification":     "references/evidence-workflows.zh.md",
	}
	for name, rel := range zhRefs {
		p := filepath.Join(skillDir, name, rel)
		if st, err := os.Stat(p); err != nil || st.Size() < 500 {
			t.Errorf("%s 缺少中文参考件 %s（%v）", name, rel, err)
		}
	}
	mirrors := []string{
		"rea-binary-reversing/references/upstream/native-and-artifacts.md",
		"rea-app-behavior-analysis/references/upstream/runtime-observation.md",
		"rea-app-behavior-analysis/references/upstream/android-applications.md",
		"rea-app-behavior-analysis/references/upstream/javascript-applications.md",
		"rea-vuln-verification/references/upstream/evidence-workflows.md",
	}
	for _, rel := range mirrors {
		p := filepath.Join(skillDir, rel)
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Errorf("缺少上游镜像 %s: %v", rel, err)
			continue
		}
		head := string(raw[:min(len(raw), 800)])
		if !strings.Contains(head, "sync-rea-skills.sh") || !strings.Contains(head, "morluto/rea") {
			t.Errorf("上游镜像 %s 缺少脚本生成头注（出处/生成标识）", rel)
		}
	}
}

// 버전 기록 파일은 있어야 하고 해석 가능하며 pin이 업스트림 미러 수와 일치 — 스크립트 갱신 「버전 pin」의 지점.
func TestReaVersionFilePinnedAndComplete(t *testing.T) {
	p := filepath.Join(shippedSkillDir(t), "rea-version.json")
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("缺少 skills/rea-version.json: %v", err)
	}
	var v struct {
		Source  string `json:"source"`
		License string `json:"license"`
		Pin     string `json:"pin"`
		Files   []struct {
			Local    string `json:"local"`
			Upstream string `json:"upstream"`
			BlobSHA1 string `json:"blob_sha1"`
		} `json:"files"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("rea-version.json 解析失败: %v", err)
	}
	if v.Source != "https://github.com/morluto/rea" {
		t.Errorf("source 不对: %s", v.Source)
	}
	if v.License != "MIT" {
		t.Errorf("license 不对: %s", v.License)
	}
	if len(v.Pin) < 7 {
		t.Errorf("pin 过短或缺失: %q", v.Pin)
	}
	if len(v.Files) != 5 {
		t.Fatalf("files 数量 %d，期望 5（上游镜像映射表与脚本不一致）", len(v.Files))
	}
	skillDir := shippedSkillDir(t)
	// 버전 파일의 local은 저장소 루트 기준 상대 경로(skills/...), skillDir은 저장소 루트의 skills/라
	// 저장소 루트로 돌아가 이어야 함.
	repoRoot := filepath.Dir(skillDir)
	for _, f := range v.Files {
		if f.BlobSHA1 == "" || len(f.BlobSHA1) < 40 {
			t.Errorf("文件 %s 缺 blob_sha1: %q", f.Local, f.BlobSHA1)
		}
		if _, err := os.Stat(filepath.Join(repoRoot, filepath.FromSlash(f.Local))); err != nil {
			t.Errorf("版本记录里的镜像文件缺失 %s: %v", f.Local, err)
		}
	}
}
