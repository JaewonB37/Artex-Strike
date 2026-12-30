// POJUN domain model — types used across the UI.
// Derived from the functional spec (section 7: 핵심 데이터 형태).

export type TaskStatus = "created" | "queued" | "running" | "paused" | "done" | "failed" | "timeout";
export type EngineMode = "exploring" | "paused" | "stalled" | "idle";

export interface Task {
  id: string;
  name?: string; // 선택적 작업 이름. 비어 있음/생략=이름 없음이며 표시할 때 설명으로 대신한다
  category_id?: number;
  category_name?: string;
  pinned?: boolean;
  pinned_at?: string | null;
  description: string;
  goal: string;
  status: TaskStatus;
  created_at: string;
  created_unix?: number; // created_at as unix seconds (run-duration calc)
  completed_at?: string; // RFC3339 finish time (done/failed); "" if unfinished
  completed_unix?: number; // completed_at as unix seconds (0/undef if unfinished)
  last_activity_unix?: number; // unix seconds of the last activity (0/undef if none)
  paused?: boolean;
  autopilot?: boolean;
  // created_only=true는 '생성만 됨'을 뜻한다. 일시 중지 상태로 DB에 저장됐지만 실행된 적 없음(v0.4.136 다시 실행 의미).
  created_only?: boolean;
  // terminal_reason은 마무리 원인 코드다(manual_finish/auto_rounds/budget/timeout…, 배치 7 A10).
  // timeout 상태는 이것으로 '수동 중지/턴 수 상한/예산 소진/마감 도달'을 구분한다. 비어 있음=과거 데이터.
  terminal_reason?: string;
  // reopen_count는 종료 상태에서 복구해 이어서 실행한 횟수(관측 전용, 배치 7 A11).
  reopen_count?: number;
  queued?: boolean;
  active?: boolean;
  in_flight?: number;
  open_intents?: number; // 대기열에 있는 인텐트 수(state=open)
  findings?: { critical: number; high: number; medium: number; low: number }; // 등록된 취약점 수(심각도별)
  last_activity?: string;
  stalled?: boolean;
  goals_total?: number;
  goals_met?: number;
  engine_mode?: EngineMode;
  tokens?: TokenTotal; // whole-task token consumption
  llm_profile_id?: number; // LLM profile used; absent = default profile
  llm_profile_ids?: number[]; // ordered task-level failover chain
  active_llm_profile_id?: number; // profile used by the next LLM call
  llm_failover_state?: "default" | "ready" | "chain_exhausted" | string;
  llm_failover_reason?: string;
  source_task_ids?: string[]; // directly related tasks inherited as read-only context
  archive_blocked_by_task_id?: string; // live direct dependent that must be archived first
  company_ids?: number[]; // associated company scopes; current company assets join the task at creation
  coverage_enabled?: boolean; // 자산 커버리지 기능 스위치(생성 시 결정, 기본 켜짐). false=커버리지를 계산/표시하지 않음
  // 작업 단위 로그인 자격 증명(마스킹된 뷰. 설정하지 않으면 생략)
  auth_config?: TaskAuthConfigView;
}

// ---- 작업 출구 기록(issue #39, 읽기 전용 스냅샷) ----
export type TaskEgressKind =
  | "recording_proxy"
  | "proxy_pool"
  | "global_proxy"
  | "direct"
  | "strict_block";

export interface TaskEgressEndpoint {
  scheme?: string;
  host?: string;
  port?: string;
  address?: string; // 마스킹된 표시 문자열: scheme://host[:port]
  has_auth: boolean;
  parse_ok: boolean;
}

export interface TaskEgressRoute extends TaskEgressEndpoint {
  kind: TaskEgressKind;
}

export interface TaskEgressRole extends TaskEgressRoute {
  role: string; // worker / planner / mainagent
}

export interface TaskEgressUpstream extends TaskEgressEndpoint {
  kind: TaskEgressKind;
  note?: string;
}

export interface TaskEgressCapture {
  enabled: boolean; // settings.traffic_capture(생성 시점)
  injected: boolean; // Agent에 기록 프록시 주소가 실제로 주입됐는지
  effective: boolean; // 기록 프록시가 수신 중인지(running)
  ca_present: boolean;
  note?: string; // capture 경계 설명(passthrough는 기록하지 않음 등)
}

export interface TaskEgressPool {
  configured: boolean;
  available: number;
  strategy?: string;
}

export interface TaskEgressObserved {
  known: boolean; // 생성 시점에는 항상 false
  reason?: string;
}

export interface TaskEgressUASurface {
  id: string;
  scope: string; // native / shell / platform / external
  class: "platform_fixed" | "runtime_default" | "tool_own" | string;
  value?: string;
  note?: string;
  override?: string[];
}

export interface TaskEgressUA {
  task_level_override: string; // none
  observation: string; // declaration_only
  note: string;
  surfaces: TaskEgressUASurface[];
}

export interface TaskEgressPlatformSurface {
  id: string;
  scope: string; // platform / external
  egress: string; // live_proxy_addr: 호출할 때마다 실시간 해석
  override?: string[];
  note?: string;
}

export interface TaskEgressPlatform {
  surfaces: TaskEgressPlatformSurface[];
  note: string;
}

export interface TaskEgressSnapshot {
  schema_version: number;
  source: string;
  captured_at: string;
  build_version?: string;
  capture: TaskEgressCapture;
  strict_egress: boolean;
  pool: TaskEgressPool;
  upstream?: TaskEgressUpstream; // 캡처가 켜졌을 때만: MITM 업스트림 정책(선언이며 실제 IP가 아님)
  egress: TaskEgressRoute; // worker의 실제 출구
  roles: TaskEgressRole[];
  roles_uniform: boolean;
  observed: TaskEgressObserved;
  platform_surfaces?: TaskEgressPlatform; // 우회 실행 표면: 호출할 때마다 출구를 실시간 해석
  ua: TaskEgressUA;
}

export interface TaskEgressResponse {
  task_id: string;
  built: boolean;
  reason?: string;
  compatible?: boolean; // false = 이쪽에서 이해할 수 없는 스냅샷 형식(풀지 않음)
  schema_version?: number;
  snapshot?: TaskEgressSnapshot;
}

// ---- SRC/크라우드 테스트 program profile(v0.4.112, 작업 단위) ----
export interface ProgramProfile {
  platform?: string; // hackerone/bugcrowd/intigriti/yeswehack/other
  handle?: string;
  scope?: string[];
  excluded?: string[];
  scanners_allowed?: string[];
  allow_race?: boolean;
  dry_run?: boolean;
  rps?: number; // 0/생략 = 속도 제한 없음
  allowed_hosts?: string[]; // 네이티브 HTTP allowlist. 비어 있음=제한 없음
  denied_hosts?: string[]; // deny 우선
  window_start?: string; // HH:MM
  window_end?: string;
  timezone?: string; // IANA
  max_concurrent?: number; // 0=제한 없음
}

export interface TaskProgramProfileResponse {
  task_id: string;
  profile: ProgramProfile | null;
}

export interface TaskCategory {
  id: number;
  name: string;
  task_count: number;
  created_at: string;
  updated_at: string;
}

export interface TaskTemplate {
  id: number;
  name: string;
  description: string;
  goal: string;
  category_id?: number | null; // 프리셋 분류. null/생략=없음
  intercept_rules?: AssetInterceptRuleInput[]; // 프리셋의 작업 단위 차단/허용 규칙
  created_at: string;
  updated_at: string;
}

export interface DeleteTaskOptions {
  delete_assets: boolean;
  delete_traffic: boolean;
  delete_files: boolean;
  delete_findings: boolean;
  delete_llm_records: boolean;
}

export interface DeleteTaskResult {
  deleted: string;
  assets_deleted: number;
  assets_detached: number;
  traffic_deleted: number;
  files_deleted: boolean;
  findings_deleted: number;
  llm_records_deleted: number;
  /** 트래픽/LLM/파일 정리는 백그라운드 큐로 넘어갔으며 해당 개수는 0으로 유지된다. */
  cleanup_queued?: boolean;
  cleanup_warning?: string;
}

/** 작업 삭제 후의 백그라운드 정리 작업. */
export interface CleanupJob {
  id: number;
  task_id?: number;
  kind: "traffic" | "llm" | "files" | string;
  state: "pending" | "running" | "done" | "failed";
  attempts: number;
  total: number;
  done: number;
  last_error?: string;
  created_at: string;
  updated_at: string;
}

export type TaskArchiveState =
  | "archive_queued"
  | "archiving"
  | "archive_failed"
  | "ready"
  | "restore_queued"
  | "restoring"
  | "restore_failed"
  | "delete_queued"
  | "deleting"
  | "delete_failed";

export interface TaskArchiveTokenStats {
  calls?: number;
  input_tokens?: number;
  output_tokens?: number;
  cache_read_tokens?: number;
  cache_write_tokens?: number;
}

export interface TaskArchive {
  id: number;
  task_id: number;
  state: TaskArchiveState;
  phase: string;
  progress: number;
  error?: string;
  warnings?: string[];
  format_version: number;
  sha256?: string;
  original_size: number;
  compressed_size: number;
  task_name: string;
  task_description: string;
  task_goal: string;
  original_status: TaskStatus;
  category_id?: number;
  category_name?: string;
  source_task_ids: number[];
  remaining_timeout_seconds: number;
  data_counts: Record<string, number>;
  aggregate_stats: {
    tokens?: TaskArchiveTokenStats;
    skills?: Record<string, number>;
    tools?: Record<string, number>;
    findings?: Record<string, number>;
  };
  archived_at?: string;
  requested_at: string;
  created_at: string;
  updated_at: string;
}

export interface TaskArchivePage {
  items: TaskArchive[];
  total: number;
  page: number;
  size: number;
}

export interface ArchiveBatchItem {
  id: string;
  archive_id?: number;
  ok: boolean;
  queued: boolean;
  error?: string;
}

// ---- Asset graph (global, shared across tasks) ----
export type AssetType =
  | "company"
  | "domain"
  | "ip"
  | "port"
  | "service"
  | "site"
  | "endpoint"
  | "parameter"
  | "tech"
  | "credential"
  | "data";

export type NodeState = "observed" | "confirmed" | "tombstoned";

export interface AssetNode {
  id: string;
  type: AssetType;
  name: string;
  key: string; // nkey
  value?: string;
  company_id?: string; // 소속 회사 자산 id. 비어 있음=소속 없음
  state: NodeState;
  confidence: number; // 0..1
  attrs?: Record<string, unknown>;
  first_seen: string;
  last_seen: string;
}

export type AssetRel =
  | "owns"
  | "resolves"
  | "exposes"
  | "runs"
  | "serves"
  | "has_endpoint"
  | "has_param"
  | "fingerprinted"
  | "authenticates_as"
  | "reachable"
  | "has_subdomain";

export interface Edge {
  src: string;
  dst: string;
  rel: AssetRel | ExploreRel;
}

// Task asset view — server-side enriched, paginated.
export interface TaskAssetRef {
  id: string;
  name?: string;
  key: string;
  attrs?: Record<string, unknown>;
}

export interface TaskAssetItem extends AssetNode {
  techs?: TaskAssetRef[];
  auth?: TaskAssetRef[];
  params?: TaskAssetRef[];
}

export interface TaskAssetView {
  counts: Record<string, number>;
  total: number;
  items: TaskAssetItem[];
}

// ---- New unified asset model (new backend) ----
export type NewAssetType = "root_domain" | "ip" | "subdomain" | "app" | "service" | "endpoint";

export interface Asset {
  id: number;
  type: NewAssetType;
  company_id?: number;
  task_ids: number[];
  domain?: string;
  root_domain?: string;
  ip?: string;
  c_segment?: string;
  port?: number;
  icp?: string;
  bound_domains?: string[];
  open_ports?: { port: number; service?: string }[];
  record_type?: string;
  record_value?: string[] | string;
  bundle_id?: string;
  app_name?: string;
  category?: string;
  app_description?: string;
  app_icp?: string;
  url?: string;
  service_type?: string;
  service_name?: string;
  favicon_mmh3?: string;
  status_code?: number;
  content_length?: number;
  page_title?: string;
  technologies?: string[];
  auth?: Record<string, unknown>[];
  method?: string;
  params?: Record<string, unknown>[];
  extra?: Record<string, unknown>;
  last_seen: string;
  task_source?: string;
  task_source_summary?: string;
  task_source_node_id?: number;
}

export interface IntentAsset {
  intent_id: number | string;
  asset_id: number;
  type: NewAssetType;
  label: string;
  source: string;
  source_summary: string;
  source_node_id?: number;
  source_task_id: number;
  inherited: boolean;
}

export interface TaskAssetMutation {
  requested: number;
  attached: number;
  existing: number;
}

export interface TaskAssetScopeMutation {
  requested: number;
  assets_linked: number;
  assets_existing: number;
  scopes_added: number;
  scopes_existing: number;
}

// ---- Asset coverage graph (per task) ----
// 힘 기반(force-directed) '자산 커버리지 그래프'의 노드 하나. key는 유일하다: 자산="a:<id>", 회사="c:<id>",
// 자산 행이 없는 루트 도메인="r:<domain>". in_scope=false는 연결에만 쓰는 회색 컨텍스트 노드다.
export interface CoverageGraphNode {
  key: string;
  kind: "company" | "root_domain" | "subdomain" | "ip" | "service" | "app" | "endpoint";
  label: string;
  tested: boolean;
  in_scope: boolean;
  asset_id?: number;
  company_id?: number;
  domain?: string;
  root_domain?: string;
  ip?: string;
  url?: string;
  port?: number;
  service_type?: string;
  app_name?: string;
  page_title?: string;
  status_code?: number;
}

export interface CoverageGraphEdge {
  src: string;
  dst: string;
}

export interface CoverageGraphData {
  nodes: CoverageGraphNode[];
  edges: CoverageGraphEdge[];
}

// 이 작업의 탐색 그래프에서 특정 자산과 연관된 인텐트/사실/발견 항목(커버리지 그래프 노드 드로어용).
export interface CoverageAssetRef {
  id: number;
  kind: string;
  state: string;
  summary: string;
  source_task_id?: string;
  inherited?: boolean;
}
export interface CoverageAssetRefs {
  intents: CoverageAssetRef[];
  facts: CoverageAssetRef[];
  findings: CoverageAssetRef[];
}

