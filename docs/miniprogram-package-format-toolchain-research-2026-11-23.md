# 위챗 미니프로그램 패키지 형식 및 툴체인 심층 조사 (2026-11-23)

> 공개 저장소 소스 코드, 공식 문서, Issue 및 로컬 실측 결과를 기반으로 작성됨. 샘플은 공개 V1 패키지(339,952바이트)이며, 4.x 동작은 인가된 대상에서 재검증이 필요하다.

---

## 0. 결론 요약

### 패키지 형식
- 평문 `.wxapkg`는 커스텀 바이너리 컨테이너(zip 아님)이다: `0xBE` + 4B 예약 + 4B 인덱스 길이 + 4B 데이터 길이 + `0xED` + 4B 파일 수, 그 뒤로 인덱스 영역/데이터 영역이 이어진다.
- PC 위챗 3.x/4.x의 `__APP__.wxapkg`는 일반적으로 `V1MMWX` 래퍼를 가진다: PBKDF2-HMAC-SHA1(appid, "saltiest", 1000, 32) → AES-256-CBC(IV `"the iv: 16 bytes"`)로 앞 1024B 복호화; 나머지 바이트는 appid의 끝에서 두 번째 문자와 XOR.
- 2026-11 기준 신뢰할 만한 `V2MMWX`/`V3MMWX` 증거는 없다; 도구에 표시되는 V1-V4는 **패키지 콘텐츠 유형**을 의미하며 암호화 버전이 아니다. 이른바 V3 GCM은 신뢰할 수 없는 프로젝트에서만 보인다.
- Android/iOS 패키지는 보통 평문 `0xBE`이며 root/탈옥이 필요하다; macOS 3.8.0+는 보통 평문이고, <3.8.0은 AES-ECB + 말미 tag 방식이라 Frida로 키를 추출해야 한다.
- 개발자 도구 캐시는 안정적인 패키지 확보 경로가 아니다(런타임 파일 시스템/기초 라이브러리만 있고 완전한 비즈니스 패키지는 아님).

### 우선 처리해야 할 3가지 엔지니어링 리스크
1. **KillWxapkg v2.4.1 패키지 내부 경로 탐색(Path Traversal)**: `../evil_poc.txt` 파일명을 구성해 실측한 결과 출력 디렉터리 외부에 기록되었다. 언패킹 전 인덱스 파일명을 검증하거나 샌드박스에서 실행해야 한다.
2. **KillWxapkg 실패 시 exit 0 반환**: 오류를 로그에만 기록한다; 자동화 파이프라인에서는 종료 코드만 보지 말고 결과물(첫 바이트, app.json, 파일 수, WXML 비공백 비율)을 반드시 검증해야 한다.
3. **WXML 복원 시 바인딩 손실**: 실측에서 KillWxapkg는 `<view class="title"></view>`로 출력하여 `{{config.total}}`을 잃어버렸다; unveilr/wedecode는 유지한다. 보안 감사 시 파일 수만 확인해서는 안 된다.

---

## 1. 패키지 형식

### 1.1 평문 구조(빅 엔디안)

```
偏移 0    1B   0xBE
偏移 1    4B   info1（通常 0）
偏移 5    4B   indexInfoLength
偏移 9    4B   bodyInfoLength
偏移 13   1B   0xED
偏移 14   4B   fileCount
偏移 18   N    索引项
...            数据区
```

인덱스 항목:

```
uint32 nameLen
char   name[nameLen]   // UTF-8，通常 "/" 开头
uint32 offset
uint32 size
```

실측: `BE 00000000 000002D5 00052D0D ED 00000015`; indexLen=725, bodyLen=339213, fileCount=21; `14+725+339213=339952`; 첫 파일 offset=739=14+725(절대 오프셋).

호환 변형:
- `indexInfoLength`에 4B fileCount가 포함되지 않을 수 있음 → `14+indexLen+bodyLen==size`와 `18+indexLen+bodyLen==size`를 모두 시도한다.
- offset은 절대 오프셋 또는 데이터 영역 기준 상대 오프셋일 수 있음; 첫 파일 offset이 `14+indexLen`과 같은지로 판단한다.
- 데이터 영역이 중첩/재사용될 수 있음(여러 파일이 동일 데이터 구간 참조) → 연속 배치를 가정하지 않는다.
- 파일명이 `/`로 시작할 수 있으며 `__plugin__/`, `plugin-private://`, `__APP__/`를 포함할 수 있음; 디렉터리는 별도 등록되지 않는다.
- UTF-8; 구형 도구는 Windows에서 GBK로 변환할 수 있다.

