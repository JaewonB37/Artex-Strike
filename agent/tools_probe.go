package agent

// http_probe: 일괄 상태 확인 도메인 도구(v0.4.27).
//
// ## 왜 필요한가
//
// 작업 5 실측: Bash가 전체 tool_use의 57%(6833회)를 차지했고, 그중 curl 상태 확인이 2750회,
// python3 접착 코드가 2105회였다. worker가 curl을 하나씩 손으로 쓰고 응답마다 전문이 대화에 들어갔다(인텐트당 평균
// ≈300만 input). 일괄 상태 확인은 빈도가 가장 높고 가장 정형화된 동작이라 도메인 도구로 만들 가치가 있다:
// 호출 한 번 → 명령 하나 → 한 줄에 압축된 JSON 하나(상태 코드/바이트/title/server/유형/리다이렉트/소요 시간).
// N번의 Bash 왕복을 1번으로 줄이고, 응답 본문도 「HTML 페이지 전체」에서 「한 줄 요약」으로 줄인다.
//
// ## 설계 원칙(auth_request / diff_responses와 동일)
//
// **스크립트 저장 + 명령 조립만 하고 직접 요청을 보내지 않는다**. 트래픽 녹화, 승인 통제, 감사가 모두 Bash를 거쳐
// 자동으로 적용된다. 플랫폼이 직접 요청을 보내면 통제 체인 전체를 우회한다.
//
// 스크립트는 멱등하게 디스크에 저장되고(runDir/probe.sh) 이후 호출은 URL 목록만 전달해 명령을 가장 짧게 유지한다.
// --noproxy를 붙이지 않는다. 실행 환경에 녹화 프록시(http(s)_proxy 환경 변수)가 있으면 curl이 자동으로
// 프록시를 거쳐 트래픽이 평소대로 트래픽 뷰어에 들어가고, 없으면 직접 연결하여 손으로 쓴 curl -k와 동작이 같다.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	actool "github.com/Autumn-27/norma/tool"
)

// probeScriptName은 Agent 작업 디렉터리에 있는 상태 확인 스크립트의 파일 이름이다.
const probeScriptName = "probe.sh"

const httpProbeScript = `#!/usr/bin/env bash
# probe: URL마다 압축된 JSON 한 줄 출력(url/status/bytes/time_ms/title/server/content_type/redirect)
# 선택 --ua <value>: User-Agent만 덮어쓰고 나머지 동작은 그대로.
ua_args=()
if [ "$1" = "--ua" ] && [ $# -ge 2 ]; then
  ua_args=(-A "$2")
  shift 2
fi
for u in "$@"; do
  f=$(mktemp); h=$(mktemp)
  out=$(curl -sS -k -L --max-time 10 "${ua_args[@]}" -w '%{http_code} %{time_total}' -o "$f" -D "$h" "$u" 2>/dev/null)
  code=${out%% *}; tt=${out##* }
  bytes=$(wc -c < "$f" | tr -d ' ')
  ms=$(awk -v t="$tt" 'BEGIN{printf "%d", t*1000}')
  python3 - "$u" "${code:-000}" "${bytes:-0}" "${ms:-0}" "$f" "$h" <<'PYEOF'
import sys, json, re
u, code, bs, ms, body, hdr = sys.argv[1:7]
title = srv = ct = loc = ""
try:
    s = open(body, 'rb').read(65536).decode('utf-8', 'replace')
    m = re.search(r'<title[^>]*>(.*?)</title>', s, re.S | re.I)
    if m:
        title = re.sub(r'\s+', ' ', m.group(1)).strip()[:120]
except Exception:
    pass
try:
    for line in open(hdr, encoding='utf-8', errors='replace'):
        k = line.split(':', 1)
        if len(k) == 2:
            key = k[0].strip().lower()
            if key == 'server':
                srv = k[1].strip()[:80]
            elif key == 'content-type':
                ct = k[1].strip()[:80]
            elif key == 'location':
                loc = k[1].strip()[:200]
except Exception:
    pass
print(json.dumps({"url": u, "status": code, "bytes": int(bs) if bs.isdigit() else 0,
                  "time_ms": int(ms) if ms.isdigit() else 0, "title": title, "server": srv,
                  "content_type": ct, "redirect": loc}, ensure_ascii=False))
PYEOF
  rm -f "$f" "$h"
done
`

