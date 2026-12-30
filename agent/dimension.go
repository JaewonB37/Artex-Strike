package agent

import (
	"encoding/json"
	"strings"
)

// 인텐트 차원(v0.7.0): 「같은 자산×같은 기법에서 산출 0」을 결정적으로 중복 제거하는 데 쓴다.
// planner가 dimension을 명시할 수도 있고 summary에서 추론할 수도 있다. 둘 다 여기로 정규화된다.
const (
	dimRecon       = "recon"
	dimAuthz       = "authz"
	dimInjection   = "injection"
	dimUpload      = "upload"
	dimSSRF        = "ssrf"
	dimRCE         = "rce"
	dimCredReuse   = "cred-reuse"
	dimDataExport  = "data-export"
	dimPayment     = "payment"
	dimPrivesc     = "privesc"
	dimLateral     = "lateral"
	dimPersistence = "persistence"
)

var dimensionAliases = map[string]string{
	"recon": "recon", "reconnaissance": "recon", "侦察": "recon", "信息收集": "recon", "정찰": "recon", "정보수집": "recon", "정보 수집": "recon",
	"authz": "authz", "authorization": "authz", "idor": "authz", "unauthorized access": "authz", "authentication bypass": "authz", "越权": "authz", "权限": "authz", "권한 우회": "authz", "권한우회": "authz", "접근제어": "authz",
	"injection": "injection", "sqli": "injection", "xss": "injection", "ssti": "injection", "注入": "injection", "주입": "injection", "인젝션": "injection",
	"upload": "upload", "arbitrary file upload": "upload", "上传": "upload", "文件上传": "upload", "업로드": "upload", "파일 업로드": "upload",
	"ssrf": "ssrf", "ssrf-probe": "ssrf",
	"rce": "rce", "command": "rce", "exec": "rce", "deserialization": "rce", "命令执行": "rce", "代码执行": "rce", "명령 실행": "rce", "코드 실행": "rce",
	"cred-reuse": "cred-reuse", "cred": "cred-reuse", "credential": "cred-reuse", "weak password": "cred-reuse", "凭据": "cred-reuse", "密码复用": "cred-reuse", "자격증명": "cred-reuse", "자격 증명": "cred-reuse", "비밀번호 재사용": "cred-reuse",
	"data-export": "data-export", "data": "data-export", "export": "data-export", "information disclosure": "data-export", "arbitrary file read": "data-export", "取数": "data-export", "数据导出": "data-export", "데이터 추출": "data-export", "데이터 내보내기": "data-export",
	"payment": "payment", "pay": "payment", "business logic": "payment", "支付": "payment", "资金": "payment", "订单": "payment", "결제": "payment", "자금": "payment", "주문": "payment",
	"privesc": "privesc", "privilege": "privesc", "privilege escalation": "privesc", "提权": "privesc", "권한 상승": "privesc", "권한상승": "privesc",
	"lateral": "lateral", "横向": "lateral", "수평 이동": "lateral", "측면 이동": "lateral",
	"persistence": "persistence", "persist": "persistence", "持久化": "persistence", "权限维持": "persistence", "后门": "persistence", "지속성": "persistence", "백도어": "persistence",
}

