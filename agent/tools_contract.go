package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	actool "github.com/Autumn-27/norma/tool"

	"github.com/chu0119/pojun/intercept"
)

// API 계약 열거 도구: 대상이 노출한 OpenAPI/Swagger/Postman 계약 파일에서
// **인터페이스 목록**(경로, 메서드, 파라미터, 인증 필요 여부)을 읽어 낸다.
//
// ## 필요한 이유
//
// 지금 인터페이스를 발견하는 길은 두 가지다:
//   - 크롤러(katana) — 경로를 추측하므로 프런트엔드가 링크하지 않은 인터페이스를 놓친다;
//   - 프런트엔드 JS 정적/런타임 분석(api-recon skill) — 정확하지만 프런트엔드 코드를 읽을 수 있어야 하고,
//     '프런트엔드가 무엇을 호출했는지'만 보일 뿐 '백엔드가 무엇을 지원하는지'는 보이지 않는다.
//
// **계약 파일은 세 번째 길이며 대개 가장 정확하다**: '어떤 인터페이스, 어떤 파라미터,
// 어떤 메서드가 있고 무엇에 인증이 필요한지'에 바로 답한다. Strix(오픈소스 동종 제품)가 이 길을 쓰며, 다음을 직접 읽는다:
// OpenAPI/Swagger/Postman.
//
// 흔한 경우: 대상에 `/swagger-ui/`, `/api-docs`, `/openapi.json`,
// `/v2/api-docs`(Swagger 2.0), `/v3/api-docs`(OpenAPI 3) 등이 있다. 경로는
// **관례로 정해져** 있어 이 몇 개만 훑어도 대부분을 덮을 수 있다.
//
// ## 스크립트에서 파싱하는 이유
//
// 계약 파일은 걸핏하면 수천 줄이다. 원본 내용이 모델 컨텍스트에 들어가면 token도 들고 놓치기도 쉽다.
// '인증이 붙은 인터페이스 하나를 놓치는 것'이 바로 권한 우회 발굴에서 가장 흔히 잃는 부분이다.
// 파싱한 목록은 **구조화되고 열거 가능**하며, 모델에 필요한 것이 바로 이것이다.
//
// 다만 파싱은 순수한 로컬 계산이다(다운로드는 Bash → 기록 프록시와 승인 통제를 거치고, 파싱은 로컬에서 돈다).
// diff_responses와 같은 방식이다: 스크립트는 이번 run의 작업 디렉터리에 쓰고 명령은 Bash에 넘긴다.
//
// ## 경계
//
// **계약 읽기**(계약 파일 GET)만 한다. fuzz하지 않고 패킷을 변조하지 않으며 비즈니스 요청을 보내지 않는다.
// 목록을 얻은 뒤 공격할지, 어떻게 할지는 이후의 발굴 동작이다(vuln-hunting의 일).

