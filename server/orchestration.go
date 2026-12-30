package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/chu0119/pojun/agent"
	"github.com/chu0119/pojun/db"
)

// jsonResult marshals v to a JSON tool result.
func jsonResult(v any) (actool.Result, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return actool.Errorf(err.Error()), nil
	}
	return actool.Text(string(b)), nil
}

// 이 파일은 P2 「작업 간 편성 도구 집합」(docs/跑分编排 §2 P2)을 구현. host 도구이며
// Manager(임의 작업의 Store), Engine(일시 중지), 작업 생성 절차에 접근해야 해 server 계층에 있다.
// 읽기류 도구는 「기존 per-task 도구」를 대상 작업의 store에서 돌리도록 리디렉션(임시 ToolSet을 만들어
// 해당 도구를 Call)해 로직을 완전히 재사용. 제어류(spawn/pause)는 Manager/Engine을 직접 호출.
// 트래픽 도구처럼 tools 테이블에 seed하고 agent별 바인딩(편성 agent에 바인딩해야 보임).

// hostTools is the runtime host-tool provider fed to ToolAugment: traffic tools
// (gated by capture) + cross-task orchestration tools + user-defined custom tools.
// The second return is the names of custom tools flagged `deferred` (schema
// withheld, routed via SearchExtraTools/ExecuteExtraTool). Per-agent binding still
// decides who actually sees any of them.
//
//nolint:unused // used as the hostTools provider in wireAgentAugment
func (s *Server) hostTools() ([]actool.CoreTool, map[string][]string) {
	tools := append([]actool.CoreTool{}, s.m.HostTools()...)
	tools = append(tools, s.orchestrationTools()...)
	tools = append(tools, s.findingRetestTools()...)
	tools = append(tools, s.platformTools()...) // 플랫폼 조작 도구(skill/도구/MCP 생성·수정, Auto용)
	tools = append(tools, s.proxyTools()...)    // 프록시 풀: 상태 조회 + 나쁜 출구 보고
	custom, err := s.customTools()
	if err != nil {
		log.Printf("[custom-tool] 로드 실패: %v", err)
		return tools, nil
	}
	tools = append(tools, custom...)
	// deferred custom tools → name -> its bound agent keys. ToolAugment turns a
	// name into a deferred entry only for agents it's actually bound to (so we don't
	// advertise a tool the per-agent binding will drop from the callable set).
	deferred := map[string][]string{}
	rows, _ := s.m.pg.ListCustomTools()
	for _, t := range rows {
		if t.Deferred && t.Enabled {
			deferred[t.Key] = t.Agents
		}
	}
	return tools, deferred
}

// orchestrationTools returns the cross-task tool set. Bound per-agent via the
// tools table (default: no binding — opt-in for orchestration agents).
func (s *Server) orchestrationTools() []actool.CoreTool {
	return []actool.CoreTool{
		s.toolListTasks(),
		s.toolListLLMProfiles(),
		s.toolSpawnTask(),
		s.toolPauseTask(),
		s.toolGetTaskGraph(),
		s.toolListTaskFindings(),
		s.toolAddHint(),
		s.toolGetWorkerTrace(),
		s.toolListWorkerTraces(),
		s.toolSearchWorkerTraces(),
		s.toolGetTaskNodeDetail(),
		s.toolUpdateFindingReport(),
		s.toolGetFindingTraffic(),
		s.toolBindFindingTraffic(),
	}
}

// --- schema helpers ---

func strParam(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

// parseProfileID reads an LLM profile id from a tool arg that may arrive as a JSON
// number (5) or a numeric string ("5"); returns 0 when absent/unparseable.
func parseProfileID(raw json.RawMessage) int64 {
	if len(raw) == 0 {
		return 0
	}
	var n int64
	if json.Unmarshal(raw, &n) == nil {
		return n
	}
	var str string
	if json.Unmarshal(raw, &str) == nil {
		v, _ := strconv.ParseInt(strings.TrimSpace(str), 10, 64)
		return v
	}
	return 0
}

func objSchema(props map[string]any, required ...string) map[string]any {
	m := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		req := make([]any, len(required))
		for i, r := range required {
			req[i] = r
		}
		m["required"] = req
	}
	return m
}

func roTool(name, desc string, schema map[string]any, run func(context.Context, json.RawMessage) (actool.Result, error)) actool.CoreTool {
	return actool.Build(actool.Spec{
		Name: name, Description: desc, Schema: schema,
		ReadOnly:   func(json.RawMessage) bool { return true },
		Concurrent: func(json.RawMessage) bool { return true },
		Permissions: func(context.Context, json.RawMessage, permission.Context) permission.Decision {
			return permission.Allowed()
		},
		Run: func(ctx context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			return run(ctx, in)
		},
	})
}

func wrTool(name, desc string, schema map[string]any, run func(context.Context, json.RawMessage) (actool.Result, error)) actool.CoreTool {
	return actool.Build(actool.Spec{
		Name: name, Description: desc, Schema: schema,
		Permissions: func(context.Context, json.RawMessage, permission.Context) permission.Decision {
			return permission.Allowed()
		},
		Run: func(ctx context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			return run(ctx, in)
		},
	})
}

// delegateToTask resolves the `task_id` in the input, builds a ToolSet bound to
// that task's store, strips task_id, and calls the chosen per-task tool — so the
// cross-task read reuses the exact in-task logic against another task.
func (s *Server) delegateToTask(ctx context.Context, in json.RawMessage, pick func(*agent.ToolSet) actool.CoreTool) (actool.Result, error) {
	var head struct {
		TaskID string `json:"task_id"`
	}
	_ = json.Unmarshal(in, &head)
	if strings.TrimSpace(head.TaskID) == "" {
		return actool.Errorf("task_id는 필수입니다"), nil
	}
	t, ok := s.m.Task(head.TaskID)
	if !ok {
		return actool.Errorf("task가 없습니다: " + head.TaskID), nil
	}
	var m map[string]json.RawMessage
	_ = json.Unmarshal(in, &m)
	delete(m, "task_id")
	inner, _ := json.Marshal(m)
	tsx := agent.NewToolSet(t.Store, "orchestrator")
	if s.m.Assets() != nil {
		tsx.SetAssetStore(s.m.Assets(), s.m.Assets().Companies())
	}
	tsx.SetNotify(t.Notify)         // 공용 깨움(전용 콜백이 없는 쓰기 작업이 사용. 읽기 도구는 no-op)
	tsx.SetNotifyHint(t.NotifyHint) // add_hint → 「사람이 전략 힌트 N건 추가: …」 트리거를 기록하고 planner 깨움
	return pick(tsx).Call(ctx, inner, nil)
}

// --- tools ---