// dimensionInferRules는 우선순위가 높은 것부터 summary와 매칭한다(첫 매칭이 적용됨).
//
// v0.13 감사 VULN #2: 옛 표는 「密码/token/内网/解析」 같은 범용 단어를 cred-reuse/lateral/
// upload에 넣고 authz/ssrf/recon보다 앞에 두었다. 그래서 초반 서브도메인 인텐트의 「DNS 解析」이 upload로,
// 「伪造 token 越权」이 자격 증명 재사용으로, 「SSRF 探测内网」이 측면 이동으로 기록되어 커버리지 매트릭스와 같은 차원
// 중복 제거가 함께 어긋났다. 지금은 구체적 단어가 우선이고(ssrf/upload/rce/injection/authz), 범용 단어는
// 영역이 한정된 형태(「密码复用」「内网横向」「文件解析漏洞」)만 남겼으며, recon이 폴백이고, 지금까지
// 빠져 있던 persistence 차원을 보충했다(dimensionTips에는 진작 있었지만 추론 표에는 없었다).
var dimensionInferRules = []struct {
	dim string
	kws []string
}{
	{dimPayment, []string{"支付", "改价", "回调", "结算", "资金", "退款", "payment", "checkout", "business logic", "订单状态", "결제", "가격 변조", "콜백", "정산", "자금", "환불", "주문 상태"}},
	{dimPrivesc, []string{"提权", "root", "sudo", "suid", "系统权限", "privesc", "privilege escalation", "권한 상승", "시스템 권한"}},
	{dimSSRF, []string{"ssrf", "元数据", "metadata", "内网探测", "回连", "메타데이터", "내부망 탐지", "역연결"}},
	{dimUpload, []string{"上传", "upload", "arbitrary file upload", "文件包含", "文件解析漏洞", "업로드", "파일 포함", "파일 파싱 취약점"}},
	{dimRCE, []string{"命令执行", "代码执行", "rce", "getshell", "webshell", "反序列化", "deserialization", "模板注入", "ssti", "명령 실행", "코드 실행", "역직렬화", "템플릿 주입"}},
	{dimInjection, []string{"注入", "sqli", "sql", "xss", "injection", "주입", "인젝션"}},
	{dimDataExport, []string{"取数", "导出", "批量数据", "未授权读", "数据面", "export", "dump", "heapdump", "information disclosure", "arbitrary file read", "데이터 추출", "내보내기", "대량 데이터", "미인증 읽기"}},
	{dimAuthz, []string{"越权", "idor", "权限绕过", "未授权访问", "authz", "unauthorized access", "authentication bypass", "권한 우회", "미인증 접근"}},
	{dimCredReuse, []string{"凭据", "口令", "密码复用", "密码爆破", "密码喷洒", "默认口令", "弱口令", "撞库", "复用泄露", "ak/sk", "accesskey", "credential", "weak password", "login as", "자격 증명", "비밀번호 재사용", "비밀번호 무차별", "비밀번호 스프레이", "기본 비밀번호", "약한 비밀번호", "크리덴셜 스터핑"}},
	{dimLateral, []string{"横向", "内网横向", "内网数据库", "内网穿透", "跳板", "lateral", "pivot", "수평 이동", "내부망 수평", "내부망 데이터베이스", "점프 호스트"}},
	{dimPersistence, []string{"权限维持", "持久化", "后门", "persistence", "권한 유지", "지속성", "백도어"}},
	{dimRecon, []string{"侦察", "枚举", "扫描", "指纹", "目录", "子域", "端口", "dns", "recon", "接口测绘", "提取接口", "정찰", "열거", "스캔", "지문", "디렉터리", "서브도메인", "포트", "인터페이스 측량"}},
}

func normalizeDimension(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return ""
	}
	if d, ok := dimensionAliases[s]; ok {
		return d
	}
	// "authz/登录后越权"(로그인 후 권한 우회) 같은 복합 값을 허용한다. 식별 가능한 첫 token을 취한다.
	for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == '/' || r == ',' || r == '|' || r == ' ' }) {
		if d, ok := dimensionAliases[strings.TrimSpace(part)]; ok {
			return d
		}
	}
	return ""
}

// 차원 키워드는 goal_coverage.go의 aliasMatch를 재사용한다. 순수 ASCII 키워드는 단어 전체로 매칭하고(앞뒤가
// ASCII 문자/숫자가 아니어야 하며, 중국어·공백·문장 부호는 모두 경계로 쳐서 「sql盲注」「提权到root」는 그대로 매칭된다),
// 공백/기호가 든 키워드(「sql 注入」「ak/sk」)는 여전히 부분 문자열로 매칭한다. strings.Contains를 쓰지 않는 이유는
// 짧은 단어가 긴 영어 단어에 먹히기 때문이다. mysql/postgresql이 「sql」에, sourcemap이 「rce」에 매칭된다. 운영 환경에서
// 「mysql 弱口令」(mysql 약한 비밀번호)이 인젝션 차원으로 기록된 원인이 바로 이것이다.
func inferDimension(text string) string {
	low := strings.ToLower(text)
	for _, rule := range dimensionInferRules {
		for _, kw := range rule.kws {
			if aliasMatch(low, kw) {
				return rule.dim
			}
		}
	}
	return ""
}

// intentDimension은 인텐트의 최종 차원을 반환한다. 명시값이 우선이고, 없으면 summary에서 추론한다.
func intentDimension(explicit, summary string) string {
	if d := normalizeDimension(explicit); d != "" {
		return d
	}
	return inferDimension(summary)
}

// IntentDimension은 intentDimension의 내보내기 별칭이다. server 패키지가 종료 상태 경험을 쓸 때
// agent와 같은 정규화를 써야 두 곳이 서로 다른 차원을 추론하는 일을 막을 수 있다.
func IntentDimension(explicit, summary string) string { return intentDimension(explicit, summary) }

// dimOther는 분류할 수 없는 차원이다(종료 상태 경험과 커버리지 매트릭스가 폴백으로 사용).
const dimOther = "other"

// dimensionOrder는 커버리지 매트릭스/보고서의 고정 표시 순서다(dimOther는 미포함, 호출 측이 필요 시 추가).
var dimensionOrder = []string{
	dimRecon, dimAuthz, dimInjection, dimUpload, dimSSRF, dimRCE,
	dimCredReuse, dimDataExport, dimPayment, dimPrivesc, dimLateral, dimPersistence,
}

