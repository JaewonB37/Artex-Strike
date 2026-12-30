---
name: cloud-attack-methods
description: 대상이 클라우드 서비스/컨테이너/K8s를 사용하거나, 클라우드 자격 증명(AK/SK/Token)을 확보했거나, SSRF와 메타데이터 서비스를 발견했을 때 호출 — 클라우드 메타데이터 활용, STS/IAM 권한 상승, 오브젝트 스토리지, K8s 탈출, CI/CD 자격 증명 체인.
tags:
  cwe: [CWE-918, CWE-522, CWE-269, CWE-284]
  attack: [T1552.005, T1078.004, T1611, T1195]
  class: [cloud, kubernetes, container, cicd, metadata]
---

# 클라우드와 컨테이너 공격 기법

## 클라우드 메타데이터(SSRF/명령 실행 후 첫 번째 목적지)

- AWS: `http://169.254.169.254/latest/meta-data/iam/security-credentials/`(IMDSv1);
  IMDSv2는 PUT으로 token을 받아야 함: `TOKEN=$(curl -X PUT -H 'X-aws-ec2-metadata-token-ttl-seconds:21600' http://169.254.169.254/latest/api/token)`;
- 알리바바 클라우드: `http://100.100.100.200/latest/meta-data/`(ram/security-credentials 포함);
- 텐센트 클라우드: `http://metadata.tencentyun.com/latest/meta-data/`;
- GCP: `http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/token`(`Metadata-Flavor: Google` 필요);
- Azure: `http://169.254.169.254/metadata/identity/oauth2/token?api-version=2018-02-01&resource=https://management.azure.com/`(Metadata: true 필요);
- 임시 자격 증명을 얻으면 즉시 권한을 확인합니다(`aws sts get-caller-identity`). **읽기 전용 검증**만 하고 쓰거나 삭제하지 않습니다.

## 클라우드 자격 증명 활용(승인 범위 내)

- AWS: `aws configure` 후 `aws sts get-caller-identity` → `aws iam list-users/list-attached-user-policies`;
  S3: `aws s3 ls`, `aws s3 cp s3://bucket/file -`(읽기 전용 샘플);
- 알리바바 클라우드: `aliyun sts GetCallerIdentity`, `aliyun oss ls`(ossutil 사용);
- 오브젝트 스토리지 직접 연결: bucket 도메인 + 디렉터리 나열 특징(`?prefix=&max-keys=10`). 미인증 나열/다운로드는 L3에 해당;
- 메타데이터로 유출된 AK/SK는 **전문을 fact에 기록**하고(소속 계정/서비스 포함), 출처 파일/API를 명시합니다.

## IAM / STS 권한 상승의 흔한 경로

- `iam:PassRole` + `ec2:RunInstances`(비용이 발생할 수 있으니 신중히);
- `iam:CreatePolicyVersion` / `AttachUserPolicy`로 자체 권한 상승;
- 지나치게 넓은 역할 신뢰 정책(`Principal: *`);
- OIDC 페더레이션 신뢰 오설정(GitHub Actions → AWS, subject 조건에 주의).
> 클라우드에서의 쓰기 작업은 일절 금지합니다. 최대 `simulate-principal-policy`로 권한 면을 검증하는 데까지만 합니다.

## Kubernetes / 컨테이너

- Pod 안에서 먼저 확인: `/var/run/secrets/kubernetes.io/serviceaccount/token`, `env | grep -i kube`;
- token으로 권한 탐지: `kubectl --token=<t> --server=https://kubernetes.default.svc auth can-i --list`;
- 탈출 면: privileged 컨테이너, `hostPath` 마운트, `hostPID/hostNetwork`, docker.sock 마운트
  (`/var/run/docker.sock`으로 호스트 컨테이너 나열 가능);
- 컨테이너 안의 흔한 자격 증명: 환경 변수, ConfigMap 마운트, 이미지 레이어 이력(`docker history`);
- 결론에는 증거가 필요합니다: 호스트 파일 읽기/호스트 프로세스 목록/다른 네임스페이스 자원의 스크린샷.

## CI/CD와 공급망

- Jenkins: `/script` 미인증, `/computer/(master)/script`, 자격 증명 바인딩(credentials 페이지);
- GitLab: CI 변수 유출, `/api/v4/projects` 미인증, runner token;
- GitHub Actions: `pull_request_target` 인젝션, workflow 안의 secrets 참조;
- 의존성 포이즈닝: 내부 npm/pypi 저장소, `.npmrc`/`pip.conf`가 가리키는 내부망 저장소.

## 경계

- 클라우드 컨트롤 플레인에서는 어떤 쓰기 작업도 하지 않습니다(자원 생성, 정책 변경, 데이터 삭제 금지);
- 오브젝트 스토리지는 최소 샘플만 취해 읽을 수 있음을 증명합니다;
- 운영 클러스터의 탈출 검증은 "호스트 파일 읽기 가능"까지만 하고, 다른 테넌트로 측면 이동하지 않습니다.
