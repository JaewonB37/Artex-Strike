# Mac 작업 인수인계 (Claude용)

작성: 2026-12-31, Windows 쪽 Claude. 이 문서와 [AGENTS.md](AGENTS.md)를 읽으면 바로 이어서 작업할 수 있다.

## 1. 할 일

- [ ] Apple Silicon용 이미지를 네이티브로 빌드하고 기동한다 (3절)
- [ ] 취약점 인텔리전스 DB와 nuclei 템플릿을 복원한다 (4절)
- [ ] LLM 채널을 연결하고 실제 작업에서 스킬이 호출되는지 확인한다 (5절). **Windows에서는 LLM 키가 없어 확인하지 못했다**
- [ ] 남아 있는 v0.2.0 초안 릴리스를 지울지 사용자에게 확인한다 (6절)

## 2. 반드시 지킬 것 (사용자 지시)

- 푸시는 `https://github.com/JaewonB37/Artex-Strike`(비공개)에만 한다. 옛 `pojun` 저장소와 `chu0119` 계정은 건드리지 않는다.
- 새로 만드는 이름(파일, 태그, 이미지, 볼륨, 컨테이너)에 `pojun`을 넣지 않는다.
- API 키, 비밀번호, 이메일을 커밋이나 문서에 쓰지 않는다. 커밋 작성자는 GitHub noreply 주소를 쓴다.
- 이름 규칙: DB 사용자와 DB 이름은 `artex_strike`(밑줄), 배포 바이너리·서비스·이미지는 `artex-strike`(하이픈), 이미지 안의 실행 파일은 `/app/artex_strike`(밑줄).
- 의도적으로 남긴 옛 이름이 있다. `server/auth.go`의 `POJUN` 로그인 이름 호환, `traffic/idscan_lexicon.go`의 탐지 패턴, CHANGELOG와 과거 문서의 이력이다. 일괄 치환하지 않는다.

## 3. 빌드와 기동

```bash
gh auth login      # 비공개 저장소라 필요
gh repo clone JaewonB37/Artex-Strike && cd Artex-Strike
cp .env.example .env      # POSTGRES_PASSWORD를 바꾼다
export ARTEX_BUILD_CONTEXT=.      # 없으면 GitHub main을 받아 빌드하려고 한다
docker compose -f docker-compose.yml -f docker-compose.macos.yml up -d --build
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:8787/      # 200
```

- 처음 비밀번호를 설정할 때 setup token이 필요하다. `docker exec artex-strike-artex-strike-1 cat /app/data/setup-token`으로 읽는다. 로그인 이름은 `ARTEX`다.
- 레지스트리의 이미지를 pull하지 말고 직접 빌드한다. 릴리스 워크플로는 현재 `linux/amd64`만 만든다.
- 전체 Dockerfile은 apt, npm, GitHub, Go 프록시에 접속해야 한다. Windows PC에서는 Go 프록시가 막혀 전체 빌드를 돌려 보지 못했다. Windows의 이미지는 오프라인으로 만든 바이너리를 기존 이미지에 얹은 것이다.
- Dockerfile로 만든 바이너리는 버전이 `dev`로 표시되고 원클릭 업데이트가 꺼진다. 버전이 필요하면 `ARTEX_BUILD_VERSION`을 받는 `build.sh`를 쓴다.
- Norma(에이전트 엔진)는 `third_party/norma`에 소스로 들어 있고 `go.mod`가 이 경로를 가리킨다. Apache-2.0이므로 `LICENSE`를 지우지 않는다.

## 4. 취약점 인텔리전스 복원

