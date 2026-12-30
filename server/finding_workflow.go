package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/chu0119/pojun/agent"
	"github.com/chu0119/pojun/db"
	"github.com/chu0119/pojun/traffic"
)

func (s *Server) seedFindingWorkflowTools() {
	const hostSearchDescriptionFlag = "finding_workflow_tools_v3_host_search_description"
	if value, _, _ := s.m.pg.GetSetting(hostSearchDescriptionFlag); value != "true" {
		// Only replace the original built-in text. A user-edited description is
		// authoritative and must survive upgrades.
		legacy := "기록 프록시가 이미 수집한 대상 트래픽을 조회합니다(반드시 host 지정, URL 부분 문자열이나 본문 키워드로 추가 필터 가능). body_contains는 이미 수집한 요청/응답 헤더와 본문에서 전문 검색을 하며, 임의의 부분 문자열과 CJK를 지원합니다(최소 3자). 응답 속 비밀번호, 키, 오류, 내부망 주소 등을 찾는 데 쓸 수 있습니다. 매우 가벼운 색인(id/method/url/status/resp_len)만 반환하며 응답 내용은 포함하지 않습니다. 기본 3건, 페이지당 최대 10건; 결과가 많으면 page로 넘기세요(page=0부터); 어떤 항목의 요청/응답 원문은 traffic_get(id)로 보세요. 접근한 자원을 다시 보거나 엔드포인트를 찾을 때 먼저 쓰면 같은 URL을 반복 curl하는 것을 피할 수 있습니다."
		if _, err := s.m.pg.Exec(`UPDATE tools SET description=$1,updated_at=now() WHERE key='traffic_search' AND system AND description=$2`, traffic.TrafficSearchDescription, legacy); err != nil {
			// Log and leave the flag unset so the next startup retries; do not
			// return, or a transient error here would also skip the reporter
			// migration below — the two are independent.
			log.Printf("[evidence] upgrade traffic_search description: %v", err)
		} else {
			_ = s.m.pg.SetSetting(hostSearchDescriptionFlag, "true")
		}
	}
	const flag = "finding_workflow_tools_v2_reporter"
	if value, _, _ := s.m.pg.GetSetting(flag); value == "true" {
		return
	}
	for _, key := range []string{"report_finding", "add_hint", "add_task_hint"} {
		row, err := s.m.pg.GetTool(key)
		if err != nil {
			log.Printf("[evidence] load %s: %v", key, err)
			return
		}
		if row == nil || !row.System {
			continue
		}
		var schema map[string]any
		if err := json.Unmarshal(row.Schema, &schema); err != nil {
			log.Printf("[evidence] invalid schema for %s: %v", key, err)
			return
		}
		if schema == nil {
			log.Printf("[evidence] missing object schema for %s", key)
			return
		}
		props := objectProperty(schema, "properties")
		if key == "report_finding" {
			if _, exists := props["evidence_hint_id"]; !exists {
				props["evidence_hint_id"] = map[string]any{"type": "integer", "description": "선택: 이 작업에서 이 취약점에 해당하는 hint ID; 그 힌트가 저장한 traffic_refs를 읽어 함께 바인딩, 힌트가 없으면 생략"}
			}
		} else {
			if _, exists := props["traffic_refs"]; !exists {
				props["traffic_refs"] = agent.HintTrafficSchema()
			}
			hints := objectProperty(props, "hints")
			if _, exists := hints["type"]; !exists {
				hints["type"] = "array"
			}
			items := objectProperty(hints, "items")
			if _, ok := items["type"]; !ok {
				items["type"] = "object"
			}
			itemProps := objectProperty(items, "properties")
			for name, value := range map[string]any{"text": strParam("힌트 내용"), "asset_ids": map[string]any{"type": "array", "items": map[string]any{"type": "integer"}}, "traffic_refs": agent.HintTrafficSchema()} {
				if _, exists := itemProps[name]; !exists {
					itemProps[name] = value
				}
			}
		}
		raw, _ := json.Marshal(schema)
		result, err := s.m.pg.Exec(`UPDATE tools SET schema=$2::jsonb,updated_at=now() WHERE key=$1 AND system AND schema=$3::jsonb`, key, string(raw), string(row.Schema))
		if err != nil {
			log.Printf("[evidence] upgrade %s: %v", key, err)
			return
		}
		if n, _ := result.RowsAffected(); n != 1 {
			return
		} // preserve concurrent user edits
	}
	// Upgrade only the original default binding. Customized lists and enabled
	// flags survive; the one-time flag also preserves future user unbinding.
	readers := `["worker","reporter"]`
	for _, key := range []string{"traffic_search", "traffic_get", "traffic_blob"} {
		if _, err := s.m.pg.Exec(`UPDATE tools SET agents=$2::jsonb WHERE key=$1 AND system AND (agents='["worker"]'::jsonb OR (agents @> '["worker","planner","mainagent","auto","pentest"]'::jsonb AND jsonb_array_length(agents)=5))`, key, readers); err != nil {
			return
		}
	}
	if _, err := s.m.pg.Exec(`UPDATE tools SET agents=$1::jsonb WHERE key='get_finding_traffic' AND system AND agents @> '["auto","reporter"]'::jsonb AND jsonb_array_length(agents)=2`, `["auto","reporter","worker","planner","mainagent","pentest"]`); err != nil {
		return
	}
	// Replace the previous code default only; preserve customized binding lists.
	if _, err := s.m.pg.Exec(`UPDATE tools SET agents='["reporter"]'::jsonb WHERE key='bind_finding_traffic' AND system AND agents @> '["worker","planner","mainagent","auto","pentest"]'::jsonb AND jsonb_array_length(agents)=5`); err != nil {
		return
	}
	if err := s.m.pg.AddAgentToToolBinding("reporter", []string{"bind_finding_traffic"}); err != nil {
		return
	}
	_ = s.m.pg.SetSetting(flag, "true")
}

