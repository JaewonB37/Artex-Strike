package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"regexp"
	"net/url"
	"strconv"
	"strings"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/chu0119/pojun/db"
)

// assetInterceptCandidates는 삽입할 자산 입력 항목 하나에서 도메인/IP/URL 후보 문자열을 추출하여 자산 차단 매칭에 쓴다.
// URL의 host도 떼어 분류하므로 'URL만 있는' 서비스/엔드포인트 자산도 도메인/IP 규칙에 걸릴 수 있다.
func assetInterceptCandidates(item assetInputItem) (domains, ips, urls []string) {
	add := func(dst *[]string, s string) {
		if s = strings.TrimSpace(s); s != "" {
			*dst = append(*dst, s)
		}
	}
	add(&domains, item.Domain)
	for _, d := range item.BoundDomains {
		add(&domains, d)
	}
	add(&ips, item.IP)
	add(&ips, item.ServiceIP)
	add(&urls, item.URL)
	if item.URL != "" {
		if u, err := url.Parse(item.URL); err == nil {
			if h := u.Hostname(); h != "" {
				if net.ParseIP(h) != nil {
					add(&ips, h)
				} else {
					add(&domains, h)
				}
			}
		}
	}
	return domains, ips, urls
}

// identityHint는 후보 문자열을 모델에게 보여 줄 한 줄짜리 신원 힌트로 줄인다(최대 3개).
func identityHint(domains, ips, urls []string) string {
	parts := make([]string, 0, 3)
	for _, d := range domains {
		if len(parts) < 3 {
			parts = append(parts, d)
		}
	}
	for _, u := range urls {
		if len(parts) < 3 {
			parts = append(parts, u)
		}
	}
	for _, ip := range ips {
		if len(parts) < 3 {
			parts = append(parts, ip)
		}
	}
	return strings.Join(parts, ",")
}

// assetInputLabel은 삽입할 자산 하나의 짧은 식별자를 반환하며 차단 설명 메시지에 쓴다.
func assetInputLabel(item assetInputItem) string {
	typ := strings.TrimSpace(item.Type)
	var target string
	switch {
	case strings.TrimSpace(item.Domain) != "":
		target = strings.TrimSpace(item.Domain)
	case strings.TrimSpace(item.URL) != "":
		target = strings.TrimSpace(item.URL)
	case strings.TrimSpace(item.IP) != "":
		target = strings.TrimSpace(item.IP)
	case strings.TrimSpace(item.ServiceIP) != "":
		target = strings.TrimSpace(item.ServiceIP)
	default:
		target = "(알 수 없음)"
	}
	if typ != "" {
		return fmt.Sprintf("[%s] %s", typ, target)
	}
	return target
}

// =====================================================================
// Unified asset insertion tools
// =====================================================================

// SetAssetStore wires the asset store and company store onto this ToolSet
// so the insert_assets, add_company_scope, and list_assets tools are active.
func (t *ToolSet) SetAssetStore(as *db.AssetStore, cs *db.CompanyStore) {
	t.as = as
	t.cs = cs
}

// assetInputItem is one element of the insert_assets "assets" array.
type assetInputItem struct {
	Type string `json:"type"` // root_domain|ip|subdomain|app|service|endpoint

	// ---- root_domain / subdomain ----
	Domain      string   `json:"domain"`
	ICP         string   `json:"icp"`
	RecordType  string   `json:"record_type"`
	RecordValue []string `json:"record_value"`

	// ---- ip ----
	IP           string           `json:"ip"`
	BoundDomains []string         `json:"bound_domains"`
	OpenPorts    []db.PortService `json:"open_ports"`

	// ---- app ----
	AppName     string `json:"app_name"`
	BundleID    string `json:"bundle_id"`
	Category    string `json:"category"`
	Description string `json:"description"`
	AppICP      string `json:"app_icp"`
	CompanyID   *int64 `json:"company_id"` // explicit company link (app only; others auto-attribute via scope)

	// ---- service (http) ----
	URL           string           `json:"url"`
	Technologies  []string         `json:"technologies"`
	StatusCode    *int             `json:"status_code"`
	ContentLength *int64           `json:"content_length"`
	PageTitle     string           `json:"page_title"`
	FaviconMMH3   string           `json:"favicon_mmh3"`
	Auth          []map[string]any `json:"auth"`
	ServiceName   string           `json:"service_name"`
	ServiceIP     string           `json:"service_ip"` // optional enrichment IP

	// ---- service (other) ----
	Port  int    `json:"port"`
	Proto string `json:"proto"`

	// ---- endpoint ----
	Method string           `json:"method"`
	Params []map[string]any `json:"params"`
}

