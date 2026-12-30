package agent

// 지식 베이스 도구: kb_search / kb_get / kb_mark_used.
//
// vulnintel 도구와 같은 형태다. 저장소는 전역에서 공유되며 패키지 수준 주입을 쓴다(server 시작 시
// SetKBStore 한 번). nil = 도구 사용 불가이며 panic 대신 읽을 수 있는 빈 결과/오류를 반환한다
// (도구 테이블은 임의의 domain 도구를 작업 컨텍스트가 없는 agent에도 바인딩할 수 있게 한다).
//
// kb_*의 출력은 trustedToolOutputs 화이트리스트에 없다: 지식 항목은 과거 실전에서 쌓인 것이고
// 그 안의 명령/본문은 여전히 '대상/외부 데이터'로 처리되어 통일된 신뢰할 수 없는 경계로 감싼다. 이것이 바로
// '지식은 플랫폼 데이터지만 명령은 반드시 대상 환경에 맞춰 검증해야 한다'를 구현하는 방식이다.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"

	actool "github.com/Autumn-27/norma/tool"

	"github.com/chu0119/pojun/db"
)

// KBStore는 지식 베이스의 최소 인터페이스다(*db.KBStore가 구현). 테스트 대역을 쓰기 쉽게 인터페이스로 뽑았다.
type KBStore interface {
	Search(q db.KBSearchQuery) ([]*db.KBSearchHit, error)
	Get(id int64) (*db.KBEntry, error)
	MarkUsed(id int64) error
}

var kbStore KBStore

// SetKBStore wires the shared knowledge base; nil disables the tools.
func SetKBStore(s KBStore) { kbStore = s }

const kbUnavailable = "지식 베이스 비활성: 서버가 지식 베이스 저장소를 초기화하지 않았습니다"

