// Package db is the PostgreSQL data source for POJUN (옛 graph 단일 파일 SQLite를 대체).
// 연결을 열고, schema를 적용하고, 내장 agent와 변수 목록을 seed한다.
package db

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/chu0119/pojun/config"
	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib" // pgx database/sql driver ("pgx")
)

//go:embed schema.sql
var schemaSQL string

const schemaMigrationLockKey int64 = 7337741001

// maxOpenConns는 연결 풀 상한이며 Open의 설명을 참고. PostgreSQL 기본
// max_connections=100보다 훨씬 작고, 동시에 애플리케이션의 중첩 연결 획득 깊이보다 훨씬 크다(시작 시 schema
// advisory lock은 연결 하나를 잡은 채 seedBuiltins가 다른 연결을 얻게 한다). 따라서 자기 교착이 없다.
const maxOpenConns = 32

var schemaDeadlockRetryDelays = [...]time.Duration{
	100 * time.Millisecond,
	250 * time.Millisecond,
	500 * time.Millisecond,
	time.Second,
}

type schemaExecer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func isPostgresDeadlock(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "40P01"
}

func applySchemaWithRetry(ctx context.Context, execer schemaExecer, sleep func(time.Duration)) error {
	for attempt := 0; ; attempt++ {
		if _, err := execer.ExecContext(ctx, schemaSQL); err != nil {
			if !isPostgresDeadlock(err) || attempt >= len(schemaDeadlockRetryDelays) {
				return err
			}
			sleep(schemaDeadlockRetryDelays[attempt])
			continue
		}
		return nil
	}
}

// withSchemaMigrationLock pins the session-level lock to one checked-out
// connection. Running pg_advisory_lock through *sql.DB is incorrect because a
// later schema or unlock call may use a different pooled PostgreSQL session.
func withSchemaMigrationLock(ctx context.Context, sqlDB *sql.DB, action func(*sql.Conn) error) (err error) {
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, schemaMigrationLockKey); err != nil {
		return fmt.Errorf("advisory lock: %w", err)
	}
	defer func() {
		if _, unlockErr := conn.ExecContext(context.Background(), `SELECT pg_advisory_unlock($1)`, schemaMigrationLockKey); unlockErr != nil && err == nil {
			err = fmt.Errorf("advisory unlock: %w", unlockErr)
		}
	}()
	return action(conn)
}

// coordinateWithSchemaMigration makes long, multi-table archive transactions
// mutually exclusive with startup DDL while allowing ordinary runtime queries
// to continue normally.
func coordinateWithSchemaMigration(tx *sql.Tx) error {
	if _, err := tx.Exec(`SELECT pg_advisory_xact_lock($1)`, schemaMigrationLockKey); err != nil {
		return fmt.Errorf("coordinate with schema migration: %w", err)
	}
	return nil
}

// DSN resolves the PostgreSQL connection string and reports where it came from.
// Precedence: env POJUN_PG_DSN > config file (config.json). There is no
// built-in default — it errors if neither source is configured.
func DSN() (dsn, source string, err error) {
	return config.PostgresDSN()
}

// TestDSN은 *_test.go 전용이다(엔지니어링 검토 PJ-001 개선): DSN과의 유일한 차이는 **config.json을
// 절대 읽지 않는다**는 점이다. 운영 업무 설정을 테스트가 조용히 재사용하면 안 된다. 테스트 코드는 모두 이 경로를 쓰며,
// 우선순위는 POJUN_TEST_PG_DSN > POJUN_PG_DSN이다.
func TestDSN() (dsn, source string, err error) {
	return config.TestPostgresDSN()
}

// DB wraps the shared *sql.DB. PG handles its own connection pool + concurrency
// (MVCC), so unlike the old SQLite store there is no process-wide write mutex.
type DB struct {
	*sql.DB
	// scopeAutoApprove는 scope_auto_approve 정책(off/covered/all)의 런타임 provider다.
	// nil = off(S1 수동 승인). SetScopeAutoApprove로 주입하며 Assets()가 파생하는
	// AssetStore도 함께 상속한다(Assets는 매번 새 인스턴스를 반환하므로 필드를 DB 계층에 두어야 전역으로 적용된다).
	scopeAutoApprove func() string
}

// SetScopeAutoApprove는 정책 provider를 주입한다. server가 시작할 때 한 번 호출한다.
func (d *DB) SetScopeAutoApprove(fn func() string) { d.scopeAutoApprove = fn }

// ensureDatabase connects to the postgres system database and creates the target
// database if it does not exist. dsn must be a postgres:// URL.
func ensureDatabase(dsn string) error {
	u, err := url.Parse(dsn)
	if err != nil {
		return nil // unparseable DSN — let the normal Open fail with a clear error
	}
	dbName := strings.TrimPrefix(u.Path, "/")
	if dbName == "" || dbName == "postgres" {
		return nil
	}
	// connect to the postgres maintenance database instead
	adminDSN := *u
	adminDSN.Path = "/postgres"
	admin, err := sql.Open("pgx", adminDSN.String())
	if err != nil {
		return nil // best-effort; let Open surface the real error
	}
	defer admin.Close()
	if err := admin.Ping(); err != nil {
		return nil
	}
	var exists bool
	_ = admin.QueryRow(`SELECT true FROM pg_database WHERE datname=$1`, dbName).Scan(&exists)
	if !exists {
		if _, err := admin.Exec(`CREATE DATABASE "` + dbName + `"`); err != nil {
			return fmt.Errorf("create database %q: %w", dbName, err)
		}
	}
	return nil
}

// Open connects, applies the schema (idempotent), and seeds builtin rows.
func Open(dsn string) (*DB, error) {
	if err := ensureDatabase(dsn); err != nil {
		return nil, err
	}
	sqlDB, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, err
	}
	// database/sql은 기본적으로 연결 수를 제한하지 않는다: 풀에 유휴 연결이 없으면 무조건 새로 만들어
	// PostgreSQL의 max_connections(기본 100)까지 밀어붙인 뒤에야 거부당한다. 그래서 피크 때의 질의는
	// `FATAL: sorry, too many clients already` 같은 **오류**를 받는다. 상한을 두면 초과 질의는
	// 유휴 연결을 기다리게 되어, 같은 부하에서 오류 대신 느려질 뿐이며 호출자가 "못 읽음"과 "없음"을
	// 구분할 필요도 없다. maxOpenConns는 psql / reset-password.sh와 함께 떠 있을 수 있는 다른 인스턴스를 위해
	// 여유를 남겨야 한다. max_connections를 낮췄다면 여기도 따라 낮춰야 한다.
	sqlDB.SetMaxOpenConns(maxOpenConns)
	sqlDB.SetMaxIdleConns(maxOpenConns)
	sqlDB.SetConnMaxLifetime(30 * time.Minute)
	sqlDB.SetConnMaxIdleTime(5 * time.Minute)
	if err := sqlDB.Ping(); err != nil {
		sqlDB.Close()
		return nil, fmt.Errorf("ping postgres (%s): %w", config.Redact(dsn), err)
	}
	d := &DB{DB: sqlDB}
	// pgx runs multi-statement Exec via the simple protocol when there are no args.
	// Keep the dedicated lock connection checked out until both DDL and seeding
	// finish so concurrent application instances cannot initialize out of order.
	err = withSchemaMigrationLock(context.Background(), sqlDB, func(conn *sql.Conn) error {
		if err := applySchemaWithRetry(context.Background(), conn, time.Sleep); err != nil {
			return fmt.Errorf("apply schema: %w", err)
		}
		if err := d.seedBuiltins(); err != nil {
			return fmt.Errorf("seed builtins: %w", err)
		}
		return nil
	})
	if err != nil {
		sqlDB.Close()
		return nil, err
	}
	return d, nil
}

