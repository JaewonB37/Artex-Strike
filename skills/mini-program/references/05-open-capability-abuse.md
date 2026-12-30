# 05 · 위챗 오픈 기능 오남용 점검

| 기능 | 주요 API/파라미터 | 오남용 유형 | 점검 포인트 | 증적 |
|---|---|---|---|---|
| 미니프로그램 코드 | `wxacode.getUnlimited`: `scene`(≤32), `page`, `check_path`, `env_version` | `scene/page`에 SQL/NoSQL/URL 인젝션; `check_path:false`로 미배포 페이지 열기; `env_version:develop/trial`로 테스트 버전 열기 | 서버가 사용자 입력을 그대로 조합하는지; `page` 화이트리스트; `env_version`의 클라이언트 제어 가능 여부 | 생성된 코드/요청, 열린 페이지 |
| URL Link | `urllink.generate`: `path`, `query`, `expire_*`, `env_version` | 오픈 리다이렉트, 피싱, 장기 유효 링크, 할당량 남용 | 대상 페이지가 `query`를 신뢰하는지; 임의 path 허용 여부; 만료 기간 과도 설정 여부 | 링크, 랜딩 페이지, 요청 |
| URL Scheme | `generatescheme`: `jump_wxa.path/query`, `expire_*` | scheme 하이재킹, 피싱, 테스트 버전 진입 | `env_version` 제어 가능 여부; 출처 검증 여부 | scheme, 실행 결과 |
| Short Link | `shortlink.generate`: `page_url`, `is_permanent` | 영구 단축 링크 피싱, 도메인 검사 우회 | 임의 `page_url` 허용 여부; 영구 링크 여부 | 단축 링크, 랜딩 페이지 |
| 구독 메시지 | `subscribeMessage.send`: `touser`, `template_id`, `page`, `data` | 임의 openid로 메시지 발송, `page` 피싱, 템플릿 데이터 인젝션, 중복 구독 | `touser`가 현재 사용자로 제한되는지; `page` 화이트리스트; 데이터 이스케이프 여부 | 발송 요청, 수신 스크린샷 |
| 고객센터 메시지 | `customerServiceMessage.send`: `touser`, `msgtype`, `miniprogrampage.pagepath` | 고객센터 사칭, 피싱 페이지 유도, 스팸 발송 | `touser` 제어 가능 여부; `pagepath` 제어 가능 여부; 48시간 윈도우 | 발송 요청, 메시지 스크린샷 |
| 위챗 페이 | `requestPayment`, 주문/콜백/환불/배송 | 금액/수량 변조, 콜백 위조, 재전송, 초과 환불, 0원 결제 | 서버 DB 가격 기준 재계산 여부; 콜백 서명 검증; 환불 누적액 검증; 상태 머신 | 주문 상세, 결제 파라미터, 콜백 로그 |
| 배송 정보 | `uploadShippingInfo`, `notifyConfirmReceive`, `setMsgJumpPath` | 허위 배송, 주문 소유권 변조, 운송장 인젝션 | 주문 소유권 검증; 타인 주문 배송 등록 가능 여부; 운송장 번호 검증 | 요청, 주문 상태 |
| 콘텐츠 보안 | `msgSecCheck`, `mediaCheckAsync` | 탐지 우회, 할당량 남용 | 인코딩/분할/이미지 변형 우회 여부; 프론트엔드 단독 호출 여부 | 요청, 탐지 결과 |
| 공유/모멘트 | `onShareAppMessage`, `onShareTimeline`, `shareTicket` | 파라미터 인젝션, CPRF, 그룹 정보 유출 | `path` 파라미터 신뢰 여부; `shareTicket` 복호화 시 과도한 정보 수집 여부 | 공유 경로, 대상 상태 |
| 미니프로그램 간 이동 | `navigateToMiniProgram`, `openEmbeddedMiniProgram`: `appId/path/extraData/envVersion` | 임의 appId/path 피싱, extraData 무조건 신뢰, 테스트 버전 이동 | 사용자 제어 가능 appId/path; envVersion; 대상 페이지의 extraData 신뢰 여부 | 이동 요청, 랜딩 페이지 |
| 위챗 운동 | `wx.getWeRunData` | 걸음 수 변조, 개인정보 과다 수집 | 서버 측 복호화 여부; watermark 검증 여부 | 복호화 결과 |
| 생체 인증 | `wx.startSoterAuthentication` | challenge 재전송, 결과 위조 | challenge 일회성 여부; 서버 측 서명 검증 여부 | 요청, 인증 결과 |

## 미니프로그램 코드/URL Link 발급 체인

1. 백엔드 발급 API(`getUnlimited`/`urllink.generate` 래퍼)를 식별합니다.
2. `page/path/query/scene`이 사용자 입력에서 오는지 확인합니다.
3. 테스트 값을 구성합니다(실제 SQL 인젝션 대신 `test123` 같은 무해한 마커 사용).
4. 생성된 코드/링크를 열어 랜딩 페이지가 파라미터를 신뢰된 입력으로 처리하는지(이동, 조회, 렌더링) 확인합니다.
5. `check_path:false`, `env_version:develop/trial`로 미배포/테스트 버전 페이지가 열리는지 확인합니다.
6. `expire_type/time`을 장기/영구로 설정할 수 있는지 확인합니다.

## 결제 점검 체크리스트

- [ ] 주문 가격이 클라이언트가 아닌 서버 데이터베이스에서 조회되는지 확인.
- [ ] 상품 ID/수량/가격/쿠폰 간 일관성 검증.
- [ ] 금액 단위(펀/위안), 음수/0/소수/초대형 숫자, 통화 단위 검증.
- [ ] 주문 소유자 openid 검증: 타인 주문 결제 불가, `out_trade_no` 변조 불가.
- [ ] `prepay_id`의 appid/mchid/openid 바인딩 및 `requestPayment` 파라미터 서명 정상 여부.
- [ ] 콜백 서명 검증(`Wechatpay-Signature` + 플랫폼 인증서/공개키), 타임스탬프 윈도우, `Wechatpay-Serial`, APIv3 키 복호화.
- [ ] 콜백에서 `mchid/appid/out_trade_no/amount.total/payer.openid` 일치 여부 검증.
- [ ] `return_code=SUCCESS`만을 유일한 근거로 삼지 않고, 클라이언트의 "결제 성공" 응답을 신뢰하지 않음.
- [ ] 환불: 권한, 금액 ≤ 실결제액, 누적 환불액 ≤ 실결제액, 원결제 수단 환불, 콜백 서명 검증, 상태 머신, 동시성 제어.
- [ ] 배송: 주문 소유권, 운송장 번호, 가상 상품 배송, `notifyConfirmReceive`.
- [ ] 대사(정산): 일별 명세서, 이상 주문, 중복 결제, 누락 주문.

## 구독/고객센터 메시지 점검

- `touser`가 현재 사용자로만 제한되는지 확인.
- `page`가 화이트리스트로 제한되는지 확인.
- 템플릿 데이터가 이스케이프 처리되는지 확인(피싱 문구 방지).
- 빈도 제한/중복 방지 적용 여부 확인.
- 고객센터 메시지의 `pagepath`가 사용자 제어 가능한지 확인(외부/피싱 페이지 지정 가능 여부).
- 48시간 윈도우/세션 상태 우회 가능 여부 확인.
