---
name: mini-program
description: 위챗 미니프로그램 모의해킹：wxapkg 복호화 및 언패킹, API/시크릿/클라우드 환경 추출, 로그인 세션 및 권한 상승, 클라우드 개발(CloudBase), 결제 및 개방 기능, 증거 수집 및 보고서 작성
license: MIT
when_to_use: 사용자가 .wxapkg/.zip 파일을 업로드하거나 위챗 미니프로그램/AppID/미니프로그램 코드를 언급하며 보안 테스트, 코드 감사, API 발굴 또는 권한 우회 검증을 요청할 때
tags:
  cwe: [CWE-306, CWE-639, CWE-798, CWE-862]
  attack: [T1190, T1552]
  class: [mobile, api, cloud]
---

# 위챗 미니프로그램 모의해킹

미니프로그램 취약점의 핵심은 전통적인 웹 인젝션이 아니라 **API 인증 누락, 수평/수직 권한 상승(IDOR/Privilege Escalation), 비즈니스 로직 결함, 프론트엔드 신뢰, 클라우드 개발 설정 오류, 하드코딩된 시크릿**입니다. 핵심 원칙: **패키지는 진입점이고, 백엔드가 진짜 전장입니다.**

## 0. 입력 판별

- 첨부 파일은 보통 `tasks/<id>/uploads/`(작업 페이지) 또는 `sessions/<id>/uploads/`(대화 페이지)에 위치하며, 작업 설명/메시지에 절대 경로가 포함됩니다.
- 단일 `.wxapkg`, 다중 패키지(메인 패키지 + 서브 패키지), 패키지가 포함된 `.zip`, 또는 이미 압축 해제된 디렉터리를 지원합니다.
- AppID 추출: 경로 세그먼트/디렉터리명/파일명에서 `wx[0-9a-f]{16}` 패턴을 찾거나 사용자에게 직접 제공받습니다.
  **위챗 계정 ID인 `wxid_...`를 AppID로 착각하지 마세요** — V1MMWX 복호화 시 잘못 입력하면 비밀번호 오류를 띄우지 않고 깨진 데이터만 출력됩니다.
- 미니프로그램 패키지 출처: PC 위챗 3.x/4.x 캐시, Android/iOS 캐시, 사용자 내보내기. PC 패키지는 보통 `V1MMWX` 암호화 래퍼가 있으며, 모바일 패키지는 보통 평문입니다.

## 1. 언패킹 (이 단계부터 먼저 실행)

```bash
bash "${SKILL_DIR}/scripts/miniapp_unpack.sh" \
  --in "<wxapkg, zip 또는 디렉터리의 절대 경로>" \
  --out "<taskRoot>/miniapp" \
  --appid "<wx...>"          # 생략 가능, 스크립트가 경로에서 자동 추론
```

산출물 (`<taskRoot>/miniapp/<appid>/`):

| 경로 | 내용 |
|---|---|
| `raw/` | 자체 안전 파서로 추출한 원본 파일 (경로 탐색 방지; 디컴파일이 실패해도 JS/JSON 감사 가능) |
| `decrypted/` | V1MMWX 복호화 후 패키지 |
| `src_wedecode/` | wedecode 고품질 언패킹 결과 (설치된 경우; WXML 바인딩 보존율 최상, 4.x 지원 우수) |
| `src_unveilr/` | unveilr 고품질 언패킹 결과 (`UNVEILR_DIR` 설정 시; WXML 교차 검증용) |
| `src_killwxapkg/` | KillWxapkg 폴백 결과 (샌드박스/전용 디렉터리; WXML 바인딩 누락 가능) |
| `source` | 품질 점수가 가장 높은 산출물 (심볼릭 링크, 감사 시 최우선 사용) |
| `manifest.json` | AppID, 패키지 해시, 사용 도구, 품질 점수, 경고 사항 |

스크립트 동작 순서: 평문/`V1MMWX`/mac 구버전 암호화 감지 → AppID 확인 시 복호화 → 인덱스 사전 검증 (`../`, 절대 경로, UNC, NUL, 초과 길이 파일명 거부) → 안전 추출 → wedecode/unveilr/killwxapkg 순차 시도 → 각 산출물 품질 게이트 검증 → 최적 산출물 선택.

**도구의 종료 코드만 믿지 마세요**: KillWxapkg는 실패해도 exit 0을 반환할 수 있으므로 `manifest.json`의 `quality.status`와 `source` 존재 여부를 기준으로 판단합니다. 품질이 `partial`인 경우 동적 검증으로 우선 보완합니다.

