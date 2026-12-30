# api-recon — 참고 매뉴얼

Grep 레시피, `config.json` 템플릿 및 트러블슈팅 가이드입니다. 모든 grep은 `js/` 디렉터리를 대상으로 실행합니다. bundle이 한 줄로 압축된 경우 `js-beautify` 또는 `sed 's/}/}\n/g'`를 먼저 적용할 수 있으나, 보통은 컨텍스트 윈도우를 포함한 raw grep만으로 충분합니다.

## 스크립트 설명

`scripts/` 내 모든 파일은 **참고 템플릿**이며, 실행 전 반드시 대상 사이트에 맞게 조정해야 합니다. 주요 수정 지점은 다음과 같습니다:

| 스크립트 | 주요 수정 필요 항목 |
|---|---|
| `harvest_static.py` | endpoint 정규식, webpack/Vite manifest 파싱, 마이크로 프론트엔드 publicPath, 재시도/동시성 |
| `runtime_harvest.js` | neutralize 필드명 및 성공값, stub 매칭 규칙 및 body 구조, routes 소스, WS 기록, `waitUntil`/`routeTimeout`/`proxy` |
| `preload.js` | `loginPathRe`, L1 stubs, `neutralize.fields`, `apiPattern`, L3 활성화 여부, `recordDetail`, `observe.*`, `neutralizeVueRouter` |
| `spider_mpa.py` | `--exclude` 파괴적 링크, cookie, depth/max, 동일 출처 필터 |
| `extract_route_map.py` | `routeMap` / `routeLink` 정규식, KEY 네이밍 패턴 |
| `build_perm_tree.py` | `userRouteAuth` 파싱, `ROOTS`/`PREFIX_PARENT` 계층 휴리스틱, stub 최상위 필드명 |
| `config.json` | 위 모든 사이트 전용 파라미터의 통합 진입점 |

조정한 파일은 작업 디렉터리(예: `recon/`)에 두고, 보고서에 참고 스크립트 대비 구체적인 변경 사항을 명시하는 것을 권장합니다.

---

## A. 인증 3대 관문 역분석

### A1. 렌더링 관문 — 「로그인 여부를 어떻게 판단하는가?」

```bash
grep -rhoaE '.{0,40}(isLogin|isAuthenticated|loggedIn|hasLogin|requireAuth)\b.{0,80}' js | head
grep -rhoaE 'function (getUser|getToken|getAuth)[0-9]?\([^)]*\)\{.{0,200}' js | head
grep -rhoaE '(localStorage|sessionStorage)\.getItem\("[^"]+"\)' js | sort -u
grep -rhoaE '(Cookies?|cookie)\.(get|load)\("[^"]+"\)' js | sort -u
grep -rhoaE '\batob\(|JSON\.parse\(|jwt|decode' js | head
```

`isLogin = f(getUser())` → `getUser = decode(storage.read(KEY))` 체인을 찾아 **저장 키**, **컨테이너**(Cookie vs localStorage), **인코딩 방식**을 확정합니다:

| 인코딩 | config 위조 방식 |
|---|---|
| 평문 문자열 / `"1"` / token | `"value": "anything-truthy"` |
| `JSON.parse(x)` | `"value": "json:{\"id\":1,\"username\":\"admin\"}"` |
| `JSON.parse(atob(x))` | `"value": "b64json:{\"id\":1,\"username\":\"admin\"}"` |
| JWT | 서명 없음/`alg:none` JWT, 또는 bundle 내 키로 서명 |
| 암호화 (SM2/AES/RSA) | 하드코딩된 키 탐색; 렌더링 관문이 디코딩 가능한 blob만 요구하면 forge 가능, 아니면 정적 분석으로 폴백 |

→ `cookies` / `localStorage`에 기록합니다.

### A2. 인터셉터 관문 — 「무엇이 `/login` 이동을 트리거하는가?」

