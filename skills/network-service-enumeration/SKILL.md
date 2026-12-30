---
name: network-service-enumeration
description: 포트/내부망 호스트가 나타난 뒤 서비스별로 열거할 때 호출 — FTP/SSH/SMB/LDAP/Kerberos/MSSQL/MySQL/Redis/Mongo/ES/Docker/K8s/RDP/WinRM의 핑거프린트, 익명/기본 자격 증명과 읽기 가능 면의 판단 기준.
tags:
  cwe: [CWE-306, CWE-521, CWE-284, CWE-1392]
  attack: [T1046, T1078, T1110, T1021]
  class: [network, service-enumeration, smb, ldap, database, lateral]
---

# 네트워크 서비스 열거

포트/내부망 호스트를 확보한 뒤, 서비스별로 "무엇을 읽을 수 있는지, 어떤 신원을 쓸 수 있는지, 다음에 어디로 갈 수 있는지"를 확인합니다.

## 0. 서비스 면을 먼저 그리기

```bash
nmap -sV -sC -Pn -p- --min-rate 2000 <host> -oN nmap_full.txt
nmap -sV -Pn -p 21,22,25,53,80,88,139,389,443,445,636,1433,1521,2375,2379,3306,3389,5432,5900,5985,6379,8080,8443,9200,10250,27017 <host>
nmap -sU -Pn --top-ports 50 <host>
```

먼저 볼 것: banner/버전, 익명 접근, 기본 자격 증명, 인증 없는 관리 면, 읽을 수 있는 공유/DB, 실행 가능한 API.
항목마다 fact로 기록: host:port / 서비스 / 버전 / 인증 방식 / 읽은 객체 / 명령 출력.

## 1. 서비스 매트릭스

| 서비스 | 포트 | 먼저 시도 | 면이 열렸다는 판단 기준 |
|---|---|---|---|
| FTP | 21 | `ftp <host>` → anonymous | 익명 디렉터리 나열/다운로드; banner 버전 |
| SSH | 22 | `ssh -v`로 auth methods 확인; `nxc ssh` | 비밀번호/키 로그인 가능; 버전은 단서일 뿐 |
| SMTP | 25/465/587 | `VRFY`/`EXPN`/`RCPT TO` | 사용자 열거; 오픈 릴레이 |
| DNS | 53 | `dig AXFR @host`, `dnsrecon` | 존 전송 성공; 재귀/캐시 포이즈닝 면 |
| SMB | 139/445 | `nxc smb --shares --users` | 널 세션/guest로 공유 나열; 읽기/쓰기 가능한 공유 |
| LDAP | 389/636 | `ldapsearch -x -H ldap://host -s base` | 익명/빈 자격 증명으로 namingContexts, 사용자 읽기 |
| Kerberos | 88 | `nxc kerberos`, `GetNPUsers` | 도메인 사용자/사전 인증 없는 계정 열거 가능 |
| MSSQL | 1433 | `nxc mssql -u sa -p ''` | sa/약한 비밀번호 로그인; `xp_cmdshell` 사용 가능 |
| MySQL | 3306 | `mysql -h host -u root` | root 빈/약한 비밀번호; `FILE`/`sys_exec` 면 |
| PostgreSQL | 5432 | `psql -h host -U postgres` | 약한 비밀번호/trust; `COPY PROGRAM` 면 |
| Redis | 6379 | `redis-cli -h host INFO` | 인증 없이 읽기/쓰기; `CONFIG GET dir` |
| MongoDB | 27017 | `mongosh mongodb://host` | 인증 없이 DB/컬렉션 나열 |
| Elasticsearch | 9200 | `curl host:9200/_cat/indices` | 인증 없이 인덱스/문서 읽기 |
| Docker API | 2375/2376 | `curl host:2375/version` | 컨테이너/이미지 나열/exec |
| K8s API | 6443 | `/version`, `/api/v1/namespaces` | 익명/SA token으로 자원 나열 가능 |
| Kubelet | 10250 | `/pods`, `/metrics` | 익명으로 pod 나열 |
| etcd | 2379 | `/v2/keys`, `etcdctl` | 인증 없이 keys 읽기 |
| IPMI | 623/UDP | `ipmitool -I lanplus -H host -U ADMIN -P ADMIN chassis status` | 기본 자격 증명; SOL/전원 제어 |
| SNMP | 161/UDP | `snmpwalk -v2c -c public host` | public/private로 시스템/프로세스/인터페이스 읽기 |
| RDP | 3389 | `nxc rdp`, `xfreerdp` | 약한 비밀번호 로그인; NLA 정보 |
| WinRM | 5985/5986 | `nxc winrm -u user -p pass -x whoami` | 비밀번호/hash로 명령 실행 가능 |