// insertAssets is the unified insert_assets agent tool.
func (t *ToolSet) insertAssets() actool.CoreTool {
	return writeTool(
		"insert_assets",
		"새로 발견한 자산을 일괄 등록합니다. 한 번에 여러 유형을 섞을 수 있습니다(type은 열거값 참고).\n"+
			"유형별 필수 필드: root_domain→domain; ip→ip(IPv4/IPv6여야 하며 호스트 이름 불가); subdomain→domain; app→app_name; service(HTTP)→url; service(비HTTP)→service_name+port(ip/domain 중 최소 하나); endpoint→url+method. 나머지 필드의 의미는 각 설명 참고.\n"+
			"auth/technologies/params는 추가 병합(append)하며 기존 값을 덮어쓰지 않습니다.\n"+
			"반환: {results:[{index,id,type}], errors:[{index,error}]}",
		obj(map[string]any{
			// task_id는 모델에 노출하지 않는다: worker가 어느 task에 속하는지는 프로그램이 SetTaskID로 권위 있게 지정한다(handler 참고).
			"assets": map[string]any{
				"type":        "array",
				"description": "자산 배열, 각 원소가 자산 레코드 하나에 해당",
				"items": obj(map[string]any{
					"type": map[string]any{
						"type":        "string",
						"enum":        []string{"root_domain", "ip", "subdomain", "app", "service", "endpoint"},
						"description": "자산 유형",
					},
					// root_domain / subdomain
					"domain":      str("루트 도메인 또는 서브도메인(root_domain/subdomain 필수)"),
					"icp":         str("ICP 등록 번호(선택)"),
					"record_type": str("DNS 레코드 유형: A/AAAA/CNAME/MX 등(subdomain 선택)"),
					"record_value": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "DNS 레코드 값 목록(subdomain 선택, 예: [\"1.2.3.4\",\"2.3.4.5\"])",
					},
					// ip
					"ip": str("IP 주소, 반드시 IPv4/IPv6 주소이며 호스트 이름은 안 됨(호스트 이름은 type=subdomain의 domain 필드 사용). ip 유형 필수; service/endpoint 유형은 IP 연결용으로 선택"),
					"bound_domains": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "이 IP에 바인딩된 도메인 목록(ip 유형 선택)",
					},
					"open_ports": map[string]any{
						"type":        "array",
						"description": "열린 포트 목록(ip 유형 선택)",
						"items": obj(map[string]any{
							"port":    intp("포트 번호"),
							"service": str("서비스 이름, 예: http/ssh/mysql 등(선택)"),
						}, "port"),
					},
					// app
					"app_name":    str("앱 이름(app 유형 필수)"),
					"bundle_id":   str("Bundle ID(app 유형 선택)"),
					"category":    str("앱 분류(선택)"),
					"description": str("앱 설명(선택)"),
					"app_icp":     str("앱 ICP 등록(선택)"),
					"company_id":  intp("소속 기업 id(app 유형 선택; app은 scope로 자동 귀속할 수 없으므로 명시해야 함. id는 add_company_scope가 반환)"),
					// service (http)
					"url":         str("전체 URL, 프로토콜과 포트 포함(HTTP 서비스 필수; service_type은 자동으로 http)"),
					"status_code": intp("HTTP 응답 상태 코드, 예: 200/301/403/404(선택)"),
					"content_length": map[string]any{
						"type":        "integer",
						"description": "HTTP 응답 본문 바이트 수(선택)",
					},
					"page_title":   str("페이지 <title> 내용(선택)"),
					"favicon_mmh3": str("favicon MMH3 해시(선택)"),
					"technologies": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "지문/기술 스택 목록, 예: [\"Nginx\",\"Vue\",\"Bootstrap\"](선택)",
					},
					"auth": map[string]any{
						"type":        "array",
						"description": "발견한 인증 정보 목록, 각 항목에 type/username/password 등 필드 포함(선택, 추가하며 덮어쓰지 않음)",
						"items":       map[string]any{"type": "object"},
					},
					// service (other, 비HTTP)
					"service_name": str("서비스 이름, 예: ssh/mysql/redis(service가 비HTTP일 때 필수)"),
					"port":         intp("포트 번호(service가 비HTTP일 때 필수)"),
					// endpoint
					"method": str("HTTP 메서드: GET/POST/PUT/PATCH/DELETE 등(endpoint 필수)"),
					"params": map[string]any{
						"type":        "array",
						"description": "요청 파라미터 목록, 각 항목에 location(query/body/header/path)/name/value/type 포함(선택, 추가하며 덮어쓰지 않음)",
						"items":       map[string]any{"type": "object"},
					},
				}, "type"),
			},
		}, "assets"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			if t.as == nil {
				return actool.Errorf("insert_assets 비활성: AssetStore가 초기화되지 않았습니다"), nil
			}
			var a struct {
				Assets []assetInputItem `json:"assets"`
			}
			if err := json.Unmarshal(in, &a); err != nil {
				return actool.Errorf("invalid input: " + err.Error()), nil
			}
			// task_id는 프로그램이 권위 있게 지정하며(worker: SetTaskID) 모델의 입력을 받지 않는다. 모델이 빠뜨리거나 잘못 넘겨
			// 자산이 작업에 귀속되지 않거나 엉뚱한 작업에 귀속되는 일을 막는다. 작업 컨텍스트가 없는 호출자(auto/pentest/chat)는 t.taskID=0이다.
			taskID := t.taskID

			type result struct {
				Index int    `json:"index"`
				ID    int64  `json:"id"`
				Type  string `json:"type"`
			}
			type errEntry struct {
				Index int    `json:"index"`
				Error string `json:"error"`
			}

			var results []result
			var errs []errEntry
			var warnings []map[string]any
			quarantinedCount := 0

			// 자산 게이트 규칙을 한 번에 불러온다. 읽기에 실패하면 판정을 건너뛴다(삽입을 막지 않음).
			// 차단 규칙 = 전역 ∪ 작업 단위 block, 허용 규칙 = 작업 단위 allow.
			blockRules, _ := t.as.ListAssetInterceptRules()
			var allowRules []db.AssetInterceptRule
			if t.taskID > 0 {
				if tb, ta, err := t.as.TaskInterceptRulesSplit(t.taskID); err == nil {
					blockRules = append(blockRules, tb...)
					allowRules = ta
				}
			}

			for i, item := range a.Assets {
				// 자산 게이트: 먼저 차단, 그다음 허용. 거부된 자산은 삽입을 금지한다(Upsert와 이후 부수 효과를 건너뜀).
				domains, ips, urls := assetInterceptCandidates(item)
				if d := db.EvaluateAssetGate(blockRules, allowRules, domains, ips, urls); !d.Allowed {
					errs = append(errs, errEntry{
						Index: i,
						Error: fmt.Sprintf("자산 %s %s, 삽입이 금지되었습니다", assetInputLabel(item), d.Reason),
					})
					continue
				}

				typ := strings.TrimSpace(item.Type)
				var id int64
				var err error

				// 권한 경계 가드(v0.4.63): 삽입/귀속 전에 먼저 신원을 조회한다.
				// 자산이 이미 존재하고 다른 작업이 등록했으며 이 작업의 자체 scope에 없으면 건너뛰어,
				// '닿으면 자동 귀속'으로 다른 작업의 자산이 슬그머니 이 작업에 끌려 들어오는 일을 막는다.
				if t.ScopeWriteGuard && taskID > 0 {
					gd, gi, gu := assetInterceptCandidates(item)
					if fid, owners, ferr := t.as.FindForeignAssetForTask(taskID, gd, gi, gu); ferr == nil && fid > 0 {
						errs = append(errs, errEntry{
							Index: i,
							Error: fmt.Sprintf("자산 %s %s은(는) 이미 다른 작업(작업 %s)에 속하며 이 작업의 자체 범위가 아니어서 등록을 건너뛰었습니다 —"+
								"작업 간 자산 혼선을 막기 위함입니다. 실제로 이 작업의 승인 대상이라면 먼저 add_task_scope로 이 작업 범위에 명시적으로 포함한 뒤 다시 시도하세요.",
								assetInputLabel(item), identityHint(gd, gi, gu), owners),
						})
						continue
					}
				}
				// S0: 자산을 저장하기 전에 먼저 차단/허용 게이트를 거친다(.gov/.edu 등 블랙리스트가 더는 우회되지 않는다).
				// 판정 실패는 거부로 처리하며, 검증 장애를 '저장 허용'으로 해석해서는 안 된다.
				if t.as != nil && taskID > 0 {
					gd, gi, gu := assetInterceptCandidates(item)
					ok, reason, gerr := t.as.CheckAssetCandidatesIntercept(taskID, gd, gi, gu)
					if gerr != nil {
						errs = append(errs, errEntry{Index: i, Error: "자산 차단 검사 실패, 등록되지 않음: " + gerr.Error()})
						continue
					}
					if !ok {
						errs = append(errs, errEntry{Index: i, Error: "자산이 차단 규칙에 의해 거부되어 등록되지 않음: " + reason})
						continue
					}
				}
				quarantined := false
				quarantineReason := ""

				switch typ {
				case "root_domain":
					id, quarantined, quarantineReason, err = t.upsertScopedRoot("insert_assets", db.UpsertRootDomainReq{
						Domain: item.Domain,
						ICP:    item.ICP,
						TaskID: taskID,
					})

				case "ip":
					id, quarantined, quarantineReason, err = t.upsertScopedIP("insert_assets", db.UpsertIPReq{
						IP:           item.IP,
						BoundDomains: item.BoundDomains,
						OpenPorts:    item.OpenPorts,
						TaskID:       taskID,
					})

				case "subdomain":
					id, quarantined, quarantineReason, err = t.upsertScopedSubdomain("insert_assets", db.UpsertSubdomainReq{
						Domain:      item.Domain,
						RecordType:  item.RecordType,
						RecordValue: item.RecordValue,
						ICP:         item.ICP,
						TaskID:      taskID,
					})

				case "app":
					id, quarantined, quarantineReason, err = t.upsertScopedApp("insert_assets", db.UpsertAppReq{
						Name:        item.AppName,
						BundleID:    item.BundleID,
						Category:    item.Category,
						Description: item.Description,
						ICP:         item.AppICP,
						CompanyID:   item.CompanyID,
						TaskID:      taskID,
					})

				case "service":
					// distinguish HTTP vs other by presence of url
					if item.URL != "" {
						// agent may send "ip" or "service_ip" for the enrichment IP; accept both
						svcIP := item.ServiceIP
						if svcIP == "" {
							svcIP = item.IP
						}
						id, quarantined, quarantineReason, err = t.upsertScopedHTTPService("insert_assets", db.UpsertHTTPServiceReq{
							URL:           item.URL,
							Technologies:  item.Technologies,
							StatusCode:    item.StatusCode,
							ContentLength: item.ContentLength,
							PageTitle:     item.PageTitle,
							FaviconMMH3:   item.FaviconMMH3,
							Auth:          item.Auth,
							IP:            svcIP,
							TaskID:        taskID,
						})
					} else {
						id, quarantined, quarantineReason, err = t.upsertScopedOtherService("insert_assets", db.UpsertOtherServiceReq{
							Domain:      item.Domain,
							IP:          item.IP,
							Port:        item.Port,
							ServiceName: item.ServiceName,
							Auth:        item.Auth,
							TaskID:      taskID,
						})
					}

				case "endpoint":
					id, quarantined, quarantineReason, err = t.upsertScopedEndpoint("insert_assets", db.UpsertEndpointReq{
						URL:    item.URL,
						Method: item.Method,
						Params: item.Params,
						IP:     item.ServiceIP,
						TaskID: taskID,
					})

				default:
					errs = append(errs, errEntry{Index: i, Error: "unknown type: " + typ})
					continue
				}

				if err != nil {
					errs = append(errs, errEntry{Index: i, Error: err.Error()})
					continue
				}
				if quarantined {
					quarantinedCount++
					results = append(results, result{Index: i, ID: id, Type: typ})
					warnings = append(warnings, map[string]any{
						"index": i, "asset": assetInputLabel(item), "asset_id": id, "quarantined": true,
						"warning": "격리됨(이 작업에 연결되지 않음): " + quarantineReason + ". 대상에 속한다고 생각되면 add_task_scope로 신청하고 운영자 승인을 기다리세요. 다른 도구로 바꿔 다시 쓰지 마세요.",
					})
					continue
				}
				results = append(results, result{Index: i, ID: id, Type: typ})
				t.writes.Assets++
				t.anchorOwner(id)
				if taskID > 0 {
					var sourceNodeID *int64
					if t.ownerNode > 0 {
						nodeID := t.ownerNode
						sourceNodeID = &nodeID
					}
					summary := "Agent가 insert_assets로 등록"
					if t.ownerNode > 0 {
						summary = fmt.Sprintf("Worker 의도 #%d이(가) insert_assets로 등록", t.ownerNode)
					}
					_ = t.as.SetTaskAssetSource(taskID, id, "agent", summary, sourceNodeID)
				}
				// 테스트 범위 자동 편입(source='auto'): worker가 최상위에서 명시적으로 삽입한 이 항목에만 그
				// 유형에 따라 보수적인 범위를 더한다. side-effect로 파생된 자산은 여기를 거치지 않으므로 범위가 무턱대고 넓어지지 않는다. taskID=0이면 아무 일도 하지 않는다.
				// 커버리지 스위치와는 무관하다: task_scope는 작업의 범위 경계이고(list/조회의 필터 기준),
				// 커버리지 스위치는 이를 분모로 삼아 지표를 계산할지만 정할 뿐 범위 자체를 누적할지는 정하지 않는다.
				{
					svcIP := item.ServiceIP
					if svcIP == "" {
						svcIP = item.IP
					}
					_ = t.as.AddAutoScope(taskID, typ, item.Domain, item.URL, svcIP)
				}
			}

			out := map[string]any{
				"results":  results,
				"errors":   errs,
				"warnings": warnings,
			}
			if quarantinedCount > 0 {
				out["quarantined"] = quarantinedCount
				out["message"] = fmt.Sprintf("자산 %d개가 승인된 범위 밖이어서 격리되었습니다(이 작업에 연결되지 않음). add_task_scope로 신청하고 승인 후 다시 등록하세요.", quarantinedCount)
			}
			return jsonResult(out)
		},
	)
}

