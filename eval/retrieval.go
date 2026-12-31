package eval

// 지식 베이스 검색 평가.
//
// 기존 eval 패키지는 “작업이 예상 취약점을 맞혔는가”를 평가하고, 여기는 “kb_search가 옳은
// 항목을 상위 K에 올리는가”를 평가한다. 기준이 달라 별도 타입으로 만들고 Scenario/ScoreTask를
// 오염시키지 않는다. 순수 Go, 읽기 전용. 평가 모드는 검색 로그를 쓰지 않는다(Search가 NoLog 인식).
//
// 내장 표본은 저장소와 함께 배포하는 kb-pack 3개(Web/API, Java 미들웨어, 클라우드/K8s)에만 의존하며,
// 질의와 기대 제목이 코드에 박혀 있어 외부망 접근도, DB의 기존 id에도 의존하지 않는다.

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/JaewonB37/Artex-Strike/db"
)

// GoldenQuery는 수동/반자동 라벨을 붙인 검색 질의다. ExpectedIDs와 ExpectedTitles 중
// 하나는 있어야 한다: 전자는 고정 DB 기준선용, 후자는 배포 간(id 불안정) 내장 표본용.
type GoldenQuery struct {
	ID             string   `json:"id"`
	Query          string   `json:"query"`
	ExpectedIDs    []int64  `json:"expected_ids,omitempty"`
	ExpectedTitles []string `json:"expected_titles,omitempty"`
	K              int      `json:"k,omitempty"`
	Note           string   `json:"note,omitempty"`
}

func (q GoldenQuery) expectedCount() int {
	if len(q.ExpectedIDs) > 0 {
		return len(q.ExpectedIDs)
	}
	return len(q.ExpectedTitles)
}

// KBSearcher는 평가에 필요한 최소 검색 인터페이스다. *db.KBStore가 바로 충족한다.
type KBSearcher interface {
	Search(db.KBSearchQuery) ([]*db.KBSearchHit, error)
}

// RetrievalMetrics는 질의 묶음의 집계 지표.
type RetrievalMetrics struct {
	Queries      int       `json:"queries"`
	RecallAt5    float64   `json:"recall_at_5"`
	MRRAt10      float64   `json:"mrr_at_10"`
	NDCGAt10     float64   `json:"ndcg_at_10"`
	NoResultRate float64   `json:"no_result_rate"`
	P95LatencyMS float64   `json:"p95_latency_ms"`
	StartedAt    time.Time `json:"started_at"`
	FinishedAt   time.Time `json:"finished_at"`
}

// LoadGoldenQueries는 JSONL(한 줄에 하나)을 읽는다. 빈 줄과 # 주석은 건너뛴다.
func LoadGoldenQueries(path string) ([]GoldenQuery, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []GoldenQuery
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	line := 0
	for sc.Scan() {
		line++
		text := strings.TrimSpace(sc.Text())
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		var q GoldenQuery
		if err := json.Unmarshal([]byte(text), &q); err != nil {
			return nil, fmt.Errorf("golden line %d: %w", line, err)
		}
		if strings.TrimSpace(q.Query) == "" || q.expectedCount() == 0 {
			continue
		}
		if q.K <= 0 {
			q.K = 10
		}
		out = append(out, q)
	}
	return out, sc.Err()
}