```bash
grep -rhoaE '.{0,60}(interceptors\.response|axios|request\.use).{0,120}' js | head
grep -rhoaE '.{0,40}(response_code|errcode|errno|\bcode\b|\bret\b|\bstatus\b)\s*[=!]==?\s*[\-0-9]{1,4}.{0,60}' js | head -20
grep -rhoaE '.{0,40}(Not logged in|请重新登录|登录已过期|unauthorized|登录失效|授权|token.{0,10}invalid).{0,40}' js | head
grep -rhoaE '.{0,30}(location\.href|router\.(push|replace)|navigate)\([^)]*login[^)]*\)' js | head
```

확정 항목: **필드명**, **성공값**(보통 `0` 또는 `200`), **리다이렉트를 트리거하는 실패값**. junk session으로 검증합니다:

```bash
curl -sk -X POST -H 'Cookie: <fakekey>=junk' https://target/api/<protected> -d '{}' -H 'Content-Type: application/json'
```

→ `neutralize.fields` + `neutralize.success`에 기록합니다.

### A3. 콘텐츠 관문 — 「메뉴/권한은 어디서 오는가?」

```bash
grep -rhoaE '"/api[^"]*(permission|perm|role|menu|acl|resource|nav)[^"]*"' js | sort -u
grep -rhoaE '.{0,30}(menus|permissions|menuList|routeList|authList|role_permissions)\b.{0,120}' js | head
grep -rhoaE 'userRouteAuth|getResultTree|routeMap|routeLink|hasPermission|checkAuth' js | head
grep -rhoaE '([A-Z_][A-Z0-9_]*):\{name:"[^"]*",link:"/[^"]+"\}' js | head
```

**2계층 데이터** (일반적인 기업 관리자 백오피스):

| API | 전형적 payload | 소비 측 |
|---|---|---|
| `.../role_permissions` | `{ permissions: string[], role_type }` | 라우트 가드, 버튼 수준 ACL |
| `.../permissions/all` | `tree[{ code, position, children }]` | 사이드바 메뉴 렌더링 |
| bundle 내 `userRouteAuth` | `{ CODE: { url, name? } }` | code → 프론트엔드 path |
| bundle 내 `routeMap` | `{ KEY: { name, link } }` | 별칭 해석 (webpack `o.DASHBOARD`) |

소비 측 코드를 읽어 `getResultTree(tree, permissions)`의 필터링 방식과 `v-if` / `hasAuth(code)`가 어떤 필드를 검사하는지 확인합니다.

**수동 forge** (소규모 사이트): permissive payload를 구성해 `stubs`에 넣습니다.

**전체 권한 트리 복원** (대규모 사이트, 사이드바/하위 모듈이 여전히 비어 있는 경우): **I절** 참조.

---

## B. config.json 템플릿

```json
{
  "baseUrl": "https://target/",
  "runtimeMode": "both",
  "chromium": "/usr/bin/chromium",

  "cookies": [
    { "name": "auth", "value": "b64json:{\"id\":1,\"username\":\"admin\",\"role\":\"admin\",\"func\":{},\"permissions\":[\"*\"]}" }
  ],
  "localStorage": { "token": "faketoken", "isLogin": "1" },

  "neutralize": {
    "fields": ["response_code", "code", "errno", "ret", "status"],
    "success": 0,
    "flags": { "success": true, "message": "ok" }
  },
  "forward": true,
  "loginUrlPattern": "/login",
  "apiPattern": "/api/|/rest/|/graphql",

  "mockTier": "L1+L2",
  "recordDetail": true,
  "observe": {
    "storageReads": false,
    "cookieReads": false,
    "xhrHeaders": true
  },
  "neutralizeVueRouter": true,
  "stubs": [
    {
      "match": "permissions/all|/menu|role_permissions",
      "body": {
        "response_code": 0, "code": 0,
        "data": {
          "permissions": ["*"],
          "menus": [
            { "name": "dashboard", "path": "/dashboard", "show": true, "children": [] },
            { "name": "alert", "path": "/alert", "show": true, "children": [] }
          ]
        }
      }
    }
  ],

  "explore": {
    "clickTabs": true,
    "clickTables": true,
    "pushStateFallback": true,
    "maxMenuItems": 50
  },

  "routes": ["/dashboard", "/alert", "/asset", "/device", "/report", "/config", "/system"],
  "waitMs": 1500, "perRouteMs": 900, "headless": true,
  "waitUntil": "domcontentloaded",
  "routeTimeout": 12000,
  "proxy": "",

  "captureResponses": true, "recordWs": true, "respMax": 600
}
```