// ---- Workspace file manager (workDir) ----
export interface WorkspaceEntry {
  name: string;
  path: string; // workspace-relative, forward slashes
  dir: boolean;
  size: number;
  mtime: number; // unix millis
}
export interface WorkspaceListing {
  path: string;
  entries: WorkspaceEntry[];
}
export interface WorkspaceFile {
  path: string;
  size: number;
  binary: boolean;
  too_large?: boolean;
  content?: string;
}

// 작업 테스트 범위 한 건(커버리지의 분모 + 승인 경계).
export interface TaskScopeRow {
  id: number;
  task_id: number;
  kind: "company" | "root_domain" | "subdomain" | "ip" | "cidr" | "icp" | "keyword";
  company_id?: number;
  company_name?: string; // 백엔드가 companies를 JOIN해 얻으며 kind=company일 때만 값이 있음
  domain?: string;
  net?: string;
  value?: string;
  source: "auto" | "agent" | "manual";
  /** S1: approved만 승인 화이트리스트에 들어간다. pending은 운영자 처리를 기다리고 coverage는 통계에만 쓴다. */
  state?: "approved" | "pending" | "coverage" | "rejected";
  reason?: string;
}

export type CompanyScopeKind = "domain" | "ip" | "cidr" | "icp" | "keyword";

/** S1b: 범위 밖 자산 격리 구역 항목(자산은 전역으로만 등록되고 작업에 붙지 않음). */
export interface TaskQuarantineRow {
  id: number;
  task_id: number;
  asset_id: number;
  asset_type: string;
  asset_label: string;
  tool: string;
  reason: string;
  created_at: string;
}

/** S2 게이트 4: 범위 이탈 기록 한 건(범위 게이트가 막은 시도이며 표시/교정에만 쓴다). */
export interface TaskScopeViolation {
  id: number;
  task_id: number;
  kind: string; // egress_gate | http_scope | asset_quarantine | intent_anchor
  target: string;
  owner_task_id?: number; // 다른 작업의 소속과 일치할 때의 원래 소속 작업
  detail: string;
  created_at: string;
}

/** 자율 진행(autopilot)의 결정 기록 한 건(정체 시 재계획 / deadline 연장 등). */
export interface AutopilotEvent {
  id: number;
  task_id: string;
  kind: string; // stall_nudge | deadline_extended | extend_goals | settle_suppressed | ...
  detail: string;
  created_at: string;
}

// 기업을 추가할 때 제출하는 구조화된 자산 범위 규칙.
export interface CompanyScopeRule {
  kind: CompanyScopeKind;
  value: string;
}

// 자산 범위 쓰기의 결과. errors는 이번 제출에서 올바르지 않은 행이고, warnings는 이번 제출과는 무관하지만
// 소속 결과를 기대와 다르게 만드는 기존 데이터 문제다(예: ip 필드에 호스트 이름이 들어 있는 자산).
export interface CompanyScopeMutation {
  added: number;
  skipped: number;
  invalid: number;
  errors?: string[];
  warnings?: string[];
}

// 회사 자산 범위 규칙 한 건(소속의 유일한 진실 출처).
export interface ScopeRow {
  id: number;
  company_id: number;
  kind: CompanyScopeKind;
  domain?: string; // kind=domain일 때 값이 있음
  net?: string; // kind=ip|cidr일 때 값이 있음
  value?: string; // kind=icp|keyword일 때 백엔드가 직접 돌려줄 수 있음
  raw: string; // 사용자가 입력한 원문. 표시와 다시 채우기에 쓴다
  state?: "approved" | "pending" | "rejected";
  reason?: string;
}

// 기업: type=company 자산 노드 + 아이콘 + 자산 개수 + 자산 범위 규칙.
export interface Company {
  id: number;
  name: string;
  logo?: string; // 원격 아이콘 URL. 비어 있으면 프런트엔드가 이름 첫 글자를 쓴다
  asset_count: number;
  scope?: ScopeRow[];
}

// ---- Exploration graph (per task) ----
export type ExploreKind = "task" | "begin" | "goal" | "intent" | "fact" | "finding" | "hint" | "digest";
export type GoalState = "open" | "met" | "abandoned";
export type IntentState = "open" | "running" | "paused" | "done" | "blocked" | "exhausted" | "stopped";
export type FindingState = "confirmed" | "dismissed";
export type HintState = "active" | "consumed";
export type ExploreRel = "spawns" | "derived_from" | "yields" | "proves" | "covers";

export interface TaskNode {
  id: string;
  type: ExploreKind;
  payload?: string;
  priority: number; // 0..10
  state: string; // GoalState | IntentState | FindingState | HintState
  origin: string;
  ts: string;
  source_task_id?: string;
  inherited?: boolean;
  delete_reason?: string; // 인텐트를 가짜 삭제(state='deleted')할 때의 삭제 이유
  blocked_reason?: string; // 인텐트가 멈춘 이유(단계 상한 도달/실행 시간 초과/작업 마무리/종료됨/오류)
}

// 방송판 한 페이지: 생성 순서로 나눈 노드 + 이 페이지에 관련된 엣지 + 엣지 반대쪽 노드(refs, id로 색인).
// 이렇게 하면 그래프 전체를 받지 않고도 방송마다 '어디서 왔고 무엇을 만들었는지' 설명할 수 있다.
export interface ExplorationNodePage {
  items: TaskNode[];
  total: number;
  page: number;
  size: number;
  edges: Edge[];
  refs: Record<string, TaskNode>;
  // 노드 id → 그 노드에 앵커된 자산(방송판을 펼칠 때 함께 표시하며 이 페이지 노드와 그 이웃을 포함).
  assets: Record<string, FindingAsset[]>;
}

export interface ExplorationNodeQuery {
  page?: number;
  size?: number;
  kinds?: ExploreKind[];
  states?: string[];
  q?: string;
  order?: "asc" | "desc";
}

// 목표 관리 카드용 목표(백엔드가 payload를 이미 text/vulnclass로 나눔).
export interface TaskGoal {
  id: string;
  text: string;
  vulnclass?: string;
  state: string; // GoalState
  origin?: string;
  ts: string;
}

// 제약 관리 카드용 조작 제약(allow=허용 / deny=금지).
export type ConstraintKind = "allow" | "deny";
export interface TaskConstraint {
  id: string;
  kind: ConstraintKind;
  text: string;
  origin?: string;
  ts?: string;
}

// ---- Findings ----
export type Severity = "critical" | "high" | "medium" | "low";

// 취약점 처리 상태: 처리 대기 / 처리 중 / 확인됨 / 처리됨 / 수정됨 / 오탐 / 무시 / 중복 / 위험 수용.
export type FindingStatus =
  | "pending"
  | "in_progress"
  | "confirmed"
  | "resolved"
  | "fixed"
  | "false_positive"
  | "ignored"
  | "duplicate"
  | "risk_accepted";

// FindingAsset은 취약점에 바인딩된 자산이다(label은 백엔드에서 미리 렌더링됨).
export interface FindingAsset {
  id: string;
  type: string;
  label: string;
}

export interface Finding {
  traffic_count?: number;
  evidence_version?: number;
  report_evidence_version?: number;
  report_stale?: boolean;
  id: string;
  finding_id?: string; // 별도 findings 테이블의 행 id이며 상태 갱신의 핸들(작업 안의 옛 노드에는 없을 수 있음)
  vulnclass: string;
  name?: string; // 취약점 이름. 비어 있으면 표시할 때 vulnclass로 대신한다
  severity: Severity;
  status: FindingStatus;
  summary: string;
  evidence: string;
  report?: string; // 상세 보고서(Markdown). 상세 API만 반환하며 목록에서는 비어 있음
  intent_id?: string;
  param_id?: string;
  task_id?: string;
  task_description?: string;
  source_task_id?: string;
  inherited?: boolean;
  assets?: FindingAsset[];
  ts: string;
}

// FindingsPage는 발견 항목 목록의 서버 측 페이지 응답이다.
export interface FindingsPage {
  items: Finding[];
  total: number;
  page: number;
  page_size: number;
}

export interface FindingGroup {
  task_id: string | number | null;
  task_name?: string; // 선택적 작업 이름. 비어 있음/생략=이름 없음
  task_description: string;
  task_status: string;
  count: number;
  critical: number;
  high: number;
  medium: number;
  low: number;
  last_found_at: string;
}

export interface FindingGroupsPage {
  items: FindingGroup[];
  total: number;
  finding_total: number;
  page: number;
  page_size: number;
}

export interface FindingDeepenResponse {
  task_id: string;
  intent_id: string;
  state: IntentState;
  queued: boolean;
}

// FindingStats는 발견 항목 전체 테이블 집계다(통계 카드 + 취약점 유형 드롭다운). 서버가 계산하며 페이지 나누기의 영향을 받지 않는다.
export interface FindingStats {
  total: number;
  pending: number;
  critical: number;
  high: number;
  medium: number;
  low: number;
  vulnclasses: string[];
  tasks: FindingTaskOption[];
}

// FindingTaskOption은 발견 항목 페이지의 '작업별' 필터 드롭다운 한 항목이다. 취약점이 있는 작업(설명이 비어 있으면 작업이 삭제된 것이며
// 프런트엔드는 id를 대신 표시)과 그 취약점 건수.
export interface FindingTaskOption {
  id: string | number;
  name?: string; // 선택적 작업 이름. 비어 있음/생략=이름 없음
  description: string;
  count: number;
}

// FindingQuery는 발견 항목 목록의 페이지/필터/정렬 매개변수다.
export interface FindingQuery {
  page: number;
  pageSize: number;
  severity?: "all" | Severity;
  status?: "all" | FindingStatus;
  vulnclass?: string;
  task?: string; // 작업 id. "all"/비어 있음 = 작업으로 필터링하지 않음
  query?: string;
  sort?: "severity" | "time";
  // 자산 트리 노드 key. 노드 하나를 선택 = 그 하위 트리 전체를 선택. 비어 있음 = 자산으로 필터링하지 않음.
  assetScope?: string;
}

// ---- Findings by asset(자산 보기) ----
export type FindingAssetKind = "company" | "root_domain" | "subdomain" | "ip" | "service" | "app" | "endpoint" | "none";

// FindingAssetNode는 자산 트리의 노드 하나다. key 형식은 a:<id>(자산), c:<id>(기업),
// r:<domain>(DB에 자산 행이 없는 루트 도메인), __none__(연관 자산 없음).
export interface FindingAssetNode {
  key: string;
  parent?: string;
  kind: FindingAssetKind;
  label: string;
  asset_id?: number;
  company_id?: number;
  self: number; // 이 자산에 바로 붙은 발견 항목 수
  total: number; // 자손 포함, 발견 항목 기준 중복 제거
  critical: number;
  high: number;
  medium: number;
  low: number;
  last_found_at: string;
}

export interface FindingAssetTree {
  nodes: FindingAssetNode[];
  finding_total: number;
  truncated: boolean;
  dropped_kinds?: string[];
}

// FINDING_UNASSIGNED_ASSET은 백엔드 db.FindingUnassignedAsset에 대응한다.
export const FINDING_UNASSIGNED_ASSET = "__none__";

// ---- Activity / sessions ----
export type ActivityKind =
  | "tool_use"
  | "tool_result"
  | "text"
  | "thinking"
  | "result"
  | "user"
  | "intent" // LLM-generated exploration objective leading a worker session (UI-synthesized)
  | "round" // planner round boundary marker (engine-emitted)
  | "usage" // live cumulative token usage (per model turn); not rendered
  | "llm_switch" // automatic/manual task-level LLM switch
  | "llm_failover" // task-level provider switch / chain exhaustion audit event
  | "intercept_request" // user-approval request from the intercept layer
  | "plan_change"; // plan-review control action (priority/pause/resume) on the task timeline

// ChatAttachment는 한 번에 업로드한 파일이다. path는 그 세션/작업의 작업 디렉터리(즉 agent의 CWD) 기준 상대 경로.
export interface ChatAttachment {
  name: string;
  path: string;
  size: number;
  abs?: string; // 절대 경로(scope=staging 임시 업로드일 때 반환. 작업을 만들기 전에 설명에 적어 넣는다)
}

export interface Activity {
  seq: number;
  intent_id?: string;
  worker: string; // session owner: planner | mainagent | work#1 ...
  ts: string;
  kind: ActivityKind;
  tool?: string;
  tool_use_id?: string;
  is_error?: boolean;
  summary: string;
  detail?: string;
  metadata?: {
    llm_transition?: LLMTransition;
  };
  source_task_id?: string;
  inherited?: boolean;
  main_seg?: number; // main-agent conversation segment (present only on worker="mainagent" rows)
  // token usage (present only on kind='result')
  input_tokens?: number;
  output_tokens?: number;
  cache_read_tokens?: number;
  cache_write_tokens?: number;
}

export interface LLMAuditProfile {
  id: number;
  name: string;
  format: string;
  model: string;
  /** 적용된 강도와 그 역할 차원에서의 출처(기록되지 않았으면 생략. 현재 재정의로 과거를 채우는 것은 금지). */
  effort?: string;
  effort_source?: "override" | "profile" | "unset";
}

export interface LLMTransition {
  mode: "automatic" | "manual" | "exhausted";
  reason: string;
  previous?: LLMAuditProfile;
  next?: LLMAuditProfile;
}

export interface TaskLLMResolution {
  profile_id?: number;
  name: string;
  format: string;
  model: string;
  source: "task_chain" | "agent_binding" | "global_profile" | "environment" | "global";
  available: boolean;
  reason?: string;
  effort?: string;
  effort_source?: "override" | "profile" | "unset";
}

export interface TaskLLMResolutions {
  mainagent: TaskLLMResolution;
  planner: TaskLLMResolution;
  worker: TaskLLMResolution;
}

// ---- Agent triggers(P3 스케줄링, 사용자 정의 agent 전용) ----
export interface AgentTrigger {
  id: number;
  agent_key: string;
  enabled: boolean;
  interval_sec: number; // 예약: N초마다(0=예약 안 함)
  on_finding: boolean; // 아무 작업이나 finding을 발견하면 실행
  on_goal_met: boolean; // 아무 작업이나 목표를 달성하면 실행
  on_task_timeout: boolean; // 아무 작업이나 시간 초과되면 실행
  on_tool_call: boolean; // 선택한 도구가 호출되면(실행 완료 시) 실행
  on_task_create: boolean; // 아무 작업이나 생성되면 실행
  interval_message: string; // 트리거 조건별 독립 사용자 메시지
  finding_message: string;
  goal_message: string;
  task_timeout_message: string;
  tool_call_message: string;
  task_create_message: string;
  tool_names: string[]; // on_tool_call에서 선택한 도구 key(최소 하나)
  last_fire?: string;
}

