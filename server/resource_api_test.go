package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/JaewonB37/Artex-Strike/resource"
)

func TestResourceAPIRequiresExplicitEnablePG(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}

	keys := []string{
		settingResourceAutoTune, settingResourceMode, settingResourceHigh,
		settingResourceCritical, settingResourceAutoPause, settingResourceManual,
		settingWorkers,
	}
	type saved struct {
		value string
		ok    bool
	}
	old := map[string]saved{}
	for _, k := range keys {
		v, ok, gerr := m.pg.GetSetting(k)
		if gerr != nil {
			t.Fatalf("snapshot %s: %v", k, gerr)
		}
		old[k] = saved{v, ok}
	}
	// 복원은 m.Close보다 먼저 실행되어야 하므로(defer LIFO) 같은 defer 안에 묶는다.
	defer func() {
		for k, s := range old {
			if s.ok {
				_ = m.pg.SetSetting(k, s.value)
			} else {
				_, _ = m.pg.Exec(`DELETE FROM settings WHERE key=$1`, k)
			}
		}
		resource.SetPlan(resource.NeutralPlan())
		m.Close()
	}()
	// 리소스 설정과 workers를 비워 「한 번도 설정된 적 없는」 새 DB를 시뮬레이션한다.
	for _, k := range keys {
		if _, err := m.pg.Exec(`DELETE FROM settings WHERE key=$1`, k); err != nil {
			t.Fatalf("delete %s: %v", k, err)
		}
	}

	td := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	s := newTestServer(t, ctx, m, td, td, td)
	defer s.Close()
	defer cancel() // server의 상주 goroutine을 중지한다(리소스 매시간 재계산 등).
	// 테스트 종료 후 프로세스 수준 Go 런타임(GOMAXPROCS/메모리 상한)을 복원해 같은 패키지의 다른 테스트에 영향을 주지 않게 한다.
	defer s.applyGoRuntime(resource.NeutralPlan())
	h := s.Handler()
	tok, err := signJWT(s.currentJWTKey())
	if err != nil {
		t.Fatalf("sign jwt: %v", err)
	}

	do := func(method, path string, body any) (int, map[string]any) {
		var r *http.Request
		if body != nil {
			b, _ := json.Marshal(body)
			r = httptest.NewRequest(method, path, bytes.NewReader(b))
		} else {
			r = httptest.NewRequest(method, path, nil)
		}
		r.Header.Set("Authorization", "Bearer "+tok)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	planOf := func(out map[string]any) map[string]any {
		p, _ := out["plan"].(map[string]any)
		return p
	}
	settingsOf := func(out map[string]any) map[string]any {
		p, _ := out["settings"].(map[string]any)
		return p
	}

	// 1) 기본: 자동 튜닝 꺼짐, 계획 미적용, 유효 workers는 여전히 3.
	code, out := do("GET", "/api/resource", nil)
	if code != 200 {
		t.Fatalf("GET /api/resource = %d (%v)", code, out)
	}
	if got := settingsOf(out)["auto_tune"]; got != false {
		t.Fatalf("default auto_tune = %v, want false", got)
	}
	if got := planOf(out)["enabled"]; got != false {
		t.Fatalf("default plan.enabled = %v, want false", got)
	}
	if got := out["effective"].(map[string]any)["workers"]; got != float64(3) {
		t.Fatalf("default effective workers = %v, want 3", got)
	}
	if got := planOf(out)["max_jobs"]; got != float64(0) {
		t.Fatalf("default plan.max_jobs = %v, want 0 (no gate)", got)
	}
	if m.Workers() != 3 {
		t.Fatalf("Manager.Workers() = %d, want 3", m.Workers())
	}

	// 2) 자동 튜닝 켜기: 새 DB(workers 레코드 없음)는 계획에서 worker를 도출한다.
	code, out = do("PUT", "/api/resource", map[string]any{"auto_tune": true, "mode": "auto"})
	if code != 200 {
		t.Fatalf("PUT enable = %d (%v)", code, out)
	}
	p := planOf(out)
	if p["enabled"] != true || p["mode"] != "auto" {
		t.Fatalf("enabled plan mismatch: %v", p)
	}
	derived := int(p["workers"].(float64))
	if derived <= 0 {
		t.Fatalf("derived workers = %d", derived)
	}
	if p["max_jobs"].(float64) <= 0 {
		t.Fatalf("enabled auto plan must have max_jobs: %v", p)
	}
	if m.Workers() != derived {
		t.Fatalf("new library should follow plan workers %d, got %d", derived, m.Workers())
	}

	// 3) 기존에 명시된 workers는 자동 계획에 의해 덮어쓰여서는 안 된다.
	if err := m.pg.SetSetting(settingWorkers, "7"); err != nil {
		t.Fatal(err)
	}
	s.applyResourcePlan()
	if m.Workers() != 7 {
		t.Fatalf("explicit workers=7 was overridden to %d", m.Workers())
	}

	// 4) 수동 재정의: worker는 일반 설정에 반영되고(write-through), 작업 상한은 계획에 들어간다.
	code, out = do("PUT", "/api/resource", map[string]any{
		"manual": map[string]any{"workers": 2, "max_jobs": 3, "scanner_scale": 0.5},
	})
	if code != 200 {
		t.Fatalf("PUT manual = %d (%v)", code, out)
	}
	p = planOf(out)
	if p["workers"] != float64(2) || p["max_jobs"] != float64(3) || p["scanner_scale"] != 0.5 {
		t.Fatalf("manual overrides not applied: %v", p)
	}
	if got, ok, _ := m.pg.GetSetting(settingWorkers); !ok || got != "2" {
		t.Fatalf("manual worker override not written through: %q ok=%v", got, ok)
	}
	if m.Workers() != 2 {
		t.Fatalf("Manager.Workers() = %d, want manual 2", m.Workers())
	}
	if resource.ScannerScaleNow() != 0.5 {
		t.Fatalf("scanner scale not applied: %v", resource.ScannerScaleNow())
	}

	// 5) 수동 재정의 지우기: 계획은 자동 도출로 돌아가지만, 이미 반영된 workers는 여전히 명시적 설정으로 남는다.
	code, out = do("PUT", "/api/resource", map[string]any{"manual": map[string]any{}})
	if code != 200 {
		t.Fatalf("PUT clear manual = %d (%v)", code, out)
	}
	if got := planOf(out)["workers"]; int(got.(float64)) != derived {
		t.Fatalf("after clearing manual plan workers = %v, want derived %d", got, derived)
	}
	if m.Workers() != 2 {
		t.Fatalf("clearing manual must not silently rewrite explicit workers=2, got %d", m.Workers())
	}

	// 6) 검증: 임계값/모드/재정의 항목이 범위를 벗어나면 모두 400을 반환하고 DB에 저장하지 않는다.
	code, _ = do("PUT", "/api/resource", map[string]any{"threshold_high": 96})
	if code != http.StatusBadRequest {
		t.Fatalf("high=96 should be 400, got %d", code)
	}
	code, _ = do("PUT", "/api/resource", map[string]any{"threshold_high": 90, "threshold_critical": 88})
	if code != http.StatusBadRequest {
		t.Fatalf("critical<=high should be 400, got %d", code)
	}
	code, _ = do("PUT", "/api/resource", map[string]any{"mode": "turbo"})
	if code != http.StatusBadRequest {
		t.Fatalf("bad mode should be 400, got %d", code)
	}
	code, _ = do("PUT", "/api/resource", map[string]any{"manual": map[string]any{"scanner_scale": 2}})
	if code != http.StatusBadRequest {
		t.Fatalf("scanner_scale=2 should be 400, got %d", code)
	}
	code, _ = do("PUT", "/api/resource", map[string]any{"manual": map[string]any{"workers": 0}})
	if code != http.StatusBadRequest {
		t.Fatalf("manual workers=0 should be 400, got %d", code)
	}
	if got := s.loadResourceSettings().High; got != defaultResourceHigh {
		t.Fatalf("invalid PUT changed threshold_high to %d", got)
	}
	// 일부 필드가 유효하지 않으면 전체 요청을 DB에 저장하지 않는다: auto_tune이 덩달아 바뀌면 안 된다.
	if code, _ = do("PUT", "/api/resource", map[string]any{"auto_tune": false}); code != 200 {
		t.Fatalf("reset auto_tune = %d", code)
	}
	code, _ = do("PUT", "/api/resource", map[string]any{
		"auto_tune": true, "manual": map[string]any{"workers": 0},
	})
	if code != http.StatusBadRequest {
		t.Fatalf("invalid manual with auto_tune=true should be 400, got %d", code)
	}
	_, out = do("GET", "/api/resource", nil)
	if got := settingsOf(out)["auto_tune"]; got != false {
		t.Fatalf("invalid PUT must not persist auto_tune, got %v", got)
	}

	// 7) 자동 튜닝은 끄고 수동 재정의는 유지: 계획은 여전히 manual 기준으로 적용된다(작업 게이트를 단독 활성화 가능).
	code, out = do("PUT", "/api/resource", map[string]any{
		"auto_tune": false, "manual": map[string]any{"max_jobs": 5, "job_max_per_task": 2},
	})
	if code != 200 {
		t.Fatalf("PUT auto off + manual = %d (%v)", code, out)
	}
	p = planOf(out)
	if p["enabled"] != true || p["mode"] != "manual" || p["max_jobs"] != float64(5) || p["job_max_per_task"] != float64(2) {
		t.Fatalf("manual plan while auto off mismatch: %v", p)
	}
	if !resource.JobGateEnabled() {
		t.Fatalf("manual max_jobs should enable job gate")
	}

	// 8) 모두 끄기: 계획은 중립 상태, 작업 게이트 꺼짐, 스캔 스케일링 없음.
	code, out = do("PUT", "/api/resource", map[string]any{
		"auto_tune": false, "mode": "auto", "manual": map[string]any{},
	})
	if code != 200 {
		t.Fatalf("PUT reset = %d (%v)", code, out)
	}
	p = planOf(out)
	if p["enabled"] != false || p["max_jobs"] != float64(0) {
		t.Fatalf("reset plan not neutral: %v", p)
	}
	if resource.JobGateEnabled() || resource.ScannerScaleNow() != 1 {
		t.Fatalf("reset must disable gate and scale")
	}

	// 9) retune 왕복.
	if code, out = do("POST", "/api/resource/retune", map[string]any{}); code != 200 {
		t.Fatalf("POST retune = %d (%v)", code, out)
	}
	if _, ok := out["capacity"].(map[string]any); !ok {
		t.Fatalf("retune response missing capacity: %v", out)
	}
}