## 2. 정적 감사

```text
miniapp_audit(dir="<taskRoot>/miniapp/<appid>/source")
```

출력 (`runDir/miniapp-audit/`):

- `report.json`: routes / endpoints / secrets / cloud / sign_candidates / sourcemaps / osv / summary
- `endpoints.txt`: 각 줄에 `METHOD URL  # file:line` 형식
- `secrets.txt`: 마스킹된 값 + 유형 + `file:line` + 컨텍스트

감사 중점 항목:
1. **API 및 도메인**: `wx.request/uploadFile/downloadFile/connectSocket`, `wx.cloud.callFunction`, `collection`, `uploadFile/downloadFile`, `web-view src`, 서드파티 SDK.
2. **시크릿**: AppSecret(32자 hex), 결제 키, 클라우드 AK/SK, 지도 API key, JWT, AES key/iv, 개인키, 업로드 토큰.
3. **클라우드 개발**: `env`, 클라우드 함수명, 컬렉션명, 스토리지 경로.
4. **서명/암호화**: `sign/hmac/md5/sha/aes/encrypt/decrypt` 정의 및 호출 지점.
5. **라우팅**: `app.json`/`app-config.json`의 pages/subPackages/plugins; 고가치 페이지(로그인/결제/주문/배송지/멤버십/업로드).
6. **sourcemap**: `*.js.map`, `//# sourceMappingURL`; 발견 시 고가치 항목.
7. **의존성**: `package.json` → OSV 취약점 조회.

출력 원칙: 모든 API/시크릿 항목에는 반드시 `file:line`을 명시해야 하며, 시크릿은 마스킹된 값만 남깁니다. 증거 없는 추측은 `hypothesis`로 표기하고 `confirmed`로 단정하지 않습니다.

## 3. 플랫폼 연계 작업

| 미니프로그램 발견 항목 | 플랫폼 동작 |
|---|---|
| AppID / 미니프로그램 본체 | `insert_assets(type=app, bundle_id=<AppID>, app_name=<이름>)` |
| API 엔드포인트 목록 | `insert_assets(type=endpoint)` (출처 및 상태 코드 포함) |
| 하드코딩된 시크릿 | `record_fact` (후속 검증용 전문) + `save_evidence` (마스킹된 파일/행 번호) |
| 클라우드 환경/함수/컬렉션 | `record_fact`; `references/04-cloudbase-security.md`에 따라 읽기 전용 점검 수행 |
| 캡처된 요청/응답 | `traffic_search` / `traffic_get` + finding에 트래픽 연결 |
| 권한 상승 후보 | `session_login`으로 A/B 두 계정 세션 생성 → `http_request` 대조 → `diff_responses` |
| 취약점 | `report_finding` (소스 행 + 요청/응답 + 재현 명령 + 영향 + 조치 방안) |
| 언패킹 산출물 | `save_evidence` (소스 행, manifest, 감사 JSON) |

플랫폼 내 기존 미니프로그램 참고 항목 (중복 작업 방지):
- `skills/src-hunting/references/authbypass-test.md:108,309` (미니프로그램 코드/이동 코드, `loginByOpenId` 빈 값 처리)
- `skills/src-hunting/references/idor-test.md:187,496` (클라우드 Registry, 번들 JS 내 하드코딩 토큰)
- `skills/src-hunting/references/exploitation-cheat-sheet.md:20,30-31,53,92` (클라우드 함수 Registry, 고객센터 체인, 빈 openId)

## 4. 동적 검증

### 4.1 패킷 캡처 (PC 위챗 / 에뮬레이터 / iOS)

PC 위챗 3.4.5+의 미니프로그램은 `WeChatAppEx.exe`/WMPF 런타임에서 실행되므로 **시스템 프록시를 따르지 않습니다**. Proxifier로 프로세스별 강제 포워딩을 설정합니다.

- 프로세스 규칙: `WeChat.exe;WeChatAppEx.exe;WeChatPlayer.exe;WechatBrowser.exe;WeChatAppEx*.exe`
- 프록시를 플랫폼 MITM 주소로 지정하고 플랫폼 CA를 설치 및 신뢰 설정하며, `Use target hostname in proxy request if available` 옵션을 체크합니다.
- Android 7+는 사용자 인증서를 신뢰하지 않음: Android 5/6 에뮬레이터 사용, 또는 루팅 + Magisk 시스템 인증서 설치, 또는 Postern SOCKS 사용.
- iOS: Wi-Fi 프록시 + 프로파일 설치 + 인증서 신뢰 설정.
- 패킷이 잡히지 않을 때: `references/02-traffic-interception.md`의 원인 트리에 따라 점검 (WMPF 네트워크 스택/인증서/pinning/QUIC/프록시 충돌).

