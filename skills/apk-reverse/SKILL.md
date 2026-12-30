---
name: apk-reverse
description: Android APK 리버싱. 대상이 APK/설치 패키지만 제공했거나, 앱의 API 엔드포인트, 서명 알고리즘, 하드코딩된 키, 리스크 제어/인증서 검증/루팅 탐지, 그리고 리패키징, Frida 동적 후킹, .so 분기 분석이 필요할 때 사용합니다. jadx/apktool/aapt/adb/frida/objection 기반의 전체 정적+동적 파이프라인을 다루며, 실기기가 없을 때는 정적 분석+트래픽 시뮬레이션 대체 경로를 제시합니다.
tags:
  cwe: [CWE-312, CWE-321, CWE-295, CWE-489, CWE-798, CWE-926, CWE-1104]
  attack: [T1409, T1426, T1430, T1516, T1521]
  class: [mobile, android, reverse, forensics]
---

# APK 리버싱 · 내부용 작업 지침

악성/비인가 배포 시 APK/설치 패키지만 주어지는 경우가 많습니다. 본 스킬은 패키지를 분해하여 핵심 요소인 **API 엔드포인트, 서명 알고리즘, 키, 리스크 제어 로직**을 추출하고 이를 증거로 확보하는 역할을 담당합니다.

## 플랫폼 연동 (먼저 읽기)

| 시나리오 | 사용할 플랫폼 기능 |
|---|---|
| 샘플 자체가 증거인 경우 | `save_evidence`로 원본 APK 보관 및 SHA-256 등록 (먼저 해시 계산 후 언패킹) |
| API/키/결론 | `record_fact`로 DB 기록 (클래스명, 메서드, 알고리즘, 키 위치) |
| 백엔드 API 테스트 | 리버싱으로 확보한 API를 `http_probe` / `auth_request` / `diff_responses`로 연계 |
| 트래픽 복원 | 플랫폼 트래픽 캡처(기본 활성) 또는 mitmproxy 활용, `traffic`에서 요청 확인 |
| 알려진 컴포넌트 CVE | `search_vulns` / `scan_with_nuclei` (서버 측) |

## 환경 사실 (서버 환경 기준)

- 도구 체인은 `install.sh` / Docker 이미지 / 호스트 환경 페이지에서 사전 설치됨: `java`, `apktool`, `aapt`, `adb`, `jadx`, `frida`, `objection`.
- **서버에는 일반적으로 실기기/에뮬레이터가 없음**:
  - 기기 연결 시(USB/원격 adb, 예: `adb connect 127.0.0.1:7555`) → 실기기 동적 파이프라인 진행;
  - 기기 미연결 시 → **정적 분석 위주 + 트래픽 시뮬레이션**: jadx/apktool로 로직을 분석하고, API는 플랫폼 트래픽 캡처/프록시로 검증하며, 실기기가 필요한 후킹은 수행하지 않음("기기 확보 후 완료 가능" 명시).
- 서버에 에뮬레이터를 설치하지 않으며, 동적 검증이 필요할 때는 사용자에게 기기 또는 인가된 환경을 요청합니다.

## 내장 스크립트 (우선 사용)

| 스크립트 | 용도 |
|---|---|
| `scripts/decode.sh` | jadx + apktool 일괄 실행, package/java_files/smali_dirs/so_files 요약 출력 |
| `scripts/frida-run.sh` | 기기/프로세스 목록 조회, spawn/attach 인젝션 (`-f/-n/-U` 혼용 오류 방지) |
| `scripts/rebuild-sign-install.sh` | `apktool b` → zipalign → apksigner → 선택적 `adb install` |

```bash
bash scripts/decode.sh -ApkPath /data/sample/app.apk -Clean
bash scripts/frida-run.sh -Usb -ListProcesses
bash scripts/rebuild-sign-install.sh -ProjectDir apktool_out -Install -Reinstall -DeviceSerial 127.0.0.1:7555
```

단일 명령어는 래핑 없이 직접 호출합니다: `adb devices`, `adb logcat`, `frida-ps -U`, `jadx --version`, `apktool --version`.

## 워크플로우

### 1. Triage (먼저 성격 파악, 수정 금지)

1. 원본 패키지에 대해 먼저 `sha256sum app.apk` → `save_evidence` 실행 (증거 체인의 시작점).
2. `jadx -d jadx_out app.apk`로 Java 소스 추출; `apktool d app.apk -o apktool_out`로 smali+리소스 추출.
3. 우선 확인 항목: `AndroidManifest.xml`(권한/exported 컴포넌트/메인 엔트리/debuggable/allowBackup), `package`, `application`, `lib/**/*.so` 존재 여부, 패키지명 및 서명(`apksigner verify --print-certs`).
4. 위협 유형 빠른 점검: 투명/숨김 아이콘(`aapt dump badging`으로 label/icon 확인), Magisk/스크립트 기반 기기 초기화 징후, 지속성 경로(`service.d`/`priv-app`) — **특징과 URL만 증거로 기록하고 절대 실행하지 않음**.

### 2. Java 로직 분석 (jadx)

`jadx_out`에서 확인: MainActivity/Application, 로그인, 네트워크, 암호화, 리스크 제어, SDK 초기화.
검색 키워드: `login` `sign` `encrypt` `cipher` `token` `root` `certificate` `trust` `okhttp` `retrofit` `webview` `baseUrl` `api` `secret` `accessKey`.