// ---- Conversations (chat page) ----
export interface ActiveFindingRetest {
  id: number;
  finding_id: string;
  conversation_id: number;
  status: "pending" | "running";
}

export interface FindingRetest {
  id: number;
  finding_id: number;
  conversation_id: number | null;
  status: "pending" | "running" | "completed" | "failed" | "stopped";
  verdict: "" | "reproduced" | "fixed" | "inconclusive";
  notes: string;
  summary: string;
  evidence: string;
  error: string;
  created_at: string;
  started_at: string | null;
  finished_at: string | null;
}

// 일괄 재테스트(v0.4.27): 후보 목록 항목 + 취약점의 최신 재테스트 상태.
export interface RetestCandidate {
  id: number;
  vulnclass: string;
  name: string;
  severity: Severity;
  summary: string;
}

// 데이터 파일 온라인 미리 보기(v0.4.41): 백엔드가 확장자에 따라 JSON/JSONL/CSV/TSV/텍스트를 해석한다.
export interface DataPreviewPayload {
  type: "json" | "jsonl" | "csv" | "text";
  name: string;
  kind: string;
  bound_finding: number;
  total_rows: number;
  truncated: boolean;
  columns?: string[];
  rows?: unknown[][];
  text?: string;
  total_size: number;
}

export interface RetestState {
  finding_id: number;
  status: "pending" | "running" | "completed" | "failed" | "stopped";
  verdict: "" | "reproduced" | "fixed" | "inconclusive";
}

export interface Conversation {
  id: number;
  running?: boolean; // live server state, returned with the conversation list
  agent_key: string;
  title: string;
  llm_profile_id?: number;
  pinned?: boolean;
  pinned_at?: string | null;
  created_at: string;
  updated_at: string;
  task_id?: number; // nil이 아님 = 작업에 바인딩된 세션(계획 교정 등)
  origin?: string; // 시작 출처(plan_review / expert_manual / …)
}

// 계획 교정(S2): 작업에 바인딩된 계획 세션 + 현재 계획 스냅샷.
export interface PlanReviewIntent {
  id: number;
  summary: string;
  state: string;
  priority: number;
  origin?: string;
}
export interface PlanReviewGoal {
  id: number;
  text: string;
  state: string;
  priority: number;
}
export interface PlanReviewSnapshot {
  task_id: number;
  goal?: string;
  goals: PlanReviewGoal[];
  intents: PlanReviewIntent[];
}
export interface PlanReviewState {
  conversation: Conversation | null;
  snapshot: PlanReviewSnapshot;
  busy?: boolean;
}

/** AI 환경 수정(/api/hostenv/fix): 전역 hostfix 세션의 멱등 상태. */
export interface HostFixState {
  conversation: Conversation | null;
  busy?: boolean;
  /** POST만 반환: 조립된 첫 메시지(프런트엔드가 세션 메시지 경로로 보냄). */
  first_message?: string;
}

// ---- Backend logs (/logs page) ----
export interface LogLine {
  seq: number;
  db_id?: number; // server_logs.id; present for DB-persisted lines
  ts: string;
  level: "info" | "warn" | "error";
  tag: string;
  text: string;
}

export type SessionRole = "mainagent" | "planner" | "worker" | "system";
export type SessionStatus = "running" | "paused" | "done" | "blocked" | "exhausted" | "pending" | "stopped" | "deleted";

// Daily token aggregate bucket (GET /api/tokens/daily).
export interface DailyTokenBucket {
  date: string; // "YYYY-MM-DD"
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
}

// Per-worker token usage (GET /api/exploration/tokens).
export interface TokenUsage {
  worker: string;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
}

export interface SessionTokenUsage {
  session: string;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
}

export interface BatchControlItem {
  id: string;
  ok: boolean;
  status?: string;
  queued?: boolean;
  error?: string;
}

// 분류 일괄 변경의 작업별 결과. 실패는 작업이 이미 삭제된 경우뿐이며 분류 쓰기 자체는 원자적이다.
export interface BatchCategoryItem {
  id: string;
  ok: boolean;
  error?: string;
}

// Whole-task (all agents) token aggregate.
export interface TokenTotal {
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
}

// 작업 단위 증거 첨부 파일(v0.4.9): 스크린샷/데이터 표본/로그. 보고서와 함께 증거 패키지로 내보낸다.
export interface TaskArtifact {
  id: number;
  task_id: string;
  finding_id?: number;
  name: string;
  kind: string; // image|document|spreadsheet|presentation|pdf|data|log|html|other
  mime?: string;
  size_bytes: number;
  sha256?: string;
  source_url?: string;
  note?: string;
  // 문서 미리 보기(v0.4.21): Office/PDF 표본을 이미지로 변환한 상태와 쪽수.
  preview_state?: "pending" | "ready" | "failed" | "skipped" | "";
  preview_pages?: number;
  preview_error?: string;
  created_at: string;
}

// 작업 단위 대상 로그인 자격 증명(생성 시 입력. API는 뷰만 돌려주고 비밀번호/TOTP는 절대 반환하지 않음).
export interface TaskAuthConfigInput {
  enabled: boolean;
  login_url: string;
  method: "POST" | "GET";
  content_type: "json" | "form";
  username_field?: string;
  password_field?: string;
  username?: string;
  password?: string;
  totp_secret?: string;
  extra_fields?: Record<string, string>;
  headers?: Record<string, string>;
  success_status?: number;
  success_contains?: string;
}

// API가 반환하는 마스킹된 뷰: has_password / has_totp는 "설정한 적 있음"을 뜻하며 내용은 드러내지 않는다.
export interface TaskAuthConfigView {
  enabled: boolean;
  login_url: string;
  method: string;
  content_type: string;
  username_field?: string;
  password_field?: string;
  username?: string;
  auth_mode?: string;
  has_password?: boolean;
  has_token?: boolean;
  has_totp?: boolean;
  extra_fields?: Record<string, string>;
  headers?: Record<string, string>;
  success_status?: number;
  success_contains?: string;
}

// 로그인 자체 점검 결과(POST /api/tasks/{id}/auth-check).
export interface AuthCheckResult {
  ok: boolean;
  status_code?: number;
  matched: boolean;
  detail: string;
  elapsed_ms: number;
  used_totp?: boolean;
  checked_at: string;
}

// 작업 단위 다중 역할 자격 증명(#24)의 읽기 전용 뷰: 비밀 필드는 절대 반환하지 않고 has_* 표시만 돌려준다.
export interface TaskCredential {
  id: number;
  role: string;
  enabled: boolean;
  login_url: string;
  method: string;
  auth_mode: string;
  content_type: string;
  username_field?: string;
  password_field?: string;
  username?: string;
  has_password: boolean;
  has_token: boolean;
  has_totp: boolean;
  extra_fields?: Record<string, string>;
  headers?: Record<string, string>;
  success_status?: number;
  success_contains?: string;
  status: "pending" | "ok" | "failed" | "locked" | string;
  last_checked_at?: string;
  last_error?: string;
  failure_count: number;
  locked_until?: string;
}

export interface TaskCredentialCheck {
  result: AuthCheckResult;
  credential: TaskCredential;
}

// 다중 역할 자격 증명 생성/편집 입력. password/token/totp_secret은 쓰기 전용이며 읽을 수 없다.
export interface TaskCredentialInput {
  role: string;
  config: TaskAuthConfigView & {
    password?: string;
    token?: string;
    totp_secret?: string;
  };
}

// 단일 작업 비용 추정(GET /api/tokens/cost?task=). 금액은 내장 참고 가격으로 환산하며
// 상대 비교에만 쓴다. unpriced_models가 비어 있지 않으면 가격표에 없는 모델이 있어 비용이 낮게 추정됐다는 뜻이다.
export interface TaskCostEstimate {
  task: { task_id: string; calls: number; input_tokens: number; output_tokens: number };
  cost_usd: number;
  unpriced_models: string[];
  pricing_note: string;
}

// Global per-profile token spend from the llm_usage ledger (GET /api/tokens/usage).
export interface ProfileUsage {
  profile_name: string;
  calls: number;
  tasks: number;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
}

// One (profile, UTC day) token bucket for the dashboard's daily chart (new source).
export interface ProfileDayUsage {
  profile_name: string;
  date: string; // YYYY-MM-DD
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
}

// Response of GET /api/tokens/usage — the dashboard's "new" (llm_usage) token view.
export interface UsageStats {
  by_profile: ProfileUsage[];
  daily: ProfileDayUsage[];
}

// Per-model token usage for one task (GET /api/llm/records/by-model), from the
// always-on llm_usage metering ledger. calls = number of LLM calls on this model.
export interface ModelTokenStat {
  model: string;
  calls: number;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
}

export interface Session {
  id: string;
  role: SessionRole;
  title: string;
  status: SessionStatus;
  live: boolean;
  last_activity: string;
  intent_id?: string;
  source_task_id?: string;
  inherited?: boolean;
  seg?: number; // main-agent session: which conversation segment (0 = original)
}

// ---- Security ----
export interface AuditEntry {
  ts: string;
  tool: string;
  action: "allow" | "block";
  reason?: string;
  command?: string;
}

export interface Audit {
  entries?: AuditEntry[];
  attributions?: Record<string, number>;
}

// ---- Traffic ----
export interface TrafficExchange {
  id: string;
  ts: string;
  host: string;
  method: string;
  url: string;
  status: number;
  content_type: string;
  resp_len: number;
}

export interface TrafficResp {
  enabled: boolean;
  proxy?: string;
  count?: number; // global total (unfiltered)
  total?: number; // rows matching the current filter (for pagination)
  page?: number;
  size?: number;
  exchanges?: TrafficExchange[];
}

// Full raw request/response of one exchange (lazy-loaded on row select).
export interface TrafficDetail {
  req: string;
  resp: string;
}

// One distinct recorded host with its exchange count (target picker).
export interface TrafficHost {
  host: string;
  count: number;
}

// ---- 트래픽 보존 정책(참조되지 않은 트래픽 TTL) ----
export interface TrafficRetentionStatus {
  days: number;
  enabled: boolean;
  cutoff: number; // unix seconds. 0 = 켜지 않음
  total: number;
  candidates: number;
  protected: number;
  deletable: number;
}

export interface TrafficRetentionResult {
  dry_run: boolean;
  days: number;
  cutoff: number;
  candidates: number;
  protected: number;
  deletable: number;
  deleted?: number;
  legacy_dirs?: number;
  blob_reclaimed?: boolean;
}

