# 조사: 업그레이드 파이프라인 복원력 및 AI 환경 복구 (issue #104)

> 2026-12-01. 배경: issue #104의 사용자 피드백 2건 — ① Release zip 업그레이드가 자주 중단되어 업그레이드 불가;
> ② 호스트 환경 페이지에서 「LLM 설정 후 원클릭으로 AI가 환경 문제를 자동 해결」할 수 있기를 희망. 본 문서는 구현 전 조사 및 방안입니다.

## 1. 현황 지도 (`file:line`)

### 1. 자가 업데이트 파이프라인 (Go 측)

| 단계 | 위치 | 현황 |
|---|---|---|
| 업데이트 확인 | `selfupdate/github.go:150` `fetchRelease` | 단일 요청·재시도 없음; 403/429 고정 레이트 리밋 문구 |
| 프록시 폴백 체인 | `server/hostenv_api.go:102` `pickUpdateProxy` | 정적 우선순위: `update_proxy` → env → `install_proxy` → 전역 → 직결; **페일오버(장애 전환) 없음** |
| zip 다운로드 | `selfupdate/stage.go:167` `download` / `bundle.go:55` | 단발 GET으로 전체 `.part` 기록; **Range 없음, 재시도 없음**; `Client.Timeout` 30분이 유일한 안전망(유휴 읽기 타임아웃 없음) |
| 부분 파일 | `stage.go:60,69` / `bundle.go:57` / `hostd/selfupgrade.go:50,53` | 실패 시 일괄 `defer os.Remove`, **재시도 시 반드시 0바이트부터 재시작** |
| hostd 자가 교체 | `hostd/selfupgrade.go:26` `UpgradeSelf` | 동일 다운로드 함수 재사용(진행률/재시도/이어받기 없음); 실패 후 다음 reconcile 대기(5×30s, `hostenv_api.go:484`) |
| apply 진입점 | `server/update.go:354` `updateApply` | 캐시된 Release 사용(오류 짧은 TTL 2분 내 즉시 502); 토큰 주입은 check 측에만 존재(`update.go:311`) |
| 진행률 | `stage.go:274` `progressWriter` → SSE `update.go:481` | 다운로드 백분율이 `Content-Length`에 의존; 프론트엔드 90초 watchdog(`update-card.tsx:175`)이 조기 종료됨 |
| URL 화이트리스트 | `github.go:42` `allowedHosts` | `api.github.com` / `github.com` / `objects.*` / `raw.*` — **ghproxy류 접두사는 거부됨** |
| 검증 앵커 | `stage.go:19` `SHA256SUMS` → `bootstrap.go:158` `verifyStaged` | zip과 SUMS 동일 출처 다운로드; 교체 전 재검증 + 스모크 테스트 |

### 2. `install.sh` (스크립트 측이 오히려 열악한 네트워크에 더 강함)

- `install.sh:346` `curl --retry 5 --retry-all-errors --retry-delay 3 --retry-max-time 1800`;
  `install.sh:792` `-C -` 이어받기.
- 부족한 점: `TMP=$(mktemp -d)`(`install.sh:777`)가 EXIT 시 즉시 삭제되어 이어받기가 단일 실행 내에서만 유효; 미러 소스 미지원; `REPO`가 공식 소스로 하드코딩됨.

### 3. 호스트 환경 설치 체계

- 목록/감지: `hosttools/hosttools.go:211` 카탈로그 92종; `:575` `AvailableInPath`(Detect 규칙/`LookPath`);
  `:642` `Inventory`; `:666` `Summary`; `:686,719` 프롬프트 문구에 「누락 도구는 사용자에게 설치를 안내하고 **직접 설치하지 말 것**」 명시.
