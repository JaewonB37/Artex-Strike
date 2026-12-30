package agent

// 취약점 정보 도구(vulnintel): worker/planner/mainagent가 대상 컴포넌트를 식별한 뒤
// search_vulns로 공개된 알려진 취약점을 조회하고(CISA KEV 우선 정렬), get_vuln으로 단건 상세
// (전체 설명 + CPE criteria 버전 구간 + 참고 링크)를 가져와 익스플로잇 경로를 정한다.
// 정보 저장소는 전체에서 공유되고 agent에는 읽기 전용이므로 패키지 수준 주입을 쓴다(ToolResolve 훅과 같은 방식).
// server 시작 시 Set 한 번. nil = 도구는 쓸 수 있지만 미활성임을 안내한다(asset 도구의 guard와 일치).

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	actool "github.com/Autumn-27/norma/tool"

	"github.com/chu0119/pojun/resource"
	"github.com/chu0119/pojun/selfupdate"
	"github.com/chu0119/pojun/vulnintel"
)

// vulnintelStore is process-wide (set once at server startup); safe for
// concurrent ToolSets because the store is read-only from the agent's side.
var vulnintelStore *vulnintel.Store

// SetVulnIntelStore wires the shared intel store; nil disables the tools.
func SetVulnIntelStore(s *vulnintel.Store) { vulnintelStore = s }

// nucleiTemplatesDir is the local nuclei-templates checkout (empty = scan tool
// unavailable). Set alongside the store at startup.
var nucleiTemplatesDir string

// SetNucleiTemplatesDir wires the template tree path; empty disables scan tool.
func SetNucleiTemplatesDir(dir string) { nucleiTemplatesDir = dir }

// cweSkillIndex는 CWE 번호를 tags.cwe로 표시된 방법론 skill(디렉터리 이름)에 매핑한다.
// server 시작 시 skills 디렉터리의 SKILL.md frontmatter로 만든다(server.BuildCweSkillIndex).
// 주입되지 않으면(nil/빈 값) 도구 출력에 related_skills 필드가 나오지 않는다. 연동은 순수한 증분이다.
// 역량 비교 M1의 마지막 고리다: 'CVE 조회 → 해당 방법론 skill 자동 안내'.
var cweSkillIndex atomic.Value // map[string][]string

// SetCweSkillIndex wires the CWE→skills mapping.
func SetCweSkillIndex(idx map[string][]string) { cweSkillIndex.Store(idx) }

