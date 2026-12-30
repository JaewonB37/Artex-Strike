package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/chu0119/pojun/agent"
	"github.com/chu0119/pojun/hosttools"
)

// AI 환경 수리(issue #104 두 번째 항목): 호스트 환경 페이지의 「AI 진단 수리」 버튼 하나로 hostfix
// agent 기동. 세션은 전역 하나(task_id NULL + origin=hostenv)이며 멱등 재사용. 첫 메시지는 프런트엔드가
// 응답의 first_message로 보냄(기존 pgSendConversationMessage 경로, busy 잠금과 활동 흐름 모두 재사용).
//
// 설치 실행면은 hostd 특권 도우미에 있음. hostenv_* 도구는 hostfix에만 바인딩(toolcatalog seed)되어
// 주 대화/작업 agent는 못 얻는다 — 범위 수렴이 승인 게이트를 대신함.

const hostFixAgentKey = "hostfix"
const hostFixOrigin = "hostenv"

// hostFixFirstMessage는 점검의 누락 목록을 첫 사용자 메시지로 조립: 모델이 「무엇을 고칠지」를 추측할
// 필요가 없고 inventory 도구는 확인과 설치 방식 상세를 볼 때 남겨둔다.
func hostFixFirstMessage() string {
	var missing []map[string]any
	var manual []map[string]any
	for _, tool := range hosttools.Inventory() {
		if tool.Available || !tool.Installable {
			continue
		}
		entry := map[string]any{"id": tool.ID, "name": tool.Name, "kind": string(tool.Kind), "category": string(tool.Category)}
		if tool.Kind == hosttools.KindManual {
			manual = append(manual, entry)
		} else {
			missing = append(missing, entry)
		}
	}
	var b strings.Builder
	b.WriteString("현재 호스트 환경을 진단하고 복구하세요. 점검 결과: 누락이며 자동 설치 가능 ")
	b.WriteString(hosttoolsSummaryCount(missing))
	b.WriteString(" 개, 수동 설치 필요 ")
	b.WriteString(hosttoolsSummaryCount(manual))
	b.WriteString(" 개.\n\n복구 요구사항:\n1. 먼저 hostenv_inventory로 누락 목록과 설치 방식을 대조;\n")
	b.WriteString("2. 복구 가치에 따라 hostenv_install을 배치별로(한 배치 ≤10) 진행, 설치 후 hostenv_job으로 하나씩 확인;\n")
	b.WriteString("3. manual 유형은 설치하지 않고 수동 명령을 사용자에게 모아 전달; 실패 항목은 job 출력을 읽어 원인을 설명(네트워크 유형은 설치 머신 프록시/미러 소스를 안내);\n")
	b.WriteString("4. 전부 확인 후 「설치 완료 / 설치 실패+원인 / 수동 필요」 세 그룹으로 한국어로 보고하고 검증 명령을 첨부.\n")
	if len(missing) > 0 {
		b.WriteString("\n누락(자동 설치 가능): ")
		b.WriteString(joinToolIDs(missing))
		b.WriteString("\n")
	}
	if len(manual) > 0 {
		b.WriteString("누락(수동만): ")
		b.WriteString(joinToolIDs(manual))
		b.WriteString("\n")
	}
	return b.String()
}

func hosttoolsSummaryCount(list []map[string]any) string {
	return strconv.Itoa(len(list))
}

func joinToolIDs(list []map[string]any) string {
	ids := make([]string, 0, len(list))
	for _, m := range list {
		if id, ok := m["id"].(string); ok {
			ids = append(ids, id)
		}
	}
	return strings.Join(ids, ", ")
}

