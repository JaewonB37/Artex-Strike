package agent

import (
	"strings"

	"github.com/chu0119/pojun/db"
)

// constraintBlock renders this task's operation constraints (task_constraints) as a
// high-priority block appended to the planner/worker system prompt. allow/deny are
// grouped; empty string when there are no constraints (or ts is nil). The framing
// deliberately puts these ABOVE the exploration/expansion heuristics so a declared
// boundary wins the tug-of-war against "chase another entry surface".
func constraintBlock(ts *db.ExplorationStore) string {
	if ts == nil {
		return ""
	}
	rows, err := ts.ListConstraints()
	if err != nil || len(rows) == 0 {
		return ""
	}
	var allow, deny []string
	for _, c := range rows {
		text := strings.TrimSpace(c.Text)
		if text == "" {
			continue
		}
		if c.Kind == "allow" {
			allow = append(allow, "- "+text)
		} else {
			deny = append(deny, "- "+text)
		}
	}
	if len(allow) == 0 && len(deny) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n【조작 제약(최우선. 아래의 모든 탐색/확장 휴리스틱보다 우선합니다. 의도를 하나 만들거나 동작을 하나 실행하기 전마다 위반 여부를 먼저 자체 점검하고, 위반이면 진행하지 마세요)】:")
	if len(allow) > 0 {
		b.WriteString("\n허용된 조작:\n")
		b.WriteString(strings.Join(allow, "\n"))
	}
	if len(deny) > 0 {
		b.WriteString("\n금지된 조작:\n")
		b.WriteString(strings.Join(deny, "\n"))
	}
	b.WriteString("\n(제약 밖의 새 대상/새 포트/새 호스트를 발견했다고 해서 인가를 얻은 것은 아닙니다: 위 허용 범위에 들어가지 않으면 out-of-scope 사실로 기록하고 건너뛰며, 이를 위해 의도를 파생하거나 동작을 실행하지 마세요.)")
	return b.String()
}

// ConstraintUpdateMessage는 작업 제약이 바뀐 뒤 실행 중인 worker에게 steer로 보내는 즉시 교정 메시지다:
// 최신 전체 제약 블록(또는 비웠다는 설명)을 담아, 현재 세션이 재시작 없이 새 경계에 따라 계속하게 한다.
// worker의 다음 비기록 도구 호출 직전에 거부 사유로 전달된다(결과 기록 도구는 차단되지 않는다).
// (내부 버전 v0.12.63의 장점 도입: 제약 변경의 런타임 동기화, 배치 4 A4.)
func ConstraintUpdateMessage(ts *db.ExplorationStore) string {
	block := constraintBlock(ts)
	if block == "" {
		return "【조작 제약 갱신(최우선, 즉시 적용, 이전의 모든 제약 설명을 덮어씀)】이 작업에는 현재 적용 중인 조작 제약이 없습니다(비워졌거나 모두 삭제됨). 이전 대화/프롬프트에서 언급된 옛 제약은 더 이상 유효하지 않으며, 작업 목표와 인가 범위에 따라 계속합니다."
	}
	return "【조작 제약 갱신(최우선, 즉시 적용, 이전의 모든 제약 설명을 덮어씀)】" + block +
		"\n위 최신 제약에 따라 즉시 자체 점검하세요: 이후 모든 단계에서 위반하면 안 됩니다. 현재 방향/다음 단계가 제약을 위반하면 그 동작을 멈추고 규정에 맞는 경로로 바꾸거나, 막힌 사실을 기록하고 종료하세요."
}
