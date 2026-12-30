# Android 고급 리버싱 참고서

> Native SO 분석, Frida 고급 활용, SSL Pinning 우회, 루팅 탐지 대응, 패커/언패킹, Flutter/React Native 리버싱을 다룹니다.

---

## Native SO 리버싱

### 분석 절차

```text
1. APK에서 .so 파일 추출
   unzip app.apk lib/arm64-v8a/*.so -d extracted/

2. 아키텍처 및 기본 정보 확인
   file libxxx.so
   rabin2 -I libxxx.so

3. JNI 엔트리 포인트 탐색
   - JNI_OnLoad 검색 (동적 등록)
   - Java_com_xxx_yyy 검색 (정적 등록)
   - nm -D libxxx.so | grep -i java

4. IDA/Ghidra 로드 및 분석
   - JNI 헤더 파일 임포트 (jni.h 타입)
   - JNIEnv* 파라미터 타입 지정
   - RegisterNatives 호출 탐색 (동적 등록 함수 테이블)

5. 핵심 로직 위치 파악
   - Java 계층의 native 메서드명에서 역추적
   - 문자열(키, URL, 오류 메시지)의 교차 참조(Xref) 추적
   - 암호화 라이브러리 함수(AES/MD5/SHA) 호출 추적
```

### JNI 함수 등록

```c
// 정적 등록: 함수명 = Java_패키지명_클래스명_메서드명
JNIEXPORT jstring JNICALL Java_com_example_app_Security_getSign(
    JNIEnv *env, jobject thiz, jstring input) { ... }

// 동적 등록: JNI_OnLoad 내부에서 RegisterNatives 호출
static JNINativeMethod methods[] = {
    {"getSign", "(Ljava/lang/String;)Ljava/lang/String;", (void*)native_getSign},
};

JNIEXPORT jint JNI_OnLoad(JavaVM *vm, void *reserved) {
    JNIEnv *env;
    vm->GetEnv((void**)&env, JNI_VERSION_1_6);
    jclass clazz = env->FindClass("com/example/app/Security");
    env->RegisterNatives(clazz, methods, sizeof(methods)/sizeof(methods[0]));
    return JNI_VERSION_1_6;
}
```

### IDA에서 JNI 분석 팁

```text
1. JNI 타입 라이브러리 임포트
   File → Load File → Parse C Header → jni.h

2. 첫 번째 파라미터를 JNIEnv*로 지정
   파라미터 우클릭 → Set type → JNIEnv*
   이렇게 하면 env->FindClass / env->GetMethodID 등의 호출이 자동 인식됨

3. RegisterNatives 찾기
   JNIEnv vtable offset 0x35C (ARM64)에 대한 호출 검색
   → 세 번째 파라미터가 JNINativeMethod 배열
   → 배열에서 모든 native 함수 주소 추출
```

---

## Frida 고급 활용

### Native 함수 후킹

```javascript
// libc 함수 후킹
Interceptor.attach(Module.findExportByName("libc.so", "open"), {
    onEnter: function(args) {
        this.path = args[0].readUtf8String();
        console.log("[open] " + this.path);
    },
    onLeave: function(retval) {
        if (this.path.includes("su") || this.path.includes("magisk")) {
            console.log("[open] Blocked root check: " + this.path);
            retval.replace(-1);  // 실패 반환
        }
    }
});

// 사용자 정의 SO 내 함수 후킹
var base = Module.findBaseAddress("libsecurity.so");
var targetFunc = base.add(0x1234);  // 오프셋 주소
Interceptor.attach(targetFunc, {
    onEnter: function(args) {
        console.log("arg0: " + args[0].readUtf8String());
    },
    onLeave: function(retval) {
        console.log("return: " + retval.readUtf8String());
    }
});
```

### Java 메서드 후킹

```javascript
Java.perform(function() {
    // 인스턴스 메서드 후킹
    var Security = Java.use("com.example.app.Security");
    Security.getSign.implementation = function(input) {
        console.log("[getSign] input: " + input);
        var result = this.getSign(input);  // 원본 메서드 호출
        console.log("[getSign] output: " + result);
        return result;
    };

    // 생성자 후킹
    Security.$init.overload('java.lang.String').implementation = function(key) {
        console.log("[Security.<init>] key: " + key);
        this.$init(key);
    };

    // 오버로드된 메서드 후킹
    Security.encrypt.overload('java.lang.String', 'int').implementation = function(data, mode) {
        console.log("[encrypt] data=" + data + " mode=" + mode);
        return this.encrypt(data, mode);
    };
});
```

