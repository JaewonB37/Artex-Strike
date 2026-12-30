# 03 · 로그인 상태 및 권한 우회

## 표준 로그인 흐름

```
미니프로그램                      개발자 서버                        위챗 서버
  | wx.login() -> code(5분, 일회용) |                                |
  | ---- code --------------------> |                                |
  |                                | GET /sns/jscode2session        |
  |                                | appid+secret+js_code+grant_type|
  |                                | -----------------------------> |
  |                                | <---- openid, session_key, unionid
  |                                | 커스텀 token 생성(openid 바인딩)  |
  | <---- token ------------------- |                                |
  | storage에 저장, 이후 요청에 포함  |                                |
```

- `code`는 유효기간 5분, 일회용이며 `code2Session`은 반드시 서버 측에서 호출해야 합니다.
- `session_key`는 오픈 데이터 AES 키이므로 **클라이언트에 내려보내면 안 됩니다**. 유출 시 `encryptedData/iv`와 결합해 전화번호 등을 복호화할 수 있습니다.
- `unionid`는 동일 오픈 플랫폼 내 여러 앱 간 연동에 사용되며, 유출 시 앱 간 계정 연관 추적이 가능합니다.
- 커스텀 로그인 상태: 랜덤 token에 openid와 만료 시간을 바인딩합니다. openid/unionid를 token으로 사용하거나 URL에 노출해서는 안 됩니다.

## 전화번호 빠른 인증

신규 흐름:
1. `<button open-type="getPhoneNumber">` 콜백에서 `e.detail.code` 획득(5분, 일회용).
2. 서버 측에서 `POST https://api.weixin.qq.com/wxa/business/getuserphonenumber?access_token=...` 호출, body `{"code":"..."}`.
3. `phone_info.phoneNumber / purePhoneNumber / countryCode / watermark` 반환.
4. 서버 측에서 `watermark.appid` 검증 후 바인딩.

구 흐름: `encryptedData + iv + session_key`, AES-128-CBC/PKCS#7:
```
aeskey = Base64_Decode(session_key)
iv     = Base64_Decode(iv)
plain  = AES-128-CBC-Decrypt(aeskey, iv, Base64_Decode(encryptedData))
```
복호화 후 `watermark.appid`를 검증합니다.

점검 항목:
- 요청/응답에 `session_key`/`sessionKey`/`sk`가 노출되면 고위험 → 복호화/재암호화 가능 여부 검증.
- 바인딩 API가 클라이언트의 `phoneNumber`만 신뢰하는지 확인(두 번째 번호/타인 번호로 변경 테스트).
- `code` 재전송 가능 여부, 서버가 1회만 소비하는지, appid를 검증하는지 확인.
- 프론트엔드 복호화 또는 프론트엔드 내장 AES key 여부 확인.
- 전화번호 재바인딩 시 기존 번호 인증 생략 여부 확인.
- 전화번호를 로그인/인증 자격 증명으로 사용하는지 확인.

## 미인증/권한 상승 매트릭스(민감 API당 최소 10가지 상태)

| # | 신원/자격 증명 | 목적 |
|---|---|---|
| 1 | token 없음 | 미인증 접근 |
| 2 | 빈 token / `Bearer ` / `null` | 인증 빈 값 우회 |
| 3 | 만료된 token | 만료 검증 |
| 4 | A의 token + A의 리소스 | 정상 기준선 |
| 5 | A의 token + B의 리소스 ID | 수평 권한 상승 |
| 6 | B의 token + A의 리소스 ID | 양방향 검증 |
| 7 | 일반 사용자 token + 관리자 API | 수직 권한 상승 |
| 8 | 위조/변조된 token(alg none, 약한 키, kid/jku) | 토큰 위조 |
| 9 | token 파라미터 삭제/파라미터명 변경/메서드 변경/Content-Type 변경 | 인증 우회 |
| 10 | 이전 요청/이전 code/이전 서명 재전송 | 재전송(Replay) |

추가 점검:
- `userId/openid/unionid/member_id/uid/customerId/phone` 치환 테스트.
- `role/isAdmin/vip/level/status` 등 클라이언트 제어 가능 플래그 점검.
- `X-WX-OPENID`/`X-WX-UNIONID`/`X-Forwarded-For`가 백엔드에서 오용되는지 확인.
- URL/Referer/로그 내 token 노출 여부, 로그아웃 시 무효화 여부, 다중 단말 동시 접속 점검.
- GraphQL: `node(id:)`, `viewer`, `me`, 일괄 쿼리, introspection 점검.
- 일괄/내보내기: `pageSize` 확대, `export`, `download`, `listAll` 점검.

## 계정 탈취 주요 경로

1. session_key 유출 → `encryptedData` 복호화 → 전화번호 변경 → 재암호화 후 재전송.
2. 전화번호 바인딩이 클라이언트 값만 신뢰 → 요청의 `phoneNumber` 직접 변경.
3. 인증 코드 응답 노출 / 무차별 대입 가능 / 삭제 우회 / 재사용 가능.
4. 전화번호 변경 시 기존 전화번호 인증 미수행.
5. 프론트엔드에서 token 서명(SecretKey 하드코딩) → 임의의 userId/openid 위조.
6. 응답 패킷의 `code=0`/`false→true` 변조가 백엔드/클라이언트에서 신뢰됨.

## JWT 점검

- header/payload 디코딩 후 `alg`, `exp`, `aud`, `iss` 확인.
- `alg:none`, 약한 HMAC 키, `kid` 인젝션, `jku/x5u` 점검.
- 서버가 verify 없이 decode만 수행하는지, token이 URL에 노출되는지 확인.
- 만료된 token이 여전히 유효한지, 로그아웃 후 무효화되는지 확인.

## 세션 관리

- 로그아웃 후 이전 token으로 계속 접근 가능한지 확인.
- 다중 단말 동시 로그인 시 기존 세션이 만료되는지 확인.
- token 엔트로피/예측 가능성 점검.
- 세션 고정/동시 로그인 점검.
