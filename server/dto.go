package server

import (
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/JaewonB37/Artex-Strike/db"
	"github.com/JaewonB37/Artex-Strike/traffic"
)

// DTO/serialization layer: each handler emits EXACTLY the frontend's spec shapes
// (artex-strike/web/src/lib/types.ts). These reshape db package structs so the
// internal DB model never leaks over the API. The db structs and the frontend are
// the canonical contracts; this file maps one onto the other.

func i64s(v int64) string { return strconv.FormatInt(v, 10) }

func rfc3339(t time.Time) string { return t.Format(time.RFC3339) }

// rawString stringifies a json.RawMessage, returning "" for empty/nil so omitempty
// fields drop out.
func rawString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	return string(raw)
}

// ---- Task (frontend "Task") ---- created_at as RFC3339, plus a derived status.
type TaskDTO struct {
	ID            string `json:"id"`
	ExplorationID int64  `json:"exploration_id"`
	Name          string `json:"name"` // 선택 작업 이름. 빈 값=이름 없음
	CategoryID    *int64 `json:"category_id,omitempty"`
	CategoryName  string `json:"category_name,omitempty"`
	Pinned        bool   `json:"pinned"`
	PinnedAt      string `json:"pinned_at,omitempty"`
	Description   string `json:"description"`
	Goal          string `json:"goal"`
	Status        string `json:"status"` // created | running | paused | done | failed
	// TerminalReason은 마무리 원인 코드: timeout 상태를 「사람 중지/라운드 상한/예산 소진/마감 도달」로
	// 구분하며, 빈 값=과거 데이터는 옛 문구로 대체(7차 A10).
	TerminalReason string `json:"terminal_reason,omitempty"`
	// ReopenCount는 종료 상태에서 복구해 이어 달린(reopen) 횟수(관측용, 7차 A11).
	ReopenCount int    `json:"reopen_count"`
	CreatedAt   string `json:"created_at"`
	CreatedUnix   int64  `json:"created_unix"`       // created_at as unix seconds (for run-duration calc)
	CompletedAt   string `json:"completed_at"`       // RFC3339 finish time (done/failed); "" if unfinished
	CompletedUnix int64  `json:"completed_unix"`     // completed_at as unix seconds (0 if unfinished)
	LastActivity  int64  `json:"last_activity_unix"` // unix seconds of the last activity (0 if none)
	Paused        bool   `json:"paused"`
	// CreatedOnly 「생성만 함」: paused + 실제 실행한 적 없음(first_run 빈 값) + 여전히 created.
	// FirstRunUnix는 처음 실제 실행한 시각, 0 = 실행한 적 없음.
	CreatedOnly        bool               `json:"created_only"`
	FirstRunUnix       int64              `json:"first_run_unix"`
	Autopilot          bool               `json:"autopilot"` // 자율 추진 스위치(목록의 「자율」 배지/상세 스위치 표시)
	Queued             bool               `json:"queued"`
	Tokens             TokenTotalDTO      `json:"tokens"` // whole-task token consumption
	GoalsTotal         int                `json:"goals_total"`
	GoalsMet           int                `json:"goals_met"`
	InFlight           int                `json:"in_flight"`                // 실행 중 Worker 수(state=running인 의도)
	OpenIntents        int                `json:"open_intents"`             // 대기 중 의도 수(state=open)
	Findings           FindingSeverityDTO `json:"findings"`                 // 이 작업에 등록된 취약점 수(findings 테이블, 심각도 등급별)
	LLMProfileID       *int64             `json:"llm_profile_id,omitempty"` // LLM profile used for this task; nil = default
	LLMProfileIDs      []int64            `json:"llm_profile_ids"`
	ActiveLLMProfileID *int64             `json:"active_llm_profile_id,omitempty"`
	LLMFailoverState   string             `json:"llm_failover_state"`
	LLMFailoverReason  string             `json:"llm_failover_reason,omitempty"`
	SourceTaskIDs      []string           `json:"source_task_ids"`
	ArchiveBlockedBy   string             `json:"archive_blocked_by_task_id,omitempty"`
	CompanyIDs         []int64            `json:"company_ids"`
	CoverageEnabled    bool               `json:"coverage_enabled"` // 자산 커버리지 기능 스위치(생성 때 결정)
}