// addCompanyScope writes to company_scope table and triggers asset attribution.
func (t *ToolSet) addCompanyScope() actool.CoreTool {
	return writeTool(
		"add_company_scope",
		"도메인/IP/CIDR/ICP 등록/기업 키워드를 어떤 회사의 【자산 범위】에 추가합니다 — 도메인, 네트워크, ICP는 일치하는 자산을 자동으로 귀속하고, 키워드는 Agent에게 범위 힌트로만 제공됩니다.\n"+
			"회사 이름은 고유합니다: company가 없으면 새로 만들고, 있으면 재사용합니다(범위만 병합).\n"+
			"scope는 한 줄에 하나씩, 시스템이 자동 인식합니다: 루트 도메인 / URL / 단일 IP / CIDR 대역 / ICP 등록 / 기업 키워드.\n"+
			"반드시 reason으로 귀속 근거(whois/인증서/ASN 등)를 설명하세요.\n"+
			"가드레일: 단독 TLD와 지나치게 넓은 대역(IPv4 접두사는 /16-/32, IPv6 접두사는 /32-/128이어야 함)은 거부되며, 잘못된 줄은 건너뛰고 errors로 반환됩니다.",
		obj(map[string]any{
			"company": str("회사 이름(없으면 새로 만들고 있으면 재사용; 이름 고유)"),
			"scope":   str("자산 범위, 한 줄에 하나: 도메인 / URL / IP / CIDR / ICP 등록 / 기업 키워드"),
			"reason":  str("귀속 근거(증거/출처), 반드시 입력"),
			"logo":    str("회사 아이콘 URL(선택; 회사를 새로 만들 때만 적용)"),
		}, "company", "scope"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			if t.cs == nil {
				return actool.Errorf("add_company_scope 비활성: CompanyStore가 초기화되지 않았습니다"), nil
			}
			var a struct {
				Company string `json:"company"`
				Scope   string `json:"scope"`
				Reason  string `json:"reason"`
				Logo    string `json:"logo"`
			}
			if err := json.Unmarshal(in, &a); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			if strings.TrimSpace(a.Company) == "" {
				return actool.Errorf("company는 비어 있을 수 없습니다"), nil
			}
			companyID, _, err := t.cs.UpsertCompany(a.Company, a.Logo)
			if err != nil {
				return actool.Errorf("회사 생성/조회 실패: " + err.Error()), nil
			}
			var inputs []db.ScopeInput
			for _, line := range splitLines(a.Scope) {
				inputs = append(inputs, db.ScopeInput{Value: line})
			}
			added, skipped, invalid, errMsgs, addErr := t.cs.AddScopeInputsPending(companyID, inputs, a.Reason)
			if addErr != nil {
				errMsgs = append(errMsgs, addErr.Error())
			}
			out := map[string]any{
				"company_id": companyID,
				"added":      added,
				"skipped":    skipped,
				"invalid":    invalid,
			}
			if len(errMsgs) > 0 {
				out["errors"] = errMsgs
			}
			if added > 0 {
				out["approval_pending"] = added
				out["message"] = fmt.Sprintf("기업 범위 신청 %d건을 제출했습니다. 운영자가 기업 페이지에서 승인하기를 기다리세요. 승인 전에는 자산 귀속과 연결 허용에 참여하지 않습니다.", added)
			}
			return jsonResult(out)
		},
	)
}

// addTaskScope lets the plan agent add test scope to THE CURRENT TASK — the coverage
// denominator and the task's authorization edge. Worker discoveries are auto-scoped
// (precise host) by insertAssets; this tool is for DELIBERATELY WIDENING: pull a whole
// root domain or whole company into scope, or add a specific subdomain / ip.
var scopeDomainRe = regexp.MustCompile(`(?i)((?:[a-z0-9-]{1,63}[.])+[a-z]{2,24})`)

// taskGoalText는 작업의 시작 사실(origin fact)에서 사용자의 원래 목표 텍스트를 읽는다.
func (t *ToolSet) taskGoalText() string {
	if t.ts == nil {
		return ""
	}
	id, err := t.ts.OriginFactID()
	if err != nil || id <= 0 {
		return ""
	}
	n, err := t.ts.GetNode(id)
	if err != nil || n == nil {
		return ""
	}
	var p map[string]any
	if json.Unmarshal(n.Payload, &p) != nil {
		return ""
	}
	s, _ := p["goal"].(string)
	return s
}