최소 검증:

```python
assert data[0] == 0xBE and data[13] == 0xED
index_len = int.from_bytes(data[5:9], "big")
body_len  = int.from_bytes(data[9:13], "big")
assert len(data) in (14 + index_len + body_len, 18 + index_len + body_len)
```

### 1.2 V1MMWX 복호화

```
"V1MMWX" (6B)
AES-256-CBC 密文 1024B   # 明文前 1023B + 1B 填充
XOR 密文（剩余）
```

```python
key = PBKDF2-HMAC-SHA1(appid.encode(), b"saltiest", 1000, dklen=32)
iv  = b"the iv: 16 bytes"
head = AES-256-CBC-decrypt(key, iv, data[6:6+1024])[:1023]
xor_key = ord(appid[-2]) if len(appid) >= 2 else 0x66
tail = bytes(b ^ xor_key for b in data[6+1024:])
plain = head + tail
```

- appid는 미니프로그램 AppID(`wx`+16자리 hex)이며 **wxid가 아니다**; 잘못 입력하면 오류 없이 깨진 데이터만 나온다.
- 복호화 후 `plain[0]==0xBE`, `plain[13]==0xED`, `14+indexLen+bodyLen==len(plain)`을 검증한다.
- 암호화 파일은 보통 평문보다 7B 크다(6 magic + 1 패딩); 실측 339,952→339,959, 복호화 후 바이트 단위로 일치.
- 앞 1023B만 유효하고 마지막 1B는 패딩이므로 전체를 그대로 붙이면 안 된다.

### 1.3 경로(플랫폼별)

**Windows 3.x**
```
C:\Users\<user>\Documents\WeChat Files\Applet\<appid>\<version>\
  __APP__.wxapkg / __FULL__.wxapkg / __SUBCONTEXT__.wxapkg / _pages_xxx_.wxapkg / plugin.wxapkg
```
보통 V1MMWX; 폴더명이 곧 AppID; publicLib/publicTestLib는 기초 라이브러리이다.

**Windows 4.x(Radium)**
```
C:\Users\<user>\AppData\Roaming\Tencent\xwechat\radium\users\<userhash>\applet\packages\<appid>\<version>\
C:\Users\<user>\AppData\Roaming\Tencent\xwechat\radium\Applet\packages\<appid>\<version>\
C:\Users\<user>\AppData\Roaming\Tencent\WeChat\radium\Applet\packages\<appid>\<version>\
```
- `xwechat_files`는 채팅 파일 디렉터리이며 보통 wxapkg가 없다.
- 여전히 대부분 V1MMWX; 서브패키지는 온디맨드 다운로드되므로 진입하지 않은 페이지는 디스크에 저장되지 않는다.
- 두 곳의 radium 경로가 모두 존재할 수 있으므로 재귀 스캔이 필요하다.

**macOS**
```
~/Library/Containers/com.tencent.xinWeChat/Data/.wxapplet/packages/<appid>/<version>/__APP__.wxapkg   # 3.x
~/Library/Containers/com.tencent.xinWeChat/Data/Documents/app_data/radium/users/<hash>/applet/packages/<appid>/<version>/  # 4.x
~/Library/Containers/com.tencent.xinWeChat/Data/Documents/app_data/radium/Applet/packages/<appid>/<version>/
~/Library/Group Containers/5A4RE8SF68.com.tencent.xinWeChat/Library/Caches/xinWeChat/<hash>/WeApp/LocalCache/release/<appid>/<n>.wxapkg  # <3.8.0
```
- <3.8.0: 앞 1024B AES-ECB + 말미 `WAPkgEncryptedTagForMac`, Frida로 키 추출 필요.
- 3.8.0+: 대부분 평문; 4.x는 평문 또는 V1MMWX일 수 있으므로 파일 헤더를 확인해야 한다.