// FindingSeverityDTO는 작업 목록의 심각도 등급별 취약점 수(심각/높음/중간/낮음).
type FindingSeverityDTO struct {
	Critical int `json:"critical"`
	High     int `json:"high"`
	Medium   int `json:"medium"`
	Low      int `json:"low"`
}

func applyTaskArchiveBlocker(dto *TaskDTO, blockers map[int64]int64) {
	if dto == nil || len(blockers) == 0 {
		return
	}
	taskID, err := strconv.ParseInt(dto.ID, 10, 64)
	if err != nil {
		return
	}
	if dependentID := blockers[taskID]; dependentID > 0 {
		dto.ArchiveBlockedBy = strconv.FormatInt(dependentID, 10)
	}
}

// TokenTotalDTO is a whole-task (all agents) token aggregate.
type TokenTotalDTO struct {
	InputTokens      int `json:"input_tokens"`
	OutputTokens     int `json:"output_tokens"`
	CacheReadTokens  int `json:"cache_read_tokens"`
	CacheWriteTokens int `json:"cache_write_tokens"`
}

func tokenTotalDTO(u db.TokenUsage) TokenTotalDTO {
	return TokenTotalDTO{
		InputTokens:      u.InputTokens,
		OutputTokens:     u.OutputTokens,
		CacheReadTokens:  u.CacheReadTokens,
		CacheWriteTokens: u.CacheWriteTokens,
	}
}

func taskDTO(t *Task, status string) TaskDTO {
	lifecycle := t.lifecycleSnapshot()
	// 「생성만 함」 = 일시 중지 상태로 저장되고 실제 실행한 적 없음(paused=true + status=created +
	// first_run 빈 값). 실행했다가 중지하면 status는 이미 created가 아니고, 종료 상태 부활은 first_run을
	// 지운 뒤 status가 running이라 둘 다 오판하지 않음(내부판 v0.12.53과 같은 기준).
	createdOnly := lifecycle.Paused && lifecycle.FirstRunAt == 0 && status == "created"
	llmState := t.llmStateSnapshot()
	sourceIDs := make([]string, 0, len(lifecycle.SourceTaskIDs))
	for _, id := range lifecycle.SourceTaskIDs {
		sourceIDs = append(sourceIDs, i64s(id))
	}
	profileIDs := append(make([]int64, 0, len(llmState.ProfileIDs)), llmState.ProfileIDs...)
	return TaskDTO{
		ID:            t.ID,
		ExplorationID: t.ExpID,
		Name:          lifecycle.Name,
		CategoryID:    lifecycle.CategoryID,
		CategoryName:  lifecycle.CategoryName,
		Pinned:        lifecycle.PinnedAt > 0,
		PinnedAt:      completedRFC(lifecycle.PinnedAt),
		Description:   t.Description,
		Goal:          t.Goal,
		Status:        status,
		TerminalReason: lifecycle.TerminalReason,
		ReopenCount:    lifecycle.ReopenCount,
		CreatedAt:     rfc3339(time.Unix(t.CreatedAt, 0)),
		CreatedUnix:   t.CreatedAt,
		CompletedAt:   completedRFC(lifecycle.CompletedAt),
		CompletedUnix: lifecycle.CompletedAt,
		Paused:        lifecycle.Paused,
		// CreatedOnly는 「생성만 함」 표시: 일시 중지 상태로 저장되고 실제 실행한 적 없음. 프런트엔드는 이에 따라
		// 「일시 중지」가 아닌 「생성만 함」 표시(둘 다 DB에서는 paused=true).
		CreatedOnly:        createdOnly,
		Autopilot:          t.AutopilotEnabled(),
		FirstRunUnix:       lifecycle.FirstRunAt,
		Queued:             lifecycle.Queued,
		LLMProfileID:       llmState.ProfileID,
		LLMProfileIDs:      profileIDs,
		ActiveLLMProfileID: llmState.ActiveID,
		LLMFailoverState:   llmState.FailoverState,
		LLMFailoverReason:  llmState.FailoverReason,
		SourceTaskIDs:      sourceIDs,
		CompanyIDs:         lifecycle.CompanyIDs,
		CoverageEnabled:    t.CoverageEnabled,
	}
}