func (s *Server) toolListTasks() actool.CoreTool {
	return roTool("list_tasks",
		"모든 작업을 나열(id/설명/목표/상태/실행 시간/부모 작업/LLM 설정). 편성 agent가 전체를 파악하고, 어느 작업이 너무 오래 막혔는지, 각자 어떤 LLM을 쓰는지 보는 데 씁니다. 실행 시간: 실행 중=생성→현재, 종료 상태=생성→마지막 활동(초). llm_profile: 작업 planner/worker가 쓰는 설정 이름, (활성 설정)=전역 활성 설정을 따름.",
		objSchema(map[string]any{}),
		func(context.Context, json.RawMessage) (actool.Result, error) {
			lastAct, _ := s.m.PG().LastActivityAll()
			// id -> name to resolve each task's pinned LLM profile.
			profName := map[int64]string{}
			if profs, err := s.m.pg.ListProfiles(); err == nil {
				for _, p := range profs {
					profName[p.ID] = p.Name
				}
			}
			out := make([]map[string]any, 0)
			for _, t := range s.m.List() {
				status := s.deriveTaskStatus(t)
				end := lastAct[t.ExpID]
				if live := s.engine.LastActivity(t.ID); live > end {
					end = live
				}
				dur := int64(0)
				if status == "running" {
					dur = time.Now().Unix() - t.CreatedAt
				} else if end > t.CreatedAt {
					dur = end - t.CreatedAt
				}
				row := map[string]any{"id": t.ID, "description": t.Description, "goal": t.Goal, "status": status, "run_seconds": dur}
				if t.ParentRef != "" {
					row["parent_ref"] = t.ParentRef
				}
				llmState := t.llmStateSnapshot()
				if llmState.ProfileID == nil {
					row["llm_profile"] = "(활성 설정)"
				} else if n, ok := profName[*llmState.ProfileID]; ok {
					row["llm_profile"] = n
				} else {
					row["llm_profile"] = fmt.Sprintf("#%d(삭제됨)", *llmState.ProfileID)
				}
				out = append(out, row)
			}
			return jsonResult(out)
		})
}

// toolListLLMProfiles lists the available LLM profiles (name/model/active) so an
// orchestration agent can pick one for spawn_task's llm_profile. Never leaks keys.
func (s *Server) toolListLLMProfiles() actool.CoreTool {
	return roTool("list_llm_profiles",
		"사용 가능한 LLM 설정(profile)을 나열: id, 이름, 모델, 형식, 현재 활성 설정 여부. id로 spawn_task의 llm_profile_id 파라미터에 하위 작업 전용 LLM을 지정하세요(예: 정찰은 저렴한 모델, 익스플로잇은 강한 모델). API Key는 포함하지 않습니다.",
		objSchema(map[string]any{}),
		func(context.Context, json.RawMessage) (actool.Result, error) {
			profs, err := s.m.pg.ListProfiles()
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			out := make([]map[string]any, 0, len(profs))
			for _, p := range profs {
				out = append(out, map[string]any{
					"id": p.ID, "name": p.Name, "model": p.Model, "format": p.Format, "is_active": p.IsDefault,
				})
			}
			return jsonResult(map[string]any{"profiles": out})
		})
}

func (s *Server) toolSpawnTask() actool.CoreTool {
	return wrTool("spawn_task",
		"하위 작업을 새로 만들고 탐색 엔진을 시작해 task_id를 반환합니다. 한 가지 일(예: 한 문제/한 목표)을 독립 작업으로 배정하는 데 씁니다. parent_ref는 선택: 현재 편성이 연결된 부모 작업 id를 넣어 부모-자식 연결을 만듭니다."+
			"**한 작업 = 한 목표 + 그 전체 침투 체인**(자산 발견→서비스 식별→취약점 탐지→검증→보고): 같은 목표의 여러 단계는 반드시 같은 작업의 goal에 써야 하며,"+
			"단계별로 여러 작업으로 쪼개 병렬화하지 마세요 — 그러면 같은 자산을 중복 스캔하고, 뒤의 작업은 시작 시 전제 자산이 전혀 없습니다. 서로 의존하지 않는 여러 목표일 때만 여러 작업을 만드세요.",
		objSchema(map[string]any{
			"description":            strParam("작업 설명(짧은 제목)"),
			"goal":                   strParam("작업 목표(무엇을 달성할지)"),
			"parent_ref":             strParam("선택: 부모 작업 id(부모-자식 연결)"),
			"source_task_ids":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": fmt.Sprintf("선택: 읽기 전용으로 상속할 출처 작업 id 목록(최대 %d개). 하위 작업은 이 작업들이 이미 밝힌 자산/결론을 읽기 전용으로 참조해 출발점으로 삼을 수 있습니다; parent_ref의 순수 부모-자식 포인터와 달리 이것은 내용 상속입니다.", db.MaxTaskSourceCount)},
			"llm_profile_id":         map[string]any{"type": "integer", "description": "선택: 이 하위 작업의 planner/worker가 쓸 LLM 설정 id 지정(list_llm_profiles 참고); 비우면 부모 작업을 상속하고, 다시 전역 활성 설정으로 폴백"},
			"timeout_seconds":        map[string]any{"type": "integer", "description": "선택: 작업 단위 타임아웃(초). 도달하면 우아한 마무리를 트리거하고 timeout 종료 상태로 들어감; 비우거나 0 = 무제한"},
			"plan_heartbeat_seconds": map[string]any{"type": "integer", "description": "선택: planner 하트비트 트리거 간격(초). 지난 계획 종료/작업 시작부터 이 값만큼 지나고 그동안 트리거가 없으면 → 계획 한 라운드 트리거(데드락 폴백 + 비행 중 worker 감독을 위한 깨움). 비우거나 0 = 기본 600(10min);"},
			"seed_first_intent":      map[string]any{"type": "boolean", "description": "선택: 간단한 작업에는 켤 수 있음, 생성 시 시드 의도(내용=설명+목표)를 바로 하달해 worker가 첫 라운드 planner를 기다리지 않고 바로 테스트를 시작하게 함; 기본 false(표준 방식: 먼저 계획, 그다음 실행)."},
		}, "description", "goal"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				Description          string          `json:"description"`
				Goal                 string          `json:"goal"`
				ParentRef            string          `json:"parent_ref"`
				SourceTaskIDs        []string        `json:"source_task_ids"`
				LLMProfileID         json.RawMessage `json:"llm_profile_id"`
				TimeoutSeconds       int             `json:"timeout_seconds"`
				PlanHeartbeatSeconds int             `json:"plan_heartbeat_seconds"`
				SeedFirstIntent      bool            `json:"seed_first_intent"`
			}
			_ = json.Unmarshal(in, &a)
			if strings.TrimSpace(a.Description) == "" {
				a.Description = "이름 없는 작업"
			}
			if strings.TrimSpace(a.Goal) == "" {
				return actool.Errorf("goal은 필수입니다"), nil
			}
			if a.TimeoutSeconds < 0 {
				a.TimeoutSeconds = 0
			}
			// 원본 작업의 읽기 전용 상속: 개수 상한 + 각 id 유효/중복 제거/존재, 검증 규칙은 HTTP 작업 생성과 동일.
			if len(a.SourceTaskIDs) > db.MaxTaskSourceCount {
				return actool.Errorf(fmt.Sprintf("연관 작업은 최대 %d개까지 선택할 수 있습니다", db.MaxTaskSourceCount)), nil
			}
			sourceIDs := make([]int64, 0, len(a.SourceTaskIDs))
			seenSources := map[int64]bool{}
			for _, raw := range a.SourceTaskIDs {
				id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
				if err != nil || id <= 0 || seenSources[id] {
					return actool.Errorf("연관 작업 id가 잘못되었거나 중복됩니다"), nil
				}
				if _, ok := s.m.Task(strconv.FormatInt(id, 10)); !ok {
					return actool.Errorf(fmt.Sprintf("연관 작업 #%d이(가) 없습니다", id)), nil
				}
				seenSources[id] = true
				sourceIDs = append(sourceIDs, id)
			}
			// LLM profile resolution: explicit id > inherit parent's pin > active(nil).
			var pin *int64
			if id := parseProfileID(a.LLMProfileID); id > 0 {
				if _, ok := s.loadProfileConfig(id); !ok {
					return actool.Errorf(fmt.Sprintf("LLM 설정 #%d이(가) 없거나 API Key가 설정되지 않았습니다", id)), nil
				}
				pin = &id
			} else if a.ParentRef != "" {
				if pt, ok := s.m.Task(a.ParentRef); ok {
					pin = pt.LLMProfileID
				}
			}
			var llmIDs []int64
			if pin != nil {
				llmIDs = []int64{*pin}
			}
			t, err := s.m.CreateTaskWithOptions(a.Description, a.Goal, db.TaskCreateOptions{
				SourceTaskIDs:        sourceIDs,
				LLMProfileIDs:        llmIDs,
				TimeoutSeconds:       a.TimeoutSeconds,
				PlanHeartbeatSeconds: a.PlanHeartbeatSeconds,
			})
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			if a.ParentRef != "" {
				t.ParentRef = a.ParentRef
				if id, e := strconv.ParseInt(t.ID, 10, 64); e == nil {
					_ = s.m.PG().SetParentRef(id, a.ParentRef)
				}
			}
			// 공용 생성 후 절차, HTTP 작업 생성(server.go createTask)과 같은 launchTask 재사용:
			// seed + 백그라운드에서 보이게 목표 분해(0라운드/LLM 단계/goal 하나씩) + engine.Run.
			// seed_first_intent 기본 false(표준은 먼저 계획 후 실행). 단순 작업은 켜서 work 하나를 바로 내려 테스트.
			s.launchTask(t, a.Description+" "+a.Goal, a.SeedFirstIntent)
			return actool.Text(fmt.Sprintf("task created: %s", t.ID)), nil
		})
}

