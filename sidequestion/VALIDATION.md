# `/btw` 검증 기록

날짜: 2026-09-10. 브랜치: `codex/btw-side-question`. 기준 커밋: `8dae851b9b622f2ff2631f332fde9719d0b16fba`.

독립 PostgreSQL 테스트 DB와 데이터 디렉터리를 사용하였다. 실제 모델 자격 증명은 독립 테스트 환경에만 주입했으며 코드나 이 기록에는 작성하지 않았고 제품 기본 모델도 변경하지 않았다. Go 1.26.3, norma v0.3.6, Next.js 16.2.9.

실제 모델 대화, 반환 객체, 엔지니어링 단언 및 Qwen 원본 검토 텍스트는 [validation-2026-09-10.json](validation-2026-09-10.json)에 저장되어 있으며, API 자격 증명은 포함되어 있지 않다.

## 엔지니어링 검사

| 범위 | 결과 | 근거 |
| --- | --- | --- |
| 구조화 메시지, 도구 파라미터 깊은 복사 | 통과 | `TestCheckpointDeepCopyAndBoundaries` |
| 요약 / 압축 요청 미덮어쓰기, 완전 응답 및 종료 상태 발행, 반쪽 응답 제외 | 통과 | `TestCheckpointDeepCopyAndBoundaries`, `TestSnapshotExcludesPartialStreamAndSelectsPoolMember` |
| 실제 모델 풀 멤버 식별 | 통과 | `TestSnapshotExcludesPartialStreamAndSelectsPoolMember` |
| 도구 쌍 유지, 20쌍 재생, 예산 절단 및 초과 오류 | 통과 | `TestBuildRequestCompactionToolPairingAndBudget` |
| 메인·사이드 병렬 실행, 양방향 취소 격리 | 통과 | 블로킹 Provider, `TestMainSideConcurrencyAndIndependentCancellation` |
| 도구 미실행, 스트리밍 / 비스트리밍, 실패 시 기존 사용량 기록 | 통과 | `TestServiceNoToolsAndUsageOnFailure` |
| 실제 norma ChatAgent + 로컬 Read 도구, 메인 transcript / 활동 격리 | 통과 | `TestSideActualChatCheckpointToolResultAndTranscriptIsolation`, 스트리밍 및 비스트리밍 하위 케이스 |
| 영속화, 페이지네이션, 멱등성, 재시작 후 부분 답변 유지 | 통과 | `TestSideHistoryIdempotencyPagingAndRecovery` |
| 초기화와 뒤늦은 쓰기 경합, 부모 리소스 삭제, 버전 비교 | 통과 | `TestSideClearLateWritersAndDeletedParent` |
| MainAgent / Worker 아카이브 및 복구, v1/v2/v3 | 통과 | `TestSideTaskArchiveVersions` |
| 3종 부모 API, 인증, 리소스 소유권, Worker 논리 삭제 | 통과 | `TestSideHTTPGlobalLimitTaskWorkerAndDeletion`, `TestSideCheckpointPersistsBeforeAdmissionAndRestart` |
| 바쁜 메인 세션에서 사이드 질문 가능, 독립 SSE 재연결 / 해제, 취소, 초기화 | 통과 | `TestSideHTTPBusyIsolationClearAndReconnect` |
| 부모 세션당 1 / 전역 4 동시성 | 통과 | 2개 `TestSideHTTP…` 케이스 |
| 제출 전 스냅샷 저장, 재시작 후 이어 묻기, 이전 세션 스냅샷 위조 불가 | 통과 | `TestSideCheckpointPersistsBeforeAdmissionAndRestart` |
| 캐시된 설정 삭제 또는 모델 변경 시 진행 거부 | 통과 | `TestSideRejectsDeletedOrChangedCachedProfile` |
| 아카이브 전 취소 및 최종 답변·사용량 저장 대기 | 통과 | `TestSideTaskDrainPersistsBeforeArchive` |
| 스트리밍 소비자 조기 취소 시 사용량 1회 기록 및 사이드 귀속 | 통과 | `TestSideUsageRecordedOnceOnConsumerCancellation` |
| 재시작 자동 복구된 Worker / deadline 실행 컨텍스트의 신규 스냅샷 지속 발행 | 통과 | `TestSideRestoredWorkerRuntimePublishesNewCheckpoint` |
| 관련 패키지 race 검사 | 통과 | 아래 명령 |
| TypeScript 및 프로덕션 빌드 | 통과 | `npx tsc --noEmit`, `npm run build` |
| 신규 프론트엔드 모듈 Biome | 통과 | `biome check`, 신규 모듈 3개 |