// completedRFC renders a unix completion time as RFC3339, or "" when unset (0).
func completedRFC(unix int64) string {
	if unix == 0 {
		return ""
	}
	return rfc3339(time.Unix(unix, 0))
}

// ---- TrafficExchange (frontend "TrafficExchange") ---- ts as RFC3339.
type TrafficExchangeDTO struct {
	ID          string `json:"id"`
	TS          string `json:"ts"`
	Host        string `json:"host"`
	Method      string `json:"method"`
	URL         string `json:"url"`
	Status      int    `json:"status"`
	ContentType string `json:"content_type"`
	RespLen     int    `json:"resp_len"`
}

func trafficDTOs(ex []traffic.ExchangeMeta) []TrafficExchangeDTO {
	out := make([]TrafficExchangeDTO, 0, len(ex))
	for _, e := range ex {
		out = append(out, TrafficExchangeDTO{
			ID:          e.ID,
			TS:          rfc3339(time.Unix(e.TS, 0)),
			Host:        e.Host,
			Method:      e.Method,
			URL:         e.URL,
			Status:      e.Status,
			ContentType: e.ContentType,
			RespLen:     e.RespLen,
		})
	}
	return out
}

// ---- TaskNode (frontend "TaskNode") — frontier, intents, exploration graph nodes ----

type TaskNodeDTO struct {
	ID           string `json:"id"`
	Type         string `json:"type"` // db Node.Kind
	Payload      string `json:"payload,omitempty"`
	Priority     int    `json:"priority"`
	State        string `json:"state"`
	Origin       string `json:"origin"`
	TS           string `json:"ts"`
	SourceTaskID string `json:"source_task_id,omitempty"`
	Inherited    bool   `json:"inherited,omitempty"`
	DeleteReason string `json:"delete_reason,omitempty"` // 의도 가짜 삭제(state='deleted')의 삭제 사유
	// BlockedReason은 의도가 **왜 멈췄는지** 설명(exhausted/blocked/stopped 모두 있을 수 있음):
	// 단계 수 상한, 실행 타임아웃, 작업 수준 타임아웃 마무리, 계획자의 중단, 실행 오류...
	// 예전에는 이 원인이 전혀 저장되지 않아 화면에 빈 상태만 보였다 — 사용자는 「하위 작업이 줄줄이
	// 비정상 중단」만 보고 왜 중단됐는지 몰랐다.
	BlockedReason string `json:"blocked_reason,omitempty"`
}

func taskNodeDTO(n *db.Node) TaskNodeDTO {
	d := TaskNodeDTO{
		ID:            i64s(n.ID),
		Type:          n.Kind,
		Payload:       rawString(n.Payload),
		DeleteReason:  n.DeleteReason,
		BlockedReason: n.BlockedReason,
		Priority:      n.Priority,
		State:         n.State,
		Origin:        n.Origin,
		TS:            rfc3339(n.CreatedAt),
	}
	if n.SourceTaskID > 0 {
		d.SourceTaskID = i64s(n.SourceTaskID)
	}
	d.Inherited = n.Inherited
	return d
}

// GoalDTO is a goal node with its payload unpacked into text/vulnclass — the shape
// the 总览「目标管理」UI works with (vs TaskNodeDTO which carries raw payload JSON).
type GoalDTO struct {
	ID        string `json:"id"`
	Text      string `json:"text"`
	VulnClass string `json:"vulnclass,omitempty"`
	State     string `json:"state"`
	Origin    string `json:"origin,omitempty"`
	TS        string `json:"ts"`
	// Unverified는 이 목표가 「전체 완료(goal_met)」 때 덩달아 선언됐으며 prove_goal의 항목별 증거 체인을
	// 거치지 않았음을 뜻한다. 보고서와 화면은 이에 따라 「증명됨」과 「주장됨」을 구분.
	Unverified       bool   `json:"unverified,omitempty"`
	UnverifiedReason string `json:"unverified_reason,omitempty"`
}