// nearTypoOfGoal은 value가 goal에 있는 어떤 도메인의 비슷한 오타인지 판단한다(편집 거리 ≤2이면서
// 글자 그대로 나온 것은 아님). planner가 exxample.com 같은 환각을 권한 범위/제약에 쓰는 일을 막는 데 쓴다.
func nearTypoOfGoal(value, goal string) (string, bool) {
	v := strings.ToLower(strings.TrimSpace(value))
	if v == "" || net.ParseIP(v) != nil {
		return "", false
	}
	domains := scopeDomainRe.FindAllString(strings.ToLower(goal), -1)
	for _, d := range domains {
		if d == v {
			return "", false
		}
	}
	for _, d := range domains {
		if levenshtein(v, d) <= 2 {
			return d, true
		}
	}
	return "", false
}

func levenshtein(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = minInt(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}

func minInt(v ...int) int {
	m := v[0]
	for _, x := range v[1:] {
		if x < m {
			m = x
		}
	}
	return m
}

func scopeRowLabel(row db.TaskScope) string {
	switch strings.ToLower(row.Kind) {
	case "company":
		if strings.TrimSpace(row.CompanyName) != "" {
			return row.CompanyName
		}
		if row.CompanyID != nil {
			return strconv.FormatInt(*row.CompanyID, 10)
		}
	case "ip", "cidr":
		if strings.TrimSpace(row.Net) != "" {
			return strings.TrimSpace(row.Net)
		}
	case "root_domain", "subdomain":
		if strings.TrimSpace(row.Domain) != "" {
			return strings.TrimSpace(row.Domain)
		}
	}
	if strings.TrimSpace(row.Value) != "" {
		return strings.TrimSpace(row.Value)
	}
	return row.Domain
}

func (t *ToolSet) addTaskScope() actool.CoreTool {
	return writeTool(
		"add_task_scope",
		"테스트 범위를 【이 작업】에 추가합니다 — 이것은 이 작업의 승인 경계이자 자산 테스트 커버리지의 분모입니다.\n"+
			"kind 지원: company(회사 명의의 전체 자산) / root_domain(루트 도메인 전체, 모든 서브도메인 포함) / subdomain(정확한 단일 서브도메인) / ip / cidr / icp / keyword.\n"+
			"설명: worker가 하나씩 마주친 호스트는 시스템이 【자동으로】 범위에 추가합니다(정확한 서브도메인). 이 도구는 【적극적 확장】용입니다 — 루트 도메인 전체/회사 전체를 포함하거나, 특정 서브도메인/IP를 보충합니다.\n"+
			"승인은 scope_auto_approve 정책을 따릅니다: 기본 all(제출 즉시 approved); covered는 이미 승인된 범위가 포함하는 대상만 자동 승인; off면 pending으로 들어가며 승인 전에는 연결을 허용하지 않습니다. 반환의 state가 결과를 알려 줍니다. 항상 reason을 주세요.\n"+
			"잘못/과도하게 추가했으면 remove_task_scope로 직접 추가한 범위(source=agent)를 철회하세요. 운영자/가져오기/시스템 자동 항목은 삭제할 수 없습니다.\n"+
			"거부/승인 대기를 이유로 Bash나 다른 도구로 우회하지 마세요.\n"+
			"value: company는 회사 이름 또는 id(회사가 이미 있어야 함); root_domain/subdomain은 도메인; ip/cidr는 IP 또는 대역; icp/keyword는 등록 번호 또는 기업 키워드.\n"+
			"반드시 reason으로 근거를 설명하세요(감사 가능). 여러 건은 entries 배열을 쓰세요.",
		obj(map[string]any{
			"entries": map[string]any{"type": "array", "description": "일괄: [{kind, value}]. kind∈company/root_domain/subdomain/ip/cidr/icp/keyword.", "items": map[string]any{"type": "object"}},
			"kind":    str("[단건] company / root_domain / subdomain / ip / cidr / icp / keyword"),
			"value":   str("[단건] 회사 이름 또는 id / 도메인 / IP / CIDR / ICP / 키워드"),
			"reason":  str("추가 근거(감사용), 반드시 입력"),
		}),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			if t.as == nil {
				return actool.Errorf("add_task_scope 비활성: AssetStore가 초기화되지 않았습니다"), nil
			}
			if t.taskID <= 0 {
				return actool.Errorf("add_task_scope에는 작업 컨텍스트가 필요합니다(현재 task 없음)"), nil
			}
			type scopeEntry struct {
				Kind  string `json:"kind"`
				Value string `json:"value"`
			}
			var a struct {
				Entries    []scopeEntry `json:"entries"`
				scopeEntry              // 단건 모드
				Reason     string       `json:"reason"`
			}
			_ = json.Unmarshal(in, &a)
			items := a.Entries
			if len(items) == 0 {
				items = []scopeEntry{a.scopeEntry}
			}
			var added []map[string]any
			pending := 0
			autoApproved := 0
			errs := map[string]string{}
			goal := t.taskGoalText()
			for i, e := range items {
				kind := strings.TrimSpace(e.Kind)
				if goal != "" && (kind == "root_domain" || kind == "subdomain") {
					if g, bad := nearTypoOfGoal(e.Value, goal); bad {
						errs[strconv.Itoa(i)] = fmt.Sprintf("철자 변형 의심 %q(작업 대상은 %q): 작업 대상의 원래 표기를 확인한 뒤 등록하세요. 승인 범위를 잘못 쓰면 범위 이탈/누락 테스트가 생깁니다.", e.Value, g)
						continue
					}
				}
				src := t.scopeSource
				if src == "" {
					src = "agent"
				}
				ts, err := t.as.AddAgentScope(t.taskID, kind, e.Value, a.Reason, src)
				if err != nil {
					errs[strconv.Itoa(i)] = err.Error()
					continue
				}
				added = append(added, map[string]any{"kind": ts.Kind, "domain": ts.Domain, "net": ts.Net, "value": ts.Value, "company_id": ts.CompanyID, "state": ts.State})
				if ts.State == db.StateScopePending {
					pending++
				} else if src == "agent" && ts.State == db.StateScopeApproved {
					autoApproved++
				}
			}
			out := map[string]any{"added": added}
			if autoApproved > 0 {
				out["auto_approved"] = autoApproved
			}
			if len(errs) > 0 {
				out["errors"] = errs
			}
			if pending > 0 {
				out["approval_pending"] = pending
				out["message"] = fmt.Sprintf("범위 신청 %d건을 제출했습니다. 운영자가 작업 페이지에서 승인하기를 기다리세요. 승인 전에는 이 대상들에 대한 연결이 허용되지 않습니다. 다른 승인된 범위를 먼저 진행하고, 다른 도구로 우회 접근하지 마세요.", pending)
			}
			return jsonResult(out)
		},
	)
}

// listTaskScope returns the task's current scope rows so a planning agent can
// see what it (or the operator) already added before adding/removing scope.
func (t *ToolSet) listTaskScope() actool.CoreTool {
	return readTool(
		"list_task_scope",
		"【이 작업】의 현재 테스트 범위(승인 경계 + 커버리지 분모)를 나열합니다: kind/value/domain/net/state/source와 id.\n"+
			"source=agent 행은 이 Agent가 add_task_scope로 추가한 것이며 remove_task_scope로 제거할 수 있습니다.\n"+
			"source=manual/import/auto 행은 운영자, 가져오기 또는 시스템이 자동 등록한 것이며 Agent가 삭제할 수 없습니다.",
		obj(map[string]any{}),
		func(_ context.Context, _ json.RawMessage) (actool.Result, error) {
			if t.as == nil {
				return actool.Errorf("list_task_scope 비활성: AssetStore가 초기화되지 않았습니다"), nil
			}
			if t.taskID <= 0 {
				return actool.Errorf("list_task_scope에는 작업 컨텍스트가 필요합니다(현재 task 없음)"), nil
			}
			rows, err := t.as.ListTaskScope(t.taskID)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			out := make([]map[string]any, 0, len(rows))
			for _, ts := range rows {
				out = append(out, map[string]any{
					"id": ts.ID, "kind": ts.Kind, "value": scopeRowLabel(ts), "domain": ts.Domain,
					"net": ts.Net, "company_id": ts.CompanyID, "company_name": ts.CompanyName,
					"state": ts.State, "source": ts.Source, "removable": ts.Source == "agent",
					"reason": ts.Reason,
				})
			}
			return jsonResult(map[string]any{"scopes": out, "total": len(out)})
		},
	)
}