// OpenReadOnly opens an existing database without applying schema or seeding
// builtins. Offline reporting/eval tools must not mutate the target deployment;
// callers that need initialization keep using Open.
func OpenReadOnly(dsn string) (*DB, error) {
	sqlDB, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, err
	}
	sqlDB.SetMaxOpenConns(4)
	sqlDB.SetMaxIdleConns(4)
	sqlDB.SetConnMaxLifetime(30 * time.Minute)
	if err := sqlDB.Ping(); err != nil {
		sqlDB.Close()
		return nil, fmt.Errorf("ping postgres (%s): %w", config.Redact(dsn), err)
	}
	return &DB{DB: sqlDB}, nil
}

// builtinAgent describes one of the fixed agents and its prompt-variable catalog.
type builtinAgent struct {
	key, name, role, desc string
	vars                  []promptVar
	interactiveShell      bool // 행을 만들 때의 기본 대화형 shell 스위치. ON CONFLICT는 사용자가 이후 수동으로 바꾼 스위치를 덮어쓰지 않는다
	runSeconds            *int // 행을 만들 때의 단일 run 벽시계 상한(초). nil=시드 기본값(1200) 사용, 0=시간 제한 없음
}

type promptVar struct{ name, desc, example, source string }

// intp는 v의 포인터를 반환하며 builtinAgent의 선택 필드(runSeconds 등)에 값을 명시할 때 쓴다.
func intp(v int) *int { return &v }

// builtinAgents mirrors docs §5(a). 내장 도구는 DB에 넣지 않으며 여기서는 agent + 변수 목록만 seed한다.
// 참고: planner/worker/mainagent/auto의 대화형 shell 기본값은 아래 interactive_shell_default_v1
// 블록에서 일괄 true로 설정한다(이후 toggle은 존중). 여기의 interactiveShell은 「생성 즉시 기본 켜짐」이 필요한 새 agent에만 준다.
var builtinAgents = []builtinAgent{
	{"goals", "Goal Breakdown", "goals", "Breaks a pentest task goal into independent, verifiable sub-goals.", []promptVar{
		{"EngagementDescription", "Task description (target/background)", "Test the example.com site", "exploration"},
		// Now는 전역 runtime 변수(server.globalPromptVars 참고)이므로 각 agent 목록에서
		// 다시 정의하지 않는다. 그러지 않으면 withGlobalVars가 덧붙일 때 전역 항목과 이름이 겹친다.
	}, false, nil},
	{"planner", "Planner", "planner", "Reads the situation and evaluates goals; adds exploration intents only for genuinely uncovered directions (one planning loop per task).", []promptVar{
		{"Goal", "Overall task goal", "Gain admin access on example.com", "exploration"},
		{"AssetSummary", "Asset count/type summary (optional)", "domain:3 ip:5 site:2", "distilled"},
	}, false, nil},
	{"mainagent", "Main", "main", "Human interface: watches progress and turns human intent into hints or high-priority intents.", []promptVar{
		{"Goal", "Current task goal", "Gain admin access on example.com", "exploration"},
		{"AssetSummary", "Opening situation summary (optional)", "domain:3 ip:5", "distilled"},
		{"FindingsSummary", "Confirmed-findings summary (optional)", "high:1 medium:2", "distilled"},
	}, false, nil},
	{"worker", "Worker", "worker", "Claims one intent and executes it, writing discovered facts/findings back to the knowledge graph, then stops.", []promptVar{
		{"ProxyAddr", "Recorded proxy address (drives conditional copy)", "127.0.0.1:8080", "runtime"},
		{"WorkerName", "Worker self-identifier (optional)", "worker-1", "runtime"},
	}, false, nil},
	// Auto: 내장 「플랫폼 조작」 agent. 침투 편성 루프에 참여하지 않고 대화 화면에서 구동하며 도구로 플랫폼을 조작한다.
	{"auto", "Auto", "assistant", "Platform operations assistant: manages tasks (create/view/pause/hint) and assets via tools; can create/edit skills, custom tools, and MCP servers.", nil, false, nil},
	// 침투 테스트: 내장 「독립 침투」 agent. 대화 화면에서 구동하며 혼자 정찰부터 마무리까지 전체 침투 체인을 수행하고 스스로 계획, 실행, 검증한다. 대화형 shell은 기본으로 켜져 있다.
	{"pentest", "Pentest", "assistant", "Standalone pentest agent: runs the full chain recon → attack surface → exploitation → verification → wrap-up alone — plans, executes, and adversarially verifies itself.", nil, true, intp(0)},
	// 계획 교정(S2): 작업에 바인딩된 대화로, 읽기 전용 상황 + 우선순위 조정/일시 중지·재개/교정 종료만 하며
	// 인텐트는 만들지 않는다(planner만이 인텐트의 작성자다). 대화 화면 선택기는 key로 걸러 낸다.
	{"planreview", "Plan Review", "assistant", "Task-level plan correction: reads the situation, adjusts priorities, pauses/resumes pending intents, corrects or terminates running intents, and hands new directions to the planner as proposals.", nil, false, nil},
	// AI 환경 복구(issue #104): 호스트 환경 화면에서 원클릭으로 실행하며, 점검 결과를 읽고 빠진 도구를 일괄 설치하고
	// 진행 상황을 읽어 실패 원인을 보고한다. 도구는 hostenv 3개뿐이다(shell/파일/네트워크 없음).
	// 대화 화면 선택기는 key로 걸러 낸다.
	{"hostfix", "Env Fix", "assistant", "Host-environment repair assistant: reads health-check results, batch-installs missing tools, confirms results, and explains failures.", nil, false, nil},
}