- 설치 경로: `server/hostenv_api.go:215` `hostenvInstall`(Lookup 화이트리스트) → `:248` `forwardHostInstall` → hostd Unix socket `POST /jobs(/with-sources)`; 일괄 설치 `:271`은 단일 도구를 순차 전달(hostd 세마포어 용량 1로 대기열 처리).
- hostd 실행: `hostd/server.go:167` `start`(화이트리스트→manual 거부→기설치 거부→대기열 토큰 취소 가능→설치 후 재검사);
  `:322` `execLogged`(`Setpgid` 프로세스 그룹 + 그룹 전체 kill + `WaitDelay` 10s + `waitProcessGone`);
  `:352` `runApt`(미러 프리셋 `hostd/install_sources.go:23` tencent/tuna); pip 2단계 재시도.
- 프론트엔드: `web/src/app/(main)/system/hostenv/page.tsx` 단일 도구 설치 버튼 `:179`, 일괄 「일괄 설치」 `:190`, 1.2초 job 폴링 `:112`, 진행 카드 `:548`.
- **Agent 측: 설치 도구 0개**. 모델은 `graphOverviewData`(`agent/tools.go:776`)와 planner 프롬프트(`agent/prompt_chain.go:235`)에서 누락 목록만 볼 수 있고 설치를 트리거할 수 없음 — #104-2의 공백.
- 신규 패널 참고 구현: planreview 채널(`agent/chat_task.go:40` `ChatInTask` / `server/plan_review.go:60` / `server/conversations.go:588` / 프론트엔드 `plan-review-sheet.tsx`); 주의할 점은 `ChatInTask`가 `spec.Store != nil`(작업 탐색 그래프)을 요구하지만 hostenv에는 작업 컨텍스트가 없음.

### 4. 외부 조사: GitHub 가속 미러 현황 (2026)

커뮤니티 공익 리버스 프록시(접두사 조합 `https://<mirror>/https://github.com/...`): `gh-proxy.com`(Anycast CDN), `ghproxy.net`(무광고, 이어받기 지원), `ghproxy.homeboyc.cn`(대용량 파일), `ghproxy.vip` 등.
**공통 리스크**: 공익 사이트는 수명이 짧고 수시로 중단되므로 사용 전 연결성 탐색(HEAD)이 필요하며 단일 의존성으로 하드코딩해서는 안 됨.
(출처: `gh-proxy.com` 공식 사용 가이드; chonglangbiji 2026-05 9개 미러 실측 비교; 텐센트 클라우드 커뮤니티 미러 목록; AlayaNew 문서 경고.)

## 2. 방안

### A. 업그레이드 파이프라인 복원력 (#104-1)

원칙: **무결성 앵커를 약화시키지 않음** — `SHA256SUMS`는 항상 공식 소스에서 다운로드하고(소용량 파일이라 열악한 네트워크에서도 높은 확률로 성공), 미러/가속 접두사는 대용량 zip 에셋에만 사용하며 미러에서 받은 파일도 반드시 공식 SUMS 검증을 통과해야만 디스크에 확정.

1. **Range 이어받기**(`stage.go` `download` 재작성):
   - `.part` 유지(성공 시에만 삭제); 재시도 시 `HEAD/GET Range: bytes=<size>-`; 206 → seek 후 이어쓰기, 200 → 0부터 덮어쓰기; 416(길이 이미 충족) → 즉시 검증 단계 진입. `asset.Size` 기준 경계 초과 보호.