// removeTaskScope lets the planning agent take back a scope it added itself
// (wrong target, over-broad root domain, typo). Operator/imported/auto rows are
// never removable here: the authorization edge must stay under human control.
func (t *ToolSet) removeTaskScope() actool.CoreTool {
	return writeTool(
		"remove_task_scope",
		"【이 작업】에서 Agent가 직접 add_task_scope로 추가한 범위(source=agent)를 제거합니다.\n"+
			"잘못되었거나 지나치게 넓거나 철자가 틀린 승인 범위를 바로잡는 데 씁니다. 운영자가 직접 입력했거나 가져오기 또는 시스템 자동 등록된 scope는 **삭제할 수 없습니다**.\n"+
			"파라미터: id(권장, list_task_scope에서) 또는 kind+value; 일괄은 entries; 반드시 reason을 주세요(감사).\n"+
			"범위를 제거하면 승인 경계와 커버리지 분모가 줄어듭니다. 제거 후 그 대상에 대한 새 요청은 [scope_blocked]로 거부됩니다.",
		obj(map[string]any{
			"id":      intp("범위 행 id(list_task_scope에서)"),
			"kind":    str("company / root_domain / subdomain / ip / cidr / icp / keyword"),
			"value":   str("제거할 값"),
			"entries": map[string]any{"type": "array", "description": "일괄: [{kind, value}]", "items": map[string]any{"type": "object"}},
			"reason":  str("제거 근거(감사 필수)"),
		}),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			if t.as == nil {
				return actool.Errorf("remove_task_scope 비활성: AssetStore가 초기화되지 않았습니다"), nil
			}
			if t.taskID <= 0 {
				return actool.Errorf("remove_task_scope에는 작업 컨텍스트가 필요합니다(현재 task 없음)"), nil
			}
			type entry struct {
				Kind  string `json:"kind"`
				Value string `json:"value"`
			}
			var a struct {
				ID      int64   `json:"id"`
				Kind    string  `json:"kind"`
				Value   string  `json:"value"`
				Entries []entry `json:"entries"`
				Reason  string  `json:"reason"`
			}
			_ = json.Unmarshal(in, &a)
			if strings.TrimSpace(a.Reason) == "" {
				return actool.Errorf("remove_task_scope에는 reason이 필요합니다(감사용)"), nil
			}
			rows, err := t.as.ListTaskScope(t.taskID)
			if err != nil {
				return actool.Errorf(fmt.Sprintf("범위 읽기 실패: %v", err)), nil
			}
			var removed []map[string]any
			var refused []string
			remove := func(row db.TaskScope) {
				if row.Source != "agent" {
					refused = append(refused, fmt.Sprintf("%s %s(source=%s, Agent가 추가한 범위만 제거 가능)", row.Kind, scopeRowLabel(row), row.Source))
					return
				}
				ok, derr := t.as.DeleteTaskScope(t.taskID, row.ID)
				if derr != nil {
					refused = append(refused, fmt.Sprintf("%s %s 삭제 실패: %v", row.Kind, scopeRowLabel(row), derr))
					return
				}
				if ok {
					removed = append(removed, map[string]any{"id": row.ID, "kind": row.Kind, "value": scopeRowLabel(row)})
				}
			}
			if a.ID > 0 {
				found := false
				for _, row := range rows {
					if row.ID == a.ID {
						found = true
						remove(row)
						break
					}
				}
				if !found {
					return actool.Errorf(fmt.Sprintf("범위 행 %d이(가) 없습니다(list_task_scope로 현재 id 확인)", a.ID)), nil
				}
			}
			items := a.Entries
			if len(items) == 0 && a.ID <= 0 && (strings.TrimSpace(a.Kind) != "" || strings.TrimSpace(a.Value) != "") {
				items = []entry{{Kind: a.Kind, Value: a.Value}}
			}
			for _, e := range items {
				k := strings.TrimSpace(e.Kind)
				v := strings.TrimSpace(e.Value)
				matched := false
				for _, row := range rows {
					if row.Source != "agent" || row.Kind != k {
						continue
					}
					if scopeRowLabel(row) == v || row.Domain == v || row.Value == v || row.Net == v {
						matched = true
						remove(row)
						break
					}
				}
				if !matched {
					refused = append(refused, fmt.Sprintf("%s %s: 직접 추가한 일치 범위를 찾지 못했습니다(list_task_scope로 확인)", k, v))
				}
			}
			out := map[string]any{"removed": removed, "removed_count": len(removed)}
			if len(refused) > 0 {
				out["refused"] = refused
			}
			if len(removed) == 0 && len(refused) == 0 {
				out["message"] = "제거된 일치 범위가 없습니다"
			}
			return jsonResult(out)
		},
	)
}

// listUntestedAssets lets the plan agent pull the current + directly inherited
// scope's not-yet-tested assets on demand (filter by type, paginated).
func (t *ToolSet) listUntestedAssets() actool.CoreTool {
	return readTool(
		"list_untested_assets",
		"【이 작업 및 직접 연관된 작업】 범위 안에서 아직 사실 앵커가 커버하지 않은 자산을 조회합니다(연관 범위는 읽기 전용이며, 추가 테스트 여부는 당신이 직접 판단하도록 제공할 뿐 결정을 대신하지 않음).\n"+
			"자산 유형으로 선택적 필터: root_domain/subdomain/service/app/endpoint/ip.\n"+
			"페이지: page는 1부터, page_size 기본 10. {assets:[{id,type,label}], total, page, page_size}를 반환합니다. 작업 컨텍스트에서만 사용 가능.",
		obj(map[string]any{
			"type":      str("자산 유형 필터(선택): root_domain/subdomain/service/app/endpoint/ip"),
			"page":      intp("페이지 번호, 1부터(기본 1)"),
			"page_size": intp("페이지당 개수(기본 10)"),
		}),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			if t.as == nil {
				return actool.Errorf("list_untested_assets 비활성: AssetStore가 초기화되지 않았습니다"), nil
			}
			if t.taskID <= 0 || t.ts == nil {
				return actool.Errorf("list_untested_assets에는 작업 컨텍스트가 필요합니다"), nil
			}
			var a struct {
				Type     string `json:"type"`
				Page     int    `json:"page"`
				PageSize int    `json:"page_size"`
			}
			_ = json.Unmarshal(in, &a)
			if a.Page <= 0 {
				a.Page = 1
			}
			if a.PageSize <= 0 {
				a.PageSize = 10
			}
			offset := (a.Page - 1) * a.PageSize
			assets, total, err := t.as.ListUntestedAssetsWithSources(t.taskID, strings.TrimSpace(a.Type), a.PageSize, offset)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return jsonResult(map[string]any{
				"assets": assets, "total": total, "page": a.Page, "page_size": a.PageSize,
			})
		},
	)
}

