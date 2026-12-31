# 다국어 (i18n) 엔지니어링 규칙

> 2026-12-13 확정. **기능 추가, 카피 추가, 문서 업데이트 시 반드시 본 규칙에 따라 5개 언어 대응을 완료하고 일괄 푸시해야 합니다.**
> 연관 메모리: 5개 언어 엔지니어링 규칙(프로젝트 메모리 동일 항목). CI 게이트: `scripts/i18n-check.mjs`(5개 언어 키 세트 일치 + web 사전과 루트 사전 바이트 단위 일치).

## 아키텍처 요약

- 사전 단일 진실 공급원(SSOT): 저장소 루트 `i18n/locales/{zh-CN,en,ru,ja,ko}.json`. `scripts/sync-i18n.mjs`가 이를 `web/src/lib/i18n/dictionaries/`로 동기화합니다.
- 폴백 체인: 현재 언어 → en → zh-CN → 키 이름. **컴포넌트 폴백은 `tf(key, 중국어 원문, params?)`를 사용하여 키가 누락되더라도 키 이름이 그대로 노출되지 않게 합니다**(`t()`의 두 번째 인자는 fallback이 아니라 params입니다—흔한 오용 사례).
- 상태 관리: 쿠키 `artex_strike_locale`(클라이언트 빠른 경로) + settings 테이블 `ui_locale`(서버 진실 공급원, 업그레이드 시 절대 초기화되지 않음) + `install.sh --lang`(최초 설치 시 기록).
- 마운트: `LocaleGate`(루트 layout) → `useT()`가 `{ locale, t, tf }` 반환.

## 1. 신규 기능/카피 대응 체크리스트

1. 컴포넌트 카피는 `t()/tf()`로 작성합니다. 새 키는 루트 사전 5개 언어에 한 번에 추가하고, **저장 전 반드시 키 정렬**을 수행한 뒤(sync 스크립트가 정렬 순으로 사본을 쓰므로 루트 사전이 무질서하면 i18n-check에 걸림) `sync-i18n.mjs` → `i18n-check.mjs`를 실행합니다.
2. sidebar 신규 페이지: `sidebar-items.ts`의 id는 `nav.<camelCase>` 키로 자동 매핑되며, 그룹 id 1–5는 `nav.domain.*`로 매핑됩니다.
3. 상태 배지: `status.<domain>.<key>` 5개 언어 키(`StatusBadge`가 일괄 소비).
4. mock 데모 내러티브: `web/src/lib/mock/data.ts` 상단의 `L(zh,en,ru,ja,ko)` 헬퍼—신규 내러티브는 반드시 이 헬퍼로 감싸야 4개 외국어 스크린샷에 중국어가 노출되지 않습니다. 이스케이프 문자열이 포함된 경우 행 단위 패치를 사용하고 `\` 개수에 주의하십시오.
5. `auth.ts` 또는 초기 화면에 영향을 주는 코드를 수정한 뒤 재빌드: `cd web && NEXT_PUBLIC_MOCK=1 NEXT_EXPORT=1 npx next build`(worker `0xC0000409` flake 발생 시 재실행하면 통과).

## 2. 검증 (릴리스 전 필수 실행)

1. `node scripts/e2e-locales.mjs` —— 5개 언어 42개 어설션: 로그인 페이지 언어, html lang, 대시보드 제목, 사이드바 5개 도메인, 작업/발견 페이지, 심각도 배지, 언어 전환 → 쿠키 영속화 → 새로고침 유지. 전체 통과해야 합격.
2. 스크린샷 재촬영: `node web/ui-shots-all.cjs`(21페이지 × 5개 언어) + `node web/ui-shots-login.cjs`. 갤러리에 새 페이지 추가 시 `PAGES` 배열 수정 + 5개 언어 README 갤러리 동기화.
3. 프론트엔드 단위 테스트: `cd web && npm test`.

## 3. README 5개 언어판

- 5개 파일 구조 정렬: `README.md`(중국어 메인판) + `README.{en,ru,ja,ko}.md`. 각 파일은 **자기 언어**의 `screenshots/{locale}/`를 참조합니다(예외: 공용 `screenshots/artex-strike-logo.png`).
- 헤더 구조 확정: 언어 전환 줄 → logo(88px) → H1 → 부제목 → 인용문 → badges → 기술 스택 → CTA → 실전 베이스라인 훅 줄 → 860px 대형 이미지 → 캡션. **대형 이미지는 logo와 제목 사이에 두지 마십시오.**
- 신규 기능 릴리스 3종 세트: ①「🆕 최근 주목할 만한 업데이트」표에 행 추가(중국어 먼저 작성 후 4개 언어 동기화); ②숫자 기준 변경 시 5개 언어 전문 동기화(295개 취약점 / 12개 작업 / 56k 호출 / 2,752개 노드 / 24개 스킬 / 92개 도구 / **13개 MCP 프리셋**(과거 10개로 오기된 이력 있음) / 20개 평가 / 5개 언어); ③스크린샷이 구버전이면 재촬영.
- 업데이트 후 리뷰 에이전트로 5개 차원(이미지 참조 유효성, 언어 순수성, 앵커/표/코드 펜스, 숫자 일치, 오역)을 점검하고 P1을 모두 수정한 뒤 푸시합니다.

## 4. 릴리스 공지 (GitHub Issue)

- 언어별 독립 이슈 5개를 운영하며 상단 언어 전환 줄로 상호 링크합니다:
  中文 [#133](https://github.com/JaewonB37/Artex-Strike/issues/133) · English [#157](https://github.com/JaewonB37/Artex-Strike/issues/157) · Русский [#158](https://github.com/JaewonB37/Artex-Strike/issues/158) · 日本語 [#159](https://github.com/JaewonB37/Artex-Strike/issues/159) · 한국어 [#160](https://github.com/JaewonB37/Artex-Strike/issues/160).
- #133/#157/#158이 고정(pin)되어 있습니다(GitHub 고정 상한 3개).
- 공개 채널에는 **가격을 기재하지 않습니다**. 획득 경로 = 개발자 기여 + Telegram `@xingchuan1314` / `xc@xingchuan.org`; 컴플라이언스(준법) 단락은 반드시 유지합니다.
- 내부판 신규 기능 출시 시 5개 이슈 본문에 동기화하여 단락을 추가합니다(`gh issue edit <n> --body-file`).

## 5. 교훈

- 「인프라를 배포했다」≠「번역이 적용되었다」: v0.4.138에서 사전과 전환기만 배포하고 페이지 계층을 연결하지 않아 4개 외국어 스크린샷이 전부 중국어로 나오는 바람에 재작업 지적이 있었습니다. 릴리스 체크리스트에는 반드시 `e2e-locales.mjs` 전체 통과 + 5개 언어 스크린샷 샘플 검수가 포함되어야 합니다.
- E2E 어설션의 기대값은 임의로 번역을 지어내지 말고 사전의 실제 값을 기준으로 작성하십시오.
