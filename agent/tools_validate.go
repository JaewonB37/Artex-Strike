package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/chu0119/pojun/agent/validators"
	"github.com/chu0119/pojun/db"

	actool "github.com/Autumn-27/norma/tool"
)

// validate_finding(v0.4.92 검증 계층 스프린트): 취약점 분류별로 프로그램식 검증 프로브를 실행하고 응답에
// 기계적 단언을 한다. XBOW validators / AIxCC PoV 패러다임을 플랫폼에 구현한 것이다. evidence_check의
// 정적 13개 항목을 보완한다: 여기서는 실제 프로브를 보내고(출구 프록시+트래픽 기록 경유) 기계가 판정할 수 있는
// verdict와 증거 표시 validate:<token>:pass를 출력하며, 이를 report_finding에 인용하면 기계 검증이 완결된다.
//
// server 내부 훅이 아니라 도구로 만든 것은 의도적이다: 프로브는 대상을 향한 능동적 요청이므로 guard의
// PreToolUse 심사 사슬(규칙+Judge)을 거치고, 프로브 응답은 증거 재검증 대장에 들어가며, 모두 일반 도구와
// 같은 규율을 따른다. v1은 막지 않는다: validator 결과는 가점 증거이며 보고 경로에 영향을 주지 않는다.
func (t *ToolSet) validateFinding() actool.CoreTool {
	return writeTool("validate_finding",
		"취약점 유형별로 프로그래밍 방식 검증 프로브를 자동 실행합니다(XBOW validators 방식): 고유 token 변형을 주입하고 응답에 기계적 단언을 수행해, 기계가 판정할 수 있는 pass/warn/fail과 증거 표시를 출력합니다."+
			"현재 지원: RCE/명령 주입(token 반향+지연), XSS(반사+컨텍스트+CSP 점검), SSRF(OOB 콜백+파일 읽기/클라우드 메타데이터 응답 단언)."+
			"pass면 증거 표시 validate:<token>:pass를 출력합니다 — 이것을 report_finding의 evidence에 그대로 쓰면 기계 검증 폐쇄 루프가 완성됩니다."+
			"프로브는 플랫폼 출구(프록시/기록)를 거치며 검토 체인을 통과합니다. 같은 대상의 같은 유형 검증도 매번 token이 달라 요청 간 연관을 피합니다.",
		obj(map[string]any{
			"vulnclass": map[string]any{
				"type":        "string",
				"description": "취약점 유형(report_finding과 같은 화이트리스트, 자동 정규화): RCE/주입→명령 주입 검증; XSS→반사 검증; SSRF→대역 외+응답 검증. 나머지 유형은 아직 자동 validator가 없습니다.",
			},
			"url":   map[string]any{"type": "string", "description": "파라미터를 포함한 대상 URL(예: http://target/ping?host=x). 프로브는 param이 지정한 파라미터에 주입됩니다"},
			"param": map[string]any{"type": "string", "description": "주입할 파라미터 이름"},
			"payload": map[string]any{
				"type":        "string",
				"description": "선택: 이미 트리거된다고 검증한 접두 payload(예: ; 연결이 동작함을 앎). 생략하면 runner 내장 프로브 세트 사용",
			},
			"wait_seconds": map[string]any{
				"type":        "integer",
				"description": "선택: SSRF OOB 콜백 대기 초(기본 8, 3-30)",
			},
			"insecure": map[string]any{
				"type":        "boolean",
				"description": "선택: TLS 인증서 검증 건너뛰기(자체 서명 대상용)",
			},
		}),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				VulnClass   string `json:"vulnclass"`
				URL         string `json:"url"`
				Param       string `json:"param"`
				Payload     string `json:"payload"`
				WaitSeconds int    `json:"wait_seconds"`
				Insecure    bool   `json:"insecure"`
			}
			if err := json.Unmarshal(in, &a); err != nil {
				return actool.Errorf(fmt.Sprintf("파라미터 파싱 실패: %v", err)), nil
			}
			vc := db.NormalizeVulnClass(a.VulnClass)
			if strings.TrimSpace(a.URL) == "" || strings.TrimSpace(a.Param) == "" {
				return actool.Errorf("url과 param은 필수입니다"), nil
			}
			var runner string
			switch vc {
			case "RCE", "Injection", "注入", "命令注入", "代码注入":
				runner = "rce"
			case "XSS":
				runner = "xss"
			case "SSRF":
				runner = "ssrf"
			default:
				return actool.Errorf(fmt.Sprintf("유형 %q(%q에서 정규화)은(는) 아직 자동 validator가 없습니다. 현재 RCE/주입/XSS/SSRF를 지원합니다. 나머지 유형은 별도 재현 의도로 증거를 보충하세요", vc, a.VulnClass)), nil
			}

			client, err := t.buildHTTPClient(nil, false, a.Insecure, 30*time.Second)
			if err != nil {
				return actool.Errorf(fmt.Sprintf("프로브 클라이언트 생성 실패: %v", err)), nil
			}

			token := validators.NewToken()
			var res *validators.Result
			switch runner {
			case "rce":
				res = validators.RunRCE(ctx, client, a.URL, a.Param, token)
			case "xss":
				res = validators.RunXSS(ctx, client, a.URL, a.Param, token, validators.XSSOptions{
					Browser:  true,
					ProxyURL: t.egressProxy,
				})
			case "ssrf":
				res = t.runSSRFValidate(ctx, client, a.URL, a.Param, token, a.WaitSeconds)
			}

			out, _ := json.Marshal(map[string]any{
				"class":   res.Class,
				"verdict": string(res.Verdict),
				"token":   res.Token,
				"marker":  res.Marker,
				"probes":  res.Probes,
				"note":    res.Note,
				"hint":    hintFor(res),
			})
			return actool.Text(string(out)), nil
		})
}