필드 설명:
- `runtimeMode`: `depth` (Puppeteer), `coverage` (browser MCP), `both`
- `cookies[].value` 접두사: `b64json:` → base64(JSON); `json:` → 원시 JSON; 접두사 없음 → 리터럴
- `forward: true`: 실제 요청을 전달한 뒤 코드 필드만 치환; `false`: 완전 오프라인 stub
- `mockTier`: coverage 모드에서 preload가 활성화할 계층 (예: `L1+L2`, `L1+L2+L3`)
- `routes`: `routes.txt`에서 가져옴; 메뉴 forge 후 harness가 `<a href>`를 자동 추가
- `captureResponses` / `recordWs`: depth 모드에서만 유효
- `waitUntil`: 대형 SPA에서는 `networkidle2` 멈춤을 피하기 위해 `domcontentloaded` 사용
- `routeTimeout`: 단일 라우트 `page.goto` 타임아웃 (밀리초)
- `proxy`: Puppeteer `--proxy-server`; `HTTP_PROXY` / `HTTPS_PROXY` 환경 변수도 사용 가능

### B1. 이중 stub 템플릿 (`role_permissions` + `permissions/all`)

```json
"stubs": [
  {
    "match": "role_permissions",
    "body": {
      "response_code": 0,
      "data": {
        "permissions": ["MONITOR", "MONITOR_ALERT", "THREAT", "ASSETS_RISK"],
        "role_type": "SUPER_ADMIN"
      }
    }
  },
  {
    "match": "permissions/all",
    "body": {
      "response_code": 0,
      "data": [
        {
          "code": "MONITOR",
          "position": 1,
          "children": [
            { "code": "MONITOR_ALERT", "position": 1, "children": [] }
          ]
        }
      ]
    }
  }
]
```

최상위 필드명(`response_code` / `code` / `data`)은 A2 인터셉터 관문과 일치해야 하며, `permissions`는 tree의 모든 leaf code를 포함해야 합니다.

---

## C. coverage 모드: preload 설정

`scripts/preload.js` 상단의 `CONFIG` 객체를 편집하거나, CDP 주입 전에 치환합니다:

```javascript
const CONFIG = {
  loginPathRe: /\/(login|signin)(\/|$|\?)/i,
  mockTier: 'L1+L2',
  forward: true,
  recordDetail: true,
  extractUrlsFromResponse: true,
  neutralizeVueRouter: true,
  observe: { storageReads: false, cookieReads: false, xhrHeaders: true },
  neutralize: { fields: ['response_code', 'code'], success: 0 },
  stubs: [ /* config.json의 stubs와 동일 */ ],
  apiPattern: /\/(api|apis|v\d+|dev|internal|graphql)\//i,
};
```

검증: `window.__API_RECON_PRELOAD__ === true` 및 pathname이 안정적으로 유지되는지 확인.

기록 결과 내보내기:

```javascript
JSON.stringify({
  apis: [...window.__API_RECON_LOG__],
  detail: window.__API_RECON_DETAIL__,
  routes: [...(window.__API_RECON_ROUTES__ || [])],
  observe: window.__API_RECON_OBSERVE__,
}, null, 2)
```

---

## D. preload / runtime Hook 기능

preload(coverage)와 runtime_harvest(depth)에 내장된 브라우저 Hook 기능 및 지원 범위:

