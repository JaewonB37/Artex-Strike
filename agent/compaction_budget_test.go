package agent

import (
	"context"
	"fmt"
	"iter"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/norma/llm"
	"github.com/JaewonB37/Artex-Strike/db"
)

// fakeProvider는 제어 가능한 가짜 provider: 호출마다 MaxTokens와 입력 길이를 기록하고
// 스크립트대로 내용 또는 빈 본문을 반환.
//
// calls는 뮤텍스로 보호: 하위 블록 압축은 **동시** 실행(compressChunked 주석 참조)이라
// 잠그지 않으면 동시 테스트가 -race에 걸리고 호출 순서도 확정되지 않음(동시 실행에서는 call 번호가
// 하위 블록 번호와 대응한다는 보장이 없음).
type fakeProvider struct {
	mu    sync.Mutex
	calls []fakeCall
	// reply는 호출마다 반환하는 본문. 빈 문자열 = "모델이 생각만 하고 본문 없음"을 모사.
	reply func(call int, maxTokens int, input string) string
	// stop은 stop reason을 반환
	stop func(call int) string
}

type fakeCall struct {
	MaxTokens int
	Input     string
}

func (f *fakeProvider) Stream(ctx context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {}
}

func (f *fakeProvider) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	in := ""
	for _, m := range req.Messages {
		in += m.Text()
	}
	f.mu.Lock()
	f.calls = append(f.calls, fakeCall{MaxTokens: req.MaxTokens, Input: in})
	idx := len(f.calls) - 1
	f.mu.Unlock()
	body := ""
	if f.reply != nil {
		body = f.reply(idx, req.MaxTokens, in)
	}
	stop := ""
	if f.stop != nil {
		stop = f.stop(idx)
	}
	msg := llm.Message{}
	if body != "" {
		msg.Content = []llm.ContentBlock{llm.TextBlock(body)}
	}
	return msg, stop, llm.Usage{InputTokens: 100, OutputTokens: 50}, nil
}

// callCount는 발생한 호출 횟수를 반환(스레드 안전).
func (f *fakeProvider) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// snapshotCalls는 호출 기록의 사본을 반환(스레드 안전).
func (f *fakeProvider) snapshotCalls() []fakeCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeCall(nil), f.calls...)
}

// 압축의 출력 예산은 **넉넉해야** 함.
//
// 회귀 배경: 과거 MaxTokens: 1500을 하드코드. 실측에서 adaptive thinking을 강제하는 모델
// (MiniMax-M3.1)의 사고 길이는 이 예산에 선형으로 늘어남 — 예산 1500/2048/4096/8192 모두
// 「사고로 다 태우고 본문 비어 있음」이 되어 압축이 97.5% 실패. 32768을 줘야 정상 본문.
// 그래서 기본값은 충분히 커야 하며 호출 측이 덮어쓸 수 있어야 함.
func TestCompressOutputBudgetIsGenerous(t *testing.T) {
	prov := &fakeProvider{reply: func(int, int, string) string { return "摘要正文" }}
	c := NewCompactor(prov, "test-model")

	if c.outTokens < 32768 {
		t.Errorf("默认输出预算太小: %d（思考型模型需要足够冗余）", c.outTokens)
	}
	if c.maxDur < 10*time.Minute {
		t.Errorf("默认墙钟上限太小: %v（长输入的思考型模型要跑很久）", c.maxDur)
	}
	// 블록당 상한은 충분히 작아야 함: 실측 26노드 한 블록은 반드시 실패, 9노드 한 블록은 3블록 중 1블록 실패,
	// 6노드 한 블록은 안정 성공. 기본값은 실측에서 가장 안정한 값.
	if c.maxBlockMembers != 6 {
		t.Errorf("默认单块上限 %d，应为 6（实测最稳）", c.maxBlockMembers)
	}
}

// SetOutputTokens로 덮은 뒤 compress는 실제로 새 예산을 써야 함.
func TestCompressUsesConfiguredOutputBudget(t *testing.T) {
	prov := &fakeProvider{reply: func(int, int, string) string { return "摘要正文" }}
	c := NewCompactor(prov, "test-model")
	c.SetOutputTokens(65536)

	g := &coldGraph{}
	b := block{Members: []int64{1, 2}}
	body, err := c.compress(context.Background(), g, b, map[int64]*db.Node{})
	if err != nil {
		t.Fatalf("compress 失败: %v", err)
	}
	if body != "摘要正文" {
		t.Errorf("正文不对: %q", body)
	}
	if prov.callCount() != 1 {
		t.Fatalf("应调用一次,实际 %d 次", prov.callCount())
	}
	if prov.snapshotCalls()[0].MaxTokens != 65536 {
		t.Errorf("未使用配置的输出预算: %d", prov.snapshotCalls()[0].MaxTokens)
	}
}