### 4.2 로그인 상태 및 권한 검증

- `session_login`은 폼/JSON/Header/Cookie를 지원합니다. 미니프로그램 토큰은 주로 `Authorization`, `X-Token`, `token` 헤더 또는 query 파라미터에 위치합니다.
- 테스트 계정 두 개(A/B)의 세션을 생성하여 각 민감 API에 10가지 상태 매트릭스를 테스트합니다 (`references/03-auth-and-session.md` 참조).
- 객체 ID는 A/B 두 계정으로 대조하며 최소 샘플만 확인합니다.
- `diff_responses`로 A/B 응답 구조 차이(길이/필드/상태 코드)를 비교합니다.

### 4.3 클라우드 개발 / 결제 / 개방 기능

- 클라우드 함수: 전체 함수명 수집, 파라미터 최소화/빈 값/ID 교체, `getWXContext().OPENID` vs 입력 파라미터 openid 대조.
- 데이터베이스/스토리지: `read:true`/`write:true` 규칙, `doc.get`, `aggregate/watch`, fileID 열거.
- 결제: 서버 측 가격 계산, 콜백 서명 검증, 환불 누적 한도, 멱등성 검증 (반드시 테스트 가맹점/샌드박스에서만 수행).
- 개방 기능: 미니프로그램 코드 `scene/page`, URL Link `query`, 구독 메시지 `touser/page`, 미니프로그램 간 이동 `appId/path/extraData`.

## 5. 참고 문서 (필요할 때만 열람, 전체 통독 금지)

| 파일 | 열람 시점 |
|---|---|
| `references/00-overview.md` | 미니프로그램 프로젝트를 처음 수행하여 전체 프로세스가 필요할 때 |
| `references/01-recon-and-unpack.md` | 패키지 추출 경로, 복호화, 언패킹 실패 트러블슈팅 |
| `references/02-traffic-interception.md` | 패킷 캡처 불가/인증서/pinning 문제 해결 |
| `references/03-auth-and-session.md` | 로그인 흐름, session_key, 휴대전화 번호 인증, 권한 검증 매트릭스 |
| `references/04-cloudbase-security.md` | 클라우드 함수/데이터베이스/스토리지 보안 규칙 |
| `references/05-open-capability-abuse.md` | 미니프로그램 코드/URL Link/구독/고객센터/결제/배송 |
| `references/06-vuln-catalog.md` | 43종 취약점의 트리거/절차/증거/오탐 기준 |
| `references/07-webview-plugin-worker.md` | web-view/H5/플러그인/Worker/미니프로그램 간 이동/CPRF |
| `references/08-casebook.md` | 돌파구가 필요할 때 실제 사례의 공통점 확인 |
| `references/09-checklists.md` | 정보 수집/API/클라우드 개발/결제/개인정보 5대 체크리스트 |
| `references/10-automation.md` | AST/오염 분석/LLM/동적 auth matrix/난독화 해제 |
| `references/11-reporting.md` | 보고서 구조 및 SRC 반려 사유 |
| `references/12-sources.md` | 공식 문서/도구/연구 자료 출처 |

## 6. 완료 자가 점검

- [ ] AppID, 패키지 SHA-256, 언패킹 도구 및 품질 점수가 `manifest.json`에 기록되었는가.
- [ ] API 목록이 `insert_assets(type=endpoint)`로 등록되었으며 각 항목에 출처가 명시되었는가.
- [ ] 시크릿이 `record_fact`/`save_evidence`로 기록되었으며 마스킹 처리되었는가.
- [ ] 클라우드 환경/함수/컬렉션이 등록되고 보안 규칙이 평가되었는가.
- [ ] 고가치 페이지(로그인/결제/주문/배송지/멤버십/업로드)를 모두 점검했는가.
- [ ] 권한 검증 매트릭스에 최소한 토큰 없음, 빈 토큰, A→B, 일반→관리자, 만료/위조 토큰이 포함되었는가.
- [ ] 모든 finding에 소스 행/요청·응답/재현 명령/영향/조치 방안이 포함되었고 high/critical은 `evidence_check`를 통과했는가.
- [ ] 패키지 내 안전하지 않은 파일명이나 `partial` 언패킹 등의 제약 사항이 보고서에 명시되었는가.