// ---- App settings (runtime toggles) ----
export interface Settings {
  artifact_max_count?: number; // #45/#50 작업당 증거 첨부 파일 수 상한(적용값)
  artifact_max_bytes?: number; // 작업당 증거 첨부 파일 총 바이트 상한(적용값)
  traffic_capture: boolean;
  traffic_mode?: "off" | "evidence" | "full"; // 3단계 트래픽 보존: 끔/증거 관련만/전량
  traffic_retention_days?: number; // 전량 모드에서 참조되지 않은 트래픽 TTL. 0=끔
  traffic_evidence_window_hours?: number; // 증거 모드에서 바인딩되지 않은 트래픽의 보존 시간(시)
  traffic_evidence_max_gb?: number; // 증거 모드 트래픽 용량 상한(GB, 0=제한 없음)
  storage_llm_keep_days?: number; // LLM 감사 보존 일수. 0=끔
  storage_llm_max_rows?: number; // LLM 감사 행 수 상한. 0=제한 없음
  peak_valley_enabled?: boolean; // 피크/오프피크 요금 스케줄링(기본 꺼짐). 피크 시간에는 작업을 자동으로 일시 중지
  peak_start?: string; // 피크 시작 시각 HH:MM(기본 22:00)
  peak_end?: string; // 피크 종료 시각 HH:MM(기본 06:00)
  peak_timezone?: string; // IANA 시간대(비어 있음=시스템 시간대)
  auto_resume_on_restart?: boolean; // 재시작 후 실행 중이던 작업을 자동 복구(기본 true)
  agent_traffic_binding: boolean; // Agent의 트래픽 증거 자동 바인딩. 기본 꺼짐이며 수동 바인딩에는 영향 없음
  llm_record: boolean; // LLM 기록 스위치(기본 꺼짐). 꺼져 있으면 어떤 LLM 호출도 기록하지 않음
  llm_record_body_mode?: "off" | "errors" | "full"; // 본문 DB 저장 정책. 기본 errors
  // Web search. brave_key_set / tavily_key_set reflect whether a key is stored
  // (the values are never returned). On PUT, send the corresponding field to set/clear.
  web_search_enabled: boolean;
  web_search_backend: string; // "ddgs" | "brave-free" | "tavily" | "deepseek"
  brave_key_set: boolean;
  tavily_key_set: boolean;
  // DeepSeek 독립 검색 자격 증명: base_url은 평문으로 돌려주고(비어 있음=활성 LLM 설정으로 폴백), key는 설정 여부만 알려 준다.
  web_search_base_url?: string;
  // scope_auto_approve: Agent가 신청한 범위의 자동 승인 기준(off/covered/all, 기본 all).
  scope_auto_approve?: string;
  web_search_api_key_set?: boolean;
  web_search_model?: string; // 호환용으로 유지: 네이티브 검색 API는 모델을 쓰지 않음
  // write-only: only sent on PUT to store/clear the key.
  brave_search_api_key?: string;
  tavily_search_api_key?: string;
  web_search_api_key?: string; // DeepSeek 독립 검색 Key. PUT으로 쓰기/지우기(GET은 돌려주지 않음)
  // 독립 출구 프록시(http/https/socks5). 검색 엔드포인트 접근용이며 트래픽을 기록하는 MITM 프록시와 무관하다. 비어 있음=직접 연결.
  web_search_proxy?: string;
  // 전역 출구 프록시(http/https/socks5, user:pass 가능). 모든 대상 트래픽이 거친다. 트래픽 캡처를 켜면
  // MITM 업스트림이 되고, 끄면 agent의 bash/WebFetch에 바로 주입된다. 비어 있음=직접 연결.
  global_proxy?: string;
  // 도구 설치 프록시(http/https/socks5). 호스트 도구 설치와 프로그램 업데이트 등 유지 보수 요청에 쓴다.
  // 설정이 비어 있으면 POJUN_INSTALL_PROXY로 줄 수 있다.
  install_proxy?: string;
  // 업데이트 전용 프록시: 버전 조회/전체 패키지 다운로드/hostd 동반 업그레이드에만 적용. 비어 있음=다음 순서를 따름:
  // POJUN_UPDATE_PROXY → 도구 설치 프록시 → 전역 프록시 → 직접 연결.
  update_proxy?: string;
  // 업데이트 미러 접두사 후보(쉼표/줄바꿈 구분). 비어 있음=내장 탐지 표만 사용. zip 다운로드만 가속하며
  // SHA256SUMS는 항상 공식 출처를 쓴다.
  update_mirrors?: string;
  // 읽기 전용: 업데이트 경로에 지금 실제로 적용되는 프록시와 출처(update/env/install/global/direct).
  update_proxy_effective?: string;
  update_proxy_source?: string;
  python_interpreter?: string; // 사용자 정의 스크립트 도구의 python 인터프리터 경로(비어 있음=런타임 감지)
  workers?: number; // 동시에 일하는 agent 수(기본 3). 이후 시작하는 작업에 적용
  // 콜드 노드 압축의 출력 예산(사고+본문 공용)과 1회 실제 경과 시간 제한. 0=기본값 사용
  // (32768 token / 1200초). 사고형 모델의 사고 길이는 이 예산에 비례해 늘어나고
  // 예산이 너무 작으면 모델이 계속 생각만 하다 본문을 한 글자도 내지 못한다.
  compaction_max_tokens?: number;
  compaction_timeout_seconds?: number;
  // 압축 요청 한 번의 구성원 노드 수 상한. 사고형 모델이 마무리할 수 있는지는 한 번의 입력 규모에 달려 있어
  // (실측: 노드 9개는 정상, 26개는 32768 예산을 다 태우고도 본문이 안 나옴) 나눠야 한다.
  compaction_max_members?: number;
  // B10: 압축기를 고정할 LLM 설정 id. 0/미설정=작업 체인의 플래너 설정을 따름(기존 동작).
  // >0=압축 호출은 항상 지정한 설정에서 돌고 작업 체인 순환에 참여하지 않는다.
  compactor_profile_id?: number;
  // 작업 동시 실행 상한: 동시에 '실행 중'인 작업 수의 상한. 끔=제한 없음. 켜면 상한을 넘는 새 작업은 대기열에 들어가고 자리가 나면 자동으로 시작한다.
  task_concurrency_enabled?: boolean; // 기본 false
  task_concurrency_limit?: number; // 켰을 때 기본 5
  // 작업 자동 마무리(v0.5.0): 연속으로 새 결과 없음 / 커버리지 도달 / 최대 계획 턴 수.
  auto_finish_enabled?: boolean; // 기본 true
  auto_finish_idle_rounds?: number; // 기본 3, 범위 2–20
  auto_finish_min_rounds?: number; // 기본 5, 범위 1–50
  auto_finish_coverage_pct?: number; // 기본 0=끔, 1–100
  auto_finish_max_rounds?: number; // 기본 80, 0=제한 없음
  autopilot_default?: boolean; // 새 작업에서 자율 진행을 기본으로 켬
  autopilot_stall_minutes?: number; // 정체 판정 창(3–120, 기본 8)
  autopilot_max_extensions?: number; // deadline 연장 상한(0–10)
  autopilot_extend_waves?: number; // 추가 투입 웨이브 수(0–10)
  intent_queue_limit?: number; // 배정 속도 조절 대기열 상한(0–200, 0=끔)
  intent_requires_gate?: boolean; // 직렬 선행 게이트
  // 인텐트 단위 소프트 예산(v0.4.28): 한 인텐트의 누적 token이 상한에 닿으면 마무리 안내를 주입한다(프로세스는 종료하지 않음).
  intent_budget_enabled?: boolean; // 기본 true
  intent_budget_tokens?: number;
  intent_budget_minutes?: number; // v0.4.92 실제 경과 시간 예산(0=끔)
  intent_budget_mode?: string;    // soft | hard // soft | hard // 기본 3000000, 범위 500000–20000000
  // 작업 단위 예산(v0.4.101): 0=제한 없음. 80%에서 경고, 100%에서 마무리.
  task_budget_tokens?: number;
  task_budget_usd?: number;
  task_budget_minutes?: number;
  task_budget_warn_pct?: number; // 기본 80, 범위 50–95
  // 증거 원문 대조(v0.4.29): off=끔 / warn=안내만(기본) / block=critical/high에 출처가 없으면 반려.
  finding_evidence_verify?: "off" | "warn" | "block";
  // 도구 출력 주입 경고(v0.4.29): 정밀도 높은 주입 특징과 일치하면 모델에 '지시가 아니라 데이터로 다룰 것'을 알린다.
  tool_output_injection_guard?: boolean; // 기본 true
  // LLM 순환(장애 조치). 기본 꺼짐. 켜면 '모델을 지정하지 않은' agent는 현재 설정을 쓸 수 없을 때
  // (잔액 부족/key 무효/속도 제한/서비스 이상) 다음 설정으로 자동 전환한다.
  llm_pool_enabled?: boolean; // 기본 false
  // 특정 설정에 바인딩된 agent/작업이 실패했을 때도 순환 체인으로 폴백할지. 기본 false = 바인딩하면 독점.
  llm_pool_bind_fallback?: boolean;
  // 조작 제약 주입 범위(기본 모두 켜짐): 작업의 allow/deny 제약을 해당 agent의 시스템 프롬프트에 이어 붙인다.
  constraints_inject_planner?: boolean;
  constraints_inject_worker?: boolean;
  // 실험 기능: noa 모델 구동 컨텍스트 압축(기본 꺼짐). 켜면 플랫폼에 연결된 네 종류의 agent(planner/
  // worker/메인 agent/대화)는 noa가 컨텍스트 압축을 맡아 내장 compaction을 대체한다. run마다 한 번 읽으며
  // 이후 시작하는 run에 적용된다.
  noa_compaction?: boolean;
  // ---- 취약점 IM 푸시(채널 자체는 별도 리소스이며 /api/notify/* 참고. 여기에는 전역 설정 세 가지만 있음) ----
  notify_enabled?: boolean; // 푸시 전체 스위치. 기본 켜짐이며 유지 보수 중 한 번에 멈추는 용도
  notify_public_base_url?: string; // 취약점 상세 링크의 외부 접근 주소. 비어 있음=메시지에 링크를 넣지 않음
  notify_digest_interval_min?: number; // 요약 모드 주기(분). 기본 30
  // ---- 취약점 정보/콜백(net_context 도구가 읽어 agent에게 보여 줌) ----
  egress_hint?: string; // 외부에서 닿을 수 있는 주소 설명(공인 IP/호스트 내부망 주소 등, 자유 텍스트)
  egress_port_map?: string; // 포트 매핑 설명(컨테이너 포트→호스트 포트)
}

// ---- 취약점 IM 푸시 ----

// NotificationFilter는 채널의 필터 조건이다. 모든 필드가 선택이며 생략하면 필터링하지 않는다.
// 백엔드는 어떤 필드도 검증하지 않는다. 설정이 잘못되면 '일치'로 처리한다(덜 보내느니 더 보낸다).
export interface NotificationFilter {
  min_severity?: string; // "" | low | medium | high | critical
  task_ids?: number[]; // 비어 있음=제한 없음. 비어 있지 않으면 취약점이 속한 작업과 교집합이 있어야 함
  asset_ids?: number[]; // 비어 있음=제한 없음. 비어 있지 않으면 취약점이 앵커된 자산과 교집합이 있어야 함
  vulnclass_include?: string[]; // 비어 있음=모두 수신. 비어 있지 않으면 취약점 유형이 키워드 중 하나와 일치해야 함(대소문자 구분 없는 부분 문자열)
  vulnclass_exclude?: string[]; // 키워드 중 하나와 일치하면 제외(제외가 포함보다 우선)
  on_status_change?: boolean; // 취약점 처리 상태 변경 이벤트도 받을지 여부
}

// NotificationChannel은 채널 인스턴스 하나다. config의 필드는 kind에 따라 다르고
// 자격 증명 필드는 읽을 때 "__masked__"로 시작하는 마스킹 값으로 바뀐다. 그대로 돌려보내면 '바꾸지 않음'을 뜻한다.
export interface NotificationChannel {
  id: number;
  name: string;
  kind: string;
  enabled: boolean;
  mode: "realtime" | "digest";
  config: Record<string, unknown>;
  filter: NotificationFilter;
  rate_per_min: number;
  created_at: string;
  updated_at: string;
  // secret_keys는 백엔드가 채널 유형별로 준다. 프런트엔드는 이것으로 비밀번호 입력란과 '비워 두면 그대로' 안내를 렌더링하며
  // 채널에 관한 지식을 하드코딩하지 않는다.
  secret_keys: string[];
}

// NotificationKind는 /api/notify/meta가 반환하는 채널 유형 메타데이터다.
export interface NotificationKind {
  kind: string;
  default_rate_per_min: number;
  secret_keys: string[];
}

export interface NotificationMeta {
  kinds: NotificationKind[];
  enabled: boolean;
  public_base_url: string;
  digest_interval_min: string;
  defaults: { digest_interval_min: number };
  stats: {
    channels: number;
    channels_on: number;
    pending: number;
    failed: number;
    sent_today: number;
    backlog_age_ms: number;
  };
}

// NotificationDelivery는 전송 기록 한 건이며 전송 이력과 실패 재전송에 쓴다.
export interface NotificationDelivery {
  id: number;
  finding_id: string;
  event_kind: string; // finding_created | finding_status_changed
  channel_id: number;
  channel_name: string;
  channel_kind: string;
  state: "pending" | "sending" | "sent" | "failed" | "skipped";
  attempts: number;
  last_error: string;
  batch_id?: number;
  created_at: string;
  sent_at?: string;
  next_attempt_at: string;
  title: string;
  severity: string;
}

// ---- LLM config ----
export interface LLMProfile {
  id: string;
  name: string;
  format: "openai" | "anthropic" | "openai-responses";
  base_url?: string;
  proxy?: string;
  model: string;
  api_key_hint?: string;
  rate_per_second: number;
  rate_per_minute: number;
  context_window_k?: number;
  // 사고 스위치(thinking.type): ""=보내지 않음(기본) | "disabled"=끔 | "enabled"=켬
  thinking_type?: string;
  // 사고 강도: ""=보내지 않음(기본) | "low"/"medium"/"high"/"xhigh"/"max"
  reasoning_effort?: string;
  is_default: boolean;
  // 순환 순위: 클수록 먼저 선택된다. 활성 설정은 이 값과 상관없이 항상 체인의 맨 앞이다.
  priority?: number;
  // true = 장애 조치 대상으로 쓰지 않음(agent/작업이 명시적으로 바인딩해 쓰는 것은 가능).
  pool_exclude?: boolean;
  // true(기본) = 스트리밍(SSE) | false = 진짜 비스트리밍(stream:false, 한 번에 반환).
  streaming?: boolean;
  // 응답 한 번의 출력 상한(token). 0 = 이 필드를 보내지 않으며 서버 기본값이 결정한다.
  // context_window_k와 구분할 것. 그쪽은 모델의 총용량이며 로컬에서 압축 임계값에만 쓴다.
  max_tokens?: number;
  // 상한에 어떤 요청 필드 이름을 쓸지. format="openai"일 때만 의미가 있다:
  // ""=max_tokens(기본) | "max_completion_tokens"(OpenAI 추론 모델은 이것만 인식)
  max_tokens_field?: string;
  // 사용자 정의 세션 헤더 이름: 비어 있지 않으면 요청마다 이 HTTP 헤더를 붙이며 값은 현재 세션/인텐트의 session id다.
  // ""=보내지 않음. session-id 헤더로 프롬프트 캐시/고정 라우팅을 하는 게이트웨이용이다.
  session_header_key?: string;
  // LLM 요청의 User-Agent: 비어 있지 않으면 모든 모델 요청의 UA를 바꾼다. ""=SDK/Go 기본값 유지.
  // 게이트웨이/WAF가 Go-http-client 기본 UA를 바로 차단하는 경우에 쓴다.
  user_agent?: string;
  // 요청 이력의 thinking 블록 제거(anthropic 형식 전용. 서드파티 호환 엔드포인트에서 입력 40%+ 절약).
  strip_history_thinking?: boolean;
  // 이 설정의 재시도 재정의(연결 수립/빈 응답/같은 provider 안전 창). 비움/모두 0 = 전역 정책을 따름.
  retry?: LLMRetryOverride;
  // 공급자 프리셋 출처(llmpresets.ID). 비어 있음 = 수동 설정 또는 옛 데이터.
  preset_id?: string;
  // 독립 프롬프트의 기본 계층(v0.4.123부터 '설정 기본값'): 일반 텍스트. 이 설정이 Agent에 명시적으로
  // 바인딩됐거나, prompt_apply_inherited를 켠 뒤 작업 체인/전역 라우팅이 선택했을 때만 주입한다.
  // 비어 있음 = 설정 안 됨. 개별 Agent는 (Agent × 설정) 재정의로 바꾸거나 끌 수 있다. prompt_overrides 참고.
  prompt?: string;
  prompt_mode?: "prepend" | "append" | "replace" | "";
  prompt_apply_inherited?: boolean;
  // 역참조: 어떤 Agent가 이 설정의 사고 강도를 재정의했는지(읽기 전용).
  effort_overrides?: { agent_key: string; reasoning_effort: string; updated_at?: string }[];
  // 비전 능력 3상태: ""=자동(탐지 캐시 > 프리셋 > 모델 이름 > 기본 꺼짐) | "on"=강제 지원 | "off"=강제 미지원
  vision_mode?: "" | "on" | "off";
  // 해석된 실제 능력(읽기 전용, 백엔드가 계산해 반환)과 결론의 출처:
  // profile=사용자 지정 | probe=탐지됨 | preset=공급자 프리셋 | name=모델 이름 추론 | default=기본 미지원
  vision?: boolean;
  vision_source?: "profile" | "probe" | "preset" | "name" | "default";
  // 역참조: 어떤 Agent가 (Agent × 이 설정)으로 이 설정의 기본 프롬프트를 재정의/해제했는지(읽기 전용).
  prompt_overrides?: { agent_key: string; prompt_mode: string; prompt_chars: number; updated_at?: string }[];
}

