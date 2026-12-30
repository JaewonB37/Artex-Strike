package server

// 네이티브 비전 능력의 서버 쪽 조립: 해석, 탐지, 캐시, 자동 보충 검사.
//
// 「비전 테스트」가 필요한 이유: 3상태/프리셋/이름 휴리스틱 모두 오판 가능 — 어떤 게이트웨이는 이미지 지원을 표방해도
// 실제로 400을 반환하고 어떤 모델은 이름으로는 멀티모달이 안 보여도 실제 지원. 64×64 순수 빨강 PNG를 보내 색을 물으면
// 비용은 무시할 수준이며 「모델이 이미지 미지원」을 작업 중간의 400에서 설정 페이지로 앞당긴다.
//
// 자동 탐지: 설정 저장 후 백그라운드에서 한 번 탐지하고 결과를 설정 지문(format|base_url|model)으로 저장.
// 「비전=자동」이고 「안 잰 적/지문 변경」일 때만 요청하며 같은 설정은 token을 다시 안 씀.
// 같은 profile의 동시 저장은 id로 중복 제거. 네트워크/게이트웨이 오류는 저장 안 함(「비전 미지원」의 증거 아님).
// POJUN_VISION_AUTOPROBE=0으로 끌 수 있음(테스트와 오프라인 환경).

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/transcript"
	"github.com/chu0119/pojun/agent"
	"github.com/chu0119/pojun/db"
	"github.com/chu0119/pojun/llmpresets"
)

const (
	visionProbeTimeout = 30 * time.Second
	// visionProbeAutoTimeout은 백그라운드 자동 탐지에 더 넓은 여유를 줌: 어떤 요청에도 영향 없음.
	visionProbeAutoTimeout = 60 * time.Second
	// visionProbeBackfillDelay는 시작 후 기존 설정 보충 검사에 시간을 둠: 서비스가 먼저
	// 더 중요한 초기화(LLM 조립, 작업 복구)를 마치게.
	visionProbeBackfillDelay = 20 * time.Second
	// visionProbeBackfillGap은 직렬 보충 검사의 간격. 게이트웨이 하나의 속도 제한이 시작 전체를 늦추지 않게.
	visionProbeBackfillGap = 2 * time.Second
)

// visionProbeOutcome is one probe result. ErrMsgNonEmpty means the request
// itself failed (network / gateway / model error): that is NOT evidence of
// missing image support, so callers must not cache it as "off".
type visionProbeOutcome struct {
	OK        bool
	Reply     string
	LatencyMS int64
	ErrMsg    string
}

// profileVision is the single place the running platform turns a stored profile
// into its image-input capability. Keep every caller (config load, DTO, agent
// wiring) on this function: two resolutions drifting apart is how the UI ends up
// claiming "supports images" while the request guard strips them.
func profileVision(p *db.LLMProfile) bool {
	if p == nil {
		return false
	}
	v, _ := llmpresets.ResolveVisionStored(p.Model, p.VisionMode, p.VisionProbe, p.VisionProbeSig,
		llmpresets.VisionSignature(p.Format, p.BaseURL, p.Model))
	return v
}

// profileVisionSource is profileVision's explainability twin: the UI shows where
// the conclusion came from (profile / probe / preset / name / default).
func profileVisionSource(p *db.LLMProfile) (bool, string) {
	if p == nil {
		return false, llmpresets.VisionSourceDefault
	}
	return llmpresets.ResolveVisionStored(p.Model, p.VisionMode, p.VisionProbe, p.VisionProbeSig,
		llmpresets.VisionSignature(p.Format, p.BaseURL, p.Model))
}