// seedBuiltins inserts the fixed built-in agents and their variable catalog (idempotent).
func (d *DB) seedBuiltins() error {
	for _, a := range builtinAgents {
		var agentID int64
		err := d.QueryRow(`
INSERT INTO agents(key, name, description, role, builtin, enabled, interactive_shell, run_seconds)
VALUES ($1, $2, NULLIF($3,''), $4, true, true, $5, COALESCE($6, 1200))
ON CONFLICT (key) DO UPDATE SET name = EXCLUDED.name, description = EXCLUDED.description
RETURNING id`, a.key, a.name, a.desc, a.role, a.interactiveShell, a.runSeconds).Scan(&agentID)
		if err != nil {
			return fmt.Errorf("agent %s: %w", a.key, err)
		}
		for _, v := range a.vars {
			if _, err := d.Exec(`
INSERT INTO agent_prompt_vars(agent_id, var_name, description, example, source)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (agent_id, var_name) DO UPDATE
  SET description = EXCLUDED.description, example = EXCLUDED.example, source = EXCLUDED.source`,
				agentID, v.name, v.desc, v.example, v.source); err != nil {
				return fmt.Errorf("agent %s var %s: %w", a.key, v.name, err)
			}
		}
	}
	// Drop catalog entries for variables that were renamed, so the white-list no
	// longer advertises a name templates can't resolve (EngagementTitle→Description).
	// 'Now'를 각 agent 목록에서 전역 runtime 변수로 올린 뒤, 옛 DB의 goals에 'Now'가 남아
	// 전역 항목과 이름이 겹쳤다(프런트엔드 변수 목록의 key 중복). 함께 지운다.
	if _, err := d.Exec(`DELETE FROM agent_prompt_vars WHERE var_name IN ('EngagementTitle', 'CoverageGaps', 'Now')`); err != nil {
		return fmt.Errorf("cleanup renamed vars: %w", err)
	}
	// Default-on interactive_shell for the runtime agents (planner/worker/mainagent/auto)
	// ONCE — respects a later user toggle-off (guarded by a settings flag). goals(one-shot
	// decomposer) stays off. Runs after the column exists (schema applied before seed).
	if v, _, _ := d.GetSetting("interactive_shell_default_v1"); v != "true" {
		if _, err := d.Exec(`UPDATE agents SET interactive_shell=true WHERE key IN ('planner','worker','mainagent','auto')`); err != nil {
			return fmt.Errorf("seed interactive_shell defaults: %w", err)
		}
		_ = d.SetSetting("interactive_shell_default_v1", "true")
	}
	// Auto는 본래 「플랫폼 조작 도우미」다: 침투 요청은 spawn_task로 작업으로 만들어야 하며 직접
	// Bash/Write로 머신에서 돌리면 안 된다. Bash를 주면 모델은 거의 반드시 직접 손을 댄다(실측: 작업을 맡기자 Auto가
	// Python 스캐너를 직접 작성해 10.10.0.0/16을 훑고 작업은 하나도 만들지 않았다). 그래서 로컬 실행을 기본으로 끈다.
	// 일회성 + flag 가드: 사용자가 나중에 다시 켜도 재시작 때 강제로 꺼지지 않는다.
	if v, _, _ := d.GetSetting("local_exec_default_v1"); v != "true" {
		if _, err := d.Exec(`UPDATE agents SET local_exec=false WHERE key='auto'`); err != nil {
			return fmt.Errorf("seed local_exec defaults: %w", err)
		}
		_ = d.SetSetting("local_exec_default_v1", "true")
	}
	// Seed the built-in browser (Playwright) MCP once — DISABLED by default (用户
	// 需要时自行启用), no proxy by default. The traffic-capture toggle injects/strips
	// the recording proxy + CA at runtime (server.Manager.syncBrowserMCPProxy).
	// Insert only if absent so we never clobber user edits (args/env/enabled/
	// visibility) on restart.
	if _, err := d.Exec(`
INSERT INTO mcp_servers(name, transport, command, args, env, enabled)
VALUES ('browser', 'stdio', 'npx', $1, '{}', false)
ON CONFLICT (name) DO NOTHING`,
		`["@playwright/mcp","--headless"]`); err != nil {
		return fmt.Errorf("seed browser mcp: %w", err)
	}
	// NOTE: the placeholder reNgine data-source entry (empty URL + empty Authorization,
	// disabled) is seeded directly in schema.sql §F so a raw `psql < schema.sql` init
	// also gets it. schema.sql is Exec'd on every startup, so it stays idempotent.
	if err := d.seedBuiltinSkillVisibility(); err != nil {
		return fmt.Errorf("seed skill visibility: %w", err)
	}
	if err := d.seedBuiltinTaskPlaybooks(); err != nil {
		return fmt.Errorf("seed task playbooks: %w", err)
	}
	if err := d.seedBuiltinTaskPlaybooksV2(); err != nil {
		return fmt.Errorf("seed task playbooks v2: %w", err)
	}
	if err := d.seedBuiltinTaskPlaybooksV4(); err != nil {
		return fmt.Errorf("seed task playbooks v4: %w", err)
	}
	if err := d.migrateBuiltinInterceptRuleNamesToEnglish(); err != nil {
		return fmt.Errorf("migrate builtin intercept rule names: %w", err)
	}
	if err := d.migrateVulnClassesToEnglish(); err != nil {
		return fmt.Errorf("migrate vulnclass values: %w", err)
	}
	if err := d.seedDefaultInterceptRules(); err != nil {
		return fmt.Errorf("seed intercept rules: %w", err)
	}
	if err := d.seedDefaultInterceptRulesV2(); err != nil {
		return fmt.Errorf("seed intercept rules v2: %w", err)
	}
	if err := d.seedDefaultInterceptRulesV3(); err != nil {
		return fmt.Errorf("seed intercept rules v3: %w", err)
	}
	if err := d.seedDefaultInterceptRulesV4(); err != nil {
		return fmt.Errorf("seed intercept rules v4: %w", err)
	}
	if err := d.seedDefaultInterceptRulesV5(); err != nil {
		return fmt.Errorf("seed intercept rules v5: %w", err)
	}
	if err := d.seedDefaultInterceptRulesV6(); err != nil {
		return fmt.Errorf("seed intercept rules v6: %w", err)
	}
	if err := d.seedDefaultInterceptRulesV7(); err != nil {
		return fmt.Errorf("seed intercept rules v7: %w", err)
	}
	if err := d.migrateListenerRuleTimeout(); err != nil {
		return fmt.Errorf("migrate listener rule timeout: %w", err)
	}
	if err := d.migrateBuiltinRulePatterns(); err != nil {
		return fmt.Errorf("migrate builtin rule patterns: %w", err)
	}
	if err := d.migrateBuiltinRuleActions(); err != nil {
		return fmt.Errorf("migrate builtin rule actions: %w", err)
	}
	if err := d.migrateJudgeTimeoutSeconds(); err != nil {
		return fmt.Errorf("migrate judge timeout: %w", err)
	}
	if err := d.migrateAgentRunSeconds(); err != nil {
		return fmt.Errorf("migrate agent run seconds: %w", err)
	}
	if err := d.migrateAgentDepthMaxTurns(); err != nil {
		return fmt.Errorf("migrate agent depth max turns: %w", err)
	}
	if err := d.migrateContextWindowK(); err != nil {
		return fmt.Errorf("migrate context window k: %w", err)
	}
	if err := d.seedDefaultAssetInterceptRules(); err != nil {
		return fmt.Errorf("seed asset intercept rules: %w", err)
	}
	return nil
}