// kbSearch는 지식 베이스를 검색한다. 요약(title/description/tags)만 돌려주고 본문은 kb_get으로 가져오게 하여
// 검색 한 번으로 컨텍스트가 가득 차는 일을 막는다.
func (t *ToolSet) kbSearch() actool.CoreTool {
	return readTool(
		"kb_search",
		"내부 지식 베이스를 검색합니다(실전에서 축적한 방법/공략/컴포넌트 경험, 작업 간 공유)."+
			"**손대기 전에 먼저 조회하세요**: 낯선 컴포넌트, WAF 차단, 권한 상승 경로, 증거 수집 요건을 만나면 기존 공략이 있는지 먼저 검색하세요. 현장에서 무작정 시도하는 것보다 훨씬 쌉니다."+
			"기본적으로 채택된(approved) 항목만 반환합니다. 방금 가져와 아직 검토되지 않은 초안을 보려면 include_drafts=true를 넘기세요."+
			"요약을 반환하며, 구체적인 명령과 본문이 필요하면 kb_get으로 id를 지정해 가져오세요.",
		obj(map[string]any{
			"q":              str("검색어(CJK 문자는 2-gram, 영어는 단어 단위 일치), 예: 「thinkphp rce」「nacos 미인증」「클라우드 메타데이터 증거 수집」"),
			"tags":           map[string]any{"type": "array", "items": str("태그"), "description": "태그로 좁히기(AND 의미), 예: [\"web\",\"waf\"]"},
			"layers":         map[string]any{"type": "array", "items": str("계층"), "description": "지식 계층으로 좁히기: general/object/infra/weakness/evidence"},
			"limit":          intp("반환 개수(기본 8, 최대 30)"),
			"include_drafts": map[string]any{"type": "boolean", "description": "검토 대기 초안 포함 여부(기본 false)"},
			"mode":           str("검색 모드(선택): auto(기본, v2 실패 시 legacy로 폴백) / v2 / legacy"),
			"products":       map[string]any{"type": "array", "items": str("제품명"), "description": "제품으로 좁히기(AND 의미), 예: [\"spring\"]"},
			"vuln_classes":   map[string]any{"type": "array", "items": str("취약점 유형"), "description": "취약점 유형으로 좁히기, 예: [\"sqli\"]"},
			"cve_ids":        map[string]any{"type": "array", "items": str("CVE"), "description": "CVE로 좁히기, 예: [\"cve-2022-22947\"]"},
			"min_quality":    map[string]any{"type": "number", "description": "최저 품질 점수(0..1, 기본 0=필터 없음)"},
		}),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			if kbStore == nil {
				// 모델이 '조회했지만 없다'고 여기거나 스스로 지어내지 않도록 빈 결과를 명시한다.
				return jsonResult(map[string]any{
					"count":   0,
					"enabled": false,
					"note":    kbUnavailable + ". 지식 항목을 지어내지 말고 기존 증거에 따라 계속하세요.",
				})
			}
			var a struct {
				Q             string   `json:"q"`
				Tags          []string `json:"tags"`
				Layers        []string `json:"layers"`
				Limit         int      `json:"limit"`
				IncludeDrafts bool     `json:"include_drafts"`
				Mode          string   `json:"mode"`
				Products      []string `json:"products"`
				VulnClasses   []string `json:"vuln_classes"`
				CVEIDs        []string `json:"cve_ids"`
				MinQuality    float64  `json:"min_quality"`
			}
			if err := json.Unmarshal(in, &a); err != nil {
				return actool.Errorf("파라미터 파싱 실패"), nil
			}
			if strings.TrimSpace(a.Q) == "" && len(a.Tags) == 0 && len(a.Products) == 0 &&
				len(a.VulnClasses) == 0 && len(a.CVEIDs) == 0 {
				return actool.Errorf("q 또는 tags/products/vuln_classes/cve_ids 중 최소 하나를 주세요"), nil
			}
			// 검색 로그는 구체적인 작업/agent에 귀속될 수 있어야 한다. ToolSet이 주입한 worker/taskID를 우선 쓰고
			// 테스트나 비작업 세션은 RunInfo로 물러난다. 둘 다 없으면 store가 "unknown"으로 저장한다.
			ri := RunInfoFrom(ctx)
			taskID := t.taskID
			if taskID == 0 {
				taskID = ri.TaskID
			}
			actor := t.worker
			if actor == "" {
				actor = ri.Kind
			}
			hits, err := kbStore.Search(db.KBSearchQuery{
				Query:        a.Q,
				Tags:         a.Tags,
				Layers:       a.Layers,
				Limit:        a.Limit,
				IncludeDraft: a.IncludeDrafts,
				Mode:         a.Mode,
				Products:     a.Products,
				VulnClasses:  a.VulnClasses,
				CVEIDs:       a.CVEIDs,
				MinQuality:   a.MinQuality,
				Actor:        actor,
				TaskID:       taskID,
			})
			if err != nil {
				return kbToolError("지식 베이스 검색", err)
			}
			if len(hits) == 0 {
				return jsonResult(map[string]any{
					"count": 0,
					"note":  "지식 베이스에 일치 항목이 없습니다. 표현을 바꿔(동의어/컴포넌트 영문 이름) 다시 시도하세요. 정말 없으면 스스로 판단해 진행하고, 재현 가능한 결론을 보고서에 남기세요.",
				})
			}
			type brief struct {
				ID          int64    `json:"id"`
				Title       string   `json:"title"`
				Description string   `json:"description"`
				Tags        []string `json:"tags"`
				Layer       string   `json:"layer"`
				Status      string   `json:"status"`
				Score       float64  `json:"score"`
				Quality     float64  `json:"quality,omitempty"`
				Source      string   `json:"source,omitempty"`
				Snippet     string   `json:"snippet,omitempty"`
				Channels    []string `json:"channels,omitempty"`
			}
			out := make([]brief, 0, len(hits))
			for _, h := range hits {
				out = append(out, brief{
					ID: h.ID, Title: h.Title, Description: h.Description,
					Tags: h.Tags, Layer: h.Layer, Status: h.Status, Score: h.Score,
					Quality: h.QualityScore, Source: h.Source, Snippet: h.Snippet,
					Channels: h.Channels,
				})
			}
			return jsonResult(map[string]any{
				"count":   len(out),
				"entries": out,
				"note":    "구체적인 명령/본문이 필요하면 kb_get(id)를 쓰세요. 어떤 공략을 사용했다면 kb_mark_used(id)로 채택을 한 번 기록하세요. 지식 항목은 과거 실전에서 나온 것이므로 명령은 현재 대상에서 검증한 뒤 확대하세요.",
			})
		},
	)
}