2. **재시도 + 백오프**: 다운로드/검증에 attempt 루프 래핑(5회, 3초 시작 지수 백오프 상한 30초 + 지터; 429는 `Retry-After` 준수; 408/429 제외 4xx는 재시도 안 함); `fetchRelease`/`fetchSums`는 경량 3회.
3. **타임아웃 구조**: Transport에 `ResponseHeaderTimeout` 30초 추가; attempt마다 45초 유휴 읽기 watchdog 추가(30분 총 예산은 최후 안전망으로 유지) — 반죽은 연결을 빠르게 실패 처리하고 이어받기 재시도로 전환해 30분 동안 멈춰 있지 않도록 개선.
4. **미러 지원**: 신규 설정 `update_mirrors`(쉼표/줄바꿈 구분 접두사, 기본 비어 있음=순수 공식); 내장 후보 탐색 목록(`gh-proxy.com` / `ghproxy.net` / `ghproxy.homeboyc.cn`, HEAD 5초 탐색, 정상 미러 우선, 전부 실패 시 공식 폴백). zip 에셋 URL만 치환; `allowedHosts` 허용 규칙 = 「접두사 + 원본 화이트리스트 GitHub URL」 래핑 형태만 허용하며 비-GitHub 경로가 미러를 경유하는 것을 차단(SSRF 우회 방지).
5. **apply 수정**: 캐시가 실패 결과인 경우 502를 반환하기 전 1회 강제 갱신; apply 경로에도 GitHub 토큰 동일 주입.
6. **진행률 및 프론트엔드**: progress 이벤트에 `attempt`/`resumed_bytes` 필드 확장; SSE로 재시도 정보 전달, 프론트엔드 watchdog을 「진행 이벤트가 오면 중단으로 판정하지 않음」으로 변경, 진행 카드에 「N차 재시도 · X MB 이어받음」 표시.
7. **hostd 연동**: `UpgradeSelf`가 이어받기/재시도를 자동 상속(동일 다운로드 함수); reconcile 윈도우를 `5×30s` → `10×30s`로 확장.
8. **`install.sh`**: `ARTEX_MIRROR` 환경변수 추가(쉼표 구분 후보 순차 탐색) + 고정 임시 디렉터리 `/var/tmp/artex-strike-install`(실행 간 이어받기 지원, 스크립트 시작 시 7일 초과 구 디렉터리 정리); 나머지는 기존 기능 유지(`retry`/`-C -`/`SHA256`).
9. **테스트**: `download` 주입 지점(`releaseCache.fetch` 주입 패턴 준용) — Range 이어받기 왕복(중단→206 이어받기 완료→SHA 통과), 200 재작성 폴백, 416 단락 처리, 5xx/429 백오프 재시도, 4xx 미재시도, 미러 탐색 실패 시 공식 폴백, SUMS 공식 고정 단언, SSRF 래핑 규칙(비-화이트리스트 원본 URL 경유 거부).

### B. AI 환경 복구 (#104-2)

선정안: **경로 C** — hostenv 페이지 「AI 진단 복구」 원클릭 진입점 + 신규 Agent 도구 + 세션 패널(비교한 경로 A 순수 대화 연결은 온보딩 UX 부족; 경로 B planreview 재사용은 `ChatInTask`의 작업 그래프 의존성을 풀어야 해 변경 범위가 더 큼).

1. **신규 도메인 도구**(`agent/tools_hostenv.go`):
   - `hostenv_inventory`(읽기 전용): Inventory 누락/가용 요약 반환(`hosttools.Summary`+`Inventory` 재사용);
   - `hostenv_install`(쓰기): 입력 `tool_ids[]`(≤20), 서버 측 콜백이 `hostenvInstallBatch` 동일 체인으로 전달(hostd 화이트리스트/manual 거부/기설치 거부 모두 그대로 유지); 항목별 `job_id` 반환;
   - `hostenv_job`(읽기 전용): `job_id`로 진행률/종료 상태 조회.
   - `AllDomainTools`(`agent/tools_insert.go:855`)에 등록하되 신규 Agent `hostfix`에만 바인딩(`tools.agents` 시드 바인딩, 메인 대화 Agent는 사용 불가 — 승인 게이트 대신 범위 축소 적용).