// ─── LLM 공급자 지식 계층(v0.4.91 설정 재구성) ───
export interface LLMModelEntry {
  id: string;
  context_k: number;
  reasoning?: boolean;
  max_tokens?: number;
  max_tokens_field?: string;
  thinking_type?: string;
  reasoning_effort?: string;
  user_agent?: string;
}
export interface LLMPreset {
  id: string;
  name: string;
  category: "official" | "aggregate" | "relay" | "local" | "custom";
  format: "anthropic" | "openai" | "openai-responses";
  base_url: string;
  auth_note: string;
  note: string;
  models: LLMModelEntry[];
  // 차별화된 profile 매개변수 프리셋(v0.4.93/96): 프리셋을 고르면 함께 들어온다. 비어 있음=프리셋 값 없음.
  session_header_key?: string;
  user_agent?: string;
  strip_history_thinking?: boolean;
  context_window_k?: number;
  max_tokens_field?: string;
  max_tokens?: number;
  thinking_type?: string;
  reasoning_effort?: string;
}
export interface LLMModelMeta {
  model: string;
  context_k: number;
  max_output_k?: number;
  /** 권장 출력 상한(빈 값만 채우고 사용자가 바꾼 값은 덮어쓰지 않음). */
  max_tokens?: number;
  /** 권장 출력 상한 필드 이름(openai 프로토콜의 reasoning 모델은 max_completion_tokens 사용). */
  max_tokens_field?: string;
  thinking_type?: string;
  reasoning_effort?: string;
  reasoning: boolean;
  source: "meta" | "preset" | "none";
  // 자동 단계의 실제 결론(설정 페이지에 즉시 표시): vision_source의 의미는 LLMProfile과 같다.
  vision?: boolean;
  vision_source?: "profile" | "probe" | "preset" | "name" | "default";
}

/** POST /api/llm/url-hint —— Base URL 포커스 해제 시의 로컬 정규화 결론(네트워크 요청 없음). */
export interface LLMURLHint {
  normalized: string;
  changed: boolean;
  /** true=교정에 모호함이 없어 입력란에 바로 되쓸 수 있음. false=안내만 함. */
  confident: boolean;
  note?: string;
  /** 프로토콜 제안(비어 있음=강한 신호 없음). 전환은 반드시 사용자가 확인해야 한다. */
  suggested_format?: "" | "anthropic" | "openai" | "openai-responses";
  suggested_base_url?: string;
  protocol_reason?: string;
}

/** POST /api/llm/probe의 조합별 결과 한 건. */
export interface LLMProbeAttempt {
  provider: string;
  base_url: string;
  stage: "models" | "chat";
  ok: boolean;
  reachable?: boolean;
  status_code?: number;
  error_class?: string;
  error?: string;
  models_count?: number;
}

/** POST /api/llm/probe의 결론: 쓸 수 있는 조합 + 건별 결과 + 원클릭 교정 제안. */
export interface LLMProbeResult {
  ok: boolean;
  normalized: string;
  best: { provider: string; base_url: string; latency_ms: number; reply?: string };
  attempts: LLMProbeAttempt[];
  suggestion?: { provider: string; base_url: string; reason: string };
}
export interface LLMCheckResult {
  ok: boolean;
  status_class:
    | "ok"
    | "key_invalid"
    | "path_or_format"
    | "network"
    | "server_error"
    | "empty_list"
    | "missing_key"
    | "unknown";
  error_human?: string;
  error?: string;
  models?: string[];
  latency_ms?: number;
}

// ---- LLM 재시도 정책 ----
// 재시도 한 계층의 두 조절값. 둘 다 '0 = 설정 안 됨'이다:
//   attempts    0=기본 횟수 사용 | -1=이 계층의 재시도 끔 | >0=재시도 횟수
//   interval_ms 0=기본 지수 백오프 사용 | >0=이 고정 밀리초 간격 사용
export interface LLMRetryRule {
  attempts: number;
  interval_ms: number;
}

// 개별 LLM 설정이 재정의할 수 있는 세 계층(모두 '엔드포인트를 따라가는' 재시도).
export interface LLMRetryOverride {
  connect: LLMRetryRule; // 연결 수립 재시도: 연결 초기화/시간 초과/429/5xx, 스트림 시작 전
  empty: LLMRetryRule; // 빈 응답 재시도: 완료됐지만 내용이 전혀 없음(openai 형식 전용)
  stream: LLMRetryRule; // 같은 provider 안전 창 재시도: 출력을 내보내기 전에 스트림이 끊기면 재생
}

// 전역 정책 = 위 세 계층의 기본값 + 전역에만 있는 두 계층:
//   breaker 순환 회로 차단(attempts=일시적 실패가 연속 몇 번이면 차단, interval_ms=고정 쿨다운 시간)
//   intent  인텐트 다시 실행(worker가 model_error로 끝난 뒤 인텐트 전체를 다시 실행)
export interface LLMRetryPolicy extends LLMRetryOverride {
  breaker: LLMRetryRule;
  intent: LLMRetryRule;
}

// ---- LLM 순환(장애 조치) ----
// 순환 체인에서 설정 하나의 위치와 정상 여부. state:
//   ok       정상
//   degraded 연속 실패가 있지만 회로 차단 임계값에는 못 미침
//   tripped  회로 차단됨. 쿨다운 동안 건너뜀(cooldown_secs는 남은 초)
export interface LLMPoolMember {
  profile_id: string;
  name: string;
  model: string;
  format: string;
  priority: number;
  active: boolean; // 현재 활성 설정인지 여부(항상 체인의 맨 앞)
  excluded: boolean; // pool_exclude: 순환에 참여하지 않음
  has_key?: boolean;
  in_chain?: boolean; // key가 있고 (활성이거나 제외되지 않음)일 때만 순환한다
  state: "ok" | "degraded" | "tripped";
  fails: number;
  trips: number;
  cooldown_secs: number;
  last_error?: string;
  last_at?: string;
}

export interface LLMPoolStatus {
  enabled: boolean;
  bind_fallback: boolean;
  chain: LLMPoolMember[];
}

// ---- Agents ----
export interface Agent {
  id: string;
  key: string; // 내장은 goals/planner/mainagent/worker, 사용자 정의는 사용자가 정한 key
  name: string;
  description?: string;
  role: string;
  builtin: boolean;
  enabled: boolean;
  llm_profile_id?: number | null; // 바인딩된 LLM 설정. null/absent = 작업/세션/전역을 따름
  max_turns?: number; // 0 = 제한 없음
  run_seconds?: number; // worker 1회 실행의 실제 경과 시간 상한(초). 0 = 제한 없음
  web_search?: boolean; // 웹 검색 사용 여부(시스템 전역 스위치의 게이트를 받음)
  interactive_shell?: boolean; // 대화형 shell 사용 여부(영구 PTY 세션 도구군)
  local_exec?: boolean; // 로컬에서 명령 실행/파일 쓰기(Bash/Write/Edit)가 가능한지. false = 도구를 통해서만 플랫폼을 조작(예: 작업 배정)
  // P3 트리거 후 처리 정책(사용자 정의 agent에만 의미 있음)
  trigger_run_mode?: "serial" | "parallel"; // 순차 대기 / 트리거마다 세션을 하나씩 동시 실행
  trigger_merge_mode?: "by_task" | "all" | "none"; // serial 전용: 같은 작업끼리 병합 / 전부 병합 / 병합 안 함
  trigger_max_parallel?: number; // parallel 전용: agent별 동시 실행 상한. 0=제한 없음
  // 바인딩 개수(목록 API만 반환): 보이는 MCP / 보이는 Skill / 바인딩된 도구
  mcp_count?: number;
  skill_count?: number;
  tool_count?: number;
}

export interface PromptVar {
  name: string;
  description: string;
  example: string;
  source: "exploration" | "runtime" | "distilled";
}

export interface PromptVersion {
  version: number;
  ts: string;
  note: string;
  template_text: string;
}

export interface AgentDetail {
  agent: Agent;
  prompt: string;
  variables: PromptVar[];
  versions: PromptVersion[];
  visibility: { mcp: number[]; skill: string[] };
  // 바인딩할 수 있는 LLM 설정 후보('기본 모델' 드롭다운용). 현재 바인딩은 agent.llm_profile_id 참고
  llm_profiles?: { id: number; name: string; model: string; is_default: boolean }[];
  wrapup_prompt?: string; // 저장된 마무리 프롬프트(비어 있음=내장 기본값 사용)
  wrapup_default?: string; // 내장 기본 마무리 프롬프트(자리 표시/기본값 복원)
  wrapup_max_turns?: number; // 저장된 마무리 턴 수(0=내장 기본값 사용)
  wrapup_max_turns_default?: number; // 내장 기본 마무리 턴 수("0=기본 N" 안내용)
  // 작업 단위 시간 초과 마무리 문구(worker/planner 전용. task_timeout_wrapup_supported=true일 때만 이 구역을 표시)
  task_timeout_wrapup_supported?: boolean;
  task_timeout_wrapup_prompt?: string;
  task_timeout_wrapup_default?: string;
  task_timeout_wrapup_max_turns?: number;
  task_timeout_wrapup_max_turns_default?: number;
}

// ---- Agent 프롬프트 전체 경로(읽기 전용) ----
export interface PromptChainSegment {
  key: string;
  title: string;
  kind: string;
  source: string;
  source_label: string;
  editable: boolean;
  gate?: string;
  present: boolean;
  available: boolean;
  reason?: string;
  order: number;
  chars: number;
  text: string;
}

export interface PromptChainLLM {
  profile_id?: number | null;
  name: string;
  model: string;
  format: string;
  source: string;
  source_label: string;
  /**
   * 적용 중인 프롬프트의 범위:
   * - agent_override: 이 Agent의 재정의(재정의는 항상 적용)
   * - agent_disabled: 이 Agent에서 명시적으로 끔
   * - profile_default: 재정의 없음, 설정 기본값 적용
   * - profile_default_inactive: 재정의 없음, 설정 기본값은 있지만 미적용
   * - none: 재정의가 없고 설정에도 기본값이 없음
   */
  prompt_scope?: "agent_override" | "agent_disabled" | "profile_default" | "profile_default_inactive" | "none";
  prompt_mode: string;
  prompt_chars: number;
  prompt_apply_inherited: boolean;
  prompt_active: boolean;
  /** 적용 중인 프롬프트의 원문(재정의 또는 기본값)이며 체인 페이지 재정의 편집기의 시작점. 비어 있음 = 본문 없음. */
  prompt_text?: string;
  /** 설정 기본 계층(재정의 편집기의 비교 기준). */
  default_prompt_mode?: string;
  default_prompt_chars?: number;
  effort?: string;
  effort_source?: "override" | "profile" | "unset";
}

export interface PromptChainTool {
  key: string;
  description: string;
  deferred: boolean;
  gate?: string;
}

export interface PromptChainExcluded {
  key: string;
  reason: string;
}

export interface PromptChainTools {
  builtin: PromptChainTool[];
  custom: PromptChainTool[];
  traffic: PromptChainTool[];
  shell: PromptChainTool[];
  deferred_names: string[];
  excluded: PromptChainExcluded[];
  total: number;
}

export interface PromptChainMCP {
  id: number;
  name: string;
  transport: string;
  enabled: boolean;
  mode: "global" | "skill_gated" | "excluded";
  skill: string;
  health: "ok" | "failed" | "never_checked";
  last_check_at?: string;
  last_error?: string;
  tool_count: number;
  cache_stale: boolean;
  tools: { name: string; description: string }[];
}

export interface PromptChainSkill {
  name: string;
  /** 전체 설명. 한 문장 용도는 화면이 첫 의미 단위를 골라 쓰며 한 줄에서 시각적으로 생략한다. */
  description: string;
  in_index: boolean;
  /** 치트시트 블록에서의 실제 상태: 설명 있음 / 예산 소진으로 이름만 남음 / 치트시트 밖. */
  index_state: "described" | "name_only" | "absent";
  mcp_gated: string[];
}

export interface AgentPromptChain {
  agent_key: string;
  agent_kind: "builtin" | "custom";
  llm: PromptChainLLM;
  segments: PromptChainSegment[];
  tools: PromptChainTools;
  mcp: PromptChainMCP[];
  skills: PromptChainSkill[];
  totals: { segments: number; chars: number; est_tokens: number };
  warnings: string[];
  static_only: boolean;
  /** 독립 프롬프트 상한. LLM 설정 목록과 출처가 같으며 페이지는 이것으로 카운터와 사전 검증을 렌더링한다. */
  prompt_max_runes: number;
}

// ---- MCP ----
export interface MCPServer {
  id: number;
  name: string;
  transport: "stdio" | "http" | "sse";
  command?: string;
  args: string[];
  env: Record<string, string>;
  url?: string;
  enabled: boolean;
  insecure?: boolean; // http: skip TLS cert verification (self-signed servers)
  tools?: string[]; // mcp_tools_cache (names only, for the count)
  // 상태 점검(v0.4.107): last_ok가 비어 있음 = 점검한 적 없음. last_error는 마스킹됨.
  last_check_at?: string;
  last_ok?: boolean | null;
  last_error?: string;
  last_latency_ms?: number;
  tool_count?: number;
  // 도구 설명 핑거프린트(v0.9.86): 변화=업그레이드 또는 rug-pull. suspicious=설명이 주입 문구와 일치한 수.
  tools_hash?: string;
  tools_hash_at?: string;
  tools_changed?: boolean;
  tools_suspicious?: number;
}

// ---- 결정론적 회귀 검사(v0.4.119) ----
export interface FindingRegression {
  id: string;
  finding_id: string;
  task_id?: string;
  vulnclass: string;
  baseline_traffic_id?: string;
  proof_traffic_id: string;
  method: string;
  url: string;
  assertion: "status" | "token" | "diff" | string;
  expected_status: number;
  token?: string;
  created_at: string;
  last_checked_at?: string;
  last_verdict?: string;
  last_note?: string;
}

export interface FindingRegressionResponse {
  finding_id: string;
  regression: FindingRegression | null;
}

export interface FindingRegressionCheck {
  finding_id: string;
  verdict: "pass" | "fail" | "inconclusive" | "not_replayable" | string;
  note: string;
  status: number;
  matched: boolean;
  assertion: string;
  regression?: FindingRegression;
}

export interface MCPTool {
  name: string;
  description: string;
}

// ---- Skills ----
// Fields align with the agentskills.io open specification.
// description covers both "what the skill does" and "when to use it".
// SkillTags는 skill의 표준화 태그다(SKILL.md frontmatter의 tags 블록).
// cwe / attack은 MITRE 프레임워크 번호이고 class는 플랫폼 내부 분류다.
export interface SkillTags {
  cwe?: string[];
  attack?: string[];
  class?: string[];
}