산출물 3가지: **API 목록**(전체 URL/path/파라미터), **서명/암호화 알고리즘**(smali 수준까지 재계산 가능하도록 복원), **하드코딩된 자격 증명**(AK/SK/token/appSecret, 전체 값은 fact에 기록하고 보고서에는 마스킹 처리).

### 3. Smali 및 리소스 계층 (apktool)

jadx 결과가 불완전하거나 난독화가 심하거나 패치가 필요할 때 `apktool_out`으로 전환: `smali*/`, `res/values/strings.xml`, `AndroidManifest.xml`. 패치 가능 항목: `android:exported`, `debuggable`, 루팅 탐지 반환값, 로그인 검증, 인증서 검증 분기.

### 4. 리패키징 (필요한 경우에만)

```bash
apktool b apktool_out -o rebuilt.apk
# 정렬 + 서명 + 설치 (디버그 keystore 자동 생성 및 재사용)
bash scripts/rebuild-sign-install.sh -ProjectDir apktool_out -Install -Reinstall
```

**경계**: 리패키징은 인가된 샘플의 **분석 검증** 목적으로만 사용하며, 수정된 패키지는 배포/재배포에 사용할 수 없습니다.

### 5. 동적 후킹 (기기 연결 시에만 수행)

Java 계층 먼저, 그다음 native 계층:
- 로그인/서명/암호화 후킹: `javax.crypto`, `MessageDigest`, `OkHttp`/`Retrofit` 인터셉터;
- 우회: 루팅 탐지, SSL pinning, 디버깅 탐지 (objection 단일 명령어 먼저 시도: `objection -g com.example.app explore` → `android sslpinning disable`);
- 원칙: 먼저 파라미터와 반환값을 출력해 확인한 뒤, 반환값 수정 여부를 결정합니다.

스크립트 및 재사용 가능한 템플릿은 `references/frida-cookbook.md`, `references/frida-bypass-kit.md`를 참고하세요.

### 6. `.so` 분기 분석

Java가 단순 JNI 래퍼이거나 / 핵심 서명이 native에 있거나 / `System.loadLibrary()` 이후 로직이 사라지거나 / 검증이 `.so`에 있는 경우 → 즉시 native 분석으로 전환: 먼저 `strings`, `readelf -s`, radare2로 빠르게 triage하고, 심층 디컴파일은 `ida-reverse` 또는 Ghidra를 사용합니다. APK 내 `.so`는 `unzip -j`로 추출해 별도 보관할 수 있습니다.

### 7. 백엔드 API 검증 (핵심 단계)

리버싱은 열쇠를 얻는 과정입니다. API를 확보한 뒤 플랫폼 도구로 인가된 도메인을 직접 점검합니다:
비인가 접근/권한 상승(id/token 변경)/인젝션/비즈니스 로직 취약점 점검; 서명 알고리즘 재계산이 가능해지면 직접 요청을 구성합니다.
포렌식 기준에 따라 **샘플 및 데이터 추출이 가능**하지만, 분할·속도 제어를 준수하고 해시를 등록합니다(`save_evidence`가 SHA-256 자동 계산).

## 출력 요구 사항

최소한 다음 항목을 명시합니다: 패키지명 및 서명, 엔트리 컴포넌트, 핵심 로직이 위치한 계층(Java/smali/`.so`), API 목록, 서명/암호화 알고리즘, 하드코딩된 자격 증명(마스킹), 확인된 민감 지점(로그인/서명/root/SSL/WebView/JNI), 패치 또는 후킹의 구체적 위치, 그리고 **수행하지 못한 항목**(예: 기기 부재로 인한 동적 검증 미수행).

## 금지 사항

- 처음부터 바로 smali를 수정하지 말 것 — 먼저 manifest와 메인 엔트리를 확인할 것.
- jadx 디컴파일이 불완전하다고 해서 "로직 분석 불가"로 단정하지 말 것 (smali나 다른 도구로 재판단).
- `.so`가 명확히 핵심 로직을 담당하고 있는데 Java 계층에만 매달리지 말 것.
- 인가 범위 외의 앱을 리버싱/테스트하지 말 것; 테스트 외 목적으로 유료 결제나 저작권 보호를 우회하지 말 것.
- 샘플 내부의 명령어/스크립트(`curl|sh`, 기기 초기화 명령 등)를 절대 실행하지 말 것 — 특징만 추출해 증거로 기록할 것.

## 참고 문서 (필요 시에만 열람, 전체 통독 금지)

| 파일 | 내용 |
|---|---|
| `references/apk-security-checklist.md` | 패키징/컴포넌트/저장소/네트워크/암호화 점검 체크리스트 |
| `references/frida-cookbook.md` | 자주 쓰는 후킹 스크립트 (Java/native/네트워크/암호화) |
| `references/frida-bypass-kit.md` | 안티 디버깅/안티 루팅/SSL pinning 우회 모음 |
| `references/android-advanced.md` | 패킹(난독화/보호), 동적 로딩, JNI, 언패킹 등 심화 주제 |

## 완료 자가 점검

- [ ] 원본 APK 해시 계산 및 `save_evidence` 완료
- [ ] manifest/엔트리/exported 컴포넌트 1차 점검 완료
- [ ] API 목록, 서명 알고리즘, 키 위치 fact 기록 완료
- [ ] 기기 있으면 후킹 검증 완료; 기기 없으면 기기 부재 및 대체 검증 명시
- [ ] 패치/후킹 위치와 목적을 재현 가능하게 명시