func (s *Server) toolPauseTask() actool.CoreTool {
	return wrTool("pause_task", "지정한 작업을 일시 중지(그 planner/worker 루프를 멈춤).",
		objSchema(map[string]any{"task_id": strParam("일시 중지할 작업 id")}, "task_id"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				TaskID string `json:"task_id"`
			}
			_ = json.Unmarshal(in, &a)
			t, ok := s.m.Task(a.TaskID)
			if !ok {
				return actool.Errorf("task가 없습니다: " + a.TaskID), nil
			}
			if _, err := s.applyTaskControlWithCause(t, "pause", agent.AbortPausedByOrchestrator); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return actool.Text("task paused: " + a.TaskID), nil
		})
}

func (s *Server) toolGetTaskGraph() actool.CoreTool {
	return roTool("get_task_graph", "지정한 작업의 탐색 그래프 총괄을 읽음(graph_overview와 동일: 자산 수/frontier/발견/커버리지 등), task_id로 작업 지정.",
		objSchema(map[string]any{"task_id": strParam("작업 id")}, "task_id"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			return s.delegateToTask(ctx, in, (*agent.ToolSet).GraphOverviewTool)
		})
}

func (s *Server) toolListTaskFindings() actool.CoreTool {
	return roTool("list_task_findings", "지정한 작업의 확인된 취약점을 읽음(flag/PoC 포함; 각 항목에 id/task_id/intent_id/vulnclass/severity/요약/상태), task_id로 작업 지정.",
		objSchema(map[string]any{"task_id": strParam("작업 id")}, "task_id"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			return s.delegateToTask(ctx, in, (*agent.ToolSet).ListFindingsTool)
		})
}

func (s *Server) toolAddHint() actool.CoreTool {
	return wrTool("add_task_hint", "지정한 작업에 전략 힌트를 주입(그 작업의 planner가 다음 라운드에 의도를 생성할 때 읽음).\n"+
		"★일괄 우선: 여러 힌트를 hints 배열에 넣어 한 번에 제출(ids 배열 반환, hints와 길이·순서 동일, 실패 항목은 id=0); 단건이면 hints를 생략하고 최상위 text를 바로 주세요.",
		objSchema(map[string]any{
			"task_id":      strParam("작업 id"),
			"hints":        map[string]any{"type": "array", "description": "【이것을 우선 사용】힌트 배열, 각 원소 필드는 최상위와 동일(text/asset_ids/traffic_refs).", "items": objSchema(map[string]any{"text": strParam("힌트 내용"), "asset_ids": map[string]any{"type": "array", "items": map[string]any{"type": "integer"}}, "traffic_refs": agent.HintTrafficSchema()})},
			"text":         strParam("[단건] 힌트 내용"),
			"traffic_refs": agent.HintTrafficSchema(),
			"asset_ids":    map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "고정할 자산 id(선택, 0/1/다수; 이 작업 내 자산 id)"},
		}, "task_id"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			return s.delegateToTask(ctx, in, (*agent.ToolSet).AddHintTool)
		})
}

func (s *Server) toolGetWorkerTrace() actool.CoreTool {
	return roTool("get_task_worker_trace",
		"지정한 작업의 어떤 work(의도) 실행 과정을 봄: get_task_worker_trace(task_id, intent_id)로 단계 요약을 보고; step_ids=[...]를 붙여 그 단계들의 전체 내용을 가져옴(한 번에 최대 5개, 더 넘기면 앞 5개만 반환).",
		objSchema(map[string]any{
			"task_id":   strParam("작업 id"),
			"intent_id": map[string]any{"type": "integer", "description": "의도 id(이 작업 내 work)"},
			"step_ids":  map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "선택: 전체 내용을 가져올 단계 id(한 번에 최대 5개, 더 넘기면 앞 5개만 반환, 나머지는 omitted_step_ids에 나열)"},
		}, "task_id", "intent_id"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			return s.delegateToTask(ctx, in, (*agent.ToolSet).GetWorkerTraceTool)
		})
}

func (s *Server) toolListWorkerTraces() actool.CoreTool {
	return roTool("list_task_worker_traces", "지정한 작업에서 어떤 work(의도)들이 실행되었는지 + 각자 단계 수를 나열, 어떤 work를 살펴볼 가치가 있는지 찾는 데 씀(그다음 get_task_worker_trace 사용).",
		objSchema(map[string]any{"task_id": strParam("작업 id")}, "task_id"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			return s.delegateToTask(ctx, in, (*agent.ToolSet).ListWorkerTracesTool)
		})
}

func (s *Server) toolSearchWorkerTraces() actool.CoreTool {
	return roTool("search_task_worker_traces", "지정한 작업에서 모든 work의 실행 과정을 키워드로 검색(일치한 단계 요약 + intent_id 반환).",
		objSchema(map[string]any{"task_id": strParam("작업 id"), "q": strParam("검색 키워드")}, "task_id", "q"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			return s.delegateToTask(ctx, in, (*agent.ToolSet).SearchWorkerTracesTool)
		})
}