// llmVisionProbe handles POST /api/llm/vision-probe {profile_id}: send one small
// red PNG and ask for its colour. Read-only with respect to the profile (aside
// from caching the verdict), authenticated like every other /api route.
func (s *Server) llmVisionProbe(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ProfileID int64 `json:"profile_id"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if body.ProfileID <= 0 {
		writeErr(w, 400, "profile_id는 필수입니다")
		return
	}
	if s.m == nil || s.m.pg == nil {
		writeErr(w, 503, "데이터베이스를 사용할 수 없습니다")
		return
	}
	cfg, ok := s.loadProfileConfig(body.ProfileID)
	if !ok {
		writeErr(w, 404, "LLM 설정이 없거나 API Key가 없습니다")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), visionProbeTimeout)
	defer cancel()
	out := probeVisionConfig(ctx, cfg)
	if out.ErrMsg != "" {
		writeJSON(w, 200, map[string]any{
			"ok": false, "latency_ms": out.LatencyMS,
			"error": "모델이 이미지 요청을 처리하지 못함: " + out.ErrMsg,
			"hint":  "오류에 image/vision/multimodal이 언급되면 그 모델이나 게이트웨이가 이미지 입력을 지원하지 않는다는 뜻입니다; 비전을 「미지원」으로 설정하거나 모델을 바꾸세요.",
		})
		return
	}
	// 모델의 유효한 답을 받아야 「탐지 성공/실패」이며 이때만 저장. 네트워크 오류는 저장 안 해
	// 게이트웨이 흔들림이 이 설정의 「비전 미지원」으로 굳지 않게.
	s.recordVisionProbe(body.ProfileID, out.OK)
	resp := map[string]any{"ok": out.OK, "reply": clipProbeText(out.Reply, 200), "latency_ms": out.LatencyMS}
	if !out.OK {
		resp["error"] = "모델이 내용을 반환했으나 빨간색을 인식하지 못함 — 이미지를 지원하지 않거나 이미지를 빈 내용으로 처리했을 수 있음."
	}
	writeJSON(w, 200, resp)
}

// recordVisionProbe persists a definitive probe result against the profile's
// current configuration fingerprint.
func (s *Server) recordVisionProbe(id int64, ok bool) {
	if s.m == nil || s.m.pg == nil {
		return
	}
	p, err := s.m.pg.ProfileByID(id)
	if err != nil || p == nil {
		return
	}
	sig := llmpresets.VisionSignature(p.Format, p.BaseURL, p.Model)
	s.applyVisionProbeResult(id, probeValue(ok), sig)
}

// applyVisionProbeResult persists a probe verdict and rebuilds the provider/chat
// caches so the new capability takes effect on the next run instead of waiting
// for a restart. Resolution itself stays in profileVision.
func (s *Server) applyVisionProbeResult(id int64, probe, sig string) {
	if s.m == nil || s.m.pg == nil {
		return
	}
	if err := s.m.pg.SetVisionProbe(id, probe, sig); err != nil {
		log.Printf("[llm] 비전 탐지 결과 저장 실패 profile=%d: %v", id, err)
		return
	}
	s.invalidateProfileAgents()
	// 전역 chat agent는 구성 시점의 cfg.Vision을 잡아 다시 조립해야 적용. 테스트에서는
	// 최소 Server(engine 없음)만 만들 수 있으며 이때 재조립을 건너뛰어도 해석 결과에 영향 없음.
	if s.engine != nil {
		s.reapplyActiveProfile()
	}
}

// scheduleVisionProbe runs one probe in the background when the saved config is
// new or changed. Idempotent per profile: concurrent saves share one probe.
func (s *Server) scheduleVisionProbe(id int64) {
	if !visionAutoprobeEnabled() || s.m == nil || s.m.pg == nil || id <= 0 {
		return
	}
	if !beginVisionProbe(&s.visionProbing, id) {
		return
	}
	go func() {
		defer s.visionProbing.Delete(id)
		p, err := s.m.pg.ProfileByID(id)
		if err != nil || p == nil {
			return
		}
		if !visionProbeNeeded(p) {
			return
		}
		sig := llmpresets.VisionSignature(p.Format, p.BaseURL, p.Model)
		cfg, ok := s.loadProfileConfig(id)
		if !ok {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), visionProbeAutoTimeout)
		defer cancel()
		out := probeVisionConfig(ctx, cfg)
		if out.ErrMsg != "" {
			return // 게이트웨이/네트워크 문제는 「비전 미지원」의 증거가 안 됨
		}
		s.applyVisionProbeResult(id, probeValue(out.OK), sig)
	}()
}

// beginVisionProbe is the per-profile concurrency gate. Returns false when a
// probe for this profile is already in flight (the caller must not start one).
func beginVisionProbe(m *sync.Map, id int64) bool {
	_, busy := m.LoadOrStore(id, struct{}{})
	return !busy
}

// probeValue maps a probe verdict onto the stored tri-state value.
func probeValue(ok bool) string {
	if ok {
		return "on"
	}
	return "off"
}

// visionProbeNeeded decides whether one automatic probe is worth a request.
// It is pure so the "never re-probe an unchanged config" rule is testable
// without touching the network:
//   - the user explicitly chose 支持/不支持 → never (their choice already decides);
//   - the same configuration already has a recorded result (on OR off) → never;
//   - otherwise (new config, or changed fingerprint) → yes.
func visionProbeNeeded(p *db.LLMProfile) bool {
	if p == nil || p.VisionMode != "" {
		return false
	}
	if p.VisionProbe == "" {
		return true
	}
	return p.VisionProbeSig != llmpresets.VisionSignature(p.Format, p.BaseURL, p.Model)
}

// visionAutoprobeEnabled lets tests and offline environments turn the automatic
// probe off (it costs one tiny image request per changed configuration).
func visionAutoprobeEnabled() bool {
	return strings.TrimSpace(os.Getenv("POJUN_VISION_AUTOPROBE")) != "0"
}

// startVisionProbeBackfill schedules the one-off upgrade sweep: 20s after boot,
// probe every stored profile that was never probed (serially, 2s apart). It is a
// no-op when autoprobe is disabled.
func (s *Server) startVisionProbeBackfill() {
	if s == nil || s.m == nil || s.m.pg == nil || !visionAutoprobeEnabled() {
		return
	}
	s.goBackground(func() {
		t := time.NewTimer(visionProbeBackfillDelay)
		defer t.Stop()
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
		}
		profs, err := s.m.pg.ListProfiles()
		if err != nil {
			log.Printf("[llm] 비전 보완 탐지 설정 읽기 실패: %v", err)
			return
		}
		for _, p := range profs {
			if s.ctx.Err() != nil {
				return
			}
			if !visionProbeNeeded(p) {
				continue
			}
			if !beginVisionProbe(&s.visionProbing, p.ID) {
				continue
			}
			cfg, ok := s.loadProfileConfig(p.ID)
			if !ok {
				s.visionProbing.Delete(p.ID)
				continue // key 없는 설정은 요청을 못 보내 건너뜀
			}
			sig := llmpresets.VisionSignature(p.Format, p.BaseURL, p.Model)
			ctx, cancel := context.WithTimeout(s.ctx, visionProbeAutoTimeout)
			out := probeVisionConfig(ctx, cfg)
			cancel()
			if out.ErrMsg == "" {
				s.applyVisionProbeResult(p.ID, probeValue(out.OK), sig)
			}
			s.visionProbing.Delete(p.ID)
			select {
			case <-s.ctx.Done():
				return
			case <-time.After(visionProbeBackfillGap):
			}
		}
	})
}

// probeVisionConfig sends one solid-red PNG and asks for its colour. It forces
// Vision=true so the request-side guard cannot strip the image: the point is to
// test what the endpoint can do.
//
// 실제로 밟은 함정 둘:
//  1. SessionHeaderKey를 설정한 게이트웨이(OpenCode 등)는 session 헤더가 없으면 바로 400이라
//     일회용 session id를 달아 탐지가 실제 대화와 같은 헤더 로직을 타게 함;
//  2. Complete의 두 번째 반환 값은 stopReason이지 본문이 아님. msg.Text()만 인정 —
//     아니면 finish_reason="stop"이 모델의 답으로 여겨져 「그림을 안 봄」을 통과로 오판.
func probeVisionConfig(ctx context.Context, cfg agent.Config) visionProbeOutcome {
	cfg.Vision = true
	start := time.Now()
	prov, err := cfg.NewProvider()
	if err != nil {
		return visionProbeOutcome{ErrMsg: "provider 구성 실패: " + err.Error()}
	}
	pngBytes, err := solidPNG(64, 64, color.RGBA{R: 220, G: 30, B: 30, A: 255})
	if err != nil {
		return visionProbeOutcome{ErrMsg: "테스트 이미지 생성 실패: " + err.Error()}
	}
	ctx = transcript.WithSessionID(ctx, "visionprobe-"+transcript.NewSessionID())
	req := llm.CompletionRequest{
		System: []string{"당신은 엄격한 이미지 인식 테스터입니다. 사용자가 요구한 대로만 답하세요."},
		Messages: []llm.Message{{Role: llm.RoleUser, Content: []llm.ContentBlock{
			llm.TextBlock("이 이미지는 무슨 색인가요? 색 이름만 답하고 설명하지 마세요."),
			llm.ImageBlock("image/png", pngBytes),
		}}},
		MaxTokens: 64,
		Thinking:  "disabled",
	}
	msg, _, _, err := prov.Complete(ctx, req)
	out := visionProbeOutcome{LatencyMS: time.Since(start).Milliseconds()}
	if err != nil {
		out.ErrMsg = err.Error()
		return out
	}
	reply := strings.TrimSpace(msg.Text())
	out.Reply = reply
	low := strings.ToLower(reply)
	out.OK = strings.Contains(reply, "红") || strings.Contains(reply, "빨") || strings.Contains(reply, "붉") || strings.Contains(reply, "적색") || strings.Contains(low, "red") || strings.Contains(low, "crimson")
	return out
}

// solidPNG renders a w×h solid-colour PNG (used only by the probe).
func solidPNG(w, h int, c color.RGBA) ([]byte, error) {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func clipProbeText(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