// dslHint turns a DSL error into an actionable correction. The DSL error text
// alone leaves the agent guessing the same wrong syntax again (observed: 42
// failed list_assets calls, most of them the same "ip doesn't support >="
// mistake, because nothing told it that CIDR lookups go through cidr=...).
func dslHint(errMsg string) string {
	switch {
	case strings.Contains(errMsg, "지원하지 않습니다"), strings.Contains(errMsg, "不支持运算符"):
		return "힌트: 문자열 필드(ip/domain/url 등)는 = == !=(모호/정확/제외)만 지원하고 > >= < <=는 지원하지 않습니다." +
			"숫자로 비교하려면 숫자 필드(port/status_code)를 쓰고, 대역으로 조회하려면 cidr=10.10.0.0/16을 쓰세요."
	case strings.Contains(errMsg, "DSL 문법 오류"), strings.Contains(errMsg, "DSL 语法错误"):
		return "힌트: 표현식은 필드=값 형태이며 AND/OR로 조합하고 괄호로 묶습니다. 필드와 연산자 사이에 공백을 두지 마세요." +
			"값에 공백이나 특수 문자가 있으면 따옴표로 감싸세요."
	case strings.Contains(errMsg, "알 수 없는 필드"), strings.Contains(errMsg, "未知字段"):
		return "힌트: 사용 가능한 필드: domain, root_domain, ip, cidr, url, page_title, icp, service_name, " +
			"app_name, method, service_type, record_type, technology, port, status_code, company_id, task_id."
	case strings.Contains(errMsg, "정수 값이 필요합니다"), strings.Contains(errMsg, "需要整数值"):
		return "힌트: port/status_code/company_id는 정수이므로 port==443처럼 쓰세요(== 또는 = 사용, 따옴표 없이)."
	case strings.Contains(errMsg, "cidr"):
		return "힌트: cidr는 대역으로 쓰세요. 예: 10.10.0.0/16."
	}
	return "힌트: DSL은 필드=값 형태이며, 여러 조건은 AND/OR로 연결합니다. 필드 목록은 이 도구 설명 참고."
}

// listAssets lets an agent query the asset table.
func (t *ToolSet) listAssets() actool.CoreTool {
	return readTool(
		"list_assets",
		"자산 DB 조회: DSL 표현식 검색 또는 id/ids로 직접 조회; 페이지 지원. 【이 작업 및 직접 연관된 작업】 테스트 범위 안의 자산만 반환합니다.\n"+
			"DSL: field=value 모호(ILIKE) | field==value 정확 | field!=value 제외 | 숫자 필드는 > >= < <= 지원 | 단독 단어=전문 모호 검색; AND/OR 조합(AND 우선), 괄호로 묶을 수 있음. 자산 유형은 별도 type 파라미터를 쓰며 DSL에 쓰지 않습니다.\n"+
			"id/ids를 주지 않으면 dsl은 비어 있으면 안 됩니다(조건 없는 전체 조회 불허).\n"+
			"사용 가능한 필드: domain(루트/서브/서비스 도메인), root_domain, ip, cidr(대역, 예: 10.10.0.0/16), url, page_title, icp, service_name, app_name, method(예: GET/POST), service_type(http|other), record_type(예: A/CNAME), technology(배열, =모호 ==정확), port/status_code/company_id(정수).\n"+
			"**대역을 조회할 때는 cidr=10.10.0.0/16을 쓰고 ip>=10.0.0.0은 쓰지 마세요**(ip는 문자열 필드라 크기 비교를 지원하지 않음).\n"+
			"**빈 값은 field==\"\"로 조회하세요**(정확 일치, 빈 문자열과 NULL 모두 포함). =는 모호 일치라 빈 값을 찾지 못합니다."+
			"「등록되었지만 아직 테스트하지 않은」 자산을 찾으려면 list_untested_assets를 쓰세요(유형별로 페이지를 나눠 주므로 DSL을 직접 조립하는 것보다 편함).\n"+
			"예: cidr=10.10.0.0/16 ; status_code>=400 AND technology=shiro ; (port==80 OR port==443) AND technology=nginx ; service_name==\"\"",
		obj(map[string]any{
			"dsl":    str(`DSL 조회 표현식(문법/필드는 도구 설명 참고). id/ids를 주지 않으면 비어 있으면 안 됩니다.`),
			"type":   str("자산 유형 필터: root_domain|ip|subdomain|app|service|endpoint(별도 필드, dsl과 함께 사용 가능; type만으로는 조회 불가, dsl 필요)"),
			"id":     intp("단일 자산 id로 직접 조회(선택, dsl/type과 배타)"),
			"ids":    map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "여러 자산 id로 직접 조회(선택, dsl/type과 배타)"},
			"limit":  intp("반환 상한, 기본 10(선택)"),
			"offset": intp("페이지 오프셋, 기본 0(선택)"),
		}),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			if t.as == nil {
				return actool.Errorf("list_assets 비활성: AssetStore가 초기화되지 않았습니다"), nil
			}
			var a struct {
				DSL    string  `json:"dsl"`
				Type   string  `json:"type"`
				ID     int64   `json:"id"`
				IDs    []int64 `json:"ids"`
				Limit  int     `json:"limit"`
				Offset int     `json:"offset"`
			}
			_ = json.Unmarshal(in, &a)
			if a.Limit <= 0 {
				a.Limit = 10
			}

			var assets []*db.Asset
			var err error
			switch {
			case a.ID > 0:
				assets, err = t.as.GetByIDsInScope(t.taskID, []int64{a.ID})
			case len(a.IDs) > 0:
				assets, err = t.as.GetByIDsInScope(t.taskID, a.IDs)
			case a.DSL != "":
				assets, err = t.as.QueryDSLInScope(a.DSL, a.Type, t.taskID, a.Limit, a.Offset)
			default:
				return actool.Errorf("id/ids를 주지 않으면 dsl은 비어 있을 수 없습니다: 조건 없이 전체 자산을 조회할 수 없으니 조회 조건을 주세요"), nil
			}
			if err != nil {
				// DSL 오류는 반드시 **조치 가능**해야 한다: 'DSL 오류: 문자열 필드 ip은(는) 연산자 >=을(를) 지원하지 않습니다' 한마디만
				// 돌려주면 agent는 같은 표기를 한 번 더 추측할 뿐이다(이런 오류를 42회 실측).
				// '올바른 표기' 안내를 덧붙여야 agent가 스스로 고칠 수 있다.
				return actool.Errorf("DSL 오류: " + err.Error() + "\n" + dslHint(err.Error())), nil
			}
			return jsonResult(map[string]any{
				"count":  len(assets),
				"assets": assets,
			})
		},
	)
}

// listCompanies lets an agent enumerate companies (기업) with their scope + asset count.
func (t *ToolSet) listCompanies() actool.CoreTool {
	return readTool(
		"list_companies",
		"자산 DB의 【기업/회사】와 그 자산 범위(scope), 귀속된 자산 수를 나열합니다. 어떤 회사가 있는지 보고,"+
			"company_id를 얻는 데 씁니다(insert_assets로 app 연결, list_assets에서 company_id로 필터할 때 사용)."+
			"선택적으로 search로 회사 이름 모호 필터(대소문자 무시), 비우면 전체 반환.",
		obj(map[string]any{
			"search": str("회사 이름 모호 필터(선택, 대소문자 무시); 비우면 전체 반환"),
		}),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			if t.cs == nil {
				return actool.Errorf("list_companies 비활성: CompanyStore가 초기화되지 않았습니다"), nil
			}
			var a struct {
				Search string `json:"search"`
			}
			_ = json.Unmarshal(in, &a)
			cos, err := t.cs.ListCompanies()
			if err != nil {
				return actool.Errorf("회사 조회 실패: " + err.Error()), nil
			}
			q := strings.ToLower(strings.TrimSpace(a.Search))
			type companyOut struct {
				ID         int64    `json:"id"`
				Name       string   `json:"name"`
				AssetCount int      `json:"asset_count"`
				Scope      []string `json:"scope"`
			}
			out := make([]companyOut, 0, len(cos))
			for _, c := range cos {
				if q != "" && !strings.Contains(strings.ToLower(c.Name), q) {
					continue
				}
				scope := make([]string, 0, len(c.Scope))
				for _, r := range c.Scope {
					scope = append(scope, r.Raw)
				}
				out = append(out, companyOut{ID: c.ID, Name: c.Name, AssetCount: c.AssetCount, Scope: scope})
			}
			return jsonResult(map[string]any{"count": len(out), "companies": out})
		},
	)
}

