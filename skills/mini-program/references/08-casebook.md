# 08 · 사례집 (비식별화)

| # | 사례 | 유형 | 핵심 기법 | 재사용 포인트 |
|---|---|---|---|---|
| 1 | 모 교육 미니프로그램 | 비인가 접근 + 관리자 비밀번호 유출 | 디컴파일로 `user/getUserInfoByUsername` 발견; `username/school`을 구성해 관리자 MD5 비밀번호를 직접 획득 후 `loginByUsernameAndPassword`로 로그인 | `xxxByUsername/ByPhone/ById` 형태의 라우트 네이밍은 비인가 접근 다발 지점 |
| 2 | 상동 | 인증 우회 + 로직 결함 | `token` 파라미터 삭제로 우회; 응답 `code=0` 변조로 로그인; Cookie `NetId` 열거 | 인증 파라미터 삭제, 응답 패킷 변조, Cookie 파라미터 권한 우회 |
| 3 | 상동 | 임의 비밀번호 재설정 + AppSecret 유출 | 비밀번호 변경 시 인증번호 검증 우회 가능; `%%` 입력으로 에러 유발해 appid/secret 노출 | 에러 메시지 노출, 인증번호 로직 |
| 4 | 모 공익 SRC 미니프로그램 4종 | 정보 유출/프론트엔드 우회/권한 우회 | `phone/mobilePhone`을 빈 값으로 전송해 전체 주문 반환; 응답 `code=0`, `false→true` 변조로 관리자 페이지 진입; `member_id` 열거로 배송지 조회 | 빈 파라미터 와일드카드 조회, 응답 변조, `member_id` IDOR |
| 5 | 모 미니프로그램 임의 사용자 로그인 | session_key 유출 | `encryptedData/iv/sessionKey` 패킷 캡처; AES 복호화 후 `phoneNumber` 변조; 재암호화 후 재전송; API로 사용자 정보 조회 | 요청에 `sessionKey`가 노출되면 즉시 고위험; AES-128-CBC/PKCS#7 |
| 6 | 모 sign 암호화 미니프로그램 | 서명 역공학 + 계정 탈취 + IDOR | 소거법으로 sign 대상 파라미터 특정; 디컴파일로 HMAC-MD5 확인; Python으로 재현; sessionKey 변조로 타인 계정 로그인; `addressId` 열거로 주문 조회 | 서명 알고리즘 역공학, 파라미터 정렬, URL 디코딩 |
| 7 | 모 클라우드 개발 미니프로그램 | 클라우드 DB 권한 우회 | 디컴파일에서 `wx.cloud.database().collection("checkUser").where({userId})` 확인; 리패키징으로 쿼리 변조; `inotifywait`로 캐시 패키지 교체 | 클라우드 DB 프론트엔드 직접 조회, 리패키징/패키지 교체 |
| 8 | 모 크라우드소싱 테스트 미니프로그램 | 비인가 우회 접근 | 응답 헤더 `Access-Control-Allow-Origin`에서 다른 도메인 발견; 405 페이지 고객센터 QQ 확인; 특정 지역 IP만 허용됨을 파악 후 IP 변경해 H5 테스트 페이지 진입 | 응답 헤더/고객센터/지역 제한 우회 |
| 9 | 모 대학원 입시 미니프로그램 | 하드코딩 키 + IDOR + 유료 우회 | 클라우드 스토리지 SecretKey, SMS 키 노출; `GET /certifications/:uid`로 타인 이름/학교 열람; `PUT /certifications/:id`로 덮어쓰기; 로컬 캐시로 VIP 판별 | 클라우드 스토리지 키, RESTful IDOR, 클라이언트 측 권한 판별 |
| 10 | 모 대학 출석 체크 미니프로그램 | 클라이언트 키로 token 위조 | 교수/학생이 동일 API 기반 공유; 프론트엔드 SecretKey로 임의 학번 token 서명 가능; 대리 출석/허위 휴가 신청 | 공용 API 기반, 클라이언트 측 token 서명 |
| 11 | 모 이커머스 미니프로그램 | 결제 금액 변조 | 클라이언트에서 `total_fee` 전달; 서버 측 미재계산; 0.01위안으로 주문 성공 | 서버 측 가격 계산, 주문 금액 정합성 |
| 12 | 모 콘텐츠 미니프로그램 | 구독 메시지 남용 | `touser`에 임의 openid 지정 가능; `page` 제어 가능; 테스트 계정에 피싱 페이지 발송 | `touser/page` 화이트리스트, 빈도 제한 |

## 공통 패턴

- 진입점은 "정상 페이지 + 정상 요청"에 있으며, 취약점은 "파라미터"와 "백엔드의 과도한 신뢰"에 있습니다.
- 다발 파라미터: `xxxByUserId/ByPhone/ByUsername`, `member_id`, `addressId`, `orderId`, `uid`, `openid`, `role`, `status`.
- 주요 근본 원인:
  - 프론트엔드 버튼 숨김을 인증으로 간주
  - 응답 패킷을 권한 근거로 사용
  - 클라이언트 측 가격 계산/VIP 판별
  - 클라우드 함수가 로그인 여부만 검증
  - DB 보안 규칙 `read:true`
  - 시크릿 키 하드코딩
- 핵심 증거: A/B 이중 계정, 응답 차이, 주문 금액 대조, session_key 복호화, 클라우드 함수의 타인 데이터 반환.

## 빠른 돌파구

1. `ByUserId/ByPhone/ByUsername/ByOpenId` 라우트 검색.
2. `role/isAdmin/vip/level/status` 등 클라이언트 제어 가능 필드 검색.
3. `session_key/sessionKey/encryptedData/iv` 검색.
4. `appsecret/mch_key/aesKey/iv/privateKey` 검색.
5. `cloud.callFunction` 함수명 검색, 특히 `admin/delete/export/listAll`.
6. `collection(` 컬렉션명 검색, `read:true` 규칙과 연계 점검.
7. `getPhoneNumber` 연동(바인딩) 로직 검색.
8. `sign/hmac/md5/sha` 서명 함수 검색.
9. `web-view src` 및 `navigateToMiniProgram` 검색.
10. `check_path/env_version/trial/develop` 검색.