// relatedSkillsFor는 주어진 CWE 중 하나라도 다루는 skill 이름 목록을 중복 없이 반환한다.
func relatedSkillsFor(cwes []string) []string {
	raw, _ := cweSkillIndex.Load().(map[string][]string)
	if len(raw) == 0 || len(cwes) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, c := range cwes {
		for _, s := range raw[strings.ToUpper(strings.TrimSpace(c))] {
			if !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
	}
	return out
}

// vulnDetailWithSkills는 VulnDetail 위에 skill 연동 필드를 덧붙인다
// (임베드된 평면 직렬화이며, 연동이 없으면 필드가 빠져 원래와 형태가 완전히 같다).
type vulnDetailWithSkills struct {
	*vulnintel.VulnDetail
	RelatedSkills []string `json:"related_skills,omitempty"`
	SkillNote     string   `json:"skill_note,omitempty"`
}

// searchVulns exposes product-keyed CVE retrieval. Version matching against
// NVD criteria is intentionally returned as raw material (criteria text + a
// coarse "version seen" flag) — the LLM judges applicability, structured CPE
// range math is a later batch.
func (t *ToolSet) searchVulns() actool.CoreTool {
	return readTool(
		"search_vulns",
		"컴포넌트 이름으로 【공개된 알려진 취약점】 DB(NVD + GitHub Advisory Database + CISA KEV 실제 악용 목록)를 검색합니다."+
			"대상 컴포넌트(Web 미들웨어/프레임워크/서비스/펌웨어 등)를 식별하면 먼저 여기를 조회하세요: KEV 표시=실제 악용됨, 우선 고려;"+
			"결과의 cvss_score와 severity는 우선순위 정렬에 쓰고, epss는 30일 안에 악용될 확률입니다(0–1, 높을수록 공략할 가치가 큼)."+
			"기본 정렬: KEV > EPSS > 버전 구간 일치 > CVSS.\n"+
			"version 파라미터를 주면 버전 판정을 할 수 있습니다:\n"+
			"  - version_in_range=true → 대상 버전이 **영향 구간 안에 있음**(공략 대상)\n"+
			"  - version_in_range=false → 대상 버전이 영향 구간에 **없음**(보통 공략 불필요)\n"+
			"  - 이 필드 없음 → 구조화된 구간이 없으므로 버전 영향 여부를 직접 판단해야 함(get_vuln으로 cpe_criteria의 버전 구간 문법 확인)\n"+
			"**version_in_range=false가 안전을 뜻하지는 않습니다** — 어떤 DB는 버전 구간 자체가 잘못되었거나 빠져 있으므로,"+
			"확실하지 않으면 get_vuln으로 원본 구간과 참고 링크를 보세요.\n"+
			"source 필드는 이 항목이 nvd에서 왔는지 ghsa에서 왔는지 표시합니다: GHSA의 버전 구간은 필수 항목이라(신뢰도가 더 높음),"+
			"NVD는 새로 공개된 CVE를 비워 두는 경우가 많습니다.\n"+
			"반환 개수가 제한되므로, 일치가 많으면 limit을 올리거나 vendor로 좁히세요.",
		obj(map[string]any{
			"product": str("컴포넌트 이름, 예: httpd / nginx / thinkphp / tomcat / weblogic; % 와일드카드 지원"),
			"vendor":  str("벤더 이름 필터(선택), 예: apache / oracle, 같은 이름의 컴포넌트를 구분하는 데 씀"),
			"version": str("대상 버전(선택, 예: 2.4.49): CPE 버전 구간에 일치한 결과에 version_seen_in_criteria 표시"),
			// limit은 정수 인자다. 예전에 obj(...)(중첩 객체)로 잘못 써서 검증기가 모델에
			// `limit: {}`를 요구했다. 실측에서 41회 호출이 모두
			// "invalid tool input: limit: expected object"를 냈고, 이 도구는 절반이 못 쓰는 상태였다.
			"limit": intp("반환 개수 상한(기본 20, 최대 50)"),
		}, "product"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			if vulnintelStore == nil {
				return actool.Errorf("search_vulns 비활성: 취약점 정보 DB가 초기화되지 않았습니다"), nil
			}
			var a struct {
				Product string `json:"product"`
				Vendor  string `json:"vendor"`
				Version string `json:"version"`
				Limit   int    `json:"limit"`
			}
			_ = json.Unmarshal(in, &a)
			if strings.TrimSpace(a.Product) == "" {
				return actool.Errorf("product는 비어 있을 수 없습니다"), nil
			}
			hits, err := vulnintelStore.SearchVulns(context.Background(), a.Vendor, a.Product, a.Version, a.Limit)
			if err != nil {
				return actool.Errorf("취약점 검색 실패: " + err.Error()), nil
			}
			if len(hits) == 0 {
				return jsonResult(map[string]any{
					"count": 0,
					"note":  "이 컴포넌트 이름은 정보 DB에 일치 항목이 없습니다(철자가 CPE 이름과 다를 수 있으니 httpd/IIS 같은 흔한 약칭으로 바꿔 보세요. 또는 이 컴포넌트에 최근 알려진 취약점이 없음)",
				})
			}
			kev := 0
			for _, h := range hits {
				if h.KEV {
					kev++
				}
			}
			res := map[string]any{
				"count":           len(hits),
				"kev_count":       kev,
				"vulnerabilities": hits,
				"note":            "kev=true는 CISA가 실제 악용을 확인했다는 뜻으로 가치가 가장 높습니다. 다음 단계로 get_vuln으로 개별 상세(영향 버전 구간/참고 링크)를 보세요",
			}
			// CWE→skill 연동: 적중 항목에 CWE가 있으면 해당 방법론 skill을 안내한다.
			var allCWEs []string
			for _, h := range hits {
				allCWEs = append(allCWEs, h.Cwes...)
			}
			if skills := relatedSkillsFor(allCWEs); len(skills) > 0 {
				res["related_skills"] = skills
			}
			return jsonResult(res)
		},
	)
}

// getVuln exposes the full record for one CVE.
func (t *ToolSet) getVuln() actool.CoreTool {
	return readTool(
		"get_vuln",
		"알려진 취약점 한 건의 전체 상세를 가져옵니다: 영문 원본 설명, CVSS 점수와 벡터, KEV 여부,"+
			"cpe_criteria(NVD의 영향 범위 원문, cpe:2.3:a:벤더:컴포넌트:버전:... 문자열,"+
			"versionEndExcluding / versionStartIncluding 등 구간 필드와 함께 영향 범위를 표현),"+
			"references(익스플로잇/공지/패치 링크). 대상 버전이 해당되는지, 기존 익스플로잇을 어디서 찾을지 판단하는 데 쓰세요.",
		obj(map[string]any{
			"cve_id": str("CVE 번호, 예: CVE-2021-41773"),
		}, "cve_id"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			if vulnintelStore == nil {
				return actool.Errorf("get_vuln 비활성: 취약점 정보 DB가 초기화되지 않았습니다"), nil
			}
			var a struct {
				CVEID string `json:"cve_id"`
			}
			_ = json.Unmarshal(in, &a)
			if strings.TrimSpace(a.CVEID) == "" {
				return actool.Errorf("cve_id는 비어 있을 수 없습니다"), nil
			}
			d, err := vulnintelStore.GetVuln(context.Background(), a.CVEID)
			if err != nil {
				return actool.Errorf("취약점 조회 실패: " + err.Error()), nil
			}
			if d == nil {
				return actool.Errorf(a.CVEID + "은(는) 정보 DB에 없습니다(DB는 공개 동기화된 데이터 소스만 수록)"), nil
			}
			if skills := relatedSkillsFor(d.Cwes); len(skills) > 0 {
				return jsonResult(vulnDetailWithSkills{
					VulnDetail:    d,
					RelatedSkills: skills,
					SkillNote:     "이 방법론 skill들이 해당 취약점의 CWE 번호를 태그했습니다 — 깊이 검증하기 전에 Skill 도구로 해당 차원(권한 우회/주입/경쟁 상태 등의 검증 절차와 증거 요건)을 불러올 수 있습니다",
				})
			}
			return jsonResult(d)
		},
	)
}

// searchRecentCritical exposes "what critical CVEs came out recently".
//
// search_vulns와의 분담:
//   - search_vulns는 **컴포넌트**로 조회한다('이것은 nginx'임을 알고 nginx에 어떤 취약점이 있는지 묻는다);
//   - 이 도구는 **시간**으로 조회한다('최근 7일에 어떤 고위험이 나왔는지' 묻는다). 컴포넌트 이름이나
//     CVE 번호를 미리 알 필요가 없다.
//
// 필요한 이유(2026-10-22 조사): worker가 자산 하나를 스캔하면 자산 핑거프린트는 흔히
// 'PHP/8.1.2' 같은 형태라 PHP를 조회해야 함은 알지만 **방금 무엇이 나왔는지는 모른다**. 그런데 고위험
// 취약점의 가치가 있는 기간은 바로 공개 직후 며칠이다. 이 도구가 있으면 컴포넌트를 찾자마자
// '최근 PHP에 어떤 고위험이 나왔는지' 바로 물을 수 있다.
//
// version_undetermined=true는 NVD가 영향받는 버전 구간을 아직 채우지 않았다는 뜻이다. **대상
// 버전이 영향받지 않는다는 뜻이 아니며**, 오히려 먼저 볼 가치가 있다(막 공개된 고위험은 보통 버전 구간이 아직 없다).
func (t *ToolSet) searchRecentCritical() actool.CoreTool {
	return readTool(
		"search_recent_critical",
		"【최근 공개된 고위험 취약점】(CVSS≥9.0 또는 CISA KEV 실제 악용)을 조회합니다."+
			"사용법: 어떤 컴포넌트/자산을 스캔한 뒤(지문 예: PHP/8.1.2, Apache httpd 2.4.49),"+
			"「최근 이 방향에 어떤 고위험이 나왔나」를 묻는 데 쓰세요 — CVE 번호를 미리 알 필요가 없습니다."+
			"결과의 products 필드는 영향받는 제품(vendor/product)이며, 이것을 대상"+
			"지문과 비교하세요. version_undetermined=true는 NVD가 아직 영향 버전 구간을 채우지 않았다는 뜻이며,"+
			"【당신의 버전이 영향받지 않는다는 뜻이 아닙니다】 — 갓 공개된 취약점은 보통 버전 정보가 아직 없으므로, 우선"+
			"벤더 advisory를 조회해(get_vuln으로 refs의 GHSA/보안 공지 확인) 영향 버전을 확인한 뒤,"+
			"scan_with_nuclei나 수동 구성으로 검증하세요.",
		obj(map[string]any{
			"days":  intp("돌아볼 일수(기본 7, 최대 90). 갓 공개된 취약점은 작은 값(3~14)이면 됩니다"),
			"limit": intp("반환 개수 상한(기본 20, 최대 100)"),
		}),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			if vulnintelStore == nil {
				return actool.Errorf("search_recent_critical 비활성: 취약점 정보 DB가 초기화되지 않았습니다"), nil
			}
			var a struct {
				Days  int `json:"days"`
				Limit int `json:"limit"`
			}
			_ = json.Unmarshal(in, &a)
			if a.Days < 0 {
				return actool.Errorf("days는 음수일 수 없습니다"), nil
			}
			if a.Days > 90 {
				a.Days = 90
			}
			hits, err := vulnintelStore.SearchRecentCritical(context.Background(), a.Days, a.Limit)
			if err != nil {
				return actool.Errorf("최근 고위험 취약점 조회 실패: " + err.Error()), nil
			}
			if len(hits) == 0 {
				return jsonResult(map[string]any{
					"count": 0,
					"note":  "최근 기간에 정보 DB에 새 고위험 취약점이 없습니다(빠른 채널은 CVSS≥9.0 또는 KEV 기준으로 수록; DB는 공개 동기화된 데이터 소스만 수록)",
				})
			}
			undet := 0
			for _, h := range hits {
				if h.VersionUndetermined {
					undet++
				}
			}
			return jsonResult(map[string]any{
				"count":                len(hits),
				"version_undetermined": undet,
				"vulnerabilities":      hits,
				"note":                 "version_undetermined=true 항목은 NVD가 영향 버전 구간을 채우지 않았다는 뜻입니다 — 영향이 없다는 뜻이 아니니 벤더 advisory를 먼저 확인하세요",
			})
		},
	)
}