**Android**
```
/data/data/com.tencent.mm/MicroMsg/<userhash>/appbrand/pkg/*.wxapkg
/data/data/com.tencent.mm/MicroMsg/appbrand/pkg/general/*.wxapkg
/data/user/999/com.tencent.mm/MicroMsg/<userhash>/appbrand/pkg/
```
- root 또는 root 에뮬레이터 필요; 패키지명은 주로 숫자이며 AppID가 아니다; 보통 평문.
- Android 11+ 범위 지정 저장소(Scoped Storage)로 인해 `/sdcard/Android/data` 접근이 불가할 수 있으므로 `/data/data`를 우선 사용한다.

**iOS**
```
/var/mobile/Containers/Data/Application/<UUID>/Library/WechatPrivate/<hash>/WeApp/LocalCache/release/<appid>/<n>.wxapkg
```
- 탈옥 + OpenSSH/Filza; 폴더명이 곧 AppID; 보통 평문.

**기업용 위챗(WeCom)**
```
C:\Users\<user>\Documents\WXWork\<corp>\Applets\Applet\<version>\
```
버전 차이가 크므로 먼저 `*.wxapkg`를 재귀 검색한 뒤 헤더를 검사한다.

**개발자 도구**: "임의 미니프로그램을 열면 평문 wxapkg가 생성되는" 안정적인 경로는 존재하지 않는다; `WeappFileSystem`은 런타임 파일 시스템이고 `WeappVendor`는 프레임워크 코드이다.

### 1.4 패키지 유형 식별

| 파일/형태 | 의미 |
|---|---|
| `__APP__.wxapkg` | 메인 패키지(3.x/4.x) |
| `__FULL__.wxapkg` | 통합 패키지(메인 + 일부/전체 서브패키지, 일부 3.x 존재) |
| `__SUBCONTEXT__.wxapkg` | 서브 컨텍스트 패키지 |
| `_pages_<module>_.wxapkg` | 4.x 서브패키지(온디맨드 다운로드) |
| `_subpackages_xxx_.wxapkg` / `pages_subpkg.wxapkg` | 서브패키지 기타 명명 |
| `plugin.wxapkg` / `__PLUGINCODE__.wxapkg` | 플러그인 패키지 |
| `__plugin__/...` | 메인 패키지 내부 플러그인 가상 디렉터리 |
| `workers.js` | Worker 번들 |
| `game.js` / `game.json` | 미니게임 |
| `WA*` / `publicLib` | 기초 라이브러리/프레임워크 |

콘텐츠 유형 판별:
```
page-frame.html + common.app.js   -> APP_V4
page-frame.html                   -> APP_V1
common.app.js + app-wxss.js       -> APP_V3
common.app.js                     -> APP_SUBPACKAGE_V2
page-frame.js + app-wxss.js       -> APP_V2
page-frame.js                     -> APP_SUBPACKAGE_V1
game.js + app-config.json         -> GAME
plugin.json + appservice.js       -> APP_PLUGIN_V1
```

우선순위: `__APP__` > `__FULL__` > `__SUBCONTEXT__` > 기타 > `__PLUGINCODE__`; `appid+version` 기준으로 그룹화하여 `__APP__` + 동일 버전 전체 서브패키지를 사용한다.

### 1.5 app-config.json 주요 필드

- `entryPagePath`, `pages`, `page`(페이지별 window/usingComponents/component/renderer), `global`(window/tabBar/networkTimeout).
- `subPackages`/`subpackages`(root/pages/independent).
- `plugins`(provider/version/export/subpackage).
- `workers`, `lazyCodeLoading`, `componentFramework`(exparser/glass-easel), `renderer`(webview/skyline).
- `permission`, `requiredPrivateInfos`(개인정보 컴플라이언스 핵심).
- `tabBar.iconData`는 base64일 수 있으며 복원 시 이미지 파일로 저장해야 한다.

### 1.6 최신 동향

