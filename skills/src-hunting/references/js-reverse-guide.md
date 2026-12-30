# JS 리버싱 연계 API 발굴 가이드

> 사이트 진입 필수 절차는 `dig-scope` §4.1을 따른다. **`/api/` 경로만 추출하지 않는다.** 솔트, 암호문 ID 공개키, hidden/admin 라우트, 하드코딩된 데모 계정은 있으면 목록에 넣고 없으면 「없음」이라고 적는다. 데모 계정은 로그인 폼 사전이 아니라 열쇠로 취급한다.

## 사용 시나리오

- 페이지 API에 암호화 파라미터가 있어 curl로 직접 재전송할 수 없는 경우
- 프런트엔드 JS에서 숨겨진 API 엔드포인트를 찾아야 하는 경우
- 임의 요청을 구성하기 위해 서명/토큰 생성 로직을 파악해야 하는 경우
- 라우트 테이블의 hidden/admin, webpack 비동기 chunk, 하드코딩된 데모 계정/테스트 테넌트

---

## 절차 1: API 발견

### 1. 네트워크 요청 확인

js-reverse MCP 도구 사용(브라우저에 대상 페이지가 열려 있을 때):

```
작업: list_network_requests()
필터: resourceTypes=["xhr", "fetch"]
관심 대상: 사용자 데이터가 포함된 엔드포인트 (/user/, /api/, /order/, /account/)
```

### 2. JS 소스에서 API 일괄 추출

```javascript
// evaluate_script에서 실행하여 페이지의 모든 XHR 경로 추출
() => {
  const scripts = Array.from(document.querySelectorAll('script[src]'))
    .map(s => s.src);
  return scripts;
}
```

```bash
# 모든 JS 파일 다운로드 후 API 경로 grep
for url in $(cat js_files.txt); do
  curl -s "$url" | grep -oP '"(/api/[^"]+)"' | tr -d '"'
done | sort -u > discovered_apis.txt

# 키워드 검색
grep -E "(userId|uid|token|sign|order|payment)" discovered_apis.txt
```

### 3. search_in_sources로 검색

```
search_in_sources("userId")          // 사용자 ID 관련 API 찾기
search_in_sources("/api/")           // 모든 API 경로 찾기
search_in_sources("Authorization")   // 토큰 설정 위치 찾기
search_in_sources("signature")       // 서명 파라미터 찾기
```

---

## 절차 2: 암호화 파라미터 분석

요청에 `sign`/`_token`/`x-sign` 같은 암호화 파라미터가 있는 경우에 적용한다.

### Step 1: XHR 중단점 설정

```
1. break_on_xhr("/api/target-endpoint")
2. 페이지에서 해당 동작 트리거
3. 실행이 일시 정지되면: get_paused_info()
4. 호출 스택을 확인하여 암호화 파라미터를 설정하는 함수 찾기
```

### Step 2: 호출 스택 분석

```
get_paused_info() 반환 예시:
  Frame 0: setRequestHeader (XMLHttpRequest)
  Frame 1: signRequest (utils.js:342)     ← 여기를 확인
  Frame 2: sendApiRequest (api.js:89)
  Frame 3: onClick (page.js:234)
```

Frame 1로 이동하여 소스를 읽는다:

```
get_script_source(url="utils.js", startLine=335, endLine=355)
```

### Step 3: 서명 로직 추출

흔한 서명 알고리즘 패턴:

```javascript
// 패턴 1: 파라미터 정렬 + MD5
function signRequest(params) {
  const sorted = Object.keys(params).sort().map(k => `${k}=${params[k]}`).join('&');
  return md5(sorted + SECRET_KEY);
}

// 패턴 2: timestamp + nonce + HMAC
function sign(data) {
  const ts = Date.now();
  const nonce = Math.random().toString(36).substr(2);
  return hmacSha256(ts + nonce + JSON.stringify(data), APP_SECRET);
}

// 패턴 3: 고정 salt 조합
const sign = md5(userId + ':' + timestamp + ':' + SALT);
```

### Step 4: 브라우저에서 서명 함수 실행

```javascript
// evaluate_script로 페이지 내 서명 함수를 직접 호출
() => {
  // 함수가 전역 스코프에 있는 경우
  return window.signRequest({userId: "victim_id", action: "getInfo"});
}
```

### Step 5: Python으로 서명 재현

```python
import hashlib
import hmac
import time
import random
import string

# MD5 서명 재현
def sign_request(params: dict, secret_key: str) -> str:
    sorted_str = '&'.join(f"{k}={params[k]}" for k in sorted(params.keys()))
    return hashlib.md5((sorted_str + secret_key).encode()).hexdigest()

# HMAC-SHA256 서명 재현
def sign_hmac(data: str, app_secret: str) -> str:
    ts = str(int(time.time() * 1000))
    nonce = ''.join(random.choices(string.ascii_lowercase, k=8))
    msg = ts + nonce + data
    return hmac.new(app_secret.encode(), msg.encode(), hashlib.sha256).hexdigest()

# 검증: Python 결과는 브라우저 JS 실행 결과와 일치해야 한다
```

---

## 절차 3: 숨겨진 API 발견

### Webpack chunk에서 추출

```bash
# chunk 파일 찾기
curl -s "https://target.com" | grep -oP 'chunk\.[a-z0-9]+\.js'

# 모든 chunk 다운로드
for chunk in $(curl -s "https://target.com" | grep -oP '"/static/js/[^"]+\.js"' | tr -d '"'); do
  curl -s "https://target.com$chunk" >> all_js.txt
done

# 경로 추출
grep -oP '"(/[a-z]+){1,5}"' all_js.txt | sort -u | grep -v node_modules
```

### 라우트 설정에서 추출

```bash
# Vue/React 라우트 설정
grep -oP 'path:\s*["\x27][^"'\'']+' all_js.txt
grep -oP '"route":\s*["\x27][^"'\'']+' all_js.txt

# Axios 기본 URL
grep -oP 'baseURL:\s*["\x27][^"'\'']+' all_js.txt
grep -oP 'BASE_API\s*=\s*["\x27][^"'\'']+' all_js.txt
```

---

## 절차 4: API 파라미터 열거

API를 발견한 뒤 파라미터를 열거해 권한 상승/인젝션 지점을 찾는다:

```python
import requests

# 발견한 API를 하나씩 테스트
discovered_apis = [
    "/api/v1/user/info",
    "/api/v1/order/list",
    "/api/v2/account/profile",
]

session = requests.Session()
session.headers.update({"Authorization": "Bearer YOUR_TOKEN"})

for api in discovered_apis:
    r = session.get(f"https://target.com{api}")
    print(f"[{r.status_code}] {api} - {len(r.text)} bytes")
    if r.status_code == 200:
        # 이후 권한 상승 테스트에 쓸 응답 내 ID 필드 기록
        data = r.json()
        print(f"  응답 필드: {list(data.keys()) if isinstance(data, dict) else 'array'}")
```