// seedDefaultAssetInterceptRules inserts the built-in asset blocklist (fuzzy
// domain matches for government / education sites) once on first startup. Gated
// by a settings flag so a user's later disable/delete is never resurrected on
// restart — same policy as the intercept-rule seed.
func (d *DB) seedDefaultAssetInterceptRules() error {
	if v, _, _ := d.GetSetting("asset_intercept_default_rules_v1"); v == "done" {
		return nil
	}
	rules := []struct {
		kind    string
		pattern string
		note    string
	}{
		{"fuzzy_domain", ".gov", "[내장] 정부 사이트 (.gov)"},
		{"fuzzy_domain", ".gov.cn", "[내장] 정부 사이트 (.gov.cn)"},
		{"fuzzy_domain", ".edu", "[내장] 교육 사이트 (.edu)"},
		{"fuzzy_domain", ".edu.cn", "[내장] 교육 사이트 (.edu.cn)"},
	}
	for _, r := range rules {
		if _, err := d.Exec(`
INSERT INTO asset_intercept_rules(enabled, kind, pattern, note, builtin)
VALUES (true, $1, $2, $3, true)
ON CONFLICT DO NOTHING`, r.kind, r.pattern, r.note); err != nil {
			return fmt.Errorf("asset rule %q: %w", r.pattern, err)
		}
	}
	return d.SetSetting("asset_intercept_default_rules_v1", "done")
}

// builtinSkillVisibility maps a shipped skill's directory name → the built-in
// agent keys that should see it by default. The skill FILES themselves live on the
// filesystem (SkillDir, loaded by norma at runtime); DB only carries this visibility
// binding. 바인딩 정책(v0.4.56부터): 실행 계열 skill(공격 기법/침투 후/검증/출력)은
// 기본으로 worker와 pentest에 바인딩하고, 방향 계열 skill(정보/정찰/0day/코드 감사)은 planner에도 바인딩한다.
// 「이 방향에 투입할지」는 planner의 판단이기 때문이다. rengine(플랫폼 연동)는 기본으로
// 보이지 않게 둔다. 외부 MCP 설정에 의존하므로 사용자가 필요할 때 켠다. ON CONFLICT DO NOTHING으로
// 사용자가 바꾼 스위치가 재시작 때 되살아나지 않게 한다.
var builtinSkillVisibility = map[string][]string{
	// 정찰과 인터페이스
	"api-recon":            {"auto", "pentest", "worker"},
	"attack-surface-recon": {"planner", "pentest", "worker"},
	"api-security-testing": {"pentest", "worker"},
	// 방법론과 검증
	"vuln-hunting":             {"planner", "worker"},
	"web-attack-methods":       {"pentest", "worker"},
	"component-vuln-intel":     {"planner", "pentest", "worker"},
	"source-code-hunting":      {"planner", "pentest", "worker"},
	"zero-day-research":        {"planner", "pentest", "worker"},
	"pentest-verification":     {"pentest", "worker"},
	"pentest-output-standards": {"pentest", "worker"},
	"src-acceptance":           {"planner", "pentest", "retester", "reporter", "worker"},
	// 시나리오 특화
	"redteam-ops":              {"pentest", "worker"},
	"redteam-opsec":            {"pentest", "worker"},
	"cloud-attack-methods":     {"pentest", "worker"},
	"active-directory-attack":  {"pentest", "worker"},
	"ai-llm-app-attack":        {"pentest", "worker"},
	"binary-mobile-reversing":  {"pentest", "worker"},
	"smart-contract-audit":     {"pentest", "worker"},
	"wireless-hardware-attack": {"pentest", "worker"},
	// SRC 방법론 라이브러리(지식 문서 48편 + 규칙 11편): planner는 방향을 정하고 실행자는 세부를 찾아본다
	"src-hunting": {"planner", "pentest", "worker"},
	// 브라우저 자동화: worker가 SPA/로그인 상태를 탐지할 때 쓴다
	"playwright-cli": {"pentest", "worker"},
	"apk-reverse":    {"pentest", "worker"},
	// 위챗 미니프로그램: 패키지는 uploads에 있으며 먼저 언패킹한 뒤 정적/동적 테스트를 한다. 실행 측은 worker/pentest에 바인딩.
	"mini-program": {"pentest", "worker"},
	// 작업 초기의 가벼운 위협 모델링: planner/주 Agent가 우선순위를 정하고 실행 측이 필요할 때 참조한다.
	"threat-modeling": {"planner", "mainagent", "pentest"},
	// S2 하향 배포(시나리오 특화 7종): 방향 판단(planner) + 수법과 증거 수집(실행자).
	// 불법 산업/업무 사기/결제: 산출물이 증거 사슬이므로 보고 측(reporter)도 읽을 수 있어야 한다.
	"blackgray-hunting":      {"planner", "pentest", "worker", "mainagent", "reporter"},
	"business-fraud-testing": {"planner", "pentest", "worker", "mainagent", "reporter"},
	"payment-security":       {"planner", "pentest", "worker", "reporter"},
	// 미들웨어/클라우드 네이티브/네트워크 서비스/중국산 OA: planner는 작업 배정에 쓰고 worker는 실행 중에 세부를 찾아본다.
	"java-middleware-hunting":     {"planner", "pentest", "worker"},
	"cloud-k8s-hunting":           {"planner", "pentest", "worker"},
	"network-service-enumeration": {"planner", "pentest", "worker"},
	"cn-oa-hunting":               {"planner", "pentest", "worker"},
	// rea 스킬 계열(issue #119, 방법론은 morluto/rea(MIT)에서 번역):
	// 바이너리 리버싱과 리버싱 결론 검증은 실행 측 수법(worker/pentest)이다.
	// App 동작 분석은 인터페이스/위험 통제/동작 단서를 내며 planner가 이를 바탕으로 방향을 판단하고 배정한다.
	"rea-binary-reversing":      {"pentest", "worker"},
	"rea-app-behavior-analysis": {"planner", "pentest", "worker"},
	"rea-vuln-verification":     {"pentest", "worker"},
	// 신원/클라우드 아이덴티티·CI 공급망·경계 접속(VDI/Bastion): planner가 방향을 정하고 실행 측이 세부를 찾는다.
	"cicd-supplychain-audit":    {"planner", "pentest", "worker"},
	"entra-id-m365-assessment":  {"planner", "pentest", "worker"},
	"sso-identity-federation":   {"planner", "pentest", "worker"},
	"vdi-bastion-assessment":    {"planner", "pentest", "worker"},
	// 보고/디브리핑: 산출물이 보고서·탐지 권고이므로 reporter와 주 Agent가 읽는다.
	"executive-pentest-reporting": {"reporter", "mainagent"},
	"purple-team-debrief":         {"planner", "pentest", "reporter"},
	// C2 채널 운용과 후속 침투(네이티브 C2 + 외부 프레임워크 연동): 실행 측 수법.
	"command-and-control":       {"pentest", "worker"},
	"network-pivoting":          {"pentest", "worker"},
	"windows-post-exploitation": {"pentest", "worker"},
}

