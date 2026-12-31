// Package pocrunner는 공개 취약점 인텔에서 수집한 PoC 코드를 외부 환경과 격리된 Docker
// 샌드박스에서 실행해, "실제로 작동함"이 관측된 PoC만 verified_pocs로 승격 저장하는 검증 랩이다.
//
// 설계 문서: docs/poc-validation-system-2026-12-31.md
//
// 안전 원칙(필수):
//   - 수집물은 전부 신뢰 불가(untrusted)다. 실행 전 정적 분류로 risk 라벨을 붙이고, blocked는 실행하지 않는다.
//   - 실행은 egress-deny가 기본이다. PoC가 실제 외부 호스트를 때리지 못하게, 네트워크는 격리 전용망 또는
//     network=none으로만 연결한다(sandbox_docker.go). "작동 판정"은 실행 성공이 아니라 관측 가능한
//     영향(marker/oast/matcher)으로만 한다.
//   - 이 패키지는 자율 엔진/에이전트 도구에 아직 연결하지 않는다(다음 단계). 라이브러리 + DB + 판정만 제공한다.
package pocrunner

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Runner는 PoC 실행 방식이다.
type Runner string

const (
	RunnerNuclei Runner = "nuclei" // nuclei 템플릿(payload = 템플릿 상대 경로)
	RunnerScript Runner = "script" // 단일 스크립트(payload = 코드 본문; python/sh 등)
)

// Risk는 정적 분류 라벨이다. blocked는 실행 큐에 들어가지 않는다.
type Risk string

const (
	RiskUnknown    Risk = "unknown"
	RiskSafe       Risk = "safe"
	RiskSuspicious Risk = "suspicious"
	RiskBlocked    Risk = "blocked"
)

// Oracle은 "작동함"을 판정한 근거다.
type Oracle string

const (
	OracleMarker  Oracle = "marker"  // 대상 안에 심은 마커를 실행 결과에서 관측(가장 강함)
	OracleOAST    Oracle = "oast"    // 샌드박스→리스너 아웃오브밴드 콜백 관측
	OracleMatcher Oracle = "matcher" // nuclei 등 매처가 적중(상대적으로 약함)
	OracleNone    Oracle = ""
)

// Confidence는 판정 신뢰도다. confirmed만 기본 저장 대상이다(설계 문서 참조).
type Confidence string

const (
	Confirmed     Confidence = "confirmed"
	Probable      Confidence = "probable"
	Inconclusive  Confidence = "inconclusive"
)

// Candidate는 검증 큐의 한 항목이다.
type Candidate struct {
	ID          int64
	CVEID       string
	Source      string
	URL         string
	Runner      Runner
	Payload     string // nuclei: 템플릿 상대 경로 / script: 코드 본문
	Body        string // 다운로드한 PoC 원문(있으면). 승격 시 payload 스냅샷으로 쓰인다.
	TargetImage string // 격리 대상 컨테이너 이미지(없으면 대상 비의존 PoC)
	TargetReady string // 대상 준비 완료 판정(헬스 명령/HTTP), 선택
	Risk        Risk
	Attempts    int
}

// RunSpec은 샌드박스 1회 실행 입력이다.
type RunSpec struct {
	Candidate Candidate
	Marker    string        // 대상/출력에서 찾을 고유 마커(OracleMarker 판정용)
	Timeout   time.Duration // 벽시계 상한
}

// RunResult는 샌드박스 1회 실행의 관측 결과다.
type RunResult struct {
	MatcherHit bool   // nuclei 등 매처 적중
	MarkerSeen bool   // 출력에서 마커 관측
	OASTSeen   bool   // 아웃오브밴드 콜백 관측(호출 측이 리스너로 확인해 주입)
	ExitCode   int    // 러너 종료 코드
	Stdout     string // 미리보기(상한 적용)
	Stderr     string
	Err        string // 샌드박스 자체 오류(러너 실패와 구분)
}

// Verdict는 판정 결과다.
type Verdict struct {
	Verified   bool
	Oracle     Oracle
	Confidence Confidence
	Evidence   string
}

// Judge는 실행 결과를 보고 "작동 여부"를 판정하는 순수 함수다(테스트 가능, 부작용 없음).
//
// 우선순위: marker/oast(관측된 영향) = confirmed > matcher(적중만) = probable.
// 러너가 정상 종료했더라도 관측 가능한 영향이 없으면 작동으로 보지 않는다(거짓 양성 방지).
func Judge(c Candidate, r RunResult) Verdict {
	switch {
	case r.MarkerSeen:
		return Verdict{true, OracleMarker, Confirmed, "대상/출력에서 고유 마커 관측"}
	case r.OASTSeen:
		return Verdict{true, OracleOAST, Confirmed, "샌드박스에서 아웃오브밴드 콜백 관측"}
	case r.MatcherHit:
		return Verdict{true, OracleMatcher, Probable, "러너 매처 적중(영향 직접 관측은 아님)"}
	default:
		ev := "작동 근거 없음"
		if strings.TrimSpace(r.Err) != "" {
			ev = "샌드박스 오류: " + firstLine(r.Err, 200)
		} else if r.ExitCode != 0 {
			ev = fmt.Sprintf("러너 비정상 종료(exit=%d)", r.ExitCode)
		}
		return Verdict{false, OracleNone, Inconclusive, ev}
	}
}

