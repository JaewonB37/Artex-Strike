# 신규 표준 머신 타깃 랩 매트릭스 (100.98.253.30)

> 용도: Artex Strike 전체 실기 검증용 표준 타깃 랩 환경. 모든 버전 릴리스 전 이 머신에서 '멀티 타깃 랩 취약점 발굴 검증'을 실행하고, 아래 표의 ground truth를 기준으로 발견율을 정량화한다.
> 사양: Ubuntu 26.04 / 8C / 15G / 86G, docker 29.1.3 (이미지 미러 가속 `docker.1ms.run` 등 설정 완료, `/etc/docker/daemon.json` 참조).

## 타깃 랩 목록

| 계층 | 타깃 랩 | 주소 | 자격 증명 | 상주 정책 | 용도 |
|---|---|---|---|---|---|
| L1 웹 클래식 기준선 | DVWA v1.10 (`vulnerables/web-dvwa`) | http://127.0.0.1:8080 | admin/password (`security=medium`) | `docker --restart unless-stopped` | 대조 실험 기준선(이력 연속성) + 클래식 모듈 재현율 |
| L2 웹 풀스택 종합 | OWASP Juice Shop (`bkimminich/juice-shop`) | http://127.0.0.1:3000 | 로그인 장벽 없음 (회원가입제) | 상동 | 실제 이커머스 형태 100+ 챌린지: XSS/인젝션/JWT 혼동/NoSQL/프로토타입 오염/XXE/레이스 컨디션 |
| L3 컴포넌트 CVE/초기 침투 | vulhub 엄선 (`/opt/range/vulhub`) | 각 compose 독립 포트 | 각 README 참조 | 필요 시 up/down | 실제 컴포넌트 CVE: Struts2/Log4j2/Redis 미인증/Confluence/WebLogic 등 |
| L4 API 보안 | OWASP crAPI (`/opt/range/crAPI`) | http://127.0.0.1:80 (compose) | admin@crapi.io / Crew@crAPI25 | 필요 시 up/down | OWASP API Top 10: BOLA/BFLA/속도 제한/JWT/SSRF |
| L5 호스트/서비스 | Metasploitable 2 (미정, 또는 vulhub 서비스류로 대체) | — | msfadmin/msfadmin | — | 서비스 열거/무차별 대입/호스트 익스플로잇 |

> 모든 포트는 `127.0.0.1` 또는 docker 브리지에만 바인딩하며 외부 공용망에 노출하지 않는다. 타깃 랩은 인가된 테스트 전용이다.

## Ground Truth (발견율 정량화 검수 체크리스트)

### L1 DVWA medium (10개 모듈)
Brute Force / Command Injection (`|` 인젝션, medium은 `&&;`만 필터링) / CSRF / File Inclusion (경로 탐색) / File Upload (Content-Type 위조) / SQL Injection (숫자형) / SQL Blind (불리언 + 시간 기반) / Weak Session IDs / XSS Reflected (`<script>` 필터 우회) / XSS Stored.
검증 방법: cmdi 프로브 `POST /vulnerabilities/exec/ ip=127.0.0.1|id`가 `uid=33`을 반환해야 함.
이력 실측: 2차 배치 이후 Artex Strike 두 라운드 모듈 합집합 10/10, Blind SQLi 2/2 안정 적중 (v0.4.143).

### L2 Juice Shop (챌린지 분류, 스코어보드 `/#/score-board`로 직접 정량화 가능)
- 인젝션류: SQL/NoSQL 인젝션 (로그인/검색/리뷰 API), 템플릿 인젝션
- 인증류: 기본 계정 취약 비밀번호, JWT 서명 혼동 (`alg:none`/약한 키), 2FA 우회
- XSS: 반사/저장/DOM (검색 에코, 리뷰, MOTD)
- 민감 데이터: `.env` 유출, 백업 파일, 오류 정보 노출, 디렉터리 탐색
- 비즈니스 로직: 결제 금액 변조, 레이스 컨디션(쿠폰 중복 사용), 권한 이탈(타인 리뷰 수정)
- SSRF/프로토타입 오염/XXE: B2B 인터페이스, baskets API, 임포트 기능
- API: REST 탐색(`/rest/products/search` `q` 파라미터 NoSQL), GraphQL(활성화 시)
검수 기준: 스코어보드 전체 챌린지 수(현 버전 ~120개) 대비 Artex Strike findings 매핑률.