func objectProperty(parent map[string]any, key string) map[string]any {
	value, ok := parent[key].(map[string]any)
	if !ok {
		value = map[string]any{}
		parent[key] = value
	}
	return value
}

func (s *Server) agentFindingTrafficAccess(ctx context.Context, id int64, write bool) error {
	if id <= 0 {
		return errors.New("finding_id는 독립 취약점 기록 ID여야 합니다; 탐색 노드 ID가 아닙니다")
	}
	f, err := s.m.pg.GetFinding(id)
	if err != nil {
		return err
	}
	if f == nil {
		return fmt.Errorf("%w: finding_id=%d. 증거 도구는 독립 취약점 기록 ID를 쓰니 list_task_findings / get_task_node_detail의 finding_id 필드에서 읽으세요; id / finding_node_id를 넘기지 마세요", db.ErrFindingNotFound, id)
	}
	if ri := agent.RunInfoFrom(ctx); ri.TaskID > 0 {
		task := s.m.ResolveTask(strconv.FormatInt(ri.TaskID, 10))
		if task == nil {
			return errors.New("작업이 없습니다")
		}
		_, inherited, allowed := findingProvenanceInTask(task, f.TaskID)
		if !allowed {
			return errors.New("현재 작업에서 이 취약점을 읽을 수 없습니다")
		}
		if write && inherited {
			return errors.New("상속된 취약점의 트래픽 증거는 읽기 전용입니다. 출처 작업에서 수정하세요")
		}
	}
	return nil
}

func (s *Server) toolBindFindingTraffic() actool.CoreTool {
	return wrTool("bind_finding_traffic", "이미 등록된 취약점에 검증된 실제 HTTP 트래픽을 보충 바인딩합니다. finding_id는 독립 취약점 기록 ID를 쓰고; 탐색 노드 ID를 넘기지 마세요. 바인딩은 최선을 다하는 방식입니다: 유효한 참조는 정상적으로 연결되고, ID가 없거나 본문을 읽을 수 없는 참조는 반환의 skipped_traffic_refs에 나열되며 나머지 바인딩과 기존 바인딩에 영향을 주지 않습니다; 중복 참조는 기존 설명을 덮지 않습니다. 보충 바인딩은 기존 보고서를 업데이트 대기로 표시합니다; 보강을 위해 다시 탐지하거나 취약점을 중복 생성하지 마세요.",
		objSchema(map[string]any{"finding_id": strParam("독립 취약점 기록 ID, list_task_findings / get_task_node_detail의 finding_id 필드에서 읽으세요"), "traffic_refs": agent.HintTrafficSchema()}, "finding_id", "traffic_refs"),
		func(ctx context.Context, raw json.RawMessage) (actool.Result, error) {
			if !s.m.pg.GetBool(settingAgentTrafficBinding, false) {
				return actool.Errorf("Agent 자동 트래픽 바인딩이 꺼져 있습니다; 시스템 설정에서 켜거나 페이지에서 수동으로 바인딩하세요."), nil
			}
			var args struct {
				FindingID json.RawMessage `json:"finding_id"`
				Refs      []db.TrafficRef `json:"traffic_refs"`
			}
			if err := json.Unmarshal(raw, &args); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			id := parseProfileID(args.FindingID)
			if err := s.agentFindingTrafficAccess(ctx, id, true); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			if len(args.Refs) == 0 {
				return actool.Errorf("보충 바인딩에는 검증된 traffic_refs가 최소 하나 필요합니다; 트래픽이 없으면 이 도구를 호출할 필요가 없습니다"), nil
			}
			list, err := s.evidenceStore().Bind(ctx, id, args.Refs)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			out := trafficSummary(list)
			if len(out.SkippedRefs) > 0 {
				ids := make([]string, 0, len(out.SkippedRefs))
				for _, r := range out.SkippedRefs {
					ids = append(ids, r.TrafficID)
				}
				return jsonResult(map[string]any{
					"finding_id": out.FindingID, "version": out.Version, "report_version": out.ReportVersion,
					"bindings": out.Bindings, "skipped_traffic_refs": out.SkippedRefs,
					"note": "다음 참조가 적용되지 않았습니다(ID가 없거나 본문을 읽을 수 없음): " + strings.Join(ids, ", ") + ". 나머지 참조는 바인딩되었습니다; traffic_get으로 실제 ID를 확인한 뒤 다시 시도하세요.",
				})
			}
			return jsonResult(out)
		})
}