// getPoc exposes aggregated PoC/EXP entries for one CVE.
func (t *ToolSet) getPoc() actool.CoreTool {
	return readTool(
		"get_poc",
		"알려진 취약점 한 건의 【기존 PoC/익스플로잇】 모음을 가져옵니다: 그 CVE를 인용하는 GitHub 공개 저장소,"+
			"스타 수 순 정렬. 먼저 search_vulns로 취약점이 있는지 확인한 뒤 get_poc로 기존 탄약을 찾으세요. 반환되는 것은"+
			"저장소 주소와 설명이며 대신 실행하지 않습니다 — Bash로 clone/저장소 내용을 분석하고 그 설명에 따라 익스플로잇을 구성하세요."+
			"일치가 없다는 것은 공개 저장소에 기존 코드가 없다는 뜻일 뿐, 취약점을 악용할 수 없다는 뜻이 아닙니다.",
		obj(map[string]any{
			"cve_id": str("CVE 번호, 예: CVE-2021-41773"),
		}, "cve_id"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			if vulnintelStore == nil {
				return actool.Errorf("get_poc 비활성: 취약점 정보 DB가 초기화되지 않았습니다"), nil
			}
			var a struct {
				CVEID string `json:"cve_id"`
			}
			_ = json.Unmarshal(in, &a)
			if strings.TrimSpace(a.CVEID) == "" {
				return actool.Errorf("cve_id는 비어 있을 수 없습니다"), nil
			}
			hits, err := vulnintelStore.GetPoCs(context.Background(), a.CVEID)
			if err != nil {
				return actool.Errorf("PoC 조회 실패: " + err.Error()), nil
			}
			return jsonResult(map[string]any{
				"count": len(hits),
				"pocs":  hits,
			})
		},
	)
}