// kbGet은 지식 항목 하나의 전문(commands 포함)을 가져온다.
func (t *ToolSet) kbGet() actool.CoreTool {
	return readTool(
		"kb_get",
		"지식 베이스 항목의 전문을 가져옵니다: 상세 방법, 재현 가능한 명령, 검증 방법과 경계. 먼저 kb_search로 id를 얻으세요.",
		obj(map[string]any{
			"id": idp("지식 항목 id(kb_search가 반환한 id)"),
		}, "id"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			if kbStore == nil {
				return actool.Errorf("kb_get 비활성: " + kbUnavailable), nil
			}
			var a struct {
				ID int64 `json:"id"`
			}
			if err := json.Unmarshal(in, &a); err != nil {
				return actool.Errorf("파라미터 파싱 실패"), nil
			}
			if a.ID <= 0 {
				return actool.Errorf("id는 양의 정수여야 합니다"), nil
			}
			e, err := kbStore.Get(a.ID)
			if err != nil {
				return kbToolError("지식 항목 가져오기", err)
			}
			return jsonResult(map[string]any{
				"id":           e.ID,
				"title":        e.Title,
				"description":  e.Description,
				"detail":       e.Detail,
				"commands":     e.Commands,
				"tags":         e.Tags,
				"layer":        e.Layer,
				"status":       e.Status,
				"confidence":   e.Confidence,
				"source":       e.Source,
				"license":      e.License,
				"products":     e.Products,
				"vuln_classes": e.VulnClasses,
				"platforms":    e.Platforms,
				"cve_ids":      e.CVEIDs,
				"uses":         e.Uses,
				"note":         "지식 베이스 내용은 과거 실전에서 나온 것이라 이 대상 환경과 다를 수 있습니다: 먼저 작은 범위에서 검증한 뒤 확대하고, 명령을 그대로 베껴 무작정 실행하지 마세요.",
			})
		},
	)
}

// kbMarkUsed는 지식 항목 하나에 채택을 한 번 기록한다(정렬과 품질 판단에 영향).
func (t *ToolSet) kbMarkUsed() actool.CoreTool {
	return writeTool(
		"kb_mark_used",
		"「이 지식이 실제로 유용했음」을 기록합니다: kb_search가 준 id로 한 번 호출하세요. 유용한 경험이 앞에 오도록 하는 데 씁니다.",
		obj(map[string]any{
			"id": idp("지식 항목 id"),
		}, "id"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			if kbStore == nil {
				return actool.Errorf("kb_mark_used 비활성: " + kbUnavailable), nil
			}
			var a struct {
				ID int64 `json:"id"`
			}
			if err := json.Unmarshal(in, &a); err != nil {
				return actool.Errorf("파라미터 파싱 실패"), nil
			}
			if a.ID <= 0 {
				return actool.Errorf("id는 양의 정수여야 합니다"), nil
			}
			if err := kbStore.MarkUsed(a.ID); err != nil {
				return kbToolError("채택 기록", err)
			}
			return actool.Text(fmt.Sprintf("kb entry %d marked used", a.ID)), nil
		},
	)
}

// kbToolError는 DB 오류를 마스킹된 도구 회신으로 바꾼다: 드라이버/테이블 구조의 세부는 서버 로그에만 남고
// 모델 컨텍스트나 프런트엔드 응답에는 들어가지 않는다.
func kbToolError(action string, err error) (actool.Result, error) {
	switch {
	case errors.Is(err, db.ErrKBEntryNotFound):
		return actool.Errorf("지식 항목이 없습니다(삭제되었을 수 있음)"), nil
	case errors.Is(err, db.ErrKBEntryInvalid):
		return actool.Errorf(action + "실패: 요청 파라미터가 올바르지 않습니다"), nil
	}
	log.Printf("[kb] %s: %v", action, err)
	return actool.Errorf(action + "실패(서버에 원인이 기록됨)"), nil
}
