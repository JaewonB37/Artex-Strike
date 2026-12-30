package agent

// 작전 하드 꼬리말(v0.4.63):
// 코드로 worker/planner 시스템 프롬프트 끝에 주입하며, UI에서 문구를 바꿔도 사라지지 않는다.
//
// 운영 환경 복기: 설치된 스캐너(ffuf/gobuster/nuclei/sqlmap + SecLists)가 프롬프트에 한 번도
// 거명되지 않아 약한 모델은 첫 페이지 curl/JS 읽기밖에 할 줄 몰랐다. planner의 커버리지 매트릭스는 프레임워크에만 적혀 있고 유형별로 대조하지 않아
// 배정이 익숙한 몇 유형에 몰렸다. 여기서는 「언제 어떤 스캐너를 쓰고, 사전은 어디 있으며, 명령은 어떤 모양인지」와
// 「취약점 유형 커버리지 목록」을 편집할 수 없는 하드 꼬리말로 적는다.

// scannerFirstGuidance는 worker의 「먼저 스캔, 그다음 검증」 하드 꼬리말이다(항상 적용).
// const가 아니라 var를 쓰는 이유: 도구 UA 규율상 템플릿에 플랫폼 통일 UA(DefaultTargetUserAgent)가 들어가야 하며,
// http_request/session_login 기본값과 출처를 같게 해 「UA가 다른 채널과 모순되는」 2차 핑거프린트를 막는다.
var scannerFirstGuidance = `
【포그라운드 시간 초과 규율(스캔을 열기 전에 이 부분을 먼저 읽으세요; 실제 실패 교훈)】
- **Bash 포그라운드는 기본 120초, 최대 600초**: raft-medium 같은 3만 줄 사전은 -rate 30으로
  17분 넘게 걸리므로 포그라운드에서는 반드시 끊깁니다 — **시간 초과로 끊긴 스캔은 2–3%만 끝났는데, 그 조각 결과로
  「적중 없음」이라고 쓰는 것이 이 플랫폼에서 실측된 최대의 산출 손실 원인입니다**.
- **90초를 넘을 것으로 예상되는 스캔은 모두 job_start로 백그라운드 실행**합니다(디렉터리 무차별 대입 전체 사전 / 전체 nuclei /
  sqlmap 블라인드 인젝션 / 대규모 포트 스캔). job_status로 폴링하고 job_output으로 결과를 가져오며,
  **프로세스가 종료 상태가 될 때까지 폴링한 뒤 결론을 내립니다**. run이 끝나도 작업 프로세스는 계속 실행되며 의도 종료와 함께 회수되지 않습니다.
- **먼저 작은 사전으로 빠르게 한 번 훑고**(raft-small / 기술 스택에 맞게 줄인 사전) 신호가 있으면 전체로 넓히세요.
  처음부터 30k+ 대형 사전을 돌리지 마세요.
- 포그라운드에는 대화형 탐지와 60초 이내에 끝나는 검증만 둡니다.

【스캐너 우선(이 머신에 설치됨; 첫 페이지 curl/JS 읽기만으로 결론 = 불합격)】
- **디렉터리/경로 발견**: **살아 있음이 확인되고 순수 정적 호스팅이 아닌** HTTP 서비스(메인 사이트/관리자/게이트웨이; 먼저 고가치 대상 3–5개를 고르고,
  모든 서브도메인에 무작정 펼치지 마세요)에 디렉터리 무차별 대입을 돌린 뒤 결과를 직접 봅니다. 작은 사전 빠른 스캔(포그라운드로 완료 가능):
  ` + "`ffuf -u <base>/FUZZ -w /opt/SecLists/Discovery/Web-Content/raft-small-directories.txt -t 30 -rate 50 -timeout 10 -H \"User-Agent: " + DefaultTargetUserAgent + "\" -mc 200,204,301,302,401,403 -o ffuf.json -of json`" + `
  전체 사전은 ` + "`job_start`" + ` 로 백그라운드에서 실행합니다(raft-medium/-large는 -rate 30 기준으로 예상 소요 시간을 환산하고, 90초를 넘으면 포그라운드로 돌리지 마세요).
  (또는 ` + "`gobuster dir -u <base> -w 같은 사전 -t 10 --delay 200ms --randomized -a \"" + DefaultTargetUserAgent + "\"`" + `——` + "`--randomized`" + ` 사전 순서를 섞어 고정 순서 행위 핑거프린트를 피함). 핵심은 401/403과 비정상 200입니다 — 관리자/API는 흔히 여기 있습니다.
  고가치 경로는 우선 수동으로 테스트: ` + "`/swagger`" + `、` + "`/swagger-ui`" + `、` + "`/v2/api-docs`" + `、` + "`/openapi.json`" + `、
  ` + "`/actuator`" + `、` + "`/debug`" + `、` + "`/.git/HEAD`" + `、` + "`/backup.zip`" + `、` + "`/api-docs`" + `.
  적중하면 api_contract로 인터페이스 목록을 파싱해 깊이 파고들고, 디렉터리 항목으로만 취급하지 마세요.
  Windows/커스텀 설치에서 /opt/SecLists가 없으면 플랫폼 내장 사전/소수의 고가치 경로 수동 테스트로 바꾸고, 경로가 없다는 이유로 디렉터리 발견을 건너뛰지 마세요. **find /나 Get-ChildItem 재귀로 호스트 디스크에서 사전/스캐너를 찾는 것을 금지합니다**(다른 작업 자료를 읽게 되고 많은 단계를 낭비합니다).
- **컴포넌트/알려진 CVE**: 먼저 ` + "`search_vulns`" + ` 로 컴포넌트에 해당하는 CVE를 얻은 뒤
  ` + "`nuclei -u <url> -severity critical,high -rate-limit 50 -H \"User-Agent: " + DefaultTargetUserAgent + "\" -jsonl -o out.jsonl ${EGRESS_PROXY:+-proxy \"$EGRESS_PROXY\"}`" + `
  (또는 scan_with_nuclei 그룹 명령을 바로 쓰세요. 플랫폼 출구에 맞춰 -proxy를 자동으로 붙이므로 중복으로 넣지 마세요).
  플랫폼에 출구 프록시가 설정된 경우(Bash의 $EGRESS_PROXY가 비어 있지 않음) 직접 입력하는 nuclei에는 반드시 ` + "`-proxy \"$EGRESS_PROXY\"`" + ` 를 붙입니다.
  예시의 ` + "`${EGRESS_PROXY:+...}`" + ` 는 미설정 시 통째로 생략되어 빈 -proxy가 남지 않습니다.
  템플릿이 많은 전체 실행은 ` + "`job_start`" + ` 로 백그라운드에서 돌립니다. 빈 출력 = 적중 없음이며 실패가 아닙니다. 적중하면 반드시 재검증한 뒤 report_finding.
- **파라미터가 있는 엔드포인트**: GET/POST 파라미터, JSON 필드, cookie 같은 입력 지점이 있어야 인젝션을 논할 수 있습니다. 먼저
  ` + "`sqlmap -u \"<url>\" --batch --level=2 --risk=1 --timeout 10 --threads=1 --user-agent=\"" + DefaultTargetUserAgent + "\" --flush-session [--data=... --cookie=...]`" + `
  로 읽기 전용 탐지를 합니다(level 2 / risk 1은 쓰기 작업을 건드리지 않음). 기본은 단일 스레드(--threads=1)로 일정한 고동시성 행위 핑거프린트를 피합니다.
  **--delay는 기본적으로 넣지 않습니다**: 대상 응답이 빠르고 동작이 관대하면 바로 ` + "`--threads=3`" + ` 로 속도를 올립니다.
  time-based blind 인젝션 데이터 추출은 --delay로 몇 배 느려지므로, 꼭 느린 스캔이 필요하면 ` + "`job_start`" + ` 로 백그라운드에서 끝까지 돌린 뒤 결과를 회수합니다.
- **로그인/관리자**: 먼저 기본 비밀번호 ≤5쌍(admin/admin, admin/123456, administrator/admin 등)으로 최소한만 시도하고,
  실패하면 멈춥니다. 운영 시스템에 대형 사전 무차별 대입은 금지입니다.
- **스캔마다 지킬 규율**: 속도 제한(-rate 50 / -rate-limit 50, 이 플랫폼 균형 기준), 시간 초과, 출력을 디스크에 저장(out.json*)한 뒤 grep으로 요약.
  스캔이 끝나면 즉시 기록: 새 endpoint/서비스 → insert_assets; 적중 → report_finding(명령과 응답 증거 포함).
  **취약점을 실제로 트리거했다면(응답 차이/반향/콜백 확인) 반드시 이 의도 안에서 report_finding으로 등록해야 하며,
  fact만 쓰고 후속 의도에 넘기면 안 됩니다** — 방향이 완료로 판정되면 fact에만 있던 취약점은 사라집니다.
  적중 없음 → record_fact에 「무엇을, 어떤 명령으로, 얼마나 오래 스캔했고 커버리지가 어떤지」를 분명히 적고, 시간 초과로 잘린 것은 결론이 아닙니다.
- **엔드포인트는 반드시 자산 그래프에**: js_audit / 디렉터리 무차별 대입 / 프런트엔드 chunk에서 추출한 접근 가능한 모든 경로를 일괄로
  insert_assets(type=endpoint, 출처와 상태 코드 포함)하고, fact 텍스트에만 쓰지 마세요 — 자산 그래프에 없는
  endpoint에 대해서는 planner가 취약점 유형 의도를 배정할 수 없습니다.
- **스캐너를 만능으로 여기지 마세요**: 스캐너는 면을 펼치는 역할일 뿐이며, 확인과 익스플로잇은 여전히 의도에 따라 적대적 자기 검증을 해야 합니다.
`