// SetOutputTokens(0)은 기본 복원. SetMaxDuration도 동일.
func TestCompactorSettersFallBackToDefaults(t *testing.T) {
	c := NewCompactor(&fakeProvider{}, "m")
	c.SetOutputTokens(1234)
	c.SetMaxDuration(3 * time.Minute)
	if c.outTokens != 1234 {
		t.Errorf("SetOutputTokens 未生效: %d", c.outTokens)
	}
	if c.maxDur != 3*time.Minute {
		t.Errorf("SetMaxDuration 未生效: %v", c.maxDur)
	}
	c.SetOutputTokens(0)
	c.SetMaxDuration(0)
	if c.outTokens != defaultCompactionTokens {
		t.Errorf("0 应恢复默认预算,得到 %d", c.outTokens)
	}
	if c.maxDur != defaultCompactionDuration {
		t.Errorf("0 应恢复默认时长,得到 %v", c.maxDur)
	}
}

// 빈 본문은 진단 정보를 반드시 함께 내야 함.
// 회귀 배경: 전에는 「empty body from model」 한 줄만 돌려 조사할 수가 없었음 —
// stop=length(잘림)인지 사고 블록만 있고 본문이 없는지 알 수 없었음.
func TestCompressEmptyBodyCarriesDiagnostics(t *testing.T) {
	prov := &fakeProvider{
		reply: func(int, int, string) string { return "" },
		stop:  func(int) string { return "length" },
	}
	c := NewCompactor(prov, "test-model")
	g := &coldGraph{}
	b := block{Members: []int64{1}}
	_, err := c.compress(context.Background(), g, b, map[int64]*db.Node{})
	if err == nil {
		t.Fatal("空正文应报错")
	}
	msg := err.Error()
	for _, want := range []string{"empty body", "length", "in=", "out="} {
		if !strings.Contains(msg, want) {
			t.Errorf("错误信息缺少 %q: %s", want, msg)
		}
	}
}

// 블록이 너무 크면 자동으로 여러 하위 블록으로 나눠 각각 압축해야 함.
//
// 회귀 배경: 실측 26노드의 연결 블록(3084 prompt token)은 사고형 모델을 초장시간 사고에
// 빠뜨림 — 32768 예산을 줘도 다 태우고 211초에 본문 없음. 3노드(743 token)는
// 정상 마무리. 모델의 마무리 가능 여부는 **1회 입력 규모**에 달려 있고 예산 크기와 무관함을 뜻함.
// 그래서 초대형 블록은 반드시 잘라 요청 규모가 모델이 감당하는 범위에 들게 해야 함.
func TestCompressSplitsOversizedBlock(t *testing.T) {
	var prov fakeProvider
	prov.reply = func(call int, maxTokens int, input string) string {
		return fmt.Sprintf("子块%d", call)
	}
	c := NewCompactor(&prov, "test-model")
	c.SetMaxBlockMembers(4) // 테스트는 작은 문턱 사용

	// 구성원 10개 블록 → 3블록(4+4+2)으로 잘려야 함
	members := make([]int64, 10)
	nodeByID := map[int64]*db.Node{}
	for i := range members {
		members[i] = int64(i + 1)
		nodeByID[members[i]] = &db.Node{ID: members[i], Kind: db.KindFact, State: "confirmed"}
	}
	g := &coldGraph{}
	b := block{Members: members}
	bodies, err := c.compressChunked(context.Background(), g, b, nodeByID)
	if err != nil {
		t.Fatalf("compressChunked 失败: %v", err)
	}
	if len(bodies) != 3 {
		t.Errorf("10 个成员按 4 切应得 3 块,得到 %d", len(bodies))
	}
	if prov.callCount() != 3 {
		t.Errorf("应发起 3 次调用,实际 %d", prov.callCount())
	}
	// 호출마다 입력의 구성원 수가 문턱을 넘지 않음
	for i, call := range prov.snapshotCalls() {
		n := strings.Count(call.Input, "\n- #")
		if n > 4 {
			t.Errorf("第 %d 次调用含 %d 个成员,超过阈值 4", i, n)
		}
	}
}

