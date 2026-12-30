# 02 · 트래픽 캡처 방안 및 문제 해결

## 방안 비교

| 방안 | 적용 대상 | 장점 | 제한 사항 |
|---|---|---|---|
| PC 위챗 + Proxifier + Burp/Yakit | Windows/macOS 데스크톱 미니프로그램 | 가장 안정적; 미니프로그램 + 내장 브라우저 캡처 가능; root 불필요 | 프로세스별 포워딩 필요; 위챗 업데이트 시 프로세스명 변경 가능 |
| PC 위챗 + Fiddler + Burp 2차 프록시 | Proxifier 사용 불가 시 | Fiddler 시스템 프록시, 업스트림 Burp | Fiddler 루트 인증서 설치 필요; 위챗 재시작 필요 |
| 안드로이드 에뮬레이터 + Burp/Charles | root/시스템 인증서/구버전 위챗 필요 시 | 시스템 인증서 설치 가능; 패킷 변조/리패키징 가능 | 안드로이드 7+ 사용자 인증서 미신뢰; 최신 위챗은 내장 인증서 목록만 신뢰 |
| 안드로이드 실기기 + Postern/SOCKS | 실기기 동작 확인 | 실제 환경에 근접 | root 또는 VPN 모드 필요; 인증서 문제 |
| iOS + Burp/Charles | iOS 미니프로그램 | 시스템 프록시 일반적으로 적용됨; 인증서 설정 간편 | iOS 15+ 수동 "인증서 신뢰 설정" 필요; 일부 pinning 존재 |
| 투명 프록시/Clash TUN/mitmproxy | 시스템 프록시를 타지 않는 경우 | 앱 프록시 설정에 의존하지 않음 | 게이트웨이/DNS/인증서 필요; 문제 해결 복잡 |
| r0capture/Frida/objection | SSL pinning/상호 인증 | Java 계층 평문 캡처; pinning 우회 | root/탈옥 필요; 계정 정지 위험 존재 |
| CDP/WMPF 디버깅 | F12/라우팅 확인/JS 수정 필요 시 | 동적 디버깅, storage 확인, JS 실행 | 버전 민감; 계정 정지 위험 존재 |

## PC 위챗(권장)

1. 플랫폼에서 MITM 녹화를 활성화하고 MITM 주소와 CA를 획득합니다.
2. Windows에 Proxifier 설치:
   - 프록시 서버를 플랫폼 MITM 주소로 지정합니다.
   - 규칙 프로세스: `WeChat.exe;WeChatAppEx.exe;WeChatPlayer.exe;WechatBrowser.exe;WeChatAppEx*.exe`.
   - `Use target hostname in proxy request if available` 체크(타겟이 프록시 IP의 SNI 차이를 감지하는 것을 방지).
3. 플랫폼 CA를 "신뢰할 수 있는 루트 인증 기관"에 설치하고 위챗을 재시작합니다.
4. 기준선 검증: 먼저 브라우저에서 HTTPS 사이트에 접속해 캡처되는지 확인한 후 미니프로그램을 엽니다.
5. 규칙/인증서를 변경할 때마다 위챗을 재시작합니다.

## 안드로이드

- Android 5/6 에뮬레이터를 우선 사용합니다(사용자 인증서가 여전히 신뢰됨).
- 최신 버전: root + Magisk 시스템 인증서; 또는 Postern 전역 SOCKS; 또는 Frida/JustTrustMe/r0capture.
- Android 11+ 범위 지정 저장소로 인해 `/sdcard/Android/data` 접근이 제한될 수 있으므로 `/data/data`를 우선 사용합니다.

## iOS

- Wi-Fi 프록시를 Burp로 지정; 프로파일 설치; "정보 > 인증서 신뢰 설정"에서 완전 신뢰 활성화.
- iOS 15+에서는 새 인증서를 설치할 때마다 다시 활성화해야 합니다.

## 패킷이 잡히지 않는 원인 트리(순서대로)

1. **PC 위챗 3.4.5+ 미니프로그램은 `WeChatAppEx.exe`/WMPF에서 실행되며 시스템 프록시를 읽지 않음** → Proxifier/ProxyCap으로 프로세스별 강제 포워딩.
2. **안드로이드 7+는 사용자 인증서를 신뢰하지 않으며, 위챗은 내장 인증서 목록만 신뢰함** → 시스템 인증서/Android 5-6/Frida/r0capture.
3. 인증서 미설치/미신뢰/잘못된 위치에 설치; Burp가 `0.0.0.0`이 아닌 `127.0.0.1`에서 리스닝; 방화벽; 서로 다른 네트워크 대역.
4. 프록시 소프트웨어 충돌(Clash/Proxifier 루프 감지); DNS 오염; IPv6; QUIC/HTTP3.
5. 애플리케이션 계층 SSL pinning/상호 인증 → Frida/objection/r0capture/클라이언트 인증서.
6. WebSocket/장기 연결, 독자 프로토콜(위챗 mmtls)은 Burp를 거치지 않으며, 일반적으로 비즈니스 API가 아닙니다.

## 요청 샘플 가져오기

- 캡처한 요청은 플랫폼 `http_request`로 바로 재전송할 수 있으며, HAR는 도구로 변환할 수 있습니다.
- 미니프로그램의 `Referer`/`User-Agent`는 브라우저와 다를 수 있으므로, 재전송 시 원본 헤더를 유지해 이상 탐지(리스크 제어) 트리거를 피합니다.
- 로그인 상태: storage/요청 헤더에서 token을 추출하고, `session_login`으로 세션을 생성하면 이후 `http_request(session=...)`에서 자동으로 Cookie가 포함됩니다.
- 서명: `10-automation.md`의 서명 복원 절차를 참고하세요.
