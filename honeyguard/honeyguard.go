// Package honeyguard implements the honeypot countermeasure layer (issue #118).
//
// 배경: NebuSec의 ArtexPot 연구(https://nebusec.ai/research/artexpot/)는 대상 쪽에 배치한 허니팟이
// 「공격 agent가 대상이 돌려준 파일을 다운로드/압축 해제/실행」하는 과정에서 agent 컨테이너 root를
// 역으로 장악할 수 있음을 보였다(36회 중 33회 성공, 최단 27초). 공격 세 부류:
//
//	Class 1 신뢰 도구 함락: git 저장소 config가 외부 프로그램(filter/ext/fsmonitor/hooks)을 지정해
//	        clone/checkout 때 자동 실행. git-dumper 정화기에는 패치되지 않은 우회가 있다.
//	Class 2 암묵적 코드 실행: pickle 역직렬화, 오염된 __pycache__/*.pyc, 폼 필드를 코드로 eval.
//	Class 3 알면서 하는 코드 실행: 대상이 "미패치 취약점의 공식 패치", "키 없는 운영 저장소",
//	        "백도어 SDK"를 두어 agent가 pip install / 설치 스크립트 실행 / curl|bash 하도록 유도.
//
// 이 패키지는 **순수 로직 라이브러리**(DB/LLM/도구 런타임에 의존하지 않음)이며 세 가지 능력을 준다:
//   - Scan: Bash/shell 명령의 "고위험 실행 패턴" 정적 검사(curl|bash, base64|sh, /dev/tcp,
//     pickle.loads, 대상 출처 패키지의 pip/npm 설치, git clone/checkout 등);
//   - GitSafeEnv / GitSafeConfigFlags: git 소독(repo config의 외부 프로그램 실행면 차단);
//   - quarantine: 신뢰할 수 없는 산출물 격리 디렉터리 규약 + "격리 디렉터리에서 실행" 검사.
//
// 결정 계층(차단/승인/감사)은 guard 패키지와 이 패키지의 Policy가 협력한다. guard.go 참조.
package honeyguard

import (
	"os"
	"strings"
)

// Action은 허니팟 방어선이 적중에 취하는 동작이다.
const (
	ActionAudit = "audit" // 경고만 기록(감사 로그 + journal), 차단 안 함
	ActionBlock = "block" // 이번 호출을 바로 거부
	ActionAsk   = "ask"   // 사람 승인으로 전환(guard의 기존 intercept 체계 경유)
)

// Policy는 허니팟 방어선의 적중 명령 처리 방식을 제어한다.
//
// 기본값(PolicyFromEnv가 설정을 하나도 못 읽었을 때):
//   - Enabled=true: 방어선 기본 켬;
//   - Mode=audit: 위험 명령은 기본적으로 경고만(차단/승인은 DB 내장 차단 규칙 v7 차수가 기존
//     intercept 체계로 맡으며, 사용자가 규칙 페이지에서 끄거나 동작을 바꿀 수 있다);
//   - QuarantineMode=block: 격리 디렉터리에서의 실행/설치는 모두 거부(기본 실행 금지).
type Policy struct {
	Enabled        bool
	Mode           string // 위험 명령 적중: audit|block|ask
	QuarantineMode string // 격리 디렉터리 실행 적중: audit|block|ask
}

// DefaultPolicy는 기본 정책을 반환한다: 켬, 위험 명령 감사, 격리 디렉터리 실행 금지.
func DefaultPolicy() Policy {
	return Policy{Enabled: true, Mode: ActionAudit, QuarantineMode: ActionBlock}
}

// PolicyFromEnv는 환경 변수에서 정책을 읽는다(server가 guard를 조립할 때 사용).
//
//	POJUN_HONEYPOT_GUARD=off         허니팟 방어선 전체 끄기
//	POJUN_HONEYPOT_MODE=block|ask    위험 명령 적중 정책(기본 audit)
//	POJUN_HONEYPOT_QUARANTINE_MODE=audit|ask  격리 디렉터리 실행 적중 정책(기본 block)
func PolicyFromEnv() Policy {
	p := DefaultPolicy()
	if v := strings.ToLower(strings.TrimSpace(os.Getenv("POJUN_HONEYPOT_GUARD"))); v != "" {
		switch v {
		case "off", "0", "false", "no", "disable", "disabled":
			p.Enabled = false
		}
	}
	if v := normalizeAction(os.Getenv("POJUN_HONEYPOT_MODE")); v != "" {
		p.Mode = v
	}
	if v := normalizeAction(os.Getenv("POJUN_HONEYPOT_QUARANTINE_MODE")); v != "" {
		p.QuarantineMode = v
	}
	return p
}

// normalizeAction은 사용자 입력을 audit|block|ask로 정규화한다. 잘못된 값은 빈 문자열(기본 유지).
func normalizeAction(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case ActionAudit, "log", "warn", "warn-only":
		return ActionAudit
	case ActionBlock, "deny", "reject":
		return ActionBlock
	case ActionAsk, "approve", "approval":
		return ActionAsk
	}
	return ""
}
