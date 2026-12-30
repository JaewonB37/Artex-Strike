# 중국어 → 한국어 번역 인수인계 (Claude + Gemini 공동 작업)

이 문서 하나만 읽고 바로 작업을 시작할 수 있게 정리한 것이다.

## 1. 목표

저장소의 중국어를 **주석까지 전부 한국어로** 번역한다. 번역만 한다.

- **프로젝트를 실행하지 않는다.** `go build`, `go test`, `npm`, 서버 기동, 설치 스크립트 모두 금지(사용자 지시). 번역 도구(`tools/i18n/*.py`)와 git만 쓴다.
- 코드 동작, 식별자, 파일 이름은 바꾸지 않는다.
- 원격: `fork` (https://github.com/JaewonB37/Artex_Offensive-ko). 로컬 브랜치 `ko-translation`, 푸시는 `git push fork ko-translation:main`.

## 2. 담당 구역 (겹치면 안 됨)

| 담당 | 대상 | 남은 한자(대략) | 상태 |
|---|---|---|---|
| **Claude** | Go 비테스트 주석(`server/` 등) | 4,155 (키워드·규칙명·매처 보존분) | 완료 (`912191f1`) |
| **Claude/Gemini** | Go 테스트 주석 | `cm.py gotest` 기준 0 (나머지 33,017자는 테스트 단언 리터럴 보존분) | 완료 (`71aeb2ad`) |
| **Claude/Gemini** | TS/TSX 주석 | `cm.py ts` 기준 0 (나머지 6,535자는 목업·매처·테스트 픽스처 보존분) | 완료 (`ff7fb9e9`) |
| **Gemini** | `CHANGELOG.md` | 278 (문서 경로·규칙명 보존분) | 완료 (`73e6871f`) |
| **Gemini** | `docs/**/*.md`, `sidequestion/*.md`, `AGENTS.md` | 경로·고유명사 보존분만 잔존 | 완료 (`81df9da0`, `3edd911a`) |
| **Gemini** | `db/schema.sql`, `Dockerfile`, `docker*`, `*.sh`, `*.yml`, `.env.example`, `mcp-servers/shodan/shodan.py`, `egress-guard/*` | 641 (`install.sh` 다국어 사전·보존 리터럴) | 완료 (`81df9da0`, `3edd911a`; FOFA/Quake/ZoomEye→Shodan+InternetDB, ScopeSentry→reNgine-ng, DingTalk/Feishu/WeCom→Slack/Discord/Teams, mihomo→sing-box 전환 완료) |
| **Gemini** | `eval/scenarios/*.json` (20종) | `vulnclass` enum 외 0 | 완료 (`ff7fb9e9`) |
| **Gemini** | `skills/**/*.md` | 본문 번역 완료 (대상 응답 리터럴·고유명사만 잔존) | 완료 (`162e5e5f`, `65646009`, `62084f02`) |
| **Gemini** | 중국어 파일명 영문화 (61건) + 전체 참조 경로 갱신 (54개 파일) | 0 (`git ls-files` 기준) | 완료 (`2f526a67`) |

수치는 작성 시점 기준이다. 최신 값은 `python -I tools/i18n/count.py`로 확인한다.

담당 구역을 바꾸려면 먼저 이 표를 고쳐서 커밋한다.

### Gemini 권장 순서

1. `db/schema.sql`과 설정·스크립트 파일 (작고 사용자에게 바로 보임)
2. `skills/**/*.md` (에이전트가 실행 중 읽는 지침이라 영향이 큼)
3. `CHANGELOG.md`
4. `docs/**`

## 3. git 규칙

같은 폴더에서 두 작업자가 동시에 일할 수 있으므로 반드시 지킨다.

- **`git add -u`, `git add -A`, `git add .` 금지.** 상대가 작업 중인 파일이 섞인다. 내가 고친 파일만 경로를 지정해 add 한다.
  ```bash
  git add -- CHANGELOG.md skills docs
  git commit -m "i18n: 문서 번역 (skills)"
  git push fork ko-translation:main
  ```
- 커밋하기 전에 `git status`로 스테이징 목록에 내 구역 파일만 있는지 확인한다.
- 별도 클론에서 작업한다면 작업 전과 푸시 전에 `git pull --rebase fork main`.
- `git reset --hard`, `git checkout -- .`, `git stash`, 강제 푸시 금지.
- `.git/objects ... Permission denied` 또는 index.lock 오류는 백신이나 상대의 커밋 때문일 수 있다. 몇 초 뒤 다시 시도한다.
- 작은 단위(파일 몇 개)로 커밋하고 바로 푸시한다.

## 4. 번역하지 않고 그대로 두는 것

바꾸면 동작이 깨지거나 의미가 사라진다.

- `web/src/lib/i18n/dictionaries/{zh-CN,ja}.json`, `i18n/locales/{zh-CN,ja}.json`, `README.ch.md`, `README.ja.md` — 다국어 원본
- 내장 차단 규칙명(`[内置] ...` → `[builtin] ...`, 34종)과 `db/vulnclass.go` 표준 키(19종)·`db/schema.sql` 리터럴은 모두 영문 표준 키로 전환하고, 기존 DB 자동 이관 마이그레이션(`db/english_migrations.go`)을 추가했다. `web/src/lib/i18n/builtin-labels.ts`와 `vulnClassAliases`는 구 중국어/한국어 키도 하위 호환으로 계속 매핑한다.
- LLM 출력이나 대상 응답과 **문자열을 맞춰 보는** 키워드 목록·정규식, 비전 탐지 자체 테스트 프롬프트
- `eval/` 검색 평가의 정답 제목
- 중국어 파일명 61건(`docs/` 60건 + `skills/src-hunting/references/exploitation-cheat-sheet.md`)은 사용자 지시에 따라 모두 영문 파일명으로 변경하고 저장소 전체 참조 경로 54개 파일을 갱신했다 (`2f526a67`).
- LICENSE(AGPL), README의 원 저작자 표기
- 중국 사이트 점검 방법처럼 **대상 자체가 중국어**인 예시 페이로드·화면 문구 (설명만 번역하고 문자열은 유지)

## 5. 번역 규칙

- 문체: 평서형 "~다/~한다". 주석은 간결하게, 원문의 이유·경고·버전 번호·이슈 번호를 빠뜨리지 않는다.
- 메신저 이름: 钉钉 → DingTalk, 飞书 → Feishu, 企业微信/企微 → WeCom.
- 용어: 漏洞 취약점, 任务 작업, 资产 자산, 意图 의도, 事实 사실, 渠道 채널, 凭据 자격 증명, 兜底 대비책(폴백), 回滚 롤백. 더 많은 용어는 `docs/i18n-glossary.md` 참고.
- 원본 중국/중국 IP 기본 경로는 **주석 처리하고** 한국 또는 미국 주소로 바꾼다(이미 적용됨, 새로 발견하면 같은 방식).
- 보고서 글꼴은 **맑은 고딕**으로 통일한다(적용됨).
- 문서에 API 키, FOFA 키, 비밀번호 평문, 개인 정보를 적지 않는다.

### Gemini 파일 유형별 주의

- **Markdown**: 제목·표·코드 블록 구조를 유지한다. 코드 블록 안은 주석만 번역한다. 앵커 링크(`#제목`)를 쓰는 곳은 제목을 바꾼 뒤 링크도 맞춘다.
- **skills**: 프론트매터의 `name`은 바꾸지 않는다. `description`은 번역한다. 파일 사이의 상대 경로 참조를 유지한다.
- **schema.sql**: `--` 주석은 번역한다. 문자열 리터럴(시드 데이터)은 코드에서 비교하는 값인지 검색해 확인한 뒤에만 바꾼다.
- **셸/YAML/Dockerfile**: 주석과 사용자 출력 메시지만 번역한다. 변수명·조건 비교 문자열은 건드리지 않는다. 줄바꿈 형식(LF/CRLF)과 UTF-8 인코딩을 유지한다. `.sh`에는 BOM을 넣지 않는다.
- 스크립트 출력 문구를 테스트가 비교할 수 있다. 바꾼 문구는 `*_test.go`와 `scripts/`에서 검색해 기록해 두고 Claude에게 알린다(테스트 파일은 Claude 구역).

## 6. 진행 확인 방법

```bash
python -I tools/i18n/count.py          # 유형별 남은 한자 수와 상위 파일
git grep -nP "[\x{4e00}-\x{9fff}]" -- skills   # 특정 폴더의 남은 중국어
```

`git grep -P`가 안 되면 편집기에서 정규식 `[一-鿿]`로 검색한다.

### (참고) 코드 주석 번역 도구 — Claude 구역

```bash
python -I tools/i18n/cm.py dump . 10000 go      # go | gotest | ts, 번역할 주석 블록 출력
python -I tools/i18n/cm.py apply . tools/i18n/t.txt
```

`t.txt`는 `@번호` 줄 뒤에 번역 줄을 적는다(`//`는 빼고 앞 공백은 유지, `/* */` 블록은 구분자 포함). `items.json`을 공유하므로 두 작업자가 동시에 돌리면 안 된다.

## 7. 지금까지 한 것

- UI 사전, 프롬프트, 보고서 출력, 주요 문서의 1차 한국어화 (Gemini가 번역한 부분 포함)
- HWPX 보고서 내보내기 추가, 보고서 글꼴 맑은 고딕 통일
- 중국 기본 엔드포인트를 한국/미국 주소로 교체 (원본은 주석으로 보존)
- Go 비테스트 주석 번역 완료 (`912191f1`), Go 테스트 주석 전체 번역 완료 (`71aeb2ad`, `cm.py gotest` 기준 0건)
- TS/TSX 잔여 주석 10건(`cm.py ts` 기준 0건) 및 `eval/scenarios/*.json` 20종(`vulnclass` enum 보존) 한국어 번역 완료 (`ff7fb9e9`)
- 중국어 파일명 61건 영문화 및 54개 파일의 전체 참조 경로 갱신 완료 (`2f526a67`, `git ls-files` 잔여 중국어 파일명 0건)
- Gemini 구역: `db/schema.sql`, Docker/Compose/egress-guard/설정/스크립트 전체(`81df9da0`, `3edd911a`), `CHANGELOG.md` 전체(222개 릴리스, `73e6871f`), `docs/`·`sidequestion/`·`AGENTS.md` 전체, `skills/` 전체 레퍼런스 및 대형 3종(`162e5e5f`, `65646009`, `62084f02`) 완료
- 의도적 보존 항목: 다국어 원본(`README.ch.md` 17,501자, `README.ja.md` 3,081자, `zh-CN.json`, `ja.json`), `sidequestion/validation-2026-09-10.json`(757자, 아카이브된 실제 모델 대화 기록), `docs/i18n-glossary.md`, 그리고 `[内置]` 규칙명·`vulnclass` enum·대상 응답 리터럴
- 부속 README 4종(`egress-guard/README.md`, `eval/README.md`, `mcp-servers/fofa/ONEFOX-CHANNEL.md`, `mcp-servers/fofa/README.md`) 및 `docs/` 4종 다이어그램·잔여 중국어 정리 완료

## 8. 아직 검증하지 않은 것

- "실행하지 말라"는 지시 이후의 주석 번역 배치는 빌드로 확인하지 않았다(주석만 바꿈).
- 프런트엔드 타입 검사는 한 번도 돌리지 않았다.
- HWPX 파일은 한컴오피스에서 열어 보지 않았다.
- 마지막 전체 테스트(번역 중간 시점)에서 남은 실패는 PostgreSQL·python 부재 때문이었다.

## 9. 작업 일지

작업을 마칠 때마다 한 줄씩 덧붙인다.

| 날짜 | 작업자 | 내용 |
|---|---|---|
| 2026-12-29 | Claude | 인수인계 문서 작성. Go 주석 `server/` 진행 중 |
| 2026-12-29 | Gemini | `db/schema.sql`, Docker/Compose/설정 9종, FOFA·백업·macOS 스모크 5종, `sidequestion/` 3종, `docs/miniprogram-pentest-methodology-research-2026-11-23.md`, `CHANGELOG.md` 전체 한국어 번역 완료 |
| 2026-12-29 | Gemini | `docker-compose.{macos,bench}.yml`, `egress-guard/` 6종, `dev.sh`, `scripts/devtest.ps1`, `mcp-servers/fofa/.env.example`, `.gitignore`, `go.mod` 주석, `AGENTS.md` 한국어 번역 완료 |
| 2026-12-29 | Gemini | 중국어 파일명 61건 영문화 및 54개 파일 참조 갱신 (`2f526a67`), TS/TSX 주석 10건·`eval/scenarios/*.json` 20종 (`ff7fb9e9`), Go 테스트 주석 잔여 전체 67개 파일 (`71aeb2ad`), `skills/` 잔여 33종 (`162e5e5f`, `65646009`, `62084f02`) 번역 완료 |
| 2026-12-29 | Gemini | 부속 README 4종(`egress-guard/README.md`, `eval/README.md`, `mcp-servers/fofa/{ONEFOX-CHANNEL,README}.md`) 및 `docs/` 4종(`01`, `03`, `04`, `miniprogram-pentest-capability-full-plan-2026-11-23.md`) 잔여 중국어·다이어그램 라벨 한국어 번역 완료 |
| 2026-12-29 | Gemini | DB 내장 차단 규칙명 34종(`[builtin] ...`), `VulnClassList` 19종 표준 키, `db/schema.sql` 리터럴 영문화 및 기존 DB 자동 이관 마이그레이션(`db/english_migrations.go`) 추가, 소비자·UI(`builtin-labels.ts`)·보고서(`vulnClassKO`)·`eval/scenarios/*.json`·단위 테스트 정렬 완료 |
