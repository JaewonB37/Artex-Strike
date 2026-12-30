package agent

// 전체 검증 증거 심사(v0.9.30)
//
// 목표는 '증거를 썼는지'가 아니라 '증거가 피해 결론을 뒷받침하는지, SRC 검수를 통과할 수 있는지'다.
// 여기서는 순수 텍스트 규칙으로 설명 가능한 체크리스트 심사를 한 번 한다: 보고할 때 report_finding 회신에 자동으로 붙고,
// worker/reporter가 evidence_check를 직접 호출해 검토할 수도 있다.
//
// 규칙은 안내와 점수 매기기만 하고 DB 저장을 막지 않는다. 막으면 진짜 취약점을 문밖에 세우게 된다. 다만 high/critical에
// 핵심 증거가 없으면 공백을 분명히 나열하고, 자동 연속 전개 인텐트가 그 공백을 안고 보충하게 한다.

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	actool "github.com/Autumn-27/norma/tool"
)

type EvidenceCheck struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	OK       bool   `json:"ok"`
	Required bool   `json:"required"`
	Detail   string `json:"detail,omitempty"`
}

type EvidenceReview struct {
	Score       int             `json:"score"`
	SRCReady    bool            `json:"src_ready"`
	Checks      []EvidenceCheck `json:"checks"`
	Missing     []string        `json:"missing,omitempty"`
	Suggestions []string        `json:"suggestions,omitempty"`
}

