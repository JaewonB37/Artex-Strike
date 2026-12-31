# 엔지니어링 품질 검토 및 개선 —— 작업 진행 현황 파일(STATUS)

> 본 파일은 지속적인 작업 진행 앵커임: 컨텍스트 압축, 세션 중단 또는 개발 모델 변경 후에도 본 파일을 유일한 신뢰 진행 출처로 삼아 작업을 이어감. 각 단계를 완료할 때마다 반드시 본 파일을 갱신함.

## 현재 검토 기준

- **저장소**: https://github.com/JaewonB37/Artex-Strike(로컬 `D:\xiangmu\aiai\ARTEX`)
- **검토 시작 Commit**: `7bd23d7e`(2026-12-24)
- **개선 후 기준 Commit**: `dd141313`(2026-12-25, 로컬 main, **미푸시 — 푸시는 사용자 확인 필요**)

## 현재 작업 단계

- [x] 0단계: 기준선 점검
- [x] 1단계: 5개 영역 증거 수집(아키텍처/데이터베이스/프론트엔드/배포/CI 테스트)
- [x] 2단계: PJ-001~011 항목별 재검토(11/11 결론 도출) + 신규 발견 N 시리즈 등급 분류
- [x] 3단계: 문제 등급 분류(P0×0 / P1×9 / P2×11 / P3×8)
- [x] 4단계: 단계별 개선(5차 + 훈련 패치, 총 6개 커밋 반영)
- [x] 5단계: 검증 및 회귀(17개 항목 점검, 06 보고서 참조)
- [x] 산출물 문서 9종(본 디렉터리)
- [ ] 최종 보고(사용자에게 요약 제출 완료)

## 커밋 목록(전체 로컬 main, 미푸시)

| Commit | 내용 |
|---|---|
| `e1975b40` | 1차: PJ-001 테스트 격리 + PJ-004 TestMain + N-CI-1 `devtest.ps1`(42개 파일) |
| `fd6cde8f` | 2차: PJ-002/003 백업·복구 체계(`backup`/`restore`/`backup-windows` + 매뉴얼) |
| `bb098799` | 3차: PJ-006 릴리스 게이트 + i18n CI 게이트 + lint 증분 기준선 + Go 툴체인 정렬 |
| `cdc7ec71` | 4차: PJ-008 매뉴얼 24곳 잔재 + 제거 절차 마무리 |
| `610f8e06` | 5차: N-FE-1/2 프론트엔드 무음 실패 + N-ARCH-1 판정 통합 + 6개 키×5개 언어 |
| `dd141313` | 2차 패치: 훈련 중 노출된 결함 수정(`--docker-exec` + 유지보수 DB DROP + `ON_ERROR_STOP`) |

## 완료된 사항

- 재검토 확정 및 수정: PJ-001/002/003/004/006/008 + N-CI-1/2/4 + N-FE-1/2 + N-ARCH-1(P1 등급 9건 전체 종결)
- PJ-005/007/009/010/011 재검토 결론 도출(P2/P3: 게이트 항목 구축 완료, 관리 항목은 08 계획 편입)
- 5단계 검증 17개 항목: Go `build`/`vet` 이슈 0건; 전체 모듈 `-p 1` 신규 DB 회귀 통과; 백업→복구 실전 훈련 종결(84개 테이블 양방향 대조 + 부정 경로 거부); web 5개 항목 통과(lint 200<203); compose 4개 단언 통과; 스크립트/워크플로 구문 전체 통과
- 미검증 항목 사실대로 등록(06 보고서 §4): 실제 tag 릴리스, Windows Docker 엔드투엔드 백업, CI 실실행, `--as-postgres` 분기 실측

## 대기 중인 사항(`08-technical-debt-governance-plan.md`로 이관)

- PJ-007 누적 203 err 규칙군별 소거(증분 게이트로 감소만 허용 고정, 현재 200)
- PJ-010 테스트 인프라 통일(`internal/testutil`); PJ-011 프론트엔드 컴포넌트 테스트(`vitest`+`testing-library`)
- god package 분할 / 전역 콜백 주입 개선 / 버전 관리 마이그레이션 / `api_key` 저장 시 암호화 / 로그 로테이션(08 §4-§6)
- 작업공간 위생: `.gitignore`에 `dist/` 및 구버전 명칭 바이너리 추가(08 §8, 미실행 — 사용자 확인 대기)

## 확정된 문제 수