func (s *Server) toolGetTaskNodeDetail() actool.CoreTool {
	return roTool("get_task_node_detail",
		"지정한 작업의 어떤 탐색 그래프 노드의 전체 내용을 읽음(발견/사실/의도/목표: 요약 + 상세/증거/PoC). id는 탐색 노드 id(예: report_finding 반환값, 또는 list_task_findings의 id). 취약점 보고서를 쓰기 전에 이것으로 그 취약점의 전체 증거를 가져오세요.",
		objSchema(map[string]any{
			"task_id": strParam("작업 id"),
			"id":      map[string]any{"type": "integer", "description": "탐색 그래프 노드 id(자산 id 아님)"},
		}, "task_id", "id"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			return s.delegateToTask(ctx, in, (*agent.ToolSet).NodeDetailTool)
		})
}

// toolUpdateFindingReport writes/overwrites a finding's detailed Markdown report.
// 번호 기준(내부판 v0.12.69 장점, 5차 A1): findings.id(취약점 기록 주 키)와
// findings.node_id(탐색 노드 ID)는 독립 일련번호라 같은 숫자가 양쪽 기록에 겹칠 수 있다.
// finding_node_id(report_finding 첫 줄 「finding recorded: <id>」)를 우선 전달.
// finding_record_id(JSON의 finding_id)도 받음. 기준 없는 호환 인자 finding_id는 겹치지 않을 때만 그대로
// 사용 — 서로 다른 두 기록에 동시에 걸리면 쓰기를 거부하고 회신에서 길을 안내.
func (s *Server) toolUpdateFindingReport() actool.CoreTool {
	return wrTool("update_finding_report",
		"이미 등록된 취약점에 【상세 보고서】를 쓰거나 업데이트(Markdown 전문, 전체를 기존 내용에 덮어씀). ★id 기준은 report_finding 첫 줄 반환값과 일치해야 함: finding_node_id(\"finding recorded: <id>\"의 숫자)를 우선 넘기고; JSON 회신의 finding_id는 finding_record_id로 넘기세요. 보고서에는 취약점 개요, 영향과 피해, 재현 단계, 증거/PoC, 수정 권고를 포함하는 것을 권장.",
		objSchema(map[string]any{
			"finding_node_id":   map[string]any{"type": "integer", "description": "【우선】탐색 노드 id(report_finding 첫 줄 반환 id)"},
			"finding_record_id": map[string]any{"type": "integer", "description": "취약점 기록 id(report_finding JSON 회신의 finding_id); finding_node_id와 둘 중 하나"},
			"finding_id":        map[string]any{"type": "integer", "description": "[구버전 호환] 기준을 구분하지 않았을 때의 id; 두 기준을 동시에 일치시키지 않을 때만 유효"},
			"report":            strParam("상세 보고서 전문, Markdown 형식"),
			"evidence_version":  map[string]any{"type": "integer", "description": "get_finding_traffic이 반환한 증거 version; 보고서가 새 증거 변경을 덮는 것을 막는 데 씀"},
		}, "report"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				EvidenceVersion *int64          `json:"evidence_version"`
				FindingNodeID   json.RawMessage `json:"finding_node_id"`
				FindingRecordID json.RawMessage `json:"finding_record_id"`
				FindingID       json.RawMessage `json:"finding_id"`
				Report          string          `json:"report"`
			}
			_ = json.Unmarshal(in, &a)
			ref := db.FindingRef{}
			switch {
			case a.FindingNodeID != nil:
				ref = db.FindingRef{ID: parseProfileID(a.FindingNodeID), Kind: db.FindingRefNode}
			case a.FindingRecordID != nil:
				ref = db.FindingRef{ID: parseProfileID(a.FindingRecordID), Kind: db.FindingRefRecord}
			case a.FindingID != nil:
				ref = db.FindingRef{ID: parseProfileID(a.FindingID)} // 기준 없음, Auto가 해석
			default:
				return actool.Errorf("finding_node_id 또는 finding_record_id가 필요합니다"), nil
			}
			if ref.ID <= 0 {
				return actool.Errorf("취약점 id가 잘못되었습니다"), nil
			}
			n, err := s.m.pg.SetFindingReportVersion(ctx, ref, a.Report, a.EvidenceVersion)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			if n == 0 {
				return actool.Errorf(fmt.Sprintf("취약점 id=%d에 해당하는 취약점 기록을 찾지 못함(먼저 report_finding으로 등록)", ref.ID)), nil
			}
			return actool.Text(fmt.Sprintf("finding %d report updated (%d chars)", ref.ID, len(a.Report))), nil
		})
}

// deriveTaskStatus mirrors listTasks' status derivation for the list_tasks tool.
func (s *Server) deriveTaskStatus(t *Task) string {
	lifecycle := t.lifecycleSnapshot()
	switch {
	case isTerminalStatus(lifecycle.Status):
		return lifecycle.Status
	case lifecycle.Paused || s.engine.IsPaused(t.ID):
		return "paused"
	case s.engine.ReadyFor(t) && s.engine.Started(t.ID):
		return "running"
	}
	return "created"
}

// orchestrationToolSeeds seeds the cross-task tools into the tools table so they
// are bindable per-agent (default: bound to nobody — opt-in for orchestration
// agents). First-insert only, like the traffic seeds.
func (s *Server) seedOrchestrationTools() {
	// task-op + platform tools default-bind to the built-in Auto agent (원래 플랫폼 조작용).
	// SeedTool 첫 삽입 때 적용. 옛 DB의 이미 seed된 행은 seedAutoDefaultBindings가 보충 바인딩.
	autoAgents, _ := json.Marshal([]string{"auto"})
	for _, t := range s.orchestrationTools() {
		schema, _ := json.Marshal(t.InputSchema())
		bindings := autoAgents
		if t.Name() == "bind_finding_traffic" {
			bindings = json.RawMessage(`["reporter"]`)
		}
		_ = s.m.PG().SeedTool(t.Name(), t.Description(), schema, bindings)
	}
	for _, t := range s.platformTools() {
		schema, _ := json.Marshal(t.InputSchema())
		_ = s.m.PG().SeedTool(t.Name(), t.Description(), schema, autoAgents)
	}
	// 프록시 풀 도구는 기본으로 worker + planner에 바인딩: 실행자가 「대상이 안 붙음」을 만나면 풀 상태를 조회하고
	// 나쁜 출구를 보고할 수 있어야 하며, 계획자도 정세를 읽을 때 쓴다.
	proxyAgents, _ := json.Marshal([]string{"worker", "planner"})
	for _, t := range s.proxyTools() {
		schema, _ := json.Marshal(t.InputSchema())
		_ = s.m.PG().SeedTool(t.Name(), t.Description(), schema, proxyAgents)
	}
	s.refreshBuiltinToolSchemas()
	s.seedAutoDefaultBindings()
	s.seedPlannerDefaultBindings()
	s.seedPlannerListAssetsBinding()
	s.seedCompanyScopeRebind()
	s.seedWorkerReadToolsUnbind() // list_facts/list_companies/list_worker_traces를 worker 기본에서 바인딩 해제(일회성)
	s.seedWorkerReadbackRebind()  // 옛 마이그레이션의 오삭제 수정: search_all_worker_traces/get_worker_trace/node_detail을 worker에 다시 바인딩(일회성)
	s.seedAutoReportFindingBinding()
	s.reseedGoalsPrompt()             // goals 프롬프트에 「작업 제약 뽑기」 단계 추가 → 옛 DB에 새 기본 버전 하나 덧붙임(일회성)
	s.reseedMainAgentPrompt()         // mainagent 프롬프트에 「목표 달성 후 add_intent면 목표를 만들지 되묻기」 추가(일회성)
	s.reseedPlannerPrompt()           // planner 프롬프트: 「의도 0」 정당 사유 재작성 + 정량 검수 대조 추가(일회성)
	s.reseedWorkerPrompt()            // worker 프롬프트: 부정 결론의 증거 문턱 추가(일회성)
	s.seedReporterAgent()             // 「보고서 작성」 agent + 도구 바인딩 + finding 트리거 사전 설치(일회성)
	s.upgradeReporterTriggerMessage() // 옛 DB 보충 마이그레이션: reporter가 evidence_version을 돌려보내게 함(일회성)
	s.seedFindingTrafficTools()       // 선택 증거 인자와 읽기 전용 증거 도구를 추가, 사용자 설정은 보존
	s.seedFindingWorkflowTools()
	// 주: pentest의 기본 도구 바인딩은 마이그레이션 불필요 — BuiltinToolSeeds가 새 초기화 때
	// list_assets/insert_assets/report_finding/list_findings/list_companies를 pentest와 함께 seed한다
	// (프로젝트에 옛 DB가 없어 마이그레이션 안 함).
}