// splitLines splits a multi-line string into non-empty trimmed lines.
func splitLines(s string) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

// WorkerTools returns the tool set for a work agent.
func (t *ToolSet) WorkerTools() []actool.CoreTool {
	return []actool.CoreTool{
		// list_findings는 유지한다: 취약점을 보고하기 전에 이 작업에서 확인된 취약점을 먼저 조회하여 같은 취약점의 중복 보고를 피한다.
		t.listFindings(),
		t.addFinding(), t.recordFact(),
		// asset management (handlers guard nil store internally).
		// add_company_scope는 worker에 주지 않는다: 기업 자산 범위 정의는 계획/메인 제어/Auto의 책임이고 worker는 탐색만 실행한다.
		t.insertAssets(), t.listAssets(),
		// work 간 되돌아보기: worker도 다른 work의 관찰을 재사용하여 중복 노동을 피할 수 있다.
		// search_all_worker_traces: intent_id를 먼저 알 필요 없이 키워드로 적중한 단계를 전역에서 건져 낸다.
		// get_worker_trace: 특정 work를 정한 뒤 단계 나열/그 자리에서 검색/전체 내용 가져오기를 한다.
		t.searchAllWorkerTraces(), t.getWorkerTrace(),
		// node_detail: worker가 intent_id/노드 id를 얻은 뒤 해당 노드의 전체 상세를 조회할 수 있다(위의 되돌아보기와 함께 사용).
		t.nodeDetail(),
		// expand_digest(v0.4.50): worker가 콜드 영역에 접힌 노드의 전체 내용을 펼칠 수 있다.
		// 이전에는 worker가 title/summary 요약만 볼 수 있었고 접힌 내용은 보이지 않았다.
		t.expandDigest(),
		// list_untested_assets(v0.4.50): worker도 어떤 자산이 아직 테스트되지 않았는지 알아야 한다.
		// 자산 순회가 포함된 인텐트를 실행할 때 스스로 빠진 것을 채울 수 있다.
		t.listUntestedAssets(),
		// list_goals(v0.4.50): worker가 목표 완료 진행 상황을 알면 이 방향을 더 깊이 팔 가치가 있는지 판단하는 데 도움이 된다.
		t.listGoals(),
		// search_vulns / get_vuln: worker가 대상 컴포넌트와 버전을 식별한 뒤 알려진 취약점과
		// 영향 구간을 바로 조회한다. 공개 정보가 모델이 즉석에서 떠올린 payload보다 우선이다.
		t.searchVulns(), t.getVuln(), t.getPoc(), t.scanWithNuclei(), t.netContext(),
		// search_experience(v0.4.103): 키워드/차원으로 이 작업의 종료 상태 경험과 작업 간 성공 playbook을 조회한다.
		t.searchExperience(),
		// kb_search / kb_get / kb_mark_used: 작업 간 실전 지식 베이스(내장/사람이 채택한 항목).
		t.kbSearch(), t.kbGet(), t.kbMarkUsed(),
		// listener_*: 콜백 수신기(레드팀 C2 전단계). start/stop은 ask 승인을 거치고 sessions는 읽기 전용이다.
		t.listenerStart(), t.listenerStop(), t.listenerSessions(),
		// oast_token / oast_poll: 대역 외 콜백 탐지. worker가 payload를 주입한 뒤 콜백 증거를 폴링한다.
		t.oastToken(), t.oastPoll(),
		// 네이티브 C2(스크립트 임플란트): 리스너/페이로드/세션/승인/작업/이벤트. 리스너와
		// 페이로드/작업류는 ask 승인을 거치고(역량 경계 변경) 조회류는 읽기 전용이다.
		t.c2ListenerCreate(), t.c2ListenerStart(), t.c2ListenerStop(), t.c2Payload(),
		t.c2Sessions(), t.c2SessionApprove(), t.c2Task(), t.c2Tasks(), t.c2TaskApprove(), t.c2TaskCancel(), t.c2Events(),
		// Payload Lab: 템플릿/인코딩/해시/자체 점검. 생성은 ask 승인을 거치고 조회/스캔은 읽기 전용이다.
		t.payloadList(), t.payloadGenerate(), t.payloadScan(),
		// http_probe(v0.4.27): 일괄 상태 확인 도메인 도구. 하나씩 손으로 쓰던 curl을 대신하며(작업 5 실측에서
		// Bash가 tool_use의 57%, curl 2750회) 한 번의 왕복으로 묶음 전체의 압축된 요약을 얻는다.
		t.httpProbe(),
		// js_audit(v0.4.59): SPA/webpack 프런트엔드 소스 유출 감사. 작업 18(Vue 사이트)
		// 실측에서 .js.map 유출을 전혀 탐지하지 못했다. sourcemap 복원=원본 소스+비밀 키+인터페이스 목록.
		t.jsAudit(),
		// miniapp_audit(v0.4.99): WeChat 미니프로그램 언팩 산출물 디렉터리 감사. 인터페이스/비밀 키/클라우드 환경/
		// 서명 후보/라우트/sourceMap/OSV. js_audit과 내장 Python의 --dir 분기를 공유한다.
		t.miniappAudit(),
		// 화이트박스 감사 5종 세트(v0.9.86): 소스가 작업 디렉터리에 있으면 먼저 map하고 규칙을 정한다.
		// sast_scan은 semgrep만 실행하고(shell 없음), code_trace/patch_variants는 정적 단서를 만든다.
		t.repoMap(), t.taintSpec(), t.sastScan(), t.codeTrace(), t.patchVariants(),
		// view_image: 비전 모델에서 스크린샷/캡차를 실제로 모델에게 보여 주고, 비전 설정이 아니면 조치 가능한 오류를 준다.
		t.viewImage(),
		// auth_request: 자산에 등록된 자격 증명으로 인증이 포함된 요청을 만든다(측면 이동/권한 우회 검증의 전제).
		t.authRequest(),
		// evidence_check(v0.4.71): 고위험/치명 취약점의 증거가 피해 결론을 뒷받침하기에 충분한지 검토한다(점검 13개 + src_ready).
		t.evidenceCheck(),
		// validate_finding(v0.4.92): 분류별로 프로그램식 검증 프로브를 실행하고(XBOW validators 패러다임),
		// 기계 검증 표시 validate:<token>:pass를 출력하며 이를 evidence에 인용하면 기계 검증이 완결된다.
		t.validateFinding(),
		// read_output(v0.4.92): SDK가 디스크에 저장한 초장문 출력 파일을 줄 단위 창으로 다시 읽는다(token 절약).
		t.readOutput(),
		// 네이티브 HTTP 실행기 + 세션 재사용(레드팀 버전 v0.7.0 이관): 직접 요청을 보내 구조화된 결과를 얻고,
		// 로그인 상태를 작업 단위 cookie jar에 넣어 인텐트 간에 재사용한다. '로그인→권한 우회→재조회'가 기본 역량이 된다.
		t.httpRequest(), t.sessionLogin(),
		// PoC 스캐폴드(레드팀 버전 v0.7.0 이관): 분류별로 실행 가능한 검증 골격을 생성한다.
		t.pocScaffold(),
		// 작업 단위 백그라운드 작업(레드팀 버전 v0.7.0 이관): 긴 스캔이 인텐트를 넘어 살아 있다.
		t.jobStart(), t.jobStatus(), t.jobOutput(), t.jobStop(),
		// 작업 단위 공유 스크립트(레드팀 버전 v0.7.0 이관): 로그인 스크립트/PoC를 인텐트 간에 재사용한다.
		t.saveScript(), t.runScript(),
		// diff_responses: 두 응답의 구조적 차이를 비교한다(권한 우회/열거 가능/상태 머신 세 유형의 공통 기반).
		t.diffResponses(),
		// api_contract: 대상이 노출한 API 계약 파일을 읽어 크롤러보다 정확한 인터페이스 목록을 얻는다.
		t.apiContractTool(),
		// search_recent_critical: 【시간】 기준으로 최근 공개된 고위험 취약점을 조회한다(컴포넌트 이름/CVE 번호를 미리 알 필요 없음).
		t.searchRecentCritical(),
		// save_evidence / list_artifacts: 증거 첨부(v0.5.0). 스크린샷/데이터 샘플/로그를
		// 디스크에 저장해 등록하고 보고서와 함께 증거 팩으로 내보낸다. 보고서에서는 ![설명](artifact:<id>)로 인용한다.
		t.saveEvidence(), t.listArtifacts(),
		// Red/Purple Team 운영 도구: MITRE ATT&CK 태깅, 공격 경로, 자격 증명 매트릭스, RoE 정책
		t.tagFindingAttack(), t.getAttackPath(), t.credentialVaultList(), t.credentialVaultRecord(), t.getRoEPolicy(),
		// 아래 도구는 여전히 worker에게 【주지 않고】 planner/main에만 둔다(컨텍스트 읽기와 work 간 복기는 계획의 책임이고
		// worker는 인텐트 하나의 실행과 결과 기록만 한다): list_facts / list_companies / list_worker_traces.
	}
}