- P0×0, P1×9, P2×11, P3×8(상세 내용은 `03-issue-list-and-priorities.md` 참조)

## 수정 완료된 문제 수

- P1×9 전체 + P2×3(PJ-004, N-CI-2, PJ-007 게이트화) + P3×1(N-CI-4) + 훈련 노출 2건(docker 경로/유지보수 DB DROP) = **15건**

## 미검증 문제

- 06 보고서 §4 참조(5건, 모두 사유 명시)

## 현재 블로커

- 없음(엔지니어링 검토 7개 커밋 + PR171 병합은 2026-12-28 원격 푸시 완료, `a1411f41`).

## 전체 할 일 목록(2026-12-29 점검; A 그룹 P1×4+P2×4는 `4e07a698`에서 구현 및 푸시 완료, 나머지 미실시)

### A. 공개판 동일 버그(내부판 수정 완료, 공개판 9건 수정 대기, 약 5-7 인일)
| 등급 | 버그 | 공개판 위치 | 내부판 수정 출처 |
|---|---|---|---|
| P1 | 보고서 미리보기 중복 집계(내보내기 기준과 불일치) | `server/server.go:5436` | `d6f3b1d0` |
| P1 | manual finish 후 reopen 영구 409(`settling` 미초기화) | `server/engine_timeout.go:408-415` + `task_finish.go:81` | `8b582652` |
| P1 | 모델 타임아웃 단일 기준(첫 패킷=스트림 유휴, 느린 모델 오탐 강제 종료) | `agent/provider.go:748-750` | `8b582652` |
| P1 | 기동 시 DB 미준비 상태에서 즉시 종료(systemd 자동 복구 불가, issue#97 동일) | `cmd/artex-strike/main.go:159-161` | `b5b9002d` |
| P2 | 로그인 오류에 `err.message` 직접 노출(계정 상태 유출) | `web login/page.tsx:86-96` | `1ca14c3d` |
| P2 | 테마 전환 낙관적 커밋으로 사용자 설정 유실 | `theme-switcher.tsx:19-20` | `c9ae6912` |
| P2 | 좁은 화면에서 탭 바 넘침 및 스크롤 불가 | `findings/page.tsx:869` + `llm/page.tsx:453` | `526b58e9` |
| P2 | LLM 할당량 라벨 현지화 누락 | `quota.tsx:134` | `d6f3b1d0` |
| P3 | 접두사 링크에 `withBase` + 후행 슬래시 누락 | `search-dialog.tsx:109`, `base-path.ts:13` | `b5b9002d` |

### B. 승인된 이식 배치(v0.12.76-78, 21개 커밋 판정 개정 기준)
**진행 현황 2026-12-29(갱신)**: 1차 긴급 조치 7건 전체 완료 및 푸시(`2cfcc6e8`); **2차 완료 및 푸시(`3b84eae8`)** — 종료 상태 인텐트 소프트 삭제 3개 상태(`SoftDeleteIntent` 화이트리스트 + `task_control` cancel 가드: 종료 상태 소프트 삭제 허용/hard 거부 안내, `retireIntent` `exhausted`/`blocked` 개방 + 도구 설명, `sessions-tab` 프론트엔드 종료 상태 삭제 진입점 + 완전 삭제 비활성화 및 `soft` 강제); 중복 판정 부분(`FindSimilarRecentDoneIntent`)은 개정안에 따라 v82 최종 상태를 기준으로 3차 이후 구현; 3/4/5차 구현 대기. 회귀 전체 통과: `TestCancelIntentAllowsTerminalStatesSoftOnly` 7개 서브 테스트 + `TestRetireIntentAllowsTerminalStates` + `tsc`. **3차 완료 및 푸시(`a32caaa0`, +998줄)** — B2 인텐트 정체 워치독(`db`/`server` `intent_stall.go`, 리스 분기 제거, `intent_stall_minutes` 기본 120 settings API 연동), A3 압축 가드 3종(`compaction_guard.go` v82 mutex 버전 + 5곳 연결), B3 진단 롤링 스냅샷(`diagnostics_rollup.go`, 공개판 AIMD 필드 제거 + `stalled_intents`는 B2 의존) + 비정상 종료 incident 아카이빙; 3종 테스트 전체 이식 및 통과. **4/5차 및 A류 하향 배포 구현 대기**.
- 1차 긴급 조치: A4 MCP 백오프 1h / A5 `ClaimIntent` 잔재 정리 + 스냅샷 `RunningIntents` / A6 systemd 600s/4+`RestartSteps` / B7 mihomo AVX2 / B8 `add_hint` 하향 조정(공개판 `tools.go:2796` 동일 하드 거부) / A2 3개 테이블 14일 보존(retention 전체 비활성 대응) / v0.12.77 주석 명확화 — 5-6 인일
- 2차: 종료 상태 인텐트 소프트 삭제(`stopped`/`exhausted`/`blocked` 3개 상태 + `task_control` + `retireIntent` + `sessions-tab` + 프롬프트); 중복 판정 부분은 v82 최종 상태 기준으로 변경 — 3-4 인일
- 3차: A3 압축 가드(**반드시 v82 mutex 재작성 버전 적용**, 구 channel 버전은 resize 데드락 발생) / B2 인텐트 정체 워치독 120min(공개판은 리스가 없어 내부판보다 더 필수적) / B3 진단 롤링 스냅샷 + `run.marker` — 3-4.5 인일
- 4차: B1 AIMD + A7 워밍업(**반드시 v93 최종 상태 기준**: 슬롯≤2×workers / 15s 쿨다운 병합 / worker 하한선 / 공정성 게이트 조건 / 태스크별 `drainGrace`; 마운트 지점 설계 결정 선행 필요) — 5.5-8 인일
- 5차: C1 납품 게이트(4개 항목 + 재검토 항목 하향 기준은 제품 결정 필요, v93 재검토 예산 연계) + B9 프론트엔드 — 4-5.5 인일

### C. 신규 기능 하향 배포(판정 완료, 미실시)
- A류: API gzip + ETag/304(`server/api_compress.go` 자체 완결형, 2-3 인일); 태스크 목록 goals/findings 정렬(`compareTasks` case 추가, 0.5 인일)
- B류 선택: Chunk 자가 복구(0.5) / `vulnintel` recent N일(0.5-1) / 대상 도달 불가 비동기 사전 점검(1-2) / findings 근본 원인 자동 병합 CLI(2-4, `AutoMergeCompatible` 의존)

### D. 엔지니어링 검토 기술 부채(08 계획)
PJ-007 Biome 누적 200 err 규칙군별 소거; PJ-010 `testutil` 통일; PJ-011 프론트엔드 컴포넌트 테스트 1단계; `server`/`db` god package 분할; 21+ 전역 Fn 주입 개선; 버전 관리 마이그레이션 도구; `api_key` 저장 시 암호화; retention 기본값 + 디스크 임계치 경고; 로그 로테이션 + `hostd` `StartLimit` 정렬; 프론트엔드 `fmtTime`/`api.ts` 분할/`overview-tab` 하드코딩 중국어 i18n; `.gitignore` 작업공간 위생.

### E. 과거 누적 항목(이전 배치 등록, 미실시)
5차 목록: dedup 체인 #4→#7 + v0.12.63 잔여 A류(패시브 트래픽 분석 9종 / 구조화 `reproduction` / 보고서 트래픽 삽화 / 사실 재검증 / 코드 감사 / 패시브 시그널 주입 / 거절 응답 체인 전환); P2×8: 풀 활성 파라미터 승계 / 워킹 메모리 규율 / 폴백 보충 기록 백오프 / 리필 criteria / 중복 감지 누적+면제 / 수신 확인 무결성 / deny 문구 / 태스크 형태 범용화 / 대상 흔적 대장 / 읽기 전용 모드 / reporter 읽기 전용 보정 / 프리셋 확장.

### F. 외부 입력 대기(단독 추진 불가)
#169-1 아카이브 실패(제보자 로그 첨부 대기); #165 주체 드리프트(자산 샘플 대기); #170 예약 작업(cron×승인 시간창 설계 선행 필요); 4차 마운트 지점 설계 결정; `DOCKERHUB_TOKEN` 갱신 후 v0.4.145 docker job 재실행(사용자 측); 120 서버 공인망 배포 인수인계(사용자 측).

## 다음 작업 계획

1. 사용자 확인 후 `e1975b40..dd141313`을 `origin/main`에 푸시
2. 푸시 후 다음 tag 릴리스의 `backend-tests` 게이트 job 관찰
3. 08 계획 1기 추진(프론트엔드 컴포넌트 테스트 1단계 + Biome 규칙군 1-3 + `testutil` 통일 + `.gitignore` 위생)