// refreshBuiltinToolSchemas propagates code schema/description changes on the
// orchestration + platform tools into already-seeded rows ONCE per version flag —
// SeedTool is first-insert-only, so a new param (e.g. spawn_task 的 llm_profile) never
// reaches an old DB otherwise. Preserves each tool's agent binding + enabled flag.
// Bump the flag whenever these tools' schemas/descriptions change in code.
func (s *Server) refreshBuiltinToolSchemas() {
	const flag = "tool_schema_refresh_v8_spawntask_one_target"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	tools := append(s.orchestrationTools(), s.platformTools()...)
	for _, t := range tools {
		schema, _ := json.Marshal(t.InputSchema())
		if err := s.m.pg.RefreshToolDefaults(t.Name(), t.Description(), schema); err != nil {
			log.Printf("[tools] refresh %s schema failed: %v", t.Name(), err)
		}
	}
	// 동시에 일부 내장 agent 도구를 코드 기본으로 갱신:
	//   - goal_met: 옛 DB seed의 설명에 「이번 계획 라운드 종료」라는 오도가 있어 planner가 「빈 라운드 끝내기」
	//     수단으로 여겨 막 시작하자마자 작업 전체를 완료로 오판했다.
	//   - insert_assets: related 인자 추가(자산이 현재 작업과 관련 있는지, 커버리지에 넣을지 표시).
	//     SeedTool은 첫 삽입만이라 옛 DB의 seed된 schema는 아니면 새 인자를 못 받음.
	//   - list_facts: 페이지 방식으로, limit/before/q 인자 추가. 옛 DB의 빈 schema는 아니면 도구 관리 페이지에
	//     「인자 없음」으로 보이고 모델도 인자 설명을 못 받음.
	refreshBuiltin := map[string]bool{"goal_met": true, "insert_assets": true, "list_facts": true}
	for _, sd := range agent.BuiltinToolSeeds() {
		if !refreshBuiltin[sd.Key] {
			continue
		}
		schema, _ := json.Marshal(sd.Schema)
		if err := s.m.pg.RefreshToolDefaults(sd.Key, sd.Desc, schema); err != nil {
			log.Printf("[tools] refresh %s desc failed: %v", sd.Key, err)
		}
	}
	_ = s.m.pg.SetSetting(flag, "true")
	log.Printf("[tools] orchestration/platform 도구 schema를 코드 기본값으로 새로고침함(일회성)")
}

// reseedGoalsPrompt는 goals 목표 분해기의 프롬프트를 【현재 코드 기본】으로 갱신 — 기본 본문에
// 「먼저 작업 제약을 뽑고(set_constraints) 목표를 분해」 단계가 추가됐는데 SeedPromptIfEmpty는 첫 삽입만이라
// 옛 DB의 version 1은 이 단계를 못 받는다. 여기서 버전 관리로 【새 버전 하나를 덧붙이고】 전환
// (ResetPromptToDefault). 옛 버전은 이력에 남아 사용자가 손본 경우 버전 기록에서 되찾을 수 있다.
// settings flag 가드 → 한 번만. 이후 기본이 또 바뀌면 이 flag를 올림. 새 DB는 처리 불필요(SeedPromptIfEmpty가
// 최신 기본을 seed).
func (s *Server) reseedGoalsPrompt() {
	const flag = "goals_prompt_constraint_step_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	defer func() { _ = s.m.pg.SetSetting(flag, "true") }() // 성공 여부와 무관하게 한 번만 시도
	a, err := s.m.pg.GetAgentByKey("goals")
	if err != nil || a == nil {
		return // 새 DB에 아직 agent 행이 없으면 seedPrompts가 최신 기본을 바로 seed하므로 이 마이그레이션 불필요
	}
	tmpl := agent.BuiltinPromptSeeds()["goals"]
	if tmpl == "" {
		return
	}
	// 새 DB는 seedPrompts가 최신 기본을 seed → 현재 버전이 이미 코드 기본과 같아 중복 버전을 덧붙일 필요 없음.
	if cur, err := s.m.pg.CurrentPrompt(a.ID); err == nil && cur == tmpl {
		return
	}
	if _, err := s.m.pg.ResetPromptToDefault(a.ID, tmpl); err != nil {
		log.Printf("[prompts] goals 프롬프트를 새 기본값으로 다시 새로고침 실패: %v", err)
		return
	}
	log.Printf("[prompts] goals 프롬프트에 새 기본 버전을 추가함(작업 제약 추출 단계 추가, 일회성)")
}

// reseedMainAgentPrompt는 mainagent 프롬프트를 【현재 코드 기본】으로 갱신 — 기본 본문에 「목표가 전부
// 달성된 뒤 add_intent로 의도를 바로 던지면 정식 목표로 등록할지 사람에게 되묻기」 안내가 추가됐는데 SeedPromptIfEmpty는 첫 삽입만이라
// 옛 DB의 기존 버전은 못 받는다. 버전 관리로 【새 버전 하나를 덧붙이고】 전환(ResetPromptToDefault), 옛 버전은
// 이력에 남아 사용자가 손본 경우 버전 기록에서 되찾을 수 있다. settings flag 가드 → 한 번만. 새 DB는 처리 불필요
// (SeedPromptIfEmpty가 최신 기본을 seed). reseedGoalsPrompt와 완전히 같은 구조.
func (s *Server) reseedMainAgentPrompt() {
	const flag = "mainagent_prompt_goalless_intent_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	defer func() { _ = s.m.pg.SetSetting(flag, "true") }() // 성공 여부와 무관하게 한 번만 시도
	a, err := s.m.pg.GetAgentByKey("mainagent")
	if err != nil || a == nil {
		return // 새 DB에 아직 agent 행이 없으면 seedPrompts가 최신 기본을 바로 seed하므로 이 마이그레이션 불필요
	}
	tmpl := agent.BuiltinPromptSeeds()["mainagent"]
	if tmpl == "" {
		return
	}
	// 새 DB는 seedPrompts가 최신 기본을 seed → 현재 버전이 이미 코드 기본과 같아 중복 버전을 덧붙일 필요 없음.
	if cur, err := s.m.pg.CurrentPrompt(a.ID); err == nil && cur == tmpl {
		return
	}
	if _, err := s.m.pg.ResetPromptToDefault(a.ID, tmpl); err != nil {
		log.Printf("[prompts] mainagent 프롬프트를 새 기본값으로 다시 새로고침 실패: %v", err)
		return
	}
	log.Printf("[prompts] mainagent 프롬프트에 새 기본 버전을 추가함(목표 달성 후 되물어 목표 생성 추가, 일회성)")
}