2. **`hostfix` Agent**: 내장 시드(`planreview` Agent 시드 준용), 시스템 프롬프트 = 환경 진단 전문가: 먼저 누락 목록과 분류를 확인하고 의존 관계를 설명(예: `bloodhound-python`은 pip 계열 필요), 분할 설치 후 job 결과 확인, 실패 시 알기 쉽게 설명(프록시 불통→`proxy-check` 권장; manual 계열→수동 명령 제공). `hosttools.go:686/719`의 범용 프롬프트는 수정하지 않음(작업 Agent용 규율 유지), `hostfix` 고유 프롬프트로 기준을 재정의.
3. **세션 매체**: 일반 세션(작업 그래프 의존 없음) — 서버 신규 엔드포인트 `POST /api/hostenv/fix`: `agent_key=hostfix` 세션(`origin=hostenv`)을 멱등 생성하고 Inventory 누락 목록을 첫 사용자 메시지로 조합해 전송, 기존 `runTaskConversationTurn` 외의 일반 세션 실행 체인(`pgSendConversationMessage`) 재사용.
4. **프론트엔드**: hostenv 페이지 헤더에 「AI 진단 복구」 버튼(「일괄 설치」 옆) → 신규 Sheet(`plan-review-sheet` 준용: 상단 누락 요약 스냅샷 + 세션 스트림 + 입력창 + 2초 폴링). 버튼 클릭 자체가 명시적 인가이며 영구 스위치는 두지 않음; `hostenv_install`은 `hostfix`에만 바인딩(`tools.agents` 시드)되어 메인 대화 모델은 접근 불가.
5. **ask 승인 게이트 미적용**(설계 결정): 설치 자체에 이미 다층 안전장치가 있고(`hosttools.Lookup` 화이트리스트, `KindManual` 거부, 기설치 거부, 설치 후 재검사, apt/pip는 사용자가 설정한 미러 소스만 사용, hostd Unix socket 권한), 도구도 사용자가 원클릭으로 명시 실행하는 `hostfix` Agent 하나에만 바인딩되므로 ask 게이트를 두면 오히려 「자동 해결」 목표를 저해함. 잔여 리스크 = 모델이 사용자가 콕 집지 않은 패키지를 설치하는 수준(리소스 소모 수준, 파괴적이지 않음)이며, `hostfix` 프롬프트로 「목록 내 항목만 설치하고 이유를 설명할 것」을 제약.
6. **테스트**: 도구 등록면 단언(`hostfix` 단독 바인딩), Lookup 화이트리스트 거부, batch 전달 파라미터, `/api/hostenv/fix` 멱등 세션 재사용, hostd 측 기존 테스트 회귀 없음 확인.

## 3. 구현 단계 및 검증

1. **배치 A (`selfupdate`)**: `download` 재작성(이어받기+재시도+유휴 타임아웃) → 미러 계층 → apply/진행률/SSE → `install.sh` → 단위 테스트 주입 지점 전체 통과 + `NEXT_EXPORT` 프론트엔드 재빌드.
2. **배치 B (`hostfix`)**: `tools_hostenv.go` + 시드(Agent/도구 바인딩) → `/api/hostenv/fix` → 프론트엔드 버튼+Sheet → 회귀 테스트.
3. 각 배치별 독립 PR → CI → 병합 및 릴리스(동일 버전 v0.4.125 가능) → Kali 배포 후 열악한 네트워크 업그레이드 실측(7897 프록시 및 직결 각 1회 검증).

## 4. 리스크 및 경계

- 미러는 커뮤니티 공익 사이트: zip 가속에만 사용하고 항상 공식 SHA256 검증을 거치며, 탐색 실패 시 자동 폴백하고 단일 도메인을 하드코딩하지 않음; UI 문구에도 명시.
- 미구현 범위: 자체 배포 CDN 구축(비용); 업데이트 서버 서명 검증(`zip`+`SUMS`+스모크+`verifyStaged`로 충분).
- `hostfix`에는 shell/파일 도구를 부여하지 않으며 도구 표면이 hostenv 3종뿐이므로 모델이 이를 경유해 임의 명령을 실행할 수 없음.