// nucleiSeverityRE는 severity 인자의 형태를 제한하여 임의의 텍스트가 명령줄에 이어 붙는 일을 막는다.
var nucleiSeverityRE = regexp.MustCompile(`^(?i)(critical|high|medium|low|info)(,(critical|high|medium|low|info))*$`)

// shellJoinArgs는 argv의 항목마다 작은따옴표로 감싸 shell에 넘길 수 있는 명령줄로 이어 붙인다.
// strings.Join을 바로 쓰면 안 된다: target 안의 & ; $() 백틱을 shell이 해석한다
// (실측에서 https://t/api?id=1&x=2의 &가 백그라운드 기호로 처리되어 스캔이 절반만 돌았다).
func shellJoinArgs(args []string) string {
	out := make([]string, 0, len(args))
	for _, a := range args {
		out = append(out, quoteShell(a))
	}
	return strings.Join(out, " ")
}

// nucleiScanArgs는 도구 입력 인자와 현재 출구 프록시를 vulnintel.ScanArgs로 매핑한다.
// 출구는 여기 한 곳에서만 연결한다: egressProxy는 SetEgressProxy가 주입하며(worker/planner/mainagent
// 세 곳에서 조립) Bash의 HTTP(S)_PROXY와 출처가 같다. 별도 함수로 둔 것은 nuclei나 PG 없이도 단언할 수 있게 하기 위해서다.
func (t *ToolSet) nucleiScanArgs(target, cveID, severity string) vulnintel.ScanArgs {
	return vulnintel.ScanArgs{
		Target:       target,
		CVEID:        cveID,
		Severity:     severity,
		TimeoutTotal: 10 * time.Minute,
		Proxy:        t.egressProxy,
		// 자원 적응(기본 꺼짐): 용량이 작으면 계획에 따라 속도를 낮춘다. 켜지 않으면 0이라 -rate-limit을
		// 추가하지 않으며 명령은 업그레이드 전과 같다. 150은 nuclei의 흔한 기본 수준이다.
		RateLimit: resource.NucleiRateLimit(150),
	}
}

