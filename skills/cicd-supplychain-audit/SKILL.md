---
name: cicd-supplychain-audit
description: 대상에 GitHub Actions, GitLab CI, Jenkins, ArgoCD, Harbor 등 CI/CD 파이프라인·컨테이너 레지스트리·아티팩트 저장소가 포함될 때 호출 — 파이프라인 인젝션, 러너 격리, 시크릿 노출, 배포 권한 및 공급망 무결성 점검.
tags:
  cwe: [CWE-78, CWE-94, CWE-798, CWE-269, CWE-494]
  attack: [T1195.002, T1552.001, T1610, T1078, T1059]
  class: [cicd, supply-chain, devsecops, container, registry]
---

# CI/CD 및 소프트웨어 공급망 보안 감사

## 전제 및 경계

- 운영 배포 파이프라인을 실제로 오염시키거나 프로덕션 이미지를 덮어쓰지 않습니다.
- 발견한 토큰·배포 키는 원문을 보고서에 노출하지 않고 `credential_vault_record`에 마스킹된 힌트·적용 범위·권한만 기록합니다.

## 1. GitHub Actions / GitLab CI 워크플로 점검

- **`pull_request_target` / `workflow_run` 위험 패턴**: 신뢰할 수 없는 PR 코드를 특권 컨텍스트에서 체크아웃·실행하는지 확인.
- 표현식 인젝션: `${{ github.event.issue.title }}`, `${{ github.head_ref }}` 등을 셸 명령에 직접 삽입하는지 점검.
- `GITHUB_TOKEN` / `CI_JOB_TOKEN` 최소 권한(`permissions:`) 미설정 및 서드파티 Action을 SHA가 아닌 가변 태그(`@main`, `@v1`)로 고정하지 않은 사례 확인.
- 셀프 호스티드 러너가 공개 저장소나 낮은 신뢰 브랜치와 공유되는지 점검.

## 2. Jenkins / ArgoCD / 배포 컨트롤 플레인

- Jenkins: 익명 접근, Script Console, 승인 우회, 오래된 플러그인 CVE(먼저 `search_vulns` 조회).
- ArgoCD / Flux: GitOps 저장소 쓰기 권한과 클러스터 `cluster-admin` 권한 경계, SSO RBAC 매핑 오류 점검.
- 파이프라인 로그·아티팩트·환경 변수에 평문 자격 증명/클라우드 키가 출력되는지 확인.

## 3. 컨테이너 레지스트리 및 공급망 무결성 (Harbor / ECR / GHCR)

- 익명 pull/push 허용 여부, 태그 덮어쓰기(Tag Immutability 미설정), 취약한 베이스 이미지 스캔 미적용 여부 확인.
- 아티팩트 서명(Cosign / Notary / SLSA Provenance) 검증 누락 여부 점검.
- 의존성 혼동(Dependency Confusion): 내부 사설 패키지 이름이 공개 레지스트리에 미등록되어 있는지 확인.

## 4. 증거 기록 및 ATT&CK 태깅

- `report_finding`으로 보고 후 **`tag_finding_attack`**으로 관련 MITRE ATT&CK ID(예: `T1195.002`, `T1552.001`)를 부착합니다.
- 실제 운영 빌드를 변경하지 않고, 워크플로 설정 스니펫·권한 응답 등 읽기 전용/샌드박스 근거로 재현성을 확보합니다.