| Hook 기능 | API 탐색 가치 | 지원 여부 |
|---|---|---|
| fetch / XHR.open Hook | 요청 URL/메서드 기록 | ✅ `recordDetail` + `__API_RECON_LOG__` |
| XHR.setRequestHeader Hook | Authorization 등 헤더 발견 | ✅ `observe.xhrHeaders` |
| localStorage/cookie 읽기 Hook | 세션 키 이름 확인 | ⚠️ 선택 사항 `observe.storageReads/cookieReads` |
| Vue 라우트 추출 | frontendRoutes 보완 | ✅ `__API_RECON_ROUTES__` (로드된 라우트) |
| Vue 라우트 가드 무력화 / 로그인 이동 차단 | 모듈 전개로 API 트리거 | ✅ `neutralizeVueRouter` + 네이티브 이동 무력화 |
| React 라우트 추출 | 라우트 보완 | ⚠️ 정적 + 클릭; 전용 Hook 없음 |
| 페이지 이동 차단 (로그인 path) | 페이지에 머물며 분석 | ⚠️ 비즈니스 내비게이션 방해를 막기 위해 로그인 path만 차단 |
| 암호화 라이브러리 Hook (CryptoJS/SM 등) | 암호화 파라미터 → 평문 API body | ❌ 암호화 함수 입력 인자를 수동 Hook; 결론을 config에 기록 |
| 안티 디버깅 bypass | 우회 실패 시 runtime API 기록 불가 | ❌ 수동 처리 필요; 정적 분석은 여전히 사용 가능 |

---

## E. Endpoint 추출 정규식 (정적 결과가 너무 적을 때)

`harvest_static.py`의 `extract_endpoints`를 완화하거나 수동으로 실행합니다:

```bash
grep -rhoaE '"/[a-z][A-Za-z0-9_/\-]{3,}"' js | sort -u
grep -rhoaE '/api/[a-zA-Z0-9_./-]+' js | sort -u
```

---

## F. 트러블슈팅

| 현상 | 원인 → 조치 |
|---|---|
| 정적 API가 매우 적음 | endpoint 패턴 불일치 → 정규식 완화 (E절) |
| chunk 수 ≪ manifest | CSS-only 또는 미배포 chunk; 404는 재시도 완료 |
| runtime이 여전히 로그인 화면 표시 | 렌더링 관문 오류 → A1 재확인: 키 이름, 컨테이너, 인코딩, domain |
| 셸에는 진입했으나 모듈이 공백 | 콘텐츠 관문 → 메뉴 forge (A3); `routes` path가 틀렸을 수 있음 |
| 모든 라우트에 bootstrap/locale만 존재 | 권한 코드 누락 → I절 권한 트리 복원; `role_permissions` + `permissions/all` 이중 stub 점검 |
| 사이드바 항목은 있으나 하위 페이지 공백 | tree에 중간 노드 누락 또는 code가 `userRouteAuth`와 불일치 |
| 모든 API 호출 시 로그인으로 이동 | 인터셉터 관문 → `neutralize` 확인; 중첩 필드는 walk 로직 확장 필요 |
| WS 프레임이 0개 | 사용자 상호작용 이후 subscribe 발생; `perRouteMs` 증가 |
| 응답 본문이 비어 있음 | `forward: true`일 때만 실제 응답 확보 가능 |
| Chromium 없음 | chromium 설치 또는 `config.chromium` / `CHROMIUM` 설정 |
| Mock이 많은데도 로그인으로 복귀 | Hook 시점이 늦거나 `location.href` setter 누락 → document-start + preload 사용 |
| 목록이 모두 비어 있음 | L3 빈 배열은 정상; Tab/설정/상세 클릭 계속 진행 |
| Redux action을 라우트로 오인 | get/set/change/clear/toggle/upload가 포함된 내부 path 필터링 |
| Vue가 여전히 로그인으로 이동 | preload가 document-start가 아님 → 주입 시점 수정; 또는 `neutralizeVueRouter: false`일 때 수동으로 가드 제거 |
| 응답에 URL이 있으나 log에 없음 | `extractUrlsFromResponse` 활성화; 또는 `__API_RECON_DETAIL__`에서 수동 추출 |
| Authorization 헤더 이름을 모름 | `observe.xhrHeaders` 활성화 또는 DevTools에서 요청 헤더 확인 |
| runtime이 매우 느리거나 타임아웃 | `waitUntil: domcontentloaded`로 변경; `routeTimeout` 축소; `networkidle2` 사용 금지 |
| 프록시 연결 실패 | `proxy` / 환경 변수 점검; Puppeteer와 curl의 프록시 포트 일치 여부 확인 |