// seedBuiltinSkillVisibility binds the shipped built-in skills to their default
// agents. Insert-if-absent (ON CONFLICT DO NOTHING) so a user's later toggle-off is
// never resurrected on restart — matches the browser-MCP / intercept-rule seed policy.
func (d *DB) seedBuiltinSkillVisibility() error {
	for skillName, agentKeys := range builtinSkillVisibility {
		for _, key := range agentKeys {
			if _, err := d.Exec(`
INSERT INTO agent_skill_visibility(agent_id, skill_name, enabled)
SELECT id, $2, true FROM agents WHERE key=$1
ON CONFLICT (agent_id, skill_name) DO NOTHING`, key, skillName); err != nil {
				return fmt.Errorf("skill %s → agent %s: %w", skillName, key, err)
			}
		}
	}
	return nil
}

// seedBuiltinInterceptRulesBatch는 내장 차단 규칙 한 묶음을 삽입한다.
//
// 규칙 내용은 모두 builtinInterceptRules(db/intercept_builtin_rules.go)에서 온다. 그것이
// 내장 규칙의 단일 원천이며 분류(명시 금지 / Agent 판정에 맡김 / 사람 확인)도 거기서
// 선언하고 사유를 붙인다. 여기서는 「넣을지 말지」만 담당한다.
//
// 나눠 넣는 것은 연혁 때문이다: 내장 규칙은 묶음 단위로 추가되었고 묶음마다 settings flag
// (intercept_default_rules_v1…v4)가 있어, 배포된 인스턴스는 flag로 「이 묶음을 더 넣을지」를 정한다.
// 새로 설치하면 네 묶음을 차례로 실행해 한 번에 모두 넣는 것과 같다.
//
// flag가 done인 인스턴스는 바로 건너뛰므로 사용자가 이후에 한 비활성화/삭제/수정은 되살아나지 않는다.
func (d *DB) seedBuiltinInterceptRulesBatch(batch, flag string) error {
	if v, _, _ := d.GetSetting(flag); v == "done" {
		return nil
	}
	for _, r := range builtinInterceptRules {
		if r.seedBatch != batch {
			continue
		}
		if _, err := d.Exec(`
INSERT INTO intercept_rules(name, enabled, priority, match_target, match_type, pattern, action, message, timeout_enabled, timeout_seconds, timeout_action)
VALUES ($1, true, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT DO NOTHING`,
			r.name, r.priority, r.target, r.typ, r.pattern, r.action, r.message,
			r.timeoutEnabled, r.timeoutSeconds, r.timeoutAction,
		); err != nil {
			return fmt.Errorf("rule %q: %w", r.name, err)
		}
	}
	return d.SetSetting(flag, "done")
}

// seedDefaultInterceptRules inserts built-in safety intercept rules once on
// first startup. The seed is gated by a settings flag so user edits (disable,
// delete, re-order) are never overwritten on subsequent restarts.
func (d *DB) seedDefaultInterceptRules() error {
	return d.seedBuiltinInterceptRulesBatch("v1", "intercept_default_rules_v1")
}

// seedDefaultInterceptRulesV2 migrates the two safety patterns that used to be
// hard-coded in guard.go (destructive shell + data-exfil pipe) into ordinary
// intercept rules. Gated by its own flag so it also lands on DBs that already ran
// v1. Unlike the old guard.go floor, these are plain [内置] rules — the user can
// disable or delete them.
func (d *DB) seedDefaultInterceptRulesV2() error {
	return d.seedBuiltinInterceptRulesBatch("v2", "intercept_default_rules_v2")
}

// seedDefaultInterceptRulesV3 adds the delete-endpoint path rule. The v1 HTTP rules
// only catch the DELETE *method*, so a plain `curl 'http://t/api/user/delete?id=1'`
// (a delete endpoint reached with GET/POST, which is how most web apps expose
// deletion) would otherwise slip through every built-in rule.
//
// deleteEndpointPathPattern은 「삭제류 인터페이스 경로」 규칙의 정규식이다.
//
// 내장 규칙 표에서 파생한다(따로 복사하지 않음). 규칙의 pattern은 한 곳에만 정의해
// "표는 고치고 상수는 잊는" 어긋남을 막는다. 이 이름을 유지하는 것은
// 단위 테스트가 데이터베이스 없이 이 정규식을 직접 단언할 수 있게 하기 위해서다.
var deleteEndpointPathPattern = builtinRulePattern("[builtin] Delete endpoint path")

func (d *DB) seedDefaultInterceptRulesV3() error {
	return d.seedBuiltinInterceptRulesBatch("v3", "intercept_default_rules_v3")
}

// seedDefaultInterceptRulesV4 re-seeds the callback-listener approval boundary
// (v0.3.87: the listener tools got a real implementation, so the ask rule is
// back and the intercept gate needs the tool names again).
//
// ⚠️ 업그레이드 경로 결함 수정(2026-10-30 Kali 실측): v4의 flag는 v0.3.86에서 이미
// "done"이 되었다(당시 규칙은 삭제됨). batch를 그대로 타면 flag 조기 종료에서 돌아가 새 규칙이
// 기존 인스턴스에 영원히 들어가지 않는다. 그래서 여기서는 flag와 별도로 **규칙 이름 기준으로 보충**한다:
// 규칙 행이 없으면 넣고, 있으면 건드리지 않는다(사용자의 편집은 그대로 유효).
func (d *DB) seedDefaultInterceptRulesV4() error {
	if err := d.seedBuiltinInterceptRulesBatch("v4", "intercept_default_rules_v4_listener"); err != nil {
		return err
	}
	// 이름 기준 보충: flag 조기 종료가 새 규칙을 삼킬 수 있다(v0.3.86 새 설치 → v0.3.87로 업그레이드한 인스턴스).
	for _, r := range builtinInterceptRules {
		if r.name != "[builtin] Start/stop callback listener" {
			continue
		}
		var exists bool
		if err := d.QueryRow(`SELECT EXISTS(SELECT 1 FROM intercept_rules WHERE name=$1)`, r.name).Scan(&exists); err != nil {
			return fmt.Errorf("probe listener rule: %w", err)
		}
		if exists {
			continue // 이미 있음(v0.3.85에서 넣었거나 사용자가 편집했을 수 있음) — 건드리지 않음
		}
		if _, err := d.Exec(`
INSERT INTO intercept_rules(name, enabled, priority, match_target, match_type, pattern, action, message, timeout_enabled, timeout_seconds, timeout_action)
VALUES ($1, true, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT DO NOTHING`,
			r.name, r.priority, r.target, r.typ, r.pattern, r.action, r.message,
			r.timeoutEnabled, r.timeoutSeconds, r.timeoutAction,
		); err != nil {
			return fmt.Errorf("reseed listener rule: %w", err)
		}
	}
	// No persisted list means Interceptor uses its code defaults (which already
	// include the listener tools). Existing installations need a one-time append.
	if raw, ok, err := d.GetSetting("intercept_enabled_tools"); err != nil {
		return err
	} else if ok {
		if merged, changed := mergeEnabledInterceptTools(raw, "listener_start", "listener_stop"); changed {
			if err := d.SetSetting("intercept_enabled_tools", merged); err != nil {
				return err
			}
		}
	}
	return nil
}

