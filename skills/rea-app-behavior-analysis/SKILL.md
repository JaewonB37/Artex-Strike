---
name: rea-app-behavior-analysis
description: "대상 App의 런타임 행위를 관찰해야 할 때 사용——프로세스/파일/네트워크/호출 행위, 동적 Hook 및 인스트루멘테이션, Android/iOS App 실행 관찰, Electron/브라우저 JS 런타임 행위, 데스크톱 프로세스 행위, 그리고 「정적 결론」과 「런타임 사실」의 대조 검증. frida/objection 동적 인스트루멘테이션, 트래픽 캡처(플랫폼 traffic/mitmproxy), 프로세스 및 시스템 콜 관찰(strace/gdb), 브라우저 및 Electron 런타임 관찰(playwright-cli/--inspect)을 포괄한다. 정적 분석으로 설명할 수 없는 문제(실제 분기, 키의 런타임 값, 도메인 실제 호출)는 추측하지 말고 반드시 본 스킬로 런타임 사실을 확보한다."
tags:
  cwe: [CWE-321, CWE-312, CWE-295, CWE-798]
  attack: [T1059, T1120, T1518, T1409]
  class: [mobile, dynamic-analysis, runtime, reverse]
---

# App 행위 분석 · rea 방법론 번역

> **출처**: 본 스킬의 방법론은 [morluto/rea](https://github.com/morluto/rea)
> (MIT License)의 `reverse-engineer-anything` 스킬 및
> `references/runtime-observation.md`(업스트림 커밋 eac728f39d5daa45654ba29363b13fe45a383973)를
> 번역·적용한 것이다. 방법론과 도구 체인 매핑만 수행하며 rea 코드는 가져오지 않는다.
> 업스트림 원문 미러는 `references/upstream/`에 있으며, `scripts/sync-rea-skills.sh`가
> pin 버전에 따라 유지·관리한다.

## 트리거 조건

**본 스킬 사용**: 정적 분해(`rea-binary-reversing` / `binary-mobile-reversing`)로 답할 수 없고
반드시 런타임 사실을 확인해야 하는 문제——특정 분기가 실제로 어느 쪽으로 실행되는지,
서명/키의 런타임 값, App이 실제로 호출하는 도메인/API, root/인증서 검증 우회 방법,
Electron/브라우저 페이지의 JS 행위, 프로세스가 어떤 파일을 쓰고 어떤 포트에 연결하는지,
그리고 「정적 분석에서는 X를 한다고 함」의 진위 검증.

**본 스킬 미사용**: 순수 정적 분석으로 답할 수 있는 문제(문자열, 익스포트 테이블, 상수).
디바이스/실행 환경이 없는 경우 「디바이스 필요/실행 환경 필요」를 명시한 뒤 정적 분석 + 트래픽 시뮬레이션 경로로 복귀한다.

## 플랫폼 연계

| 시나리오 | 플랫폼 기능 |
|---|---|
| 트래픽 행위 | 플랫폼 트래픽 캡처(`traffic_*`, 기본 활성) 또는 mitmproxy; 캡처된 API는 `insert_assets`에 등록 |
| 런타임 증거 | 핵심 출력(hook 로그, strace 발췌, 패킷 캡처 파일) → `save_evidence`에 보관 |
| 행위 결론 | `record_fact`(관찰 환경 명시: 디바이스/프로세스/인젝션 방식/시간 창) |
| 백그라운드 장기 관찰 | 장시간 인스트루멘테이션/트래픽 캡처 → `job_start` 백그라운드 작업 |
| 정적↔동적 대조 | `rea-binary-reversing` 결론과 상호 연결: 동일 행위에 대해 양측 각각 fact 1건씩 기록 |

## 핵심 규율(rea 번역)

1. **실행 주체를 관찰하라**: 먼저 실행 주체가 어느 프로세스/페이지/디바이스인지 확인하고(adb에서는 멀티 프로세스,
   브라우저에서는 service worker일 수 있음) 관찰면을 붙인다——잘못된 프로세스에 붙이면 전부 노이즈다.
2. **런타임 관찰은 사실, 정적 해석은 추론**: `loadUrl("https://x")`를 hook으로 포착한 것은 사실이며,
   정적 분석에서 문자열 `https://x`를 본 것은 후보일 뿐이다. 양쪽 모두 기록하되 결론은 사실 쪽에만 근거한다.
3. **행동 범위를 넓히지 말라**: 관찰은 관찰만 수행한다——인젝션, 실행, 어태치 자체가 대상의 생명주기를 바꾸므로
   무엇을 했는지(spawn/attach, 어떤 hook을 걸었는지) 기록하고, 대상 행위를 변경한 뒤 바뀐 행위를 원래 결론으로 삼지 않는다.

## 워크플로

### 1. 관찰면 선택(문제에 맞춰 선택, 일괄 적용 금지)

| 답하려는 질문 | 관찰면 |
|---|---|
| 어떤 API/도메인을 호출하고 어떤 파라미터를 전달하는가 | 트래픽 캡처(플랫폼 traffic 또는 mitmproxy) |
| 특정 함수의 실제 인자/반환값, 분기 방향 | frida hook(함수 진입/종료 시 로그 출력) |
| 검증 통과 방식(root/인증서/서명/frida 탐지) | frida hook으로 검증 함수 반환값 관찰; 필요 시 spawn 인젝션 |
| 프로세스 행위(파일/네트워크/자식 프로세스) | `strace -f -e trace=file,network`(데스크톱) 또는 `adb logcat` |
| 브라우저/Electron 페이지 JS 행위 | playwright-cli 시나리오 리플레이 / Electron `--inspect` + CDP |
| 메모리 내 키/문자열 | frida `Memory.scan` / gdb `find` |

### 2. Android/iOS 동적 체인(실기기 또는 에뮬레이터)

```bash
frida-ps -U                          # 먼저 대상 프로세스명/pid 확인(실행 주체 파악)
frida -U -f <pkg> -l hook.js         # spawn 인젝션(초기 구동 행위를 보려면 spawn, 아니면 attach)
objection -g <pkg> explore           # 빠른 대화형 탐색: 메모리/파일/ssl pinning 프로빙
adb logcat -s <tag>                  # 플랫폼 로그로 교차 검증
```

hook 템플릿(`hook.js`에 작성, 입출력 모두 타임스탬프와 함께 로깅):

```js
Java.perform(function () {
  const Sign = Java.use('<서명_클래스_전체이름>');
  Sign.<메서드>.implementation = function () {
    console.log('[hook] in=' + JSON.stringify(Array.prototype.slice.call(arguments)));
    const r = this.<메서드>.apply(this, arguments);
    console.log('[hook] out=' + r);
    return r;
  };
});
```

- **인증서/root 검증**: 자체 테스트 패키지에 한해서만 hook 우회(frida 스크립트 또는 objection `ssl pinning`)를 수행하며,
  목적은 「트래픽을 읽을 수 있음」의 최소 증명이며 제3자 프로덕션에는 사용하지 않는다.
- **디바이스 없음**: 정적 분석 + 트래픽 시뮬레이션(`binary-mobile-reversing`의 대체 경로)으로 복귀하고
  「동적 행위 미확인, 디바이스 필요」를 명시한다.

### 3. 데스크톱 / 네이티브 프로세스

```bash
strace -f -e trace=file,network,execve -o trace.log ./target 2>&1
gdb -batch -ex 'break <sym>' -ex run -ex bt ./target     # 브레이크포인트 적중 시 콜스택 확보
frida -f ./target -l hook.js                             # 네이티브 함수 hook(심볼/오프셋 기준)
```

### 4. 브라우저 / Electron

- SPA/로그인 상태 시나리오: `playwright-cli`(플랫폼 기설치)로 클릭/내비게이션/입력 리플레이를 수행하고,
  플랫폼 트래픽 캡처와 결합해 행위 + API 양측 증거를 확보한다.
- Electron: `--inspect` 또는 CDP로 메인 프로세스 JS 행위를 읽는다. `js_audit`로 정적 면을 확보하고,
  런타임 행위는 본 체인으로 확인한다(예: preload의 IPC가 실제로 호출되는지 여부).
- 페이지 행위만 관찰하며, DOM을 수정한 뒤 변경된 행위를 원래 행위로 기록하지 않는다.

### 5. 정적 ↔ 동적 대조(rea의 signature 워크플로)

동일 결론에 대해 양측을 기록한다:
- 정적 측: 바이트/문자열/디스어셈블리 사실(`rea-binary-reversing`의 fact 출처);
- 동적 측: hook/트래픽 캡처/로그 사실(본 스킬);
- 대조 결론: 일치 → 신뢰도 상향; 불일치 → 동적 측을 기준으로 삼고 정적 측 fact에 「런타임 사실과 충돌」을 명시.
- 버전 비교(rea의 compare 흐름): 두 버전에서 동일 함수 hook 출력/동일 경로 트래픽 캡처를 각각 확보하고,
  차이를 「사실 차이」로 기록하며 동기는 추론하지 않는다.

## 출력 규범

- fact 필수 항목: 관찰 환경(디바이스/프로세스/페이지), 인젝션 방식(spawn/attach), 시간 창, 원본 로그 발췌;
- hook 로그/트래픽 캡처 파일 → `save_evidence`(가공 없이 원본 그대로 저장);
- 결론에는 「무엇을 관찰했는지」만 작성하고, 「왜 그런지」는 별도로 추론으로 표기;
- 정적과 동적이 충돌할 경우 어느 쪽이 우선하는지 명시하고 양측 증거 링크를 모두 유지한다.

## 도구 체인 매핑(rea bridge → 플랫폼 기존 기능)

| rea 기능 | 플랫폼 구현 방식 | 결정 |
|---|---|---|
| frida 인스트루멘테이션(bridge/android) | Bash `frida`/`objection`(호스트 환경, apk-reverse 기본 스크립트 재사용) | 직접 매핑 |
| mitmproxy 트래픽(bridge/mitmproxy) | 플랫폼 traffic 캡처 / 호스트 mitmproxy | 직접 매핑, 플랫폼 우선 |
| 프로세스 캡처(bridge/process) | `strace`/`gdb`/`frida attach` | 직접 매핑 |
| 브라우저 시나리오 리플레이(capture_browser_scenario) | `playwright-cli` skill | 직접 매핑 |
| Electron 런타임 관찰(list_electron_targets) | `--inspect` + CDP + js_audit | 직접 매핑 |
| pwndbg/pwntools(bridge) | 호스트 gdb/pwntools, `rea-vuln-verification` 참조 | 호스트 재사용 |
| AgentEnv 환경 패키징(environments/desktop-build) | 미도입(rea 고유 제품 형태, 플랫폼에 대응 개념 없음) | 미도입, docs 참조 |
