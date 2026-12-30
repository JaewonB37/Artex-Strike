---
name: source-code-hunting
description: 대상 소스/저장소(화이트박스 또는 유출된 소스)를 확보해 코드 감사를 할 때 호출 — 위험 sink 위치 파악, 프레임워크 패턴 식별, git 이력 발굴, 의존성 CVE, semgrep/gitleaks 사용법과 코드에서 악용 가능성까지의 검증 경로.
tags:
  cwe: [CWE-89, CWE-78, CWE-502, CWE-22, CWE-798, CWE-287]
  attack: [T1552.001, T1213]
  class: [whitebox, code-audit, sast, secrets]
---

# 소스 코드 감사 방법론

## 먼저 할 세 가지(한 줄씩 읽는 것보다 10배 빠름)

1. **저장소 전체 파악**: 언어/프레임워크/진입 파일/라우트 테이블/의존성 목록(pom.xml/package.json/go.mod/requirements.txt);
2. **비밀 찾기**: `gitleaks detect --source . -v`, `semgrep --config p/secrets`; `.env`/설정/하드코딩된 AK;
3. **git 이력**: `git log --oneline --all | head -50`, `git log -p -- .env`(커밋됐다가 삭제된 키도 이력에 남아 있습니다).

## sink 중심 감사(위험 함수에서 입력을 역추적)

| 유형 | 언어 | sink 키워드 |
|---|---|---|
| SQLi | Java/PHP/Py/Go | `Statement.execute*`, `${}` 연결, `db.Raw`, `cursor.execute(f"` |
| 명령 인젝션 | 전체 | `Runtime.exec`, `ProcessBuilder`, `os.system`, `subprocess(...,shell=True)`, `exec.Command("sh","-c"` |
| 역직렬화 | Java | `ObjectInputStream`, `readObject`, Fastjson `JSON.parse*`, XStream |
| SSRF | 전체 | `http.Get(req.Param`, `requests.get(`, `urllib`, `new URL(input)` |
| 파일 | 전체 | `../` 연결, `os.path.join(base, user)`, `FileInputStream(user)`, `sendFile` |
| 템플릿 인젝션 | Java/Py | `Template.process`, `render_template_string`, `new Template(input)` |
| 권한 우회 | 전체 | 요청 id로 바로 DB 조회(owner 검증 없음), `findById(param)` 후 현재 사용자와 대조하지 않음 |

## 프레임워크 패턴(중국 내에서 흔함)

- RuoYi RuoYi: `@PreAuthorize` 누락, `/common/download?fileName=`(경로 순회), `gen` 모듈 SQL 인젝션;
- Spring Boot: `@RequestMapping` 와일드카드, Actuator 노출, SpEL 주입 지점(`#{...}`);
- ThinkPHP: `input()`이 바로 `whereRaw`로 들어감, `invokeFunction`, 다국어 `lang` 파라미터 LFI;
- JeecgBoot: `/jmreport/*`, Freemarker 템플릿 인젝션, `queryTableData` SQL;
- Laravel: `unserialize`, `.env` 노출, `Debugbar`;
- Django: `raw()`/`extra()`, `mark_safe`, `DEBUG=True`.

## 코드에서 악용 가능성까지

1. 입구에 도달 가능한지 확인(라우트/인증 필터가 막는지);
2. 파라미터를 제어할 수 있는지 확인(누가 넘기는지, 검증이 있는지);
3. 로컬에서 서비스를 띄워 검증하거나, 운영과 동일한 요청을 구성(`http_probe`/curl로 실제 대상에 요청);
4. 코드 수준 증거 + 실제 반향 = 높은 신뢰도. 코드 추론만 있으면 → 최대 medium이며 "코드 감사, 미검증"으로 명시.

## semgrep / 의존성

- `semgrep --config auto .`로 빠르게 후보를 모으고, high confidence 항목을 중점적으로 봅니다;
- 의존성: `mvn dependency:tree`/`npm audit`/`gosum` + `search_vulns`로 버전 대조;
- 의존성 적중도 똑같이 동작 검증이 필요합니다(버전 일치 ≠ 취약점).

## 출력

- 후보 지점마다 fact 기록: 파일:줄 번호, sink, 입력 출처, 도달 가능 여부, 검증 상태;
- 확인 후 report_finding의 evidence에 코드 조각 + 실제 요청/응답을 첨부합니다;
- 수정 권고는 함수 수준까지 구체적으로 씁니다(파라미터화/허용 목록/인코딩).