- **`__wxCodeSpace__` / glass-easel / Skyline**: `batchAddCompiledTemplate`가 WXML을 함수 체인으로 컴파일하므로 `$gwx`만 인식하는 도구는 실패하거나 플레이스홀더를 출력한다. 탐지 시 `partial`로 표시하고 신규 도구 또는 동적 디버깅을 사용한다.
- **코드 강화(난독화)**: 공식 `devtool-code-obfuscation`(문자열/속성/호출 난독화, 안티 디버깅); 상용 JSVMP/WASM/SM4. 강화 패키지도 언패킹 자체는 가능하나 핵심 로직은 동적 후킹/LLM 분석이 필요하며 완전 복원을 보장해서는 안 된다.
- **WASM**: `WXWebAssembly.instantiate`, `.wasm.br`은 brotli로 압축 해제; wabt/Ghidra/wasmtime 활용.
- **Source Map**: 공식적으로 정식 배포 패키지에는 미포함; 개발 버전이나 백엔드 `getDevSourceMap`에서만 존재할 수 있다. 패키지 내 `.map` 발견은 고가치 정보이다.

---

## 2. 도구 전체 현황

### 2.1 종합표

| 도구 | 버전 | 언어/라이선스 | 형태 | 결론 |
|---|---|---|---|---|
| Ackites/KillWxapkg | 2.4.1 | Go/MIT | CLI, Linux 자체 빌드 | 빠른 처리/폴백; 샌드박스 + 경로 사전 검증 + 결과물 검증 필수 |
| AnkioTomas/unveilr | 2.0.2 | TS/GPL-3.0 | CLI | **WXML 품질 기준선**; 원 저장소 404, 미러 포크 사용 |
| biggerstar/wedecode | 0.10.6 | TS/GPL-3.0+ | CLI/UI | **주 언패킹 도구**; 4.x/서브패키지 우수; npm 설치 가능 |
| wux1an/wxapkg | 2.0 GUI/1.5 CLI | Go+Vue/라이선스 없음 | GUI | 통합 제외 |
| 25smoking/Gwxapkg | 2.8.1 | Go/MIT | CLI | 감사 보조; WXML 바인딩 손실, AST 리네이밍 |
| Leslie-SSS/seeWxapkg | 2026-11 | Go+Node/MIT+GPL | Docker/HTTP | 서비스화 후보; 외부 인증 계층 필요 |
| RYF5584/wxapkg-dump | 1.0.0 | Rust/MIT | CLI/HTTP/MCP | 신규 형식 폴백; 구 V1 WXML 품질 낮음 |
| threecha/wxappUnpacker | 2026-08 | Node/GPL-3.0 | CLI | 대안/구형 형식 |
| wx-mp-mcp | 0.1.3 | Node/Apache-2.0 | MCP | **API/서명 분석**; 위챗 프로세스 비주입 |
| WMPFDebugger | 2026-10 | JS/GPL-2.0 | Frida+CDP | **실제 위챗 4.x 동적 분석 최우선** |
| miniprogram-automator | 0.13.0 | JS/MIT | DevTools SDK | 공식 동적 테스트 |
| wechat-devtools-mcp | 0.9.22 | Python/MIT | MCP | AI 기반 DevTools 제어 |
| wxmini-security-audit | 2026-04 | Python/README MIT | Agent Skill | 감사 파이프라인/규칙 참고 |
| miniapp-audit-skills | 2026-11 | Python/MIT | Agent Skills | 증거 계약/워크플로 참고 |
| gitleaks/semgrep/ast-grep | — | MIT/LGPL/MIT | CLI | 민감 정보/구조화 규칙 스캔 |

### 2.2 KillWxapkg v2.4.1 실측

- Linux 사전 빌드 바이너리 없음, `go build` 가능(이번 조사에서 amd64/arm64 정적 ELF 실측 완료, 11MB).
- **`-id` 필수**: 평문 패키지라도 미전달 시 도움말만 출력하고 exit 0 반환(README와 불일치).
- **`-in` 디렉터리 비재귀**: 반드시 버전 디렉터리를 전달해야 함; AppID 디렉터리 전달 시 "파일을 찾지 못함" 오류 발생.
- **오류 시 exit 0**: 잘못된 AppID 입력 시 깨진 파일을 먼저 기록한 뒤 "첫 마커 불일치" 오류 출력.
- **경로 탐색(Path Traversal)**: `../evil_poc.txt`가 출력 디렉터리 외부에 기록됨.
- **WXML 바인딩 손실**: goja로 `$gwx` 실행 시 `{{}}`/`wx:if`/`wx:for` 손실.
- **`-sensitive` 규칙 37개뿐**: 732개 규칙이 담긴 `800+规则.yml`은 참조되지 않음.
- **`-repack` 무결성 검증 존재**: 4.x/서브패키지 내용 수정 시 로드 실패.
- **`-hook` 구버전 전용**: 구 WMPF 8447-11275, Windows만 지원.