export interface SkillItem {
  name: string; // unique key = directory name
  description?: string; // required per spec; covers what + when to use
  license?: string; // optional: SPDX identifier or free text
  compatibility?: string; // optional: environment requirements
  mcps?: string[]; // MCP server names this skill unlocks on load
  tags?: SkillTags; // 표준화 태그(CWE/ATT&CK/분류). 역량 매트릭스와 분류별 검색의 진입점
  files: string[]; // files in the skill directory
  // 호출 통계(skill_usage 원장). 한 번도 호출되지 않은 skill: calls=0, last_used 생략.
  calls: number;
  tasks: number; // 이것을 로드한 작업 수(chat 세션은 제외)
  usage_agents: string[]; // 이것을 로드한 agent key
  last_used?: string;
}

// SkillCall은 Skill() 호출 한 번이다(단일 skill의 최근 호출 목록).
export interface SkillCall {
  ts: string;
  agent_key: string;
  task_id: number; // 0 = 작업이 아닌 상황(대화 세션)
  session_id: string;
  args_len: number;
}

// MissingSkill은 이름이 불렸지만 존재하지 않는 skill, 즉 "쓰려 했지만 없는" 공백이다.
export interface MissingSkill {
  skill: string;
  calls: number;
  agents: string[];
  last_used?: string;
}

// ---- Tools(내장 도구 목록) ----
// key + handler live in Go; only these fields are page-editable. system tools lock
// the key and the parameter *structure* (name/type/required) — the per-param
// description/default and the agent binding are what move.
export interface Tool {
  key: string;
  system: boolean;
  description: string;
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  schema: Record<string, any>; // full JSON-Schema (object with properties)
  agents: string[]; // bound agent keys
  enabled: boolean;
  kind?: "builtin" | "shell" | "command" | "script" | "http"; // 사용자 정의 도구 유형
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  exec?: Record<string, any>; // 사용자 정의 도구 실행 규격(kind!=builtin)
  deferred?: boolean; // schema 지연(SearchExtraTools/ExecuteExtraTool)
  calls?: number; // persistent runtime invocation count (older APIs may omit it)
}

// ---- Stats ----
export interface Stats {
  assets: number;
  engine_mode: EngineMode;
  llm_configured: boolean;
  roe_enabled: boolean;
  findings_confirmed: number;
  active_task?: Partial<Task>;
}

// ---- Intercept Rules ----
export type InterceptAction = "allow" | "deny" | "ask" | "judge";
export type InterceptMatchTarget = "tool_name" | "tool_input";
export type InterceptMatchType = "string" | "regex";

export interface InterceptRule {
  id: number;
  name: string;
  enabled: boolean;
  priority: number;
  match_target: InterceptMatchTarget;
  match_type: InterceptMatchType;
  // 이 규칙이 적용되는 도구 이름 목록. 빈 배열/생략 = 도구 제한 없음. match_target=tool_input에서만 의미가 있다.
  tool_scope?: string[];
  pattern: string;
  action: InterceptAction;
  message: string;
  timeout_enabled: boolean;
  timeout_seconds: number;
  timeout_action: "deny" | "allow";
  created_at: string;
  updated_at: string;
}

// ---- Asset Intercept Rules(자산 차단: 전역 블랙리스트) ----
export type AssetInterceptKind =
  | "exact_domain"
  | "exact_ip"
  | "exact_url"
  | "fuzzy_domain"
  | "fuzzy_ip"
  | "fuzzy_url"
  | "cidr";

// action은 작업 단위 규칙에만 쓴다: block=차단(테스트 금지) allow=허용(화이트리스트).
export type AssetInterceptAction = "block" | "allow";

// 작업 단위 자산 차단/허용 규칙의 입력 항목(작업 생성, 작업 상세 편집에서 사용).
export interface AssetInterceptRuleInput {
  action: AssetInterceptAction;
  kind: AssetInterceptKind;
  pattern: string;
  note: string;
  enabled: boolean;
}

export interface AssetInterceptRule {
  id: number;
  enabled: boolean;
  action?: AssetInterceptAction; // 전역 규칙에는 이 필드가 없음(항상 차단). 작업 단위 규칙은 block/allow를 구분
  kind: AssetInterceptKind;
  pattern: string;
  note: string;
  builtin: boolean;
  created_at: string;
  updated_at: string;
}

export interface InterceptPending {
  decision_source?: "rule" | "model" | "unknown" | "";
  id: number;
  rule_id?: number;
  conversation_id?: number;
  task_id?: string;
  agent_name: string;
  tool_name: string;
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  tool_input: Record<string, any>;
  status: "pending" | "allowed" | "denied" | "timeout";
  reason: string; // 규칙 message 또는 모델 판정 이유(모델 판정에는 [모델] 접두사가 붙음)
  decided_at?: string;
  created_at: string;
}

// JudgeConfig: 모델 폴백 승인(일치하는 차단 규칙이 하나도 없을 때만 모델이 판단)의 전역 설정.
export interface JudgeConfig {
  enabled: boolean;
  profile_id: number; // 0 = 활성/기본 설정을 따름
  prompt: string; // 판정 프롬프트. 설정하지 않았으면 GET 시 백엔드가 내장 템플릿 전문을 채워 준다
  timeout_seconds: number; // 모델 호출 시간 제한
  fail_action: "allow" | "ask" | "deny"; // 모델 오류/시간 초과/해석 불가일 때의 폴백
  ask_timeout_seconds: number; // 모델이 ask로 판정해 사람에게 넘긴 뒤의 승인 대기 시간 제한
  ask_timeout_action: "allow" | "deny"; // 승인 시간 초과 후의 기본 동작
}

// JudgeUsage: 모델 폴백 승인(judge 채널)의 누적 token 사용량 + 최근 N일의 일별 시계열.
export interface JudgeDayUsage {
  date: string; // YYYY-MM-DD (UTC)
  calls: number;
  input_tokens: number;
  output_tokens: number;
}
export interface JudgeUsage {
  calls: number;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
  daily: JudgeDayUsage[];
}

export interface InterceptApprovalFilter {
  status?: InterceptPending["status"];
  decision_source?: "rule" | "model" | "unknown";
}

// InterceptApprovalRow enriches InterceptPending with conversation/task and rule context.
export interface InterceptApprovalRow extends InterceptPending {
  conv_title: string; // "" if no linked conversation
  conv_agent_key: string; // "" if no linked conversation
  rule_name: string; // "" if rule was deleted
}

// ── 자산 동기화(reNgine-ng 데이터 소스) ─────────────────────────────────────
export interface RengineProject {
  id: string;
  slug: string;
  name: string;
  description?: string;
  insert_date?: string;
}

export interface RengineScan {
  id: string;
  domain_name: string;
  scan_type?: string;
  scan_status?: number | string;
  start_scan_date?: string;
  stop_scan_date?: string;
}

// ConvTokenSummary — one conversation's token total (+ profile/date) for merging
// chat usage into the dashboard token stats. GET /api/tokens/conversations.
export interface ConvTokenSummary {
  llm_profile_id: number | null;
  created_at: string;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
}

// ---- Command recording (Bash execution history) ----
export interface CommandRecord {
  id: number;
  exploration_id: number;
  worker: string;
  tool: string;
  command: string; // raw tool input (JSON)
  output: string;
  is_error: boolean;
  created_at: string;
}

// 단일 도구의 호출 통계(/commands/stats). errors는 그중 실패한 횟수.
export interface ToolStat {
  tool: string;
  total: number;
  errors: number;
}

// ---- LLM recording ----
export interface LLMRecordItem {
  id: number;
  ts: string;
  model: string;
  profile_name: string;
  session_id: string;
  task_id: string;
  worker: string;
  latency_ms: number;
  input_tokens: number;
  output_tokens: number;
  cache_read: number;
  cache_write: number;
  status: string;
  error?: string;
}

export interface LLMRecordDetail extends LLMRecordItem {
  request_body: string;
  response_body: string;
  // provider가 실제로 주고받은 HTTP 원문: 요청은 buildBody()가 보낸 전체 body(도구
  // schema 포함), 응답은 원본 SSE 프레임. 위의 request_body/response_body는 정규화된 뷰로
  // 도구 schema와 tool_use 블록을 버린 것이다. 옛 기록은 비어 있다.
  raw_request?: string;
  raw_response?: string;
}

// One distinct task with its LLM-record count (task picker on the records page).
export interface LLMTask {
  task_id: string;
  count: number;
}

// The exact JSON sent to the review model, retained for all model verdicts.
export interface InterceptReviewInput {
  version: number;
  background?: {
    // worker_summary is retained only for immutable v2/v3 snapshots.
    source: "user_message" | "worker_summary";
    text: string;
    truncated?: boolean;
  };
  // Version 1 snapshots are immutable and remain readable in historical audits.
  task?: {
    task_id: number;
    description: string;
    goal: string;
    constraints: { id: number; kind: string; text: string; origin: string; created_at: number }[];
    truncated?: boolean;
  };
  working_directory?: string;
  worker_intent?: string;
  turn_input?: string;
  background_truncated?: boolean;
  // Legacy v1/v2 snapshots only; v3 never sends execution history.
  history?: {
    tool_use_id: string;
    tool: string;
    arguments_preview: string;
    result: string;
    status: "succeeded" | "failed";
    truncated?: boolean;
  }[];
  history_truncated?: boolean;
  correlation?: "exact" | "ambiguous" | "unavailable";
  tool_name: string;
  arguments: Record<string, unknown>;
}

// Immutable review snapshot plus separately recorded execution outcome.
export interface InterceptAudit {
  model_input?: InterceptReviewInput;
  model_input_digest?: string;
  run_id?: string;
  tool_use_id?: string;
  correlation: "exact" | "ambiguous" | "unavailable";
  input_digest: string;
  user_message: string;
  user_truncated?: boolean;
  context:
    | { kind: string; tool?: string; tool_use_id?: string; text: string; is_error?: boolean; truncated?: boolean }[]
    | null;
  context_truncated?: boolean;
  captured_at: string;
  model_fallback?: boolean;
  initial_action: "allow" | "ask" | "deny";
  initial_reason: string;
  effective_action?: "allow" | "deny";
  decision_reason?: string;
  rule_name?: string;
  config_digest?: string;
  profile_id?: number;
  execution_status: "not_started" | "not_executed" | "awaiting_result" | "succeeded" | "failed" | "unknown";
  output?: string;
  output_truncated?: boolean;
  execution_ended_at?: string;
}
export interface InterceptDetail extends InterceptApprovalRow {
  audit: InterceptAudit | null;
}

export type TrafficEvidenceRole = "baseline" | "proof" | "verification" | "supporting";
export interface TrafficEvidenceRef {
  traffic_id: string;
  role?: TrafficEvidenceRole;
  note?: string;
}
export interface TrafficEvidenceSnapshot {
  id: string;
  source_traffic_id: string;
  captured_at: number;
  url: string;
  method: string;
  status: number;
  content_type: string;
  req_head?: string;
  resp_head?: string;
  req_hash: string;
  resp_hash: string;
  req_len: number;
  resp_len: number;
}
export interface FindingTrafficBinding {
  id: string;
  finding_id: string;
  snapshot_id: string;
  role: TrafficEvidenceRole;
  note: string;
  position: number;
  created_at: string;
  snapshot: TrafficEvidenceSnapshot;
}
export interface FindingTraffic {
  finding_id: string;
  version: number;
  report_version: number;
  bindings: FindingTrafficBinding[];
}
export interface EvidenceBodyPreview {
  content: string;
  offset: number;
  total: number;
  next_offset: number;
  truncated: boolean;
  binary: boolean;
}
export interface FindingTrafficDetail {
  binding: FindingTrafficBinding;
  request: EvidenceBodyPreview;
  response: EvidenceBodyPreview;
}

/** GET /api/update/check —— 현재 버전과 GitHub 최신 정식 버전의 비교 결과. */
export interface UpdateCheck {
  /** 현재 실행 중인 버전. 개발 빌드는 "dev" 또는 접미사가 붙은 git describe 형식. */
  current: string;
  /** 실행 형태. docker에서 교체는 컨테이너의 쓰기 계층에만 적용되며 컨테이너를 다시 만들면 이미지 버전으로 돌아간다. */
  mode: "docker" | "binary";
  os: string;
  arch: string;
  repo: string;
  /** 롤백할 수 있는 이전 버전(pojun.old)이 있는지 여부. */
  has_backup: boolean;
  /** 이번 시작 때 자체 업데이트 부트스트랩의 결론(교체 실패 / 롤백됨 등). 아무 일도 없으면 비어 있다. */
  boot_notice?: string;
  rolled_back?: boolean;
  /** GitHub 조회 실패 시의 원인. 이때 아래 필드는 모두 없다. */
  error?: string;
  latest?: string;
  notes?: string;
  html_url?: string;
  published_at?: string;
  /** 현재 플랫폼에 해당하는 배포 패키지 이름과, 그 Release에 실제로 포함됐는지 여부. */
  asset?: string;
  asset_available?: boolean;
  size?: number;
  has_update?: boolean;
  /** 양쪽 버전 번호를 비교할 수 있는지. 개발 빌드는 false이며 이때 원클릭 업데이트를 비활성화한다. */
  comparable?: boolean;
  /** comparable이 false일 때의 설명. */
  reason?: string;
  /** 진행 중인 업데이트 스냅샷(페이지를 새로 고친 뒤 이것으로 SSE에 다시 붙는다. running=false일 때 phase는 staged일 수 있음). */
  update?: UpdateProgress & { running: boolean };
  /** 업데이트 전용 프록시(저장된 원래 값, 비어 있음=환경 변수/도구 설치/전역을 따름). */
  update_proxy?: string;
  /** 업데이트 경로에 지금 실제로 적용되는 값(비어 있음=직접 연결). */
  update_proxy_effective?: string;
  /** 적용값의 출처: update=전용 설정 / env=POJUN_UPDATE_PROXY / install=도구 설치 / global=전역 / direct=직접 연결. */
  update_proxy_source?: "update" | "env" | "install" | "global" | "direct" | string;
  /** 업데이트 미러 접두사 후보(저장된 원래 값, 쉼표/줄바꿈 구분. 비어 있음=내장 탐지 표만 사용). */
  update_mirrors?: string;
  /** 적용 중인 미러 목록(사용자 설정이 앞, 내장 후보가 뒤를 채움. 중복 제거 후 최대 8개). */
  update_mirrors_effective?: string[];
  /** 지난 업데이트 결과(프로세스 재시작 후에도 유지): running/staged/failed. */
  last_update?: UpdateLastRun;
}