var (
	evRawRequestRE = regexp.MustCompile(`(?mi)^\s*(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS)\s+\S+`)
	evResponseRE   = regexp.MustCompile(`(?i)(HTTP/\d(?:\.\d)?|Status:\s*\d{3}|状态码\s*[:：]?\s*\d{3}|상태\s*코드\s*[:：]?\s*\d{3}|"status"\s*:\s*\d{2,3})`)
	evURLRE        = regexp.MustCompile(`https?://[^\s"'<>]+`)
	evIPRE         = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}\b`)
	evTimeRE       = regexp.MustCompile(`(20\d{2}[-/]\d{1,2}[-/]\d{1,2}|\d{1,2}:\d{2}:\d{2})`)
	evMaskRE       = regexp.MustCompile(`(\*{3,}|\[redacted\]|已脱敏|打码|마스킹\s*(?:됨|된|했|처리)|비식별\s*(?:화\s*)?(?:됨|된|했|처리)|masked|x{4,})`)
	evCountRE      = regexp.MustCompile(`(?i)(?:共|总计|合计|총|합계|total|count|rows?|records?)?\s*(\d{2,})\s*(?:条|行|个|건|행|개|records?|rows?|users?|orders?|items?)`)
	evCmdExecRE    = regexp.MustCompile(`(?i)(uid=\d+|whoami|hostname|/etc/passwd|nt authority\\system|root@|administrator|命令执行回显|명령\s*실행\s*반향|id\s*[:=]\s*\d+)`)
	// 기계 검증 표시(v0.4.92): validate_finding이 출력한 PASS 표시이며 token은 8자리 hex.
	evMachineVerifyRE = regexp.MustCompile(`validate:[0-9a-f]{8}:pass`)
)

func hasAny(s string, words ...string) bool {
	for _, w := range words {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

func countSignal(s string) (int, bool) {
	m := evCountRE.FindStringSubmatch(s)
	if len(m) < 2 {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, false
	}
	return n, true
}

// ReviewEvidence는 취약점 증거 한 단락에 SRC 완전성 심사를 한다. severity는 대소문자를 구분하지 않으며,
// vulnclass는 해당 분류가 무엇을 증명해야 하는지 판단하는 데 쓴다(데이터 읽기 / 쓰기 작업 / 권한 / 명령 실행).
func ReviewEvidence(severity, vulnclass, evidence string) EvidenceReview {
	sev := strings.ToLower(strings.TrimSpace(severity))
	vc := strings.ToLower(strings.TrimSpace(vulnclass))
	text := strings.TrimSpace(evidence)
	lower := strings.ToLower(text)

	rawReq := evRawRequestRE.MatchString(text) || strings.Contains(lower, "curl ")
	resp := evResponseRE.MatchString(text)
	identity := hasAny(lower, "cookie:", "authorization:", "token", "session", "账号", "用户名", "uid=", "role", "身份", "登录态", "계정", "사용자명", "신원", "로그인 상태")
	repro := hasAny(lower, "curl ", "sqlmap", "nuclei", "python ", "python3 ", "复现步骤", "复现命令", "재현 단계", "재현 명령", "재현 절차")
	if !repro {
		repro = regexp.MustCompile(`(?m)^\s*\d+[.)、]\s*`).MatchString(text)
	}
	target := evURLRE.MatchString(text) || evIPRE.MatchString(text) || hasAny(lower, "目标", "host", "域名", "대상", "호스트", "도메인")
	stamp := evTimeRE.MatchString(text)
	noMask := !evMaskRE.MatchString(text)
	artifact := regexp.MustCompile(`artifact:\d+|save_evidence|sha256`).MatchString(lower)
	traffic := hasAny(lower, "traffic_refs", "traffic_id", "baseline", "proof", "流量 #", "流量#", "트래픽 #", "트래픽#")

	num, hasCount := countSignal(lower)
	fullExport := hasAny(lower, "全量", "完整导出", "分页取全", "所有记录", "总数", "total", "导出接口", "전체 내보내기", "전체 데이터", "전체 레코드", "모든 레코드", "총수", "총 건수", "내보내기 api")
	dataVolume := (hasCount && num >= 10) || fullExport
	sensitive := hasAny(lower, "身份证", "手机号", "手机", "邮箱", "地址", "订单", "余额", "密码", "token", "密钥", "银行卡", "email", "phone", "id_card", "password", "secret", "user_id", "用户数据", "신분증", "주민등록번호", "주민식별번호", "휴대폰", "전화번호", "이메일", "주소", "주문", "잔액", "비밀번호", "은행 카드", "카드번호", "계좌번호", "사용자 데이터")
	impactRead := dataVolume && sensitive
	writeTest := hasAny(lower, "写测试", "写入", "新增", "创建", "修改", "更新", "删除", "回读", "before", "after", "测试对象", "测试订单", "create", "update", "delete", "insert", "쓰기 테스트", "쓰기 작업", "신규 생성", "테스트 객체", "테스트 주문", "재조회", "다시 읽", "수정 전", "변경 전")
	writeReadback := hasAny(lower, "回读", "再次查询", "readback", "read back", "对比一致", "一致", "before", "after", "재조회", "다시 읽", "수정 후", "변경 후")
	permission := hasAny(lower, "越权", "水平", "垂直", "未授权", "匿名", "普通用户", "低权", "管理员", "admin", "idor", "权限矩阵", "身份矩阵", "两个账号", "两个身份", "不同用户", "권한 우회", "수평 권한", "수직 권한", "미인증", "익명", "일반 사용자", "저권한", "관리자", "권한 매트릭스", "신원 매트릭스", "두 계정", "두 신원", "다른 사용자")
	cmdExec := evCmdExecRE.MatchString(lower)
	impact := impactRead || (writeTest && writeReadback) || permission || cmdExec

	// 기계 검증 표시: validate_finding이 출력한 PASS 표시(token은 8자리 hex).
	machineVerify := evMachineVerifyRE.MatchString(evidence)

	mk := func(id, label string, ok bool, required bool, detail string) EvidenceCheck {
		return EvidenceCheck{ID: id, Label: label, OK: ok, Required: required, Detail: detail}
	}
	checks := []EvidenceCheck{
		mk("raw_request", "원본 요청/명령(메서드/경로/헤더 또는 실제 명령)", rawReq || cmdExec, true, "실제 요청 줄과 핵심 요청 헤더, 또는 실제 실행한 명령을 붙이세요. 원문이 없으면 재검토할 수 없습니다"),
		mk("response", "원본 응답/명령 출력", resp || cmdExec, true, "실제 응답 상태 코드와 핵심 본문, 또는 명령 반향을 붙이세요. 「성공 반환」이라고만 쓰면 안 됩니다"),
		mk("identity", "신원과 권한 맥락", identity, sev == "critical" || sev == "high", "어떤 계정/역할/Cookie/token을 썼는지 쓰세요. 권한 우회 유형은 반드시 두 신원이 있어야 합니다"),
		mk("reproduction", "재현 가능한 명령 또는 단계별 절차", repro, true, "curl/sqlmap/nuclei 명령이나 번호 매긴 단계를 주어 다른 사람이 따라 재현할 수 있게 하세요"),
		mk("target", "대상 주소/호스트", target, true, "전체 URL, Host 또는 IP를 쓰세요"),
		mk("timestamp", "검증 시각", stamp, false, "검증 시각을 기록해 재테스트와 증거 유효성 판단에 쓰세요"),
		mk("no_mask", "데이터 비마스킹(원값 유지)", noMask, true, "증거에 ***, [redacted], 已脱敏, 打码(마스킹)가 있으면 안 됩니다. 1차 당사자 SRC 제출에는 원값이 필요합니다"),
		mk("impact", "실제 피해 증명(읽기/쓰기/권한/명령)", impact, sev == "critical" || sev == "high", "최소 한 가지 실제 영향을 증명하세요: 데이터 읽기, 쓰기 테스트 후 다시 읽기, 권한 차이, 명령 반향"),
		mk("data_volume", "데이터 양과 민감 필드", impactRead, hasAny(vc, "泄露", "越权", "注入", "数据", "idor", "disclosure", "unauthorized", "injection", "data", "유출", "권한 우회", "인젝션", "데이터"), "최소 10건의 중복 제거 레코드 또는 전체/총수와 민감 필드 목록. 1건만 가져온 것은 증명이 아닙니다"),
		mk("write_test", "쓰기 작업 테스트(직접 만든 객체+다시 읽기+정리)", writeTest && writeReadback, hasAny(vc, "上传", "写入", "逻辑", "支付", "篡改", "upload", "write", "logic", "payment", "tamper", "업로드", "쓰기", "로직", "결제", "변조"), "쓰기 테스트는 직접 만든 테스트 객체만 수정하고 수정 전후 값을 기록해 다시 읽습니다. 운영 비즈니스 데이터를 수정하면 안 됩니다"),
		mk("permission", "권한 매트릭스/권한 우회 대조", permission, hasAny(vc, "越权", "未授权", "权限", "idor", "unauthorized", "privilege", "bypass", "access", "권한", "미인증"), "익명/일반 사용자/관리자 등 신원별로 같은 인터페이스에 대한 응답 차이를 나열하세요"),
		mk("artifact", "증거 첨부/해시", artifact, false, "대형 데이터 세트/스크린샷은 save_evidence로 등록하고 sha256과 artifact id를 기록하세요"),
		mk("traffic", "트래픽 증거 연결(baseline/proof)", traffic, false, "HTTP 취약점은 baseline과 proof 두 개의 실제 트래픽을 연결하는 것을 권장합니다"),
		// 기계 검증 항목(v0.4.92): evidence에 validate_finding의 PASS 표시(validate:<token>:pass)가 있음.
		// 필수가 아니라 가점일 뿐이다. validator의 적용 범위가 제한적이라(v1은 RCE/XSS/SSRF만) 문턱으로 쓸 수 없다.
		mk("machine_verify", "프로그래밍 방식 검증 표시(validate_finding PASS)", machineVerify, false, "validate_finding 도구로 프로그래밍 방식 검증을 실행하고, 출력된 validate:<token>:pass 표시를 evidence에 인용하세요"),
	}

	requiredCount, passedRequired := 0, 0
	missing := make([]string, 0, 4)
	suggestions := make([]string, 0, 4)
	for _, c := range checks {
		if c.Required {
			requiredCount++
			if c.OK {
				passedRequired++
			} else {
				missing = append(missing, c.Label)
			}
		}
	}
	score := 0
	if len(checks) > 0 {
		passed := 0
		for _, c := range checks {
			if c.OK {
				passed++
			}
		}
		score = passed * 100 / len(checks)
	}
	// 필수 항목을 모두 통과하고 총점이 55 이상이어야 SRC-ready다. 저위험에도 원본 요청/응답,
	// 재현 단계, 대상 주소가 있어야 하고, high/critical에는 신원, 영향 증명 등의 필수 항목이 더 있다.
	srcReady := requiredCount > 0 && passedRequired == requiredCount && score >= 55
	if !noMask {
		suggestions = append(suggestions, "마스킹/비식별화한 필드를 원값으로 되돌리세요. 1차 당사자 SRC 제출에는 완전한 증거가 필요하며 비식별화하면 증거 부족으로 판정됩니다.")
	}
	if !impactRead && !cmdExec && !permission && !(writeTest && writeReadback) {
		suggestions = append(suggestions, "실제 영향 검증을 한 번 보충하세요: 10건 이상 또는 전체 데이터 읽기, 쓰기 테스트 후 다시 읽기, 두 신원 권한 대조, 또는 명령 실행 반향.")
	}
	if !artifact && (impactRead || writeTest) {
		suggestions = append(suggestions, "전체 데이터 세트/샘플을 디스크에 저장하고 save_evidence로 등록한 뒤(kind=data, note에 레코드 수와 필드), 보고서에서 artifact id를 인용하세요.")
	}
	if !traffic && (rawReq || resp) {
		suggestions = append(suggestions, "traffic_refs로 baseline(정상 요청)과 proof(익스플로잇 요청)를 연결해 재검토하기 쉽게 하세요.")
	}
	return EvidenceReview{Score: score, SRCReady: srcReady, Checks: checks, Missing: missing, Suggestions: suggestions}
}

// evidenceCheck는 agent가 스스로 검토할 때 쓰는 읽기 전용 도구다: 증거 텍스트를 바로 심사할 수도 있고,
// finding_node_id를 넘겨 등록된 취약점 노드의 payload(summary/evidence.poc)를 읽을 수도 있다.
func (t *ToolSet) evidenceCheck() actool.CoreTool {
	return readTool("evidence_check",
		"취약점 증거가 피해 결론을 뒷받침하고 SRC 검수를 통과할 수 있는지 심사합니다(원본 요청/응답, 재현 명령, 신원, 데이터 양/민감 필드, 권한 또는 쓰기 테스트, 마스킹 여부, 첨부/트래픽 연결). 보고 전에 한 번 실행해 missing에 따라 보완하세요. high/critical은 핵심 항목이 빠진 채 끝내지 않는 것을 권장합니다.",
		obj(map[string]any{
			"evidence":        str("심사할 증거 텍스트(선택; finding_node_id와 둘 중 하나 또는 둘 다. 둘 다 주면 evidence 기준)"),
			"finding_node_id": idp("선택: 등록된 취약점의 탐색 노드 ID. payload의 summary/evidence.poc/vulnclass/severity를 읽습니다"),
			"severity":        str("critical|high|medium|low(선택, 기본은 노드에서 읽거나 medium)"),
			"vulnclass":       str("취약점 유형(선택, 이 유형에 반드시 보충할 항목을 판단하는 데 씀)"),
		}),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				Evidence      string `json:"evidence"`
				FindingNodeID int64  `json:"finding_node_id"`
				Severity      string `json:"severity"`
				VulnClass     string `json:"vulnclass"`
			}
			if err := json.Unmarshal(in, &a); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			source := "input"
			if strings.TrimSpace(a.Evidence) == "" && a.FindingNodeID > 0 {
				if t.ts == nil {
					return actool.Errorf("현재 agent에 작업 탐색 그래프 컨텍스트가 없습니다. 증거 텍스트를 evidence 파라미터로 직접 넘기세요"), nil
				}
				n, err := t.ts.GetNode(a.FindingNodeID)
				if err != nil || n == nil {
					return actool.Errorf("finding_node_id가 존재하지 않거나 읽을 수 없습니다"), nil
				}
				var p struct {
					VulnClass string `json:"vulnclass"`
					Name      string `json:"name"`
					Severity  string `json:"severity"`
					Summary   string `json:"summary"`
					Evidence  struct {
						PoC string `json:"poc"`
					} `json:"evidence"`
				}
				_ = json.Unmarshal(n.Payload, &p)
				if a.VulnClass == "" {
					a.VulnClass = p.VulnClass
				}
				if a.Severity == "" {
					a.Severity = p.Severity
				}
				if strings.TrimSpace(a.Evidence) == "" {
					a.Evidence = strings.TrimSpace(p.Summary + "\n" + p.Evidence.PoC)
				}
				source = fmt.Sprintf("finding_node:%d", a.FindingNodeID)
			}
			if strings.TrimSpace(a.Evidence) == "" {
				return actool.Errorf("evidence 텍스트나 finding_node_id가 필요합니다"), nil
			}
			if a.Severity == "" {
				a.Severity = "medium"
			}
			review := ReviewEvidence(a.Severity, a.VulnClass, a.Evidence)
			return jsonResult(map[string]any{"source": source, "review": review})
		})
}