### 2.3 unveilr / wedecode

- unveilr: 경로에서 AppID 자동 인식, 복호화, AST 복원; 실측에서 `tax.wxml` 2,573B 바인딩 유지; `-f` 옵션은 WXML을 깨뜨릴 수 있음; vm2(critical 취약점) 의존으로 샌드박스 필수; `app.json`에서 `plugins` 항목 삭제.
- wedecode: npm 0.10.6, 4.x 지원(Issue #53); 실측 81개 파일, WXML 바인딩 유지; 각 페이지마다 컴포넌트 디렉터리 복제(26개 중복), `plugins: {}`; 서브패키지 페이지 JS가 `Page({data:{}})` 플레이스홀더로 나올 수 있음; vm2 의존으로 마찬가지로 샌드박스 필수.
- 둘 다 GPL-3.0: 독립 프로세스/컨테이너로 호출하여 폐쇄 소스 코드에 링크하지 않으며, 배포 시 라이선스/소스 제공 고지를 첨부해야 한다.

### 2.4 동적 분석/서비스화

- WMPFDebugger: Frida로 `WeChatAppEx`에 주입하여 CDP 노출; Windows 25715/25710/25558/..., Linux 25806/25665, macOS arm64 269136 지원; Node 22+ 필요.
- zhong-wechat-wmpf-debugger: Windows 원클릭 도구, 라이선스 없음, 내부에 GPL 포함.
- e0e1-wx / First / wxtap: Windows 워크스테이션 도구, 라이선스 없음/비공개 소스로 통합 불가.
- miniprogram-automator: 개발자 도구의 소스 프로젝트만 실행 가능하며 실제 위챗 프로세스에 연결 불가; 역컴파일 프로젝트는 `project.config.json`/`app.json` 수정 필요.
- seeWxapkg: Docker/HTTP, 50MiB/동시성 4/Node 60s/512MB 제한, 내장 인증 없음.

### 2.5 난독화 해제

- webcrack(MIT), synchrony(GPL), restringer(MIT), decode-js(GPL).
- 모두 신뢰할 수 없는 코드를 실행하므로 네트워크/자격 증명 없는 컨테이너에서 실행해야 하며, 원본 파일을 보존하고 결과물에 "기계 복원" 표시를 남겨야 한다.

---

## 3. 민감 정보 및 엔드포인트 추출

### 3.1 민감 항목

- 위챗: AppSecret(32자리 hex), AppID(`wx[0-9a-f]{16}`, 공개값), mchid/mchkey, session_key/openid/unionid.
- 클라우드 개발(CloudBase): `env`, `callFunction name`, `collection`, `cloudPath`.
- 지도: 텐센트 지도 6구간 키, 고덕(AMap)/바이두 32자리 hex + 컨텍스트.
- 모니터링: Bugly/MTA/Sentry DSN.
- 토큰: JWT, AES key/iv, CryptoJS.
- 클라우드 스토리지: 알리바바 `LTAI`, 텐센트 `AKID`, AWS `AKIA`, GCP `AIza`, 치니우(Qiniu) 40자리, STS/uploadToken.
- 도메인: 비공개 TLD, IP, `.local/.internal/.corp`, test/dev/staging/pre/uat.
- Webhook: 기업용 위챗/딩톡/페이슈(Lark)/Slack.
- PII: 휴대폰 번호/주민등록번호(신분증)/은행카드/이메일(마스킹 필수).

원칙: 정규식 + 컨텍스트 + 엔트로피 + 중복 제거; 고신뢰(AppSecret/결제 키/AKSK/개인키), 중·저신뢰(AppID/env/지도 키); 보고서에는 마스킹된 값과 `file:line`만 기록한다.

### 3.2 엔드포인트 패턴

```js
wx.request / wx.uploadFile / wx.downloadFile / wx.connectSocket
wx.cloud.callFunction / database().collection / uploadFile / downloadFile / getTempFileURL / deleteFile
wx.navigateToMiniProgram({appId,path,extraData})
requirePlugin('plugin://...')
uni.request / tt.request / my.request / swan.request
axios / fetch / $.ajax / new WebSocket
```

- 래퍼 계층(request.js/http.js/api.js)에서 `request.get('/api')`, `request({url})` 패턴을 식별해야 한다.
- `baseURL/apiHost/globalData.baseUrl/config.js` 상수를 추출해 경로와 결합한다.
- 동적 문자열 결합은 AST/상수 전파/LLM 분석이 필요하다.
- semgrep/ast-grep 규칙 예시는 원 조사 자료 참고; wxmini-security-audit의 `endpoint_extractor.py`가 가장 포괄적이다.

### 3.3 난독화 탐지

```python
obf = bool(re.search(r'_0x[0-9a-f]{4,6}', js)) and (
    'while (!![])' in js or 'while(!![])' in js or
    'debugger' in js or 'constructor("return this")' in js
)
```

---

## 4. 엔지니어링 파이프라인

```
수집/업로드(appid+version 그룹화, SHA-256)
  -> 헤더 감지(plain / V1MMWX / mac-legacy / unknown)
  -> 인덱스 사전 검증(.., 절대 경로, 드라이브 문자, UNC, NUL, 과도한 길이, 심볼릭 링크 거부)
  -> 복호화(V1MMWX / mac)
  -> 안전 언패킹(자체 parser + wedecode/unveilr/killwxapkg)
  -> 품질 게이트(app.json/pages/WXML 비공백 비율/플레이스홀더/JS 구문/서브패키지 완전성/신규 템플릿 표식)
  -> 정적 분석(gitleaks + semgrep/ast-grep + endpoint extractor + OSV)
  -> 선택적 난독화 해제(샌드박스)
  -> 보고서(JSON/SARIF/Markdown, 증거 file:line, 키 마스킹)
```

**품질 게이트 지표**:
- `app.json` 파싱 가능, `pages` 비어 있지 않음, `entryPagePath`가 pages에 포함.
- 각 페이지당 최소 1개의 비공백 `.wxml`/`.js`(정상 누락 허용).
- WXML 비공백 비율, 플레이스홀더 비율(`Generated by @unveilr`, 빈 `<block wx:if>`).
- JS `node --check`/Babel 파싱 통과.
- 서브패키지/컴포넌트 파일 완비 여부.
- `batchAddCompiledTemplate`/`__wxCodeSpace__` 탐지 시 → `partial`.

**manifest.json**: appid/version/source/packages(sha256/enc)/tool/status/warnings/wxml_nonempty_ratio.

**경로 보안**: 언패킹 전 name 검증; 해석된 `realpath`가 출력 루트 하위에 있어야 함; 중복/대소문자 충돌 거부; 파일 수 100k, 단일 파일명 1KB, 단일 파일 128MB, 총량 1GB 제한; 샌드박스 비-root/네트워크 차단/cap-drop/메모리/CPU/PID/타임아웃 적용.

**인코딩**: UTF-8(LANG/PYTHONUTF8), Windows chcp 65001; 원본 이름은 `name_map.json`에 보존.

**대용량 패키지**: 전체 패키지를 메모리에 읽지 말고 먼저 `--unpack-only`/`-fast`로 원본 추출 후 파싱; 동시성 2-4 제한.

---

## 5. 권장 툴체인

### 주 체인(Linux 정적 분석)
```
헤더 감지 -> 자체 인덱스 사전 검증/안전 언패킹 -> wedecode 0.10.6(주, 4.x)
-> unveilr 2.0.2(WXML 품질 교차 검증) -> 품질 게이트
-> gitleaks + semgrep/ast-grep + endpoint extractor
-> 선택적 난독화 해제 -> SARIF/JSON/Markdown
```

### 보조 체인
- KillWxapkg 2.4.1: 샌드박스 내 빠른 처리/원본 추출, 결과물 검증 필수.
- wxapkg-dump: 신규 형식/Skyline 폴백, 패키지별 검증.
- Gwxapkg `-fast`: 감사 보조.
- threecha/wxappUnpacker: 구형 형식.

### 동적 체인
```
Windows VM: 위챗 4.x + WMPFDebugger(또는 zhong) + mitmproxy + Proxifier + wx-mp-mcp
DevTools: 역컴파일 프로젝트 + miniprogram-automator + wechat-devtools-mcp
Android: root 에뮬레이터 + Frida + r0capture + mitmproxy
```

### 역할 분담
| 요구사항 | 선택 |
|---|---|
| 소스 가독성 | unveilr 2.0.2 |
| Linux/배치/4.x | wedecode 0.10.6 |
| 서비스화 | seeWxapkg |
| 신규 형식 폴백 | wxapkg-dump |
| 빠른 원본 파일 추출 | KillWxapkg(샌드박스) |
| 실제 위챗 동적 분석 | WMPFDebugger |
| DevTools 자동화 | miniprogram-automator |
| API/서명 분석 | wx-mp-mcp |
| 민감 정보 스캔 | gitleaks + semgrep/ast-grep |
| 난독화 해제 | webcrack + synchrony/decode-js(샌드박스) |

---

## 6. Linux 배포

- 방안 A: seeWxapkg Docker(전면 TLS/인증/속도 제한; Worker 네트워크 격리).
- 방안 B: 자체 멀티 도구 컨테이너(node:22-bookworm + wedecode + unveilr 소스 빌드 + KillWxapkg COPY; `--network=none --read-only --tmpfs --memory --cpus --pids-limit --cap-drop=ALL --security-opt=no-new-privileges`).
- 방안 C: Windows/Android 동적 분석 VM(스냅샷 롤백, 테스트 계정, 플랫폼으로 터널링).
- 인코딩/리소스 기준선: UTF-8, ulimit, appid/version별 출력 격리, 도구 버전/해시/명령줄/로그/품질 지표 기록.

---

## 7. 알려진 함정(주요 목록)

1. KillWxapkg `-id` 필수, 미전달 시 exit 0.
2. `-in` 디렉터리 비재귀, 반드시 버전 디렉터리 지정.
3. 패키지 내부 경로 탐색 취약점(실측 확인).
4. 오류 시 exit 0 반환, 결과물 검증 필수.
5. WXML 바인딩 손실로 보안 감사 시 로직 누락 발생.
6. `-sensitive` 규칙이 37개뿐이므로 의존 금지.
7. `-sensitive` 출력이 CWD에 생성되며 JSONL 노이즈가 많음.
8. `-repack` 무결성 검증으로 내용 수정 시 로드 실패.
9. `-hook` 구식이며 구 WMPF만 지원.
10. Linux 사전 빌드 바이너리 없음.
11. unveilr 원 저장소 404 및 npm 삭제됨, 미러 포크 사용 필요.
12. unveilr `-f` 옵션이 WXML을 깨뜨릴 수 있음.
13. unveilr/wedecode의 vm2 critical 취약점, 샌드박스 필수.
14. unveilr/wedecode GPL-3.0 라이선스, 독립 프로세스로 호출.
15. wedecode 컴포넌트 디렉터리 중복 복제로 결과물 비대화.
16. wedecode `plugins: {}` 출력으로 플러그인 설정 손실.
17. wedecode 서브패키지 페이지 JS가 플레이스홀더로 나올 수 있음.
18. wux1an v2는 CLI 없음, 라이선스 없음, 4.x scan 시 panic.
19. wxapkg-dump 구 V1 WXML 품질 낮음, exit 0 반환.
20. wxapkg-dump 원격 다운로드 기능은 계정/ToS 이슈가 있어 비활성화.
21. Gwxapkg AST 리네이밍이 원본 충실도에 영향을 주므로 `-fast` 사용.
22. Gwxapkg는 `project.config.json` 대신 `project.json` 출력.
23. seeWxapkg 인증 없음, 50MiB/동시성 4/60s/512MB 제한.
24. seeWxapkg 독립 서브패키지가 `partial`로 나올 수 있음.
25. UnpackMiniApp 비공개 소스/CLI 없음/4.x 불안정.
26. pc/mac decrypt 도구 라이선스 없음/구식, 참고용으로만 사용.
27. WeChat-lm 신뢰 불가(PyPI 404, V3 GCM 불일치).
28. WeChatOpenDevTools-Python 구버전 3.9.x 전용.
29. WMPFDebugger GPL-2.0, Frida 사용 시 계정 제재 리스크.
30. zhong/First/e0e1-wx 라이선스 없음, 통합 불가.
31. WeChat-H5-DevTools 비상업 라이선스.
32. DevTools는 소스 프로젝트만 실행 가능, 역컴파일 프로젝트는 설정 수정 필요.
33. AppID는 wxid가 아님.
34. 복호화 후 첫 바이트/인덱스 길이 검증 필수.
35. 인덱스 길이/offset 변형 존재.
36. 데이터 영역 중첩 가능.
37. 경로 탐색/zip-slip 대응: 모든 패키지 내부 파일명을 신뢰하지 않음.
38. UTF-8/GBK, Windows 예약어/긴 경로 주의.
39. 대용량 패키지 OOM 방지를 위해 동시성/메모리 제한.
40. 서브패키지는 온디맨드 다운로드되므로 미진입 페이지는 디스크에 없음.
41. 플러그인은 온디맨드 로드되며 설정이 도구에 의해 삭제될 수 있음.
42. `__wxCodeSpace__` 신규 템플릿에서 기존 도구 실패.
43. 코드 강화/JSVMP/WASM은 정적 분석 한계 존재.
44. Source Map은 정식 배포 패키지에 미포함.
45. 난독화 해제는 신뢰할 수 없는 코드를 실행하므로 샌드박스 필수.
46. GPL/AGPL 라이선스 격리.
47. 무라이선스 도구는 상용 활용 전 법무 검토 필요.
48. 위챗이 시스템 프록시를 무시할 수 있으므로 Proxifier 프로세스 규칙 사용.
49. 클라우드 함수 호출은 부작용이 있을 수 있으므로 읽기 전용/테스트 환경/속도 제한 준수.

---

## 8. 실측 기록

| 테스트 | 결과 |
|---|---|
| 평문 헤더 파싱 | `0xBE...0xED`, `14+725+339213=339952`, 절대 offset, 인덱스에 fileCount 포함 |
| V1MMWX 암호화→KillWxapkg 복호화 | 339,952→339,959, 바이트 단위 완전 일치 |
| unveilr 자동 AppID | 경로에서 `wx1234567890abcdef` 식별, 복호화 성공 |
| wedecode 자동 복호화 | 81개 파일 출력 |
| KillWxapkg 평문 `-id` 미지정 | 도움말만 출력, exit 0 |
| KillWxapkg `-in` AppID 디렉터리 | 파일 미발견(비재귀) |
| KillWxapkg 잘못된 AppID | 깨진 파일 선기록 후 첫 마커 오류 출력, exit 0 |
| KillWxapkg 경로 탐색 | `../evil_poc.txt`가 출력 디렉터리 외부에 기록됨 |
| KillWxapkg `-sensitive` | 37개 규칙; 샘플에서 wechat_appid 3건 탐지 |
| WXML 품질 | KillWxapkg 1,632B 바인딩 손실; Gwxapkg 1,574B 바인딩 손실; unveilr/wedecode 2,573B 유지 |
| wedecode 구조 | 26개 중복 컴포넌트 디렉터리 |
| wxapkg-dump | `tax.wxml` 79B 빈 껍데기, 경고 출력 후 exit 0 |
| 출력 파일 수 | KillWxapkg 80, unveilr 81, wedecode 81 |
| 출력 크기 | KillWxapkg 715K, unveilr 595K, wedecode 337K |

샘플은 2020년 구형 형식이다; 4.x에 대해서는 인가된 대상에서 `appservice.app.js`, `webview.app.js`, `batchAddCompiledTemplate`, 서브패키지 페이지 JS 플레이스홀더를 재검증해야 한다.

---

## 9. 최종 권고

**정적 주 체인은 wedecode + unveilr 교차 검증을 사용하고, KillWxapkg는 샌드박스 내 빠른 폴백 용도로만 사용한다; 서비스화는 seeWxapkg, 신규 형식은 wxapkg-dump, 동적 분석은 WMPFDebugger/zhong + miniprogram-automator/wechat-devtools-mcp, API/서명은 wx-mp-mcp, 스캔은 gitleaks + semgrep/ast-grep을 적용한다; 모든 GPL/무라이선스 도구는 외부 프로세스로 격리하고, 모든 패키지 내부 파일명은 신뢰할 수 없는 입력으로 간주하여 사전 검증 후 언패킹한다.**
