# 프론트엔드 정적 산출물의 HTTP 계약

내장 프론트엔드(`server/webui/dist`, `web/out`에서 복사됨)는 `server/webui_handler.go`가 서빙합니다. 본 문서는 해당 핸들러의 동작 계약입니다. 핸들러를 수정하기 전에 먼저 이 문서를 확인하고, 수정 후에는 본 문서와 `server/webui_handler_test.go`를 함께 업데이트하십시오.

## 1. 네임스페이스

하나의 요청 경로는 오직 하나의 네임스페이스에만 속하며, 판정은 `classifyWebuiPath`에 집중되어 있습니다:

| 경로 | 네임스페이스 | 동작 |
|---|---|---|
| `/`, `/login/`, `/system/agents/chain` (확장자 없음) | 문서(Document) | 내보낸 HTML 매칭; 미매칭 시 404 페이지 반환 |
| `*.html` | 문서(Document) | 정확 일치; 301 리다이렉트 없음(`/x/index.html` → `./x/` 방지) |
| `/_next/*`, `/__next.*` | 에셋(Asset) | 반드시 정확 일치 |
| 기타 확장자가 있는 경로(`.js` `.css` `.txt` `.ico` `.woff2` `.map` …) | 에셋(Asset) | 반드시 정확 일치 |
| `/_artex-strike_build.txt` | 신원(Identity) | 가상 파일, §3 참조 |

**이유**: 문서는 "특정 페이지로 폴백"할 수 있지만, 에셋은 그래서는 안 됩니다. 과거에는 존재하지 않는 모든 경로(`_next/static` 아래 사라진 chunk, `dashboard/index.txt` 같은 RSC 페이로드 포함)에 200 상태의 루트 HTML을 반환해 404 시맨틱이 유실되고 `text/javascript`가 `text/html`로 바뀌며, 심지어 브라우저에 1년간 캐시되는 문제가 있었습니다.

## 2. 캐시 및 상태 코드

| 상황 | 상태 | Cache-Control | 기타 |
|---|---|---|---|
| `_next/static/**` 실제 파일 | 200 | `public, max-age=31536000, immutable` | `ETag`; Next가 파일명을 콘텐츠 주소 지정(content-addressed)으로 생성 |
| 기타 에셋 일치 | 200 | `no-cache` | `ETag`, Range/304 지원 |
| 에셋 미일치 | **404** | `no-store` | `text/plain`, **절대 HTML 반환 금지** |
| 문서 일치 | 200 | `no-cache` | `Vary: Accept`, `ETag`, build meta 주입 |
| 문서 미일치 | **404** | `no-store` | 내보낸 `404.html` 본문 반환 |
| `/_artex-strike_build.txt` | 200 | `no-cache` | `text/plain`, `ETag`, `If-None-Match` → 304 |
| GET/HEAD 이외 메서드 | **405** | `no-store` | `Allow: GET, HEAD` |

모든 응답에는 `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer` 헤더가 포함됩니다(이전에는 `/api`에만 있었으나 문서에서는 사이트 전체 적용으로 기술되어 있었음).

Content-Type은 확장자 테이블에서 명시적으로 지정하며(`text/javascript`, `text/css`, `font/woff2` 등) `mime.TypeByExtension`을 사용하지 않습니다. Windows는 레지스트리를 참조하기 때문에 동일한 바이너리라도 호스트에 따라 `.js`에 서로 다른 MIME 타입을 줄 수 있기 때문입니다.

## 3. 빌드 신원 (Build Identity)

- 생성 방식: 내장 `dist`의 전체 파일을 경로순으로 정렬해 `relpath \0 content \0` 형태로 sha256 해싱한 뒤 앞 16자리 16진수를 취합니다. **동일한 산출물은 항상 같은 값을 가지며, 1바이트만 바뀌어도 값이 달라집니다.**
- 노출 지점:
  - 내보낸 모든 HTML의 `<head>` 직후에 `<meta name="artex-strike-build" content="<16 hex>">` 주입;
  - `GET /_artex-strike_build.txt` → 평문 16자리(제품명 없음, 비인증 조회 가능, 인수 검증 및 활성 페이지 자가 점검용);
  - `GET /api/version`(인증 필요) → `{"service","version","web_build"}`.
- 클라이언트는 `^[0-9a-f]{16}$` 형식만 수용합니다. 유효하지 않으면 "판정 불가"로 간주하고 세대(generation) 기반의 모든 자동 동작을 비활성화합니다(구 서버가 build.txt 대신 HTML을 반환할 때 영구 오탐이 발생하는 것을 방지).

## 4. 프론트엔드와의 관계

`web/src/lib/build-policy.ts`와 두 개의 가드(`components/runtime/`)가 본 계약에 따라 동작합니다. 페이지 시작 시 meta 값을 자신의 세대로 읽고, mount / bfcache `pageshow` / `focus` / 가시 상태에서 60초마다 `/_artex-strike_build.txt`를 가져와 비교합니다. 오직 "체인 페이지 + 저장되지 않은 초안 없음 + 페이지 열린 지 15초 이내" 조건에서만 자동으로 1회 새로고침하며(30초 쿨다운 + 지터), 그 외 상황에서는 상시 배너를 띄워 사용자가 직접 클릭하도록 합니다.

## 5. 동작 변경 사항 (업그레이드 유의)

| 경로 | 기존 동작 | 신규 동작 |
|---|---|---|
| `/_next/static/chunks/<미존재>.js` | 200 `text/html` + 1년 immutable | 404 `text/plain` + `no-store` |
| 임의의 알 수 없는 딥링크(`/no-such-route/`) | 200 홈 페이지 | 404 페이지(`404.html` 본문, 상태 코드 404) |
| `dashboard/index.txt` 등 RSC 페이로드 누락 | 200 HTML | 404 `text/plain` |
| `GET /api` (정확 일치) | 301 → `/api/` | API로 직접 진입(401/404) |
| `/404/`, `/_not-found/` | 200 | 200 (내보낸 페이지 본문 유지, Next 동작과 일치) |

### 폴백 스위치

`ARTEX_WEBUI_SHELL_FALLBACK=1`: **오직** 문서 네임스페이스의 미일치만 셸로 폴백(200 + `no-cache`)시키며, 에셋 네임스페이스는 404를 유지합니다. 엄격한 404 정책으로 예기치 않은 딥링크 문제가 발생했을 때 긴급 대응용으로 사용하며, 한 번의 릴리스 주기 동안 유지한 뒤 제거할 예정입니다. 이 스위치를 켜도 "누락된 chunk에 200 HTML을 반환하는" 구 동작은 돌아오지 않습니다.

## 6. 인수 검증 매트릭스

```bash
B=localhost:8787
curl -sI  $B/_next/static/chunks/nonexistent.js   # 404, text/plain, no-store, 无 immutable
curl -sI  $B/_next/static/chunks/<当前存在的>.js    # 200, text/javascript, immutable
curl -sI  $B/                                     # 200, text/html, no-cache, 含 meta artex-strike-build
curl -sI  $B/no-such-route/                       # 404, text/html(404 页), no-store
curl -sI  $B/api                                  # 401（不再是 301/200 HTML）
curl -s   $B/_artex-strike_build.txt                     # 16 位 hex；带 If-None-Match → 304
curl -s   -H "Authorization: Bearer <token>" $B/api/version   # version + web_build 一致
```

이 매트릭스를 스크립트(또는 CI 단계)로 작성해 두면 바이너리 교체 후 명령 한 줄로 인수 검증을 완료할 수 있습니다. 본 저장소에는 해당 스크립트를 내장하지 않습니다.