func goalDTO(n *db.Node) GoalDTO {
	var p struct {
		Text             string `json:"text"`
		VulnClass        string `json:"vulnclass"`
		Unverified       bool   `json:"unverified"`
		UnverifiedReason string `json:"unverified_reason"`
	}
	_ = json.Unmarshal(n.Payload, &p)
	return GoalDTO{
		ID:               i64s(n.ID),
		Text:             p.Text,
		VulnClass:        p.VulnClass,
		Unverified:       p.Unverified,
		UnverifiedReason: p.UnverifiedReason,
		State:            n.State,
		Origin:           n.Origin,
		TS:               rfc3339(n.CreatedAt),
	}
}

func goalDTOs(in []*db.Node) []GoalDTO {
	out := make([]GoalDTO, 0, len(in))
	for _, n := range in {
		out = append(out, goalDTO(n))
	}
	return out
}

// ConstraintDTO is one operation constraint (allow/deny) for the 总览「约束管理」UI.
type ConstraintDTO struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"` // allow | deny
	Text   string `json:"text"`
	Origin string `json:"origin,omitempty"`
	TS     string `json:"ts,omitempty"`
}

func taskNodeDTOs(in []*db.Node) []TaskNodeDTO {
	out := make([]TaskNodeDTO, 0, len(in))
	for _, n := range in {
		out = append(out, taskNodeDTO(n))
	}
	return out
}

// ---- Edge (frontend "Edge") — exploration edges and asset edges ----

type EdgeDTO struct {
	Src string `json:"src"`
	Dst string `json:"dst"`
	Rel string `json:"rel"`
}

func edgeDTO(e db.Edge) EdgeDTO {
	return EdgeDTO{Src: i64s(e.From), Dst: i64s(e.To), Rel: e.Rel}
}

func edgeDTOs(in []db.Edge) []EdgeDTO {
	out := make([]EdgeDTO, 0, len(in))
	for _, e := range in {
		out = append(out, edgeDTO(e))
	}
	return out
}

// ---- Coverage asset references ----

type CoverageAssetRefDTO struct {
	ID           int64  `json:"id"`
	Kind         string `json:"kind"`
	State        string `json:"state"`
	Summary      string `json:"summary"`
	SourceTaskID string `json:"source_task_id,omitempty"`
	Inherited    bool   `json:"inherited,omitempty"`
}

func coverageAssetRefDTO(ref db.AssetRef) CoverageAssetRefDTO {
	out := CoverageAssetRefDTO{
		ID: ref.ID, Kind: ref.Kind, State: ref.State, Summary: ref.Summary, Inherited: ref.Inherited,
	}
	if ref.SourceTaskID > 0 {
		out.SourceTaskID = i64s(ref.SourceTaskID)
	}
	return out
}

// ---- Finding (frontend "Finding") ----

type FindingDTO struct {
	TrafficCount          int                        `json:"traffic_count"`
	EvidenceVersion       int64                      `json:"evidence_version"`
	ReportEvidenceVersion int64                      `json:"report_evidence_version"`
	ReportStale           bool                       `json:"report_stale"`
	TrafficBindings       []db.FindingTrafficBinding `json:"traffic_bindings,omitempty"`

	ID        string `json:"id"`
	FindingID string `json:"finding_id,omitempty"` // standalone findings-table id — the handle for status updates
	VulnClass string `json:"vulnclass"`
	Name      string `json:"name,omitempty"` // 취약점 이름. 빈 값이면 프런트엔드가 vulnclass를 대신 표시
	Severity  string `json:"severity"`       // critical | high | medium | low
	Status    string `json:"status"`         // pending | in_progress | confirmed | resolved | fixed | false_positive | ignored | duplicate | risk_accepted
	Summary   string `json:"summary"`
	Evidence  string `json:"evidence"`
	Report    string `json:"report,omitempty"` // 상세 보고서(Markdown). 상세 API만 반환, 목록은 빈 값

	IntentID        string            `json:"intent_id,omitempty"`
	ParamID         string            `json:"param_id,omitempty"`
	TaskID          string            `json:"task_id,omitempty"`
	TaskDescription string            `json:"task_description,omitempty"`
	SourceTaskID    string            `json:"source_task_id,omitempty"`
	Inherited       bool              `json:"inherited,omitempty"`
	Assets          []FindingAssetDTO `json:"assets,omitempty"`
	TS              string            `json:"ts"`
}

