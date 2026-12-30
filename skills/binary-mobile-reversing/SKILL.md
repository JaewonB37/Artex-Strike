---
name: binary-mobile-reversing
description: 대상에 앱(APK/IPA)이나 데스크톱 클라이언트가 있거나, 바이너리를 리버싱해 API/키/취약점을 찾아야 할 때 호출 — 정적 분석, Jadx/apktool, 모바일의 흔한 취약점(하드코딩된 키, 내보낸 컴포넌트, 인증서 검증 우회, WebView), 그리고 리버싱 결과에서 서버 측 테스트로 돌아가는 경로.
tags:
  cwe: [CWE-798, CWE-312, CWE-926, CWE-295]
  attack: [T1409, T1552.001]
  class: [mobile, reverse, apk, ipa, binary]
---

# 모바일 / 바이너리 리버싱 요약

## APK 정적 분석

1. `apktool d app.apk -o out/`: 리소스, `AndroidManifest.xml`(내보낸 컴포넌트/권한/deep-link);
2. `jadx -d src/ app.apk`: Java 소스 복원;
3. 비밀 찾기(전문을 fact로 기록):
   ```bash
   grep -rnE "https?://|api[_-]?key|secret|token|password|AKID|accessKey" src/ | head -50
   gitleaks detect --source src/ 2>/dev/null
   ```
4. API 수집: `okhttp`/`retrofit` 애너테이션, `/api/` 상수, 암호화 파라미터 구성 로직(서명 알고리즘);
5. 내보낸 컴포넌트: `adb shell dumpsys package <pkg> | grep -A2 exported`, `activity`/`service`/`receiver`가 내보내져 있으면 → 시작 파라미터 주입.

## IPA / 데스크톱

- IPA는 `unzip app.ipa`로 풀고, Mach-O는 `strings`/`otool`을 사용. Flutter는 `flutter_engine` 특징으로 식별;
- Electron: `app.asar` 언패킹(`npx asar extract`) → preload와 IPC 면 찾기;
- 바이너리: `strings -n8`로 URL/키 찾기. `radare2/Cutter`, `ghidra`로 디컴파일(호스트 도구는 필요할 때 설치).

## 모바일의 흔한 취약점 검증

| 취약점 | 검증 방식 |
|---|---|
| 하드코딩된 키 | 패키지에서 AK/SK/token 추출 → API를 직접 호출해 검증(데이터 나열/API 호출이 되면 L3) |
| 미인증/권한 우회 API | 리버싱으로 API 확보 → token 없이 호출 → 업무 데이터 반환 |
| 내보낸 컴포넌트 | `adb shell am start -n pkg/.Activity --es key value`로 파라미터를 실어 실행할 수 있는지 검증 |
| 인증서 검증 우회 | 자체 테스트 패키지에만 수행(Frida/objection)하고 제3자 운영 환경에는 쓰지 않음. 중간자 공격이 가능함만 증명 |
| WebView 인젝션 | deep-link 파라미터가 `loadUrl`/`addJavascriptInterface`로 들어감 → URL을 구성해 검증 |
| 백업/디버그 | `android:allowBackup=true` → `adb backup`으로 데이터 내보내기; `debuggable=true` |

## 클라이언트에서 서버로 돌아가기

- 리버싱으로 얻은 API/파라미터/서명 알고리즘은 **서버 측 테스트의 열쇠**입니다:
  스크립트로 서명을 재현 → API에 직접 권한 우회/인젝션 테스트(앱에서 누르는 것보다 훨씬 빠름);
- 클라이언트 검증(서명/암호화)을 서버가 검증하지 않는 경우가 많으므로, 서버가 정말 검증하는지를 중점적으로 확인합니다;
- API 목록을 fact로 기록하고 `api-security-testing`으로 넘겨 이어갑니다.

## 도구와 경계

- 도구: jadx/apktool/frida/objection/radare2/ghidra(호스트 환경 페이지에서 필요할 때 설치);
- 승인된 대상의 패키지만 리버싱하며, 테스트 외 목적으로 유료/저작권 보호를 해제하지 않습니다;
- 인증서 검증 우회는 자체 테스트 환경에서만 하고, 운영 대상에서는 "트래픽을 읽을 수 있음"의 최소 증명만 합니다.
