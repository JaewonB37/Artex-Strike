# 조사 출처 및 활용 경계

> 이 문서는 `business-fraud-testing` 조사 시 참고한 공개 자료, 라이선스/활용 방식, 참고 포인트를 기록한다.
> 원칙: **자체 작성 요약 + 링크만 기재**하며, 원문 본문·코드·이미지·데이터셋을 복제하지 않는다. 라이선스가 불명확한 경우 링크와 아이디어만 참고한다.

## 1. 프레임워크/분류 체계

| 출처 | 주소 | 라이선스/약관 | 활용 방식 |
|---|---|---|---|
| MITRE CTID Fraud Matrix | https://ctid.mitre.org/fraud | MITRE 이용 약관 (출처 표기 필요) | 단계/기법 분류 프레임워크, 자체 요약 작성; 매트릭스 원문 미복제 |
| MITRE ATT&CK | https://attack.mitre.org/ | MITRE 이용 약관 | 계정/진입점/탐지 회피 관련 전술 ID 매핑, 자체 요약 작성 |
| OWASP WSTG (비즈니스 로직 테스트) | https://owasp.org/www-project-web-security-testing-guide/ | CC BY-SA 4.0 | **자체 요약 + 링크**, 단락 통째 이식 금지(SA 라이선스 오염 방지) |
| PortSwigger Web Security Academy (로직 취약점) | https://portswigger.net/web-security/logic-flaws | 저작권 보호 콘텐츠 | **링크만 제공**, 본문/실습 내용 미복제 |

## 2. 리스크 통제/부정 탐지 지식베이스

| 출처 | 주소 | 라이선스/약관 | 활용 방식 |
|---|---|---|---|
| FraudFlow (RiskFlow Labs) | https://github.com/riskflow-labs/FraudFLow | Apache-2.0 | "산업—시나리오—체인—단계—수법—시그널—통제 지점" 구조 참고; 데이터 파일 미복제; 변형 부분 출처 표기 |
| risk-hub | https://github.com/zhengpeitao/risk-hub | 라이선스 미표기 | **링크/아이디어만 참고**; README/글 본문 미복제 |
| awesome-risk-control | https://github.com/yangliang1415/awesome-risk-control | 라이선스 미표기 | **링크/아이디어만 참고**; 규칙 엔진/피처 스토어 등 개념 자체 요약 |
| AI4Risk/awesome-fraud-detection | https://github.com/AI4Risk/awesome-fraud-detection | Apache-2.0 (저장소 LICENSE 기준) | 논문/데이터셋 인덱스, 링크만 제공; 데이터셋 다운로드/재배포 금지 |
| safe-graph/graph-fraud-detection-papers | https://github.com/safe-graph/graph-fraud-detection-papers | 저장소 LICENSE 참조 | 그래프 기법/데이터셋 인덱스, 링크만 제공 |
| FeeiCN/security-engineering | https://github.com/FeeiCN/security-engineering | 라이선스 미표기 | 로직 결함/비즈니스 악용 분류 아이디어, 링크만 제공; 챕터 미복제 |
| MISP | https://github.com/MISP/MISP | AGPL-3.0 | 위협 인텔리전스 플랫폼/인텔리전스 공유 개념 참고용, 코드 미통합 |
| StalkPhish | https://github.com/t3l3machus/StalkPhish | 저장소 LICENSE 참조 | 피싱 키트 인텔리전스 아이디어, 링크만 제공; 코드/샘플 미복제 |

## 3. 산업 보고서/공개 연구

| 출처 | 주소 | 활용 방식 |
|---|---|---|
| ThreatHunter: 인터넷 블랙/그레이 마켓 연구/연례 보고서 | https://www.threathunter.cn/research/topics/black-grey-industry | 공개 보고서; 사실/동향 인용 및 출처 표기, 단락 통째 복제 금지 |
| 중국 금융 블랙/그레이 마켓 거버넌스 연구 보고서(2025) | 공개 PDF (미디어/연구기관 전재) | 분류/동향 인용, 보고서명 표기; 차트/장문 복제 금지 |
| 민생은행: 블랙/그레이 마켓 사기 분석 및 사기 리스크 대응 모델 체계 연구 | https://www.secrss.com/articles/57362 | "로직 우회/변조/위장/요소 탈취/자동 조작/인증 위조/수익화 세탁" 분류 아이디어 인용, 자체 요약 작성 |
| 경제관찰망/텐센트 시큐리티 등 공개 보도 | 미디어 링크 | 배경 참고용으로만 활용하며 사실 단정 금지; 비율/규모 데이터는 출처와 연도 표기 |

## 4. 참고 포인트 (자체 작성 콘텐츠로 전환 완료)

- **7단계 체인**: 정찰/정보 수집 → 자원 → 신원/계정 → 진입점 → 탐지 회피 → 악용 → 수익화;
- **자원 상업화**: 휴대폰 번호/문자 인증 대행, 기기/클라우드 폰, 프록시/주거용 IP, 계정 팜, 데이터 자원, 결제 채널;
- **자동화 봇 vs 실사용자 크라우드소싱**: 단일 계정 특징 vs 연관 그래프;
- **시나리오 매트릭스**: 가입/초대, 마케팅 혜택, 거래 환불, 콘텐츠 리뷰, KYC, 조직 수익화;
- **통제 지점**: 자격 유일성, 서버 측 재계산, 멱등성, 빈도 제한, 그래프 연관 분석, 수동 재심사, 비용 관점;
- **AI 동향**: 합성 자료, AI 리뷰/환불 증거, Agent 자동화; 탐지/검증만 다루며 제작 방법은 다루지 않는다.

## 5. 명확히 하지 않는 사항

- 서드파티 README/글/보고서 본문, 차트, 데이터셋, 코드를 복제하지 않는다;
- 인증 대행/프록시/계정/데이터/CAPTCHA 풀이 플랫폼의 명칭, 주소, 연락처, 구매 절차를 제공하지 않는다;
- 실제 신분증/얼굴/거래내역서/계약서 제작 방법을 제공하지 않는다;
- 자금 조작, 자금 세탁, 머니 뮬, 차지백의 구체적 실행 절차를 제공하지 않는다;
- 백신 우회/EDR 우회, C2 커스터마이징, 주거용 IP 풀 운영 방법을 제공하지 않는다.

출처 라이선스가 위 내용과 일치하지 않음이 발견되면, 먼저 관련 콘텐츠를 비활성화하고 `docs/情报与内容源许可清单.md`를 업데이트한 뒤 유지 여부를 결정한다.
