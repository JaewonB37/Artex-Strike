package eval

import (
	"embed"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// 내장 시나리오는 바이너리와 함께 배포한다: release zip은 실행 파일과 skills만 담고 저장소의
// eval/scenarios 디렉터리는 담지 않는다. embed하면 `pojun-maint bench score --scenario dvwa-sqli-xss`를
// 어느 배포에서든 바로 쓸 수 있고 manifest를 수동 업로드할 필요가 없다.
//
//go:embed scenarios/*.json
var builtinScenarios embed.FS

// BuiltinScenarioIDs는 내장 시나리오 ID(정렬)를 반환한다. CLI 안내용.
func BuiltinScenarioIDs() []string {
	entries, err := builtinScenarios.ReadDir("scenarios")
	if err != nil {
		return nil
	}
	ids := make([]string, 0, len(entries))
	for _, e := range entries {
		name := strings.TrimSuffix(e.Name(), ".json")
		if name != e.Name() {
			ids = append(ids, name)
		}
	}
	sort.Strings(ids)
	return ids
}

// BuiltinScenario는 ID로 내장 시나리오를 읽는다.
func BuiltinScenario(id string) (*Scenario, error) {
	id = strings.TrimSuffix(strings.TrimSpace(id), ".json")
	if id == "" || strings.ContainsAny(id, `/\`) {
		return nil, fmt.Errorf("내장 시나리오 ID가 잘못됨: %q", id)
	}
	b, err := builtinScenarios.ReadFile("scenarios/" + id + ".json")
	if err != nil {
		return nil, fmt.Errorf("내장 시나리오 %q이(가) 없음(사용 가능: %s)", id, strings.Join(BuiltinScenarioIDs(), ", "))
	}
	var sc Scenario
	if err := json.Unmarshal(b, &sc); err != nil {
		return nil, fmt.Errorf("내장 시나리오 %s: %w", id, err)
	}
	if err := sc.Validate(); err != nil {
		return nil, fmt.Errorf("내장 시나리오 %s: %w", id, err)
	}
	return &sc, nil
}

// BuiltinScenarios는 모든 내장 시나리오를 읽고 검사한다(ID 유일).
func BuiltinScenarios() ([]*Scenario, error) {
	ids := BuiltinScenarioIDs()
	out := make([]*Scenario, 0, len(ids))
	for _, id := range ids {
		sc, err := BuiltinScenario(id)
		if err != nil {
			return nil, err
		}
		out = append(out, sc)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("내장 시나리오가 없음")
	}
	return out, nil
}
