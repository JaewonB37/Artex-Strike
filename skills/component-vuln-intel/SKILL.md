---
name: component-vuln-intel
description: 컴포넌트 핑거프린트나 버전 번호를 확보해 알려진 CVE 존재 여부를 판단하거나, PoC를 찾거나, 공략할 가치가 있는지 결정할 때 호출 — 플랫폼 내장 취약점 인텔(search_vulns/get_vuln/get_poc/scan_with_nuclei)의 표준 사용법과 버전 범위 판정, 오탐 회피. 의도가 "알려진 취약점/CVE/버전 대조/PoC"와 관련될 때 사용.
tags:
  cwe: [CWE-1104, CWE-1395, CWE-1035]
  attack: [T1190, T1203]
  class: [vuln-intel, cve, fingerprint, exploit-selection]
---

# 컴포넌트 취약점 인텔(플랫폼 내장 기능을 쓰고, 기억에 의존해 CVE를 보고하지 않기)

## 왜 기억이 아니라 도구인가

모델이 기억하는 CVE 버전 범위는 틀리거나 오래된 경우가 많습니다. 플랫폼 인텔 저장소(NVD + CISA KEV + GHSA + PoC 집계)가
유일하게 신뢰할 수 있는 출처입니다. **먼저 `search_vulns`, 그다음에 공략 여부를 결정합니다**.

## 표준 절차

1. **핑거프린트를 정확히 확보**: 컴포넌트명 + 정확한 버전(`Server: nginx/1.18.0`, `X-Powered-By`,
   `/actuator/info`, favicon, 정적 리소스 hash, 오류 페이지의 버전 번호). 버전이 확실하지 않으면 먼저 확실히 할 방법을 찾습니다;
2. `search_vulns` 조회: CVE, CVSS, KEV(실제 악용됨), `version_in_range` 세 가지 상태를 반환;
3. `get_vuln`으로 상세 내용과 영향 범위 설명을 보고, `get_poc`로 공개 PoC / 익스플로잇 링크를 찾습니다;
4. 적중 후에는 **반드시 동작 검증**: `scan_with_nuclei` 또는 수동으로 구성한 요청으로 응답 특징을 확보해야 취약점입니다;
5. `report_finding`에 컴포넌트+버전, CVE 번호, 검증 방식, 실제 응답 증거를 명시합니다.

## 버전 범위 판정의 세 가지 함정

- **배포판 backport**: RedHat/Debian은 패치를 옛 버전 번호에 역이식하므로, 버전 일치 ≠ 취약점 존재입니다.
  증거에 반드시 "동작 검증"이 드러나야 하며, 버전 번호만 있으면 플랫폼의 기계 검증 게이트에서 반려됩니다;
- **버전 번호를 믿을 수 없음**: 많은 제품이 버전 번호를 바꾸거나 숨깁니다(버전 없는 `Server: nginx`, `X-Powered-By: PHP`).
  이때는 동작으로만 테스트할 수 있습니다(엔드포인트 존재 여부, 오류 특징);
- `version_in_range`가 "영향받을 수 있음"을 반환하면: fact에 "버전상 영향 가능, 동작 미검증"으로 표시하고,
  검증에 투입할지 결정합니다. 바로 취약점으로 보고하지 마세요.

## nuclei의 올바른 사용법

- 템플릿 커버리지를 먼저 확인: `nuclei -t <일치하는 템플릿/태그> -u <url> -severity high,critical -stats`;
- 플랫폼 도구 `scan_with_nuclei`는 명령을 조립하고 트래픽을 남깁니다. 직접 실행할 때는 결과를 파일로 저장한 뒤 `save_evidence`;
- 플랫폼에 출구 프록시가 설정돼 있으면 수동 `nuclei` 명령에는 항상 `-proxy "$EGRESS_PROXY"`를 붙입니다. `scan_with_nuclei`는 자동으로 붙이므로 중복해서 넣지 마세요.
- 템플릿 적중 ≠ 취약점: 요청/응답이 실제로 트리거됐는지 대조합니다(버전 banner만 맞춰 보는 템플릿도 있습니다);
- 고위험 템플릿(RCE 등)은 대상이 승인됐고 업무에 영향이 없는지 먼저 확인한 뒤 실행합니다.

## PoC 사용 규율

- 공개 PoC에는 콜백/파일 쓰기 동작이 자주 포함됩니다. 코드를 먼저 읽고 대상을 파괴하지 않는지 확인합니다(rm 없음/암호화 없음/대량 처리 없음);
- OOB가 필요하면 플랫폼 콜백 수신기(`listener_start` 또는 interactsh)로 증거를 남깁니다;
- 익스플로잇 실패도 fact로 기록해(어느 단계에서 실패했는지, 오류 특징) 다른 실행자가 다시 반복하지 않게 합니다.

## 고빈도 컴포넌트 우선표(이것부터 확인)

- Web 컨테이너/프레임워크: Tomcat, WebLogic, Spring(Boot), Struts2, ThinkPHP, RuoYi(RuoYi), JeecgBoot;
- 미들웨어/리버스 프록시: Nginx, Apache, IIS, Kong, Nacos, Consul;
- 운영 관리 면: Jenkins, GitLab, Zabbix, Grafana, Kibana, Druid, Actuator;
- 컴포넌트: Fastjson, Log4j2, Shiro, XXL-JOB, RabbitMQ, Redis, Elasticsearch, MinIO;
- 오피스/OA: 致远(Seeyon), 泛微(Weaver), 通达(Tongda), 蓝凌(Landray)(중국 내 SRC에서 고빈도).

## 보고 기준

- 제목에 "컴포넌트+버전+CVE+영향"을 분명히 쓰고, 증거에는 요청/응답 또는 nuclei 출력을 포함합니다;
- KEV 적중은 "실제 악용됨"을 특별히 표시합니다;
- 실제 영향을 확보하지 못한 버전 일치: medium + "버전 일치, 동작 미검증"으로 쓰고 재검증 단계를 제시합니다.
