# Frida Bypass Kit — Android 범용 보안 우회 프레임워크

> 출처: [FridaBypassKit](https://github.com/okankurtuluss/FridaBypassKit) (2025)
> 적용 시나리오: APK 동적 분석 시 루팅 탐지, SSL pinning, 에뮬레이터 탐지, 안티 디버깅을 우회해야 할 때

## 개요

FridaBypassKit은 4가지 주요 우회 기능을 통합한 Frida 스크립트로, 특정 앱에 맞춘 별도 커스터마이징 없이 바로 사용할 수 있습니다.

## 4대 우회 기능

### 1. 루팅 탐지 우회

- `File.exists()`를 후킹하여 su 바이너리 숨김
- `Runtime.exec()`의 루팅 확인 호출 차단
- PackageManager에서 루팅 관련 패키지(Magisk, SuperSU 등) 숨김
- 시스템 속성을 수정하여 기기가 루팅되지 않은 것처럼 위장

### 2. SSL Pinning 우회

- `TrustManagerImpl.verifyChain()` 후킹
- `TrustManagerImpl.checkTrustedRecursive()` 후킹
- 인증서 체인 검증 우회
- 빈 인증서 체인을 반환하여 검증 회피
- OkHttp, Retrofit 및 사용자 정의 구현과 호환

### 3. 에뮬레이터 탐지 우회

- TelephonyManager 반환값 위조
- 가짜 전화번호 및 통신사 이름 반환
- Build 속성 수정

### 4. 안티 디버깅 우회

- `Debug.isDebuggerConnected()` 후킹
- 디버거 탐지 차단
- 안티 디버깅 검사 우회

## 사용 방법

```bash
# 사전 준비
pip install frida-tools
adb push frida-server /data/local/tmp/
adb shell chmod 755 /data/local/tmp/frida-server
adb shell su -c /data/local/tmp/frida-server &

# 대상 앱에 인젝션
frida -U -f com.example.app -l FridaBypassKit.js
```

## 기타 추천 Frida 우회 스크립트

| 프로젝트 | 특징 | 링크 |
|------|------|------|
| httptoolkit/frida-interception-and-unpinning | 모든 HTTPS 트래픽 직접 MitM | [GitHub](https://github.com/httptoolkit/frida-interception-and-unpinning) |
| 0xCD4/SSL-bypass | 범용 비커스텀 SSL 우회 | [GitHub](https://github.com/0xCD4/SSL-bypass) |
| incogbyte/ssl-bypass gist | 주요 SSL pinning 방식 우회 | [Gist](https://gist.github.com/incogbyte/1e0e2f38b5602e72b1380f21ba04b15e) |
| Zero3141/Frida-OkHttp-Bypass | OkHttp CertificatePinner 전용 | [GitHub](https://github.com/Zero3141/Frida-OkHttp-Bypass) |

## 본 패키지와 연동

`apk-reverse` 워크플로우에서 아래 상황에 직면했을 때 사용합니다:

1. 앱이 루팅을 탐지하고 실행을 거부할 때 → Root Detection Bypass 활성화
2. 패킷 캡처 시 HTTPS 요청 평문이 보이지 않을 때 → SSL Pinning Bypass 활성화
3. 앱이 에뮬레이터를 탐지하고 실행을 거부할 때 → Emulator Detection Bypass 활성화
4. Frida 연결 후 앱이 크래시될 때 → Debug Detection Bypass 활성화

권장 사용법: 먼저 전체 FridaBypassKit을 실행한 뒤 상황에 맞게 세부 조정합니다.