// WriteGoldenQueries는 JSONL을 쓴다(기준선 구축용).
func WriteGoldenQueries(path string, queries []GoldenQuery) error {
	var b strings.Builder
	for _, q := range queries {
		raw, _ := json.Marshal(q)
		b.Write(raw)
		b.WriteByte('\n')
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

// BuildGoldenFromKB는 approved 항목의 제목으로 “자가 점검 질의”를 만든다. 이는 기준선이지
// 사람이 만든 정답 집합이 아니다: “제목으로 자기 자신을 되찾기”의 하한을 잰다.
func BuildGoldenFromKB(ctx context.Context, kb *db.KBStore, limit int) ([]GoldenQuery, error) {
	if limit <= 0 || limit > 500 {
		limit = 120
	}
	var out []GoldenQuery
	page := 1
	for len(out) < limit {
		entries, total, err := kb.List(db.KBFilter{Status: db.KBStatusApproved}, page, 100)
		if err != nil {
			return nil, err
		}
		if len(entries) == 0 {
			break
		}
		for _, e := range entries {
			title := strings.TrimSpace(e.Title)
			if title == "" {
				continue
			}
			out = append(out, GoldenQuery{
				ID:          fmt.Sprintf("kb-%d", e.ID),
				Query:       title,
				ExpectedIDs: []int64{e.ID},
				K:           10,
				Note:        "title-derived baseline",
			})
			if len(out) >= limit {
				break
			}
		}
		if page*100 >= total {
			break
		}
		page++
	}
	_ = ctx
	return out, nil
}

// EvaluateQueries는 하나씩 검색해 Recall@5 / MRR@10 / nDCG@10을 계산한다.
// ExpectedTitles와 적중 제목은 소문자화·공백 접기 후 비교하며 ExpectedIDs가 우선.
func EvaluateQueries(ctx context.Context, searcher KBSearcher, queries []GoldenQuery) RetrievalMetrics {
	m := RetrievalMetrics{Queries: len(queries), StartedAt: time.Now()}
	if len(queries) == 0 {
		m.FinishedAt = time.Now()
		return m
	}
	var recall, mrr, ndcg float64
	var noResult int
	latencies := make([]float64, 0, len(queries))
	for _, q := range queries {
		start := time.Now()
		hits, err := searcher.Search(db.KBSearchQuery{Query: q.Query, Limit: 10, NoLog: true})
		latencies = append(latencies, float64(time.Since(start).Milliseconds()))
		if err != nil || len(hits) == 0 {
			noResult++
			continue
		}
		relevant := make([]bool, len(hits))
		idSet := map[int64]bool{}
		for _, id := range q.ExpectedIDs {
			idSet[id] = true
		}
		titleSet := map[string]bool{}
		for _, t := range q.ExpectedTitles {
			titleSet[normGoldenTitle(t)] = true
		}
		for i, h := range hits {
			if idSet[h.ID] || titleSet[normGoldenTitle(h.Title)] {
				relevant[i] = true
			}
		}
		expectedN := q.expectedCount()
		recall += recallAtK(relevant, expectedN, 5)
		mrr += reciprocalRank(relevant, 10)
		ndcg += ndcgAtK(relevant, expectedN, 10)
	}
	n := float64(len(queries))
	m.RecallAt5 = recall / n
	m.MRRAt10 = mrr / n
	m.NDCGAt10 = ndcg / n
	m.NoResultRate = float64(noResult) / n
	m.P95LatencyMS = percentile(latencies, 0.95)
	m.FinishedAt = time.Now()
	_ = ctx
	return m
}

func normGoldenTitle(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

func recallAtK(relevant []bool, expectedN, k int) float64 {
	if expectedN == 0 {
		return 0
	}
	hit := 0
	for i, rel := range relevant {
		if i >= k {
			break
		}
		if rel {
			hit++
		}
	}
	if hit > expectedN {
		hit = expectedN
	}
	return float64(hit) / float64(expectedN)
}

func reciprocalRank(relevant []bool, k int) float64 {
	for i, rel := range relevant {
		if i >= k {
			break
		}
		if rel {
			return 1 / float64(i+1)
		}
	}
	return 0
}

func ndcgAtK(relevant []bool, expectedN, k int) float64 {
	dcg := 0.0
	for i, rel := range relevant {
		if i >= k {
			break
		}
		if rel {
			dcg += 1 / log2(float64(i+2))
		}
	}
	ideal := 0.0
	for i := 0; i < expectedN && i < k; i++ {
		ideal += 1 / log2(float64(i+2))
	}
	if ideal == 0 {
		return 0
	}
	return dcg / ideal
}

func log2(v float64) float64 {
	if v <= 0 {
		return 1
	}
	return math.Log2(v)
}

func percentile(values []float64, p float64) float64 {
	if len(values) == 0 {
		return 0
	}
	cp := append([]float64(nil), values...)
	sort.Float64s(cp)
	// nearest-rank: P95 of 5 = 최댓값. floor가 아니라 ceil을 써서
	// 작은 표본이 P95를 실제보다 좋게 보고하지 않게 한다.
	idx := int(math.Ceil(p*float64(len(cp)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(cp) {
		idx = len(cp) - 1
	}
	return cp[idx]
}

// BuiltinGoldenQueries는 바이너리와 함께 배포하는 검색 회귀 표본이다: 배포한 kb-pack 3개의
// 중국어 긴 문장, 영어 컴포넌트 이름, 클라우드 메타데이터 장면을 덮는다. 기대 제목은 팩 안의
// 제목과 완전히 같아야 한다(대소문자/공백 정규화 후 비교). 팩을 가져오지 않았으면 해당 질의는 무결과율에 잡힌다.
func BuiltinGoldenQueries() []GoldenQuery {
	return []GoldenQuery{
		{ID: "web-jwt", Query: "JWT alg none kid 注入 弱密钥", ExpectedTitles: []string{"JWT 测试：alg/none、kid 注入与弱密钥"}},
		{ID: "web-idor", Query: "越权 IDOR 双身份 A/B 矩阵", ExpectedTitles: []string{"IDOR/越权的 A/B 双身份矩阵"}},
		{ID: "web-graphql", Query: "GraphQL introspection 批量查询", ExpectedTitles: []string{"GraphQL introspection 与批量查询滥用"}},
		{ID: "web-race", Query: "优惠券 并发 竞态 库存", ExpectedTitles: []string{"竞态条件：优惠券/提现/库存"}},
		{ID: "web-ssrf", Query: "SSRF 云元数据 169.254.169.254 凭据", ExpectedTitles: []string{"SSRF 云元数据验证（AWS/GCP/阿里云）"}},
		{ID: "java-shiro", Query: "Shiro rememberMe 反序列化 deleteMe", ExpectedTitles: []string{"Shiro rememberMe 反序列化：识别与边界"}},
		{ID: "java-log4j", Query: "Log4j2 JNDI OOB User-Agent", ExpectedTitles: []string{"Log4j2 JNDI：入口枚举与 OOB"}},
		{ID: "java-nacos", Query: "Nacos 未授权 默认 token 密钥", ExpectedTitles: []string{"Nacos 未授权/默认 token 密钥"}},
		{ID: "java-actuator", Query: "Spring Boot Actuator heapdump 取证", ExpectedTitles: []string{"Spring Boot Actuator：env/heapdump 取证"}},
		{ID: "cloud-imds", Query: "AWS IMDS 凭据链 角色 STS", ExpectedTitles: []string{"AWS IMDS 凭据链验证"}},
		{ID: "cloud-s3", Query: "S3 桶 匿名 列出 对象", ExpectedTitles: []string{"AWS S3 桶配置错误验证"}},
		{ID: "cloud-k8s", Query: "K8s API Server 匿名 RBAC 探测", ExpectedTitles: []string{"K8s API Server 匿名/RBAC 探测"}},
	}
}