// dimensionTips는 차원별 「어떻게 테스트하는가」 한 문장이다(커버리지 공백과 보고서에서 재사용).
var dimensionTips = map[string]string{
	dimRecon:      "자산에 대해 DNS/포트/핑거프린트/디렉터리와 인터페이스를 발견하고 결과를 자산에 기록합니다.",
	dimAuthz:      "A/B 이중 신원으로 대조: 토큰 없음, 빈 토큰, 객체 id 변경, 일반 사용자의 관리 API 접근.",
	dimInjection:  "파라미터 위치/JSON 필드/cookie에 읽기 전용 인젝션 탐지(sqlmap level2 risk1 또는 동등한 수동 payload).",
	dimUpload:     "업로드 입구를 찾아 유형/확장자/내용/경로 우회를 테스트합니다(능력만 검증하고 백도어는 남기지 않음).",
	dimSSRF:       "URL 파라미터, 이미지 프록시, webhook, 내보내기 콜백을 확인하고 콜백 수신으로 검증합니다.",
	dimRCE:        "컴포넌트 핑거프린트로 CVE를 찾은 뒤 실제로 트리거합니다. 컴포넌트 단서가 없으면 해당 없음으로 기록합니다.",
	dimCredReuse:  "획득한 자격 증명으로 같은 클러스터/같은 템플릿의 로그인과 API를 시도하되, 먼저 잠금 정책을 확인합니다.",
	dimDataExport: "도달 가능함이 증명된 API에 대해 최소한의 읽기 전용 데이터 획득 증명을 하고 필드와 건수를 기록합니다.",
	dimPayment:    "금액/수량/쿠폰/주문 귀속/콜백 서명 검증/환불 멱등성을 테스트하며, 샌드박스나 테스트 가맹점을 씁니다.",
	dimPrivesc:    "현재 권한에서 권한 상승 경로를 시도하고 전제 조건과 검증 결과를 기록합니다.",
	dimLateral:    "현재 거점에서 측면 이동 도달 가능성을 시도하되, 귀속이 증명된 대역만 공격합니다.",
	dimOther:      "분류할 수 없는 발견은 수동으로 재검토합니다.",
}

// DimensionTip은 차원의 한 문장 공략 힌트를 반환한다. 알 수 없는 차원이면 빈 문자열을 반환한다.
func DimensionTip(dim string) string { return dimensionTips[dim] }

// DimensionOrder returns the canonical display/aggregation order.
func DimensionOrder() []string {
	out := make([]string, len(dimensionOrder))
	copy(out, dimensionOrder)
	return out
}

// DimensionLabel은 차원의 표시 라벨을 반환한다(프롬프트/보고서/성찰 블록 공용).
func DimensionLabel(dim string) string {
	switch dim {
	case dimRecon:
		return "정찰"
	case dimAuthz:
		return "권한 우회/미인증"
	case dimInjection:
		return "인젝션"
	case dimUpload:
		return "파일 업로드"
	case dimSSRF:
		return "SSRF"
	case dimRCE:
		return "명령 실행"
	case dimCredReuse:
		return "자격 증명 재사용"
	case dimDataExport:
		return "데이터 내보내기"
	case dimPayment:
		return "결제/비즈니스 로직"
	case dimPrivesc:
		return "권한 상승"
	case dimLateral:
		return "수평 이동"
	case dimPersistence:
		return "권한 유지"
	case dimOther:
		return "기타"
	}
	return dim
}

// IsExploitDimension은 해당 차원이 「활용/심층 공략」 유형인지 판단한다. 이런 인텐트는 흔히
// 수십 번의 연속 요청과 다단계 체인(자격 증명 확보→로그인→권한 상승→데이터 확보)이 필요하므로 리스의 실경과 시간을 늘려 준다.
func IsExploitDimension(dim string) bool {
	switch dim {
	case dimInjection, dimUpload, dimSSRF, dimRCE, dimCredReuse, dimDataExport, dimPayment, dimPrivesc, dimLateral:
		return true
	}
	return false
}

// ExploitDimensionFromPayload는 인텐트 노드 payload(JSON)에서 dimension/summary를 꺼내 판정한다.
// payload 파싱에 실패하면 false를 반환한다(보수적: 완화하지 않음).
func ExploitDimensionFromPayload(payload json.RawMessage) bool {
	if len(payload) == 0 {
		return false
	}
	var m map[string]any
	if json.Unmarshal(payload, &m) != nil {
		return false
	}
	explicit, _ := m["dimension"].(string)
	summary, _ := m["summary"].(string)
	if summary == "" {
		summary, _ = m["title"].(string)
	}
	return IsExploitDimension(intentDimension(explicit, summary))
}