---

## G. 강화된(Hardened) 대상

서버 측에서 단계별로 세션을 검증하는 경우(위조 불가능한 서명 쿠키, 서버 렌더링되어 stub 불가능한 메뉴), runtime은 셸 단계에서 멈추게 됩니다. 이는 예상된 동작입니다:

- **정적 분석만으로 endpoint 열거는 충분** — 모듈 path는 코드 내에 존재합니다.
- 인가 범위가 허용한다면 **실제 세션**으로 동일한 harness를 실행하세요: `forward: true`, neutralize 불필요, 실제 methods/params/responses 캡처 가능.

---

## H. 단일 작업 체크리스트

1. 인가 범위 확인
2. `scripts/harvest_static.py` **읽기** → 대상에 맞게 조정 → 실행 → `api_static.txt`, `routes.txt` 검토
3. **Phase 1b**: path 앵커 윈도우 확장 + 바인딩 계층 → `param_candidates.json` (J절)
4. A1/A2/A3 역분석 → 사이트 전용 `config.json` 작성
5. `runtime_harvest.js` / `preload.js`를 **읽고 조정한 뒤** 실행
6. `runtimeMode=depth`: `npm install` → 조정된 harvest 스크립트 실행
7. `runtimeMode=coverage/both`: document-start로 조정된 preload 주입 → browser MCP 동적 열거 + **파라미터 트리거 매트릭스**
8. 모듈이 렌더링되지 않으면 → **I절 권한 트리 복원** → stubs 패치 → 재실행
9. 파라미터 다중 샘플 diff + 오류 역추적 → `params_merged.json`
10. 병합 → `site_map.json` + `api_merged.txt`, 커버리지·누락 구간·스크립트 수정 사항을 솔직하게 기재

---

## I. 권한 트리 복원 (Phase 4 심화)

단순한 `menus: [{ path, show: true }]` forge가 통하지 않고 하위 모듈이 마운트되지 않을 때 사용합니다.

### I1. auth 모듈 위치 파악

```bash
grep -l 'userRouteAuth' js/*.js
grep -l 'routeMap\|routeLink' js/*.js
grep -rhoaE 'getResultTree|role_permissions|permissions/all' js | head
```

기록 항목: **권한 API path**, **응답 필드명**, **소비 chunk 파일명**.

### I2. routeMap 추출

```bash
python3 scripts/extract_route_map.py recon/js recon/
# 산출물: recon/route_map.json
```

`[!] no routeMap pattern found`가 나오면 `extract_route_map.py`의 정규식을 완화하거나 수동으로 grep합니다:

```bash
grep -rhoaE '([A-Z_][A-Z0-9_]*):\{name:"[^"]*",link:"/[^"]+"\}' js | head -20
```

### I3. 권한 트리 + stub 구축

```bash
python3 scripts/build_perm_tree.py recon/js recon/ --config recon/config.json
```

스크립트 로직:
1. `userRouteAuth={MONITOR:{url:...},...}` 파싱 (webpack 별칭 `He=o.DASHBOARD` 포함)
2. `route_map.json`으로 alias → 실제 path 해석
3. code 접두사로 parent 추론 (`MONITOR_ALERT` → `MONITOR`)
4. `permissions_tree.json`, `permissions_all_stub.json`, `role_permissions_stub.json` 출력
5. `--config` 지정 시 `config.json`의 `stubs` 및 확장된 `routes` 자동 기록