// apiContractTool은 API 계약 열거 도구를 조립한다.
func (t *ToolSet) apiContractTool() actool.CoreTool {
	return readTool(
		"api_contract",
		"대상이 노출한 【API 계약 파일】에서 인터페이스 목록(경로, 메서드, 파라미터, 인증 필요 여부)을 읽습니다.\n"+
			"사용법: base_url(대상 사이트 루트, 예: https://t.example.com)을 주면 도구가 흔한 계약 경로를 탐지합니다"+
			"(/openapi.json, /swagger.json, /v3/api-docs, /api-docs 등) 그리고 인터페이스 목록을 파싱합니다.\n"+
			"**왜 할 가치가 있나**: 크롤러는 경로를 추측해서 인터페이스를 놓치고, 프런트엔드 JS 분석은 「프런트엔드가 무엇을 호출하는지」만 봅니다."+
			"계약 파일은 「백엔드가 무엇을 지원하는지」를 직접 알려 주므로 더 정확한 인터페이스 목록 출처입니다.\n"+
			"출력: 각 인터페이스의 path / method / 파라미터(필수 표시 포함) / 인증 필요 여부(security 필드),"+
			"그리고 「인증 표시가 있는 인터페이스」를 따로 나열합니다 — 권한 우회 발굴에서 가장 먼저 볼 대상입니다.\n"+
			"목록을 얻으면 vuln-hunting 방법론에 넘겨 권한 우회/열거 가능/상태 머신을 판단하세요.\n"+
			"**이 도구는 명령만 조립하고 실행하지 않습니다**(다운로드 요청은 기록 프록시와 승인 관리를 거침).",
		obj(map[string]any{
			"base_url":   str("대상 사이트 루트 주소, 예: https://t.example.com(경로 없이)"),
			"paths":      str("사용자 정의 계약 경로(선택), 쉼표로 구분. 주지 않으면 흔한 경로를 탐지"),
			"user_agent": str("사용자 정의 User-Agent(선택. 생략하면 curl 기본 UA를 그대로 써 동작 불변. User-Agent 헤더만 덮어쓰며 Accept/Accept-Language/Accept-Encoding 등 다른 헤더는 바꾸지 않음. 한 번 주입하면 리다이렉트 체인 전체에 적용. 출력 가능한 ASCII만, ≤1024바이트)"),
		}, "base_url"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				BaseURL   string `json:"base_url"`
				Paths     string `json:"paths"`
				UserAgent string `json:"user_agent"`
			}
			if err := json.Unmarshal(in, &a); err != nil {
				return actool.Errorf("파라미터 파싱 실패: " + err.Error()), nil
			}
			ua, uaErr := normalizeToolUserAgent(a.UserAgent)
			if uaErr != nil {
				return actool.Errorf(uaErr.Error()), nil
			}
			base := strings.TrimSpace(a.BaseURL)
			if base == "" {
				return actool.Errorf("base_url은 비어 있을 수 없습니다"), nil
			}
			if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
				return actool.Errorf("base_url은 절대 주소여야 합니다(http:// 또는 https://로 시작)"), nil
			}
			base = strings.TrimRight(base, "/")

			// 파싱 스크립트는 이번 run의 작업 디렉터리에 놓아야 한다(플랫폼 규약: 중간 산출물은 /tmp에 두지 않는다).
			workDir := intercept.ReviewWorkingDirectory(ctx)
			if workDir == "" {
				return actool.Errorf("이번 run에 작업 디렉터리가 연결되지 않아 계약 파싱 스크립트를 쓸 수 없습니다 —" +
					"katana로 경로를 크롤링하거나 api-recon skill을 대신 쓰세요"), nil
			}
			if err := os.MkdirAll(workDir, 0o755); err != nil {
				return actool.Errorf("작업 디렉터리 생성 실패: " + err.Error()), nil
			}
			scriptPath, err := WriteContractScript(workDir)
			if err != nil {
				return actool.Errorf("계약 파싱 스크립트 쓰기 실패: " + err.Error()), nil
			}
			paths := resolveContractPaths(a.Paths)
			cmd := buildContractCmd(base, paths, scriptPath, workDir, ua)
			return jsonResult(map[string]any{
				"run_with_bash": cmd,
				"script_path":   scriptPath,
				"probing":       paths,
				"note": "Bash 도구로 위 명령을 실행하세요(계약 경로를 탐지·다운로드·파싱함). 출력은 JSON입니다:" +
					"찾은 계약 파일 경로 + 인터페이스 목록(path/method/파라미터/인증 필요 여부)." +
					"계약 파일을 못 찾는 경우는 흔합니다(많은 사이트가 노출하지 않음) — 그러면 katana 경로 크롤링이나 api-recon skill로 돌아가세요." +
					"**목록 자체는 취약점이 아니지만**, 권한 우회/열거 가능 판단의 대상 목록입니다.",
			})
		},
	)
}

// contractPaths는 흔한 API 계약 파일 경로다.
//
// 세 계열을 모두 덮는다:
//   - OpenAPI 3: /openapi.json, /openapi.yaml, /v3/api-docs
//   - Swagger 2: /swagger.json, /v2/api-docs, /api-docs, /api/swagger.json
//   - Postman: /postman_collection.json
//
// 순서에 의미가 있다: 파싱하기 쉬운 JSON을 먼저, YAML을 나중에 탐지한다.
var contractPaths = []string{
	"/openapi.json",
	"/v3/api-docs",
	"/api-docs",
	"/swagger.json",
	"/v2/api-docs",
	"/api/swagger.json",
	"/api/openapi.json",
	"/docs/openapi.json",
	"/openapi.yaml",
	"/postman_collection.json",
}

