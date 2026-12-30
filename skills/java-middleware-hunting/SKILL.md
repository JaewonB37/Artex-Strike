---
name: java-middleware-hunting
description: Java 미들웨어/프레임워크 전문(Shiro/Fastjson/Log4j/Spring/Nacos/WebLogic/Jenkins/Confluence). 핑거프린트가 Java 스택을 가리키거나, 컴포넌트 CVE 판단, 역직렬화/Actuator 면 탐색, 어느 체인을 먼저 공략할지 결정이 필요할 때 호출.
tags:
  cwe: [CWE-502, CWE-94, CWE-306]
  attack: [T1190, T1059]
  class: [java, middleware, deserialization, cve]
---

# Java 미들웨어 전문

## 핑거프린트 먼저, 다음은 버전, 그다음은 동작

1. **핑거프린트**: `Server`/`X-Powered-By`, 오류 페이지, Cookie(`rememberMe`), 정적 리소스 버전,
   favicon hash, Actuator/로그인 페이지 저작권 표기.
2. **컴포넌트와 버전**: Shiro, Fastjson, Log4j2, Spring Boot, Tomcat, WebLogic, Nacos,
   XXL-JOB, Jenkins, Confluence, GitLab.
3. **CVE 절차**: `search_vulns` → `get_vuln` → `get_poc` → 동작 검증;
   버전 범위, backport, KEV 판정은 `component-vuln-intel`을 따르며 이 페이지에서는 반복하지 않습니다.
4. **동작 검증**: 먼저 OOB(DNS/HTTP), 다음으로 무해한 반향(echo 표식). 버전 일치는 취약점이 아닙니다.

## 고빈도 면과 검증 순서

| 면 | 먼저 할 일 | 통과 기준 |
|---|---|---|
| Shiro | `rememberMe=deleteMe`로 응답 확인 | Cookie가 Shiro로 처리됨 + OOB/반향 |
| Fastjson | `@type` 탐지 + OOB | OOB 적중/버전 재현 가능 |
| Log4j2 | header/파라미터/UA에 JNDI 주입 | 자체 OOB가 요청을 수신 |
| Actuator | `/actuator/env`, `/actuator/heapdump` | 익명으로 실제 설정을 읽을 수 있음 |
| Nacos | `/nacos/v1/auth/users` 등 | 익명으로 사용자/설정 반환 |
| WebLogic | 콘솔 + T3 핸드셰이크 | 버전 + 동작 검증 |
| Jenkins | 스크립트 콘솔/CLI | 무해한 `println` 반향 |
| Confluence | `/rest/api/`, `/setup/` | 버전/플러그인 동작 검증 |

## 오탐

- WAF가 일괄 403/200 로그인 페이지를 반환 → 경로/인코딩을 바꿔 진짜 입구인지 먼저 확인;
- 버전 번호는 보이지만 벤더가 이미 backport함 → 반드시 동작 검증;
- heapdump/env 속 자격 증명은 출처와 사용 가능성(로그인/API 호출 가능 여부)을 기록해야 하며, 문자열만 붙여 넣은 것은 영향으로 보지 않습니다.

## 보고 기준

컴포넌트 + 버전 + CVE/설정 + 검증 방식(OOB/반향/이중 트래픽) + 영향 + 수정 버전/설정.
KEV 적중은 "실제 악용됨"으로 표시하고, 버전만 일치하는 것은 medium + "동작 미검증"으로 씁니다.