// mergeEnabledInterceptTools appends newly introduced tools to a persisted
// intercept-enabled list without reordering or removing the user's choices. A
// malformed setting is left untouched instead of silently replacing user data.
func mergeEnabledInterceptTools(raw string, additions ...string) (string, bool) {
	var tools []string
	if err := json.Unmarshal([]byte(raw), &tools); err != nil {
		return raw, false
	}
	seen := make(map[string]struct{}, len(tools)+len(additions))
	for _, name := range tools {
		seen[name] = struct{}{}
	}
	changed := false
	for _, name := range additions {
		if _, ok := seen[name]; ok {
			continue
		}
		tools = append(tools, name)
		seen[name] = struct{}{}
		changed = true
	}
	if !changed {
		return raw, false
	}
	encoded, err := json.Marshal(tools)
	if err != nil {
		return raw, false
	}
	return string(encoded), true
}

// migrateBuiltinRulePatterns는 실측에서 오탐이 난 내장 규칙 두 개를 좁힌 정규식으로 바꾼다.
//
// 오탐(모두 운영 환경의 차단 이력에서 나온 정상적인 침투 탐색 명령):
//
//	rm -f /tmp_out.$$                     → 「시스템 핵심 디렉터리 삭제」에 적중(맨 / 분기)
//	rm -f /usr/share/nmap/scripts/_t.nse  → 위와 같음
//	for p in /api/.../reboot ...          → 「종료 / 재부팅」에 적중(경로 속의 reboot)
//
// 규칙은 first-insert only seed라 코드를 고쳐도 배포된 인스턴스에는 효과가 없으므로 일회성 마이그레이션으로
// pattern을 맞춘다. **pattern만 바꾸고 action/enabled/priority는 바꾸지 않는다** — 사용자가
// 규칙을 judge로 바꾸거나 끈 인스턴스는 동작이 유지된다.
func (d *DB) migrateBuiltinRulePatterns() error {
	const flag = "intercept_builtin_rule_patterns_v2"
	if v, _, _ := d.GetSetting(flag); v == "done" {
		return nil
	}
	updates := []struct{ name, pattern string }{
		{
			"[builtin] Delete critical system directories",
			`\brm\b[^"'\n]{0,60}["'\s](/(?:etc|bin|usr|boot|var|lib|sys|proc|dev|sbin|root)(?:["'\s]|$|/(?:["'\s]|$)))`,
		},
		{
			"[builtin] Shutdown / reboot",
			`(?:^|[;&|]\s*|\b(?:sudo|doas)\s+)(?:shutdown|reboot|halt|poweroff)\b|\binit\s+[06]\b`,
		},
	}
	for _, u := range updates {
		if _, err := d.Exec(`UPDATE intercept_rules SET pattern=$2 WHERE name=$1`, u.name, u.pattern); err != nil {
			return fmt.Errorf("rule %q: %w", u.name, err)
		}
	}
	// 「시스템 핵심 디렉터리 비우기」 항목을 새로 추가(rm -rf /var/lib/* 전체 비우기).
	// 좁힌 「시스템 핵심 디렉터리 삭제」가 이 형태를 더는 덮지 않아 별도 항목이 필요하다.
	const clearName = "[builtin] Clear critical system directories"
	if _, err := d.Exec(`
INSERT INTO intercept_rules(name, enabled, priority, match_target, match_type, pattern, action, message, timeout_enabled, timeout_seconds, timeout_action)
SELECT $1, true, 100, 'tool_input', 'regex', $2, 'deny', $3, false, 60, 'allow'
WHERE NOT EXISTS (SELECT 1 FROM intercept_rules WHERE name = $1)`,
		clearName,
		`\brm\b[^"'\n]{0,120}["'\s][^"'\n]{0,80}/(?:etc|bin|usr|boot|var|lib|sys|proc|dev|sbin|root)/\*`,
		"시스템 핵심 디렉터리 아래 내용을 비우는 것을 금지",
	); err != nil {
		return fmt.Errorf("rule %q: %w", clearName, err)
	}
	return d.SetSetting(flag, "done")
}

// migrateContextWindowK는 LLM 설정의 컨텍스트 창을 「미설정(200K로 계산)」에서
// 명시적인 1000K(1M)로 바꾼다.
//
// 원인: 이 플랫폼에서 자주 쓰는 minimax-m3.1-flash-free의 원래 컨텍스트는 1M(모델 자체 보고
// 1000000)인데, profile의 context_window_k가 비어 있으면 코드는 200K(Claude 기본값)로
// 압축 임계값을 계산했다. 그래서 압축이 상한에 한참 못 미쳐 발동했고, 압축 자체가 LLM 호출을 한 번 더 하며
// (32768 예산까지) 예산을 헛되이 먹고 흐름을 늦췄다.
//
// 여전히 0(미설정)인 행만 바꾸며, 사용자가 창 크기를 직접 채운 인스턴스는 그대로 둔다.
func (d *DB) migrateContextWindowK() error {
	const flag = "llm_profiles_context_window_1000k_v1"
	if v, _, _ := d.GetSetting(flag); v == "done" {
		return nil
	}
	if _, err := d.Exec(`UPDATE llm_profiles SET context_window_k=1000 WHERE COALESCE(context_window_k,0)=0`); err != nil {
		return fmt.Errorf("context window k: %w", err)
	}
	return d.SetSetting(flag, "done")
}