// hostFixEnsure는 GET/POST /api/hostenv/fix의 구현: 전역 hostfix 세션을 멱등 재사용.
// create=true(POST)이고 세션이 없으면 만들며 조립한 첫 메시지를 돌려줌.
func (s *Server) hostFixEnsure(w http.ResponseWriter, r *http.Request, create bool) {
	if s.m.pg == nil {
		writeErr(w, http.StatusServiceUnavailable, "데이터베이스가 준비되지 않았습니다")
		return
	}
	c, err := s.m.pg.FindOriginConversation(hostFixAgentKey, hostFixOrigin)
	if err != nil {
		writeInternalError(w, "api", err)
		return
	}
	if c == nil && create {
		if s.chatAgentRef() == nil {
			writeErr(w, http.StatusServiceUnavailable, s.chatUnavailableReason())
			return
		}
		c, err = s.m.pg.CreateOriginConversation(hostFixAgentKey, "AI 환경 복구", nil, hostFixOrigin)
		if err != nil {
			writeInternalError(w, "api", err)
			return
		}
	}
	out := map[string]any{"conversation": c}
	if c != nil {
		s.chatMu.Lock()
		out["busy"] = s.chatBusy[s.convBusyKey(c.ID)]
		s.chatMu.Unlock()
	}
	if create {
		out["first_message"] = hostFixFirstMessage()
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) hostFixGet(w http.ResponseWriter, r *http.Request)    { s.hostFixEnsure(w, r, false) }
func (s *Server) hostFixCreate(w http.ResponseWriter, r *http.Request) { s.hostFixEnsure(w, r, true) }

// hostEnvCallbacks는 호스트 환경 작업을 agent 도메인 도구에 노출(buildDomainReg 조립).
// Inventory는 hosttools를 직접 읽음(프로세스 내 점검). Install/Job은 hostd로 전달하며
// 화이트리스트/KindManual/설치됨 거부는 모두 hostd가 대비.
func (s *Server) hostEnvCallbacks() *agent.HostEnvCallbacks {
	return &agent.HostEnvCallbacks{
		Inventory: func() (any, error) { return hosttools.Inventory(), nil },
		Install:   s.hostFixInstall,
		Job: func(ctx context.Context, jobID string) (any, error) {
			body, code, err := s.hostdCall(ctx, http.MethodGet, "/jobs/"+strings.TrimSpace(jobID), nil)
			if err != nil {
				return nil, err
			}
			if code/100 != 2 {
				return nil, parseHostdError(body, code)
			}
			var out map[string]any
			if err := json.Unmarshal(body, &out); err != nil {
				return map[string]any{"raw": string(body)}, nil
			}
			return out, nil
		},
	}
}

// hostFixInstall은 설치를 배치 전달(hostenvInstallBatch와 같은 경로: 화이트리스트 Lookup →
// 순서대로 전달 → 항목별 started/skipped). hostenv_install 도구가 호출.
func (s *Server) hostFixInstall(ctx context.Context, ids []string) (any, error) {
	if len(ids) == 0 {
		return nil, errHostFixEmpty{}
	}
	proxy := s.installProxy()
	sources, err := s.hostInstallSources()
	if err != nil {
		return nil, err
	}
	type jobOK struct {
		JobID  string `json:"job_id"`
		ToolID string `json:"tool_id"`
	}
	type skip struct {
		ToolID string `json:"tool_id"`
		Reason string `json:"reason"`
	}
	started := []jobOK{}
	skipped := []skip{}
	seen := map[string]bool{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		tool, ok := hosttools.Lookup(id)
		if !ok {
			skipped = append(skipped, skip{ToolID: id, Reason: "알 수 없는 도구"})
			continue
		}
		body, code, err := s.forwardHostInstall(ctx, tool, proxy, sources)
		if err != nil {
			// 도우미 전체 사용 불가: 바로 반환하며 모델이 사용자에게 도우미 오프라인을 설명.
			return nil, err
		}
		if code/100 != 2 {
			skipped = append(skipped, skip{ToolID: id, Reason: strings.TrimSpace(string(body))})
			continue
		}
		var j struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(body, &j) != nil || j.ID == "" {
			skipped = append(skipped, skip{ToolID: id, Reason: "도우미 응답에 작업 id가 없습니다"})
			continue
		}
		started = append(started, jobOK{JobID: j.ID, ToolID: id})
	}
	return map[string]any{"started": started, "skipped": skipped}, nil
}

func parseHostdError(body []byte, code int) error {
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &e) == nil && e.Error != "" {
		return errHostFixJob{msg: e.Error}
	}
	return errHostFixJob{msg: "HTTP " + strconv.Itoa(code)}
}

type errHostFixEmpty struct{}

func (errHostFixEmpty) Error() string { return "도구 id 목록이 비어 있습니다" }

type errHostFixJob struct{ msg string }

func (e errHostFixJob) Error() string { return e.msg }
