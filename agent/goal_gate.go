package agent

import (
	"encoding/json"
	"strings"

	"github.com/chu0119/pojun/db"
)

// capabilityGoalTerms는 '목표가 실제 역량/고위험 결과의 획득을 요구함'을 뜻하는 키워드다. 이 단어에
// 걸리는 목표는 '진입점을 찾지 못함' 같은 부정적 사실이나 low/medium 정보성 발견 항목으로 증명할 수 없다.
// 그렇지 않으면 planner가 prove_goal로 모든 목표를 met으로 표시해 goal_met의 종료 게이트를 우회하고,
// 요구된 역량을 실제로 얻지 못했는데도 작업이 done으로 끝날 수 있다.
//
// 결과를 뜻하는 단어만 넣고, 정찰 목표에도 나올 수 있는 「管理员」(관리자) 같은 넓은 단어는 넣지 않는다.
var capabilityGoalTerms = []string{
	"rce", "远程代码执行", "命令执行", "代码执行",
	"getshell", "webshell", "反弹shell", "反弹 shell", "reverse shell",
	"控制权", "管理员权限", "管理员控制权", "管理员凭据", "domain admin",
	"root权限", "root 权限", "提权", "privilege escalation",
	"立足点", "foothold", "敏感数据", "数据泄露", "高危数据", "越权访问", "越权泄露", "敏感信息泄露",
	// 한국어 결과성 키워드(워커가 한국어로 작성)
	"원격 코드 실행", "명령 실행", "코드 실행", "리버스 셸", "리버스셸",
	"제어권", "관리자 권한", "관리자 자격 증명", "root 권한", "권한 상승",
	"거점", "민감 데이터", "데이터 유출", "고위험 데이터", "권한 우회 접근", "민감 정보 노출",
}

// capabilityGoalNegativePhrases는 목표가 '획득'이 아니라 '존재 여부 확인/점검'임을 나타낸다.
// 이런 목표는 부정적 fact로 증명해도 정당하므로 역량형 문턱을 적용하면 안 된다.
var capabilityGoalNegativePhrases = []string{
	"是否存在", "是否可", "确认是否", "排查", "探测", "评估是否存在",
	"有无", "whether", "check if", "test if", "probe for",
	// 한국어: 「존재 여부 확인/점검」형 목표(넓은 단어 대신 여부형 어구로 한정)
	"존재 여부", "가능 여부", "여부 확인", "여부 점검", "여부 평가", "유무", "취약 여부",
}

// goalRequiresCapabilityEvidence reports whether the goal text demands a
// capability/high-impact outcome rather than a yes/no existence check.
func goalRequiresCapabilityEvidence(text string) bool {
	t := strings.ToLower(strings.TrimSpace(text))
	if t == "" {
		return false
	}
	for _, neg := range capabilityGoalNegativePhrases {
		if strings.Contains(t, neg) {
			return false
		}
	}
	for _, term := range capabilityGoalTerms {
		if strings.Contains(t, term) {
			return true
		}
	}
	return false
}

// goalText extracts the human-readable text from a goal node payload.
func goalText(n *db.Node) string {
	if n == nil {
		return ""
	}
	var p struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(n.Payload, &p)
	return p.Text
}

// findingSeverity extracts a finding node's severity from its payload. Finding
// nodes are created with {"severity": ...} alongside the report payload.
func findingSeverity(n *db.Node) string {
	if n == nil || n.Kind != db.KindFinding {
		return ""
	}
	var p struct {
		Severity string `json:"severity"`
	}
	_ = json.Unmarshal(n.Payload, &p)
	return strings.ToLower(strings.TrimSpace(p.Severity))
}

// capabilityEvidenceError returns a non-empty message when a capability goal is
// being proved by evidence that cannot demonstrate the claimed capability.
func capabilityEvidenceError(goal, evidence *db.Node) string {
	if !goalRequiresCapabilityEvidence(goalText(goal)) {
		return ""
	}
	if evidence == nil || evidence.Kind != db.KindFinding {
		return "이 목표는 실제 능력/고위험 결과(RCE, 명령 실행, 제어권, 민감 데이터 등)를 요구하므로 evidence_id는 high/critical 취약점 노드여야 합니다. 일반 fact(「입구 미발견」 같은 부정 결론 포함)로는 이런 목표를 증명할 수 없습니다. 먼저 report_finding으로 검증 가능한 high/critical 취약점을 기록한 뒤 prove_goal로 연결하세요."
	}
	sev := findingSeverity(evidence)
	if sev != "high" && sev != "critical" {
		return "이 목표는 실제 능력/고위험 결과를 요구하는데, 현재 연결된 취약점의 severity가 「" + sev + "」입니다. high/critical 취약점 노드로 증명해야 하며, low/medium 정보성 발견으로는 능력형 목표를 증명할 수 없습니다."
	}
	return ""
}