### 메모리 검색 및 수정

```javascript
// 메모리 내 문자열 검색
Process.enumerateModules().forEach(function(module) {
    if (module.name === "libtarget.so") {
        Memory.scan(module.base, module.size, "48 65 6C 6C 6F", {  // "Hello"
            onMatch: function(address, size) {
                console.log("Found at: " + address);
            }
        });
    }
});

// 메모리 수정 (명령어 패치)
var addr = Module.findBaseAddress("libsecurity.so").add(0x5678);
Memory.patchCode(addr, 4, function(code) {
    var writer = new Arm64Writer(code, {pc: addr});
    writer.putNop();  // NOP으로 대체
    writer.flush();
});
```

---

## SSL Pinning 우회

### 범용 방식 (권장)

```javascript
// Frida 범용 SSL Pinning 우회
// 출처: https://github.com/0xCD4/SSL-bypass
Java.perform(function() {
    // 1. TrustManager 우회
    var TrustManager = Java.registerClass({
        name: 'com.custom.TrustManager',
        implements: [Java.use('javax.net.ssl.X509TrustManager')],
        methods: {
            checkClientTrusted: function(chain, authType) {},
            checkServerTrusted: function(chain, authType) {},
            getAcceptedIssuers: function() { return []; }
        }
    });

    // 2. SSLContext 교체
    var SSLContext = Java.use('javax.net.ssl.SSLContext');
    var sslContext = SSLContext.getInstance("TLS");
    sslContext.init(null, [TrustManager.$new()], null);

    // 3. OkHttp CertificatePinner 우회
    try {
        var CertificatePinner = Java.use('okhttp3.CertificatePinner');
        CertificatePinner.check.overload('java.lang.String', 'java.util.List').implementation = function() {};
    } catch(e) {}
});
```

### 프레임워크별 우회

| 프레임워크 | 우회 방법 |
|------|---------|
| OkHttp3 | `CertificatePinner.check`를 후킹하여 빈 동작 반환 |
| Retrofit | OkHttp와 동일 (내부적으로 OkHttp 사용) |
| Volley | `HurlStack`의 SSL 팩토리 후킹 |
| Flutter | `dart:io`의 `SecurityContext` 후킹 (전용 스크립트 필요) |
| React Native | `OkHttpClientProvider` 후킹 |
| WebView | `WebViewClient.onReceivedSslError` 후킹 |

### Flutter 전용

```javascript
// Flutter SSL Pinning 우회 (ssl_verify_peer_cert 함수 탐색 필요)
var flutter_lib = Module.findBaseAddress("libflutter.so");
// ssl_verify_peer_cert 시그니처 패턴 검색
var pattern = "FF 03 05 D1 FD 7B 0F A9";  // ARM64 시그니처
Memory.scan(flutter_lib, Module.findModuleByName("libflutter.so").size, pattern, {
    onMatch: function(address) {
        Interceptor.replace(address, new NativeCallback(function() {
            return 0;  // 성공 반환
        }, 'int', []));
    }
});
```

---

## 루팅 탐지 우회

### 주요 탐지 방식

| 탐지 방식 | 우회 방법 |
|---------|---------|
| `/system/app/Superuser.apk` 확인 | `File.exists()` 후킹하여 false 반환 |
| `su` 명령어 확인 | `Runtime.exec()` 후킹하여 su 호출 차단 |
| `/proc/self/mounts` 확인 | 파일 읽기 후킹하여 magisk 관련 항목 필터링 |
| SafetyNet/Play Integrity | Magisk Hide / Zygisk + Shamiko |
| Magisk 패키지명 확인 | Magisk 패키지명 무작위화 |
| `/data/adb/` 확인 | `opendir`/`access` 후킹 |

### Frida 범용 루팅 우회

```javascript
Java.perform(function() {
    // File.exists 후킹
    var File = Java.use("java.io.File");
    File.exists.implementation = function() {
        var path = this.getAbsolutePath();
        var blacklist = ["su", "Superuser", "magisk", "busybox", "xposed"];
        for (var i = 0; i < blacklist.length; i++) {
            if (path.toLowerCase().includes(blacklist[i])) {
                return false;
            }
        }
        return this.exists();
    };

    // System.getProperty 후킹
    var System = Java.use("java.lang.System");
    System.getProperty.overload('java.lang.String').implementation = function(key) {
        if (key === "ro.debuggable" || key === "ro.secure") {
            return "1";
        }
        return this.getProperty(key);
    };
});
```