func hintFor(res *validators.Result) string {
	switch res.Verdict {
	case validators.VerdictPass:
		return "증거 표시 " + res.Marker + "을(를) report_finding의 evidence에 그대로 쓰고(기계 검증 폐쇄 루프), 프로브 결과 요약을 증거 설명에 합치세요."
	case validators.VerdictWarn:
		return "일부 신호는 확인되었으나 실행 수준 증거가 부족합니다: " + res.Note + " 브라우저 MCP/대역 외 수단으로 보강한 뒤 보고하세요."
	default:
		return "이 프로브 묶음은 일치하지 않았습니다(취약점이 없다는 뜻은 아님): 주입 컨텍스트/인코딩 방식을 바꿔 재시도하거나, 별도 재현 의도로 수동 증거를 보충하세요."
	}
}

// runSSRFValidate는 listener 콜백 통로를 validators.RunSSRF에 연결한다(도구 계층의 책임:
// 임시 리스너 시작, 콜백 주소 해석, token으로 세션 Preview 조회, 검증이 끝나면 바로 중지).
// 리스너를 쓸 수 없어도 막지 않는다. OOB 프로브는 건너뛰고 응답형 프로브는 그대로 실행한다.
func (t *ToolSet) runSSRFValidate(ctx context.Context, client *http.Client, targetURL, param, token string, waitSeconds int) *validators.Result {
	wait := 8 * time.Second
	if waitSeconds > 0 {
		wait = time.Duration(min(max(waitSeconds, 3), 30)) * time.Second
	}
	name := "ssrf-val-" + token
	if listenerMgr == nil {
		return validators.RunSSRF(ctx, client, targetURL, param, token, validators.SSRFOOB{
			Note: "콜백 리스너를 쓸 수 없어 OOB 프로브는 건너뛰고 응답형 프로브만 실행합니다.",
		})
	}
	ln, err := listenerMgr.Start(name, 0)
	if err != nil {
		return validators.RunSSRF(ctx, client, targetURL, param, token, validators.SSRFOOB{
			Note: "임시 리스너 시작 실패(" + err.Error() + "), 응답형 프로브만 실행",
		})
	}
	defer listenerMgr.Stop(name)
	cb := resolveConnectBack(ln.Port)
	cbBase := "http://" + cb.LHOST + ":" + strconv.Itoa(ln.Port)
	return validators.RunSSRF(ctx, client, targetURL, param, token, validators.SSRFOOB{
		Base: cbBase,
		Wait: wait,
		WaitOOB: func(tok string, timeout time.Duration) bool {
			deadline := time.Now().Add(timeout)
			for time.Now().Before(deadline) {
				if sessions, ok := listenerMgr.Get(name); ok {
					for _, s := range sessions {
						if strings.Contains(s.Preview, tok) {
							return true
						}
					}
				}
				time.Sleep(500 * time.Millisecond)
			}
			return false
		},
	})
}