// reseedPlannerPrompt는 planner 프롬프트를 【현재 코드 기본】으로 갱신 — 기본 본문을 간결히 리팩터하고 「절제」를
// 중복 제거 전용으로 낮췄으며 「깊이가 커버리지보다 우선」, 「마지노선: 목표 미달성이고 실행 중 의도가 없으면 반드시 산출」을 추가, 부정 결론 재검토에 상한을 둠.
// 기본에 실질 변경이 있을 때마다 아래 flag를 올려(현재 v2) 기존 옛 DB를 다시 갱신. SeedPromptIfEmpty는 첫 삽입만이라 옛 DB의 기존 버전은 못 받으므로 버전 관리로
// 【새 버전 하나를 덧붙이고】 전환(ResetPromptToDefault), 옛 버전은 이력에 남아 사용자가 손본 경우 버전 기록에서
// 되찾을 수 있다. settings flag 가드 → 한 번만. 새 DB는 처리 불필요(SeedPromptIfEmpty가 최신 기본을 seed).
// reseedGoalsPrompt와 완전히 같은 구조.
func (s *Server) reseedPlannerPrompt() {
	const flag = "planner_prompt_compact_realistic_v2"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	defer func() { _ = s.m.pg.SetSetting(flag, "true") }() // 성공 여부와 무관하게 한 번만 시도
	a, err := s.m.pg.GetAgentByKey("planner")
	if err != nil || a == nil {
		return // 새 DB에 아직 agent 행이 없으면 seedPrompts가 최신 기본을 바로 seed하므로 이 마이그레이션 불필요
	}
	tmpl := agent.BuiltinPromptSeeds()["planner"]
	if tmpl == "" {
		return
	}
	// 새 DB는 seedPrompts가 최신 기본을 seed → 현재 버전이 이미 코드 기본과 같아 중복 버전을 덧붙일 필요 없음.
	if cur, err := s.m.pg.CurrentPrompt(a.ID); err == nil && cur == tmpl {
		return
	}
	if _, err := s.m.pg.ResetPromptToDefault(a.ID, tmpl); err != nil {
		log.Printf("[prompts] planner 프롬프트를 새 기본값으로 다시 새로고침 실패: %v", err)
		return
	}
	log.Printf("[prompts] planner 프롬프트에 새 기본 버전을 추가함(간결 재구성+절제 강등 중복 제거+깊이 우선+부정 재검토 상한, 일회성)")
}

// reseedWorkerPrompt는 worker 프롬프트를 【현재 코드 기본】으로 갱신 — 기본 본문의 record_fact 단락에서 「부정 결론은
// 관찰+시험적 해석으로」 문장 전체를 삭제하고 confidence(observed/inferred)를 「이 의도의 수단을 다 썼는가」와 분리(계획자를 오도하기 쉬움),
// facts 배열의 분할 조건도 「서로 완전히 독립이고 합칠 수 없는」 극소수 예외로 조임. flag를 v3로 올려 옛 DB를 다시 갱신.
// SeedPromptIfEmpty는 첫 삽입만이라 옛 DB의 기존 버전은 못 받으므로 버전 관리로 【새 버전 하나를 덧붙이고】 전환, 옛 버전은 이력에 남아 되찾을 수 있다.
// settings flag 가드 → 한 번만. 새 DB는 처리 불필요. reseedGoalsPrompt와 완전히 같은 구조.
func (s *Server) reseedWorkerPrompt() {
	const flag = "worker_prompt_compact_v4"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	defer func() { _ = s.m.pg.SetSetting(flag, "true") }() // 성공 여부와 무관하게 한 번만 시도
	a, err := s.m.pg.GetAgentByKey("worker")
	if err != nil || a == nil {
		return // 새 DB에 아직 agent 행이 없으면 seedPrompts가 최신 기본을 바로 seed하므로 이 마이그레이션 불필요
	}
	tmpl := agent.BuiltinPromptSeeds()["worker"]
	if tmpl == "" {
		return
	}
	// 새 DB는 seedPrompts가 최신 기본을 seed → 현재 버전이 이미 코드 기본과 같아 중복 버전을 덧붙일 필요 없음.
	if cur, err := s.m.pg.CurrentPrompt(a.ID); err == nil && cur == tmpl {
		return
	}
	if _, err := s.m.pg.ResetPromptToDefault(a.ID, tmpl); err != nil {
		log.Printf("[prompts] worker 프롬프트를 새 기본값으로 다시 새로고침 실패: %v", err)
		return
	}
	log.Printf("[prompts] worker 프롬프트에 새 기본 버전을 추가함(컨텍스트 조회 단계를 list_assets/list_findings로 수렴, list_facts/node_detail/asset_neighbors 제거, 일회성)")
}

// reporterToolCallMessage는 보고서를 쓰기 전에 get_finding_traffic을 먼저 읽으라고 무조건 요구해야 함.
// 이 도구는 읽기 전용이고 「캡처 스위치에 의존하지 않으며」 자동 바인딩이 꺼져도 수동 바인딩 증거를 읽는다. 여기를
// 「자동 바인딩 켜야 읽기」로 쓰면 기본 끔 설정에서 reporter가 evidence_version을 안 보내고
// SetFindingReportVersionByNodeID가 legacy 의미대로 -1을 써, 취약점 상세와 Markdown 내보내기에
// 「증거가 변경됨, 보고서 갱신 대기」가 영구히 남으며 UI에 지울 입구가 없다.
const reporterToolCallMessage = "위에서 방금 취약점 하나가 report_finding으로 등록되었습니다. 반환 JSON의 finding_id(독립 취약점 기록 ID)와 finding_node_id(탐색 노드 ID)를 읽고," +
	"먼저 get_finding_traffic(finding_id)로 현재 증거 목록과 그 version을 읽으세요(빈 목록은 정상이며 평소대로 보고서를 쓰세요);" +
	"실행 지침이 자동 바인딩을 활성화했으면 읽기 전에 이번 취약점의 트래픽을 확인·연결하세요. 노드 상세는 finding_node_id를 쓰세요." +
	"마지막에 update_finding_report(finding_id=finding_node_id, report, evidence_version=실제 읽은 버전)를 호출해 저장하세요," +
	"evidence_version은 반드시 넘기세요, 그렇지 않으면 보고서가 영구히 업데이트 대기로 표시됩니다. 두 가지 번호를 섞어 쓰지 마세요."

// 옛 트리거 메시지(0.3.8 이전). 이것과 글자 그대로 같은 기록만 마이그레이션이 덮으며 사용자가 바꾼 것은 그대로.
const reporterToolCallMessageV1 = "위에서 방금 취약점 하나가 report_finding으로 등록되었습니다. 트리거 컨텍스트에서 finding_id" +
	"(도구가 반환한 \"finding recorded: <id>\"의 숫자)와 작업 id를 꺼내, 당신의 역할에 따라 그 취약점의 상세 보고서를 작성하고," +
	"마지막에 update_finding_report(finding_id, report)를 호출해 저장하세요."

