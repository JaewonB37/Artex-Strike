# 07 · web-view / 플러그인 / Worker / 미니프로그램 간 이동

## web-view

- 백엔드에 설정된 비즈니스 도메인(business domain)만 로드할 수 있으며, HTTPS여야 하고 IP/localhost는 불가합니다.
- 위험:
  - `src`가 사용자 입력이나 API 응답으로 제어되는 경우 → 오픈 리다이렉트(Open Redirect)/피싱; 초기 도메인이 정상이어도 H5 내부의 302 리다이렉트로 외부 도메인 이동 시 위챗이 차단하거나 허용할 수 있으므로 실제 테스트가 필요합니다.
  - H5 자체 XSS → JSSDK(`wx.miniProgram.navigateTo`, `postMessage`, `getEnv`)를 호출해 미니프로그램 페이지 이동이나 데이터 전달에 영향을 줄 수 있습니다.
  - `postMessage` 데이터 미검증 → 미니프로그램이 H5 데이터를 신뢰할 수 있는 입력(`token`, `userId`, `redirect`)으로 취급하는 문제.
  - Cookie/localStorage 공유 범위 및 로그아웃 시 정리 여부.
- 테스트: 본인 소유의 H5/테스트 도메인 사용; `src` 파라미터 구성; H5에서 `console.log`로 실행 증명; `bindmessage` 처리 로직 점검.

## 플러그인

- 플러그인은 서드파티 미니프로그램이며, 능동적으로 전달하지 않는 한 프레임워크가 데이터 격리를 보장합니다.
- 위험: 플러그인 제공자 침해/악성 업데이트; 플러그인 페이지의 사용자 정보 수집; 플러그인의 과도한 API 호출 권한; 플러그인 버전 미고정; 플러그인 기능 페이지(결제/배송지/영수증) 파라미터 변조.
- 테스트: `plugin.json`, `requirePlugin`, 플러그인 AppID/버전 파악; 플러그인 페이지 입력 파라미터 점검; 플러그인의 민감 데이터 반환 여부 점검; 플러그인 CVE/보안 공지 조회.

## Worker

- `wx.createWorker`는 독립 스레드에서 동작하며 UI 조작은 불가하고 여전히 미니프로그램 샌드박스 내에 있으며 `postMessage`를 사용할 수 있습니다.
- 주요 위험은 CPU/메모리 남용, worker 내부에 키/알고리즘 배치(여전히 역공학 가능), worker 스크립트 변조(리패키징 필요)입니다.
- 흔한 취약점 포인트는 아니며, 주로 안정성/리소스 관점에서 테스트합니다.

## 미니프로그램 간 이동

- `wx.navigateToMiniProgram({appId, path, extraData, envVersion})`, `wx.openEmbeddedMiniProgram`, `wx.navigateBackMiniProgram`.
- 위험: `appId/path`가 사용자 제어 가능한 경우 → 피싱/테스트 버전으로 이동; 대상 페이지가 `extraData`를 신뢰하는 경우 → 파라미터 인젝션/권한 우회; `envVersion: 'develop'/'trial'`로 미출시 버전 열기.
- 테스트: `appId`를 자체 테스트 미니프로그램으로 변경; `path` 변조; `extraData` 인젝션; 대상 페이지 동작 관찰.

## CPRF (교차 페이지/교차 미니프로그램 요청 위조)

- 원리: 페이지 `onLoad(options)`가 파라미터를 받아 로컬에 로그인된 token/openid와 결합해 자동으로 요청을 전송합니다. 공격자가 공유 경로/미니프로그램 코드를 구성해 피해자가 로그인 상태에서 열게 하면 의도치 않은 요청이 실행됩니다.
- 테스트:
  1. 본인 계정 2개 준비; 계정 A로 정상 로그인.
  2. `path?action=...&id=...` 형태의 공유 경로/미니프로그램 코드 구성.
  3. 계정 B(또는 피해자 시나리오)로 연 뒤 계정 A의 상태 변화 확인(읽기 전용 또는 롤백 가능한 작업만 수행).
  4. 증거: 피해자 계정 상태 변화 + 요청 로그; 악용 조건(링크 열람 필요) 명시.
- 오탐: 사용자 확인이 필요한 경우, 상태 변경이 없는 경우, token이 자동 포함되지 않는 경우.

## 페이지 라우트 파라미터 감사

- `app-config.json`/`app.json`에서 전체 페이지 목록 추출.
- `onLoad(options)`, `options.xxx`, `decodeURIComponent`, `navigateTo`, `redirectTo`, `switchTab` 검색.
- 파라미터가 다음 지점으로 직접 유입되는지 확인:
  - `wx.request`의 URL/data/header
  - `web-view src`
  - `wx.navigateToMiniProgram`의 appId/path
  - `wx.setStorage`/`eval`
- 고가치 파라미터: `redirect`, `url`, `path`, `id`, `userId`, `openid`, `token`, `action`, `type`.
