package server

import (
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// skill의 표준화 태그(CWE / ATT&CK / 유형).
//
// ## 태그가 필요한 이유
//
// 태그 없는 skill은 「외딴 섬」: CWE로 「이 취약점 유형에 방법론이 있나」 검색 불가,
// 커버리지(능력 행렬) 통계 불가, 작업이 와도 태그로 skill 매칭 불가 — 모델이 각
// skill 설명을 기억하길 바라는 수밖에 없다. 이는 오픈소스 동류 비교(docs/vuln-discovery-capability-comparison.md)에서
// Anthropic-Cybersecurity-Skills(818개 skill 모두 프레임워크 태그)에게서 배운 메커니즘.
//
// ## 태그 형식(SKILL.md frontmatter)
//
//	---
//	name: vuln-hunting
//	description: ...
//	tags:
//	  cwe: [CWE-269, CWE-862]        # MITRE CWE 번호
//	  attack: [T1190]                 # MITRE ATT&CK 기법 번호
//	  class: [authz, idor, race]      # 사용자 정의 유형(소문자 하이픈)
//	---
//
// norma의 skill.LoadDir는 tags 필드를 모르지만 yaml.Unmarshal은 기본으로 모르는
// 필드를 무시하므로 태그를 붙인 SKILL.md는 norma에 완전히 투명(db의
// TestShippedSkillsLoadWithNormaLoader가 이를 지킴).
// POJUN은 태그를 스스로 해석: 이 파일의 ParseSkillTags.
//
// ## 세 태그의 용도
//
//   - cwe: 취약점 인텔과 연동 — CVE/GHSA 항목에 CWE 번호가 있어 번호로 방법론 매칭.
//     （GHSA의 cwes 필드는 vulnintel/ghsa.go에서 해석.)
//   - attack: 킬 체인 단계와 정렬 — T1190(공개 애플리케이션 악용) 같은 번호는
//     도구 간 공용 언어.
//   - class: 플랫폼 내부 유형 — 「권한 우회/열거 가능/레이스」 같은 플랫폼 자체 개념으로
//     조직하며 CWE보다 vuln-hunting 7차원의 언어에 가깝다.

// SkillTags는 skill 하나의 표준화 태그.
type SkillTags struct {
	// CWE는 MITRE CWE 번호 목록(대문자 정규화: CWE-269).
	CWE []string `json:"cwe,omitempty"`
	// Attack은 MITRE ATT&CK 기법 번호 목록(대문자 정규화: T1190).
	Attack []string `json:"attack,omitempty"`
	// Class는 플랫폼 내부 유형 목록(소문자 정규화: authz / idor / race).
	Class []string `json:"class,omitempty"`
}

// Empty는 태그가 하나도 없는지 보고.
func (t SkillTags) Empty() bool {
	return len(t.CWE) == 0 && len(t.Attack) == 0 && len(t.Class) == 0
}

// MatchesCWE는 이 skill이 주어진 CWE 번호를 덮는지 보고(대소문자 무시).
func (t SkillTags) MatchesCWE(cwe string) bool {
	want := strings.ToUpper(strings.TrimSpace(cwe))
	if want == "" {
		return false
	}
	for _, c := range t.CWE {
		if strings.EqualFold(c, want) {
			return true
		}
	}
	return false
}

// skillTagFrontmatter는 tags 관련 필드만 선언. yaml.Unmarshal은 나머지를 무시하므로
// frontmatter의 다른 키(name/description/allowed-tools…)는 여기서 안 건드림.
type skillTagFrontmatter struct {
	Tags struct {
		CWE    []string `yaml:"cwe"`
		Attack []string `yaml:"attack"`
		Class  []string `yaml:"class"`
	} `yaml:"tags"`
}

// ParseSkillTags는 SKILL.md 하나에서 태그를 해석.
//
// 태그 없음 / frontmatter 손상 → 빈 SkillTags 반환(오류 아님):
// 태그는 선택 메타데이터이며 태그 없는 skill도 합법(제3자가 올린 skill은 흔히 없음).
func ParseSkillTags(path string) SkillTags {
	var out SkillTags
	data, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	head, ok := frontmatterHead(string(data))
	if !ok {
		return out
	}
	var fm skillTagFrontmatter
	if err := yaml.Unmarshal([]byte(head), &fm); err != nil {
		return out // frontmatter가 합법 YAML이 아님 → 태그 없음
	}
	out.CWE = normalizeUpper(fm.Tags.CWE)
	out.Attack = normalizeUpper(fm.Tags.Attack)
	out.Class = normalizeLower(fm.Tags.Class)
	return out
}

// LoadSkillTags는 skills 디렉터리의 모든 skill 태그를 해석.
//
// dirName → tags를 반환(agent_skill_visibility의 바인딩 키와 일치 — 디렉터리 이름이며
// frontmatter의 name이 아님). 디렉터리 읽기 실패는 빈 map: 태그 장식 때문에
// skill 목록 전체가 실패하면 안 됨.
func LoadSkillTags(dir string) map[string]SkillTags {
	out := map[string]SkillTags{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		p := filepath.Join(dir, e.Name(), "SKILL.md")
		if _, err := os.Stat(p); err != nil {
			continue
		}
		if tags := ParseSkillTags(p); !tags.Empty() {
			out[e.Name()] = tags
		}
	}
	return out
}

// BuildCweSkillIndex는 CWE 번호 → skill 디렉터리 이름의 역색인을 만듦.
//
// 용도: server 시작 때 agent의 취약점 인텔 도구에 주입(agent.SetCweSkillIndex).
// search_vulns / get_vuln이 CWE가 있는 항목에 적중하면 대응 방법론 skill을 알려줌 —
// 「CVE 조회 → 대응 방법론 skill 자동 안내」 연동(능력 비교 M1)의 마지막 고리.
// 디렉터리 읽기 실패는 빈 map: 연동이 빠지면 안내가 없을 뿐 시작이 실패하면 안 됨.
func BuildCweSkillIndex(dir string) map[string][]string {
	out := map[string][]string{}
	for name, t := range LoadSkillTags(dir) {
		for _, c := range t.CWE {
			out[c] = append(out[c], name)
		}
	}
	return out
}

// frontmatterHead는 SKILL.md 첫머리의 YAML frontmatter(--- 와 --- 사이)를 추출.
//
// 경계 판정은 norma skill.parse와 일치("\n---"를 찾음)해 같은 파일에 대한
// 양쪽 이해가 어긋나지 않게.
func frontmatterHead(s string) (string, bool) {
	if !strings.HasPrefix(s, "---") {
		return "", false
	}
	rest := strings.TrimLeft(strings.TrimPrefix(s, "---"), "\r\n")
	i := strings.Index(rest, "\n---")
	if i < 0 {
		return "", false
	}
	return rest[:i], true
}

// normalizeUpper는 대문자로 정규화하고 공백 제거(CWE-269 / T1190 모두 대문자 관례).
func normalizeUpper(in []string) []string {
	return normalizeTags(in, strings.ToUpper)
}

// normalizeLower는 소문자로 정규화하고 공백 제거(class는 소문자 하이픈 관례).
func normalizeLower(in []string) []string {
	return normalizeTags(in, strings.ToLower)
}

func normalizeTags(in []string, conv func(string) string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(conv(s))
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}
