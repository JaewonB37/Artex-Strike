package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"
)

// Task is a row in the task registry (1:1 with an exploration).
type Task struct {
	ID            int64      `json:"id"`
	Name          string     `json:"name"` // 선택 작업 이름. 비면 이름 없음
	CategoryID    *int64     `json:"category_id,omitempty"`
	CategoryName  string     `json:"category_name,omitempty"`
	Pinned        bool       `json:"pinned"`
	PinnedAt      *time.Time `json:"pinned_at,omitempty"`
	Description   string     `json:"description"`
	Goal          string     `json:"goal"`
	ExplorationID int64      `json:"exploration_id"`
	Status        string     `json:"status"`
	// TerminalReason은 마무리 사유 코드(manual_finish/auto_rounds/budget/timeout/goal_met…)이며
	// 종료 상태와 함께 한 번 쓰고 종료 상태를 벗어날 때 비운다(7차 A10). 프런트엔드는 이를 근거로
	// 「수동 중지/라운드 상한」과 진짜 타임아웃을 구분한다.
	TerminalReason string `json:"terminal_reason,omitempty"`
	// ReopenCount는 종료 상태에서 되살려 이어 실행(reopen)한 횟수다. 관측만 하며 강한 제한은 없다(7차 A11).
	ReopenCount int        `json:"reopen_count,omitempty"`
	Paused      bool       `json:"paused"`
	PeakHold      bool       `json:"peak_hold"`
	Queued        bool       `json:"queued"`
	QueuedAt      *time.Time `json:"queued_at,omitempty"`
	QueueMode     string     `json:"queue_mode,omitempty"`
	LLMProfileID  *int64     `json:"llm_profile_id,omitempty"`
	// Task-level ordered LLM chain. LLMProfileID remains the compatibility alias
	// for ActiveLLMProfileID while older API clients still send one profile id.
	LLMProfileIDs      []int64    `json:"llm_profile_ids,omitempty"`
	ActiveLLMProfileID *int64     `json:"active_llm_profile_id,omitempty"`
	LLMChainRevision   int64      `json:"-"`
	LLMFailoverState   string     `json:"llm_failover_state,omitempty"`
	LLMFailoverReason  string     `json:"llm_failover_reason,omitempty"`
	SourceTaskIDs      []int64    `json:"source_task_ids,omitempty"`
	CompanyIDs         []int64    `json:"company_ids,omitempty"`
	ParentRef          string     `json:"parent_ref,omitempty"` // 부모 작업 id(오케스트레이션 spawn 기록. 비면 최상위)
	CreatedAt          time.Time  `json:"created_at"`
	CompletedAt        *time.Time `json:"completed_at,omitempty"` // 종료 상태(done/failed/timeout)에 들어간 시각. 종료 전이면 nil
	// 작업 수준 타임아웃(docs/任务级超时与收尾设计.md 참조).
	TimeoutSeconds int        `json:"timeout_seconds"`        // 0=시간 제한 없음
	FirstRunAt     *time.Time `json:"first_run_at,omitempty"` // 처음 실제로 실행을 시작한 시각(created_at 아님). nil=아직 실행 안 함
	DeadlineAt     *time.Time `json:"deadline_at,omitempty"`  // = first_run_at + timeout_seconds. nil=무제한 또는 미실행
	// planner 하트비트 트리거 간격(초): 직전 plan 종료/작업 시작부터 이 값이 지나고 그동안 트리거가
	// 없으면 → 한 라운드 트리거. 하한=기본=300(5min)이며 낮으면 모두 300으로 올린다(CreateTask에서 정규화).
	// docs/planner-trigger-impl-plan.md 참조
	PlanHeartbeatSeconds int `json:"plan_heartbeat_seconds"`
	// CoverageEnabled는 「자산 커버리지 기능」 총 스위치(기본 true). false면: 테스트 커버리지를 계산/표시하지
	// 않고, task_scope(source=auto)를 자동 누적하지 않으며, agent에 add_task_scope/list_untested_assets를
	// 열지 않고, 상황에 coverage 블록을 주입하지 않는다(scope 필드는 유지). company 연결
	// (task_scope kind=company)은 이 스위치와 무관하며 영향받지 않는다. db/task_scope.go 참조.
	CoverageEnabled bool `json:"coverage_enabled"`
	// AuthConfig는 작업 수준 대상 로그인 자격 증명(v0.4.8). Password/TOTPSecret은 JSON 직렬화에
	// 참여하지 않으며 API는 has_password/has_totp 파생 표시만 돌려준다.
	AuthConfig *TaskAuthConfig `json:"auth_config,omitempty"`
	// 자율 진행(Autopilot): 작업 수준 스위치. AutopilotExtensions는 deadline을 자동 연장한 횟수를
	// 기록한다(작업 부활 때 0으로).
	Autopilot           bool `json:"autopilot"`
	AutopilotExtensions int  `json:"autopilot_extensions,omitempty"`
}

