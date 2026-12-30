---
name: entra-id-m365-assessment
description: 대상이 Microsoft Entra ID(Azure AD), Microsoft 365(Exchange Online/SharePoint/Teams) 또는 온프렘 AD 하이브리드 동기화 환경을 사용할 때 호출 — 테넌트·도메인 열거, 조건부 접근(CA) 정책 점검, OAuth 앱 과다 권한, 하이브리드 동기화 경계 평가.
tags:
  cwe: [CWE-287, CWE-269, CWE-284, CWE-863]
  attack: [T1078.004, T1087.004, T1550.001, T1098.001, T1098.003]
  class: [entra-id, azure-ad, m365, hybrid-identity, cloud]
---

# Entra ID / Microsoft 365 하이브리드 평가

## 적용 시점 및 RoE 확인

- 작업 시작 전 **`get_roe_policy`**로 허용 시간창과 계정당 최대 인증 시도 횟수를 확인합니다.
- 이미 확보한 계정이 있다면 **`credential_vault_list`**로 중복 시도를 방지하고, 새로 확인한 계정·토큰·앱 권한 메타데이터는 **`credential_vault_record`**에 기록합니다(평문 비밀번호 저장 금지, 힌트·대상·권한만 기록).

## 1. 테넌트 및 도메인 열거 (비침습·저소음)

- OpenID Connect 메타데이터 조회: `https://login.microsoftonline.com/<domain>/v2.0/.well-known/openid-configuration` (테넌트 ID 확인).
- GetUserRealm / federation 상태 확인으로 Managed vs Federated(ADFS/Okta 등) 구분.
- 공개 노출된 SharePoint/OneDrive/Teams 도메인 및 앱 등록 엔드포인트 정리 → `insert_assets`.

## 2. 조건부 접근(CA) 및 인증 경계 점검

- 레거시 인증 프로토콜(Basic Auth / SMTP / IMAP / ActiveSync) 허용 여부 확인.
- MFA 제외 그룹·위치 기반 예외·디바이스 컴플라이언스 우회 가능 여부 점검.
- 비밀번호 스프레이는 `get_roe_policy`의 `max_auth_attempts_per_user` 이내에서만, 스마트 잠금(Smart Lockout) 임계치에 닿기 전에 즉시 중단합니다.

## 3. OAuth 앱 및 엔터프라이즈 앱 권한 감사

- 과도한 Microsoft Graph 권한(`Application` 권한: `Mail.ReadWrite`, `Directory.ReadWrite.All`, `AppRoleAssignment.ReadWrite.All`, `RoleManagement.ReadWrite.Directory` 등) 부여 여부 점검.
- 사용자 동의(User Consent) 정책이 열려 있어 불법 OAuth 앱 동의 피싱에 노출되는지 확인.
- 서비스 프린시펄(SP)의 장기 시크릿·인증서 만료 관리 및 소유자 권한 상승 경로 확인.

## 4. 온프레미스 AD ↔ Entra ID 하이브리드 경계

- Entra Connect(AD Connect) 동기화 서버(`MSOL_*` 계정)의 권한 및 접근 통제 점검.
- PHS(Password Hash Sync) / PTA(Pass-through Auth) / Seamless SSO 구성 시 온프렘 장악이 클라우드 글로벌 관리자로 이어지는 경로 평가.
- `Seamless SSO`의 `AZUREADSSOACC$` 계정 관리 상태 점검.

## 5. 증거 기록 및 ATT&CK 태깅

- 확인된 취약점은 `report_finding`으로 보고한 뒤 **`tag_finding_attack`**으로 관련 MITRE ATT&CK ID(예: `T1078.004`, `T1098.003`, `T1550.001`)를 부착합니다.
- 전체 진입점 → 자격 증명 → 클라우드 권한 경로는 **`get_attack_path`**로 점검합니다.
- 운영 계정의 권한 변경·MFA 해제·메일 대량 열람은 절대 수행하지 않으며, 읽기 전용 최소 증거로 입증합니다.