서비스별 명령과 반환 예시는 `references/services.md`를 참조하세요.

## 2. 인증 검증 순서

1. **익명/빈 자격 증명**: FTP anonymous, SMB null/guest, LDAP anonymous, Redis 무인증, ES 무인증, Docker API.
2. **기본 자격 증명**: 제품 기본 비밀번호(`admin/admin`, `root/root`, `sa/''`, `postgres/postgres`, `redis` 비밀번호 없음).
   banner/버전에 해당하는 기본 계정을 먼저 보고, 대형 사전은 돌리지 않습니다.
3. **기존 자격 증명 재사용**: 자산/설정/트래픽/다른 서비스에서 얻은 사용자명과 비밀번호를 `host:port`별로 하나씩 시도합니다.
   같은 비밀번호가 SMB/LDAP/WinRM/MSSQL 사이에서 통하는 경우가 많습니다.
4. **비밀번호 정책**: 잠금 정책을 먼저 읽고 시도 횟수를 정합니다. 방법은 `references/auth-lockout.md`를 참조하세요.
5. **해시/티켓**: SMB/WinRM은 PtH, Kerberos는 TGS/TGT, DB는 hash 인증(MSSQL 등)을 사용합니다.

## 3. 서비스에서 다음 단계로

| 읽은 객체 | 다음 단계 |
|---|---|
| 공유 디렉터리 | 설정/백업/스크립트/자격 증명 찾기; `smbclient`로 재귀 나열 |
| DB | 목록/건수/필드; 사용자 테이블, token, 설정 찾기; 읽기 전용 쿼리로 샘플 확보 |
| Redis | `KEYS *`, `GET`으로 session/token, `CONFIG GET *`; 쓰기 면은 RDB/AOF 경로 확인 |
| ES | `_cat/indices`, `_search`로 샘플 확보; 자격 증명/로그/사용자 인덱스 찾기 |
| Docker API | `containers/json`, `exec`로 컨테이너 진입; 마운트/환경 변수 확인 |
| K8s/Kubelet | pod/secret 나열; SA token 권한 상승 면은 `cloud-k8s-hunting` 참조 |
| IPMI/SNMP | 기기 모델/펌웨어/프로세스/인터페이스; 기본 자격 증명으로 전원 제어 가능 |
| WinRM/RDP | 명령 실행/데스크톱; 같은 도메인의 호스트로 측면 이동 |

## 4. 증거

- banner 원문(`nc host port` 또는 nmap `-sV` 출력);
- 인증 성공/실패의 요청과 응답("약한 비밀번호"라고만 쓰지 않기);
- 읽은 객체 목록: DB/테이블/인덱스/공유/컨테이너/키 이름, 수량과 샘플 포함;
- 명령 실행: `id`/`whoami`/`hostname` 원문;
- 큰 데이터셋은 `save_evidence`로 저장 + sha256. 트래픽은 `traffic_refs`로 연결.

## 5. 흔한 오판 지점

- 포트는 열려 있지만 서비스가 허니팟/프록시/포트 재사용일 수 있습니다. banner와 동작이 다르면 `references/deception-signals.md`를 보세요.
- Redis가 `NOAUTH`를 반환하면 미인증 접근이 아닙니다. ES의 401은 개방이 아닙니다. Docker 2375는 `/version`만 노출할 수 있습니다.
- SMB는 공유를 나열할 수 있어도 읽기 권한이 없을 수 있고, LDAP 익명은 schema만 읽을 수 있습니다.
- DB `root` 로그인에 성공해도 `FILE` 권한은 회수됐을 수 있습니다. DB를 읽을 수 있다고 시스템 명령을 실행할 수 있는 것은 아닙니다.