// TaskDeleteResult reports optional related-data cleanup performed in the same
// transaction as the task/exploration delete.
type TaskDeleteResult struct {
	AssetsDeleted     int64
	AssetsDetached    int64
	FindingsDeleted   int64
	LLMRecordsDeleted int64
}

// TaskDeletePreparation is produced inside the PostgreSQL deletion transaction
// after asset and anchor writers have been excluded. Prepare callbacks may use
// TrafficHosts to stage an external traffic deletion before PostgreSQL commits.
type TaskDeletePreparation struct {
	ExplorationID int64
	TrafficHosts  []string
}

// IsTerminal reports whether a task status is a terminal (finished) state.
// 단일 원천이며 곳곳의 done/failed 하드코딩 판정을 대체한다.
func IsTerminal(status string) bool {
	return status == "done" || status == "failed" || status == "timeout"
}

// CreateTask creates an exploration + task in one transaction and returns the task.
// timeoutSeconds is the task-level wall-clock budget (0 = 무제한); deadline_at is
// stamped later at first real run (see engine), not here.
// MinPlanHeartbeatSeconds는 planner 하트비트 간격의 하한 = 기본 = 10min.
// 낮으면(생략 0 / 음수 / 잘못 설정한 작은 값 포함) 모두 10min으로 올려 planner가 터지지 않게 한다.
const MinPlanHeartbeatSeconds = 600

// MaxTaskSourceCount bounds the amount of live inherited context one task can
// pull into every planner/main-agent prompt. Inheritance is intentionally direct
// only; keeping the fan-in bounded also prevents a single create request from
// multiplying graph and asset-context queries without limit.
const MaxTaskSourceCount = 8

// MaxTaskCompanyCount bounds the number of company asset scopes attached to a
// task. Company scopes are prompt context, and their currently attributed
// assets are snapshotted into the task at creation time.
const MaxTaskCompanyCount = 32

const taskCompanyAssetSource = "company"

var (
	ErrTaskCompanyIDsInvalid = errors.New("invalid task company ids")
	ErrTaskCompanyNotFound   = errors.New("task company not found")
)