// nucleiBashCommand는 ScanArgs를 Bash에 바로 넘길 명령 문자열로 바꾼다: 인자마다 작은따옴표로 감싸고,
// GNU timeout이 있고 Windows가 아니면 전체 타임아웃을 한 겹 더 씌운다. 따로 뽑은 이유: 콜백 앞에 바이너리와
// 입력 인자 검증이 있어 단위 테스트가 -proxy 주입과 따옴표 처리에 닿지 못했고, 이전에는 사람이 확인할 수밖에 없었다.
func nucleiBashCommand(templatesDir string, a vulnintel.ScanArgs) (string, error) {
	cmd, cancel, err := vulnintel.BuildNucleiCmd(context.Background(), templatesDir, a)
	if err != nil {
		return "", err
	}
	defer cancel()
	run := shellJoinArgs(cmd.Args)
	// 전체 타임아웃: GNU timeout이 있으면 한 겹 씌우고(운영 Linux에는 기본으로 있음), 없으면 Bash 도구 자체의 타임아웃에 의존한다.
	// 초 수는 TimeoutTotal에서 도출하며 BuildNucleiCmd와 EffectiveTimeout의 0→10m /
	// >30m→30m 제한을 공유하여 두 곳의 규칙이 어긋나지 않게 한다. BuildNucleiCmd의 context 타임아웃은 실행되는 일이 없고
	// 실제 상한은 여기에 있다.
	if tp, terr := exec.LookPath("timeout"); terr == nil && runtime.GOOS != "windows" {
		secs := int(vulnintel.EffectiveTimeout(a.TimeoutTotal) / time.Second)
		run = quoteShell(tp) + " " + strconv.Itoa(secs) + " " + run
	}
	return run, nil
}

// nucleiEgressNote는 출구 프록시가 설정된 경우 점검 안내를 앞에 한 줄 붙인다: -silent에서는 출구가 막히면 빈
// stdout만 남을 수 있는데 note는 빈 출력을 “적중 없음”으로 설명하므로, 알리지 않으면 출구 장애를 대상에 취약점이 없다고 읽게 된다.
func nucleiEgressNote(proxy string) string {
	if strings.TrimSpace(proxy) == "" {
		return ""
	}
	return "명령에 이미 -proxy가 들어 있습니다(플랫폼 출구 프록시로 주입). 오래 출력이 없으면 먼저 Bash 종료 코드/오류를 보고 proxy_status로 출구를 점검한 뒤 일치 없음으로 판정하세요."
}

