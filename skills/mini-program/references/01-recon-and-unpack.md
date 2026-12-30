# 01 · 정보 수집 및 패키지 추출·언패킹

## 패키지 추출 경로

### Windows 위챗 3.x
```
C:\Users\<user>\Documents\WeChat Files\Applet\<appid>\<version>\
  __APP__.wxapkg        # 메인 패키지
  __FULL__.wxapkg       # 전체 패키지 (일부 캐시에 존재)
  __SUBCONTEXT__.wxapkg # 서브 컨텍스트
  _pages_xxx_.wxapkg    # 서브 패키지
  plugin.wxapkg         # 플러그인
```
- 보통 `V1MMWX`로 암호화되어 있으며 폴더명이 곧 AppID입니다.
- `publicLib`/`publicTestLib`는 기초 라이브러리이며 비즈니스 코드가 아닙니다.

### Windows 위챗 4.x (Radium)
```
C:\Users\<user>\AppData\Roaming\Tencent\xwechat\radium\users\<hash>\applet\packages\<appid>\<version>\
C:\Users\<user>\AppData\Roaming\Tencent\xwechat\radium\Applet\packages\<appid>\<version>\
C:\Users\<user>\AppData\Roaming\Tencent\WeChat\radium\Applet\packages\<appid>\<version>\
```
- `xwechat_files`는 채팅 파일 디렉터리이며 보통 wxapkg가 들어있지 않습니다.
- 여전히 대부분 `V1MMWX` 암호화가 적용되어 있습니다. 서브 패키지는 온디맨드로 다운로드되므로 **방문하지 않은 페이지는 디스크에 저장되지 않습니다** — 테스트 전에 먼저 대상 페이지들을 탐색해 두어야 합니다.
- 두 radium 경로가 모두 존재할 수 있으므로 재귀적으로 스캔해야 합니다.

### macOS
```
~/Library/Containers/com.tencent.xinWeChat/Data/.wxapplet/packages/<appid>/<version>/__APP__.wxapkg  # 3.x
~/Library/Containers/com.tencent.xinWeChat/Data/Documents/app_data/radium/users/<hash>/applet/packages/<appid>/<version>/  # 4.x
~/Library/Containers/com.tencent.xinWeChat/Data/Documents/app_data/radium/Applet/packages/<appid>/<version>/
```
- 3.8.0+ 버전은 대부분 평문이며, 3.8.0 미만은 AES-ECB + 말미 `WAPkgEncryptedTagForMac` 구조로 Frida를 통해 키를 추출해야 합니다. 4.x는 파일 헤더를 확인합니다.

### Android
```
/data/data/com.tencent.mm/MicroMsg/<hash>/appbrand/pkg/*.wxapkg
/data/data/com.tencent.mm/MicroMsg/appbrand/pkg/general/*.wxapkg
/data/user/999/com.tencent.mm/MicroMsg/<hash>/appbrand/pkg/
```
- 루팅 기기 또는 루팅 에뮬레이터가 필요합니다. 패키지 파일명은 대부분 숫자로 되어 있어 AppID가 아니며, 보통 평문입니다.

### iOS
```
/var/mobile/Containers/Data/Application/<UUID>/Library/WechatPrivate/<hash>/WeApp/LocalCache/release/<appid>/<n>.wxapkg
```
- 탈옥이 필요하며 폴더명이 곧 AppID이고 보통 평문입니다.

### 위챗 개발자 도구
"임의의 미니프로그램을 열면 평문 wxapkg가 생성되는" 안정적인 경로는 존재하지 않습니다. `WeappFileSystem`은 런타임 파일시스템이고 `WeappVendor`는 프레임워크 코드입니다.

## AppID

- 형식: `wx` + 16자리 소문자 16진수.
- PC/macOS/iOS: `packages/<appid>/<version>` 폴더명.
- Android: 파일명이 AppID가 아니므로 "상세 정보"/패킷 캡처/설정 파일 연계를 통해 확인합니다.
- **`wxid_...`는 위챗 계정 ID이지 AppID가 아닙니다** — 잘못 입력하면 깨진 데이터만 출력됩니다.

## 패키지 포맷 (평문)

```
0xBE + u32 info1 + u32 indexLen + u32 bodyLen + 0xED + u32 fileCount
+ entries(nameLen + name + offset + size) + data
```
호환성 주의사항:
- `indexLen`에 4바이트 fileCount가 포함되거나 제외될 수 있음 → `14+indexLen+bodyLen` 또는 `18+indexLen+bodyLen`.
- offset은 절대 오프셋이거나 데이터 영역 기준 상대 오프셋일 수 있으므로 첫 번째 파일의 offset으로 판단합니다.
- 데이터 영역이 겹칠 수 있으므로 연속 배치로 가정하지 않습니다.
- 파일명이 `/`로 시작하거나 `__plugin__/`, `plugin-private://`를 포함할 수 있습니다.

## V1MMWX 복호화

```python
key = PBKDF2-HMAC-SHA1(appid, b"saltiest", 1000, 32)
head = AES-256-CBC-decrypt(key, IV=b"the iv: 16 bytes", data[6:1030])[:1023]
xor = ord(appid[-2])
plain = head + bytes(b ^ xor for b in data[1030:])
```
복호화 후 `plain[0]==0xBE`, `plain[13]==0xED` 및 길이 정합성을 검증합니다.

## 언패킹 도구 단계

1. **자체 안전 추출기**: `scripts/wxapkg_safe.py` — 인덱스 사전 검증, `../`/절대 경로/UNC/NUL 거부, 안전 추출. 디컴파일이 실패하더라도 JS/JSON 감사가 가능합니다.
2. **wedecode** (설치된 경우): 4.x/서브 패키지 지원이 가장 우수하며 WXML 바인딩이 잘 보존됩니다.
3. **unveilr** (`UNVEILR_DIR` 설정 시): WXML 품질 교차 검증용.
4. **KillWxapkg** (폴백): 빠르고 MIT 라이선스이지만 WXML에서 `{{}}/wx:if/wx:for`가 누락될 수 있고 실패해도 exit 0을 반환할 수 있으므로 반드시 산출물을 확인해야 합니다.

## 품질 게이트

- `app.json/app-config.json` 파싱 가능 여부 및 `pages` 비어 있지 않음 확인.
- WXML 비어 있지 않은 비율, 바인딩 비율(`{{`), 플레이스홀더 비율.
- JS 비어 있지 않은 비율, `Page({data:{}})` 플레이스홀더 비율.
- `batchAddCompiledTemplate`/`__wxCodeSpace__` 감지 시 → `partial` 판정.
- 품질이 `partial`인 경우 WXML 로직이 누락되었을 수 있으므로 동적 검증으로 우선 보완합니다.

## 주요 실패 원인

| 현상 | 원인 |
|---|---|
| 깨진 문자 출력 / 시작 마커 오류 | AppID 오류 (wxid 사용 또는 대소문자 오류) |
| 파일을 전혀 찾지 못함 | `-in`에 버전 디렉터리가 아닌 AppID 디렉터리를 전달함 (KillWxapkg는 재귀 탐색 안 함) |
| 파일 수가 0 | 인덱스 길이 변형 / offset 기준 불일치 |
| 경로 탐색 경고 | 패키지 내 파일명에 `../` 포함 (신뢰할 수 없는 패키지) |
| WXML 빈 껍데기 | 신규 템플릿 / 도구 복원 한계 / 서브 패키지 미다운로드 |
| 플러그인 설정 누락 | 일부 도구가 `plugins` 항목을 삭제하므로 `app-config.json` 또는 플러그인 패키지에서 복구 필요 |
