# 비밀번호 검증과 잠금 정책

## 1. 정책을 먼저 읽고 시도하기

| 대상 | 명령/출처 | 읽을 내용 |
|---|---|---|
| AD 도메인 | `nxc smb <dc> -u <user> -p <pass> --pass-pol` | 잠금 임계값, 관찰 창, 잠금 시간, 비밀번호 정책 |
| 로컬 Windows | `net accounts` | 위와 같음(로컬 정책) |
| Linux | `pam_tally2`/`faillock` 설정, `/etc/pam.d/common-auth` | 실패 횟수와 잠금 해제 시간 |
| 애플리케이션 로그인 | 응답 문구/CAPTCHA/429/지연 | 실패 횟수, IP/계정 기준, CAPTCHA 발생 조건 |

"임계값 / 창 / 잠금 시간 / 집계 기준(계정/IP/기기)"을 fact에 기록하고, 이후 모든 시도는 이를 기준으로 계산합니다.

## 2. 저소음 비밀번호 검증

1. **단일 계정 소량**: 한 계정은 한 창 안에서 최대 `임계값-1`회까지 시도합니다. 임계값이 확실하지 않으면 우선 1–2회만 합니다.
2. **여러 계정에 비밀번호 하나**(비밀번호 스프레이): 계정마다 1회, 계절/회사명/제품명 변형을 우선 사용합니다.
   `locked`, `disabled`, `must change` 차이가 나타나는지 관찰합니다.
3. **고정 간격**: 요청 사이에 1–3초의 지터를 둡니다. 일괄 실행에는 `nxc --delay` 또는 스크립트 sleep을 씁니다.
4. **응답별 분류**:
   - `STATUS_LOGON_FAILURE` = 비밀번호 오류;
   - `STATUS_ACCOUNT_LOCKED_OUT` = 이미 잠김, 즉시 중단;
   - `STATUS_PASSWORD_EXPIRED` / `STATUS_PASSWORD_MUST_CHANGE` = 비밀번호는 맞지만 변경 필요;
   - `STATUS_ACCOUNT_DISABLED` = 계정 비활성화.
5. **Kerberos 사전 인증**: `GetNPUsers`는 "사전 인증이 필요 없는" 계정에만 AS-REP을 반환하며 잠금을 유발하지 않습니다.
   먼저 열거하기에 적합합니다.
6. **NTLM 해시**: PtH는 비밀번호 실패 횟수를 늘리지 않습니다(단, 계정 비활성화/보호 그룹의 영향은 받음).

## 3. 흔한 인증 면

| 서비스 | 도구 | 비고 |
|---|---|---|
| SMB | `nxc smb` | `--continue-on-success`로 같은 비밀번호를 쓰는 여러 호스트 찾기 |
| WinRM | `nxc winrm` | 성공하면 `-x`로 실행 가능 |
| LDAP | `nxc ldap` | 설명 필드의 비밀번호 힌트를 읽을 수 있음 |
| MSSQL | `nxc mssql` | 내부망에서 `sa` 빈 비밀번호가 흔함 |
| MySQL | `nxc mysql` | root 빈 비밀번호/localhost만 허용 |
| SSH | `nxc ssh`/`hydra` | 키 우선. 비밀번호 시도는 fail2ban의 영향을 받음 |
| RDP | `nxc rdp` | NLA 오류와 비밀번호 오류를 구분할 수 있음 |
| Web | `http_request`/`session_login` | CAPTCHA/429/응답 차이 확인 |

## 4. 성공 판정

- 서비스가 명확한 로그인 성공을 반환함(SMB `Pwn3d!`, WinRM `whoami` 출력, SQL `SELECT` 결과);
- 그 신원으로 볼 수 있는 객체를 읽을 수 있음(공유/DB/테이블/명령);
- 기록: 계정, 비밀번호/해시 출처, 대상, 서비스, 성공 응답, 권한 수준.

## 5. 실패도 증거로 남기기

- 시도한 계정/비밀번호 패턴, 횟수, 시간 창, 응답 분류를 기록합니다;
- `locked/disabled/expired`는 서로 다른 결론이므로 모두 "비밀번호 오류"로 쓰지 마세요;
- 같은 비밀번호를 여러 서비스에 시도한 결과로 "비밀번호 재사용" 증거 체인을 만들 수 있습니다.