// scanWithNuclei assembles a nuclei command for the worker's Bash tool. The
// tool deliberately does NOT execute nuclei itself: Bash runs it through the
// recording proxy + approval gates like every other command, keeping audit
// semantics uniform. What this tool adds is template selection (CVE-keyed)
// and a correct, version-pinned command line.
func (t *ToolSet) scanWithNuclei() actool.CoreTool {
	return readTool(
		"scan_with_nuclei",
		"【nuclei 템플릿 스캔】 명령을 조립해 Bash에 넘깁니다(이 도구는 명령만 조립하고 실행하지 않음)."+
			"대상 도달 가능이 확인되고 search_vulns로 해당 CVE를 찾은 뒤 템플릿 일괄 검증에 적합합니다."+
			"cve_id를 주면 그 CVE에 해당하는 템플릿만 실행합니다(권장, 빠르고 집중적). 주지 않으면 전체 템플릿 트리를 실행합니다"+
			"(느리니 신중히, severity로 좁히기 권장). 템플릿 DB는 정보 동기화와 함께 자동 업데이트됩니다."+
			"명령 출력은 JSONL 결과이며 한 줄에 발견 하나입니다. 출력 없음=템플릿 일치 없음.",
		obj(map[string]any{
			"target":   str("스캔 대상 URL, 예: https://example.com"),
			"cve_id":   str("CVE 번호(선택, 권장): 그 CVE에 해당하는 템플릿만 실행, 예: CVE-2021-41773"),
			"severity": str("심각도 필터(선택): critical,high,medium,low 쉼표 조합"),
		}, "target"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			if nucleiTemplatesDir == "" {
				return actool.Errorf("scan_with_nuclei 비활성: 템플릿 DB 경로가 설정되지 않았습니다"), nil
			}
			if !vulnintel.NucleiInstalled() {
				return actool.Errorf("nuclei가 설치되지 않았습니다(현재 실행 환경에 해당 바이너리가 없음; Docker 이미지에는 내장됨)"), nil
			}
			var a struct {
				Target   string `json:"target"`
				CVEID    string `json:"cve_id"`
				Severity string `json:"severity"`
			}
			_ = json.Unmarshal(in, &a)
			// target/severity는 모델에서 온다(대상 응답에 의해 2차 인젝션될 수 있음): 먼저 의미를 검증하고,
			// shell 명령을 이어 붙일 때 다시 인자마다 작은따옴표로 감싸 &/;/$()가 명령의 뜻을 바꾸지 못하게 한다.
			u, uerr := url.Parse(strings.TrimSpace(a.Target))
			if uerr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return actool.Errorf("target은 http(s) URL이어야 합니다"), nil
			}
			if a.Severity != "" && !nucleiSeverityRE.MatchString(strings.TrimSpace(a.Severity)) {
				return actool.Errorf("severity는 critical/high/medium/low/info의 쉼표 조합만 허용됩니다"), nil
			}
			args := t.nucleiScanArgs(a.Target, a.CVEID, a.Severity)
			run, err := nucleiBashCommand(nucleiTemplatesDir, args)
			if err != nil {
				return actool.Errorf("스캔 명령 조립 실패: " + err.Error()), nil
			}
			note := "Bash 도구로 위 명령을 실행하세요(기본 10분 타임아웃, 초과하면 출력이 잘림)." +
				"출력은 JSONL이며 한 줄에 템플릿 일치 하나입니다. 빈 출력=일치 없음. 실제 취약점을 발견하면 report_finding으로 정상 보고하세요."
			if args.RateLimit > 0 {
				note = fmt.Sprintf("자원 자동 조절이 현재 머신 용량에 맞춰 %d req/s로 속도를 제한했습니다(설정 페이지에서 조정/해제 가능).", args.RateLimit) + note
			}
			if pre := nucleiEgressNote(t.egressProxy); pre != "" {
				note = pre + " " + note
			}
			return jsonResult(map[string]any{
				"run_with_bash": run,
				"note":          note,
			})
		},
	)
}