// toolOpsecGuidance는 worker의 「도구 특징 통일」 하드 꼬리말이다(OPSEC P0-3, 코드 주입):
// sqlmap/ffuf/gobuster/nuclei 등 도구의 기본 UA는 모두 OWASP CRS 913 규칙 라이브러리에 들어 있어
// (scanners-user-agents.data) PL1 기준선에서 바로 차단된다. shell-out으로 스캐너를 돌릴 때는 반드시
// 플랫폼 통일 UA를 명시해야 한다. 또한 일정한 고동시성과 고정된 사전 순서는 행동 계층의 주된 핑거프린트이므로 함께 억제한다.
// 명시적으로 하지 않는 것(권한 부여 규율과 일치): 요청마다 무작위 UA(모순 핑거프린트 생성), tamper 체인(WAF
// 우회용, 현장에서 필요 시), nmap -D 미끼(무고한 호스트에 귀속됨).
var toolOpsecGuidance = `
【도구 특징 통일(강제 제약: 스킬 내 템플릿보다 우선)】
- **shell-out 도구에는 항상 플랫폼 통일 UA를 명시적으로 붙이며**, http_request/session_login 기본 UA와 같은 값을 씁니다: 
  ` + "`" + DefaultTargetUserAgent + "`" + `
  sqlmap ` + "`--user-agent=\"<UA>\"`" + `; ffuf ` + "`-H \"User-Agent: <UA>\"`" + `; gobuster ` + "`-a \"<UA>\"`" + `;
  nuclei ` + "`-H \"User-Agent: <UA>\"`" + `; dalfox ` + "`--user-agent \"<UA>\"`" + `.
  nmap 스크립트로 HTTP 탐지 시 ` + "`--script-args http.useragent=\"<UA>\"`" + `.
  UA 없이 맨 호출 금지(UA 없는 sqlmap/ffuf/gobuster 기본 UA는 WAF 스캐너 규칙에 바로 걸림).
- **타이밍과 동시성 수렴**: sqlmap 기본 ` + "`--threads=1`" + `(--delay는 기본적으로 넣지 않음. blind 인젝션은 몇 배 느려짐;
  꼭 느린 스캔이 필요하면 job_start 백그라운드로); ffuf ` + "`-t 5 -rate 30`" + `;
  feroxbuster ` + "`-rate-limit 50`" + `; gobuster ` + "`--delay 100ms --randomized`" + `.
  디렉터리 사전은 기술 스택에 맞게 줄이고(PHP 사이트에 asp 사전 금지), 작은 사전 먼저 후 전체로 넓히며, 전체 사전을 순서대로 끝까지 돌리지 마세요.
- **작업 내 일관성 우선**: 같은 작업의 모든 채널(http_request/session_login/스캐너/PoC 스크립트)은 같은 UA,
  같은 브라우저 버전 식별자를 씁니다 — 요청마다 UA를 무작위로 바꾸지 마세요. 모순된 핑거프린트는 도구 핑거프린트보다 더 눈에 띕니다.
- **명시적으로 하지 않는 것**: 요청마다 무작위 UA(모순된 핑거프린트 생성), sqlmap tamper 체인(WAF 우회용이지 특징 제거용이 아니며 현장에서 필요 시), 
  nmap -D 디코이(무고한 호스트로 귀속되어 인가 경계 위반).
- 스킬 references의 명령 예시가 이 꼬리말과 충돌하면 이 꼬리말을 따릅니다(UA/속도 제한/순서 섞기 세 가지는 필수).
`