// FindingAssetDTO is one asset a finding is anchored to, pre-labelled for display.
type FindingAssetDTO struct {
	ID    string `json:"id"`
	Type  string `json:"type"`
	Label string `json:"label"`
}

// assetLabel renders an asset's most identifying field for compact display.
func assetLabel(a *db.Asset) string {
	switch {
	case a.URL != "":
		if a.Method != "" {
			return a.Method + " " + a.URL
		}
		return a.URL
	case a.Domain != "":
		if a.Port != nil && *a.Port > 0 {
			return fmt.Sprintf("%s:%d", a.Domain, *a.Port)
		}
		return a.Domain
	case a.IP != "":
		if a.Port != nil && *a.Port > 0 {
			return fmt.Sprintf("%s:%d", a.IP, *a.Port)
		}
		return a.IP
	case a.AppName != "":
		return a.AppName
	case a.BundleID != "":
		return a.BundleID
	case a.ServiceName != "":
		return a.ServiceName
	case a.RootDomain != "":
		return a.RootDomain
	default:
		return "#" + i64s(a.ID)
	}
}

// findingPayload mirrors the JSON written by the worker's report_finding tool
// (agent/tools.go addFinding): {vulnclass, severity, summary, evidence:{by,poc}}.
type findingPayload struct {
	VulnClass string          `json:"vulnclass"`
	Name      string          `json:"name"`
	Severity  string          `json:"severity"`
	Summary   string          `json:"summary"`
	Evidence  json.RawMessage `json:"evidence"`
}

func findingDTO(n *db.Node) FindingDTO {
	var p findingPayload
	_ = json.Unmarshal(n.Payload, &p)
	d := FindingDTO{
		ID:        i64s(n.ID),
		VulnClass: p.VulnClass,
		Name:      p.Name,
		Severity:  p.Severity,
		Status:    db.FindingPending,
		Summary:   p.Summary,
		Evidence:  rawString(p.Evidence),
		TS:        rfc3339(n.CreatedAt),
	}
	if n.SourceTaskID > 0 {
		d.SourceTaskID = i64s(n.SourceTaskID)
	}
	d.Inherited = n.Inherited
	return d
}

// findingDTOsForTask converts a task's finding nodes to DTOs, stamping each with
// the owning task's id/description so the global 发现 page can group across tasks.
// meta maps node id → the standalone findings row (id + status + asset ids), so the
// per-task view shows the same triage state and anchored assets as the global page;
// nodes with no row keep the 'pending' default and no finding_id (not editable).
// assets pre-resolves the anchored asset rows for label rendering.
func findingDTOsForTask(t *Task, in []*db.Node, meta map[int64]db.FindingMeta, assets map[int64]*db.Asset) []FindingDTO {
	return findingDTOsForOwner(t.ID, t.Description, in, meta, assets)
}

func findingDTOsForOwner(taskID, description string, in []*db.Node, meta map[int64]db.FindingMeta, assets map[int64]*db.Asset) []FindingDTO {
	out := make([]FindingDTO, 0, len(in))
	for _, n := range in {
		d := findingDTO(n)
		d.TaskID = taskID
		d.TaskDescription = description
		if m, ok := meta[n.ID]; ok {
			d.FindingID = i64s(m.ID)
			d.Status = m.Status
			d.TrafficCount = m.TrafficCount
			d.Assets = findingAssetDTOs(m.AssetIDs, assets)
		}
		out = append(out, d)
	}
	return out
}

// findingAssetDTOs maps anchored asset ids to display DTOs, skipping ids whose
// asset row is missing (e.g. deleted).
func findingAssetDTOs(ids []int64, assets map[int64]*db.Asset) []FindingAssetDTO {
	var out []FindingAssetDTO
	for _, aid := range ids {
		if a := assets[aid]; a != nil {
			out = append(out, FindingAssetDTO{ID: i64s(a.ID), Type: a.Type, Label: assetLabel(a)})
		}
	}
	return out
}