// upgradeReporterTriggerMessage는 옛 DB에서 아직 기본 문구인 reporter 트리거 메시지를 새 버전으로 갱신.
// seedReporterAgent는 reporter_agent_seed_v1 가드가 있고 agent를 새로 만들 때만 트리거를 쓰므로
// 업그레이드한 DB는 새 문구를 못 받는다 — 도구 schema는 seedFindingTrafficTools가 evidence_version을 보충하지만
// reporter에게 그것을 쓰라고 알려주는 것이 없다. 일회성이며 안 바뀐 문구만 덮음.
func (s *Server) upgradeReporterTriggerMessage() {
	const flag = "reporter_trigger_evidence_version_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	defer func() { _ = s.m.pg.SetSetting(flag, "true") }() // 한 번만 시도
	triggers, err := s.m.pg.ListTriggersFor("reporter")
	if err != nil {
		log.Printf("[reporter] 트리거 읽기 실패: %v", err)
		return
	}
	for _, t := range triggers {
		if !t.OnToolCall || t.ToolCallMessage != reporterToolCallMessageV1 {
			continue // 사용자가 바꿨거나 finding 트리거가 아니면 안 건드림.
		}
		t.ToolCallMessage = reporterToolCallMessage
		if err := s.m.pg.UpdateTrigger(t); err != nil {
			log.Printf("[reporter] 트리거 메시지 업그레이드 실패: %v", err)
			return
		}
		log.Printf("[reporter] 트리거 메시지를 evidence_version을 읽고 회신하도록 업그레이드함")
	}
}

// seedReporterAgent는 「보고서 작성」 커스텀 agent를 미리 만든다(builtin=false, UI에서 편집/삭제 가능):
// update_finding_report + 작업 조회 도구를 바인딩하고 「report_finding 호출 시 발동」 트리거를 건다 —
// 취약점이 등록될 때마다 깨워 상세 보고서를 씀. 일회성(settings flag 가드): 사용자가 지운 뒤 다시 안 만듦.
// 의존: orchestration 도구가 이 함수 위에서 SeedTool로 들어가 있어 바인딩 가능.
//
// flag 가드는 「한 번 돌면 영원히 방치」가 아니다: agent는 있는데 트리거/도구 바인딩이 없으면(오삭제,
// DB 마이그레이션, DB 비운 뒤 복구) 반드시 **빠진 부분만 보충** — 아니면 취약점 보고 뒤 보고 Agent가 자동
// 발동하지 않아 트래픽 증거를 확인하는 사람이 없어진다. 이미 있는 부분은 **덮지 않으며**
// 사용자가 바꾼 내용은 그대로.
func (s *Server) seedReporterAgent() {
	const flag = "reporter_agent_seed_v1"
	seeded := false
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		seeded = true
	}
	if !seeded {
		defer func() { _ = s.m.pg.SetSetting(flag, "true") }() // 성공 여부와 무관하게 한 번만 시도
	}

	exist, _ := s.m.pg.GetAgentByKey("reporter")
	if exist != nil {
		// agent가 이미 있음(builtin 또는 사용자 수동 생성) — 빠진 트리거와 바인딩만 보충, 덮지 않음.
		s.repairReporterAgent(exist)
		return // key가 이미 점유됨(사용자 수동 생성) — 덮지 않음
	}
	a, err := s.m.pg.CreateAgent("reporter", "보고서 작성",
		"취약점 상세 보고서 작성: 취약점 발견 시 자동 트리거, 증거와 실행 과정을 조회한 뒤 Markdown 보고서를 쓰고 기록.")
	if err != nil {
		log.Printf("[reporter] agent 생성 실패: %v", err)
		return
	}
	if err := s.m.pg.SeedPromptIfEmpty(a.ID, agent.ReporterDefaultPrompt); err != nil {
		log.Printf("[reporter] seed prompt 실패: %v", err)
	}
	// 트리거 실행 정책: parallel + none — 취약점 하나에 보고서 하나, 여러 finding이 동시에 각자 씀.
	// merge는 none이어야 함: 아니면(기본 all) finding 묶음이 한 번의 실행으로 합쳐져 병렬이 무의미.
	// maxParallel=5: 동시에 최대 5개 보고 세션, 순간 LLM 호출 과다 방지.
	if err := s.m.pg.SetAgentTriggerBehavior("reporter", "parallel", "none", 5); err != nil {
		log.Printf("[reporter] 트리거 실행 정책 설정 실패: %v", err)
	}
	// 필요한 도구 바인딩: 보고서 쓰기 + 증거/실행 과정/정세 읽기.
	if err := s.m.pg.AddAgentToToolBinding("reporter", []string{
		"update_finding_report", "get_task_node_detail", "list_task_findings",
		"get_task_worker_trace", "list_task_worker_traces", "search_task_worker_traces",
		"get_task_graph",
	}); err != nil {
		log.Printf("[reporter] 도구 바인딩 실패: %v", err)
	}
	// 트리거: report_finding 호출 시 발동(도구가 "finding recorded: <id>"로 finding_id를 반환하며
	// 작업 id도 트리거 메시지에 있음).
	if _, err := s.m.pg.CreateTrigger(&db.AgentTrigger{
		AgentKey:        "reporter",
		Enabled:         true,
		OnToolCall:      true,
		ToolNames:       []string{"report_finding"},
		ToolCallMessage: reporterToolCallMessage,
	}); err != nil {
		log.Printf("[reporter] 트리거 생성 실패: %v", err)
	}
	log.Printf("[reporter] 「보고서 작성」 agent + finding 트리거를 사전 설정함")
}

// repairReporterAgent는 reporter에 빠진 report_finding 트리거와 도구 바인딩을 보충.
// 이미 있는 것은 안 건드림 — 사용자가 도구 목록이나 트리거 메시지를 바꿨을 수 있음.
func (s *Server) repairReporterAgent(a *db.Agent) {
	triggers, err := s.m.pg.ListTriggersFor("reporter")
	if err != nil {
		log.Printf("[reporter] 트리거 읽기 실패: %v", err)
		return
	}
	hasFindingTrigger := false
	for _, t := range triggers {
		if t.OnToolCall && containsString(t.ToolNames, "report_finding") {
			hasFindingTrigger = true
			break
		}
	}
	if !hasFindingTrigger {
		if _, err := s.m.pg.CreateTrigger(&db.AgentTrigger{
			AgentKey:        "reporter",
			Enabled:         true,
			OnToolCall:      true,
			ToolNames:       []string{"report_finding"},
			ToolCallMessage: reporterToolCallMessage,
		}); err != nil {
			log.Printf("[reporter] report_finding 트리거 보충 생성 실패: %v", err)
		} else {
			log.Printf("[reporter] 누락된 report_finding 트리거를 보충 생성함")
		}
	}
	// 도구 바인딩도 같음: 빠진 것만 보충, 이미 바인딩된 것은 안 건드림.
	for _, key := range []string{
		"update_finding_report", "get_task_node_detail", "list_task_findings",
		"get_task_worker_trace", "list_task_worker_traces", "search_task_worker_traces",
		"get_task_graph",
	} {
		if err := s.m.pg.AddAgentToToolBinding("reporter", []string{key}); err != nil {
			log.Printf("[reporter] 도구 %s 보충 바인딩 실패: %v", key, err)
		}
	}
	_ = a
}