/** 가장 최근 업데이트의 재시작 후에도 남는 기록(settings.update_last_run). */
export interface UpdateLastRun {
  from: string;
  to: string;
  status: "running" | "staged" | "failed";
  error?: string;
  at: string;
}

/** POST /api/update/proxy-test: 지정한(또는 현재 적용 중인) 프록시로 GitHub Release를 실제로 한 번 조회한다. */
export interface UpdateProxyTestResult {
  ok: boolean;
  proxy: string;
  latest?: string;
  latency_ms: number;
  error?: string;
}

/** /api/update/stream이 보내는 업데이트 진행 상황 한 건. */
export interface UpdateProgress {
  phase: "idle" | "downloading" | "verifying" | "extracting" | "staged" | "failed";
  /** 다운로드 단계에서만 의미가 있음(0-100). 나머지 단계는 -1. */
  percent: number;
  message: string;
  version?: string;
  error?: string;
}

// Original execution selected from an approval, never submitted to the reviewer.
export interface InterceptExecution {
  conversation_id: number | null;
  task_id: string | null;
  session: string;
  seq: number;
  items: Activity[];
}

// ── 호스트 환경: 도구 점검 + 원클릭 설치 ──────────────────────

/** 점검 결과 한 건. installable=false는 공식적으로 대화형 설치 프로그램만 제공한다는 뜻(예: msfconsole). */
export interface HostTool {
  id: string;
  name: string;
  bin: string;
  available: boolean;
  installable: boolean;
  purpose: string;
  install?: string;
  kind: "apt" | "github" | "pip" | "script" | "manual";
  /** 공격 표면 분류. 페이지는 이것으로 묶는다. */
  category: "network" | "dns" | "web" | "cred" | "code" | "pivot" | "oob" | "exploit" | "mobile" | "material" | "runtime" | "middleware" | "";
}

// 중국 미러 (원본): export type InstallSourcePreset = "" | "tencent" | "tuna";
export type InstallSourcePreset = "" | "kakao";

export interface HostInstallSources {
  apt: InstallSourcePreset;
  pypi: InstallSourcePreset;
}

/** 원클릭 설치를 쓸 수 있는지. 특권 도우미 pojun-hostd가 온라인인지에 달려 있다(Docker 배포에서는 온라인이 아님). */
export interface HostenvInstaller {
  available: boolean;
  reason: string;
  /** 도우미 버전. 빈 문자열=보고를 지원하지 않는 옛 버전(0.3.22 이전). */
  version?: string;
  /** 옛 도우미는 버전을 보고하지도, 스스로 교체하지도 못하므로 install.sh를 다시 실행해 부트스트랩해야 한다. */
  upgrade_required?: boolean;
  socket: string;
  proxy: string;
  sources?: HostInstallSources;
  sources_supported?: boolean;
}

export interface HostenvStatus {
  tools: HostTool[];
  deploy_mode: "docker" | "host";
  installer: HostenvInstaller;
}

/**
 * 프록시 자체 테스트 결과. ok=false는 '테스트했고 연결되지 않음'이지 API 오류가 아니다.
 * hint는 바로 실행할 수 있는 수정 제안이다(프로토콜 불일치/인증 누락/시간 초과 등).
 */
export interface ProxyCheckResult {
  ok: boolean;
  proxy: string;
  scheme?: string;
  latency_ms: number;
  status: number;
  /** 출구 IP. 트래픽이 정말 프록시를 거쳤는지 확인하는 데 쓴다. */
  exit_ip?: string;
  error?: string;
  hint?: string;
}

/** 설치 작업 한 번. log는 누적 출력이며 폴링할수록 늘어난다. */
export interface InstallJob {
  id: string;
  tool_id: string;
  tool_name: string;
  state: "queued" | "running" | "done" | "failed" | "cancelled";
  exit_code: number;
  error?: string;
  started_at: string;
  ended_at?: string;
  log: string;
}

/** 일괄 설치 결과: started 항목은 도우미 큐에 들어갔고(순차 실행), skipped 항목에는 거부 이유가 붙는다. */
export interface InstallBatchResult {
  started: { job_id: string; tool_id: string }[];
  skipped: { tool_id: string; reason: string }[];
}

/** 프록시 풀: 업스트림 프록시 하나의 영속 항목. */
export interface ProxyPoolEntry {
  url: string;
  name: string;
  enabled: boolean;
  weight: number;
}

/** 프록시 풀 런타임 상태: 회로 차단 횟수, 최근 성공/실패 시각, 회로 차단 남은 초. */
export interface ProxyPoolRunning {
  url: string;
  name: string;
  failures: number;
  weight?: number;
  last_ok?: string;
  last_fail?: string;
  break_remaining?: number;
}

export interface ProxyPoolState {
  entries: ProxyPoolEntry[];
  strategy: string;
  /** 전체 스위치: false이면 항목이 출구 선택에 참여하지 않는다(전역 프록시/직접 연결로 폴백). */
  enabled: boolean;
  running: ProxyPoolRunning[];
  /** 회로 차단되지 않은 항목 수(0 = 현재 모두 사용 불가). */
  usable?: number;
  total?: number;
  /** 출구 선택에 실제로 참여하는 항목 수(socks5 정책 필터 후). */
  effective_total?: number;
  socks5_blocked?: number;
  socks5_allowed?: boolean;
  capturing: boolean;
  /** 엄격한 출구: 풀이 설정됐지만 모두 사용 불가일 때 직접 연결로의 폴백을 금지한다(기본 켜짐). */
  strict?: boolean;
  check_target?: string;
  health_minutes?: number;
  health_cooldown?: number;
  last_check?: { at: string; target: string; count: number; ok_count: number; auto?: boolean } | null;
}

/** 취약점 정보 동기화 설정(읽을 때 자격 증명은 이미 마스킹되어 *_set 불리언만 돌려준다). */
export interface VulnIntelConfig {
  enabled: boolean;
  nvd_api_key: string;
  nvd_key_set: boolean;
  github_token: string;
  github_token_set: boolean;
  proxy: string;
  poc_enabled: boolean;
  /** FIRST EPSS 일일 점수 동기화(기본 꺼짐). 켜면 search_vulns가 EPSS로 정렬을 최적화한다. */
  epss_enabled: boolean;
  backfill_days: number;
  max_runtime_minutes: number;
  maintenance_proxy: string;
}

/** 취약점 정보 설정 저장: 자격 증명 필드를 생략=그대로 유지, "-"를 주면 지움. */
export interface VulnIntelConfigPatch {
  enabled?: boolean;
  nvd_api_key?: string;
  github_token?: string;
  proxy?: string;
  poc_enabled?: boolean;
  epss_enabled?: boolean;
  backfill_days?: number;
  max_runtime_minutes?: number;
}

export interface VulnIntelSource {
  source: string;
  last_sync_at?: string;
  cursor: string;
  total_synced: number;
  last_error: string;
  enabled: boolean;
  error_hint?: string;
  ok?: boolean;
}

export interface VulnIntelStatus {
  enabled: boolean;
  nuclei_templates_dir: string;
  sources: VulnIntelSource[];
  counts: { cves: number; kev: number; pocs: number; epss?: number; ghsa?: number };
  /** 커버리지: EPSS는 DB에 이미 있는 CVE만 갱신하므로 scored/total이 유일하게 믿을 수 있는 진행 지표다. */
  coverage?: { epss?: { scored: number; total: number; pct: number } };
  config?: VulnIntelConfig;
  sync_running?: boolean;
  sync_started_at?: number;
  /** 현재 회차의 단계 설명('취약점 정보 동기화 중(CVE / KEV / GHSA / PoC)' 등. 비어 있음 = 실행 중 아님). */
  sync_phase?: string;
  next_tick_hint?: string;
  nuclei?: {
    dir: string;
    exists: boolean;
    is_git: boolean;
    templates: number;
    updated_at?: string;
    hint: string;
  };
}

/** 콜백 수신기: 단일 세션 캡처(백엔드 listener.Session). */
export interface ListenerSession {
  id: string;
  remote: string;
  connected_at: string;
  last_active: string;
  bytes_in: number;
  /** 캡처한 앞 64KB(UTF-8 오류 허용 디코딩). 리버스 shell 초기 출력 / OOB 요청 줄 / banner. */
  preview: string;
  open: boolean;
}

/** 콜백 수신기 뷰(GET /api/listeners 행). */
export interface ListenerView {
  name: string;
  port: number;
  started_at: string;
  sessions: ListenerSession[];
}

/** 리스너 시작 응답: connect_back이 payload 콜백 주소의 유일하게 믿을 수 있는 출처다. */
export interface ListenerStartResp {
  name: string;
  port: number;
  started_at: string;
  connect_back: ConnectBack;
}

/** C2 출구 해석 결과: 대상이 어디로 연결해야 하는지는 플랫폼이 판정한다(direct/ssh 릴레이/manual 세 형태). */
export interface ConnectBack {
  mode: "direct" | "ssh" | "manual" | string;
  lhost: string;
  lport: number;
  via?: string;
}

/** C2 출구 설정(GET /api/c2/config, 비밀번호는 마스킹되어 has_pass만 반환). */
export interface C2Config {
  mode: "direct" | "ssh" | "manual" | string;
  host: string;
  ssh: string;
  key: string;
  iface: string;
  has_pass: boolean;
}

/** C2 설정 저장 본문: 필드가 undefined이면 백엔드가 그대로 두고, password에 ""를 주면 비운다. */
export interface C2ConfigPatch {
  mode?: string;
  host?: string;
  ssh?: string;
  password?: string;
  key?: string;
  iface?: string;
}

export interface ProxyPoolSubscription {
  format: "uri" | "clash" | "singbox";
  supported: string[];
  text: string;
  unsupported: number;
  invalid: number;
  /** 구독에 섞인 노드가 아닌 정보의 건수(남은 트래픽/만료일/공식 사이트 등). 이미 무시됨. */
  ignored?: number;
  note?: string;
  /** format=clash 전용: 전체 YAML(노드 자격 증명 포함, 프런트엔드는 sing-box 시작에만 사용). */
  clash_yaml?: string;
  proxies?: number;
  direct_nodes?: number;
  local_ports?: number[];
  proxy_groups?: number;
  group_names?: string[];
  proxy_providers?: number;
  /** Clash 노드: 이름과 유형만 있고 계정/주소는 없음. */
  nodes?: { name: string; type: string }[];
  /** Clash 그룹: 이름, 유형, 구성원 노드 이름(노드 관리 페이지 표시용). */
  groups?: { name: string; type: string; members?: string[] }[];
}

export interface LocalProxyCandidate {
  url: string;
  port: number;
  /** 포트가 수신 중임. ok는 그것을 거쳐 실제로 외부에 나가는 것까지 성공해야 한다. */
  listening?: boolean;
  ok: boolean;
  latency_ms: number;
  exit_ip?: string;
  error?: string;
  source: string;
}

export interface SingboxStatus {
  running: boolean;
  installed: boolean;
  port: number;
  pid: number;
  binary: string;
  config_path: string;
  log_path: string;
  started_at?: string;
  version?: string;
  last_error?: string;
  /** 설정 파일에서 실제로 적용되는 출구(rules MATCH에서 역추론). */
  outbound?: string;
  /** group/node/load-balance/url-test/fallback */
  mode?: string;
  /** 출구 그룹에 포함된 노드 이름(노드를 직접 지정했으면 하나). */
  nodes?: string[];
  /** 이번에 시작한 external-controller 포트(루프백에만 바인딩, 노드 속도 측정용). */
  controller_port?: number;
}

export interface SSHProvider {
  id: number;
  name: string;
  host: string;
  port: number;
  user: string;
  credential_id?: number;
  created_at?: string;
  status?: string;
  socks_addr?: string;
  started_at?: string;
}



// ---- Agent × LLM 설정의 effort 재정의 ----
export interface AgentEffortProfile {
  profile_id: number;
  name: string;
  format: string;
  model: string;
  is_default: boolean;
  has_key: boolean;
  profile_effort: string;
  effort: string;
  source: "override" | "profile" | "unset";
  updated_at?: string;
}

export interface AgentEffortOverrides {
  agent_key: string;
  overrides: { profile_id: number; reasoning_effort: string; updated_at?: string }[];
  profiles: AgentEffortProfile[];
}

// ---- LLM 라우팅 투영(읽기 전용) ----
export type LLMRouteAvailability = "ok" | "missing_key" | "invalid_config";

export interface LLMRouteProfile {
  id: number;
  name: string;
  format: string;
  model: string;
  priority: number;
  pool_exclude: boolean;
  has_key: boolean;
  availability: LLMRouteAvailability;
  availability_reason?: string;
  effort?: string;
  effort_source?: "override" | "profile" | "unset";
}

export interface LLMRouteLayer {
  layer: "pin" | "agent_binding" | "task_chain" | "global_profile" | "environment";
  applies_to?: string;
  hit: boolean;
  profile?: LLMRouteProfile;
  reason?: string;
}

export interface LLMRouteChainEntry {
  profile_id: number;
  position: number;
  status: string;
  is_cursor: boolean;
  last_error?: string;
  exhausted_at?: string;
  profile?: LLMRouteProfile;
}

export interface LLMRoutePool {
  enabled: boolean;
  bind_fallback: boolean;
  order: string;
  wraps: string;
  members: LLMPoolMember[];
  note: string;
}

export interface LLMRoutePolicy {
  trigger: string;
  does_not_trigger: string;
  advance_rule: string;
  same_provider_retry: string;
  pool_selection: string;
}

export interface LLMRouteTransition {
  id: number;
  task_id: string;
  created_at: string;
  kind: string;
  mode: "automatic" | "manual" | "exhausted" | string;
  reason?: string;
  summary?: string;
  is_error: boolean;
  previous?: LLMAuditProfile;
  next?: LLMAuditProfile;
}

export interface LLMRouteHistory {
  scope: "task" | "recent_tasks" | string;
  state: "ok" | "no_records" | "error";
  error?: string;
  items: LLMRouteTransition[];
  has_more: boolean;
  earliest_cursor?: number;
  snapshot_cursor?: number;
  retention_note?: string;
}

