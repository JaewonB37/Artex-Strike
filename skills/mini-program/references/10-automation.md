# 10 · 자동화 감사

## 파이프라인

```
수집(메인 패키지 + 전체 서브 패키지) → 안전 추출/디컴파일 → 품질 게이트
→ 정적 추출(라우트/API/시크릿/클라우드 환경/서명/web-view/플러그인)
→ AST/테인트 분석 → LLM 시맨틱 재검토(청킹, 증거 우선)
→ 동적 auth matrix → 수동 재검토 → 증거/보고서
```

## 정적 추출 규칙

```python
PATTERNS = {
  "url":        r"https?://[^\s\"'<>]+",
  "api_path":   r"[\"'](/[a-zA-Z0-9_\-/{}.:]+)[\"']",
  "wx_request": r"wx\.(?:request|uploadFile|downloadFile|connectSocket)\s*\(\s*\{[^}]*url\s*:\s*[\"']([^\"']+)",
  "cloud_fn":   r"wx\.cloud\.callFunction\s*\(\s*\{[^}]*name\s*:\s*[\"']([^\"']+)",
  "cloud_env":  r"env\s*:\s*[\"']([a-zA-Z0-9\-]+)[\"']",
  "secret":     r"(?i)(appsecret|accesskey|secretkey|api[_-]?key|mch[_-]?key|aes[_-]?key|private[_-]?key)\s*[:=]\s*[\"'][^\"']{8,}",
  "jwt":        r"eyJ[A-Za-z0-9_\-]+\.[A-Za-z0-9_\-]+\.[A-Za-z0-9_\-]+",
  "sign":       r"(?i)(sign|signature|hmac|md5|sha1|sha256)\s*[:=]",
}
```

- 시크릿은 엔트로피 검사(Shannon ≥4.0 및 길이 ≥20)와 컨텍스트 판단을 병행합니다.
- API 추출 시 문자열 결합, 템플릿 리터럴, 상수 폴딩을 처리해야 하며 순수 정규식만으로는 미탐이 발생합니다.
- 래퍼 계층: `request.js/http.js/api.js` 내의 `request.get('/api')`, `request({url})` 등.
- `baseURL/apiHost/globalData.baseUrl/config.js` 상수를 별도 추출한 뒤 경로와 결합합니다.

## AST / 테인트 분석

- `@babel/parser` + `@babel/traverse`(또는 acorn/esprima)로 `app-service.js` 파싱.
- Source: `options.query`, `event.detail`, `wx.getStorageSync`, `wx.getUserProfile`, `this.data`.
- Sink: `wx.request`, `wx.uploadFile`, `wx.cloud.callFunction`, `web-view src`, `wx.navigateTo`, `wx.setStorage`, `eval`.
- 주목 대상: URL 문자열 결합, source에서 직접 유입된 data, sign의 전체 파라미터 포함 여부, 하드코딩된 token.
- 페이지 라우트: `Page({onLoad(options)})`의 options가 sink로 유입되는지 확인(CPRF 단서).

## LLM 계층화

- 스크립트 전수 스캔으로 규칙 커버리지를 보장하고, LLM은 시맨틱 재검토/오탐 필터링/컨텍스트 연관 분석만 담당합니다.
- 파일/함수 단위로 청킹하며, 각 청크는 `{file,line,type,confidence,evidence,missing_evidence}` JSON으로 출력합니다.
- 증거 우선: 요청/응답/코드 라인 번호가 없으면 confirmed로 판정하지 않으며, `hypothesis/confirmed/rejected/blocked`를 구분합니다.
- PII나 시크릿이 포함된 코드는 외부 LLM에 전송하지 말고, 로컬 모델이나 비식별화를 우선합니다.

## 동적 auth matrix

- `app.json`에서 라우트를 추출하고 CDP/자동화로 각 페이지를 순회하며 모든 요청을 기록합니다.
- 각 요청을 4가지 상태로 테스트: 무인증, 실제 ID + 빈 token, 실제 ID + 가짜 token, 무작위 ID.
- 응답 분류: 인증 누락, 수평 권한 상승, 수직 권한 상승, 크로스 테넌트, 404, 공개 리소스.
- 도구: Burp AuthMatrix/Authz, mitmproxy 스크립트, Playwright/CDP.

## 서명 복원 절차

1. 디컴파일된 JS에서 `sign/signature/hmac/md5/sha`, `CryptoJS`, `encrypt` 검색.
2. 서명 함수 정의 파악: 파라미터 목록, 정렬, 결합 방식, 타임스탬프, 난수, 키.
3. 소거법 검증: 파라미터를 하나씩 제거해 서명이 여전히 수락되는지 확인; body를 수정하고 재계산 없이 통과하는지 확인.
4. 로컬에서 Python/Node로 서명을 재현하고 실제 요청과 대조.
5. 패킷 변조 후 재전송: 비즈니스 파라미터 수정 → 서명 재계산 → 전송.
6. 기록 항목: 알고리즘, 파라미터 순서, 키 출처(하드코딩/API 발급), 타임스탬프 허용 윈도우.

## 난독화 해제

| 도구 | 적용 대상 | 라이선스 | 주의사항 |
|---|---|---|---|
| webcrack | obfuscator.io, webpack/browserify | MIT | 격리 환경 |
| synchrony | javascript-obfuscator | GPL | 구버전은 실패 가능 |
| restringer | obfuscator.io | MIT | 일부 모듈에서 eval 사용 |
| decode-js | jsjiami v6/v7, sojson | GPL | eval 실행, 입력은 순수 난독화 코드여야 함 |
| Babel AST 자체 구현 | 문자열 배열/상수 폴딩 | — | 가장 제어 가능 |

원칙: 난독화 해제는 신뢰할 수 없는 코드를 실행하므로 반드시 네트워크와 자격증명이 없는 컨테이너에서 실행해야 하며, 원본 파일을 보존하고 결과물에 "자동 복원(기계 복원)" 표시를 남깁니다.

## 난독화 탐지

```python
obf = bool(re.search(r'_0x[0-9a-f]{4,6}', js)) and (
    'while (!![])' in js or 'debugger' in js or
    'constructor("return this")' in js
)
```

## 보안 강화 / 신규 템플릿

- `__wxCodeSpace__`/`batchAddCompiledTemplate`: 기존 WXML 도구가 실패하거나 플레이스홀더를 생성합니다. `partial`로 표시하고 동적 분석을 우선합니다.
- JSVMP/WASM/SM4: 정적 복원에 한계가 있으므로 동적 Hook/LLM 보조를 활용하고, 보고서에 보안 강화 등급을 표기합니다.
- `.wasm.br`: brotli 압축 해제 후 wabt/Ghidra/wasmtime으로 분석합니다.