// NormalizeTaskCompanyIDs validates IDs and removes duplicates while retaining
// the user's first-seen order.
func NormalizeTaskCompanyIDs(ids []int64) ([]int64, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	seen := make(map[int64]struct{}, min(len(ids), MaxTaskCompanyCount))
	normalized := make([]int64, 0, min(len(ids), MaxTaskCompanyCount))
	for _, id := range ids {
		if id <= 0 {
			return nil, fmt.Errorf("%w: company id must be positive", ErrTaskCompanyIDsInvalid)
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		normalized = append(normalized, id)
		if len(normalized) > MaxTaskCompanyCount {
			return nil, fmt.Errorf("%w: got more than %d unique companies", ErrTaskCompanyIDsInvalid, MaxTaskCompanyCount)
		}
	}
	return normalized, nil
}

func normalizeHeartbeat(sec int) int {
	if sec < MinPlanHeartbeatSeconds {
		return MinPlanHeartbeatSeconds
	}
	return sec
}

func (d *DB) CreateTask(description, goal string, llmProfileID *int64, timeoutSeconds, planHeartbeatSeconds int) (*Task, error) {
	var ids []int64
	if llmProfileID != nil {
		ids = []int64{*llmProfileID}
	}
	return d.CreateTaskWithOptions(description, goal, TaskCreateOptions{
		LLMProfileIDs: ids, TimeoutSeconds: timeoutSeconds, PlanHeartbeatSeconds: planHeartbeatSeconds,
	})
}

// TaskCreateOptions contains the task data that must be committed atomically
// with the task/exploration row.
type TaskCreateOptions struct {
	Name                 string // 선택 작업 이름. 비면 이름 없음
	CategoryID           *int64
	SourceTaskIDs        []int64
	CompanyIDs           []int64
	LLMProfileIDs        []int64
	TimeoutSeconds       int
	PlanHeartbeatSeconds int
	// CoverageEnabled는 「자산 커버리지 기능」 스위치. nil=기본 켬(true)이라, 이 스위치에 관심 없는 생성
	// 경로(오케스트레이션 spawn, 옛 API)는 원래 동작을 유지한다. web에서 작업을 만들 때만 명시 false로 끌 수 있다.
	CoverageEnabled *bool
	// InterceptRules는 작업 수준 자산 차단 규칙이며 생성 때 같은 트랜잭션에서 task_intercept_rules에 쓴다.
	InterceptRules []TaskInterceptRuleInput
	// AuthConfig는 작업 수준 대상 로그인 자격 증명(v0.4.8). nil=미설정.
	AuthConfig *TaskAuthConfig
}

// CreateTaskWithOptions creates an exploration, task, direct source relations,
// and the ordered task LLM chain in one transaction.
func (d *DB) CreateTaskWithOptions(description, goal string, opts TaskCreateOptions) (*Task, error) {
	if len(opts.SourceTaskIDs) > MaxTaskSourceCount {
		return nil, fmt.Errorf("too many source tasks: got %d, maximum is %d", len(opts.SourceTaskIDs), MaxTaskSourceCount)
	}
	companyIDs, err := NormalizeTaskCompanyIDs(opts.CompanyIDs)
	if err != nil {
		return nil, err
	}
	opts.CompanyIDs = companyIDs
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var expID int64
	if err := tx.QueryRow(`INSERT INTO explorations(description, goal) VALUES ($1,$2) RETURNING id`, description, goal).Scan(&expID); err != nil {
		return nil, err
	}
	// origin fact: the exploration graph's root, a KindFact node (state='origin')
	// holding the original task description. Goals/intents/findings descend from
	// it, and the seeded target asset is anchored to it as lineage (the asset graph
	// is global and shared, not isolated per task). Being a fact (not a special 'begin' kind) lets every
	// intent uniformly connect to a fact node, including the first ones.
	originPayload, _ := json.Marshal(map[string]any{
		"summary":     "작업 기점: " + description + "; 목표: " + goal,
		"description": description,
		"goal":        goal,
	})
	if _, err := tx.Exec(`
INSERT INTO exploration_nodes(exploration_id, kind, payload, priority, state, origin)
VALUES ($1, 'fact', $2, 0, 'origin', 'system')`, expID, string(originPayload)); err != nil {
		return nil, err
	}
	if opts.TimeoutSeconds < 0 {
		opts.TimeoutSeconds = 0
	}
	opts.PlanHeartbeatSeconds = normalizeHeartbeat(opts.PlanHeartbeatSeconds)
	coverageEnabled := opts.CoverageEnabled == nil || *opts.CoverageEnabled
	var categoryName string
	if opts.CategoryID != nil {
		if *opts.CategoryID <= 0 {
			return nil, fmt.Errorf("%w: category id must be positive", ErrTaskCategoryInvalid)
		}
		if err := tx.QueryRow(`SELECT name FROM task_categories WHERE id=$1`, *opts.CategoryID).Scan(&categoryName); err != nil {
			if err == sql.ErrNoRows {
				return nil, ErrTaskCategoryNotFound
			}
			return nil, err
		}
	}
	var active *int64
	if len(opts.LLMProfileIDs) > 0 {
		id := opts.LLMProfileIDs[0]
		active = &id
	}
	t := &Task{
		Name: opts.Name, CategoryID: opts.CategoryID, CategoryName: categoryName,
		Description: description, Goal: goal, ExplorationID: expID,
		LLMProfileID: active, ActiveLLMProfileID: active,
		LLMProfileIDs:  append([]int64(nil), opts.LLMProfileIDs...),
		SourceTaskIDs:  append([]int64(nil), opts.SourceTaskIDs...),
		CompanyIDs:     append([]int64(nil), opts.CompanyIDs...),
		TimeoutSeconds: opts.TimeoutSeconds, PlanHeartbeatSeconds: opts.PlanHeartbeatSeconds,
		CoverageEnabled: coverageEnabled,
	}
	var authJSON any
	if opts.AuthConfig != nil {
		if raw, err := opts.AuthConfig.DBValue(); err == nil && len(raw) > 0 {
			authJSON = string(raw)
		}
	}
	if err := tx.QueryRow(`
INSERT INTO tasks(name, category_id, description, goal, exploration_id, llm_profile_id, active_llm_profile_id, timeout_seconds, plan_heartbeat_seconds, coverage_enabled, auth_config)
VALUES ($1,$2,$3,$4,$5,$6,$6,$7,$8,$9,$10)
RETURNING id, status, paused, created_at`, opts.Name, opts.CategoryID, description, goal, expID, active, opts.TimeoutSeconds, opts.PlanHeartbeatSeconds, coverageEnabled, authJSON).Scan(&t.ID, &t.Status, &t.Paused, &t.CreatedAt); err != nil {
		return nil, err
	}
	if err := insertTaskRelations(tx, t.ID, opts.SourceTaskIDs); err != nil {
		return nil, err
	}
	if err := insertTaskCompanies(tx, t.ID, opts.CompanyIDs); err != nil {
		return nil, err
	}
	if err := insertTaskLLMProfiles(tx, t.ID, opts.LLMProfileIDs); err != nil {
		return nil, err
	}
	if err := insertTaskInterceptRules(tx, t.ID, opts.InterceptRules); err != nil {
		return nil, err
	}
	if len(opts.LLMProfileIDs) == 0 {
		t.LLMFailoverState = "default"
	} else {
		t.LLMFailoverState = "ready"
	}
	return t, tx.Commit()
}

func insertTaskCompanies(tx *sql.Tx, taskID int64, companyIDs []int64) error {
	if len(companyIDs) == 0 {
		return nil
	}
	// Company scope edits rebuild assets.company_id. Serialize the creation-time
	// snapshot with those edits so the task sees one committed attribution state.
	if err := lockCompanyScopeMutation(tx); err != nil {
		return err
	}
	var inserted int
	err := tx.QueryRow(`
WITH requested(company_id, position) AS (
    SELECT company_id, position
    FROM unnest($2::bigint[]) WITH ORDINALITY AS requested(company_id, position)
), inserted AS (
    INSERT INTO task_scope(task_id, kind, company_id, source, reason)
    SELECT $1, 'company', companies.id, 'manual', '작업 생성 시 연관 기업'
    FROM requested
    JOIN companies ON companies.id=requested.company_id
    ORDER BY requested.position
    RETURNING company_id
)
SELECT count(*) FROM inserted`, taskID, companyIDs).Scan(&inserted)
	if err != nil {
		return err
	}
	if inserted != len(companyIDs) {
		return fmt.Errorf("%w: one or more companies do not exist", ErrTaskCompanyNotFound)
	}

	// Updating task_ids fires sync_task_asset_links, which first creates generic
	// source rows. The provenance upsert must therefore run afterwards so the
	// company name and creation-time reason remain visible to operators.
	if _, err := tx.Exec(`
UPDATE assets
SET task_ids=CASE
    WHEN $1=ANY(task_ids) THEN task_ids
    ELSE array_append(task_ids, $1)
END
WHERE company_id=ANY($2::bigint[])`, taskID, companyIDs); err != nil {
		return err
	}
	if _, err := tx.Exec(`
INSERT INTO task_asset_links(task_id, asset_id, source, source_summary)
SELECT $1, asset.id, $3, '작업 생성 시 연관 기업: ' || company.name
FROM assets asset
JOIN companies company ON company.id=asset.company_id
WHERE asset.company_id=ANY($2::bigint[])
  AND $1=ANY(asset.task_ids)
ON CONFLICT (task_id, asset_id) DO UPDATE
SET source=EXCLUDED.source,
    source_summary=EXCLUDED.source_summary,
    source_node_id=NULL`, taskID, companyIDs, taskCompanyAssetSource); err != nil {
		return err
	}
	return nil
}

func insertTaskRelations(tx *sql.Tx, taskID int64, sourceIDs []int64) error {
	seen := map[int64]bool{}
	for _, sourceID := range sourceIDs {
		if sourceID <= 0 || sourceID == taskID || seen[sourceID] {
			return fmt.Errorf("invalid or duplicate source task id %d", sourceID)
		}
		seen[sourceID] = true
		res, err := tx.Exec(`INSERT INTO task_relations(task_id, source_task_id)
SELECT $1, id FROM tasks WHERE id=$2 AND deleted_at IS NULL`, taskID, sourceID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return fmt.Errorf("source task %d not found", sourceID)
		}
	}
	return nil
}

func insertTaskLLMProfiles(tx *sql.Tx, taskID int64, profileIDs []int64) error {
	seen := map[int64]bool{}
	for position, profileID := range profileIDs {
		if profileID <= 0 || seen[profileID] {
			return fmt.Errorf("invalid or duplicate LLM profile id %d", profileID)
		}
		seen[profileID] = true
		if _, err := tx.Exec(`INSERT INTO task_llm_profiles(task_id, profile_id, position) VALUES ($1,$2,$3)`, taskID, profileID, position); err != nil {
			return err
		}
	}
	return nil
}

const taskCols = `id, COALESCE(name,''), category_id,
COALESCE((SELECT category.name FROM task_categories category WHERE category.id=tasks.category_id),''),
description, goal, exploration_id, status, paused, queued, queued_at, COALESCE(queue_mode,''), llm_profile_id, active_llm_profile_id, COALESCE(parent_ref,''), pinned_at, created_at, completed_at, COALESCE(timeout_seconds,0), COALESCE(plan_heartbeat_seconds,300), COALESCE(coverage_enabled,true), first_run_at, deadline_at, COALESCE(auth_config::text,'null'), COALESCE(autopilot,false), COALESCE(autopilot_extensions,0), COALESCE(peak_hold,false), COALESCE(terminal_reason,''), COALESCE(reopen_count,0)`

func scanTask(sc interface{ Scan(...any) error }) (*Task, error) {
	var t Task
	var authRaw string
	if err := sc.Scan(&t.ID, &t.Name, &t.CategoryID, &t.CategoryName, &t.Description, &t.Goal, &t.ExplorationID, &t.Status, &t.Paused, &t.Queued, &t.QueuedAt, &t.QueueMode, &t.LLMProfileID, &t.ActiveLLMProfileID, &t.ParentRef, &t.PinnedAt, &t.CreatedAt, &t.CompletedAt, &t.TimeoutSeconds, &t.PlanHeartbeatSeconds, &t.CoverageEnabled, &t.FirstRunAt, &t.DeadlineAt, &authRaw, &t.Autopilot, &t.AutopilotExtensions, &t.PeakHold, &t.TerminalReason, &t.ReopenCount); err != nil {
		return nil, err
	}
	t.AuthConfig = ParseTaskAuth([]byte(authRaw))
	t.Pinned = t.PinnedAt != nil
	return &t, nil
}

// SetParentRef records a task's parent task id (编排 agent spawn_task 关联).
func (d *DB) SetParentRef(id int64, parentRef string) error {
	_, err := d.Exec(`UPDATE tasks SET parent_ref=NULLIF($2,'') WHERE id=$1`, id, parentRef)
	return err
}

// ListTasks returns alive tasks with pinned tasks first, then newest ids.
func (d *DB) ListTasks() ([]*Task, error) {
	// id는 BIGSERIAL이라 같은 시각에 만든 작업도 안정적이고 유일한 순서가 있다.
	rows, err := d.Query(`SELECT ` + taskCols + ` FROM tasks WHERE deleted_at IS NULL
ORDER BY (pinned_at IS NOT NULL) DESC, pinned_at DESC NULLS LAST, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if err := d.hydrateTasksContext(out); err != nil {
		return nil, err
	}
	return out, nil
}

// TaskPatch updates task list metadata without changing execution state.
type TaskPatch struct {
	Name   *string
	Pinned *bool
}

// UpdateTask applies a partial task name/pin mutation and returns the updated row.
// Re-pinning an already pinned task preserves its original position.
func (d *DB) UpdateTask(id int64, patch TaskPatch) (*Task, error) {
	task, err := scanTask(d.QueryRow(`UPDATE tasks SET
	name = CASE WHEN $2::boolean THEN $3 ELSE name END,
	pinned_at = CASE
		WHEN $4::boolean IS NULL THEN pinned_at
		WHEN $4::boolean THEN COALESCE(pinned_at, now())
		ELSE NULL
	END
WHERE id=$1 AND deleted_at IS NULL
RETURNING `+taskCols, id, patch.Name != nil, patch.Name, patch.Pinned))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return task, nil
}

// GetTask returns one alive task (nil if not found/deleted).
func (d *DB) GetTask(id int64) (*Task, error) {
	t, err := scanTask(d.QueryRow(`SELECT `+taskCols+` FROM tasks WHERE id=$1 AND deleted_at IS NULL`, id))
	if err != nil {
		if err.Error() == "sql: no rows in result set" {
			return nil, nil
		}
		return nil, err
	}
	if err := d.hydrateTaskContext(t); err != nil {
		return nil, err
	}
	return t, nil
}

// SetPaused persists a task's paused flag. Pausing stamps paused_at and
// unpausing folds the paused duration into deadline_at (same budget semantics as
// the manager admission path).
func (d *DB) SetPaused(id int64, paused bool) error {
	_, err := d.Exec(`UPDATE tasks SET
		paused=$1,
		paused_total_seconds=CASE
			WHEN NOT $1 AND paused_at IS NOT NULL
			THEN paused_total_seconds + GREATEST(0, EXTRACT(EPOCH FROM (now() - paused_at)))::bigint
			ELSE paused_total_seconds
		END,
		paused_at=CASE WHEN $1 THEN COALESCE(paused_at, now()) ELSE NULL END,
		deadline_at=CASE
			WHEN NOT $1 AND paused_at IS NOT NULL AND deadline_at IS NOT NULL
			THEN deadline_at + (now() - paused_at)
			ELSE deadline_at
		END
		WHERE id=$2`, paused, id)
	return err
}

// SetPeakHold sets the system-level peak-valley hold. When hold=true, the task
// is paused (peak_hold_at recorded for deadline extension). When hold=false,
// the hold is released; if paused=false the task resumes on its next planner tick.
func (d *DB) SetPeakHold(id int64, hold bool) error {
	_, err := d.Exec(`UPDATE tasks SET
		peak_hold=$1,
		peak_hold_at=CASE WHEN $1 THEN COALESCE(peak_hold_at, now()) ELSE NULL END,
		deadline_at=CASE
			WHEN NOT $1 AND peak_hold_at IS NOT NULL AND deadline_at IS NOT NULL
			THEN deadline_at + (now() - peak_hold_at)
			ELSE deadline_at
		END
		WHERE id=$2`, hold, id)
	return err
}

// EnqueueTaskAtTail is a private alias.
// Enqueue places a task at the tail of the persistent admission queue. Repeating
// the operation while it is already queued keeps its original FIFO position.
func (d *DB) Enqueue(id int64, mode string) error {
	if mode != "bootstrap" && mode != "resume" {
		return fmt.Errorf("invalid queue mode %q", mode)
	}
	_, err := d.Exec(`UPDATE tasks
SET queued=true,
    queued_at=CASE WHEN queued THEN COALESCE(queued_at, now()) ELSE now() END,
    queue_mode=CASE
        WHEN queue_mode='bootstrap' OR $2='bootstrap' THEN 'bootstrap'
        ELSE 'resume'
    END
WHERE id=$1`, id, mode)
	return err
}

// Dequeue removes the concurrency hold. clearMode is false when a user pauses a
// queued task, preserving whether its next admission must bootstrap or resume.
func (d *DB) Dequeue(id int64, clearMode bool) error {
	_, err := d.Exec(`UPDATE tasks
SET queued=false,
    queued_at=NULL,
    queue_mode=CASE WHEN $2 THEN '' ELSE queue_mode END
WHERE id=$1`, id, clearMode)
	return err
}

// SetQueued is the compatibility helper used by older callers and tests. New
// scheduling code should use Enqueue/Dequeue so FIFO metadata is explicit.
func (d *DB) SetQueued(id int64, queued bool) error {
	if queued {
		return d.Enqueue(id, "bootstrap")
	}
	return d.Dequeue(id, true)
}

// SetStatus updates a task's lifecycle status. Entering a terminal state
// (done/failed/timeout) stamps completed_at once (COALESCE keeps the first stamp
// stable); moving back to a non-terminal state clears it, so a re-run has no stale
// finish time.
func (d *DB) SetStatus(id int64, status string) error {
	_, err := d.Exec(`
UPDATE tasks
   SET status = $1,
       completed_at = CASE WHEN $1 IN ('done','failed','timeout') THEN COALESCE(completed_at, now()) ELSE NULL END,
       terminal_reason = CASE WHEN $1 IN ('done','failed','timeout') THEN terminal_reason ELSE '' END
 WHERE id = $2`, status, id)
	return err
}

// validTerminalReasons는 terminal_reason에 쓸 수 있는 사유 코드 집합이다. 모르는 사유는 바로 오류로 해
// 임의 텍스트가 이 열에 들어가지 않게 한다. 빈 문자열=옛 호출 호환(열을 비워 두고 프런트엔드가 옛 문구로 대체).
var validTerminalReasons = map[string]bool{
	"timeout": true, "goal_met": true, "auto_rounds": true, "auto_idle": true,
	"auto_coverage": true, "budget": true, "manual_finish": true,
}

// SetTerminalStatusGuardedWithReason은 종료 상태를 쓰면서 마무리 사유 코드를 기록한다(7차 A10):
// 미완 마무리(수동 중지/라운드 상한/예산 소진)를 더 이상 일괄 「타임아웃」으로 표시하지 않는다. 나머지
// 의미는 SetTerminalStatusGuarded와 같다: 종료 상태가 아닐 때만 쓰며 첫 종료 상태 작성자가 이긴다.
func (d *DB) SetTerminalStatusGuardedWithReason(id int64, status, reason string) (won bool, err error) {
	if reason != "" && !validTerminalReasons[reason] {
		return false, fmt.Errorf("알 수 없는 마무리 원인 코드: %s", reason)
	}
	res, err := d.Exec(`
UPDATE tasks
   SET status = $1,
       terminal_reason = $3,
       completed_at = COALESCE(completed_at, now())
 WHERE id = $2 AND status NOT IN ('done','failed','timeout')`, status, id, reason)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// SetTerminalStatusGuarded sets a terminal status only when the task is NOT already
// terminal, so a completed↔timeout race resolves to the first writer (won=true).
// Returns won=false (no error) when another terminal status already stuck — the
// caller then leaves it alone. Non-terminal transitions / re-run still use SetStatus.
func (d *DB) SetTerminalStatusGuarded(id int64, status string) (won bool, err error) {
	return d.SetTerminalStatusGuardedWithReason(id, status, "")
}

// IncrementReopenCount는 「종료 상태에서 되살려 이어 실행」(reopen, 7차 A11) 1회를 기록한다.
func (d *DB) IncrementReopenCount(id int64) error {
	_, err := d.Exec(`UPDATE tasks SET reopen_count = reopen_count + 1 WHERE id = $1`, id)
	return err
}

// StampFirstRun records a task's first-real-run moment and computes its absolute
// deadline (= now + timeoutSeconds). Idempotent: only stamps when first_run_at is
// still NULL, so restarts / re-entries keep the original clock. timeoutSeconds<=0
// leaves deadline_at NULL (不限时). Returns the resulting deadline (nil = 不限/未变).
func (d *DB) StampFirstRun(id int64, timeoutSeconds int) (*time.Time, error) {
	var deadline *time.Time
	err := d.QueryRow(`
UPDATE tasks
   SET first_run_at = COALESCE(first_run_at, now()),
       deadline_at  = CASE
           WHEN first_run_at IS NOT NULL THEN deadline_at            -- 이미 확정됨: 변경 없음
           WHEN $2 > 0 THEN now() + make_interval(secs => $2)
           ELSE NULL END
 WHERE id = $1
 RETURNING deadline_at`, id, timeoutSeconds).Scan(&deadline)
	return deadline, err
}

// RestartTimeoutTask flips ONE timeout task back to a runnable state (issue #110:
// 超时任务此前不可逆，只能新开任务关联旧任务).
//
// The WHERE status='timeout' guard is the idempotency gate: concurrent double
// clicks resolve to a single winner, and every later caller sees no rows affected
// (won=false) instead of re-applying side effects.
//
// Reset fields (design contract): status→running, paused/paused_at cleared,
// queued/queued_at/queue_mode cleared, peak_hold/peak_hold_at cleared,
// first_run_at/deadline_at/completed_at nulled, autopilot_extensions zeroed.
// restartNote (non-empty) is appended to description so the UI and the planner
// context both record that this is a continuation of the same task, not a new one.
//
// Preserved by design: exploration_id and the whole exploration graph —
// findings/facts/assets/evidence are untouched. Residual 'running' intents are
// reset separately via ExplorationStore.ResetRunningIntents (same as the startup
// path); they cannot be folded in here because they live in another table.
func (d *DB) RestartTimeoutTask(id int64, restartNote string) (bool, error) {
	res, err := d.Exec(`UPDATE tasks SET
	status='running',
	completed_at=NULL,
	paused=false,
	paused_at=NULL,
	queued=false,
	queued_at=NULL,
	queue_mode='',
	peak_hold=false,
	peak_hold_at=NULL,
	first_run_at=NULL,
	deadline_at=NULL,
	autopilot_extensions=0,
	description=CASE WHEN $2='' THEN description ELSE description || $2 END
WHERE id=$1 AND deleted_at IS NULL AND status='timeout'`, id, restartNote)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// DeleteTask preserves the historical behavior: remove the task and its
// exploration subgraph while retaining global assets and findings(작업을 지워도 취약점은
// 남기는 것이 설계 의미다: 취약점은 전역 장부이며, 작업 삭제 후 「미귀속」 그룹으로 계속 보인다.
// TestFindingGroupsAndUnassignedPaging이 이 동작을 고정한다 — 고아는 결함이 아니라 장부 형태다).
func (d *DB) DeleteTask(id int64) error {
	_, err := d.DeleteTaskCascade(id, false, false)
	return err
}

// DeleteTaskCascade hard-deletes a task and its exploration subgraph
// (nodes/edges/activity via ON DELETE CASCADE). Optional standalone findings and
// assets owned only by this task are deleted in the same transaction; shared
// assets are retained and only have this task id detached. deleteLLMRecords is
// optional to preserve callers of the original two-option API.
func (d *DB) DeleteTaskCascade(id int64, deleteAssets, deleteFindings bool, deleteLLMRecords ...bool) (TaskDeleteResult, error) {
	deleteRecords := len(deleteLLMRecords) > 0 && deleteLLMRecords[0]
	return d.DeleteTaskCascadePrepared(id, deleteAssets, deleteFindings, deleteRecords, nil)
}

// DeleteTaskCascadePrepared coordinates external cleanup with the PostgreSQL
// cascade. When prepare is non-nil, host ownership is resolved and prepare is
// invoked inside this transaction while asset and anchor writers are excluded.
//
// prepare receives the transaction so it can enqueue durable cleanup jobs
// atomically with the task row. It must not perform slow external work (traffic
// index deletes, large file removal) inside the transaction — even though the
// locks make it safe, holding them for minutes blocks every asset writer. Any
// returned error or later database error rolls PostgreSQL back; the caller
// remains responsible for rolling back external work its callback staged.
func (d *DB) DeleteTaskCascadePrepared(
	id int64,
	deleteAssets, deleteFindings, deleteLLMRecords bool,
	prepare func(*sql.Tx, TaskDeletePreparation) error,
) (TaskDeleteResult, error) {
	var result TaskDeleteResult
	tx, err := d.Begin()
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	var expID int64
	if err := tx.QueryRow(`SELECT exploration_id FROM tasks WHERE id=$1 FOR UPDATE`, id).Scan(&expID); err != nil {
		if err == sql.ErrNoRows {
			return result, nil // already gone
		}
		return result, err
	}

	// SHARE ROW EXCLUSIVE conflicts with every INSERT/UPDATE/DELETE on these
	// tables and with another coordinated deletion. Taking both in one fixed order
	// prevents phantoms (a distinct asset row for the same host) as well as new
	// ownership/anchor references until the deletion transaction commits.
	if deleteAssets || prepare != nil {
		if _, err := tx.Exec(`LOCK TABLE assets, exploration_anchors IN SHARE ROW EXCLUSIVE MODE`); err != nil {
			return result, err
		}
	}
	if prepare != nil {
		hosts, err := hostsForTaskDeletion(tx, id, expID)
		if err != nil {
			return result, err
		}
		if err := prepare(tx, TaskDeletePreparation{
			ExplorationID: expID,
			TrafficHosts:  hosts,
		}); err != nil {
			return result, err
		}
	}
	if deleteAssets {
		// Ownership is the union of explicit task_ids and this exploration's anchors.
		// An asset is deletable only when no other live task references it through
		// either mechanism. This covers legacy anchor-only seeds without destroying
		// evidence anchored by another task.
		res, err := tx.Exec(`
WITH candidate_assets AS (
  SELECT id FROM assets WHERE $1 = ANY(task_ids)
  UNION
  SELECT ea.asset_id
  FROM exploration_anchors ea
  JOIN exploration_nodes n ON n.id=ea.node_id
  WHERE n.exploration_id=$2
),
deletable AS (
  SELECT a.id
  FROM assets a
  JOIN candidate_assets c ON c.id=a.id
  WHERE NOT EXISTS (
    SELECT 1 FROM tasks t
    WHERE t.id<>$1 AND t.deleted_at IS NULL AND t.id=ANY(a.task_ids)
  ) AND NOT EXISTS (
    SELECT 1
    FROM exploration_anchors ea
    JOIN exploration_nodes n ON n.id=ea.node_id
    JOIN tasks t ON t.exploration_id=n.exploration_id
    WHERE ea.asset_id=a.id AND t.id<>$1 AND t.deleted_at IS NULL
  )
)
DELETE FROM assets a USING deletable d WHERE a.id=d.id`, id, expID)
		if err != nil {
			return result, err
		}
		result.AssetsDeleted, _ = res.RowsAffected()

		res, err = tx.Exec(`UPDATE assets SET task_ids = array_remove(task_ids, $1) WHERE $1 = ANY(task_ids)`, id)
		if err != nil {
			return result, err
		}
		result.AssetsDetached, _ = res.RowsAffected()
	}
	if deleteFindings {
		res, err := tx.Exec(`DELETE FROM findings WHERE task_id = $1`, id)
		if err != nil {
			return result, err
		}
		result.FindingsDeleted, _ = res.RowsAffected()
	}
	if deleteLLMRecords {
		res, err := tx.Exec(`DELETE FROM llm_records WHERE COALESCE(task_id,'')=$1`, strconv.FormatInt(id, 10))
		if err != nil {
			return result, err
		}
		result.LLMRecordsDeleted, _ = res.RowsAffected()
	}
	// llm_usage (the token metering ledger) is intentionally NOT deleted with the
	// task — it is kept as historical accounting even after the task is gone.
	// autopilot_events 用 TEXT task_id 且无外键，任务删除时显式清理。
	if _, err := tx.Exec(`DELETE FROM autopilot_events WHERE task_id=$1`, strconv.FormatInt(id, 10)); err != nil {
		return result, err
	}
	// 감사 F2: 이 테이블들은 task_id에 외래 키가 없어 물리 삭제 때 명시적으로 정리하지 않으면 고아가 남는다 —
	//   intercept_pending 승인 항목은 승인 페이지 배지가 영원히 사라지지 않게 하고,
	//   credentials/credential_access_log는 민감 자격 증명(비밀번호/개인키 암호문)이 인가 창을 넘겨 남게 한다.
	if _, err := tx.Exec(`DELETE FROM intercept_pending WHERE task_id=$1`, strconv.FormatInt(id, 10)); err != nil {
		return result, err
	}
	if _, err := tx.Exec(`DELETE FROM task_progress WHERE task_id=$1`, strconv.FormatInt(id, 10)); err != nil {
		return result, err
	}
	if _, err := tx.Exec(`DELETE FROM credential_access_log WHERE task_id=$1`, id); err != nil {
		return result, err
	}
	if _, err := tx.Exec(`DELETE FROM credentials WHERE task_id=$1`, id); err != nil {
		return result, err
	}
	// Payload Lab 빌드 이력(외래 키 없음). 네이티브 C2의 listener는 작업 외래 키가 없어 역시 명시 정리하며,
	// payload/session/task는 listener의 ON DELETE CASCADE가 가져간다. 이벤트는 listener 기준으로 지워
	// 고아를 피한다.
	if _, err := tx.Exec(`DELETE FROM payload_builds WHERE task_id=$1`, id); err != nil {
		return result, err
	}
	if _, err := tx.Exec(`DELETE FROM c2_events WHERE listener_id IN (SELECT id FROM c2_listeners WHERE task_id=$1)`, id); err != nil {
		return result, err
	}
	if _, err := tx.Exec(`DELETE FROM c2_listeners WHERE task_id=$1`, id); err != nil {
		return result, err
	}
	if _, err := tx.Exec(`DELETE FROM tasks WHERE id=$1`, id); err != nil {
		return result, err
	}
	if _, err := tx.Exec(`DELETE FROM explorations WHERE id=$1`, expID); err != nil {
		return result, err
	}
	return result, tx.Commit()
}