export interface LLMRouteRole {
  agent_key: string;
  source: string;
  available: boolean;
  availability?: LLMRouteAvailability;
  reason?: string;
  profile_id?: number;
  name?: string;
  format?: string;
  model?: string;
  effort?: string;
  effort_source?: "override" | "profile" | "unset";
}

export interface LLMRouteTaskRef {
  id: string;
  name?: string;
  status?: string;
  created_at?: number;
  failover_state?: string;
  failover_reason?: string;
}

export interface LLMRouteLastUsed {
  worker: string;
  profile_name?: string;
  model?: string;
  status?: string;
  at?: string;
}

export interface AgentLLMRoute {
  scope: "task" | "static" | string;
  agent: { key: string; name: string; kind: string; binding: number | null };
  task?: LLMRouteTaskRef;
  precedence: LLMRouteLayer[];
  roles: Record<string, LLMRouteRole>;
  chain: LLMRouteChainEntry[];
  active_profile_id?: number;
  failover_state?: string;
  failover_reason?: string;
  pool: LLMRoutePool;
  failover_policy: LLMRoutePolicy;
  history: LLMRouteHistory;
  /** llm_usage 기록에서 얻은 "가장 최근 실제 사용". 작업 보기이고 그 레인에 기록이 있을 때만 존재한다. */
  last_used?: LLMRouteLastUsed;
  /** last_used의 경계 설명(백엔드가 생성, 프런트엔드는 그대로 표시). */
  history_note?: string;
  tasks: LLMRouteTaskRef[];
  observed_at: string;
  warnings: string[];
}

// ---- 내장 HTTPS와 인증서 관리 ----
export type TLSMode = "off" | "selfsigned" | "import" | "acme";

export interface TLSACMEConfig {
  identifiers: string[];
  email: string;
  staging: boolean;
  /** http-01 | tls-alpn-01 */
  challenge: string;
  http_addr: string;
  tls_addr: string;
}

export interface MFAStatus {
  enabled: boolean;
  bound_at?: string;
  recovery_codes_remaining: number;
}

export interface AdminHardening {
  path_prefix_enabled: boolean;
  path_prefix: string;
  host_allow_enabled: boolean;
  host_allowlist: string;
  /** 이번 요청의 유효 Host(포트 제거/소문자). 스스로 잠기는 상황을 알리는 데 쓴다. */
  current_host?: string;
  /** 접두사가 이미 런타임에 적용됐는지(꺼져 있으면 false). */
  prefix_effective?: boolean;
}

export interface MFAStatus {
  enabled: boolean;
  bound_at?: string;
  recovery_codes_remaining: number;
}

export interface AdminHardening {
  path_prefix_enabled: boolean;
  path_prefix: string;
  host_allow_enabled: boolean;
  host_allowlist: string;
  /** 이번 요청의 유효 Host(포트 제거/소문자). 스스로 잠기는 상황을 알리는 데 쓴다. */
  current_host?: string;
  /** 접두사가 이미 런타임에 적용됐는지(꺼져 있으면 false). */
  prefix_effective?: boolean;
}


export interface StatusBar {
  available: boolean;
  cpu_percent: number;
  mem_used: number; // bytes
  mem_total: number; // bytes
  disk_used_percent: number;
  uptime_seconds: number;
  sampled_at: string;
}

export interface EgressStatus {
  capture: boolean;
  strict: boolean;
  source: "recording" | "pool" | "global" | "strict-block" | "recording-unavailable" | "direct";
  proxy?: string;
  ready: boolean;
  blocked: boolean;
  reason?: string;
  ca_ready: boolean;
  pool_available: number;
  /** 대상 요청이 실제로 직접 연결됨(기록/풀/전역에 해당하지 않고 strict에도 막히지 않음). */
  direct?: boolean;
  /** 풀이나 전역/업스트림 프록시가 설정됐는데도 이번에는 여전히 직접 연결됨. 조용한 유출 신호. */
  leaking?: boolean;
}


export interface TLSSettings {
  mode: TLSMode;
  https_addr: string;
  hsts: boolean;
  self_signed_sans: string[];
  firewall_auto: boolean;
  acme: TLSACMEConfig;
}

export interface TLSCertInfo {
  subject: string;
  issuer: string;
  sans: string[];
  not_before: string;
  not_after: string;
  /** selfsigned | import | acme | file */
  source: string;
}

export interface TLSACMEStatus {
  running: boolean;
  last_error?: string;
  next_renew?: string;
  identifiers?: string[];
  email?: string;
  staging?: boolean;
  challenge?: string;
}

export interface TLSStatus {
  mode: TLSMode;
  https_addr: string;
  cert?: TLSCertInfo;
  ca_available: boolean;
  last_error?: string;
  needs_restart: boolean;
  acme: TLSACMEStatus;
}

export interface TLSFirewallStatus {
  available: boolean;
  backend?: string;
  active?: boolean;
  hint?: string;
  error?: string;
  leases?: { id: string; port: number; proto: string; backend: string; expires_at: string }[];
}

export interface TLSStatusResp {
  status: TLSStatus;
  settings: TLSSettings;
  /** 현재 프로세스가 정말 TLS로 수신 중인지 여부. */
  active: boolean;
  /** 현재 프로세스가 실제로 수신하는 주소(설정과 다르면 재시작 필요). */
  active_addr?: string;
  /** 설정 테이블에 수신 주소를 저장한 적이 있는지. false이면 시작 인자 -addr가 기준. */
  addr_saved?: boolean;
  listen_addr: string;
  urls: string[];
  firewall: TLSFirewallStatus;
  /** 컨테이너 배포(/.dockerenv 존재): 수신 포트를 바꾸면 compose ports도 맞춰야 한다. */
  containerized?: boolean;
}

// ---- 지식 베이스(KB v2) ----
// 지식 항목은 기본이 draft이며 approved만 agent의 기본 검색에 들어간다. quality_score는 휴리스틱
// 품질 점수(0..1)로 정렬에 소폭 가중할 때만 쓴다. products/vuln_classes/platforms/cve_ids는
// 검색 facets이며 옛 항목은 비어 있을 수 있다.
export interface KnowledgeEntry {
  id: number;
  title: string;
  description: string;
  detail: string;
  commands: string[];
  tags: string[];
  layer: string;
  origin: string;
  status: string;
  confidence: string;
  source: string;
  task_id?: number;
  finding_id?: number;
  uses: number;
  last_used_at?: string;
  created_by: string;
  created_at: string;
  updated_at: string;
  quality_score?: number;
  products?: string[];
  vuln_classes?: string[];
  platforms?: string[];
  cve_ids?: string[];
  license?: string;
  verified_at?: string;
}

export interface KnowledgeEntryInput {
  title?: string;
  description?: string;
  detail?: string;
  commands?: string[];
  tags?: string[];
  layer?: string;
  status?: string;
  confidence?: string;
  source?: string;
  products?: string[];
  vuln_classes?: string[];
  platforms?: string[];
  cve_ids?: string[];
  license?: string;
}

export interface KnowledgeFacet {
  value: string;
  count: number;
}

export interface KnowledgeFacets {
  products: KnowledgeFacet[];
  vuln_classes: KnowledgeFacet[];
  platforms: KnowledgeFacet[];
  cve_ids: KnowledgeFacet[];
}

export interface KnowledgeRetrievalStats {
  days: number;
  total: number;
  zero_result: number;
  zero_result_rate: number;
  p95_latency_ms: number;
  actors: number;
  attributed_rate: number;
}

/** 리소스 자동 적응(GET/PUT /api/resource). */
export interface ResourceCapacity {
  cpu_cores: number;
  mem_total: number;
  mem_available: number;
  mem_current: number;
  disk_total: number;
  disk_free: number;
  load1: number;
  cgroup_v2: boolean;
  in_container: boolean;
  mem_from_cgroup?: boolean;
  cpu_from_cgroup?: boolean;
  warnings?: string[];
  detected_at?: string;
}

export interface ResourcePlan {
  enabled: boolean;
  mode: "auto" | "manual" | string;
  workers: number;
  task_concurrency: number;
  max_jobs: number;
  job_max_per_task: number;
  job_memory_mb: number;
  job_cpu_percent: number;
  job_runtime_s: number;
  scanner_scale: number;
  gomemlimit_mb: number;
  gomaxprocs: number;
  cracker_workload: number;
  cracker_runtime_s: number;
  reasons?: string[];
  generated_at?: string;
}

export interface ResourceManual {
  workers?: number;
  max_jobs?: number;
  job_max_per_task?: number;
  job_memory_mb?: number;
  job_cpu_percent?: number;
  scanner_scale?: number;
  gomemlimit_mb?: number;
  gomaxprocs?: number;
  cracker_workload?: number;
  cracker_runtime_s?: number;
}

export interface ResourceSettings {
  auto_tune: boolean;
  mode: "auto" | "manual";
  threshold_high: number;
  threshold_critical: number;
  auto_pause_scans: boolean;
  manual: ResourceManual;
}

/** 적용값: 계획과 분리한다. 명시적 workers / 작업 동시 실행 설정이 계획보다 우선하기 때문이다. */
export interface ResourceEffective {
  workers?: number;
  task_concurrency_enabled?: boolean;
  task_concurrency_limit?: number;
  job_gate?: boolean;
  scanner_scale?: number;
  gomaxprocs?: number;
  gomemlimit_mb?: number;
}

export interface ResourceStatus {
  capacity: ResourceCapacity;
  plan: ResourcePlan;
  initialized: boolean;
  settings: ResourceSettings;
  effective?: ResourceEffective;
  usage: {
    mem_current: number;
    mem_total: number;
    load1: number;
    cgroup_v2: boolean;
    container: boolean;
  };
  generated_at?: string;
}

/** 네이티브 C2 리스너(GET /api/c2n/listeners 행). path_token은 생성 응답에만 나온다. */
export interface C2NativeListener {
  id: number;
  task_id: number;
  name: string;
  kind: string;
  bind_host: string;
  port: number;
  path_token?: string;
  base_url: string;
  status: string; // running / stopped / error
  created_at?: string;
  updated_at?: string;
}

/** 네이티브 C2 세션(GET /api/c2n/sessions 행). pending=승인 대기, rejected=종료 상태. */
export interface C2NativeSession {
  id: number;
  listener_id: number;
  session_id: string;
  host: string;
  username: string;
  os: string;
  arch: string;
  pid: number;
  remote_addr: string;
  status: "pending" | "online" | "offline" | "rejected" | string;
  first_seen: string;
  last_seen: string;
}

/** 네이티브 C2 작업(GET /api/c2n/sessions/{id}/tasks 행). */
export interface C2NativeTask {
  id: number;
  session_id: number;
  command: string;
  status: "pending" | "delivered" | "running" | "done" | "failed" | "cancelled" | string;
  approval_status: "approved" | "required" | "rejected" | string;
  output?: string;
  output_truncated?: boolean;
  error?: string;
  created_at: string;
  started_at?: string;
  finished_at?: string;
}

/** 네이티브 C2 이벤트(GET /api/c2n/events 행). */
export interface C2NativeEvent {
  id: number;
  listener_id?: number;
  session_id?: number;
  level: string;
  category: string;
  message: string;
  created_at: string;
}

/** Payload Lab 템플릿(GET /api/payload-lab/templates 행). */
export interface PayloadTemplate {
  id: string;
  name: string;
  language: string;
  ext: string;
  description: string;
  params: string[];
}

/** Payload Lab 자체 점검 발견(level: info | warn | high). */
export interface PayloadFinding {
  level: string;
  rule: string;
  message: string;
  line?: number;
}

export interface PayloadScanResult {
  findings: PayloadFinding[];
  clean: boolean;
}

/** Payload Lab 빌드 결과(POST /api/payload-lab/build의 result). */
export interface PayloadBuildResult {
  source: string;
  sha256: string;
  size: number;
  template: string;
  language: string;
  ext: string;
  encoders: string[];
  scan: PayloadScanResult;
  params: Record<string, string>;
}

/** Payload Lab 빌드 이력 행(GET /api/payload-lab/builds 행). */
export interface PayloadBuildRow {
  id: number;
  task_id: number;
  template: string;
  language: string;
  encoders?: string[];
  sha256: string;
  size: number;
  path: string;
  created_by: string;
  created_at: string;
// ─── LLM 할당량 카드(v0.11 이식) ───
}
export interface LLMQuotaWindow {
  key: string;
  label: string;
  // 사용한 비율(0–100). 카드는 '남음 = 100 - utilization'으로 표시한다.
  utilization: number;
  resets_at?: string;
  used_value_usd?: number;
  limit_value_usd?: number;
}

export interface LLMQuotaBalance {
  remaining?: number;
  used?: number;
  total?: number;
  unit?: string;
}

export interface LLMQuotaSnapshot {
  plan?: string;
  windows?: LLMQuotaWindow[];
  balance?: LLMQuotaBalance;
}

export interface LLMQuotaLocalWindow {
  calls: number;
  tokens: number;
  cost_usd: number;
  cost_known: boolean;
}

export interface LLMQuotaView {
  profile_id: number;
  profile_name: string;
  template: string;
  detected_template: string;
  template_explicit: boolean;
  enabled: boolean;
  interval_minutes: number;
  account_id?: string;
  credential_hint?: string;
  status: "" | "ok" | "error" | "no_plan" | "disabled";
  error?: string;
  snapshot?: LLMQuotaSnapshot | null;
  fetched_at?: string;
  local_5h: LLMQuotaLocalWindow;
  local_7d: LLMQuotaLocalWindow;
}

export interface LLMQuotaTemplateMeta {
  id: string;
  label: string;
  needs_credential: boolean;
  credential_label?: string;
  needs_account_id: boolean;
  account_id_label?: string;
  auto_detect: boolean;
  show_balance: boolean;
  uses_profile_api_key: boolean;
  credential_required: boolean;
}

export interface LLMQuotasResponse {
  quotas: LLMQuotaView[];
  templates: LLMQuotaTemplateMeta[];
}


// ---- WebShell 대장(S2) ----
export interface WebShellRow {
  id: number;
  task_id: number;
  asset_id?: number;
  name: string;
  url: string;
  method: string;
  encoding: string;
  kind?: string;
  host?: string;
  os?: string;
  privilege?: string;
  path?: string;
  note?: string;
  finding_id?: number;
  source?: string;
  authorized: boolean;
  created_at?: string;
  updated_at?: string;
  last_used_at?: string;
  last_checked_at?: string;
  last_error?: string;
  last_status?: number;
}
export interface WebShellStats {
  alive: number;
  dead: number;
  unchecked: number;
  by_task: Record<string, number>;
}