// findingFromDB converts a standalone DBFinding row to a FindingDTO. task_id and
// task_description are empty when the originating task has been deleted (NULL).
func findingFromDB(f *db.DBFinding, assets map[int64]*db.Asset) FindingDTO {
	status := f.Status
	if status == "" {
		status = db.FindingPending
	}
	d := FindingDTO{
		ID:           i64s(f.ID),
		FindingID:    i64s(f.ID),
		TrafficCount: f.TrafficCount, EvidenceVersion: f.EvidenceVersion, ReportEvidenceVersion: f.ReportEvidenceVersion,
		ReportStale: f.Report != "" && f.EvidenceVersion != f.ReportEvidenceVersion, TrafficBindings: f.TrafficBindings,
		VulnClass: f.VulnClass,
		Name:      f.Name,
		Severity:  f.Severity,
		Status:    status,
		Summary:   f.Summary,
		Evidence:  f.Evidence,
		Report:    f.Report,
		TS:        rfc3339(f.CreatedAt),
	}
	d.Assets = findingAssetDTOs(f.AssetIDs, assets)
	if f.TaskID != nil {
		d.TaskID = i64s(*f.TaskID)
		d.TaskDescription = f.TaskDescription
	}
	if f.NodeID != nil {
		d.IntentID = "" // node_id is the finding node, not the intent; keep IntentID empty
	}
	return d
}

// ---- Activity (frontend "Activity") ----