// ensureProbeScript는 상태 확인 스크립트를 멱등하게 디스크에 저장한다. 실패하면 빈 문자열을 반환한다(호출 측은 모델이 직접 작성하게 하는 것으로 퇴화).
func (t *ToolSet) ensureProbeScript() string {
	if strings.TrimSpace(t.runDir) == "" {
		return ""
	}
	// 매번 덮어쓰며 기존의 같은 이름 파일을 재사용하지 않는다. runDir은 모델이 중간 산출물을 쓰는 디렉터리이기도 해서
	// 모델이 같은 이름의 파일을 먼저 만들었다면, 재사용 시 도구가 플랫폼 스크립트가 아니라 모델의 스크립트를 실행하게 된다.
	p := filepath.Join(t.runDir, probeScriptName)
	if err := os.WriteFile(p, []byte(httpProbeScript), 0o755); err != nil {
		return ""
	}
	return p
}

// httpProbe 일괄 상태 확인: URL 목록을 주면 바로 실행할 수 있는 Bash 명령 하나를 반환한다.
func (t *ToolSet) httpProbe() actool.CoreTool {
	return readTool(
		"http_probe",
		"일괄 HTTP 생존 확인(curl을 하나씩 손으로 쓰는 대신 권장): URL 묶음을 한 번에 탐지하며, URL마다 압축된 JSON 한 줄을 출력합니다"+
			"（status/bytes/time_ms/title/server/content_type/redirect）。\n"+
			"이 도구는 run_with_bash 명령 하나를 반환하니 Bash에 넘겨 실행하면 됩니다(트래픽 기록/승인은 평소대로 적용)."+
			"적합한 용도: 미테스트 endpoint 생존 일괄 확인, 빠른 지문(server/title/content_type),"+
			"대조 탐지(같은 경로 여러 host). 심층 분석에 전체 응답 본문이 필요하면 여전히 curl로 직접 가져오세요."+
			"이 도구는 개요만 줍니다.",
		obj(map[string]any{
			"urls": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": "탐지할 URL 목록(1-40개, 절대 주소)",
			},
			"user_agent": str("사용자 정의 User-Agent(선택. 생략하면 curl 기본 UA를 그대로 써 동작 불변. User-Agent 헤더만 덮어쓰며 Accept/Accept-Language/Accept-Encoding 등 다른 헤더는 바꾸지 않음. 한 번 주입하면 리다이렉트 체인 전체에 적용. 출력 가능한 ASCII만, ≤1024바이트)"),
		}, "urls"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				URLs      []string `json:"urls"`
				UserAgent string   `json:"user_agent"`
			}
			if err := json.Unmarshal(in, &a); err != nil {
				return actool.Errorf("파라미터 파싱 실패: " + err.Error()), nil
			}
			ua, uaErr := normalizeToolUserAgent(a.UserAgent)
			if uaErr != nil {
				return actool.Errorf(uaErr.Error()), nil
			}
			urls := make([]string, 0, len(a.URLs))
			seen := map[string]bool{}
			for _, u := range a.URLs {
				u = strings.TrimSpace(u)
				if u == "" || seen[u] || (!strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://")) {
					continue
				}
				seen[u] = true
				urls = append(urls, u)
				if len(urls) >= 40 {
					break
				}
			}
			if len(urls) == 0 {
				return actool.Errorf("urls에는 올바른 http(s) 절대 주소가 최소 하나 있어야 합니다"), nil
			}
			script := t.ensureProbeScript()
			if script == "" {
				return actool.Errorf("http_probe 비활성: 이번 run에 사용할 수 있는 작업 디렉터리가 없습니다"), nil
			}
			quoted := make([]string, len(urls))
			for i, u := range urls {
				quoted[i] = quoteShell(u)
			}
			cmd := fmt.Sprintf("bash %s %s", script, strings.Join(quoted, " "))
			if ua != "" {
				cmd = fmt.Sprintf("bash %s --ua %s %s", script, quoteShell(ua), strings.Join(quoted, " "))
			}
			return jsonResult(map[string]any{
				"run_with_bash": cmd,
				"count":         len(urls),
				"note":          "한 줄에 JSON 하나 출력: url/status/bytes/time_ms/title/server/content_type/redirect. 결론은 평소대로 record_fact하세요(일치 자산에 자동 고정됨).",
			})
		})
}
