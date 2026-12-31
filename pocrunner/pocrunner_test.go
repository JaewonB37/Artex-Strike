package pocrunner

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// fakeSandbox는 docker 없이 Verifier 로직을 검증하기 위한 테스트 대역이다.
type fakeSandbox struct {
	available bool
	res       RunResult
	err       error
	ran       bool
}

func (f *fakeSandbox) Available() bool { return f.available }
func (f *fakeSandbox) Run(_ context.Context, _ RunSpec) (RunResult, error) {
	f.ran = true
	return f.res, f.err
}

// memStore는 Store의 인메모리 대역이다.
type memStore struct {
	pending  []Candidate
	verified []Candidate
	failed   map[int64]string
	skipped  map[int64]string
}

func newMemStore(pending ...Candidate) *memStore {
	return &memStore{pending: pending, failed: map[int64]string{}, skipped: map[int64]string{}}
}
func (m *memStore) NextPending(context.Context) (Candidate, bool, error) {
	if len(m.pending) == 0 {
		return Candidate{}, false, nil
	}
	c := m.pending[0]
	m.pending = m.pending[1:]
	return c, true, nil
}
func (m *memStore) SaveVerified(_ context.Context, c Candidate, _ Verdict, _ RunResult, _ string) error {
	m.verified = append(m.verified, c)
	return nil
}
func (m *memStore) MarkFailed(_ context.Context, c Candidate, reason string) error {
	m.failed[c.ID] = reason
	return nil
}
func (m *memStore) MarkSkipped(_ context.Context, c Candidate, reason string) error {
	m.skipped[c.ID] = reason
	return nil
}

func TestJudgePrefersObservedImpact(t *testing.T) {
	c := Candidate{Runner: RunnerNuclei}
	cases := []struct {
		name   string
		res    RunResult
		want   bool
		oracle Oracle
		conf   Confidence
	}{
		{"marker가 가장 강함", RunResult{MarkerSeen: true, MatcherHit: true}, true, OracleMarker, Confirmed},
		{"oast도 confirmed", RunResult{OASTSeen: true}, true, OracleOAST, Confirmed},
		{"matcher만이면 probable", RunResult{MatcherHit: true}, true, OracleMatcher, Probable},
		{"정상종료라도 영향 없으면 미작동", RunResult{ExitCode: 0}, false, OracleNone, Inconclusive},
		{"비정상종료는 미작동", RunResult{ExitCode: 2}, false, OracleNone, Inconclusive},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := Judge(c, tc.res)
			if v.Verified != tc.want || v.Oracle != tc.oracle || v.Confidence != tc.conf {
				t.Fatalf("Judge=%+v, 기대 verified=%v oracle=%s conf=%s", v, tc.want, tc.oracle, tc.conf)
			}
		})
	}
}

func TestVerifyOneBlockedIsSkippedNotRun(t *testing.T) {
	st := newMemStore(Candidate{ID: 1, Risk: RiskBlocked, Runner: RunnerNuclei})
	sb := &fakeSandbox{available: true, res: RunResult{MarkerSeen: true}}
	v := &Verifier{Sandbox: sb, Store: st}

	processed, err := v.VerifyOne(context.Background())
	if err != nil || !processed {
		t.Fatalf("processed=%v err=%v", processed, err)
	}
	if sb.ran {
		t.Fatal("blocked 후보는 실행하면 안 된다")
	}
	if _, ok := st.skipped[1]; !ok {
		t.Fatal("blocked 후보는 skipped로 기록돼야 한다")
	}
	if len(st.verified) != 0 {
		t.Fatal("blocked 후보가 verified로 승격됐다")
	}
}