// resolveContractPaths는 사용자 지정 경로 인자를 처리하며, 비어 있으면 기본 목록을 쓴다.
func resolveContractPaths(custom string) []string {
	parts := strings.Split(custom, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if !strings.HasPrefix(p, "/") {
			p = "/" + p
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		return contractPaths
	}
	return out
}

// buildContractCmd는 '탐지 + 다운로드 + 파싱' 명령을 생성한다.
//
// 흐름: 경로마다 curl로 탐지(200만 봄) → 처음 적중한 것을 내려받음 → 파싱 스크립트에 넘김.
// 계약 파일은 작업 디렉터리에 놓는다(/tmp가 아님, 플랫폼 규약).
//
// ua가 비어 있지 않으면 탐지용 curl에만 -A를 덧붙인다(-H가 아님: -A가 의미가 가장 좁고 @file 읽기도 없다).
// uaArg는 Sprintf의 인자로만 쓸 수 있고 형식 문자열에 이어 붙이면 안 된다. UA 안의 %가 다시 해석되기 때문이다.
func buildContractCmd(base string, paths []string, scriptPath, workDir, ua string) string {
	quoted := make([]string, 0, len(paths))
	for _, p := range paths {
		quoted = append(quoted, quoteShell(base+p))
	}
	uaArg := ""
	if ua != "" {
		uaArg = " -A " + quoteShell(ua)
	}
	contractFile := filepath.Join(workDir, "api_contract.json")
	// 1단계: 하나씩 탐지하고, 적중하면 작업 디렉터리에 내려받고 멈춘다.
	probe := fmt.Sprintf(
		"for u in %s; do code=$(curl -sS%s -o %s -w '%%{http_code}' --max-time 20 \"$u\"); "+
			"if [ \"$code\" = \"200\" ]; then echo \"CONTRACT $u\"; break; fi; done",
		strings.Join(quoted, " "), uaArg, quoteShell(contractFile))
	// 2단계: 파싱 스크립트에 넘긴다.
	return probe + " ; " + fmt.Sprintf("python3 %s %s", quoteShell(scriptPath), quoteShell(contractFile))
}

// contractScriptName은 계약 파싱 스크립트의 파일 이름이다.
const contractScriptName = "api_contract.py"

// WriteContractScript는 계약 파싱 스크립트를 작업 디렉터리에 쓰고 스크립트 경로를 반환한다.
func WriteContractScript(dir string) (string, error) {
	path := filepath.Join(dir, contractScriptName)
	if err := os.WriteFile(path, []byte(contractScriptSource), 0o644); err != nil {
		return "", err
	}
	return path, nil
}

// contractScriptSource는 계약 파싱 스크립트의 소스다(순수 표준 라이브러리, 서드파티 의존성 없음).
//
// 출력 구조:
//
//	{
//	  "contract": "https://t/openapi.json",   // 적중한 계약 파일(찾지 못하면 빈 값)
//	  "found": true/false,
//	  "api_count": 12,                          // 인터페이스 총수
//	  "endpoints": [ {path, method, summary, auth_required, params:[{name,in,required}]} ],
//	  "auth_endpoints": [ ... ],                // 인증이 필요한 것들(권한 우회 발굴은 이것부터 본다)
//	  "auth_schemes": ["bearer","apiKey"],     // 계약에 선언된 인증 방식
//	}
//
// '인증이 필요한 인터페이스'를 따로 나열하는 이유: 권한 우회/미인증 접근 발굴의 진입점이 바로 이 인터페이스들이다.
// 수백 개 인터페이스에 섞여 있으면 모델은 십중팔구 앞의 몇 개만 본다.
const contractScriptSource = `#!/usr/bin/env python3
"""API 계약 파싱(api_contract 도구의 실행부).

사용법: api_contract.py <계약 파일>
OpenAPI 3 / Swagger 2.0(JSON) 지원. YAML은 파싱하지 않음(추가 의존성 필요),
Postman collection은 최선을 다해 파싱.
출력 JSON: 일치한 계약, 인터페이스 목록, 인증이 필요한 인터페이스.
"""
import json, sys


def load(path):
    try:
        with open(path, "rb") as f:
            return f.read().decode("utf-8", "replace")
    except OSError:
        return ""


def params_of(op):
    """한 작업의 파라미터 목록을 가져옴(OpenAPI3: parameters + requestBody; Swagger2: parameters)."""
    out = []
    for p in (op.get("parameters") or []):
        name = p.get("name")
        if not name:
            continue
        sch = p.get("schema") or {}
        out.append({
            "name": name,
            "in": p.get("in", ""),
            "required": bool(p.get("required", False)),
            "type": sch.get("type", "") or p.get("type", ""),
        })
    rb = op.get("requestBody") or {}
    for name, sch in (rb.get("content") or {}).items():
        if isinstance(sch, dict):
            for pn in (sch.get("properties") or {}):
                out.append({
                    "name": pn,
                    "in": "body:" + name,
                    "required": bool(((sch.get("properties") or {}).get(pn) or {}).get("required", False)),
                    "type": (((sch.get("properties") or {}).get(pn) or {}).get("type", "")),
                })
    return out


def auth_required(op, spec):
    """이 작업에 인증이 필요한지 여부.

    판단 기준: 작업 자체의 security 우선, 없으면 전역 security 사용.
    빈 security 배열 []은 【명시적으로 공개 선언】을 뜻함 — 그러면 인증 필요로 치지 않음.
    """
    sec = op.get("security", spec.get("security"))
    if sec is None:
        return False
    if isinstance(sec, list) and len(sec) == 0:
        return False
    return bool(sec)


def auth_schemes(spec):
    out = []
    comps = ((spec.get("components") or {}).get("securitySchemes")
             or spec.get("securityDefinitions") or {})
    for name, sch in comps.items():
        t = (sch or {}).get("type", "")
        if t:
            out.append(t if t != "apiKey" else "apiKey:" + str((sch or {}).get("name", "")))
    return out


def parse_openapi(spec):
    endpoints = []
    paths = spec.get("paths") or {}
    for path, item in paths.items():
        if not isinstance(item, dict):
            continue
        common = item.get("parameters") or []
        for method, op in item.items():
            if method.lower() not in ("get", "post", "put", "delete", "patch",
                                      "head", "options", "trace"):
                continue
            if not isinstance(op, dict):
                continue
            op = dict(op)
            op["parameters"] = (op.get("parameters") or []) + common
            endpoints.append({
                "path": path,
                "method": method.upper(),
                "summary": (op.get("summary") or op.get("description") or "")[:120],
                "auth_required": auth_required(op, spec),
                "params": params_of(op),
                "tags": op.get("tags") or [],
            })
    return endpoints


def parse_postman(spec):
    endpoints = []
    def walk(items, prefix=""):
        for it in items or []:
            if not isinstance(it, dict):
                continue
            if "item" in it:
                walk(it.get("item"), prefix)
            else:
                req = it.get("request") or {}
                url = req.get("url")
                if isinstance(url, dict):
                    raw = url.get("raw") or ""
                else:
                    raw = url or ""
                path = raw.split("?")[0]
                # 절대 URL도 origin을 떼어 냄 — 목록에 필요한 것은 path이지 URL 전체가 아님.
                if path.startswith("http://") or path.startswith("https://"):
                    rest = path.split("://", 1)[1]
                    slash = rest.find("/")
                    path = rest[slash:] if slash >= 0 else "/"
                if path and not path.startswith("http"):
                    path = prefix + path
                endpoints.append({
                    "path": path,
                    "method": (req.get("method") or "GET").upper(),
                    "summary": (it.get("name") or "")[:120],
                    "auth_required": bool(req.get("auth")),
                    "params": [],
                    "tags": [],
                })
    walk(spec.get("item"))
    return endpoints


def main():
    if len(sys.argv) < 2:
        print(json.dumps({"error": "사용법: api_contract.py <계약 파일>"}))
        return 1
    raw = load(sys.argv[1])
    out = {
        "contract": sys.argv[1],
        "found": False,
        "api_count": 0,
        "endpoints": [],
        "auth_endpoints": [],
        "auth_schemes": [],
    }
    if not raw.strip():
        out["error"] = "계약 파일이 비어 있거나 읽을 수 없음"
        print(json.dumps(out, ensure_ascii=False, indent=2))
        return 0
    try:
        spec = json.loads(raw)
    except ValueError as e:
        out["error"] = "JSON 형식이 아님(YAML 계약이면 수동으로 읽어야 함): %s" % e
        print(json.dumps(out, ensure_ascii=False, indent=2))
        return 0
    if "paths" in spec:
        eps = parse_openapi(spec)
        out["auth_schemes"] = auth_schemes(spec)
    elif "item" in spec:
        eps = parse_postman(spec)
    else:
        eps = []
        out["error"] = "인식되지 않는 계약 형식(paths도 item도 없음)"
    out["found"] = bool(eps)
    out["api_count"] = len(eps)
    out["endpoints"] = eps
    out["auth_endpoints"] = [e for e in eps if e.get("auth_required")]
    print(json.dumps(out, ensure_ascii=False, indent=2))
    return 0


if __name__ == "__main__":
    sys.exit(main())
`