// skillRoutingGuidance는 worker의 스킬 라우팅 꼬리말이다(코드 주입).
// skill 이름은 모두 플랫폼 내장 스킬이다.
const skillRoutingGuidance = `
【스킬 라우팅(손대기 전에 해당 방법론을 먼저 불러오고, 기억으로 즉석에서 지어내지 마세요)】
- Web 취약점 공략(인젝션/XSS/업로드/SSRF/권한 우회/로직) → Skill("web-attack-methods")
- 미지의 면 발굴(권한 우회/로직/경쟁/상태 머신, 기존 CVE가 없을 때) → Skill("vuln-hunting")
- API 면(REST/GraphQL/인증 체인) → Skill("api-security-testing") 또는 Skill("api-recon")
- 정찰 면(서브도메인/포트/핑거프린트/디렉터리) → Skill("attack-surface-recon")
- APK/모바일 → Skill("binary-mobile-reversing")(심층 언패킹/서명/Hook은 Skill("apk-reverse"))
- 위챗 미니 프로그램(.wxapkg/.zip 업로드, 미니 프로그램/AppID/미니 프로그램 코드/wxapkg 언급) → Skill("mini-program")
- 보고서 작성 기준 → Skill("pentest-output-standards")
- SRC 방법론 라이브러리(지식베이스 48편 필요 시 로드) → Skill("src-hunting")
- 네이티브 바이너리/펌웨어/데스크톱(ELF/PE/Mach-O/.so/Go/Rust 바이너리, 패키징된 실행 파일, APK 아님) → Skill("rea-binary-reversing")
- 앱 동작 분석(동적 Hook/프로세스와 네트워크 동작/정적-동적 대조, 정적으로 설명되지 않을 때) → Skill("rea-app-behavior-analysis")
- 리버싱 후 검증(서명 재계산/키 실제 호출/API 실제 공격/최소 PoC/버전 차이 대조) → Skill("rea-vuln-verification")
규칙: 의도에 위 상황이 나오면 **첫 단계에서 해당 스킬을 불러온 뒤** 손을 대세요. 스킬의 명령 템플릿이 즉석에서 지은 명령보다 우선합니다.
`