func TestVerifyOneSandboxUnavailableSkips(t *testing.T) {
	st := newMemStore(Candidate{ID: 7, Runner: RunnerNuclei})
	v := &Verifier{Sandbox: &fakeSandbox{available: false}, Store: st}
	if _, err := v.VerifyOne(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok := st.skipped[7]; !ok {
		t.Fatal("샌드박스 불가면 skipped여야 한다(failed 아님)")
	}
}

func TestVerifyOneWorkingPocPromoted(t *testing.T) {
	st := newMemStore(Candidate{ID: 3, CVEID: "CVE-2024-1234", Runner: RunnerNuclei})
	sb := &fakeSandbox{available: true, res: RunResult{MatcherHit: true}}
	v := &Verifier{Sandbox: sb, Store: st, EnvDigest: func(Candidate) string { return "img@sha256:abc" }}
	if _, err := v.VerifyOne(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(st.verified) != 1 || st.verified[0].ID != 3 {
		t.Fatalf("작동 PoC가 승격되지 않음: %+v", st.verified)
	}
}

func TestVerifyOneNonWorkingFails(t *testing.T) {
	st := newMemStore(Candidate{ID: 9, Runner: RunnerNuclei})
	sb := &fakeSandbox{available: true, res: RunResult{ExitCode: 1}}
	v := &Verifier{Sandbox: sb, Store: st}
	if _, err := v.VerifyOne(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok := st.failed[9]; !ok {
		t.Fatal("미작동 PoC는 failed여야 한다")
	}
}

func TestVerifyOneSandboxErrorFails(t *testing.T) {
	st := newMemStore(Candidate{ID: 11, Runner: RunnerNuclei})
	sb := &fakeSandbox{available: true, err: errors.New("docker daemon unreachable")}
	v := &Verifier{Sandbox: sb, Store: st}
	if _, err := v.VerifyOne(context.Background()); err != nil {
		t.Fatal(err)
	}
	if msg, ok := st.failed[11]; !ok || !strings.Contains(msg, "docker") {
		t.Fatalf("샌드박스 오류가 failed 사유에 안 남음: %q", msg)
	}
}

func TestVerifyOneNoPending(t *testing.T) {
	v := &Verifier{Sandbox: &fakeSandbox{available: true}, Store: newMemStore()}
	processed, err := v.VerifyOne(context.Background())
	if err != nil || processed {
		t.Fatalf("빈 큐: processed=%v err=%v", processed, err)
	}
}

func TestHardenedRunArgsEnforcesIsolation(t *testing.T) {
	spec := RunSpec{
		Candidate: Candidate{Runner: RunnerNuclei, Payload: "cves/2024/CVE-2024-1234.yaml"},
		Marker:    "PJ-POC-3-CVE-2024-1234",
	}
	args := hardenedRunArgs("pojun/pocrunner:latest", "none", spec)
	joined := strings.Join(args, " ")

	must := []string{
		"--network none",        // egress 차단
		"--read-only",           // 파일시스템 불변
		"--cap-drop ALL",        // 권한 제거
		"no-new-privileges",     // 권한 상승 차단
		"--user 10001:10001",    // 비루트
		"--pids-limit 256",      // fork bomb 방어
		"--memory 512m",         // 메모리 상한
		"--rm",                  // 흔적 제거
		"PJ_MARKER=PJ-POC-3-CVE-2024-1234",
	}
	for _, m := range must {
		if !strings.Contains(joined, m) {
			t.Errorf("격리 인자 누락: %q\n전체: %s", m, joined)
		}
	}
	// 템플릿 경로가 nuclei 명령에 포함돼야 한다.
	if !strings.Contains(joined, "cves/2024/CVE-2024-1234.yaml") {
		t.Errorf("nuclei 템플릿 경로 누락: %s", joined)
	}
	// 이미지 인자 앞까지는 docker 플래그, 이미지 뒤부터가 러너 명령이어야 한다.
	if args[0] != "run" {
		t.Errorf("첫 인자는 run이어야 한다: %v", args)
	}
}

func TestMatcherHitRequiresNucleiJSONL(t *testing.T) {
	hit := `{"template-id":"CVE-2024-1234","matched-at":"http://t:8080/x"}`
	if !matcherHit(RunnerNuclei, hit) {
		t.Error("nuclei jsonl 매칭 줄을 적중으로 인식해야 한다")
	}
	if matcherHit(RunnerNuclei, "no match here\n") {
		t.Error("매칭 없는 출력을 적중으로 보면 안 된다")
	}
	if matcherHit(RunnerScript, hit) {
		t.Error("script 러너에는 nuclei 매처 판정을 적용하면 안 된다")
	}
}