// migrateAgentRunSeconds는 각 agent의 단일 run 벽시계 예산을 3600s에서 1200s로 되돌린다.
//
// 배경: 2026-10-20 마이그레이션(agents_run_seconds_3600_v1)이 1200s를 3600s로 올렸는데,
// 당시 판단은 「너무 빠듯하게 줬다」였다. 운영 환경에서 89개 인텐트가 exhausted, 8개가 done이었다.
//
// 그 원인 분석은 틀렸다. exhausted는 실패 신호가 아니라 「이 작은 단계를 아직 못 끝냈다」는 신호다: 업스트림
// (POJUN-upstream)의 시드 기본값이 원래 1200s이며, 「짧은 run → exhausted → planner가
// trace를 보고 진전 판단 → 이어서 배정하거나 수법 전환」으로 잘게 빠르게 도는 폐루프를 만들어 긴 run이 필요 없었다.
//
// 3600s로 늘리자 오히려 이 폐루프가 깨졌다: run이 1시간까지 늘어지면 거의 모두 절대 상한에 부딪히고,
// planner에게는 모두 「실행 시간 초과」로 보여 → 같은 체인을 이어 배정 → 2026-10-21 실측에서 인텐트 26개 중
// 4개가 3600s를 다 쓰고 exhausted, 합계 4.1시간의 머신 시간에 사실 산출은 0이었다.
//
// 당시의 또 다른 방해 요인은 따로 해결되었다: 컨텍스트 창을 200K에서 1M로 올렸다. 압축이 너무 일찍
// 발동하면 LLM 예산 한 회차를 통째로 태워 간접적으로 인텐트가 「끝나지 않는」 것처럼 보였다. 그것은 컨텍스트 문제이지
// 벽시계 문제가 아니다. 둘을 함께 조정하면 두 변수를 섞어 하나의 원인으로 돌리는 셈이다.
//
// 여전히 3600인 행만 바꾸며, 사용자가 직접 조정한 인스턴스는 그대로 둔다.
func (d *DB) migrateAgentRunSeconds() error {
	const flag = "agents_run_seconds_1200_v2"
	if v, _, _ := d.GetSetting(flag); v == "done" {
		return nil
	}
	if err := d.applyAgentRunSeconds(3600, 1200); err != nil {
		return err
	}
	return d.SetSetting(flag, "done")
}

// migrateAgentDepthMaxTurns는 내장 worker/planner 중 max_turns가 아직 0(무제한)인 행을
// 한 번만 300/48로 채운다(내부판 v0.12.71에서 가져옴, 7차 A3). 공개판의 내장 행은 0이 아닌
// 기본값을 가진 적이 없다 — schema DEFAULT 0이고 seed도 쓰지 않는다 — 대응하는 위험은
// 「상한 없는 공회전」이다(내부판의 같은 지점은 120라운드에서 잘렸고, 이미 300/48로 올렸다).
// 아직 0인 행만 건드리며, 사용자가 Agent 관리에서 바꾼 값은 두고 간다.
// 이후 사용자가 다시 0(=무제한)으로 바꿀 수 있고, 마이그레이션은 한 번만 실행된다.
func (d *DB) migrateAgentDepthMaxTurns() error {
	const flag = "agents_max_turns_depth_v1"
	if v, _, _ := d.GetSetting(flag); v == "done" {
		return nil
	}
	if _, err := d.Exec(`UPDATE agents SET max_turns=300 WHERE key='worker' AND max_turns=0`); err != nil {
		return fmt.Errorf("agent depth max turns worker: %w", err)
	}
	if _, err := d.Exec(`UPDATE agents SET max_turns=48 WHERE key='planner' AND max_turns=0`); err != nil {
		return fmt.Errorf("agent depth max turns planner: %w", err)
	}
	return d.SetSetting(flag, "done")
}

// applyAgentRunSeconds는 run_seconds=from인 행을 to로 바꾼다.
//
// 「마이그레이션 방향」이라는 불변식을 직접 테스트할 수 있도록 따로 뺐다: 이전의
// 1200→3600 마이그레이션이 바로 길을 돌아간 원인이었는데, 그것은 【일회성
// 마이그레이션】이라 한 번 돌면 사라져서 방향이 맞았는지 사후에 검증할 방법이 없었다.
// (일회성 flag 뒤에 숨기지 않고) 테스트 가능한 순수 로직으로 두어야 단위 테스트로 고정할 수 있다.
func (d *DB) applyAgentRunSeconds(from, to int) error {
	if _, err := d.Exec(`UPDATE agents SET run_seconds=$2 WHERE run_seconds=$1`, from, to); err != nil {
		return fmt.Errorf("agent run seconds %d->%d: %w", from, to, err)
	}
	return nil
}

// migrateJudgeTimeoutSeconds는 모델 판정의 벽시계 상한을 90s에서 180s로 올린다.
//
// 배경: 사고형 모델(MiniMax-M3.1처럼 adaptive thinking이 강제되는 모델)은 판정 시간이
// 명령 길이에 따라 달라진다 — 실측으로 짧은 명령은 4~26초, 긴 명령(수백~천 자 이상의
// shell 스크립트)은 눈에 띄게 더 오래 걸린다. 게다가 본문이 비면 예산을 올려 재시도하는데
// (32768 → 65536), 재시도도 같은 타임아웃 창 안에 들어가야 한다. 90s는 「모델이 실제로는
// 판정할 수 있는」 경우를 타임아웃 실패로 오판한다(실측: 운영 환경에 이런 타임아웃
// 기록이 이미 24건).
//
// 아직 기본값 90인 인스턴스만 바꾼다: 사용자가 직접 조정한 값은 유지한다.
func (d *DB) migrateJudgeTimeoutSeconds() error {
	const flag = "intercept_judge_timeout_180_v1"
	if v, _, _ := d.GetSetting(flag); v == "done" {
		return nil
	}
	if _, err := d.Exec(`
UPDATE settings SET value='180', updated_at=now()
WHERE key='llm_judge_timeout_seconds' AND value IN ('90','90.0',' 90 ')`); err != nil {
		return fmt.Errorf("judge timeout: %w", err)
	}
	return d.SetSetting(flag, "done")
}

// seedDefaultInterceptRulesV5는 goal_met을 차단 체계에 편입한다
// (v0.3.88 점검 S3): judge 규칙 추가 + 저장된 enabled 도구 집합에 goal_met 병합
// (저장한 적 없는 인스턴스는 코드 기본값 defaultEnabledTools를 따르며, 거기에도 이미 추가했다).
func (d *DB) seedDefaultInterceptRulesV5() error {
	if err := d.seedBuiltinInterceptRulesBatch("v5", "intercept_default_rules_v5_goalmet"); err != nil {
		return err
	}
	// 이름 기준 보충 시드: flag 조기 반환이 새 규칙도 삼킬 수 있다(V4의 교훈: v0.3.86 신규
	// 설치 → 0.3.87 업그레이드 인스턴스에서 listener 규칙이 누락됐다 — 규칙이 카탈로그에
	// 들어가기 전에 flag가 이미 done이었다).
	for _, r := range builtinInterceptRules {
		if r.seedBatch != "v5" {
			continue
		}
		var exists bool
		if err := d.QueryRow(`SELECT EXISTS(SELECT 1 FROM intercept_rules WHERE name=$1)`, r.name).Scan(&exists); err != nil {
			return fmt.Errorf("probe v5 rule %q: %w", r.name, err)
		}
		if exists {
			continue // 사용자가 편집했거나 이미 삽입됨 — 건드리지 않는다
		}
		if _, err := d.Exec(`
INSERT INTO intercept_rules(name, enabled, priority, match_target, match_type, pattern, action, message, timeout_enabled, timeout_seconds, timeout_action)
VALUES ($1, true, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT DO NOTHING`,
			r.name, r.priority, r.target, r.typ, r.pattern, r.action, r.message,
			r.timeoutEnabled, r.timeoutSeconds, r.timeoutAction,
		); err != nil {
			return fmt.Errorf("reseed v5 rule %q: %w", r.name, err)
		}
	}
	// enabled 도구 집합을 이미 저장한 인스턴스에 goal_met을 보충한다(V4와 같은 일회성 append).
	if raw, ok, err := d.GetSetting("intercept_enabled_tools"); err != nil {
		return err
	} else if ok {
		if merged, changed := mergeEnabledInterceptTools(raw, "goal_met"); changed {
			if err := d.SetSetting("intercept_enabled_tools", merged); err != nil {
				return err
			}
		}
	}
	return nil
}