---

## 패커/보호 솔루션 식별 및 언패킹

### 주요 패커 벤더

| 패커 | 식별 특징 | 언패킹 방법 |
|------|---------|---------|
| 360 Jiagu (360 加固) | `libjiagu.so`, `com.stub.StubApp` | FART / Frida dump dex |
| Tencent Legu (腾讯乐固) | `libshell*.so`, `com.tencent.StubShell` | FART / BlackDex |
| Bangcle (梆梆加固) | `libDexHelper.so`, `com.secneo.apkwrapper` | FART |
| Ijiami (爱加密) | `libexec.so`, `s.h.e.l.l` | Frida dump |
| NetEase Yidun (网易易盾) | `libnesec.so` | Frida dump |
| Naga (娜迦) | `libnaga.so` | Frida dump |

### 범용 언패킹 방법

```text
방법 1: FART (ART 환경 언패킹)
- FART ROM 플래싱 또는 Frida 버전 FART 사용
- 모든 ClassLoader가 로드한 dex를 자동 덤프

방법 2: Frida DEX Dump
- frida -U -f com.target.app -l dex_dump.js
- DexFile::OpenMemory 지점을 후킹하여 메모리 내 dex 덤프

방법 3: BlackDex
- 루팅 불필요 언패킹 도구
- BlackDex APK를 직접 설치하고 대상 앱을 선택하여 언패킹

방법 4: 수동 덤프
- Frida로 모든 ClassLoader 열거
- 앱의 ClassLoader 탐색 → DexFile 객체 획득
- dex 메모리 영역을 읽어 저장
```

### Frida DEX Dump 스크립트

```javascript
Java.perform(function() {
    Java.enumerateClassLoaders({
        onMatch: function(loader) {
            try {
                var dexFiles = loader.getDexFileList();
                console.log("ClassLoader: " + loader);
                console.log("  DEX files: " + dexFiles);
            } catch(e) {}
        },
        onComplete: function() {}
    });
});
```

---

## React Native / Flutter 리버싱

### React Native

```text
1. APK 압축 해제 → assets/index.android.bundle (JS 코드)
2. JS 포맷팅 → API 주소, 키, 서명 로직 검색
3. Hermes 바이트코드(.hbc 파일)가 있는 경우 → hermes-dec로 디컴파일
4. 후킹: Frida로 Java 계층의 ReactBridge 후킹
```

### Flutter

```text
1. Flutter 코드는 libapp.so (Dart AOT)로 컴파일됨
2. Dart 소스로 직접 디컴파일 불가
3. 분석 방법:
   - reFlutter 도구: libflutter.so 패치로 snapshot 확보
   - Doldrums: Dart snapshot 파싱으로 클래스/함수 정보 복원
   - Frida로 libflutter.so 내 핵심 함수 후킹
4. 네트워크 분석: Flutter는 시스템 프록시를 따르지 않으므로 SSL 별도 처리 필요
```

---

## 도구 빠른 참조

| 도구 | 용도 | 설치 |
|------|------|------|
| jadx | Java 디컴파일 | bootstrap에 포함됨 |
| apktool | 언패킹/리패키징 | bootstrap에 포함됨 |
| Frida | 동적 후킹 | `pip install frida-tools` |
| Objection | Frida 래퍼 (사용 편리) | `pip install objection` |
| MobSF | 자동화 모바일 보안 분석 | Docker 배포 |
| BlackDex | 무루팅 언패킹 | APK 설치 |
| FART | ART 언패킹 | ROM 플래싱 또는 Frida 버전 |
| hermes-dec | Hermes 바이트코드 디컴파일 | npm 설치 |
| reFlutter | Flutter 리버싱 보조 | pip 설치 |
| Magisk + Shamiko | 루팅 숨김 | 플래싱 |

---

## 참고 리소스

| 리소스 | 설명 | 링크 |
|------|------|------|
| OWASP MASTG | 모바일 보안 테스트 가이드 | https://mas.owasp.org/ |
| FridaBypassKit | 범용 우회 프레임워크 | https://github.com/okankurtuluss/FridaBypassKit |
| SSL-bypass | 범용 SSL Pinning 우회 | https://github.com/0xCD4/SSL-bypass |
| awesome-frida | Frida 리소스 모음 | https://github.com/dweinstein/awesome-frida |
| Android Security Awesome | Android 보안 리소스 | https://github.com/ashishb/android-security-awesome |