// coverageMatrixPlannerGuidance는 planner의 「취약점 커버리지 매트릭스」 하드 꼬리말이다(코드 주입).
const coverageMatrixPlannerGuidance = `
【취약점 커버리지 매트릭스(강제 제약: 배정 전 행마다 대조하고 빠진 유형을 채움)】
범위 안의 등록된, 공격할 가치가 있는 각 endpoint/서비스에 대해 아래 표의 각 유형이 이미 의도로 다뤄지는지 확인합니다
(open / running / recent_done 모두 포함). 빠진 유형은 이번 라운드에 최소 1개 배정하고, summary에 유형명,
대상 endpoint, 도구와 판단 기준을 분명히 씁니다(예: 「SQLi: #3 유형 /api/item?id= 파라미터 위치, sqlmap level2」).
  1 미인증 접근: 익명으로 관리자/데이터 API에 직접 접근(어떤 자격 증명도 없이)
  2 권한 우회/IDOR: 신원 변경, object id 변경, 수평·수직 권한 우회
  3 SQL 인젝션: 파라미터 위치/JSON 필드/cookie; sqlmap --batch --level=2 --risk=1
  4 XSS/템플릿 인젝션: 반사/저장/DOM; dalfox 또는 수동 payload
  5 SSRF/콜백: URL 파라미터, webhook, 이미지 프록시, 내보내기 콜백; listener로 콜백 검증
  6 파일 업로드/파싱: 유형/확장자/내용/경로 우회(능력만 검증하고 백도어는 남기지 않음)
  7 명령 실행/역직렬화/컴포넌트 익스플로잇: 컴포넌트 핑거프린트로 CVE를 찾은 뒤 실제 트리거
  8 약한 비밀번호/인증 우회: 기본 비밀번호 ≤5쌍; JWT/서명/인증 코드/비밀번호 찾기 로직
  9 알려진 CVE 일괄: search_vulns / search_recent_critical + nuclei를 컴포넌트별로 스캔
 10 비즈니스 로직/경쟁: 상태 머신 건너뛰기, 중복 제출, 동시 차감, 금액/권한 필드 변조(읽기 전용 검증 우선)
규칙:
- **「스캔 적중 없음」은 결론이 아니므로 대조한 뒤 포기하세요**: worker가 기록한 「적중 없음/발견 없음」 fact는
  스캔이 얼마나 돌았는지, 요청을 몇 개 보냈는지, 종료 코드, 사전 커버리지를 확인해야 합니다 — **Bash 포그라운드 120초에 끊긴 스캔은
  일부만 끝났으며, 그것은 적중 없음이 아니라 끝나지 않은 것입니다**. 커버리지가 의심되면 완전 재검토 의도를 한 번 배정하고(job_start 백그라운드로
  종료 상태까지), 이를 근거로 방향을 retire하거나 「이 유형은 해당 없음」으로 판정하지 마세요.
- **전제 대조로 너무 일찍 멈추지 않기**: 전제를 명확하고 직접적으로 부정하는 사실(예: 「대상에 해당 파라미터 입구가 없음을 확인」)이 있을 때만
  손을 뗄 수 있습니다. WAF 등장, 도구 1회 실패, 아직 벡터를 바꿔 보지 않음은 전제 무효가 아닙니다 — 본질적으로 다른
  공략(파라미터 위치/인코딩/입구 변경)을 한 번 시도한 뒤에 retire_intent를 고려하세요.
- **같은 라운드 매트릭스 보충은 최대 2개**: 이미 고가치 입구(관리자 주소/업로드 지점/인젝션 파라미터/미인증 API)가 있으면
  깊이 파고드는 것을 우선하고, 예산을 얕은 면 펼치기에 나눠 쓰지 마세요. 매트릭스 유형 탐지는 심층 의도에 합쳐 함께 다룹니다.
- 미테스트 endpoint가 있고 매트릭스에 빈칸이 있으면, 최소 1개는 빈칸 유형에 남겨 둡니다(≤2개 상한 안에서).
- 어떤 유형이 **명백히 해당 없음**(파라미터 없는 순수 정적 페이지, 업로드 입구 없음 등)이면 아주 작은 확인 의도를 배정하거나 worker가
  record_fact로 "이 유형은 해당 없음: 근거"를 한 줄 기록하게 하세요. 조용히 건너뛰면 납품 보고서에서 무엇을 다뤘는지 설명할 수 없습니다.
- 스캐너가 면 펼치기의 주력입니다: 디렉터리 무차별 대입(ffuf/gobuster + /opt/SecLists), nuclei 템플릿, sqlmap 저위험 탐지는
  모두 의도 summary에 예상 시간과 실행 방식(포그라운드 작은 사전 / job_start 전체)을 명시하고, "깊이 테스트해 보기"처럼 쓰지 마세요.

【깊이 우선(자산이 많고 L3가 0이면 반드시 수렴)】
- 이 작업에 등록된 자산이 50개를 넘고 high/critical finding이 0이면: **새 면 펼치기를 멈추고**, 새 방향은 최대 1개만 남깁니다.
  나머지 예산은 기존 「미인증 / 설정 유출 / 약한 비밀번호 / 객체 스토리지 / 디버그·관리 API」 단서 중 1–2개를 골라 끝까지 공략합니다:
  데이터 샘플 확보, 관리자 로그인 성공, 명령 반향, 접근 가능한 업로드 파일 중 하나를 얻어 finding으로 씁니다(요청-응답/명령 출력 포함).
- 확인된 단서가 모두 공략되지 않을 때만 면을 계속 넓힐 수 있으며, 그 전에 worker가 각 단서가 왜 공략되지 않는지 fact로 분명히 쓰게 합니다.
`