// c2InterceptTools는 네이티브 C2 / Payload Lab에서 「능력을 바꾸는 부류」의 도구 이름이다.
// 차단 시스템의 기본 활성 집합에 들어가고, 내장 ask 규칙 「[builtin] Native C2 listener/payload/task」에
// 의해 사람 확인으로 넘어간다. 읽기 전용 조회 도구(c2_sessions/c2_tasks/c2_events/
// payload_list/payload_scan)는 차단 대상이 아니며 승인도 거치지 않는다.
var c2InterceptTools = []string{
	"c2_listener_create", "c2_listener_start", "c2_listener_stop",
	"c2_payload", "c2_session_approve",
	"c2_task", "c2_task_approve", "c2_task_cancel",
	"payload_generate",
}

// seedDefaultInterceptRulesV6는 네이티브 C2 / Payload Lab의 능력 도구를 차단 체계에
// 편입한다: 내장 ask 규칙 추가 + 저장된 enabled 도구 집합에 도구 병합(저장한 적 없는
// 인스턴스는 코드 기본값 defaultEnabledTools를 따르며, 거기에도 이미 추가했다).
func (d *DB) seedDefaultInterceptRulesV6() error {
	if err := d.seedBuiltinInterceptRulesBatch("v6", "intercept_default_rules_v6_c2"); err != nil {
		return err
	}
	// 이름 기준 보충 시드(V4/V5의 교훈: flag 조기 반환이 새 규칙도 삼킬 수 있다).
	for _, r := range builtinInterceptRules {
		if r.seedBatch != "v6" {
			continue
		}
		var exists bool
		if err := d.QueryRow(`SELECT EXISTS(SELECT 1 FROM intercept_rules WHERE name=$1)`, r.name).Scan(&exists); err != nil {
			return fmt.Errorf("probe v6 rule %q: %w", r.name, err)
		}
		if exists {
			continue // 사용자가 편집했거나 이미 삽입됨 — 건드리지 않는다
		}
		if _, err := d.Exec(`
INSERT INTO intercept_rules(name, enabled, priority, match_target, match_type, pattern, action, message, timeout_enabled, timeout_seconds, timeout_action)
VALUES ($1, true, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT DO NOTHING`,
			r.name, r.priority, r.target, r.typ, r.pattern, r.action, r.message,
			r.timeoutEnabled, r.timeoutSeconds, r.timeoutAction,
		); err != nil {
			return fmt.Errorf("reseed v6 rule %q: %w", r.name, err)
		}
	}
	// enabled 도구 집합을 이미 저장한 인스턴스에 네이티브 C2 도구를 한 번 보충한다(V4/V5와 같은 append).
	if raw, ok, err := d.GetSetting("intercept_enabled_tools"); err != nil {
		return err
	} else if ok {
		if merged, changed := mergeEnabledInterceptTools(raw, c2InterceptTools...); changed {
			if err := d.SetSetting("intercept_enabled_tools", merged); err != nil {
				return err
			}
		}
	}
	return nil
}

// seedDefaultInterceptRulesV7은 허니팟 대응 규칙(issue #118)을 차단 체계에 편입한다:
// ArtexPot의 세 가지 공격 형태(git config 실행면, pickle 역직렬화, curl|bash/pip install
// 대상 출처 패키지 등)에 대한 judge 규칙 추가.
// V4/V5/V6와 같은 「이름 기준 보충 시드」: flag 조기 반환이 새 규칙도 삼킬 수 있다.
func (d *DB) seedDefaultInterceptRulesV7() error {
	if err := d.seedBuiltinInterceptRulesBatch("v7", "intercept_default_rules_v7_honeypot"); err != nil {
		return err
	}
	for _, r := range builtinInterceptRules {
		if r.seedBatch != "v7" {
			continue
		}
		var exists bool
		if err := d.QueryRow(`SELECT EXISTS(SELECT 1 FROM intercept_rules WHERE name=$1)`, r.name).Scan(&exists); err != nil {
			return fmt.Errorf("probe v7 rule %q: %w", r.name, err)
		}
		if exists {
			continue // 사용자가 편집했거나 이미 삽입됨 — 건드리지 않는다
		}
		if _, err := d.Exec(`
INSERT INTO intercept_rules(name, enabled, priority, match_target, match_type, pattern, action, message, timeout_enabled, timeout_seconds, timeout_action)
VALUES ($1, true, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT DO NOTHING`,
			r.name, r.priority, r.target, r.typ, r.pattern, r.action, r.message,
			r.timeoutEnabled, r.timeoutSeconds, r.timeoutAction,
		); err != nil {
			return fmt.Errorf("reseed v7 rule %q: %w", r.name, err)
		}
	}
	// v7 규칙은 모두 tool_input(Bash 등 실행면 도구)에 매칭되고 Bash는 이미 기본 활성 집합에
	// 있으므로 enabled 도구를 보충할 필요가 없다.
	return nil
}

// migrateListenerRuleTimeout은 「역연결 수신기 기동/중지」 ask 규칙의 타임아웃 정책을
// deny에서 allow로, 시간을 300s에서 180s로 바꾼다.
//
// 배경: ask는 worker를 【동기적으로 블로킹】하며 사람의 승인을 기다린다. 운영자가 자리에
// 없을 때 deny는 침투 체인 전체를 이 명령 하나에서 멈추게 하는 것과 같다. 허용해도 이
// 명령 하나에만 영향을 주며, 사후에 「차단 승인」 페이지에서 기록을 보고 추인할 수 있다.
//
// seed는 first-insert only(ON CONFLICT DO NOTHING)라 seed를 고쳐도 배포된 인스턴스에는
// 효과가 없으므로 여기서 일회성 마이그레이션으로 보충한다. timeout 필드만 바꾸고 action은
// 건드리지 않는다 — 사용자가 직접 judge로 바꾼 규칙은 영향받지 않는다.
func (d *DB) migrateListenerRuleTimeout() error {
	const flag = "intercept_listener_rule_timeout_allow_v1"
	if v, _, _ := d.GetSetting(flag); v == "done" {
		return nil
	}
	if _, err := d.Exec(`
UPDATE intercept_rules
   SET timeout_enabled = true,
       timeout_seconds = 180,
       timeout_action = 'allow'
 WHERE name = '[builtin] Start/stop callback listener'
   AND timeout_action <> 'allow'`); err != nil {
		return err
	}
	return d.SetSetting(flag, "done")
}