type ActivityDTO struct {
	Seq          int64           `json:"seq"`                 // db Activity.ID
	IntentID     string          `json:"intent_id,omitempty"` // db NodeID
	Worker       string          `json:"worker"`
	TS           string          `json:"ts"` // db CreatedAt
	Kind         string          `json:"kind"`
	Tool         string          `json:"tool,omitempty"`
	ToolUseID    string          `json:"tool_use_id,omitempty"`
	IsError      bool            `json:"is_error"`
	Summary      string          `json:"summary"`
	Detail       string          `json:"detail,omitempty"`
	Metadata     json.RawMessage `json:"metadata,omitempty"`
	SourceTaskID string          `json:"source_task_id,omitempty"`
	Inherited    bool            `json:"inherited,omitempty"`
	MainSeg      *int            `json:"main_seg,omitempty"` // main-agent conversation segment (nil for non-mainagent rows)
	// token usage (set only on kind='result'); used for per-session token totals.
	InputTokens      *int `json:"input_tokens,omitempty"`
	OutputTokens     *int `json:"output_tokens,omitempty"`
	CacheReadTokens  *int `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens *int `json:"cache_write_tokens,omitempty"`
}

func activityDTO(a db.Activity) ActivityDTO {
	intent := ""
	if a.NodeID != nil {
		intent = i64s(*a.NodeID)
	}
	d := ActivityDTO{
		Seq:              a.ID,
		IntentID:         intent,
		Worker:           a.Worker,
		TS:               rfc3339(a.CreatedAt),
		Kind:             a.Kind,
		Tool:             a.Tool,
		ToolUseID:        a.ToolUseID,
		IsError:          a.IsError,
		Summary:          a.Summary,
		Detail:           a.Detail, // list endpoint leaves this empty (lazy)
		Metadata:         a.Metadata,
		InputTokens:      a.InputTokens,
		OutputTokens:     a.OutputTokens,
		CacheReadTokens:  a.CacheReadTokens,
		CacheWriteTokens: a.CacheWriteTokens,
		MainSeg:          a.MainSeg,
	}
	if a.SourceTaskID > 0 {
		d.SourceTaskID = i64s(a.SourceTaskID)
	}
	d.Inherited = a.Inherited
	return d
}

func activityDTOs(in []db.Activity) []ActivityDTO {
	out := make([]ActivityDTO, 0, len(in))
	for _, a := range in {
		out = append(out, activityDTO(a))
	}
	return out
}

// ---- Agent (frontend "Agent") — string id ----

type AgentDTO struct {
	ID               string `json:"id"`
	Key              string `json:"key"`
	Name             string `json:"name"`
	Description      string `json:"description"`
	Role             string `json:"role"`
	Builtin          bool   `json:"builtin"`
	Enabled          bool   `json:"enabled"`
	MaxTurns         int    `json:"max_turns"`
	RunSecs          int    `json:"run_seconds"`
	WebSearch        bool   `json:"web_search"`
	InteractiveShell bool   `json:"interactive_shell"`
	LLMProfileID     *int64 `json:"llm_profile_id"` // 바인딩한 LLM 설정. null=작업/전역 따름
	// P3 발동 후 처리 전략(사용자 정의 agent에만 의미).
	TriggerRunMode     string `json:"trigger_run_mode"`
	TriggerMergeMode   string `json:"trigger_merge_mode"`
	TriggerMaxParallel int    `json:"trigger_max_parallel"`
	// binding counts (populated only by the list endpoint) — shown on agent cards.
	McpCount   int `json:"mcp_count"`
	SkillCount int `json:"skill_count"`
	ToolCount  int `json:"tool_count"`
}

func agentDTO(a *db.Agent) AgentDTO {
	return AgentDTO{
		ID:                 i64s(a.ID),
		Key:                a.Key,
		Name:               a.Name,
		Description:        a.Description,
		Role:               a.Role,
		Builtin:            a.Builtin,
		Enabled:            a.Enabled,
		MaxTurns:           a.MaxTurns,
		RunSecs:            a.RunSecs,
		WebSearch:          a.WebSearch,
		InteractiveShell:   a.InteractiveShell,
		LLMProfileID:       a.LLMProfileID,
		TriggerRunMode:     a.TriggerRunMode,
		TriggerMergeMode:   a.TriggerMergeMode,
		TriggerMaxParallel: a.TriggerMaxParallel,
	}
}

func agentDTOs(in []*db.Agent) []AgentDTO {
	out := make([]AgentDTO, 0, len(in))
	for _, a := range in {
		out = append(out, agentDTO(a))
	}
	return out
}

// ---- LLMProfile (frontend "LLMProfile") — string id ----

type LLMProfileDTO struct {
	ID              string  `json:"id"`
	Name            string  `json:"name"`
	Format          string  `json:"format"`
	BaseURL         string  `json:"base_url,omitempty"`
	Proxy           string  `json:"proxy,omitempty"`
	Model           string  `json:"model"`
	APIKeyHint      string  `json:"api_key_hint,omitempty"`
	RatePerSecond   float64 `json:"rate_per_second"`
	RatePerMinute   float64 `json:"rate_per_minute"`
	ContextWindowK  int     `json:"context_window_k"`
	ThinkingType    string  `json:"thinking_type"`
	ReasoningEffort string  `json:"reasoning_effort"`
	IsDefault       bool    `json:"is_default"`
	// 순환(장애 전환) 인자: priority가 클수록 먼저 선택(활성 설정은 항상 체인 선두).
	// pool_exclude=true면 장애 전환 대상이 아니지만 agent/작업에 명시 바인딩은 가능.
	Priority    int  `json:"priority"`
	PoolExclude bool `json:"pool_exclude"`
	// 송수신 모드: true=스트리밍(SSE) | false=비스트리밍. omitempty가 없음 — false가 응답에 나타나야 하며,
	// 아니면 프런트엔드가 「비스트리밍」을 못 읽어 스위치가 기본 스트리밍으로 되돌아간다.
	Streaming bool `json:"streaming"`
	// 응답 1회 출력 상한(0=안 보냄, 서버 기본값이 결정)과 어떤 요청 필드 이름을 쓰는지
	// (''=max_tokens | 'max_completion_tokens', openai 형식에서만 의미).
	MaxTokens      int    `json:"max_tokens"`
	MaxTokensField string `json:"max_tokens_field"`
	// 사용자 정의 세션 헤더 이름: 비어 있지 않으면 요청마다 이 HTTP 헤더를 보내며 값=현재 세션/의도의
	// session id. ''=안 보냄. session-id 헤더로 프롬프트 캐시/스티키 라우팅을 하는 게이트웨이용.
	SessionHeaderKey string `json:"session_header_key"`
	// LLM 요청의 User-Agent: 비어 있지 않으면 모든 모델 요청의 UA를 교체. ''=SDK/Go 기본 유지.
	// 일부 게이트웨이/WAF가 Go-http-client 기본 UA를 바로 차단하는 상황용.
	UserAgent string `json:"user_agent"`
	// 요청 이력의 thinking 블록 제거(anthropic 형식에서만 적용). 서드파티 호환 엔드포인트
	// (DeepSeek/Zen 등)는 thinking 되보내기를 요구하지 않아, 켜면 입력 token 40% 이상을 바로 절약.
	StripHistoryThinking bool `json:"strip_history_thinking"`
	// 이 설정의 재시도 덮어쓰기(연결 수립/빈 응답/동일 provider 안전 창). 각 attempts:
	// 0=전역 전략 상속 | -1=그 계층 재시도 끔 | >0=횟수. interval_ms: 0=기본 지수 백오프 |
	// >0=이 고정 밀리초 간격. 전부 0 = 전역을 완전히 따름, 즉 기존 동작.
	Retry db.RetryOverride `json:"retry"`
	// 업체 프리셋 출처(llmpresets.ID). '' = 수동 설정 또는 옛 데이터. 프런트엔드는 편집 때 업체 표시에 사용.
	// 순수 추가 필드이며 옛 클라이언트는 무시.
	PresetID string `json:"preset_id"`
	// 독립 프롬프트(v0.4.121): 순수 텍스트. 이 설정이 Agent에 명시 바인딩됐거나 prompt_apply_inherited를 켠 뒤
	// 작업 체인/전역 선택에서 골라진 때에만 주입. '' = 미설정.
	Prompt               string `json:"prompt"`
	PromptMode           string `json:"prompt_mode"`
	PromptApplyInherited bool   `json:"prompt_apply_inherited"`
	// 역참조: 어느 Agent가 이 설정의 사고 강도를 덮어썼는지(읽기 전용, effort 덮어쓰기 표에서).
	EffortOverrides []db.AgentEffortRef `json:"effort_overrides,omitempty"`
	// 시각 능력: vision_mode는 사용자 3상태(''=자동/on/off), vision은 해석한 실제 능력,
	// vision_source는 결론 출처 설명(profile/probe/preset/name/default).
	VisionMode   string `json:"vision_mode"`
	Vision       bool   `json:"vision"`
	VisionSource string `json:"vision_source"`
	// 역참조: 어느 Agent가 (Agent × 이 설정)으로 이 설정의 기본 프롬프트를 덮어썼거나 껐는지
	// (읽기 전용, agent_profile_prompts에서).
	PromptOverrides []db.AgentPromptRef `json:"prompt_overrides,omitempty"`
}

func llmProfileDTO(p *db.LLMProfile) LLMProfileDTO {
	out := LLMProfileDTO{
		ID:                   i64s(p.ID),
		Name:                 p.Name,
		Format:               p.Format,
		BaseURL:              p.BaseURL,
		Proxy:                p.Proxy,
		Model:                p.Model,
		APIKeyHint:           p.APIKeyHint,
		RatePerSecond:        p.RatePerSecond,
		RatePerMinute:        p.RatePerMinute,
		ContextWindowK:       p.ContextWindowK,
		ThinkingType:         p.ThinkingType,
		ReasoningEffort:      p.ReasoningEffort,
		IsDefault:            p.IsDefault,
		Priority:             p.Priority,
		PoolExclude:          p.PoolExclude,
		Streaming:            p.Streaming,
		MaxTokens:            p.MaxTokens,
		MaxTokensField:       p.MaxTokensField,
		SessionHeaderKey:     p.SessionHeaderKey,
		UserAgent:            p.UserAgent,
		StripHistoryThinking: p.StripHistoryThinking,
		Retry:                p.Retry,
		PresetID:             p.PresetID,
		Prompt:               p.Prompt,
		PromptMode:           p.PromptMode,
		PromptApplyInherited: p.PromptApplyInherited,
		EffortOverrides:      p.EffortOverrides,
		VisionMode:           p.VisionMode,
		PromptOverrides:      p.PromptOverrides,
	}
	out.Vision, out.VisionSource = profileVisionSource(p)
	return out
}

func llmProfileDTOs(in []*db.LLMProfile) []LLMProfileDTO {
	out := make([]LLMProfileDTO, 0, len(in))
	for _, p := range in {
		out = append(out, llmProfileDTO(p))
	}
	return out
}

// idStrings formats a slice of int64 ids as strings (for visibility agent ids).
func idStrings(in []int64) []string {
	out := make([]string, 0, len(in))
	for _, v := range in {
		out = append(out, i64s(v))
	}
	return out
}