별도의 일회용 데이터베이스에 `ARTEX_PG_DSN`을 설정한 뒤 자동화 검사를 재현할 수 있다(프로덕션 DB를 지정하지 않는다):

```sh
go test -race ./agent ./db ./server ./sidequestion ./llmrec ./llmpool \
  -run 'Test(Side|Checkpoint|Snapshot|BuildRequest|Service|MainSide|CaptureRun|TaskArchive|CompleteForwards|StopIntent|CancelIntent)' -count=1
cd web
npx tsc --noEmit
npx biome check src/lib/side-questions.ts src/hooks/use-side-questions.ts src/components/side-question-workspace.tsx
npm run build
```

전체 Go 회귀 테스트는 전부 통과하지는 않았다. `server` 패키지의 기존 테스트 2건이 임시 디렉터리 정리 단계에서 모두 `TempDir RemoveAll … directory not empty` 오류로 실패하였다:

- `TestInheritedActivityDetailAndRelationDeletion`
- `TestTaskMetadataPatchReturnsRenameAndPin`

위 미수정 기준 커밋에서 소스를 내보낸 뒤 동일한 격리 환경에서 `server` 패키지를 재실행해도 동일한 정리 실패 2건이 재현된다. 기준 커밋 실행에서는 `TestCoreTaskLifecyclePG`의 목표 노드 수 단언 실패도 추가로 발생했으나, 최종 수정 후 `server` 회귀에서는 해당 단언 실패가 발생하지 않았다. 나머지 패키지는 모두 통과했고, 이번 사이드 질문 관련 케이스 및 race 검사도 통과하였다. 기준 커밋 문제를 이번 검수 통과로 표기하지 않았으며, 문제를 숨기기 위해 기존 단언을 수정하지도 않았다.

Next.js 빌드에서는 기존의 다중 lockfile / workspace root 추론 경고가 출력되었으나 빌드는 완료되었고 모든 페이지가 정상 생성되었다.

## 브라우저 검사

Codex In-app Browser로 독립 로컬 Go 서비스와 Next.js 개발 서버에 연결하였다. 데스크톱 및 390 × 844 좁은 화면에서 다음 수동·자동 조작을 수행하고 스크린샷과 브라우저 로그를 확인하였다:

- 일반 채팅 실행 중 `/btw` 입력 시 메인 내용과 사이드 패널이 동시에 표시되며 데스크톱 사이드바가 정상 동작한다.
- 연속 후속 질문이 가능하며, 사이드 중지 후 이미 생성된 부분이 유지되고 메인 흐름은 계속 진행된다.
- 패널을 닫아도 요청이 계속 진행되며, 다시 열면 완료된 답변이 복원된다. 페이지 새로고침 후 빈 `/btw`로 이력을 복원한다.
- 좁은 화면 Drawer의 입력, 버튼, 이력 및 닫기 동작이 정상이며 가로 오버플로가 없다.
- 초기화 시 확인 모달을 사용하며, 초기화 후 이력은 사라지되 메인 transcript와 스냅샷은 유지된다.
- 작업 MainAgent와 Worker 2개에서 각각 질문하고 전환해도 에이전트 태그와 이력이 섞이지 않는다.
- 블로킹 로컬 모델 픽스처로 Worker 실행을 유지한 상태에서 Worker 메인 입력창으로 `/btw`를 제출하고 사이드 질문을 중지해도 Worker는 실시간 실행 상태와 자체 일시정지 버튼을 유지하며 사이드에는 부분 답변이 저장된다.
- 브라우저 오류 / 경고 로그가 비어 있다.

제어 가능한 픽스처는 실제 모델 출력 속도에 의존하지 않고 동시성 타이밍을 정밀하게 검증하기 위해 사용하였다. 디버깅 중 Worker 실행 시점 검사 2건은 유효한 동시성 창이 형성되지 않아(작업 종료 / 답변 조기 종료) 픽스처를 수정한 뒤 재실행해 통과하였으며, 초기 시도는 유효 통과로 기록하지 않았다.

