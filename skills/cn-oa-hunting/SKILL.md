---
name: cn-oa-hunting
description: 중국산 OA/ERP/리포트 전문(Seeyon, Weaver, Tongda, Landray, RuoYi, JeecgBoot, Yonyou, Kingdee, FanRuan, Sangfor, Hikvision/Dahua). 핑거프린트가 이 제품들에 적중했거나 미인증/업로드/역직렬화 면을 판단해야 할 때 호출.
tags:
  cwe: [CWE-306, CWE-434, CWE-502, CWE-89]
  attack: [T1190, T1059]
  class: [cn, oa, erp, middleware]
---

# 중국산 OA/ERP/리포트 전문

## 공통 절차

1. **핑거프린트**: 로그인 페이지 저작권 표기/정적 리소스/경로 접두사(`/seeyon/`, `/wui/`, `/general/`,
   `/ekp/`, `/jeecg-boot/`, `/webroot/decision`). 제품과 버전을 기록합니다.
2. **미인증 면**: 로그인/회원가입/비밀번호 찾기/API/파일 다운로드/업로드/예약 작업/리포트.
3. **버전 대조**: `search_vulns`로 벤더/제품/CVE를 조회합니다. 중국산 제품은 NVD 커버리지가 불완전하므로
   벤더 공지 + 동작 검증을 기준으로 삼습니다. CVE 절차의 세부 사항은 `component-vuln-intel`을 참조하세요.
4. **동작 검증**: 미인증 데이터, 업로드 파싱, SQL 불리언/시간, 역직렬화 OOB;
   유형마다 최소 요청부터 시작해 응답에 따라 확대합니다.
5. **증거**: 요청/응답, 계정 역할, 시각, 파일 해시. 업로드에는 고유 marker가 있는 테스트 파일을 씁니다.

## 제품 요약(이 입구들을 먼저 확인)

| 제품 | 흔한 입구 | 우선 검증 |
|---|---|---|
| Seeyon | `/seeyon/`, `/seeyon/rest/`, `ajax.do` | 미인증 API, 업로드 |
| Weaver | `/wui/`, `/weaver/`, `/mobile/plugin/` | 미인증, 파일 읽기/업로드 |
| Tongda | `/general/`, `/ispirit/`, `/module/upload` | 로그인 우회, 업로드 |
| Landray | `/ekp/`, `/ekp/sys/`, `/ekp/interface/` | SSRF, 업로드, 미인증 |
| RuoYi | `/prod-api/`, `/druid/`, `/tool/gen` | Druid, API 미인증 |
| JeecgBoot | `/jeecg-boot/`, `/jmreport/`, `/sys/common/upload` | SQLi, 업로드, 미인증 |
| Yonyou | `/nc/`, `/portal/`, `/nccloud/` | 미인증, 역직렬화 |
| Kingdee | `/eas/`, `/k3cloud/`, `/KDService/` | 미인증, 업로드 |
| FanRuan | `/webroot/decision/`, `/ReportServer` | 미인증 시스템 정보/템플릿 |
| Sangfor | `/por/login_psw.csp`, `/cgi-bin/` | 버전 CVE, 로그인 면 |
| Hikvision/Dahua | `/ISAPI/`, `/cgi-bin/` | 미인증 기기 정보/스냅샷 |

## 오탐

- 경로가 200이지만 공통 로그인 페이지/게이트웨이 페이지를 반환 → 미인증 접근이 아님;
- 버전 번호는 보이지만 이미 핫픽스됨 → 동작 검증;
- 업로드는 성공했지만 접근 불가/파싱 안 됨 → RCE가 아님;
- 역직렬화에서 DNS 반향만 있고 명령/파일 영향이 없음 → OOB 증거로 기록하고 RCE로 바로 쓰지 않음.

## 보고 기준

제품 + 버전 + 입구 + 검증 방식(미인증 응답/업로드 표식/SQL 차이/OOB) + 영향 + 수정
(버전 업그레이드/API 폐쇄/네트워크 격리). 중국 내 SRC 보고서에는 재현 가능한 curl과 계정 역할을 첨부합니다.
