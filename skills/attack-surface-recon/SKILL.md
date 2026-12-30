---
name: attack-surface-recon
description: 작업 시작 시 또는 새 자산 영역에 들어가 외부 공격면을 정찰할 때 호출 — ICP 등록/인증서/whois/ASN 귀속 확인, 서브도메인과 포트 열거, 핑거프린트와 민감 파일 발견, 자산 등록과 커버리지 계획. 의도가 "정찰/자산 발견/서브도메인/핑거프린트/포트 스캔"과 관련될 때 사용.
tags:
  cwe: [CWE-200]
  attack: [T1595, T1590, T1592, T1596]
  class: [recon, asset-discovery, fingerprint, attack-surface]
---

# 공격면 정찰 방법론

## 목표 산출물(정찰할 때마다 제출)

1. 귀속이 명확한 새 자산(도메인/IP/서비스/엔드포인트) — ICP 등록/인증서/whois/ASN 증거 체인으로 확인한 뒤 `insert_assets`;
2. 자산별 핑거프린트(상태 코드/제목/Server/기술 스택/CDN/WAF);
3. 미테스트 자산 목록(`list_untested_assets`의 입력);
4. 커버리지 범위와 결론을 설명하는 fact 하나(중복 스캔 방지를 위해 실패 항목 포함).

## 1. 귀속 확인(귀속을 먼저 증명하고 테스트는 그다음)

- ICP 등록: 중국 공업정보화부(MIIT) 등록 조회로 운영 주체 확인;
- 인증서 투명성: `crt.sh` / `certspotter`로 인증서 SAN 조회(서브도메인의 가장 안정적인 출처 중 하나);
- whois / ASN: `whois <ip>`, `whois -h whois.radb.net <ip>`로 IP 귀속과 네트워크 대역 확인;
- 역방향 DNS, favicon hash(`mmh3`/`whatweb`), 페이지 저작권 표기/ICP 등록 번호;
- **같은 IP라는 사실만으로는 귀속 근거가 되지 않습니다**: 같은 IP의 제3자 서비스는 범위에 넣지 않습니다(fact에 "같은 IP이나 본 주체 아님"으로 표시).

## 2. 서브도메인과 도메인 면

- 수동(passive): crt.sh, `subfinder -d domain -all`, `amass enum -passive -d domain`;
- 능동(active): `dnsx`/`naabu`로 생존 확인, `ffuf -w <사전> -u https://FUZZ.domain`으로 가상 호스트 열거;
- 와일드카드 DNS 판정: 무작위 서브도메인이 해석되는지 확인(오탐 방지);
- 와일드카드 인증서가 실제 서브도메인을 가릴 수 있으니 SAN 목록의 **다른 도메인**에 주목합니다(대개 옛 도메인/별칭 도메인).

## 3. 포트와 서비스

- 전체 포트 고속 스캔: `nmap -p- --min-rate 2000 -T4 <ip>`; 서비스 식별 `nmap -sV -sC -p<ports> <ip>`;
- masscan으로 큰 대역 좁히기: 승인된 대역을 먼저 확인하고 `masscan -p80,443,8080,8443 <cidr> --rate 1000`;
- 비표준 포트 중점: `8080/8443/8888/7001(WebLogic)/9200(ES)/6379(Redis)/27017(Mongo)/2375(Docker)/9090`;
- 서비스 직접 연결 증거: Redis 미인증 `redis-cli -h ip info`, ES `curl ip:9200/_cat/indices`.

## 4. HTTP 핑거프린트(일괄, 증거 보존)

- 플랫폼 도구: `http_probe` 한 번으로 여러 URL의 생존을 확인하며, 한 줄에 하나씩 JSON 반환(status/bytes/ms/title/server/ct/redirect);
- 보충: `whatweb -a3 <url>`, `httpx -title -tech-detect -status-code -web-server`;
- 주목할 것: 프레임워크(Spring/Vue/React/ThinkPHP/RuoYi), 미들웨어(Tomcat/Nginx/IIS),
  WAF/CDN(응답 헤더/차단 페이지 특징), 디버그 엔드포인트(`/actuator`, `/druid`, `/swagger-ui`);
- favicon hash와 Shodan/shodan 역조회를 동일 출처 핑거프린트로 쓸 수 있습니다(필요할 때 해당 도구/API 사용).

## 5. 민감 파일과 정보 유출

- 일반: `/robots.txt`, `/sitemap.xml`, `/.git/config`, `/.svn/entries`, `/.env`,
  `/backup.zip`, `/www.zip`, `/db.sql`, `/.DS_Store`, `/phpinfo.php`;
- Swagger/OpenAPI: `/swagger-ui.html`, `/v2/api-docs`, `/openapi.json`(확보하면 곧 API 전체 지도);
- Spring: `/actuator`, `/actuator/env`, `/actuator/heapdump`(키가 포함되며 고위험 증거에 해당);
- 프런트엔드 번들: `.js` 속 API 접두사, AK/SK, 테스트 환경 도메인, sourcemap(`.map`으로 소스를 바로 복원 가능).

## 6. 커버리지와 등록

- 새 자산 등록: `insert_assets`(유형/이름/귀속 회사). 범위 밖은 기록만 하고 테스트하지 않습니다;
- `list_untested_assets`로 빠뜨린 자산을 찾고, "같은 접두사끼리 묶기 + 정적 자산은 뒤로" 원칙으로 다음 묶음을 고릅니다;
- 커버리지는 `graph_overview`의 coverage로 확인합니다. 100%를 채우려고 이미 테스트한 자산을 다시 스캔하지 마세요;
- 작업 제약(`set_constraints`에 등록된 것)은 어떤 스캔 계획보다 우선합니다. 허용된 포트/대역만 스캔합니다.

## 규율

- 수동 먼저, 능동은 나중. 가벼운 것 먼저, 무거운 것은 나중(처음부터 전체 포트+대형 사전으로 차단당하지 않도록);
- 탐지 실패도 모두 fact로 기록해("서브도메인 X 해석 안 됨", "포트 Y 필터링됨") 중복을 줄입니다;
- 제3자 자산/클라우드 호스팅 경계를 식별하면 즉시 멈추고 기록합니다.