// MainAgentTools returns the human-interface tool set.
func (t *ToolSet) MainAgentTools() []actool.CoreTool {
	return []actool.CoreTool{
		t.graphOverview(), t.listFindings(), t.listFacts(), t.nodeDetail(),
		t.expandDigest(), // cold-digest §6.1
		// list_worker_traces: work 인덱스(intent_id+summary+state). 먼저 찾고 나서
		// get_worker_trace로 본다. planner/main의 work 간 복기 진입점이다(worker에는 주지 않음, 아래 참고).
		t.listWorkerTraces(),
		t.getWorkerOutput(), t.getWorkerTrace(), t.searchAllWorkerTraces(), t.addHint(), t.addIntent(),
		// steer_work: 사람이 실행 중인 특정 인텐트(work)에 실시간으로 교정 지시를 주입할 수 있다(중단하지 않고 진행 상황도 잃지 않음).
		t.steerWorkTool(),
		// set_goals: 사람이 런타임에 이 작업에 새 최종 목표를 보충할 수 있다(계획자가 이를 근거로 달성 여부를 다시 판정).
		t.setGoals(),
		// set_constraints: 사람이 런타임에 이 작업의 조작 제약(allow/deny)을 보충/변경할 수 있으며 planner/worker의 탐색 경계를 제한한다.
		t.setConstraints(),
		// asset management (handlers guard nil store internally)
		t.insertAssets(), t.addCompanyScope(), t.listAssets(),
		t.addFinding(), t.recordFact(),
		// audit_finding(v0.4.102): finding 증거를 독립적으로 읽기 전용 검토하며, 이를 만든 worker에 의존하지 않는다.
		t.auditFindingTool(),
		t.addTaskScope(),
		t.listTaskScope(), t.removeTaskScope(),
		// list_untested_assets: 이 작업 범위에서 테스트하지 않은 자산을 필요할 때 조회하고(유형+페이지) 보완 테스트를 스스로 정한다.
		t.listUntestedAssets(),
		// 출하 전 점검(v0.9.86): planner/main은 사용 가능, worker에는 주지 않는다.
		t.triageFindingTool(),
		// search_vulns / get_vuln: 개입하는 사람도 공개된 알려진 취약점 정보를 바로 조회할 수 있다.
		t.searchVulns(), t.getVuln(), t.getPoc(), t.scanWithNuclei(), t.netContext(),
		// http_probe(v0.4.27): 일괄 상태 확인 도메인 도구(mainagent와 worker가 같은 것을 쓴다).
		t.httpProbe(),
		// js_audit(v0.4.59): SPA/webpack 소스 유출 감사(mainagent와 worker가 같은 것을 쓴다).
		t.jsAudit(),
		// 화이트박스 감사 5종 세트(v0.9.86): 소스가 작업 디렉터리에 있으면 먼저 map하고 규칙을 정한다.
		// sast_scan은 semgrep만 실행하고(shell 없음), code_trace/patch_variants는 정적 단서를 만든다.
		t.repoMap(), t.taintSpec(), t.sastScan(), t.codeTrace(), t.patchVariants(),
		// view_image: 메인 Agent도 작업 안의 스크린샷과 캡차를 바로 볼 수 있다(비전 설정이 아니면 조치 가능한 오류를 준다).
		t.viewImage(),
		// listener_*: 콜백 수신기(레드팀 C2 전단계). start/stop은 ask 승인을 거치고 sessions는 읽기 전용이다.
		t.listenerStart(), t.listenerStop(), t.listenerSessions(),
		// oast_token / oast_poll: 대역 외 콜백 탐지. 개입하는 사람도 token을 발급해 블라인드 공격을 검증할 수 있다.
		t.oastToken(), t.oastPoll(),
		// 네이티브 C2(스크립트 임플란트): 리스너/페이로드/세션/승인/작업/이벤트. 역량 변경류는 ask 승인을 거친다.
		t.c2ListenerCreate(), t.c2ListenerStart(), t.c2ListenerStop(), t.c2Payload(),
		t.c2Sessions(), t.c2SessionApprove(), t.c2Task(), t.c2Tasks(), t.c2TaskApprove(), t.c2TaskCancel(), t.c2Events(),
		// Payload Lab: 템플릿/인코딩/해시/자체 점검. 생성은 ask 승인을 거친다.
		t.payloadList(), t.payloadGenerate(), t.payloadScan(),
		// auth_request: 자산에 등록된 자격 증명으로 인증이 포함된 요청을 만든다(측면 이동/권한 우회 검증의 전제).
		t.authRequest(),
		t.httpRequest(), t.sessionLogin(),
		t.diffResponses(),
		// api_contract: 대상이 노출한 API 계약 파일을 읽어 크롤러보다 정확한 인터페이스 목록을 얻는다.
		t.apiContractTool(),
		// search_recent_critical: 【시간】 기준으로 최근 공개된 고위험 취약점을 조회한다(컴포넌트 이름/CVE 번호를 미리 알 필요 없음).
		t.searchRecentCritical(),
		// search_experience(v0.4.103): 종료 상태 경험과 작업 간 playbook을 필요할 때 검색한다.
		t.searchExperience(),
		// kb_search / kb_get / kb_mark_used: 작업 간 실전 지식 베이스(내장/사람이 채택한 항목).
		t.kbSearch(), t.kbGet(), t.kbMarkUsed(),
		// Red/Purple Team 운영 도구: MITRE ATT&CK 태깅, 공격 경로, 자격 증명 매트릭스, RoE 정책
		t.tagFindingAttack(), t.getAttackPath(), t.credentialVaultList(), t.credentialVaultRecord(), t.getRoEPolicy(),
	}
}

// AllDomainTools returns the union of all domain tools across all agent types,
// deduped by name (mainagent order wins). Used by the server to build a registry
// for injecting domain tools into agents (Auto, custom) that don't own a per-task
// ToolSet. The caller provides real stores; tools are callable at taskID=0 scope.
func (t *ToolSet) AllDomainTools() []actool.CoreTool {
	seen := map[string]bool{}
	var out []actool.CoreTool
	all := append(append(t.MainAgentTools(), t.PlannerTools()...), t.WorkerTools()...)
	// 호스트 환경 복구 3종(issue #104): 기본으로 hostfix에만 바인딩하지만(toolcatalog seed 참고)
	// 도메인 레지스트리에서는 보여야 한다. server 도메인 레지스트리가 콜백을 주입해야 실제로 쓸 수 있다.
	all = append(all, t.HostEnvTools()...)
	for _, tool := range all {
		if !seen[tool.Name()] {
			seen[tool.Name()] = true
			out = append(out, tool)
		}
	}
	return out
}