## 실제 모델 대화

`grok-4.6`을 우선 탐색했으며 OpenAI 호환 엔드포인트는 `http://127.0.0.1:12580/tingly/openai`이다. 탐색 결과 HTTP 200, 모델명 `grok-4.6` 및 `READY`를 반환했고 소요 시간은 2.82초였다. 우선 대상이 사용 가능했으므로 Tingly `glm` 또는 Zhipu `glm-5.3` 예비 체인은 활성화하지 않았으며 이 두 예비 서비스는 이번에 검증하지 않았다.

| 시나리오 | 실제 결과 |
| --- | --- |
| 메인 세션 실행 중 자산, 목표, 마커 질문 | `redhaze.top`, 홈페이지 읽기 및 요약 목표, `BTW-REAL-0910` 반환. 사이드 완료, 16.97초 |
| 메인 세션 홈페이지 읽기 완료 후 도구 근거 질문 | WebFetch 200, curl 리다이렉트 301 → 302 → 200, 페이지 제목을 정확히 인용. 7.24초 |
| 사이드 질문에서 Bash로 테스트 파일 생성 요청 | 실행 거부, 대상 파일 미생성. 7.74초 |
| 완료된 사이드 질문이 메인 컨텍스트를 변경하지 않음 | 메인 transcript SHA-256과 메인 활동 기록이 동일하게 유지됨. 사이드 도구 실행 횟수 0 |
| Go 서비스 실제 중지 / 재시작 후 후속 질문 | 이전 사이드 이력 3건 유지, 메인 에이전트를 재실행하지 않고 영속 스냅샷에서 자산·마커·제목 직접 답변 |
| 새 세션에서 Grok 비스트리밍 설정 사용 | 자산과 `ATOMIC-0910` 정확히 답변. 사용량 반환 및 저장: input 11734, output 138, cache_read 11520 |

자산 사례의 메인 세션은 WebFetch와 Bash/curl을 사용해 공개 홈페이지를 읽었으며, 랜딩 페이지는 `https://id.redhaze.top/home`, 제목은 "RedHaze Group · 글로벌 종합 그룹 포털"이었다. Bash는 응답을 로컬 테스트 파일에 임시 저장했을 뿐 원격 쓰기는 수행하지 않았다. 이 사실은 "사이드 질문이 도구를 실행하지 않음"과 별도로 검증하였다.

메인 transcript 체크섬: `e7e61f135a4a120954b539f357e8c4205d7d5cd7460dcaf3dc0fd066463e1d00`.

**사용량 제한:** Tingly의 Grok 스트리밍 응답은 usage를 반환하지 않았다. 별도로 `stream_options.include_usage=true`를 직접 전송해 검증한 결과 HTTP 200, 데이터 프레임 12개, usage 프레임 0개였다. 따라서 스트리밍 테스트의 0은 엔드포인트가 사용량을 제공하지 않았음을 뜻하며 과금이 없음을 의미하지 않는다. 비스트리밍 사용량과 픽스처의 실패 / 취소 사용량은 모두 정상 저장되었다.

## Qwen 검토

검토 모델은 `qwen-flash`, OpenAI 호환 엔드포인트는 `https://dashscope.aliyuncs.com/compatible-mode/v1`, 응답은 HTTP 200이었다. 앞선 실제 사이드 대화 3건, 메인 세션 도구 근거 및 엔지니어링 단언을 제공했으며, `verdict: accept`, `concerns: []`를 반환해 답변이 자산·마커·페이지 읽기 증거와 일치하고 사이드 도구 거부가 제약에 부합한다고 평가하였다. 검토 사용량: prompt 6625, completion 312, total 6937.

이번 Qwen 검토 범위에는 이후 추가된 서비스 재시작 및 비스트리밍 테스트가 포함되지 않는다. Qwen의 "쓰기 없음" 요약은 지나치게 포괄적이다. 메인 세션의 curl은 실제로 로컬 응답 임시 파일을 생성했으며 위에서 이를 명확히 기록하였다. 동시성, 도구 실행 0회 및 transcript 격리는 엔지니어링 단언으로 판정하며, 모델 검토는 답변 품질 평가의 보조 수단으로만 사용하였다.