// netContext는 현재 실행 환경의 네트워크 컨텍스트(네트워크 인터페이스/라우팅/사용자가 설정한 콜백 정보)를 출력하여
// reverse shell / bind shell / MSF의 LHOST/LPORT 결정에 쓰게 한다.
// 일부러 ip 명령을 exec하지 않고(이미지에 iproute2가 있다는 보장이 없음) Go 네이티브 열거를 쓴다.
//
// 설명은 배포 형태에 따라 두 벌이다: 바이너리 배포에서는 이 머신의 인터페이스가 곧 쓸 수 있는 주소라 내부망 침투에 바로 쓴다.
// 컨테이너 배포에서는 이 머신의 IP가 컨테이너 내부망 주소라 대상이 접속하지 못할 가능성이 크므로, 호스트/공인망에서 도달 가능한 주소를 써야 한다.
func (t *ToolSet) netContext() actool.CoreTool {
	inDocker := selfupdate.InDocker()
	desc := "로컬 네트워크 컨텍스트를 가져옵니다: 모든 네트워크 인터페이스 IP와 플랫폼에 설정된 【콜백 도달 가능 주소】."
	if inDocker {
		desc += "현재 컨테이너에서 실행 중입니다: 로컬 IP는 컨테이너 내부망 주소라 대상이 들어오지 못할 가능성이 큽니다 — reverse shell / " +
			"MSF handler를 띄우기 전에 【반드시】 이 도구를 먼저 보고, 설정된 호스트/공인 도달 가능 주소를 LHOST로, 포트는 매핑된 포트 대역을 쓰세요."
	} else {
		desc += "현재 바이너리(호스트) 배포입니다: interfaces가 곧 이 머신의 실제 네트워크 인터페이스이며, 내부망 침투는 그 대역에서의 이 머신 IP를 바로 LHOST로 쓰면 됩니다." +
			"bind/reverse shell 모두 추가 포트 매핑 설정이 필요 없습니다."
	}
	return readTool(
		"net_context",
		desc,
		obj(map[string]any{}),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			type iface struct {
				Name string   `json:"name"`
				IPs  []string `json:"ips"`
			}
			var ifaces []iface
			addrs, err := net.Interfaces()
			if err == nil {
				for _, a := range addrs {
					if a.Flags&net.FlagUp == 0 {
						continue
					}
					addrs2, err := a.Addrs()
					if err != nil || len(addrs2) == 0 {
						continue
					}
					it := iface{Name: a.Name, IPs: []string{}}
					for _, ad := range addrs2 {
						it.IPs = append(it.IPs, ad.String())
					}
					ifaces = append(ifaces, it)
				}
			}
			var hint, portMap string
			if vulnintelStore != nil {
				hint = vulnintelStore.EgressHint(ctx)
				portMap = vulnintelStore.EgressPortMap(ctx)
			}
			note := ""
			if inDocker {
				note = "interfaces는 【컨테이너 내부 관점】이라 외부에서 도달 불가능할 가능성이 큽니다 — reverse shell의 LHOST는 호스트/외부 도달 가능 주소를 쓰고" +
					"(egress_hint가 있으면), 리스닝 포트는 반드시 port_map에 선언된 매핑 범위 안이어야 합니다." +
					"둘 다 비어 있으면 플랫폼이 설정되지 않은 것입니다: add_hint로 사람에게 제공을 요청하고, 컨테이너 IP로 무작정 콜백하지 마세요."
			} else {
				note = "호스트 바이너리 배포입니다: interfaces가 곧 이 머신의 실제 네트워크 인터페이스이며, 내부망 침투는 그 대역에서의 이 머신 IP를 바로 LHOST로 쓸 수 있고," +
					"포트는 자유롭게 바인딩하며 매핑이 필요 없습니다. 대상이 공인망이거나 다른 대역이면 그중 대상에서 도달 가능한 주소 하나를 고르면 됩니다." +
					"egress_hint / port_map이 비어 있어도 이 머신 직접 연결에는 영향이 없습니다. 어느 주소가 대상에서 도달 가능한지 모르겠으면 add_hint로 물어보세요."
			}
			return jsonResult(map[string]any{
				"interfaces":      ifaces,
				"egress_hint":     hint,
				"egress_port_map": portMap,
				"deploy_mode":     map[bool]string{true: "docker", false: "host"}[inDocker],
				"note":            note,
			})
		},
	)
}