// containsString reports whether list contains s.
func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// seedAutoReportFindingBinding adds "auto" to report_finding's binding ONCE so
// conversation-context agents can call it without requiring an intent_id.
func (s *Server) seedAutoReportFindingBinding() {
	const flag = "auto_report_finding_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	if err := s.m.pg.AddAgentToToolBinding("auto", []string{"report_finding"}); err != nil {
		log.Printf("[auto] report_finding 기본 바인딩 실패: %v", err)
		return
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// seedPlannerDefaultBindings adds "planner" to report_finding's binding ONCE
// (guarded by a settings flag), so existing DBs — whose report_finding row was
// seeded as worker-only — also let the planner record findings. Fresh DBs already
// get it via PlannerTools(); this only backfills without overriding a user unbind.
func (s *Server) seedPlannerDefaultBindings() {
	const flag = "planner_report_finding_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	if err := s.m.pg.AddAgentToToolBinding("planner", []string{"report_finding"}); err != nil {
		log.Printf("[planner] report_finding 기본 바인딩 실패: %v", err)
		return
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// seedPlannerListAssetsBinding adds "planner" to list_assets's binding ONCE
// (guarded by a settings flag), so existing DBs — whose list_assets row was seeded
// as auto/pentest-only — also let the planner query the asset store by DSL. Fresh
// DBs already get it via PlannerTools(); this only backfills without overriding a
// user unbind.
func (s *Server) seedPlannerListAssetsBinding() {
	const flag = "planner_list_assets_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	if err := s.m.pg.AddAgentToToolBinding("planner", []string{"list_assets"}); err != nil {
		log.Printf("[planner] list_assets 기본 바인딩 실패: %v", err)
		return
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// seedCompanyScopeRebind changes add_company_scope's default binding ONCE on
// existing DBs (guarded by a settings flag): the tool moves off worker and onto
// planner — defining a company's asset scope is a planning/main/auto concern, not
// something a worker does mid-exploration. Fresh DBs already get planner via
// PlannerTools() and lack worker via WorkerTools(); this only backfills old rows.
// One-shot + flag-guarded so a user who later re-binds worker isn't overridden.
func (s *Server) seedCompanyScopeRebind() {
	const flag = "company_scope_rebind_v1" // worker→planner 기본 바인딩 전환
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	if err := s.m.pg.AddAgentToToolBinding("planner", []string{"add_company_scope"}); err != nil {
		log.Printf("[planner] add_company_scope 기본 바인딩 실패: %v", err)
		return
	}
	if err := s.m.pg.RemoveAgentFromTool("worker", "add_company_scope"); err != nil {
		log.Printf("[worker] add_company_scope 바인딩 해제 실패: %v", err)
		return
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// seedWorkerReadToolsUnbind strips the read-context tools off worker's default
// binding ONCE on existing DBs (guarded by a settings flag): a worker executes one
// intent and writes back — reading facts/companies and listing all workers' traces is
// a planning/main concern, not the executor's. Fresh DBs already lack these via
// WorkerTools(); this only backfills old rows without overriding a user who
// deliberately re-binds worker. Each RemoveAgentFromTool is per-tool +
// membership-guarded, so planner/mainagent bindings of the same tool are untouched.
//
// NOTE: search_all_worker_traces / get_worker_trace / node_detail are intentionally NOT
// unbound — worker owns them for cross-work look-back + node drill-down (see WorkerTools).
// They used to be in this list back when worker lacked them; seedWorkerReadbackRebind
// repairs DBs whose old run stripped them.
func (s *Server) seedWorkerReadToolsUnbind() {
	const flag = "worker_readtools_unbind_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	for _, k := range []string{
		"list_facts", "list_companies", "list_worker_traces",
	} {
		if err := s.m.pg.RemoveAgentFromTool("worker", k); err != nil {
			log.Printf("[worker] %s의 worker 바인딩 해제 실패: %v", k, err)
			return // 오류면 flag를 안 남기고 다음 시작 때 재시도
		}
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// seedWorkerReadbackRebind re-binds the cross-work look-back / drill-down tools onto
// worker ONCE (guarded by a settings flag): an earlier seedWorkerReadToolsUnbind wrongly
// stripped search_all_worker_traces / get_worker_trace / node_detail from worker after
// they had been added to WorkerTools(), so any DB that ran that migration lost them.
// Fresh DBs already have them via WorkerTools() and this is a harmless no-op there.
// One-shot + flag-guarded so a user who later deliberately unbinds them isn't overridden.
func (s *Server) seedWorkerReadbackRebind() {
	const flag = "worker_readback_rebind_v2" // v2: node_detail 추가
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	if err := s.m.pg.AddAgentToToolBinding("worker", []string{
		"search_all_worker_traces", "get_worker_trace", "node_detail",
	}); err != nil {
		log.Printf("[worker] 회람/상세 도구 보충 바인딩 실패: %v", err)
		return // 오류면 flag를 안 남기고 다음 시작 때 재시도
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

// seedAutoDefaultBindings adds "auto" to the task-op + platform tools' bindings
// ONCE (guarded by a settings flag), so existing DBs whose tool rows were seeded
// before Auto existed still give Auto its default toolset — without re-adding it
// after a user deliberately unbinds.
func (s *Server) seedAutoDefaultBindings() {
	const flag = "auto_default_bindings_v3" // v3: 옛 자산 도구 이름 교체, insert_assets/add_company_scope 추가
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return
	}
	keys := make([]string, 0, len(platformToolKeys)+12)
	for _, t := range s.orchestrationTools() {
		keys = append(keys, t.Name())
	}
	keys = append(keys, platformToolKeys...)
	// 자산 도구: Auto가 플랫폼을 다루며 자산을 보고/등록하고 회사 범위를 관리하는 일이 잦음.
	keys = append(keys, "insert_assets", "add_company_scope", "list_assets")
	if err := s.m.pg.AddAgentToToolBinding("auto", keys); err != nil {
		log.Printf("[auto] 기본 바인딩 실패: %v", err)
		return
	}
	_ = s.m.pg.SetSetting(flag, "true")
	// goal_met은 기본으로 planner에 바인딩(마감 문턱 적용. 시작점에서 안 바인딩된 인스턴스를 보충, 수동 .unbind한 것은
	// 이번 한 번 다시 추가됨 — 허용: 이 설정 이름이 v4 변경점이며 auto의 v3와 같은 의미).
	const goalFlag = "goal_met_planner_binding_v1"
	if v, _, _ := s.m.pg.GetSetting(goalFlag); v != "true" {
		if err := s.m.pg.AddAgentToToolBinding("planner", []string{"goal_met"}); err != nil {
			log.Printf("[toolcatalog] goal_met을 planner에 바인딩 실패: %v", err)
		} else {
			_ = s.m.pg.SetSetting(goalFlag, "true")
			log.Printf("[toolcatalog] goal_met을 planner에 기본 바인딩함(마무리 문턱)")
		}
	}
}