**대상에 맞게 조정** (스크립트 상단):
- `DEFAULT_ROOTS`: 최상위 모듈 code 목록
- `DEFAULT_PREFIX_PARENT`: `PREFIX_` → parent 매핑
- `DEFAULT_EXTRA_PARENT`: 접두사 관계가 아닌 orphan 노드

### I4. stub 일관성 검증

```bash
# permissions 개수는 userRouteAuth 항목 수와 비슷해야 함
wc -l recon/perm_codes_all.txt
# routes는 route_map의 모든 link를 포함해야 함
python3 -c "import json; m=json.load(open('recon/route_map.json')); r=set(json.load(open('recon/config.json'))['routes']); print('missing', [v['link'] for v in m.values() if v['link'] not in r])"
```

### I5. runtime 재실행 및 비교

```bash
node recon/runtime_harvest.js recon/config.json
# forge 전후 runtime_api.json 항목 수 비교; /attack, /asset 등에서 모듈 API가 나타나는지 확인
```

| forge 전 | forge 후 (성공) |
|---|---|
| 모든 라우트에 동일한 3–5개 bootstrap | 라우트마다 서로 다른 module API 트리거 |
| `/api/locale/language`만 존재 | `/api/web/...` 모듈 endpoint 등장 |
| `routes.txt` 한 자릿수 라우트 | `route_map` 기반 80–110개 이상 `routes` |

### I6. 여전히 실패할 때

- **coverage 모드**: 사이드바 + Tab 클릭, 권한 gating이 상호작용 이후에 요청될 수 있음
- **stub 필드**: 실제 API(curl + 실제 session)와 stub의 중첩 구조 비교
- **추가 가드**: `hasPermission|checkRole|func.` 등 버튼 수준 검사를 grep하여 `role_permissions.permissions` 확장
- **정적 폴백**: 모듈 API path는 `api_static.txt`에 남아 있으므로 runtime은 METHOD/body 보완 용도로 활용; 파라미터는 `param_candidates.json` + 기록된 샘플 유지

---

## J. 파라미터 역분석 (Phase 1b / 5b / 5c)

**방법론이며 범용 스크립트가 아닙니다.** path는 정규식으로 찾고, 파라미터는 앵커 윈도우 확장 + UI 바인딩 체인 + 다중 샘플 diff + 오류 역추적으로 찾습니다.

### J1. 앵커 윈도우 확장 — path에서 요청 조립 객체 찾기

```bash
# Phase 1에서 확보한 path를 앵커로 사용
grep -n '"/api/user/list"' js/*.js
grep -rhoaE '.{0,120}("/api[^"]+").{0,200}' js | head
grep -rhoaE '(params|data|body|payload)\s*:\s*\{' js | head
grep -rhoaE '(get|post|put|delete|patch)\([^,]+,\s*\{' js | head
```

### J2. 래퍼 계층 및 전송 형태