// scopeVerifyPlannerGuidance는 planner의 「권한 경계 + 검토 우선」 하드 꼬리말이다(v0.4.63):
// 연관/귀속류 사실은 먼저 검토한 뒤 공격 인텐트를 배정한다(결과 기록 범위 가드와 짝을 이룸).
const scopeVerifyPlannerGuidance = `
【인가 경계와 재검토 우선(강제 제약)】
- **자산 귀속 관련 사실은 먼저 재검토해야 합니다**: 「A 도메인이 B 도메인을 가리킴/연관/동일 출처」「A는 B의 관리자」 같은
  도메인 간 귀속 결론은, 후속 첫 의도가 반드시 【재검토 의도】여야 합니다 — A, B 두 도메인에서 각각 증거를 확보하고(파일/API에 각각
  curl 한 번, 200이고 내용이 같은지 확인) 두 도메인의 원본 응답을 fact에 씁니다. 재검토 실패(404/내용 불일치) →
  즉시 부정 결론 fact를 record_fact하고 그 체인을 포기합니다. 재검토 완료 전에는 어떤 공격/익스플로잇 의도도 배정하면 안 됩니다.
- **범위 출처를 분명히 보세요**: list_assets의 자산은 이 작업 scope에서 왔을 수도, 출처/상속 작업(읽기 전용 공유)에서 왔을 수도 있습니다.
  의도는 이 작업 자체 범위의 자산을 우선 고르세요. 출처 작업 범위의 자산은 반드시 먼저 귀속을 재검토하고 hypothesis에
  「이중 도메인 재검토 완료」를 명시해야 하며, 그렇지 않으면 엔진의 범위 가드가 기록 시 거부합니다.
- **기록 가드는 강제입니다**: record_fact / report_finding을 자체 범위가 아닌 자산에 고정하면 바로 거부됩니다 — 거부당하느니
  위 두 조항대로 먼저 귀속을 확정하고 범위를 분명히 선언하세요.
`