// 문턱 0 / 음수 = 기본(12) 복원이며 "안 자름"이 아님.
// 일부러 "안 자름"을 제공하지 않음: 실측 초대형 연결 블록은 반드시 사고형 모델을 초장시간 사고에 빠뜨림.
func TestCompressThresholdZeroRestoresDefault(t *testing.T) {
	prov := &fakeProvider{reply: func(int, int, string) string { return "x" }}
	c := NewCompactor(prov, "m")
	c.SetMaxBlockMembers(4)
	c.SetMaxBlockMembers(0)
	if c.maxBlockMembers != defaultCompactionMaxMembers {
		t.Errorf("0 应恢复默认阈值,得到 %d", c.maxBlockMembers)
	}
}

// 압축 입력에서 노드 요약이 올바르게 담겨야 함(노드 텍스트에 따옴표/줄바꿈이 있을 수 있음).
func TestBuildCompressionInputEscapesNodeText(t *testing.T) {
	nodeByID := map[int64]*db.Node{
		1: {ID: 1, Kind: db.KindFact, State: "confirmed", Payload: []byte(`{"summary":"含\"引号\"和\n换行"}`)},
	}
	g := &coldGraph{}
	in := buildCompressionInput(g, block{Members: []int64{1}}, nodeByID)
	if !strings.Contains(in, `含"引号"`) {
		t.Errorf("节点摘要未带出: %s", in)
	}
}

// 하위 블록은 **동시** 압축해야 함 — 직렬이면 백그라운드 압축의 벽시계 상한에 부딪힘.
//
// 회귀 배경: 실측 200노드 연결 블록을 6노드/블록으로 자르면 32개 하위 블록, 하나당 약
// 124초. 직렬이면 32×124 ≈ 66분인데 백그라운드 압축 1회의 벽시계 상한은 20분
// (defaultCompactionDuration) — 반드시 context deadline exceeded. 운영이 바로 이 형태:
// 블록 하나가 「하위 블록 15/32 압축 실패」를 보고했고 앞의 14개 하위 블록은 이미 LLM 30분을
// 헛태우고 블록 전체가 폐기.
//
// 동시성 상한은 compactionSubConcurrency(4): 32개 동시는 공유 속도 제한 게이트웨이를
// 터뜨려 오히려 전부 실패. 4개면 66분이 약 17분으로 줄어 상한 안에 확실히 듦.
func TestCompressChunkedRunsSubBlocksConcurrently(t *testing.T) {
	const (
		members  = 40 // 구성원 40개
		limit    = 4  // 블록당 4개 → 하위 블록 10개
		wantSubs = members / limit
	)
	var (
		mu      sync.Mutex
		inFlt   = 0
		maxSeen = 0
	)
	prov := &fakeProvider{}
	prov.reply = func(call int, maxTokens int, input string) string {
		// 동시에 실행 중인 하위 블록 수를 기록.
		mu.Lock()
		inFlt++
		if inFlt > maxSeen {
			maxSeen = inFlt
		}
		mu.Unlock()
		// 호출 하나를 늘려 동시 창을 관측 가능하게.
		time.Sleep(30 * time.Millisecond)
		mu.Lock()
		inFlt--
		mu.Unlock()
		return fmt.Sprintf("子块%d", call)
	}

	c := NewCompactor(prov, "test-model")
	c.SetMaxBlockMembers(limit)

	ms := make([]int64, members)
	nodeByID := map[int64]*db.Node{}
	for i := range ms {
		ms[i] = int64(i + 1)
		nodeByID[ms[i]] = &db.Node{ID: ms[i], Kind: db.KindFact, State: "confirmed"}
	}
	bodies, err := c.compressChunked(context.Background(), &coldGraph{}, block{Members: ms}, nodeByID)
	if err != nil {
		t.Fatalf("compressChunked 失败: %v", err)
	}
	if len(bodies) != wantSubs {
		t.Fatalf("应得 %d 个子块摘要,得到 %d", wantSubs, len(bodies))
	}
	if prov.callCount() != wantSubs {
		t.Fatalf("应发起 %d 次调用,实际 %d", wantSubs, prov.callCount())
	}
	mu.Lock()
	observed := maxSeen
	mu.Unlock()
	if observed < 2 {
		t.Errorf("子块应并发执行,但同时在飞的最多只有 %d 个（并发未生效）", observed)
	}
	if observed > compactionSubConcurrency {
		t.Errorf("同时在飞的子块 %d 个,超过并发上限 %d", observed, compactionSubConcurrency)
	}
}