```bash
# axios / 통합 request
grep -rhoaE '(axios|request)\.(get|post|put|delete|patch)\(' js | head
grep -rhoaE 'interceptors\.(request|response)' js | head

# GraphQL
grep -rhoaE '(query|mutation)\s+\w+|gql`|graphql\(' js | head
grep -rhoaE '\$[a-zA-Z_]+\s*:\s*(Int|String|Boolean|\[)' js | head

# FormData / multipart
grep -rhoaE 'FormData|\.append\(' js | head

# 경로 파라미터
grep -rhoaE 'path:\s*"/[^"]*:[^"]+"' js | head
grep -rhoaE 'useParams|route\.params|\$route\.params' js | head
```

### J3. 검증 관문 — 필수 / 형식 / 열거형

```bash
grep -rhoaE '(required|message|pattern|enum|validator)\s*:' js | head
grep -rhoaE 'yup\.|zod\.|async-validator|Form\.Item|a-form-item|el-form-item' js | head
grep -rhoaE 'rules\s*:\s*\[|name:\s*["\'][a-zA-Z_]+["\']' js | head
grep -rhoaE 'label.*value|options\s*:\s*\[' js | head
```

### J4. 바인딩 계층 — 폼 → API

```bash
grep -rhoaE 'onFinish|handleSubmit|getFieldsValue|validateFields' js | head
grep -rhoaE '(pick|omit|transform|dayjs|moment)\(' js | head
```

runtime 보완: DevTools → Network → 요청 → **Initiator(호출 스택)**에서 `fetch`/`send`로부터 상위로 거슬러 올라가며 요청 조립 함수를 추적합니다.

### J5. 암호화 파라미터

```bash
grep -rhoaE 'encrypt|decrypt|sign|CryptoJS|sm2|sm3|sm4|RSA|AES' js | head
```

**암호문만 보고 필드를 추측하지 마세요** — 암호화 함수의 **입력 인자**를 Hook하여 암호화 전 평문 payload를 기록하고, 결론을 `config.json` / `param_candidates.json`에 적습니다.

### J6. 파라미터 트리거 매트릭스 (Phase 3 필수)

모듈별로 액션마다 1회씩 기록하고 요청 body/query를 diff합니다:

| 액션 | 주목할 항목 |
|---|---|
| 목록 첫 화면 | 페이지네이션 기본값 |
| 검색 | keyword, filters |
| 고급 필터 | optional 필드 |
| 신규/편집 | 전체 entity |
| 일괄 처리/내보내기 | `ids[]`, `exportType` |
| 정렬/페이지 이동 | `sortField`, `order` |

산출물 `param_samples.json`: `[{ "path", "method", "action": "search", "body", "query", "headers" }]`

### J7. 신뢰도 규칙

| 신뢰도 | 조건 |
|---|---|
| **높음** | 정적 callsite + runtime 2개 이상 샘플 일치 |
| **중간** | 정적 분석만 존재, 또는 runtime 1회만 존재 |
| **낮음** | 응답/오류 역추적, 2차 검증 미완료 |
| **트리거 대기** | 정적 분석으로 필드는 알지만 UI/권한 미도달 |

### J8. 시나리오별 빠른 조합

| 시나리오 | 순서 |
|---|---|
| REST 목록 페이지 | J1 요청 조립 객체 → J6 4회 diff → J3 rules |
| 신규/편집 폼 | J3 Form name → J4 submit 체인 → runtime 제출 + 의도적 공란으로 400 확인 |
| GraphQL | J2 variables 선언 → runtime 각 operation의 variables 기록 |
| 암호화 body | J5 입력 인자 Hook → 암호화 전 필드가 실제 params |

### J9. api-recon 단계 매핑

| api-recon | 파라미터 recon |
|---|---|
| Phase 1 정적 분석 | J1 앵커 윈도우 확장 |
| Phase 2 A2 인터셉터 | 전역 주입 필드 (tenantId, sign) |
| Phase 3 runtime | J6 트리거 매트릭스 + `param_samples.json` |
| Phase 4 권한 트리 | 모듈마다 폼이 다름 → 권한이 충분해야 전체 필드 트리거 |
| Phase 5 병합 | `params_merged.json` + 신뢰도; 단일 샘플로 필수 여부 단정 금지 |

### J10. 트러블슈팅

| 현상 | 조치 |
|---|---|
| 정적에는 필드명이 있는데 runtime에 전혀 나타나지 않음 | 「트리거 대기」로 표기; 권한 트리 보완 / 고급 필터 클릭 / 연동 select의 각 option 선택 |
| 동일 path인데 body 구조가 다름 | 정상 — `action`별로 분리 기록하며 강제로 schema를 합치지 않음 |
| stub 응답이 가짜인데 params를 보고 싶음 | stub 응답에서 역추적하지 말고 **outbound 요청**의 body/headers 확인 |
| 400 응답이 nested field를 보고함 | 최상위 래핑 `data`/`bizData`/`variables` 주의 |
| GraphQL에서 operation 이름만 보임 | `variables` JSON 펼치기; 정적 분석으로 `$var: Type` 탐색 |

---