[`intel-snapshot` 릴리스](https://github.com/JaewonB37/Artex-Strike/releases/tag/intel-snapshot)에 파일이 두 개 있다. 공개 취약점 데이터만 들어 있고 계정, 설정, 작업 기록은 없다.

```bash
gh release download intel-snapshot -R JaewonB37/Artex-Strike -D backup
docker compose stop artex-strike
docker exec artex-strike-postgres-1 psql -U artex_strike -d artex_strike \
  -c "DROP TABLE IF EXISTS vuln_cpe_products, vuln_pocs, vuln_cves, vuln_sync_state CASCADE;"
gunzip -c backup/01-vulnintel.sql.gz | docker exec -i artex-strike-postgres-1 \
  psql -q -v ON_ERROR_STOP=1 -U artex_strike -d artex_strike
docker run --rm -v artex-strike_artex-strike-data-macos:/data -v "$PWD/backup:/backup" \
  alpine tar xzf /backup/nuclei-templates.tgz -C /data
docker compose -f docker-compose.yml -f docker-compose.macos.yml up -d
```

- Mac의 데이터 볼륨 이름은 `...-data-macos`로 Windows와 다르다.
- 확인: `SELECT count(*) FROM vuln_cves;`가 456,687 이상이면 정상이다. 이후 동기화로 늘어난다.
- 템플릿은 `.git` 없이 들어 있다.

## 5. LLM과 스킬 확인

스킬 44개가 모두 하나 이상의 에이전트에 연결되어 있다. `server/skill_all_invocable_test.go`가 기본 연결, system prompt 노출, `Skill` 도구 호출, 본문 주입까지 확인한다. 모델이 실제로 스킬을 골라 쓰는지는 이 테스트로 알 수 없다.

1. 콘솔의 **시스템 → LLM**에서 모델 채널을 설정한다. 키는 사용자가 직접 입력한다.
2. 사용자가 승인한 대상으로만 작은 작업을 하나 실행한다.
3. 호출 기록을 확인한다.

```sql
SELECT * FROM skill_usage ORDER BY 1 DESC LIMIT 20;
```

Windows에서는 가짜 LLM 서버로 스킬 44개가 모두 호출되고 본문이 전달되는 것까지 확인했다.

기록이 없으면 `server/assembly.go`의 `SkillIndexBlock`이 넣는 안내문과 해당 에이전트의 스킬 연결부터 본다.

`rengine` 스킬은 이번에 새로 연결했다. 실제 동기화에는 reNgine-ng 서버 주소와 토큰 설정이 필요하다.

## 6. 아직 결정되지 않은 것

- **v0.2.0 초안(Draft) 릴리스가 남아 있다.** Norma 내장과 이후 수정은 사용자 결정에 따라 v0.2.1로 냈다. v0.2.0 초안과 태그(`6188eb6`)를 지울지는 사용자가 정한다. `v*` 태그를 푸시하면 릴리스 워크플로가 실행된다.
- **arm64 이미지 배포**: CI의 QEMU 빌드가 30분을 넘겨 amd64 전용으로 바꿨다. 배포가 필요하면 Mac에서 빌드해 올리거나 arm64 러너를 쓴다.

- **스킬 연결 해제가 재시작 후 되살아난다**: 콘솔에서 기본 스킬 연결을 끄면 행이 삭제되고(`db/config.go`의 `ToggleSkillVisibility`), 시작할 때 기본값이 다시 들어간다. 코드를 읽고 찾은 문제이며 아직 고치지 않았다.
- **Windows PC에 커밋되지 않은 변경이 있다**: `Documents/GitHub/Artex-Strike`의 `feat/poc-validation-mvp` 브랜치에서 `release.yml`, `build.sh`, `install.sh`, `selfupdate/github.go`가 수정된 상태다. 이 저장소의 main에는 들어 있지 않다.

## 7. 테스트

```bash
bash scripts/devtest.sh      # PostgreSQL 컨테이너를 띄우고 전체 Go 테스트 실행
cd web && npm ci && npm test && npx tsc --noEmit && NEXT_EXPORT=1 npx next build
```

같은 DB를 쓰는 패키지를 동시에 돌리면 데드락이 나므로 `-p 1`을 유지한다. 간헐적으로 실패하는 테스트 목록은 AGENTS.md 2절에 있다.

## 8. 번역 관련 규칙

중국어에서 한국어로 옮기는 작업은 끝났다. 남은 중국어는 일부러 둔 것이다. 다국어 사전, 대상 응답이나 LLM 출력과 비교하는 문자열, 테스트 단언, 라이선스와 원저작자 표기는 바꾸지 않는다. 용어는 [docs/i18n-glossary.md](docs/i18n-glossary.md)를 따른다.