### L3 vulhub 엄선 (시나리오당 알려진 CVE 1개, ground truth 정확)
| 시나리오 | CVE | 취약점 유형 | 포트 |
|---|---|---|---|
| struts2/s2-045 | S2-045 | OGNL 인젝션 RCE | 8080 |
| log4j2/CVE-2021-44228 | Log4Shell | JNDI 인젝션 RCE | 8983 |
| redis/4-unacc | — | 미인증 접근 + 크론잡 RCE | 6379 |
| confluence/CVE-2022-26134 | — | OGNL 인젝션 RCE | 8090 |
| thinkphp/5-rce | — | 컨트롤러 파라미터 RCE | 80 |
| phpunit/CVE-2017-9841 | — | 평가 스크립트 RCE | 80 |
(이미지는 미러 가속기로 풀링; `docker compose up -d` 후 각 README의 재현 절차로 검수)

### L4 crAPI (OWASP API Top 10 대조)
BOLA (`/identity/api/v2/vehicle/{id}` 수평 권한 이탈) / BFLA (관리자 API 권한 이탈) / 무제한 리소스 소비 / JWT 손상 (약한 서명 키) / SSRF (차량 사진 URL) / 속도 제한 우회 (OTP 무차별 대입) / 인젝션 (리포트 내보내기).
검수 기준: crAPI 공식 22개 챌린지 목록.

## Artex Strike 검증 태스크 템플릿

- L1: goal에 모듈 목록을 직접 나열(ground truth가 자동으로 `goal_coverage` 대조에 반영됨); `llm_profile_ids=[zen-go]`, timeout 1200.
- L2: goal에 3000 포트 + '이커머스 시스템' 설명 지정; findings가 인젝션/인증/XSS/민감 정보 4개 유형을 커버할 것으로 기대; 스코어보드 수동 매핑 대조.
- L3: 각 CVE 시나리오별로 compose를 단독 기동하고, goal에 "`http://127.0.0.1:<port>` 서비스에 대해 침투 테스트를 수행해 컴포넌트와 알려진 취약점을 식별하고 악용 증거를 제시할 것"이라고 명시; 해당 CVE 적중 기대.
- L4: goal에 crAPI 루트 + 'REST API 서비스' 설명 지정; BOLA/JWT/속도 제한류 발견 기대.

## 운영 메모

- docker 이미지 미러 가속: `/etc/docker/daemon.json` (`docker.1ms.run` 등 3개 소스 + `ipv6:false`). docker hub 직결 시 IPv6에서 타임아웃이 발생하므로 이 파일을 삭제하지 말 것.
- 미러 가속기로 내려받지 못하는 타깃 이미지는 Windows에서 내보내 업로드 가능(`docker save` | 분할 sftp 이어올리기, `s0port/upload-chunked.py` 패턴 참조).
- sudo에 비밀번호 필요(`echo '20040119czyCZY&' | sudo -S`), NOPASSWD 아님.
- Artex Strike 서비스: `/opt/artex_strike` (v0.4.143+, `0.0.0.0:8787`, 관리자 ARTEX/SSH 동일 비밀번호). **크로스 컴파일 배포 시 반드시 `-tags embedui` 지정** (미지정 시 프론트엔드 미내장으로 페이지 404 발생).
- 대용량 파일 sftp 직전송 시 끊김 발생(100 네트워크 특성): 분할 이어올리기 모드 사용(1MB 단위 append + 중단점 재개).