func TestValidateResourceManual(t *testing.T) {
	i := func(n int) *int { return &n }
	f := func(v float64) *float64 { return &v }
	cases := []struct {
		name string
		m    resource.Manual
		ok   bool
	}{
		{"empty", resource.Manual{}, true},
		{"workers ok", resource.Manual{Workers: i(1)}, true},
		{"workers high", resource.Manual{Workers: i(65)}, false},
		{"max jobs low", resource.Manual{MaxJobs: i(0)}, false},
		{"job mem low", resource.Manual{JobMemoryMB: i(1)}, false},
		{"scale low", resource.Manual{ScannerScale: f(0.05)}, false},
		{"scale high", resource.Manual{ScannerScale: f(1.5)}, false},
		{"scale ok", resource.Manual{ScannerScale: f(0.3)}, true},
		{"procs high", resource.Manual{GOMAXPROCS: i(257)}, false},
		{"cracker ok", resource.Manual{CrackerWorkload: i(2), CrackerRuntimeS: i(1800)}, true},
		{"cracker runtime low", resource.Manual{CrackerRuntimeS: i(10)}, false},
	}
	for _, tc := range cases {
		err := validateResourceManual(tc.m)
		if (err == nil) != tc.ok {
			t.Errorf("%s: err=%v want ok=%v", tc.name, err, tc.ok)
		}
	}
}