// Sandbox는 격리된 1회 실행기다. 구현은 DockerSandbox(실제)와 테스트용 fake가 있다.
type Sandbox interface {
	// Available은 이 샌드박스를 지금 쓸 수 있는지(예: docker 존재) 보고한다.
	Available() bool
	// Run은 spec을 격리 실행하고 관측 결과를 돌려준다. 샌드박스 자체 실패만 error로 반환하고,
	// 러너의 실패(exit!=0)는 RunResult에 담아 정상 반환한다.
	Run(ctx context.Context, spec RunSpec) (RunResult, error)
}

// Store는 후보 큐와 검증 결과 영속화다. db 백엔드 구현은 store.go에 있다.
type Store interface {
	// NextPending은 실행 가능한(blocked 아님) 다음 pending 후보 하나를 running으로 잠그고 반환한다.
	// 없으면 ok=false.
	NextPending(ctx context.Context) (Candidate, bool, error)
	// SaveVerified는 후보를 verified로 표시하고 verified_pocs에 승격 저장한다.
	SaveVerified(ctx context.Context, c Candidate, v Verdict, r RunResult, envDigest string) error
	// MarkFailed는 후보를 failed로 표시하고 사유를 남긴다(무한 재시도 방지).
	MarkFailed(ctx context.Context, c Candidate, reason string) error
	// MarkSkipped는 실행하지 않고 건너뛴 후보(예: blocked, 샌드박스 불가)를 기록한다.
	MarkSkipped(ctx context.Context, c Candidate, reason string) error
}

// Config는 Verifier 동작 파라미터다.
type Config struct {
	Timeout    time.Duration // 1회 실행 상한(기본 2분, 최대 10분)
	MarkerSeed string        // 마커 생성 접두사(기본 "PJ-POC")
}

func (c Config) timeout() time.Duration {
	switch {
	case c.Timeout <= 0:
		return 2 * time.Minute
	case c.Timeout > 10*time.Minute:
		return 10 * time.Minute
	default:
		return c.Timeout
	}
}

// Verifier는 후보 하나를 뽑아 격리 실행 → 판정 → 영속화하는 오케스트레이터다.
type Verifier struct {
	Sandbox Sandbox
	Store   Store
	Cfg     Config
	// EnvDigest는 실행 환경 지문을 돌려준다(선택; nil이면 빈 문자열). 이미지 digest 등.
	EnvDigest func(c Candidate) string
}

// VerifyOne은 pending 후보 하나를 처리한다. 처리할 후보가 있었으면 processed=true.
//
//   - blocked 후보: 실행하지 않고 skipped.
//   - 샌드박스 불가: skipped(사유 기록) — 작동 미확인이지 실패가 아니다.
//   - 작동 관측: SaveVerified. 그 외: MarkFailed.
func (v *Verifier) VerifyOne(ctx context.Context) (processed bool, err error) {
	c, ok, err := v.Store.NextPending(ctx)
	if err != nil || !ok {
		return false, err
	}
	if c.Risk == RiskBlocked {
		return true, v.Store.MarkSkipped(ctx, c, "정적 분류 blocked — 실행하지 않음")
	}
	if v.Sandbox == nil || !v.Sandbox.Available() {
		return true, v.Store.MarkSkipped(ctx, c, "샌드박스 사용 불가(docker 미설치/비활성)")
	}

	marker := fmt.Sprintf("%s-%d-%s", markerSeed(v.Cfg.MarkerSeed), c.ID, sanitizeCVE(c.CVEID))
	res, runErr := v.Sandbox.Run(ctx, RunSpec{Candidate: c, Marker: marker, Timeout: v.Cfg.timeout()})
	if runErr != nil {
		return true, v.Store.MarkFailed(ctx, c, "샌드박스 실행 오류: "+firstLine(runErr.Error(), 200))
	}

	verdict := Judge(c, res)
	if !verdict.Verified {
		return true, v.Store.MarkFailed(ctx, c, verdict.Evidence)
	}
	digest := ""
	if v.EnvDigest != nil {
		digest = v.EnvDigest(c)
	}
	return true, v.Store.SaveVerified(ctx, c, verdict, res, digest)
}

func markerSeed(s string) string {
	if strings.TrimSpace(s) == "" {
		return "PJ-POC"
	}
	return s
}

// sanitizeCVE는 마커에 넣을 수 있게 CVE/KVE id를 영숫자와 하이픈으로 제한한다.
func sanitizeCVE(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9', r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r == '-':
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "x"
	}
	return b.String()
}

// clip은 줄바꿈을 보존하면서 길이만 상한한다(증거 로그용).
func clip(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…(절단됨)"
	}
	return s
}

func firstLine(s string, n int) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > n {
		s = s[:n]
	}
	return strings.TrimSpace(s)
}
