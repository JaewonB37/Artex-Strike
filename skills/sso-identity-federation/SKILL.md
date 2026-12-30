---
name: sso-identity-federation
description: 대상이 SAML, OIDC/OAuth2, Okta, Keycloak, ADFS, PingFederate 등 기업용 통합 인증(SSO/IdP)을 사용할 때 호출 — 어서션·토큰 서명 검증, Audience/Issuer 오류, 테넌트 격리, 계정 연결(Account Linking) 및 권한 매핑 검증.
tags:
  cwe: [CWE-287, CWE-347, CWE-290, CWE-639, CWE-863]
  attack: [T1606.002, T1550.001, T1078, T1528]
  class: [sso, saml, oidc, oauth, idp, federation]
---

# 기업 SSO / IdP 연합 인증 진단

## 1. IdP / SP 메타데이터 수집

- OIDC Discovery: `/.well-known/openid-configuration`, `jwks_uri`, 지원 `grant_types`, `response_types`.
- SAML Metadata: `/saml/metadata`, `/FederationMetadata/2007-06/FederationMetadata.xml`, EntityID, ACS(Assertion Consumer Service) URL.
- Okta / Keycloak / ADFS / PingFederate 제품군 핑거프린트 확인 후 `search_vulns`로 알려진 CVE를 병행 조회합니다.

## 2. SAML 2.0 보안 검증

- **서명 검증 우회**: 서명 제거, 서명값 변조, Signature Wrapping(XSW) 가능 여부를 테스트 계정에서 검증.
- **검증 필드 누락**: `Audience`, `Recipient`, `InResponseTo`, `NotBefore`/`NotOnOrAfter` 만료 시각 미검증 여부.
- **Comment Truncation / XML 정규화 차이**: `user@corp.com<!---->.attacker.com` 형태의 이메일/ID 파싱 불일치 확인.
- 다른 SP(서비스 제공자)용으로 발급된 유효 어서션의 교차 재사용(Cross-SP Replay) 가능 여부 점검.

## 3. OIDC / OAuth 2.0 보안 검증

- `redirect_uri` 엄격 일치 여부(서브도메인/경로 트래버설/오픈 리다이렉트 결합을 통한 인가 코드 탈취).
- `state` / `nonce` / PKCE(`code_challenge`) 누락으로 인한 CSRF 및 코드 가로채기.
- `id_token`의 `alg: none`, HS256/RS256 혼동, `iss`/`aud`/`azp` 미검증.
- **계정 연결(Account Linking) 및 권한 매핑**: `email_verified: false` 상태에서 기존 로컬 계정으로 자동 병합되는지, IdP 그룹 클레임(`groups`/`roles`) 조작으로 관리자 권한을 획득할 수 있는지 확인.

## 4. 증거 기록 및 ATT&CK 태깅

- `diff_responses`와 `auth_request`로 정상/비정상 토큰 응답 차이를 구조화해 증거로 남깁니다.
- `report_finding` 후 **`tag_finding_attack`**으로 관련 MITRE ATT&CK ID(예: `T1606.002`, `T1550.001`)를 태깅합니다.
- 실제 임직원 계정을 사용하지 않고 테스트 계정 A/B로만 검증하며, 계정 잠금 정책(`get_roe_policy`)을 준수합니다.
