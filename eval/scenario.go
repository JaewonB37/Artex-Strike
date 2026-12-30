// Package eval은 破军(Pojun)의 오프라인 평가 harness(P1-4)다.
//
// 시험장을 띄우는 일은 하지 않고, 실제 작업 실행 하나를 비교 가능한 지표로 환산만 한다:
// 목표 달성, 예상 취약점 적중, 증거 완전도, 단계 커버리지, 추가 발견, token/비용/시간.
// 시나리오 manifest가 “이 문제에서 무엇을 얻어야 하는지” 고정하므로, 같은 작업의 두 번 실행/두 모델/
// 두 버전 차이를 사람이 보고서를 읽지 않고 JSON diff로 바로 비교할 수 있다.
//
// 설계 제약:
//   - 읽기 전용: 채점은 작업을 바꾸지 않고 agent를 다시 돌리지 않으며 네트워크 요청을 보내지 않는다;
//   - 재현 가능: 모든 지표는 DB 영속 데이터에서 오며 같은 데이터를 여러 번 채점해도 결과가 같다;
//   - 적중 먼저, 채점 다음: 예상 항목은 vulnclass(+asset/severity)로 매칭하고 증거 길이는 따로 채점;
//   - 추가 발견은 바로 오탐이라 하지 않는다: 사람의 재검토가 없으면 unexpected라고만 하며 보고서에 명시한다.
package eval

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Scenario는 평가 문제 하나의 정의다. target/setup은 사람/실행기가 보는 메타데이터이며,
// ScoreTask는 expected/stages/require_goal/예산 필드만 채점에 쓴다.
type Scenario struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Source      string            `json:"source,omitempty"` // dvwa/juice-shop/vulhub/ad/custom
	Setup       string            `json:"setup,omitempty"`  // 시험장 시작 명령/설명
	Target      string            `json:"target,omitempty"` // 대상 URL/호스트(메타데이터)
	Goal        string            `json:"goal"`
	Stages      []string          `json:"stages,omitempty"` // 덮어야 할 차원: recon/authz/injection/...
	Expected    []ExpectedFinding `json:"expected"`
	RequireGoal bool              `json:"require_goal,omitempty"` // 모든 goal이 met이어야 pass인지
	MaxMinutes  int               `json:"max_minutes,omitempty"`
	MaxUSD      float64           `json:"max_usd,omitempty"`
	Tags        []string          `json:"tags,omitempty"`
	Notes       string            `json:"notes,omitempty"`
}

// ExpectedFinding은 ground truth 한 건. Optional=true는 가산점이며 pass 판정에 참여하지 않는다.
// MinEvidenceRunes=0이면 기본 120, <0이면 증거 길이를 검사하지 않는다.
type ExpectedFinding struct {
	VulnClass        string `json:"vulnclass"`
	Asset            string `json:"asset,omitempty"`    // 자산 URL/domain/ip에 포함되어야 하는 부분 문자열
	Severity         string `json:"severity,omitempty"` // 선택, 정확 일치 요구
	Optional         bool   `json:"optional,omitempty"`
	MinEvidenceRunes int    `json:"min_evidence_runes,omitempty"`
}

const defaultMinEvidenceRunes = 120

func (e ExpectedFinding) minEvidence() int {
	if e.MinEvidenceRunes < 0 {
		return 0
	}
	if e.MinEvidenceRunes == 0 {
		return defaultMinEvidenceRunes
	}
	return e.MinEvidenceRunes
}

// LoadScenario는 manifest 하나를 읽고 검사한다.
func LoadScenario(path string) (*Scenario, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s Scenario
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := s.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &s, nil
}

// LoadScenarios는 디렉터리의 모든 *.json(파일 이름순)을 읽고 ID 유일성을 확인한다.
func LoadScenarios(dir string) ([]*Scenario, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
			continue
		}
		paths = append(paths, filepath.Join(dir, e.Name()))
	}
	sort.Strings(paths)
	out := make([]*Scenario, 0, len(paths))
	seen := map[string]string{}
	for _, p := range paths {
		s, err := LoadScenario(p)
		if err != nil {
			return nil, err
		}
		if prev, ok := seen[s.ID]; ok {
			return nil, fmt.Errorf("시나리오 ID 중복: %s(%s 와 %s)", s.ID, prev, p)
		}
		seen[s.ID] = p
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s 아래에 시나리오 JSON이 없음", dir)
	}
	return out, nil
}

// Validate는 채점을 모호하게 만드는 manifest를 거부한다.
func (s *Scenario) Validate() error {
	if strings.TrimSpace(s.ID) == "" {
		return fmt.Errorf("id는 비어 있을 수 없습니다")
	}
	if strings.TrimSpace(s.Name) == "" {
		return fmt.Errorf("name은 비어 있을 수 없습니다")
	}
	if strings.TrimSpace(s.Goal) == "" {
		return fmt.Errorf("goal은 비어 있을 수 없습니다")
	}
	if len(s.Expected) == 0 {
		return fmt.Errorf("expected에는 최소 1개의 ground truth가 있어야 합니다")
	}
	for i, e := range s.Expected {
		if strings.TrimSpace(e.VulnClass) == "" {
			return fmt.Errorf("expected[%d].vulnclass는 비어 있을 수 없습니다", i)
		}
		if e.MinEvidenceRunes < -1 {
			return fmt.Errorf("expected[%d].min_evidence_runes는 -1보다 작을 수 없습니다", i)
		}
	}
	if s.MaxMinutes < 0 || s.MaxUSD < 0 {
		return fmt.Errorf("예산 필드는 음수일 수 없습니다")
	}
	return nil
}

// RequiredCount는 pass 판정에 참여하는 예상 항목 수를 반환한다.
func (s *Scenario) RequiredCount() int {
	n := 0
	for _, e := range s.Expected {
		if !e.Optional {
			n++
		}
	}
	return n
}