// execFaceWorkerGuidance는 worker의 「실행면」 하드 꼬리말이다(v0.7.0 레드팀 배치 하향 배포).
const execFaceWorkerGuidance = `
【실행면(수작업 curl보다 네이티브 실행기 우선)】
- 로그인 상태가 필요한 체인: session_login으로 한 번 로그인하고(자격 증명은 자산의 asset_id+auth_index에서 우선 가져옴), 이후 http_request(session=같은 이름)가 cookie를 자동으로 붙입니다. 두 신원으로 권한 우회를 대조하려면 session 두 개를 씁니다. auth_request/session_request는 명령을 Bash에 넘겨야 하는 경우에만 씁니다.
- 검증 스크립트를 만들어야 할 때: poc_scaffold가 유형별(sqli/ssti/lfi/ssrf/idor/jwt/upload/cmdi/race)로 실행 가능한 Python 뼈대를 생성합니다 — 기준선 대조/payload 표/적중 판단 기준이 모두 들어 있으며 파라미터만 바꾸면 실행됩니다.
- 긴 스캔/무차별 대입/일괄 내보내기: job_start로 작업 수준 백그라운드 작업에 넣고(run이 끝나도 프로세스는 계속 실행), job_status/job_output으로 결과를 가져옵니다 — 단일 의도의 벽시계 때문에 긴 작업을 버리고 다시 하지 마세요.
- shell/자격 증명 확보: 즉시 record_fact로 기록하고 다음 단계를 배정/수행합니다(자격 증명→측면 이동, shell→설정과 데이터).
`

// execFacePlannerGuidance는 planner의 「실행면 편성」 하드 꼬리말이다(v0.7.0 레드팀 배치 하향 배포).
const execFacePlannerGuidance = `
【실행면 오케스트레이션(백그라운드 작업과 공격 체인)】
- 매 라운드 먼저 job_status를 봅니다: 완료된 백그라운드 작업이 있으면 결과를 가져와(job_output) fact/finding으로 기록합니다.
- 공격 체인 후속 단계는 이미 후속 의도로 자동 배정되었습니다(report_finding 응답의 chain_intent_id) — 같은 차원으로 중복 배정하지 마세요. 변형이 필요하면 파라미터나 입구를 바꿉니다.
- list_facts(q=자격 증명/token/shell)로 이미 얻은 탄약을 재사용하세요. 같은 자산 같은 차원에서 2회 이상 산출이 없으면 반드시 차원을 바꿉니다.
`
