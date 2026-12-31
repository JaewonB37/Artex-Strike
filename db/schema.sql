-- POJUN PostgreSQL 스키마 (단일 데이터 소스)
-- 멱등: 반복 실행 가능하다(IF NOT EXISTS / OR REPLACE / DROP TRIGGER IF EXISTS).

-- =====================================================================
-- 0. 공통: updated_at 트리거
-- =====================================================================
CREATE OR REPLACE FUNCTION set_updated_at() RETURNS trigger AS $$
BEGIN NEW.updated_at = now(); RETURN NEW; END;
$$ LANGUAGE plpgsql;

-- 안전한 text→inet 변환: 잘못된 값이면 22P02 예외 대신 NULL을 반환한다. assets.ip는 자유 텍스트이며
-- (Agent / 자산 API가 호스트명을 기록할 수 있음) 단순 a.ip::inet 캐스팅은 오염된 한 행만으로
-- 기업 귀속 재계산 쿼리 전체를 실패시킨다. 호출자는 try_inet(...) IS NULL로 해당 행을 찾아 경고한다.
-- pg_input_is_valid는 PG16+에서만 지원되므로 구버전 기존 DB 호환을 위해 사용하지 않는다.
CREATE OR REPLACE FUNCTION try_inet(value text) RETURNS inet AS $$
BEGIN
    RETURN value::inet;
EXCEPTION WHEN others THEN
    RETURN NULL;
END;
$$ LANGUAGE plpgsql IMMUTABLE STRICT;

-- =====================================================================
-- A. 자산 계층: companies / assets / company_scope
-- =====================================================================

CREATE TABLE IF NOT EXISTS companies (
    id         BIGSERIAL PRIMARY KEY,
    name       TEXT NOT NULL,
    nkey       TEXT NOT NULL UNIQUE,
    logo       TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_companies_nkey ON companies(nkey);
DROP TRIGGER IF EXISTS trg_companies_upd ON companies;
CREATE TRIGGER trg_companies_upd BEFORE UPDATE ON companies
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE IF NOT EXISTS assets (
    id              BIGSERIAL PRIMARY KEY,
    type            TEXT NOT NULL CHECK (type IN (
                        'root_domain','ip','subdomain','app','service','endpoint'
                    )),
    company_id      BIGINT REFERENCES companies(id) ON DELETE SET NULL,
    -- explicit: caller/user selected the company; scope: derived from company_scope.
    -- Existing installations are conservatively migrated as explicit so a scope
    -- rebuild can never erase a historical manual association.
    company_source  TEXT NOT NULL DEFAULT 'explicit'
                    CHECK (company_source IN ('explicit','scope')),
    task_ids        BIGINT[] NOT NULL DEFAULT '{}',
    domain          TEXT,
    root_domain     TEXT,
    ip              TEXT,
    c_segment       CIDR,
    port            INTEGER CHECK (port BETWEEN 1 AND 65535),
    icp             TEXT,
    bound_domains   TEXT[]  NOT NULL DEFAULT '{}',
    open_ports      JSONB[] NOT NULL DEFAULT '{}',
    record_type     TEXT,
    record_value    TEXT[],
    bundle_id       TEXT,
    app_name        TEXT,
    category        TEXT,
    app_description TEXT,
    app_icp         TEXT,
    url             TEXT,
    service_type    TEXT CHECK (service_type IN ('http','other')),
    service_name    TEXT,
    favicon_mmh3    TEXT,
    status_code     INTEGER,
    content_length  BIGINT,
    page_title      TEXT,
    technologies    TEXT[]  NOT NULL DEFAULT '{}',
    auth            JSONB[] NOT NULL DEFAULT '{}',
    method          TEXT,
    params          JSONB[] NOT NULL DEFAULT '{}',
    extra           JSONB   NOT NULL DEFAULT '{}',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_seen       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_av2_root_domain  ON assets(domain) WHERE type = 'root_domain';
CREATE UNIQUE INDEX IF NOT EXISTS uq_av2_ip           ON assets(ip)     WHERE type = 'ip';
CREATE UNIQUE INDEX IF NOT EXISTS uq_av2_subdomain    ON assets(domain, COALESCE(record_type,'')) WHERE type = 'subdomain';
CREATE UNIQUE INDEX IF NOT EXISTS uq_av2_app_bundle   ON assets(bundle_id) WHERE type = 'app' AND bundle_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS uq_av2_app_name     ON assets(app_name)  WHERE type = 'app' AND bundle_id IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS uq_av2_service_http ON assets(url) WHERE type = 'service' AND service_type = 'http';
CREATE UNIQUE INDEX IF NOT EXISTS uq_av2_service_other
    ON assets(COALESCE(domain,''), COALESCE(ip,''), port, service_name) WHERE type = 'service' AND service_type = 'other';
CREATE UNIQUE INDEX IF NOT EXISTS uq_av2_endpoint     ON assets(url, method) WHERE type = 'endpoint';
CREATE INDEX IF NOT EXISTS idx_av2_company      ON assets(company_id)       WHERE company_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_av2_company_type ON assets(company_id, type) WHERE company_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_av2_task_ids     ON assets USING GIN(task_ids);
CREATE INDEX IF NOT EXISTS idx_av2_domain       ON assets(domain)      WHERE domain IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_av2_root_domain  ON assets(root_domain) WHERE root_domain IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_av2_ip           ON assets(ip)          WHERE ip IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_av2_c_segment    ON assets USING GIST(c_segment inet_ops) WHERE c_segment IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_av2_technologies ON assets USING GIN(technologies) WHERE type = 'service';
CREATE INDEX IF NOT EXISTS idx_av2_bound_domains ON assets USING GIN(bound_domains) WHERE type = 'ip';
CREATE INDEX IF NOT EXISTS idx_av2_open_ports   ON assets USING GIN(open_ports)    WHERE type = 'ip';
CREATE INDEX IF NOT EXISTS idx_av2_last_seen    ON assets(last_seen DESC);
CREATE INDEX IF NOT EXISTS idx_av2_type_seen    ON assets(type, last_seen DESC);
ALTER TABLE assets ADD COLUMN IF NOT EXISTS company_source TEXT;
UPDATE assets SET company_source = 'explicit' WHERE company_source IS NULL;
ALTER TABLE assets ALTER COLUMN company_source SET DEFAULT 'explicit';
ALTER TABLE assets ALTER COLUMN company_source SET NOT NULL;
ALTER TABLE assets DROP CONSTRAINT IF EXISTS assets_company_source_check;
ALTER TABLE assets ADD CONSTRAINT assets_company_source_check
    CHECK (company_source IN ('explicit','scope'));
DROP TRIGGER IF EXISTS trg_av2_upd ON assets;
CREATE TRIGGER trg_av2_upd BEFORE UPDATE ON assets
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE IF NOT EXISTS company_scope (
    id         BIGSERIAL PRIMARY KEY,
    company_id BIGINT NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    kind       TEXT NOT NULL CHECK (kind IN ('domain','ip','cidr','icp','keyword')),
    domain     TEXT,
    net        CIDR,
    value      TEXT,
    raw        TEXT NOT NULL,
    reason     TEXT,
    -- S1b: 기업 범위도 승인 상태를 구분한다. approved만 자산 귀속에 참여한다.
    state      TEXT NOT NULL DEFAULT 'approved',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT uq_sv2_domain UNIQUE (company_id, domain),
    CONSTRAINT uq_sv2_net    UNIQUE (company_id, net),
    CONSTRAINT ck_company_scope_payload CHECK (
        (kind = 'domain' AND domain IS NOT NULL AND net IS NULL AND value IS NULL)
        OR (kind IN ('ip','cidr') AND domain IS NULL AND net IS NOT NULL AND value IS NULL)
        OR (kind IN ('icp','keyword') AND domain IS NULL AND net IS NULL AND value IS NOT NULL)
    )
);
-- Existing installations need the new text payload and expanded kind check.
ALTER TABLE company_scope ADD COLUMN IF NOT EXISTS value TEXT;
ALTER TABLE company_scope ADD COLUMN IF NOT EXISTS state TEXT NOT NULL DEFAULT 'approved';
ALTER TABLE company_scope DROP CONSTRAINT IF EXISTS company_scope_state_check;
ALTER TABLE company_scope ADD CONSTRAINT company_scope_state_check
    CHECK (state IN ('approved','pending','rejected'));
ALTER TABLE company_scope DROP CONSTRAINT IF EXISTS company_scope_kind_check;
ALTER TABLE company_scope ADD CONSTRAINT company_scope_kind_check
    CHECK (kind IN ('domain','ip','cidr','icp','keyword'));
ALTER TABLE company_scope DROP CONSTRAINT IF EXISTS ck_company_scope_payload;
ALTER TABLE company_scope ADD CONSTRAINT ck_company_scope_payload CHECK (
    (kind = 'domain' AND domain IS NOT NULL AND net IS NULL AND value IS NULL)
    OR (kind IN ('ip','cidr') AND domain IS NULL AND net IS NOT NULL AND value IS NULL)
    OR (kind IN ('icp','keyword') AND domain IS NULL AND net IS NULL AND value IS NOT NULL)
);
CREATE INDEX IF NOT EXISTS idx_sv2_domain  ON company_scope(domain)   WHERE kind = 'domain';
CREATE INDEX IF NOT EXISTS idx_sv2_net     ON company_scope USING GIST(net inet_ops) WHERE kind IN ('ip','cidr');
CREATE UNIQUE INDEX IF NOT EXISTS uq_sv2_value ON company_scope(company_id, kind, value) WHERE kind IN ('icp','keyword');
CREATE INDEX IF NOT EXISTS idx_sv2_icp ON company_scope(value) WHERE kind = 'icp';
CREATE INDEX IF NOT EXISTS idx_sv2_company ON company_scope(company_id);
CREATE INDEX IF NOT EXISTS idx_sv2_state   ON company_scope(company_id, state);

-- =====================================================================
-- B. 추론 탐색 계층
-- =====================================================================
CREATE TABLE IF NOT EXISTS explorations (
    id          BIGSERIAL PRIMARY KEY,
    description TEXT,
    goal        TEXT NOT NULL,
    status      TEXT NOT NULL DEFAULT 'open'
                  CHECK (status IN ('open','achieved','failed')),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- cold-digest (§2.3): per-task planner round counter — bumped once each time the
-- planner wakes and processes a round. Drives the ≥R cold-node debounce (measured in
-- this exploration's own rounds, not global node ids or wall-clock).
ALTER TABLE explorations ADD COLUMN IF NOT EXISTS round_no BIGINT NOT NULL DEFAULT 0;
DROP TRIGGER IF EXISTS trg_exp_upd ON explorations;
CREATE TRIGGER trg_exp_upd BEFORE UPDATE ON explorations
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE IF NOT EXISTS exploration_nodes (
    id             BIGSERIAL PRIMARY KEY,
    exploration_id BIGINT NOT NULL REFERENCES explorations(id) ON DELETE CASCADE,
    kind           TEXT NOT NULL,
    payload        JSONB NOT NULL DEFAULT '{}',
    priority       INT  NOT NULL DEFAULT 0,
    state          TEXT NOT NULL DEFAULT 'open',
    origin         TEXT,
    owner          TEXT,
    blocked_reason TEXT,
    delete_reason  TEXT,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    completed_at   TIMESTAMPTZ,
    CONSTRAINT ck_node_kind CHECK (kind IN ('begin','goal','intent','fact','finding','hint','digest')),
    CONSTRAINT ck_node_state CHECK (
        (kind='begin'   AND state IN ('open')) OR
        (kind='intent'  AND state IN ('open','running','paused','done','blocked','exhausted','stopped','deleted')) OR
        (kind='goal'    AND state IN ('open','met','abandoned')) OR
        (kind='fact'    AND state IN ('confirmed','dismissed','origin')) OR
        (kind='finding' AND state IN ('confirmed','dismissed')) OR
        (kind='hint'    AND state IN ('active','consumed')) OR
        (kind='digest'  AND state IN ('active','superseded'))
    )
);
ALTER TABLE exploration_nodes ADD COLUMN IF NOT EXISTS blocked_reason TEXT;
-- 의도 소프트 삭제(soft delete): state='deleted'일 때 delete_reason에 사용자가 입력한 삭제 사유를 기록한다.
ALTER TABLE exploration_nodes ADD COLUMN IF NOT EXISTS delete_reason TEXT;
-- cold-digest (§2.3/§5.3): content_version bumps on any change that could alter a
-- digest body (summary/state/confidence); cold_since_round stamps the planner round
-- a node most recently went from "has a live downstream branch" to none (NULL = hot).
ALTER TABLE exploration_nodes ADD COLUMN IF NOT EXISTS content_version  INT    NOT NULL DEFAULT 0;
ALTER TABLE exploration_nodes ADD COLUMN IF NOT EXISTS cold_since_round BIGINT;
-- ck_node_kind: existing installs predate the 'digest' kind — recreate to allow it.
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid='exploration_nodes'::regclass
          AND conname='ck_node_kind'
          AND pg_get_constraintdef(oid) NOT LIKE '%digest%'
    ) THEN
        ALTER TABLE exploration_nodes DROP CONSTRAINT ck_node_kind;
        ALTER TABLE exploration_nodes ADD CONSTRAINT ck_node_kind
            CHECK (kind IN ('begin','goal','intent','fact','finding','hint','digest'));
    END IF;
END $$;
-- ck_node_state: recreate when it lacks the 'paused' (older), 'superseded' (digest rev),
-- or 'deleted' (intent soft-delete rev) branches.
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid='exploration_nodes'::regclass
          AND conname='ck_node_state'
          AND (pg_get_constraintdef(oid) NOT LIKE '%paused%'
               OR pg_get_constraintdef(oid) NOT LIKE '%superseded%'
               OR pg_get_constraintdef(oid) NOT LIKE '%deleted%')
    ) THEN
        ALTER TABLE exploration_nodes DROP CONSTRAINT ck_node_state;
        ALTER TABLE exploration_nodes ADD CONSTRAINT ck_node_state CHECK (
            (kind='begin'   AND state IN ('open')) OR
            (kind='intent'  AND state IN ('open','running','paused','done','blocked','exhausted','stopped','deleted')) OR
            (kind='goal'    AND state IN ('open','met','abandoned')) OR
            (kind='fact'    AND state IN ('confirmed','dismissed','origin')) OR
            (kind='finding' AND state IN ('confirmed','dismissed')) OR
            (kind='hint'    AND state IN ('active','consumed')) OR
            (kind='digest'  AND state IN ('active','superseded'))
        );
    END IF;
END $$;
CREATE INDEX IF NOT EXISTS idx_expnodes_part     ON exploration_nodes(exploration_id, kind);
CREATE INDEX IF NOT EXISTS idx_expnodes_frontier ON exploration_nodes(exploration_id, priority DESC)
    WHERE kind='intent' AND state='open';
DROP TRIGGER IF EXISTS trg_expnodes_upd ON exploration_nodes;
CREATE TRIGGER trg_expnodes_upd BEFORE UPDATE ON exploration_nodes
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE IF NOT EXISTS exploration_edges (
    exploration_id BIGINT NOT NULL REFERENCES explorations(id) ON DELETE CASCADE,
    src_id         BIGINT NOT NULL REFERENCES exploration_nodes(id) ON DELETE CASCADE,
    dst_id         BIGINT NOT NULL REFERENCES exploration_nodes(id) ON DELETE CASCADE,
    rel            TEXT NOT NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (exploration_id, src_id, rel, dst_id),
    CONSTRAINT ck_edge_noself CHECK (src_id <> dst_id),
    CONSTRAINT ck_edge_rel CHECK (rel IN ('spawns','derived_from','yields','proves','covers'))
);
CREATE INDEX IF NOT EXISTS idx_expedges_src ON exploration_edges(src_id, rel);
CREATE INDEX IF NOT EXISTS idx_expedges_dst ON exploration_edges(dst_id, rel);
-- cold-digest (§1): the 'covers' relation (digest→member) postdates shipped installs,
-- whose rel CHECK is an inline auto-named constraint. Find and recreate it as ck_edge_rel.
DO $$
DECLARE cname text;
BEGIN
    SELECT conname INTO cname FROM pg_constraint
     WHERE conrelid='exploration_edges'::regclass AND contype='c'
       AND pg_get_constraintdef(oid) LIKE '%rel%'
       AND pg_get_constraintdef(oid) NOT LIKE '%covers%';
    IF cname IS NOT NULL THEN
        EXECUTE 'ALTER TABLE exploration_edges DROP CONSTRAINT '||quote_ident(cname);
        ALTER TABLE exploration_edges ADD CONSTRAINT ck_edge_rel
            CHECK (rel IN ('spawns','derived_from','yields','proves','covers'));
    END IF;
END $$;

CREATE TABLE IF NOT EXISTS exploration_anchors (
    node_id   BIGINT NOT NULL REFERENCES exploration_nodes(id) ON DELETE CASCADE,
    asset_id  BIGINT NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
    PRIMARY KEY (node_id, asset_id)
);
CREATE INDEX IF NOT EXISTS idx_anchor_asset ON exploration_anchors(asset_id);

-- intent_reflections: deterministic, per-intent terminal lessons (v0.4.100).
-- Written by the engine when an intent reaches any terminal state; read by the
-- planner/worker to avoid repeating a failed direction. Deliberately a table
-- (not a new exploration node kind) to avoid widening the node kind/state
-- constraints and UI surface.
CREATE TABLE IF NOT EXISTS intent_reflections (
    id               BIGSERIAL PRIMARY KEY,
    exploration_id   BIGINT NOT NULL REFERENCES explorations(id) ON DELETE CASCADE,
    intent_id        BIGINT NOT NULL REFERENCES exploration_nodes(id) ON DELETE CASCADE,
    dimension        TEXT NOT NULL DEFAULT '',
    terminal_state   TEXT NOT NULL DEFAULT '',
    terminal_reason  TEXT NOT NULL DEFAULT '',
    wrote_back       INT  NOT NULL DEFAULT 0,
    tool_calls       INT  NOT NULL DEFAULT 0,
    tool_errors      INT  NOT NULL DEFAULT 0,
    success          BOOLEAN NOT NULL DEFAULT false,
    hypothesis       TEXT NOT NULL DEFAULT '',
    success_criteria TEXT NOT NULL DEFAULT '',
    summary          TEXT NOT NULL DEFAULT '',
    lesson           TEXT NOT NULL DEFAULT '',
    asset_ids        JSONB NOT NULL DEFAULT '[]',
    payload          JSONB NOT NULL DEFAULT '{}',
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_intent_reflections_intent ON intent_reflections(intent_id);
CREATE INDEX IF NOT EXISTS idx_intent_reflections_exp ON intent_reflections(exploration_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_intent_reflections_dim ON intent_reflections(exploration_id, dimension, created_at DESC);

-- task_constraints: operator-authored operation constraints (allow/deny) for a task.
-- Extracted by the goals decomposer at round 0 (from goal/description), editable at
-- runtime by the main agent + 개요 「제약 관리」. Injected into the planner/worker system
-- prompt each round (config-gated) to keep exploration within the operator's boundary.
CREATE TABLE IF NOT EXISTS task_constraints (
    id             BIGSERIAL PRIMARY KEY,
    exploration_id BIGINT NOT NULL REFERENCES explorations(id) ON DELETE CASCADE,
    kind           TEXT NOT NULL CHECK (kind IN ('allow','deny')),
    text           TEXT NOT NULL,
    origin         TEXT,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_task_constraints_exp ON task_constraints(exploration_id);

CREATE TABLE IF NOT EXISTS activity (
    id                 BIGSERIAL PRIMARY KEY,
    exploration_id     BIGINT NOT NULL REFERENCES explorations(id) ON DELETE CASCADE,
    node_id            BIGINT REFERENCES exploration_nodes(id) ON DELETE SET NULL,
    worker             TEXT,
    kind               TEXT,
    tool               TEXT,
    tool_use_id        TEXT,
    is_error           BOOLEAN NOT NULL DEFAULT false,
    summary            TEXT,
    detail             TEXT,
    metadata           JSONB NOT NULL DEFAULT '{}',
    input_tokens       INTEGER,
    output_tokens      INTEGER,
    cache_read_tokens  INTEGER,
    cache_write_tokens INTEGER,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);
ALTER TABLE activity ADD COLUMN IF NOT EXISTS metadata JSONB NOT NULL DEFAULT '{}';
-- main_seg segments the main-agent session into resettable conversations: a new
-- main session bumps the segment so its transcript + activity start clean while the
-- task's graph/assets/goal are untouched. NULL == legacy rows == segment 0 (the
-- original session). Only worker='mainagent' rows carry it.
ALTER TABLE activity ADD COLUMN IF NOT EXISTS main_seg INTEGER;
CREATE INDEX IF NOT EXISTS idx_act_node  ON activity(exploration_id, node_id, id);
CREATE INDEX IF NOT EXISTS idx_act_since ON activity(exploration_id, id);
CREATE INDEX IF NOT EXISTS idx_act_tool_call ON activity(exploration_id, tool_use_id, id)
  WHERE kind IN ('tool_use', 'tool_result');
-- Main/Plan history pages filter by worker (both carry NULL node_id, so idx_act_node
-- can't distinguish them); this covers reverse pagination of those sessions.
CREATE INDEX IF NOT EXISTS idx_act_worker ON activity(exploration_id, worker, id);
-- Main-session pages filter by segment on top of worker='mainagent'; this partial
-- index covers reverse pagination within one segment.
CREATE INDEX IF NOT EXISTS idx_act_main_seg ON activity(exploration_id, main_seg, id)
    WHERE worker='mainagent';
-- Task-list polls aggregate result usage and find the latest event repeatedly.
-- Cover the token columns for index-only aggregation and the timestamp order for
-- per-exploration latest-activity lookups.
CREATE INDEX IF NOT EXISTS idx_act_result_usage ON activity(exploration_id)
    INCLUDE (input_tokens, output_tokens, cache_read_tokens, cache_write_tokens)
    WHERE kind='result';
CREATE INDEX IF NOT EXISTS idx_act_latest ON activity(exploration_id, created_at DESC);

-- main_sessions records the resettable main-agent conversation segments of a task.
-- Segment 0 (the original session) is implicit and never stored; this table holds
-- only the extra segments created by "새 대화" (seq >= 1). The current segment is
-- MAX(seq) or 0. Each segment gets its own transcript file + activity slice; the
-- task's exploration graph/assets/goal are shared and never reset.
CREATE TABLE IF NOT EXISTS main_sessions (
    exploration_id BIGINT NOT NULL REFERENCES explorations(id) ON DELETE CASCADE,
    seq            INTEGER NOT NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (exploration_id, seq)
);

-- =====================================================================
-- C. LLM profiles
-- =====================================================================
CREATE TABLE IF NOT EXISTS settings (
    key        TEXT PRIMARY KEY,
    value      TEXT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS llm_profiles (
    id               BIGSERIAL PRIMARY KEY,
    name             TEXT NOT NULL UNIQUE,
    format           TEXT NOT NULL CHECK (format IN ('openai','anthropic','openai-responses')),
    base_url         TEXT,
    proxy            TEXT,
    model            TEXT NOT NULL,
    api_key          TEXT,
    api_key_hint     TEXT,
    rate_per_second  DOUBLE PRECISION NOT NULL DEFAULT 0,
    rate_per_minute  DOUBLE PRECISION NOT NULL DEFAULT 0,
    context_window_k INTEGER NOT NULL DEFAULT 0,
    -- 사고(thinking) 파라미터를 두 독립 필드로 분리한다: thinking_type=사고 스위치(''/disabled/enabled),
    -- reasoning_effort=사고 강도(''/low/medium/high/xhigh/max)로 서로 영향을 주지 않는다.
    reasoning_effort TEXT NOT NULL DEFAULT '',
    thinking_type    TEXT NOT NULL DEFAULT '',
    is_default       BOOLEAN NOT NULL DEFAULT false,
    -- 라운드로빈(장애 조치) 파라미터, docs/LLM轮询设计.md 참고:
    --   priority     우선순위. 클수록 먼저 선택된다. 활성 설정(is_default)은 이 값과 무관하게 항상 체인 맨 앞에 온다.
    --   pool_exclude true=장애 조치 대상에서 제외한다(단, agent/작업에서 명시적으로 바인딩해 사용하는 것은 가능).
    priority         INTEGER NOT NULL DEFAULT 0,
    pool_exclude     BOOLEAN NOT NULL DEFAULT false,
    -- streaming=true(기본값)이면 스트리밍 SSE를 사용하고, false이면 비스트리밍(stream:false, 일괄 JSON)으로 처리한다.
    streaming        BOOLEAN NOT NULL DEFAULT true,
    -- 단일 응답의 최대 출력 토큰 수. 0=해당 필드를 전송하지 않고 서버 기본값에 맡긴다(기존 동작 유지).
    -- context_window_k(모델 전체 컨텍스트 용량, 로컬 압축 임계값 계산용)와는 별개이며, 이 값은 요청에 포함되어 전송된다.
    max_tokens       INTEGER NOT NULL DEFAULT 0,
    -- 출력 상한에 사용할 요청 필드명. format='openai'에만 적용된다:
    --   ''                      = max_tokens(기본값, 대부분의 게이트웨이와 호환)
    --   'max_completion_tokens' = 신규 필드. OpenAI 추론 모델(o 시리즈/GPT-5)은 이 필드만 인식하며,
    --                             max_tokens를 보내면 unsupported_parameter로 거부된다.
    -- anthropic(max_tokens 필수)과 openai-responses(max_output_tokens)는 고유 필드명을 사용하므로 이 값의 영향을 받지 않는다.
    max_tokens_field TEXT NOT NULL DEFAULT '',
    -- 사용자 지정 세션 헤더: 비어 있지 않으면 매 요청에 해당 이름의 HTTP 헤더를 추가하며 값은 현재 실행 중인 session id
    -- (채팅 세션/worker 의도)다. session-id 헤더로 프롬프트 캐싱이나 고정 라우팅을 수행하는 게이트웨이용. ''=전송 안 함.
    session_header_key TEXT NOT NULL DEFAULT '',
    -- LLM 요청의 User-Agent. ''=덮어쓰지 않음(SDK/Go 기본값 유지), 비어 있지 않으면 매 요청에 해당 값을 전송한다.
    -- Go-http-client 기본 UA를 차단하는 게이트웨이/WAF 환경에서 사용한다. agent.Config.UserAgent 참고.
    user_agent         TEXT NOT NULL DEFAULT '',
    -- 재시도 오버라이드: 횟수 0=전역 기본값/-1=비활성화/>0=해당 값, 간격 0=기본 지수 백오프/>0=고정 밀리초.
    -- 세 그룹은 각각 연결 재시도, 빈 응답 재시도, 동일 provider 안전 구간 재시도에 대응한다. 자세한 내용은 아래 ALTER 주석 참고.
    retry_connect_attempts    INTEGER NOT NULL DEFAULT 0,
    retry_connect_interval_ms INTEGER NOT NULL DEFAULT 0,
    retry_empty_attempts      INTEGER NOT NULL DEFAULT 0,
    retry_empty_interval_ms   INTEGER NOT NULL DEFAULT 0,
    retry_stream_attempts     INTEGER NOT NULL DEFAULT 0,
    retry_stream_interval_ms  INTEGER NOT NULL DEFAULT 0,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_llm_one_default ON llm_profiles(is_default) WHERE is_default;
DROP TRIGGER IF EXISTS trg_llm_upd ON llm_profiles;
CREATE TRIGGER trg_llm_upd BEFORE UPDATE ON llm_profiles
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();
-- 라운드로빈 우선순위/제외 플래그. 기존 DB 보완용. 기본 0 / false = 모든 설정이 라운드로빈에 참여한다.
ALTER TABLE llm_profiles ADD COLUMN IF NOT EXISTS priority     INTEGER NOT NULL DEFAULT 0;
ALTER TABLE llm_profiles ADD COLUMN IF NOT EXISTS pool_exclude BOOLEAN NOT NULL DEFAULT false;
-- 스트리밍 스위치. 기존 DB 보완용. 기본 true = 기존 스트리밍 동작 유지로 기존 설정이 무중단 업그레이드된다.
ALTER TABLE llm_profiles ADD COLUMN IF NOT EXISTS streaming    BOOLEAN NOT NULL DEFAULT true;
-- format 제약을 확장해 openai-responses(OpenAI Responses API)를 허용한다. 기존 DB 보완용.
-- 매 기동 시 실행되며 멱등하다: 기존 CHECK를 삭제한 뒤 3개 값을 포함한 새 CHECK를 생성한다.
ALTER TABLE llm_profiles DROP CONSTRAINT IF EXISTS llm_profiles_format_check;
ALTER TABLE llm_profiles ADD  CONSTRAINT llm_profiles_format_check
    CHECK (format IN ('openai','anthropic','openai-responses'));

-- 출력 상한 및 필드명. 기존 DB 보완용. 기본 0 / '' = 상한 미전송 및 max_tokens 필드명 유지로
-- 기존 설정 동작이 완전히 동일하게 유지된다.
ALTER TABLE llm_profiles ADD COLUMN IF NOT EXISTS max_tokens       INTEGER NOT NULL DEFAULT 0;
ALTER TABLE llm_profiles ADD COLUMN IF NOT EXISTS max_tokens_field TEXT    NOT NULL DEFAULT '';
-- format과 동일: 삭제 후 재생성으로 매 기동 시 멱등성을 보장한다.
ALTER TABLE llm_profiles DROP CONSTRAINT IF EXISTS llm_profiles_max_tokens_field_check;
ALTER TABLE llm_profiles ADD  CONSTRAINT llm_profiles_max_tokens_field_check
    CHECK (max_tokens_field IN ('','max_completion_tokens'));
ALTER TABLE llm_profiles DROP CONSTRAINT IF EXISTS llm_profiles_max_tokens_check;
ALTER TABLE llm_profiles ADD  CONSTRAINT llm_profiles_max_tokens_check
    CHECK (max_tokens >= 0);
-- 사용자 지정 세션 헤더명. 기존 DB 보완용. 기본 '' = 미전송으로 기존 설정 동작 유지.
ALTER TABLE llm_profiles ADD COLUMN IF NOT EXISTS session_header_key TEXT NOT NULL DEFAULT '';
-- LLM 요청 User-Agent. 기존 DB 보완용. 기본 '' = 덮어쓰지 않음(SDK/Go 기본값 유지)으로 기존 동작 유지.
-- 비어 있지 않으면 agent의 RoundTripper가 매 모델 요청에 해당 UA를 주입해 기본 UA를 차단하는 게이트웨이/WAF를 우회한다.
ALTER TABLE llm_profiles ADD COLUMN IF NOT EXISTS user_agent TEXT NOT NULL DEFAULT '';
-- 요청 이력에서 thinking 블록 제거(anthropic 포맷 전용). 기본 false = 공식 프로토콜 시맨틱 유지.
-- 서드파티 anthropic 호환 엔드포인트(DeepSeek/Zen 등)는 thinking 재전송을 요구하지 않으며, 실측 결과 재전송된 thinking이
-- 긴 세션 입력 토큰의 40% 이상을 차지하므로 활성화 시 순수 비용 절감 효과가 있다(docs/capability-control-experiment-dvwa-2026-12-16.md).
ALTER TABLE llm_profiles ADD COLUMN IF NOT EXISTS strip_history_thinking BOOLEAN NOT NULL DEFAULT false;

-- 단일 설정의 재시도 오버라이드(docs/LLM重试设计.md 참고). 세 그룹 각각 '횟수 + 고정 간격' 한 쌍으로 구성되며
-- 시맨틱은 통일된다: 횟수 0=전역 기본값, -1=해당 계층 재시도 비활성화, >0=해당 값 사용. 간격 0=해당 계층의
-- 기본 지수 백오프, >0=지정된 고정 밀리초 사용. 모두 기본 0이므로 기존 DB/설정의 동작은 변하지 않는다.
--   connect = 연결 재시도(SDK doStream: 연결 재설정/타임아웃/429/5xx, 스트림 시작 전)
--   empty   = 빈 응답 재시도(SDK: 완료되었으나 content block이 없는 경우, openai 포맷 전용)
--   stream  = 동일 provider 안전 구간 재시도(본 프로젝트 task_llm: 출력 전달 전 스트림 단절 재전송)
ALTER TABLE llm_profiles ADD COLUMN IF NOT EXISTS retry_connect_attempts    INTEGER NOT NULL DEFAULT 0;
ALTER TABLE llm_profiles ADD COLUMN IF NOT EXISTS retry_connect_interval_ms INTEGER NOT NULL DEFAULT 0;
ALTER TABLE llm_profiles ADD COLUMN IF NOT EXISTS retry_empty_attempts      INTEGER NOT NULL DEFAULT 0;
ALTER TABLE llm_profiles ADD COLUMN IF NOT EXISTS retry_empty_interval_ms   INTEGER NOT NULL DEFAULT 0;
ALTER TABLE llm_profiles ADD COLUMN IF NOT EXISTS retry_stream_attempts     INTEGER NOT NULL DEFAULT 0;
ALTER TABLE llm_profiles ADD COLUMN IF NOT EXISTS retry_stream_interval_ms  INTEGER NOT NULL DEFAULT 0;
-- format과 동일: 삭제 후 재생성으로 매 기동 시 멱등성 보장. 횟수 하한은 -1(비활성화), 간격은 음수 불가.
ALTER TABLE llm_profiles DROP CONSTRAINT IF EXISTS llm_profiles_retry_check;
ALTER TABLE llm_profiles ADD  CONSTRAINT llm_profiles_retry_check CHECK (
    retry_connect_attempts >= -1 AND retry_empty_attempts >= -1 AND retry_stream_attempts >= -1
    AND retry_connect_interval_ms >= 0 AND retry_empty_interval_ms >= 0 AND retry_stream_interval_ms >= 0);

-- 공급업체 프리셋 출처(v0.4.91, #LLM 설정 리팩터링): 해당 설정이 llmpresets 패키지의 어느 프리셋에서
-- 유래했는지 기록한다. 표시/마법사 연결 용도이며 provider 구성에는 관여하지 않는다. '' = 수동 설정 또는 기존 데이터.
ALTER TABLE llm_profiles ADD COLUMN IF NOT EXISTS preset_id TEXT NOT NULL DEFAULT '';

-- LLM 프로필 단위 독립 프롬프트(v0.4.121): 해당 설정이 Agent에 명시적으로 바인딩되거나('상속 시에도 적용'
-- 활성화 후 실제로 선택될 때) 순수 텍스트로 해당 Agent의 system prompt에 부착된다.
-- '' = 미설정이며 기존 동작이 바이트 단위로 동일하게 유지된다. 순수 텍스트이므로 Go 템플릿 렌더링 없이 {{.Var}}를 원형 유지한다.
ALTER TABLE llm_profiles ADD COLUMN IF NOT EXISTS prompt TEXT NOT NULL DEFAULT '';
-- 삽입 위치: '' = 미설정(prompt=''와 반드시 함께 나타나야 함), prepend/append/replace 중 택 1.
--   prepend = 본문 맨 앞, append = 본문+스킬 인덱스 뒤·코드 고정 꼬리말 앞, replace = 본문 대체
--   (스킬 인덱스와 코드 고정 꼬리말은 유지된다).
ALTER TABLE llm_profiles ADD COLUMN IF NOT EXISTS prompt_mode TEXT NOT NULL DEFAULT '';
-- 상속 시에도 적용: false(기본값) = agents.llm_profile_id에 명시적으로 바인딩된 경우에만 주입한다.
-- true = 작업 체인/전역 기본값으로 실제 선택될 때도 주입한다(세션 pin은 항상 명시적 바인딩으로 간주).
ALTER TABLE llm_profiles ADD COLUMN IF NOT EXISTS prompt_apply_inherited BOOLEAN NOT NULL DEFAULT false;
-- format과 동일: 삭제 후 재생성으로 매 기동 시 멱등성 보장.
ALTER TABLE llm_profiles DROP CONSTRAINT IF EXISTS llm_profiles_prompt_mode_check;
ALTER TABLE llm_profiles ADD  CONSTRAINT llm_profiles_prompt_mode_check
    CHECK (prompt_mode IN ('','prepend','append','replace'));
ALTER TABLE llm_profiles DROP CONSTRAINT IF EXISTS llm_profiles_prompt_len_check;
ALTER TABLE llm_profiles ADD  CONSTRAINT llm_profiles_prompt_len_check
    CHECK (char_length(prompt) <= 65535);
-- 상호 동치: 본문이 있으면 모드도 있어야 하고, 본문이 없으면 모드도 비어야 한다('텍스트만 저장되고 미적용되는' 죽은 상태 방지).
ALTER TABLE llm_profiles DROP CONSTRAINT IF EXISTS llm_profiles_prompt_pair_check;
ALTER TABLE llm_profiles ADD  CONSTRAINT llm_profiles_prompt_pair_check
    CHECK ((prompt = '') = (prompt_mode = ''));

-- 네이티브 비전 기능(v0.4.123): vision_mode는 사용자 3상태(''=자동/on=지원/off=미지원),
-- vision_probe는 '비전 테스트' 탐지 캐시 결과(''=미측정·무효/on/off),
-- vision_probe_sig는 탐지 시점의 설정 지문(format|base_url|model)이다. 설정이 바뀌어 지문이
-- 일치하지 않으면 결과가 무효화되며 다음 저장 시 다시 탐지한다. 기본 빈 문자열 = 모두 자동 추론으로
-- 기존 설정 동작이 유지된다(텍스트 전용 모델 요청에는 이미지가 포함되지 않는다).
ALTER TABLE llm_profiles ADD COLUMN IF NOT EXISTS vision_mode TEXT NOT NULL DEFAULT '';
ALTER TABLE llm_profiles ADD COLUMN IF NOT EXISTS vision_probe TEXT NOT NULL DEFAULT '';
ALTER TABLE llm_profiles ADD COLUMN IF NOT EXISTS vision_probe_sig TEXT NOT NULL DEFAULT '';
-- 삭제 후 재생성으로 매 기동 시 멱등성 보장.
ALTER TABLE llm_profiles DROP CONSTRAINT IF EXISTS llm_profiles_vision_mode_check;
ALTER TABLE llm_profiles ADD  CONSTRAINT llm_profiles_vision_mode_check
    CHECK (vision_mode IN ('','on','off'));
ALTER TABLE llm_profiles DROP CONSTRAINT IF EXISTS llm_profiles_vision_probe_check;
ALTER TABLE llm_profiles ADD  CONSTRAINT llm_profiles_vision_probe_check
    CHECK (vision_probe IN ('','on','off'));

-- 자산 URL 구조 지문(v0.4.94 경험 계층): 64-bit simhash(경로 세그먼트 정규화+파라미터명+title/길이
-- 버킷화). 동일 root_domain 내 해밍 거리가 가까운 endpoint를 같은 클러스터로 묶어 변종 분석 시 유사 엔드포인트 탐색에 쓴다.
ALTER TABLE assets ADD COLUMN IF NOT EXISTS simhash BIGINT NOT NULL DEFAULT 0;
CREATE INDEX IF NOT EXISTS idx_assets_root_simhash ON assets(root_domain, type, simhash) WHERE simhash <> 0;

-- Playbook 무기함(v0.4.94 경험 계층): validator PASS를 받은 critical/high 제보에서 성공 공격 체인
-- 스냅샷을 자동 축적한다. 유사 대상(동일 기술 스택/동일 루트 도메인)에 의도를 배정할 때 Top3를 planner 현황에 주입한다.
CREATE TABLE IF NOT EXISTS playbooks (
    id          BIGSERIAL PRIMARY KEY,
    name        TEXT NOT NULL DEFAULT '',
    key         TEXT NOT NULL DEFAULT '',
    vulnclass   TEXT NOT NULL DEFAULT '',
    severity    TEXT NOT NULL DEFAULT '',
    root_domain TEXT NOT NULL DEFAULT '',
    techs       TEXT[] NOT NULL DEFAULT '{}',
    url_pattern TEXT NOT NULL DEFAULT '',
    steps       JSONB NOT NULL DEFAULT '[]',
    finding_id  BIGINT,
    task_id     BIGINT,
    used_count  INTEGER NOT NULL DEFAULT 1,
    last_used_at TIMESTAMPTZ,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_playbooks_key ON playbooks(key, root_domain);
CREATE INDEX IF NOT EXISTS idx_playbooks_tech ON playbooks USING gin(techs);


-- 사고 스위치 필드 thinking_type은 기존 단일 reasoning_effort 시맨틱에서 일회성으로 분리되었다.
-- schema.sql은 매 기동 시 실행되므로 마이그레이션은 단 한 번만 실행되어야 한다: 해당 컬럼이 아직 없을 때만 백필하며,
-- 그렇지 않으면 매 기동 시 사용자가 나중에 수동 설정한 조합을 덮어쓰게 된다. 기존 reasoning_effort 시맨틱:
--   'off'                    → 명시적 비활성화 → thinking_type='disabled', 강도 초기화
--   'low/medium/high/max'    → 활성화+강도    → thinking_type='enabled', 강도 유지
--   ''                       → 미전송         → 둘 다 빈 문자열(기본값)
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_name = 'llm_profiles' AND column_name = 'thinking_type'
    ) THEN
        ALTER TABLE llm_profiles ADD COLUMN thinking_type TEXT NOT NULL DEFAULT '';
        UPDATE llm_profiles SET thinking_type = 'enabled'
            WHERE reasoning_effort IN ('low','medium','high','max');
        UPDATE llm_profiles SET thinking_type = 'disabled', reasoning_effort = ''
            WHERE reasoning_effort = 'off';
    END IF;
END $$;

-- LLM 라운드로빈 서킷 브레이커 상태: 특정 설정이 연속 실패(잔액 부족/키 만료/속도 제한)하면 쿨다운에 진입해
-- 쿨다운 기간 동안 라운드로빈에서 건너뛴다. 메모리 상태가 기준이며 DB 저장은 재시작 시 쿨다운 창이 유실되지 않게
-- 하기 위함이다. 로드 시 아직 만료되지 않은 행(open_until > now)만 읽고, 만료된 행은 정상 상태로 복귀해 다음 호출에서 반열림(half-open) 탐지를 수행한다.
CREATE TABLE IF NOT EXISTS llm_profile_health (
    profile_id  BIGINT PRIMARY KEY REFERENCES llm_profiles(id) ON DELETE CASCADE,
    fails       INTEGER NOT NULL DEFAULT 0,  -- 현재 연속 실패 횟수(성공 시 0으로 초기화)
    trips       INTEGER NOT NULL DEFAULT 0,  -- 누적 차단 횟수, 쿨다운 시간 지수 백오프에 사용
    open_until  TIMESTAMPTZ,                 -- 쿨다운 종료 시각. NULL/만료 = 미차단
    last_error  TEXT NOT NULL DEFAULT '',
    last_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- =====================================================================
-- D. 작업 계층
-- =====================================================================
-- Global task categories are intentionally independent from task templates.
-- Deleting a category only moves its tasks back to the uncategorized bucket.
CREATE TABLE IF NOT EXISTS task_categories (
    id         BIGSERIAL PRIMARY KEY,
    name       TEXT NOT NULL,
    nkey       TEXT NOT NULL UNIQUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_task_categories_name ON task_categories(name, id);
DROP TRIGGER IF EXISTS trg_task_categories_upd ON task_categories;
CREATE TRIGGER trg_task_categories_upd BEFORE UPDATE ON task_categories
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE IF NOT EXISTS tasks (
    id             BIGSERIAL PRIMARY KEY,
    name           TEXT NOT NULL DEFAULT '',
    category_id    BIGINT REFERENCES task_categories(id) ON DELETE SET NULL,
    description    TEXT NOT NULL,
    goal           TEXT NOT NULL,
    exploration_id BIGINT NOT NULL UNIQUE
                     REFERENCES explorations(id) ON DELETE RESTRICT,
    status         TEXT NOT NULL DEFAULT 'created'
                     CHECK (status IN ('created','running','paused','done','failed','timeout')),
    paused         BOOLEAN NOT NULL DEFAULT false,
    -- 일시 중지 시작 시각: 재개 시 이 값을 기준으로 일시 중지 시간을 작업 deadline 예산에서 제외한다.
    paused_at      TIMESTAMPTZ,
    queued         BOOLEAN NOT NULL DEFAULT false,
    queued_at      TIMESTAMPTZ,
    queue_mode     TEXT NOT NULL DEFAULT '',
    llm_profile_id BIGINT REFERENCES llm_profiles(id) ON DELETE SET NULL,
    active_llm_profile_id BIGINT REFERENCES llm_profiles(id) ON DELETE SET NULL,
    llm_chain_revision BIGINT NOT NULL DEFAULT 0,
    company_id     BIGINT REFERENCES companies(id) ON DELETE SET NULL,
    parent_ref     TEXT,
    timeout_seconds INTEGER NOT NULL DEFAULT 0,
    plan_heartbeat_seconds INTEGER NOT NULL DEFAULT 300,
    coverage_enabled BOOLEAN NOT NULL DEFAULT true,
    pinned_at      TIMESTAMPTZ,
    first_run_at   TIMESTAMPTZ,
    deadline_at    TIMESTAMPTZ,
    archived_at    TIMESTAMPTZ,
    deleted_at     TIMESTAMPTZ,
    completed_at   TIMESTAMPTZ,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_tasks_alive  ON tasks(created_at DESC) WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_tasks_status ON tasks(status)          WHERE deleted_at IS NULL;
DROP TRIGGER IF EXISTS trg_tasks_upd ON tasks;
CREATE TRIGGER trg_tasks_upd BEFORE UPDATE ON tasks
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();
-- planner 하트비트 트리거 간격(초). 기존 DB 보완용. 기본 300s(5분). docs/planner-trigger-impl-plan.md 참고.
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS plan_heartbeat_seconds INTEGER NOT NULL DEFAULT 300;
-- 동시 실행 상한 대기 상태. 기존 DB 보완용. true=동시성 상한으로 대기 중이며 빈 슬롯이 생기면 자동 시작한다.
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS queued BOOLEAN NOT NULL DEFAULT false;
-- 자산 커버리지 기능 스위치. 기존 DB 보완용. true(기본값)=테스트 커버리지 계산/표시, 테스트 범위 자동 누적,
-- agent에 add_task_scope/list_untested_assets 개방. false=모두 비활성화(task_scope.go 참고).
-- 기존 작업은 기본 true로 기존 동작을 유지하며, company 연결(task_scope kind=company)은 이 스위치의 영향을 받지 않는다.
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS coverage_enabled BOOLEAN NOT NULL DEFAULT true;
-- queued_at makes admission FIFO reflect the actual enqueue order rather than the
-- task creation order. queue_mode distinguishes first bootstrap from resuming an
-- exploration that already owns goals/history.
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS queued_at TIMESTAMPTZ;
-- 작업 단위 대상 로그인 자격 증명(v0.4.8): worker가 먼저 로그인한 뒤 테스트한다. password/totp_secret은
-- DB에만 저장되며 모든 API 응답에서 마스킹된다(db/task_auth.go 참고). NULL=미설정.
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS auth_config JSONB;

-- 작업 단위 다중 역할 테스트 자격 증명 풀(#24): 작업마다 admin/user_a/user_b 등 이름 붙인 자격 증명을 설정할 수 있다.
-- config는 TaskAuthConfig의 DBValue 형태를 재사용한다(비밀값 포함, API DTO에는 has_* 플래그만 반환).
-- status: pending | ok | failed | locked. secret_hash는 자격 증명 변경 시 서킷 브레이커를 자동 리셋하는 데 쓴다.
CREATE TABLE IF NOT EXISTS task_credentials (
    id             BIGSERIAL PRIMARY KEY,
    task_id        BIGINT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    role           TEXT NOT NULL,
    config         JSONB NOT NULL DEFAULT '{}',
    status         TEXT NOT NULL DEFAULT 'pending',
    last_checked_at TIMESTAMPTZ,
    last_error     TEXT NOT NULL DEFAULT '',
    failure_count  INT NOT NULL DEFAULT 0,
    locked_until   TIMESTAMPTZ,
    secret_hash    TEXT NOT NULL DEFAULT '',
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT ck_task_credential_role CHECK (role ~ '^[A-Za-z][A-Za-z0-9_-]{0,31}$'),
    CONSTRAINT ck_task_credential_status CHECK (status IN ('pending','ok','failed','locked')),
    CONSTRAINT uq_task_credential_role UNIQUE (task_id, role)
);
CREATE INDEX IF NOT EXISTS idx_task_credentials_task ON task_credentials(task_id);
-- 작업 구성 시 이그레스 영수증(issue #39): 최근 Agent 조립 시 실제 주입된 이그레스 설정 스냅샷.
-- 기록 시점에 이미 마스킹 완료(프록시 사용자명/비밀번호 제외)된 읽기 전용 파생 데이터. NULL=미구성 또는 아카이브 무효화.
-- 의도적으로 taskCols/scanTask에 포함하지 않는다: 작업 목록 핫 경로에서 파싱할 필요가 없으며 별도 좁은 쿼리로 읽는다.
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS egress_snapshot JSONB;
-- SRC/버그바운티 program profile(v0.4.112): 작업 단위 플랫폼/handle/scope/excluded/RPS/허용 스캐너/
-- dry-run/allow_race. NULL=미설정(기존 작업 동작 변화 없음). 기록 시 길이와 열거형을 검증하며
-- 자격 증명은 포함하지 않는다. taskCols/scanTask 핫 경로에 넣지 않고 별도 좁은 쿼리로 읽는다.
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS program_profile JSONB;
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS queue_mode TEXT NOT NULL DEFAULT '';
-- 일시 중지 시작 시각. 기존 DB 보완용. NULL=현재 일시 중지 상태 아님. 재개 시 (now-paused_at)만큼
-- deadline_at을 연장해 대기 시간 동안 작업의 유효 실행 예산이 소모되지 않도록 한다.
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS paused_at TIMESTAMPTZ;
-- 누적 일시 중지 초(v0.9.90): 분 단위 예산 = 최초 실행 이후 경과 시간 - 누적 일시 중지 - 현재 일시 중지.
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS paused_total_seconds BIGINT NOT NULL DEFAULT 0;
-- 피크/오프피크 요금 스케줄링: 사용자 paused와 독립적인 시스템 단위 일시 중지 플래그. peak_hold=true이면 엔진이 실행되지 않으며,
-- 사용자의 Resume은 paused만 해제하고 peak_hold는 유지한다(피크 시간대이면 계속 대기).
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS peak_hold BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS peak_hold_at TIMESTAMPTZ;
-- 선택적 작업 이름. 기존 DB 보완용. 빈 문자열=미지정이며 프런트엔드 표시 시 설명으로 폴백한다.
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS name TEXT NOT NULL DEFAULT '';
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS category_id BIGINT REFERENCES task_categories(id) ON DELETE SET NULL;
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS pinned_at TIMESTAMPTZ;
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS active_llm_profile_id BIGINT REFERENCES llm_profiles(id) ON DELETE SET NULL;
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS llm_chain_revision BIGINT NOT NULL DEFAULT 0;
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS archived_at TIMESTAMPTZ;
CREATE INDEX IF NOT EXISTS idx_tasks_category ON tasks(category_id, created_at DESC)
    WHERE deleted_at IS NULL AND category_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_tasks_pinned ON tasks(pinned_at DESC)
    WHERE deleted_at IS NULL AND pinned_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_tasks_archived ON tasks(archived_at DESC)
    WHERE archived_at IS NOT NULL;

-- ── 자율 진행(Autopilot) ──────────────────────────────────────────────
-- autopilot: 작업 단위 스위치. 정체 시 자동 재계획, deadline 자동 연장, '신규 발견 없음'으로 인한
-- 자동 종료 억제(server/autopilot.go 참고). 플랫폼 승인 게이트는 우회하지 않으며 공개판 승인 게이트와 동일하다.
-- autopilot_extensions: deadline 자동 연장 횟수. 작업 재개(부활) 시 0으로 초기화되어(ApplyTaskAdmission 참고)
-- 장시간 실행되는 작업이 무한 연장되는 것을 방지한다.
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS autopilot BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS autopilot_extensions INTEGER NOT NULL DEFAULT 0;
CREATE INDEX IF NOT EXISTS idx_tasks_autopilot ON tasks(created_at DESC)
    WHERE autopilot AND deleted_at IS NULL;

-- 작업 종료 사유(배치7 A10, 내부판 v0.12.72 이식): 종료 시 사유 코드를 DB에 기록해 프런트엔드에서 일괄 '시간 초과' 대신
-- '수동 중지/라운드 상한/예산 소진/마감 도달'로 구분 표시한다. 빈 문자열=기존 데이터
-- (구 문구로 폴백).
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS terminal_reason TEXT NOT NULL DEFAULT '';
-- 종료 상태에서 재개(reopen)한 횟수: 관측 지표이며 강제 상한은 두지 않는다(배치7 A11).
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS reopen_count INTEGER NOT NULL DEFAULT 0;

-- 자율 진행 의사결정 이력: 활성화/비활성화, 정체 깨우기, deadline 연장, 종료 억제.
-- task_id는 task_progress/intercept_pending의 규약에 맞춰 TEXT를 사용한다(외래 키 미설정,
-- 작업 영구 삭제 시 DeleteTaskCascade에서 정리한다).
CREATE TABLE IF NOT EXISTS autopilot_events (
    id         BIGSERIAL PRIMARY KEY,
    task_id    TEXT NOT NULL,
    kind       TEXT NOT NULL,
    detail     TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_autopilot_events_task ON autopilot_events(task_id, id DESC);

-- Cold task archives retain only compact metadata in PostgreSQL. The complete
-- task payload lives in a versioned .tar.zst package under data/archives/tasks.
-- task_id stays unique so an operation can be retried safely after a restart.
CREATE TABLE IF NOT EXISTS task_archives (
    id                         BIGSERIAL PRIMARY KEY,
    task_id                    BIGINT NOT NULL UNIQUE REFERENCES tasks(id) ON DELETE CASCADE,
    state                      TEXT NOT NULL DEFAULT 'archive_queued' CHECK (state IN (
                                   'archive_queued','archiving','archive_failed','ready',
                                   'restore_queued','restoring','restore_failed',
                                   'delete_queued','deleting','delete_failed'
                               )),
    phase                      TEXT NOT NULL DEFAULT 'queued',
    progress                   INTEGER NOT NULL DEFAULT 0 CHECK (progress BETWEEN 0 AND 100),
    error                      TEXT NOT NULL DEFAULT '',
    warnings                   JSONB NOT NULL DEFAULT '[]',
    format_version             INTEGER NOT NULL DEFAULT 2,
    archive_path               TEXT NOT NULL DEFAULT '',
    sha256                     TEXT NOT NULL DEFAULT '',
    original_size              BIGINT NOT NULL DEFAULT 0,
    compressed_size            BIGINT NOT NULL DEFAULT 0,
    task_name                  TEXT NOT NULL DEFAULT '',
    task_description           TEXT NOT NULL DEFAULT '',
    task_goal                  TEXT NOT NULL DEFAULT '',
    original_status            TEXT NOT NULL DEFAULT '',
    category_id_snapshot       BIGINT,
    category_name_snapshot     TEXT NOT NULL DEFAULT '',
    source_task_ids            BIGINT[] NOT NULL DEFAULT '{}',
    remaining_timeout_seconds  BIGINT NOT NULL DEFAULT 0,
    data_counts                JSONB NOT NULL DEFAULT '{}',
    aggregate_stats            JSONB NOT NULL DEFAULT '{}',
    archived_at                TIMESTAMPTZ,
    requested_at               TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_at                 TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at                 TIMESTAMPTZ NOT NULL DEFAULT now()
);
ALTER TABLE task_archives ALTER COLUMN format_version SET DEFAULT 2;
CREATE INDEX IF NOT EXISTS idx_task_archives_state ON task_archives(state, requested_at, id);
CREATE INDEX IF NOT EXISTS idx_task_archives_archived ON task_archives(archived_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_task_archives_sources ON task_archives USING GIN(source_task_ids);
DROP TRIGGER IF EXISTS trg_task_archives_upd ON task_archives;
CREATE TRIGGER trg_task_archives_upd BEFORE UPDATE ON task_archives
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- Reusable task description/goal presets. nkey is the normalized, case-insensitive
-- identity used to reject visually equivalent duplicate names.
CREATE TABLE IF NOT EXISTS task_templates (
    id          BIGSERIAL PRIMARY KEY,
    name        TEXT NOT NULL,
    nkey        TEXT NOT NULL UNIQUE,
    description TEXT NOT NULL,
    goal        TEXT NOT NULL,
    -- 프리셋 작업 분류. 분류 삭제 시 NULL로 설정한다(tasks.category_id와 동일하게 차단하지 않음).
    category_id     BIGINT REFERENCES task_categories(id) ON DELETE SET NULL,
    -- 프리셋 작업 단위 차단/허용 규칙 스냅샷(AssetInterceptRuleInput 배열). 템플릿 적용 시 새 작업에 주입한다.
    intercept_rules JSONB NOT NULL DEFAULT '[]',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- 기존 DB 보완(이미 배포된 버전에 IF NOT EXISTS로 컬럼 추가).
ALTER TABLE task_templates ADD COLUMN IF NOT EXISTS category_id BIGINT REFERENCES task_categories(id) ON DELETE SET NULL;
ALTER TABLE task_templates ADD COLUMN IF NOT EXISTS intercept_rules JSONB NOT NULL DEFAULT '[]';
CREATE INDEX IF NOT EXISTS idx_task_templates_updated ON task_templates(updated_at DESC, id DESC);
DROP TRIGGER IF EXISTS trg_task_templates_upd ON task_templates;
CREATE TRIGGER trg_task_templates_upd BEFORE UPDATE ON task_templates
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- Direct, read-only task context inheritance. Relations are intentionally not
-- recursive: a task sees only the source tasks explicitly chosen at creation.
CREATE TABLE IF NOT EXISTS task_relations (
    task_id        BIGINT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    source_task_id BIGINT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (task_id, source_task_id),
    CONSTRAINT ck_task_relation_not_self CHECK (task_id <> source_task_id)
);
CREATE INDEX IF NOT EXISTS idx_task_relations_source ON task_relations(source_task_id);

-- Task/asset provenance supplements the legacy assets.task_ids association. The
-- array remains the compatibility source for existing query and cleanup paths;
-- this relation records how each association was obtained for operator review.
CREATE TABLE IF NOT EXISTS task_asset_links (
    task_id        BIGINT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    asset_id       BIGINT NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
    source         TEXT NOT NULL DEFAULT 'system',
    source_summary TEXT NOT NULL DEFAULT '',
    source_node_id BIGINT REFERENCES exploration_nodes(id) ON DELETE SET NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (task_id, asset_id)
);
CREATE INDEX IF NOT EXISTS idx_task_asset_links_asset ON task_asset_links(asset_id, task_id);
CREATE INDEX IF NOT EXISTS idx_task_asset_links_node ON task_asset_links(source_node_id)
    WHERE source_node_id IS NOT NULL;
DROP TRIGGER IF EXISTS trg_task_asset_links_upd ON task_asset_links;
CREATE TRIGGER trg_task_asset_links_upd BEFORE UPDATE ON task_asset_links
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- Keep provenance rows synchronized when existing asset upsert paths append or
-- remove task ids. Detailed callers overwrite the generic source after upsert.
CREATE OR REPLACE FUNCTION sync_task_asset_links() RETURNS trigger AS $$
BEGIN
    INSERT INTO task_asset_links(task_id, asset_id, source, source_summary)
    SELECT task.id, NEW.id, 'system', 'auto_linked_during_task'
    FROM unnest(NEW.task_ids) AS requested(task_id)
    JOIN tasks task ON task.id=requested.task_id AND task.deleted_at IS NULL
    ON CONFLICT (task_id, asset_id) DO NOTHING;

    DELETE FROM task_asset_links link
    WHERE link.asset_id=NEW.id
      AND NOT (link.task_id=ANY(NEW.task_ids));
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
DROP TRIGGER IF EXISTS trg_assets_task_links ON assets;
CREATE TRIGGER trg_assets_task_links AFTER INSERT OR UPDATE OF task_ids ON assets
    FOR EACH ROW EXECUTE FUNCTION sync_task_asset_links();

-- Existing installations receive an auditable legacy source without rewriting
-- task_ids. Ignore stale array ids that no longer resolve to a live task.
INSERT INTO task_asset_links(task_id, asset_id, source, source_summary)
SELECT task.id, asset.id, 'legacy', 'migrated_from_legacy_task_assets'
FROM assets asset
CROSS JOIN LATERAL unnest(asset.task_ids) AS requested(task_id)
JOIN tasks task ON task.id=requested.task_id AND task.deleted_at IS NULL
ON CONFLICT (task_id, asset_id) DO NOTHING;

-- Ordered task-level LLM failover chain. A quota-exhausted entry is skipped
-- until the user saves/resets the chain, which clears all failure state.
CREATE TABLE IF NOT EXISTS task_llm_profiles (
    task_id          BIGINT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    profile_id       BIGINT NOT NULL REFERENCES llm_profiles(id) ON DELETE CASCADE,
    position         INTEGER NOT NULL CHECK (position >= 0),
    status           TEXT NOT NULL DEFAULT 'ready'
                       CHECK (status IN ('ready','quota_exhausted')),
    last_error       TEXT,
    exhausted_at     TIMESTAMPTZ,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (task_id, profile_id),
    UNIQUE (task_id, position)
);
CREATE INDEX IF NOT EXISTS idx_task_llm_profiles_order ON task_llm_profiles(task_id, position);
CREATE INDEX IF NOT EXISTS idx_task_llm_profiles_profile ON task_llm_profiles(profile_id, task_id);
CREATE INDEX IF NOT EXISTS idx_tasks_llm_profile ON tasks(llm_profile_id) WHERE llm_profile_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_tasks_active_llm_profile ON tasks(active_llm_profile_id) WHERE active_llm_profile_id IS NOT NULL;
DROP TRIGGER IF EXISTS trg_task_llm_profiles_upd ON task_llm_profiles;
CREATE TRIGGER trg_task_llm_profiles_upd BEFORE UPDATE ON task_llm_profiles
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- One-time-compatible backfill: old pinned tasks become one-entry chains. A user
-- can still clear the chain later because the update path also clears the legacy
-- llm_profile_id column, preventing this block from re-adding it on restart.
INSERT INTO task_llm_profiles(task_id, profile_id, position)
SELECT t.id, t.llm_profile_id, 0
FROM tasks t
WHERE t.llm_profile_id IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM task_llm_profiles x WHERE x.task_id=t.id)
ON CONFLICT DO NOTHING;
UPDATE tasks t
SET active_llm_profile_id = t.llm_profile_id
WHERE t.active_llm_profile_id IS NULL
  AND t.llm_profile_id IS NOT NULL
  AND EXISTS (SELECT 1 FROM task_llm_profiles x WHERE x.task_id=t.id AND x.profile_id=t.llm_profile_id);

-- 작업 테스트 범위(자산 커버리지의 분모 + 인가 경계).
--   자동 추가(source='auto'): insertAssets 최상위에서 worker가 명시적으로 삽입한 자산 유형에 따라 보수적 범위를 추가한다
--     (root_domain→root_domain, subdomain/service/endpoint→subdomain(host), ip→ip).
--     부수 효과(side-effect)로 파생된 자산은 범위에 넣지 않는다(훅은 handler 최상위에 있고 파생은 db 계층 내부에서 일어남).
--   agent 추가(source='agent'): add_task_scope로 company/root_domain/subdomain/ip를 추가한다.
-- 커버리지 = active 행에 매칭되는 assets(분모) 중 fact 노드에 앵커링된 비율(분자).
CREATE TABLE IF NOT EXISTS task_scope (
    id          BIGSERIAL PRIMARY KEY,
    task_id     BIGINT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    kind        TEXT NOT NULL CHECK (kind IN ('company','root_domain','subdomain','ip','cidr','icp','keyword')),
    company_id  BIGINT REFERENCES companies(id) ON DELETE CASCADE,  -- kind='company'
    domain      TEXT,          -- root_domain / subdomain
    net         CIDR,          -- ip / cidr
    value       TEXT,          -- icp / keyword
    source      TEXT NOT NULL DEFAULT 'auto' CHECK (source IN ('auto','agent','manual')),
    -- S1: approved만 인가 화이트리스트에 들어간다. agent 신규 신청은 pending, 자동 발견은 coverage다.
    state       TEXT NOT NULL DEFAULT 'approved',
    reason      TEXT,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- 기존 DB 업그레이드: 작업 범위를 확장해 기업 범위의 단일 텍스트 입력 인식 기능과 일치시킨다.
ALTER TABLE task_scope ADD COLUMN IF NOT EXISTS value TEXT;
-- S1: 범위 승인 상태. 기본 approved로 기존 동작을 유지하고 기존 auto 행은 coverage로 내린다.
ALTER TABLE task_scope ADD COLUMN IF NOT EXISTS state TEXT NOT NULL DEFAULT 'approved';
ALTER TABLE task_scope DROP CONSTRAINT IF EXISTS task_scope_state_check;
ALTER TABLE task_scope ADD CONSTRAINT task_scope_state_check
    CHECK (state IN ('approved','pending','coverage','rejected'));
UPDATE task_scope SET state='coverage' WHERE source='auto' AND state='approved';
ALTER TABLE task_scope DROP CONSTRAINT IF EXISTS task_scope_kind_check;
ALTER TABLE task_scope ADD CONSTRAINT task_scope_kind_check
    CHECK (kind IN ('company','root_domain','subdomain','ip','cidr','icp','keyword'));
-- 중복 제거: 동일 task의 동일 범위는 한 번만 저장한다(자동 추가 일괄 삽입의 멱등성 보장).
DROP INDEX IF EXISTS uq_task_scope;
CREATE UNIQUE INDEX IF NOT EXISTS uq_task_scope_v2 ON task_scope(
    task_id, kind, COALESCE(domain,''), COALESCE(net::text,''), COALESCE(company_id,0), COALESCE(value,''));
CREATE INDEX IF NOT EXISTS idx_ts_domain  ON task_scope(domain) WHERE kind IN ('root_domain','subdomain');
CREATE INDEX IF NOT EXISTS idx_ts_net     ON task_scope USING GIST(net inet_ops) WHERE kind IN ('ip','cidr');
CREATE INDEX IF NOT EXISTS idx_ts_company ON task_scope(company_id) WHERE kind = 'company';
CREATE INDEX IF NOT EXISTS idx_ts_state   ON task_scope(task_id, state);

-- S1b: 범위 이탈 자산 격리 영역. 자산은 전역 자산으로만 등록하고 작업에는 연결하지 않는다. 운영자가 범위를 승인하면 다시 편입할 수 있다.
CREATE TABLE IF NOT EXISTS task_asset_quarantine (
    id         BIGSERIAL PRIMARY KEY,
    task_id    BIGINT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    asset_id   BIGINT NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
    tool       TEXT NOT NULL,
    reason     TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT uq_task_asset_quarantine UNIQUE (task_id, asset_id)
);
CREATE INDEX IF NOT EXISTS idx_task_asset_quarantine_task ON task_asset_quarantine(task_id, id);

-- S2: 범위 이탈 기록. 범위 게이트에 차단된 시도(이그레스 게이트/요청 전 검사/자산 격리/앵커 거부)를 기록해
-- planner의 매 라운드 보정과 운영자 진단에 활용한다. 차단 판정 자체는 바꾸지 않는다.
CREATE TABLE IF NOT EXISTS scope_violations (
    id            BIGSERIAL PRIMARY KEY,
    task_id       BIGINT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    kind          TEXT NOT NULL,
    target        TEXT NOT NULL,
    owner_task_id BIGINT REFERENCES tasks(id) ON DELETE SET NULL,
    detail        TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_scope_violations_task ON scope_violations(task_id, created_at DESC);

-- =====================================================================
-- E. Agents / 프롬프트 템플릿 / 변수 디렉터리
-- =====================================================================
CREATE TABLE IF NOT EXISTS agents (
    id                BIGSERIAL PRIMARY KEY,
    key               TEXT NOT NULL UNIQUE CHECK (key ~ '^[a-z][a-z0-9_]*$'),
    name              TEXT NOT NULL,
    description       TEXT,
    role              TEXT NOT NULL,
    builtin           BOOLEAN NOT NULL DEFAULT true,
    enabled           BOOLEAN NOT NULL DEFAULT true,
    llm_profile_id    BIGINT REFERENCES llm_profiles(id) ON DELETE SET NULL,
    current_prompt_id BIGINT,
    max_turns         INTEGER NOT NULL DEFAULT 0,
    -- run_seconds는 **단일 의도 1회 run**의 벽시계(wall-clock) 상한이다. 0 = 무제한.
    -- 3600(60분)의 배경: 실측 결과 1200(20분)은 침투 의도 하나에 너무 짧아 한 대상의 여러 취약점을
    -- 파고들다 끝내지 못하는 경우가 잦았다. 시간이 만료되면 exhausted로 판정되는데, exhausted는 **종료 상태**여서
    -- 자동으로 재할당되지 않아 해당 단서가 끊긴다(이미 발견한 사실/자산/취약점은 정상 기록됨).
    run_seconds       INTEGER NOT NULL DEFAULT 3600,
    web_search        BOOLEAN NOT NULL DEFAULT false,
    interactive_shell BOOLEAN NOT NULL DEFAULT false,
    local_exec        BOOLEAN NOT NULL DEFAULT true,
    wrapup_prompt     TEXT NOT NULL DEFAULT '',
    wrapup_max_turns  INTEGER NOT NULL DEFAULT 0,
    task_timeout_wrapup_prompt    TEXT NOT NULL DEFAULT '',
    task_timeout_wrapup_max_turns INTEGER NOT NULL DEFAULT 0,
    trigger_run_mode     TEXT    NOT NULL DEFAULT 'serial'  CHECK (trigger_run_mode IN ('serial','parallel')),
    trigger_merge_mode   TEXT    NOT NULL DEFAULT 'all' CHECK (trigger_merge_mode IN ('by_task','all','none')),
    trigger_max_parallel INTEGER NOT NULL DEFAULT 5,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT agents_role_ck CHECK (role IN ('goals','main','planner','worker','assistant'))
);
-- 컬럼 추가 마이그레이션(배포 완료, 기존 DB 업그레이드용 보완. 신규 DB는 CREATE에 이미 포함. CHECK 미적용: 기존 DB 안전성 확보 + 백엔드 화이트리스트 폴백).
ALTER TABLE agents ADD COLUMN IF NOT EXISTS trigger_run_mode     TEXT    NOT NULL DEFAULT 'serial';
ALTER TABLE agents ADD COLUMN IF NOT EXISTS trigger_merge_mode   TEXT    NOT NULL DEFAULT 'all';
ALTER TABLE agents ADD COLUMN IF NOT EXISTS trigger_max_parallel INTEGER NOT NULL DEFAULT 5;
-- local_exec = 해당 agent가 로컬에서 명령을 실행하거나 파일을 쓸 수 있는지 여부(Bash/Write/Edit/대화형 Shell).
-- 기본 true(기존 동작 유지). 플랫폼 오케스트레이션 계열 agent(auto)는 기본 false로, 직접 로컬에서 실행하지 않고
-- 도구를 통해 플랫폼을 조작해 작업을 위임한다(net_context/report_finding 등은 정상 사용).
ALTER TABLE agents ADD COLUMN IF NOT EXISTS local_exec BOOLEAN NOT NULL DEFAULT true;
-- per-agent LLM 바인딩(agent 단위 기본 모델): 초판부터 위 CREATE에 포함되었으며 이 ALTER는 매우 오래된 DB 폴백용(멱등).
ALTER TABLE agents ADD COLUMN IF NOT EXISTS llm_profile_id BIGINT REFERENCES llm_profiles(id) ON DELETE SET NULL;
-- run_seconds 단일 run 벽시계 기본값 600→1200→3600:
-- 1200(20분)은 침투 의도 하나에 너무 짧아 실측상 다수 의도가 exhausted로 끝났으며, exhausted는
-- 종료 상태라 자동 재할당되지 않는다. 컬럼 기본값만 변경(향후 신규 행에 적용)하고 기존 DB 행은 건드리지 않는다.
ALTER TABLE agents ALTER COLUMN run_seconds SET DEFAULT 3600;
CREATE INDEX IF NOT EXISTS idx_agents_llm_profile ON agents(llm_profile_id) WHERE llm_profile_id IS NOT NULL;
DROP TRIGGER IF EXISTS trg_agents_upd ON agents;
CREATE TRIGGER trg_agents_upd BEFORE UPDATE ON agents
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE IF NOT EXISTS agent_prompts (
    id            BIGSERIAL PRIMARY KEY,
    agent_id      BIGINT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    version       INT NOT NULL,
    template_text TEXT NOT NULL,
    note          TEXT,
    updated_by    TEXT,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (agent_id, version)
);
-- 순환 외래 키: agents.current_prompt_id → agent_prompts.id(두 테이블 생성 후 추가)
DO $$ BEGIN
    ALTER TABLE agents ADD CONSTRAINT fk_agents_curprompt
        FOREIGN KEY (current_prompt_id) REFERENCES agent_prompts(id) ON DELETE SET NULL;
EXCEPTION WHEN duplicate_object THEN NULL; END $$;

CREATE TABLE IF NOT EXISTS agent_prompt_vars (
    id          BIGSERIAL PRIMARY KEY,
    agent_id    BIGINT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    var_name    TEXT NOT NULL,
    description TEXT,
    example     TEXT,
    source      TEXT NOT NULL CHECK (source IN ('exploration','runtime','distilled')),
    UNIQUE (agent_id, var_name)
);

-- =====================================================================
-- F. MCP 서비스
-- =====================================================================
CREATE TABLE IF NOT EXISTS mcp_servers (
    id          BIGSERIAL PRIMARY KEY,
    name        TEXT NOT NULL UNIQUE,
    transport   TEXT NOT NULL CHECK (transport IN ('stdio','http','sse')),
    command     TEXT,
    args        JSONB NOT NULL DEFAULT '[]',
    env         JSONB NOT NULL DEFAULT '{}',
    url         TEXT,
    enabled     BOOLEAN NOT NULL DEFAULT true,
    insecure    BOOLEAN NOT NULL DEFAULT false,  -- http: TLS 인증서 검증 건너뛰기(자체 서명 인증서 환경, issue #108)
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Allow legacy MCP SSE servers on databases created before SSE support.
ALTER TABLE mcp_servers DROP CONSTRAINT IF EXISTS mcp_servers_transport_check;
ALTER TABLE mcp_servers ADD CONSTRAINT mcp_servers_transport_check
    CHECK (transport IN ('stdio','http','sse'));
-- 기존 DB 컬럼 보완(schema.sql은 매 기동 시 Exec 실행).
ALTER TABLE mcp_servers ADD COLUMN IF NOT EXISTS insecure BOOLEAN NOT NULL DEFAULT false;
-- MCP 기동/수동 헬스체크 결과(v0.4.107): last_ok NULL = 검사 이력 없음.
-- last_error는 마스킹된 한 줄 오류만 저장하고, tool_count는 최근 성공 시 발견한 도구 수를 유지한다.
ALTER TABLE mcp_servers ADD COLUMN IF NOT EXISTS last_check_at TIMESTAMPTZ;
ALTER TABLE mcp_servers ADD COLUMN IF NOT EXISTS last_ok BOOLEAN;
ALTER TABLE mcp_servers ADD COLUMN IF NOT EXISTS last_error TEXT;
ALTER TABLE mcp_servers ADD COLUMN IF NOT EXISTS last_latency_ms INTEGER;
ALTER TABLE mcp_servers ADD COLUMN IF NOT EXISTS tool_count INTEGER NOT NULL DEFAULT 0;
-- 도구 설명 지문(v0.9.86): sha256(정렬된 name+description). 변경 시 업그레이드 또는
-- rug-pull(동일 server가 설명을 몰래 변경)로 간주해 화면에 변경 알림을 표시한다.
ALTER TABLE mcp_servers ADD COLUMN IF NOT EXISTS tools_hash TEXT;
ALTER TABLE mcp_servers ADD COLUMN IF NOT EXISTS tools_hash_at TIMESTAMPTZ;
ALTER TABLE mcp_servers ADD COLUMN IF NOT EXISTS tools_changed BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE mcp_servers ADD COLUMN IF NOT EXISTS tools_suspicious INTEGER NOT NULL DEFAULT 0;
DROP TRIGGER IF EXISTS trg_mcp_upd ON mcp_servers;
CREATE TRIGGER trg_mcp_upd BEFORE UPDATE ON mcp_servers
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- 기본 데이터 소스 플레이스홀더: reNgine-ng 자산 동기화(주소와 인증 모두 공란, 비활성화 상태).
-- '자산 동기화' 페이지에서 데이터 소스 설정 여부를 감지하는 용도이며, 사용자가 url과 X-API-Key를 입력한 뒤 활성화한다.
-- 항목이 없을 때만 삽입하며 사용자가 이미 설정/활성화한 서버는 절대 덮어쓰지 않는다(schema.sql은 매 기동 시 Exec 실행).
INSERT INTO mcp_servers (name, transport, url, env, enabled)
VALUES ('reNgine', 'http', NULL, '{"Authorization":""}', false)
ON CONFLICT (name) DO NOTHING;

CREATE TABLE IF NOT EXISTS mcp_tools_cache (
    id            BIGSERIAL PRIMARY KEY,
    server_id     BIGINT NOT NULL REFERENCES mcp_servers(id) ON DELETE CASCADE,
    tool_name     TEXT NOT NULL,
    description   TEXT,
    schema        JSONB,
    discovered_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (server_id, tool_name)
);

-- =====================================================================
-- G. 가시성: agent × mcp / skill
-- =====================================================================
CREATE TABLE IF NOT EXISTS agent_visibility (
    agent_id      BIGINT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    resource_kind TEXT   NOT NULL CHECK (resource_kind IN ('mcp')),
    resource_id   BIGINT NOT NULL,
    mcp_tool_name TEXT   NOT NULL DEFAULT '',
    enabled       BOOLEAN NOT NULL DEFAULT true,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (agent_id, resource_kind, resource_id, mcp_tool_name)
);
CREATE INDEX IF NOT EXISTS idx_vis_resource ON agent_visibility(resource_kind, resource_id);

CREATE TABLE IF NOT EXISTS agent_skill_visibility (
    agent_id   BIGINT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    skill_name TEXT   NOT NULL,
    enabled    BOOLEAN NOT NULL DEFAULT true,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (agent_id, skill_name)
);
CREATE INDEX IF NOT EXISTS idx_askv_skill ON agent_skill_visibility(skill_name);

-- Skill 호출 원장(db/skill_usage.go 참고). Skill() 호출 1회당 1행이며 본문 없이 차원만 기록한다.
-- 의도적으로 외래 키를 두지 않는다: 작업/세션 삭제 후에도 통계를 유지해야 하며(llm_usage와 동일),
-- skill 자체도 파일 시스템의 디렉터리명일 뿐 대응하는 테이블이 없다.
CREATE TABLE IF NOT EXISTS skill_usage (
    id             BIGSERIAL PRIMARY KEY,
    ts             TIMESTAMPTZ NOT NULL DEFAULT now(),
    skill          TEXT NOT NULL,
    agent_key      TEXT,
    task_id        BIGINT,
    exploration_id BIGINT,
    intent_id      BIGINT,
    session_id     TEXT,
    args_len       INTEGER NOT NULL DEFAULT 0,
    -- false = 모델이 존재하지 않는 skill을 호출한 경우(미스). 이런 행도 유지해 '쓰려 했으나 없는'
    -- 공백을 파악하고 skill을 보강하는 근거로 삼는다.
    found          BOOLEAN NOT NULL DEFAULT true
);
CREATE INDEX IF NOT EXISTS idx_skill_usage_skill ON skill_usage(skill, ts DESC);
CREATE INDEX IF NOT EXISTS idx_skill_usage_task  ON skill_usage(task_id);

-- 도구 호출 원장(db/tool_usage.go 참고). 실제 CoreTool.Call 1회당 1행이며 귀속 차원만 기록하고
-- 도구 인자나 반환 내용은 저장하지 않는다. 작업/세션/사용자 지정 도구 삭제 후에도 통계를 유지하기 위해 외래 키를 두지 않는다.
CREATE TABLE IF NOT EXISTS tool_usage (
    id             BIGSERIAL PRIMARY KEY,
    ts             TIMESTAMPTZ NOT NULL DEFAULT now(),
    tool_key       TEXT NOT NULL,
    agent_key      TEXT,
    task_id        BIGINT,
    exploration_id BIGINT,
    intent_id      BIGINT,
    session_id     TEXT
);
CREATE INDEX IF NOT EXISTS idx_tool_usage_tool ON tool_usage(tool_key, ts DESC);
CREATE INDEX IF NOT EXISTS idx_tool_usage_task ON tool_usage(task_id);

-- =====================================================================
-- H. 내장 도구 디렉터리
-- =====================================================================
CREATE TABLE IF NOT EXISTS tools (
    key         TEXT PRIMARY KEY,
    system      BOOLEAN NOT NULL DEFAULT true,
    description TEXT    NOT NULL DEFAULT '',
    schema      JSONB   NOT NULL DEFAULT '{}',
    agents      JSONB   NOT NULL DEFAULT '[]',
    enabled     BOOLEAN NOT NULL DEFAULT true,
    kind        TEXT    NOT NULL DEFAULT 'builtin',
    exec        JSONB   NOT NULL DEFAULT '{}',
    deferred    BOOLEAN NOT NULL DEFAULT false,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
DROP TRIGGER IF EXISTS trg_tools_upd ON tools;
CREATE TRIGGER trg_tools_upd BEFORE UPDATE ON tools
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- =====================================================================
-- I. 대화 세션(대화 페이지)
-- =====================================================================
CREATE TABLE IF NOT EXISTS conversations (
    id             BIGSERIAL PRIMARY KEY,
    agent_key      TEXT NOT NULL,
    title          TEXT NOT NULL DEFAULT '',
    llm_profile_id BIGINT REFERENCES llm_profiles(id) ON DELETE SET NULL,
    pinned_at      TIMESTAMPTZ,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS pinned_at TIMESTAMPTZ;
-- 작업 바인딩 세션(계획 보정 등): task_id NULL=일반 대화 페이지 세션. origin으로 시작 출처를 구분해
-- UI에서 '되돌리기' 진입점을 숨기고 세션을 재사용한다(동일 task+agent+origin당 스레드 1개).
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS task_id BIGINT REFERENCES tasks(id) ON DELETE CASCADE;
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS origin TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_conversations_llm_profile ON conversations(llm_profile_id) WHERE llm_profile_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_conversations_pinned ON conversations(pinned_at DESC) WHERE pinned_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_conversations_task ON conversations(task_id, id DESC) WHERE task_id IS NOT NULL;
DROP TRIGGER IF EXISTS trg_conversations_upd ON conversations;
CREATE TRIGGER trg_conversations_upd BEFORE UPDATE ON conversations
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE IF NOT EXISTS conversation_activities (
    id                 BIGSERIAL PRIMARY KEY,
    conversation_id    BIGINT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    worker             TEXT,
    kind               TEXT,
    tool               TEXT,
    tool_use_id        TEXT,
    is_error           BOOLEAN NOT NULL DEFAULT false,
    summary            TEXT,
    detail             TEXT,
    input_tokens       INTEGER,
    output_tokens      INTEGER,
    cache_read_tokens  INTEGER,
    cache_write_tokens INTEGER,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_conv_act ON conversation_activities(conversation_id, id);
CREATE INDEX IF NOT EXISTS idx_conv_act_tool_call ON conversation_activities(conversation_id, tool_use_id, id)
  WHERE kind IN ('tool_use', 'tool_result');

-- =====================================================================
-- J. Agent 트리거
-- =====================================================================
CREATE TABLE IF NOT EXISTS agent_triggers (
    id                          BIGSERIAL PRIMARY KEY,
    agent_key                   TEXT NOT NULL,
    enabled                     BOOLEAN NOT NULL DEFAULT true,
    interval_sec                INTEGER NOT NULL DEFAULT 0,
    on_finding                  BOOLEAN NOT NULL DEFAULT false,
    on_goal_met                 BOOLEAN NOT NULL DEFAULT false,
    on_task_timeout             BOOLEAN NOT NULL DEFAULT false,
    on_tool_call                BOOLEAN NOT NULL DEFAULT false,
    on_task_create              BOOLEAN NOT NULL DEFAULT false,
    interval_message            TEXT NOT NULL DEFAULT '',
    finding_message             TEXT NOT NULL DEFAULT '',
    goal_message                TEXT NOT NULL DEFAULT '',
    task_timeout_message        TEXT NOT NULL DEFAULT '',
    tool_call_message           TEXT NOT NULL DEFAULT '',
    task_create_message         TEXT NOT NULL DEFAULT '',
    tool_names                  TEXT NOT NULL DEFAULT '',
    last_fire                   TIMESTAMPTZ,
    created_at                  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at                  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_agent_triggers_agent ON agent_triggers(agent_key);
-- 컬럼 추가 마이그레이션(배포 완료, 기존 DB 업그레이드용 보완. 신규 DB는 CREATE에 이미 포함되어 ALTER는 no-op). 멱등하며 매 기동 시 반복 실행 가능하다.
ALTER TABLE agent_triggers ADD COLUMN IF NOT EXISTS on_tool_call        BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE agent_triggers ADD COLUMN IF NOT EXISTS tool_call_message   TEXT    NOT NULL DEFAULT '';
ALTER TABLE agent_triggers ADD COLUMN IF NOT EXISTS tool_names          TEXT    NOT NULL DEFAULT '';
ALTER TABLE agent_triggers ADD COLUMN IF NOT EXISTS on_task_create      BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE agent_triggers ADD COLUMN IF NOT EXISTS task_create_message TEXT    NOT NULL DEFAULT '';
DROP TRIGGER IF EXISTS trg_agent_triggers_upd ON agent_triggers;
CREATE TRIGGER trg_agent_triggers_upd BEFORE UPDATE ON agent_triggers
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE IF NOT EXISTS scheduler_state (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL DEFAULT ''
);

-- =====================================================================
-- K. 차단 규칙
-- =====================================================================
CREATE TABLE IF NOT EXISTS intercept_rules (
    id              BIGSERIAL PRIMARY KEY,
    name            TEXT NOT NULL,
    enabled         BOOLEAN NOT NULL DEFAULT true,
    priority        INTEGER NOT NULL DEFAULT 0,
    match_target    TEXT NOT NULL CHECK (match_target IN ('tool_name', 'tool_input')),
    match_type      TEXT NOT NULL CHECK (match_type IN ('string', 'regex')),
    -- tool_scope는 이 규칙이 적용되는 도구 범위를 제한한다(JSON 문자열 배열, 빈 배열 = 전체 도구).
    -- match_target=tool_input일 때만 실질적 의미가 있다: 전체 입력 JSON을 매칭하므로 같은 문자열이라도
    -- 파일 쓰기 도구의 본문이면 데이터이고 명령 필드이면 명령인데, 정규식만으로는 구분할 수 없어 도구 식별자가 명확한 신호가 된다.
    tool_scope      JSONB NOT NULL DEFAULT '[]',
    pattern         TEXT NOT NULL,
    action          TEXT NOT NULL CHECK (action IN ('allow', 'deny', 'ask', 'judge')),
    message         TEXT NOT NULL DEFAULT '',
    timeout_enabled BOOLEAN NOT NULL DEFAULT true,
    timeout_seconds INTEGER NOT NULL DEFAULT 60,
    timeout_action  TEXT    NOT NULL DEFAULT 'deny',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
DROP TRIGGER IF EXISTS trg_intercept_rules_upd ON intercept_rules;
CREATE TRIGGER trg_intercept_rules_upd BEFORE UPDATE ON intercept_rules
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();
-- 기존 배포 DB의 action CHECK에는 'judge'(규칙 적중 후 모델 판정 위임)가 없다. 멱등하게 제약을 재생성한다.
ALTER TABLE intercept_rules DROP CONSTRAINT IF EXISTS intercept_rules_action_check;
ALTER TABLE intercept_rules ADD CONSTRAINT intercept_rules_action_check
    CHECK (action IN ('allow', 'deny', 'ask', 'judge'));
-- 규칙 단위 적용 도구 범위(기존 DB 보완). 빈 배열 = 도구 제한 없음으로 컬럼 추가 전 동작과 완전히 동일하다.
ALTER TABLE intercept_rules ADD COLUMN IF NOT EXISTS tool_scope JSONB NOT NULL DEFAULT '[]';

CREATE TABLE IF NOT EXISTS intercept_pending (
    id              BIGSERIAL PRIMARY KEY,
    rule_id         BIGINT REFERENCES intercept_rules(id) ON DELETE SET NULL,
    conversation_id BIGINT REFERENCES conversations(id) ON DELETE CASCADE,
    task_id         TEXT,
    agent_name      TEXT NOT NULL DEFAULT '',
    tool_name       TEXT NOT NULL,
    tool_input      JSONB NOT NULL DEFAULT '{}',
    status          TEXT NOT NULL DEFAULT 'pending'
                        CHECK (status IN ('pending', 'allowed', 'denied', 'timeout')),
    -- 판정 사유: 규칙 적중 시 규칙의 message, LLM 폴백 판정 시 모델이 제시한 짧은 사유(접두사 [模型]).
    reason          TEXT NOT NULL DEFAULT '',
    decided_at      TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_intercept_pending_status ON intercept_pending(status, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_intercept_pending_task   ON intercept_pending(task_id, created_at DESC);
-- 기존 DB 보완: reason 컬럼(배포 완료, IF NOT EXISTS 필수).
ALTER TABLE intercept_pending ADD COLUMN IF NOT EXISTS reason TEXT NOT NULL DEFAULT '';
-- Detail payloads are lazy-loaded; NULL preserves the meaning of legacy history.
ALTER TABLE intercept_pending ADD COLUMN IF NOT EXISTS audit JSONB;
ALTER TABLE intercept_pending ADD COLUMN IF NOT EXISTS decision_source TEXT NOT NULL DEFAULT '';
UPDATE intercept_pending SET decision_source=CASE WHEN rule_id IS NOT NULL THEN 'rule'
 WHEN reason LIKE '[model]%' OR reason LIKE '[모델]%' OR reason LIKE '[模型]%' THEN 'model' ELSE 'unknown' END WHERE decision_source='';

-- =====================================================================
-- L. 취약점 발견 영속화
-- =====================================================================
CREATE TABLE IF NOT EXISTS findings (
    id          BIGSERIAL PRIMARY KEY,
    task_id     BIGINT REFERENCES tasks(id) ON DELETE SET NULL,
    node_id     BIGINT REFERENCES exploration_nodes(id) ON DELETE SET NULL,
    vulnclass   TEXT NOT NULL DEFAULT '',
    -- 취약점 이름(가독성 있는 제목). 비어 있으면 프런트엔드에서 vulnclass로 폴백 표시한다. severity 값:
    -- critical 심각 / high 높음 / medium 보통 / low 낮음(CHECK 미적용, status와 동일하게 server 화이트리스트로 검증).
    name        TEXT NOT NULL DEFAULT '',
    severity    TEXT NOT NULL DEFAULT '',
    summary     TEXT NOT NULL DEFAULT '',
    evidence    TEXT NOT NULL DEFAULT '',
    worker      TEXT NOT NULL DEFAULT '',
    asset_ids   JSONB NOT NULL DEFAULT '[]',
    -- 처리 상태: pending 대기 / in_progress 처리 중 / confirmed 확인됨 / resolved 해결됨 / fixed 수정됨 /
    -- false_positive 오탐 / ignored 무시 / duplicate 중복 / risk_accepted 위험 수용.
    -- CHECK를 두지 않는다: 기존 DB는 아래 ALTER로 컬럼을 보완하므로 CHECK 백필이 불가하며 server 측 화이트리스트로 일괄 검증한다.
    status      TEXT NOT NULL DEFAULT 'pending',
    -- 취약점 상세 보고서(Markdown). 기본 빈 문자열이며 상세 페이지에서만 조회/표시해 목록 API payload 비대화를 방지한다.
    report      TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
ALTER TABLE findings ADD COLUMN IF NOT EXISTS status TEXT NOT NULL DEFAULT 'pending';
ALTER TABLE findings ADD COLUMN IF NOT EXISTS name   TEXT NOT NULL DEFAULT '';
ALTER TABLE findings ADD COLUMN IF NOT EXISTS report TEXT NOT NULL DEFAULT '';
-- 제보 지문: hash(정규화(vulnclass|name|asset_ids)). 동일 작업 내 같은 지문의 중복 제보는
-- 새 행을 삽입하지 않고 기존 레코드에 증거를 병합한다(RecordFindingTx). resolved 등 종료 상태는
-- 병합 대상에서 제외한다(수정 후 재발견은 새 항목으로 기록할 가치가 있음).
ALTER TABLE findings ADD COLUMN IF NOT EXISTS fingerprint TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_findings_task_fp ON findings(task_id, fingerprint) WHERE task_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_findings_task ON findings(task_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_findings_time ON findings(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_findings_status ON findings(status, created_at DESC);
-- '자산별' 뷰는 asset_ids @> '[<id>]'로 발견을 역조회하므로 이 GIN 인덱스가 없으면 풀 스캔이 발생한다.
CREATE INDEX IF NOT EXISTS idx_findings_asset_ids ON findings USING GIN(asset_ids jsonb_path_ops);

-- 수동 재검증은 독립 세션으로 수행되며, 판정 결과는 원본 취약점 처리 상태와 분리해 저장한다.
CREATE TABLE IF NOT EXISTS finding_retests (
    id BIGSERIAL PRIMARY KEY,
    finding_id BIGINT NOT NULL REFERENCES findings(id) ON DELETE CASCADE,
    conversation_id BIGINT UNIQUE REFERENCES conversations(id) ON DELETE SET NULL,
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','running','completed','failed','stopped')),
    verdict TEXT NOT NULL DEFAULT '' CHECK (verdict IN ('','reproduced','fixed','inconclusive')),
    notes TEXT NOT NULL DEFAULT '',
    snapshot JSONB NOT NULL,
    summary TEXT NOT NULL DEFAULT '',
    evidence TEXT NOT NULL DEFAULT '',
    error TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    started_at TIMESTAMPTZ,
    finished_at TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_finding_retests_history ON finding_retests(finding_id, id DESC);
CREATE UNIQUE INDEX IF NOT EXISTS idx_finding_retests_active ON finding_retests(finding_id)
    WHERE status IN ('pending','running');

-- 세션 삭제 시 재검증 기록은 유지하고, 아직 종료되지 않은 재검증 점유를 해제한다.
CREATE OR REPLACE FUNCTION stop_deleted_conversation_retest() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE finding_retests SET status='stopped', error='retest_session_deleted', finished_at=now()
    WHERE conversation_id=OLD.id AND status IN ('pending','running');
    RETURN OLD;
END;
$$;
DROP TRIGGER IF EXISTS trg_conversation_retest_delete ON conversations;
CREATE TRIGGER trg_conversation_retest_delete BEFORE DELETE ON conversations
    FOR EACH ROW EXECUTE FUNCTION stop_deleted_conversation_retest();

ALTER TABLE findings ADD COLUMN IF NOT EXISTS evidence_version BIGINT NOT NULL DEFAULT 0;
ALTER TABLE findings ADD COLUMN IF NOT EXISTS report_evidence_version BIGINT NOT NULL DEFAULT 0;

CREATE TABLE IF NOT EXISTS traffic_evidence_snapshots (
    id TEXT PRIMARY KEY,
    source_traffic_id TEXT NOT NULL,
    captured_at BIGINT NOT NULL,
    url TEXT NOT NULL,
    method TEXT NOT NULL,
    status INTEGER NOT NULL,
    content_type TEXT NOT NULL DEFAULT '',
    req_head TEXT NOT NULL,
    resp_head TEXT NOT NULL,
    req_hash TEXT NOT NULL,
    resp_hash TEXT NOT NULL,
    req_len BIGINT NOT NULL,
    resp_len BIGINT NOT NULL,
    unreferenced_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS finding_traffic_bindings (
    id BIGSERIAL PRIMARY KEY,
    finding_id BIGINT NOT NULL REFERENCES findings(id) ON DELETE CASCADE,
    snapshot_id TEXT NOT NULL REFERENCES traffic_evidence_snapshots(id),
    role TEXT NOT NULL DEFAULT 'supporting',
    note TEXT NOT NULL DEFAULT '',
    position INTEGER NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE(finding_id, snapshot_id)
);
CREATE INDEX IF NOT EXISTS idx_finding_traffic_order ON finding_traffic_bindings(finding_id, position, id);
CREATE INDEX IF NOT EXISTS idx_finding_traffic_snapshot ON finding_traffic_bindings(snapshot_id);

-- 결정적 회귀 테스트 저장소(v0.4.119): 검증 통과한 finding에서 재현 가능한 검사를 자동 축적한다.
-- 요청 헤더/본문(자격 증명 포함 가능)은 저장하지 않고 트래픽 ID만 저장해 검사 시 traffic store에서 읽는다.
-- 트래픽이 정리된 뒤에는 검사가 not_replayable을 반환하며 암묵적으로 재구성하지 않는다.
CREATE TABLE IF NOT EXISTS finding_regressions (
    id                  BIGSERIAL PRIMARY KEY,
    finding_id          BIGINT NOT NULL UNIQUE REFERENCES findings(id) ON DELETE CASCADE,
    task_id             BIGINT REFERENCES tasks(id) ON DELETE CASCADE,
    vulnclass           TEXT NOT NULL DEFAULT '',
    baseline_traffic_id TEXT NOT NULL DEFAULT '',
    proof_traffic_id    TEXT NOT NULL DEFAULT '',
    method              TEXT NOT NULL DEFAULT '',
    url                 TEXT NOT NULL DEFAULT '',
    assertion           TEXT NOT NULL DEFAULT 'status', -- status|token|diff
    expected_status     INTEGER NOT NULL DEFAULT 0,
    token               TEXT NOT NULL DEFAULT '',
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_checked_at     TIMESTAMPTZ,
    last_verdict        TEXT NOT NULL DEFAULT '',
    last_note           TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_finding_regressions_task ON finding_regressions(task_id);

-- =====================================================================
-- M. 백엔드 로그 영속화
-- =====================================================================
CREATE TABLE IF NOT EXISTS server_logs (
    id         BIGSERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    level      TEXT NOT NULL DEFAULT 'info',
    tag        TEXT NOT NULL DEFAULT '',
    text       TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_server_logs_id ON server_logs(id DESC);

-- Independent /btw history and the latest provider-ready main checkpoint.
CREATE TABLE IF NOT EXISTS side_question_sessions (
    session_key TEXT PRIMARY KEY,
    conversation_id BIGINT REFERENCES conversations(id) ON DELETE CASCADE,
    task_id BIGINT REFERENCES tasks(id) ON DELETE CASCADE,
    exploration_id BIGINT REFERENCES explorations(id) ON DELETE CASCADE,
    intent_id BIGINT REFERENCES exploration_nodes(id) ON DELETE CASCADE,
    run_id BIGINT NOT NULL,
    version BIGINT NOT NULL,
    snapshot JSONB NOT NULL,
    generation BIGINT NOT NULL DEFAULT 0,
    CHECK ((conversation_id IS NOT NULL AND task_id IS NULL AND exploration_id IS NULL AND intent_id IS NULL)
        OR (conversation_id IS NULL AND task_id IS NOT NULL AND exploration_id IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS idx_side_sessions_conv ON side_question_sessions(conversation_id);
CREATE INDEX IF NOT EXISTS idx_side_sessions_task ON side_question_sessions(task_id);
CREATE INDEX IF NOT EXISTS idx_side_sessions_exp ON side_question_sessions(exploration_id);
CREATE INDEX IF NOT EXISTS idx_side_sessions_intent ON side_question_sessions(intent_id);

CREATE TABLE IF NOT EXISTS side_question_requests (
    id TEXT PRIMARY KEY,
    ordinal BIGSERIAL UNIQUE,
    session_key TEXT NOT NULL REFERENCES side_question_sessions(session_key) ON DELETE CASCADE,
    generation BIGINT NOT NULL,
    client_id TEXT NOT NULL,
    question TEXT NOT NULL,
    answer TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL CHECK(status IN ('running','completed','failed','cancelled','interrupted')),
    error TEXT NOT NULL DEFAULT '',
    model JSONB NOT NULL,
    snapshot_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    sequence BIGINT NOT NULL DEFAULT 0,
    usage JSONB NOT NULL DEFAULT '{}',
    UNIQUE(session_key,generation,client_id)
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_side_request_running ON side_question_requests(session_key) WHERE status='running';
CREATE INDEX IF NOT EXISTS idx_side_requests_history ON side_question_requests(session_key,ordinal DESC);

-- Additive v3 archive fields; old archives restore these as empty objects.
ALTER TABLE side_question_sessions ADD COLUMN IF NOT EXISTS memory JSONB NOT NULL DEFAULT '{}';
ALTER TABLE side_question_requests ADD COLUMN IF NOT EXISTS context_info JSONB NOT NULL DEFAULT '{}';

-- =====================================================================
-- 자산 차단 규칙(전역 블랙리스트)
-- §K 명령 차단(intercept_rules)과 독립적이다: intercept_rules는 도구명/입력 텍스트를 매칭하고,
-- 이 테이블은 '대상 자산'(완전 일치/퍼지 도메인·IP·URL 및 CIDR 대역)을 매칭한다.
-- 규칙만 저장하며 실제 매칭/차단 로직은 별도 구현된다.
-- kind 7종:
--   exact_domain / exact_ip / exact_url  —— 완전 일치
--   fuzzy_domain / fuzzy_ip / fuzzy_url  —— 퍼지 매칭
--   cidr                                 —— CIDR 대역
-- =====================================================================
CREATE TABLE IF NOT EXISTS asset_intercept_rules (
    id          BIGSERIAL PRIMARY KEY,
    enabled     BOOLEAN NOT NULL DEFAULT true,
    kind        TEXT NOT NULL CHECK (kind IN (
                    'exact_domain', 'exact_ip', 'exact_url',
                    'fuzzy_domain', 'fuzzy_ip', 'fuzzy_url',
                    'cidr')),
    pattern     TEXT NOT NULL,
    note        TEXT NOT NULL DEFAULT '',
    builtin     BOOLEAN NOT NULL DEFAULT false,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_asset_intercept_enabled ON asset_intercept_rules(enabled);
DROP TRIGGER IF EXISTS trg_asset_intercept_rules_upd ON asset_intercept_rules;
CREATE TRIGGER trg_asset_intercept_rules_upd BEFORE UPDATE ON asset_intercept_rules
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- =====================================================================
-- 작업 단위 자산 차단/허용 규칙
-- 전역 asset_intercept_rules와 동일 구조(kind/pattern/note/enabled)이나 task_id로
-- 연결되어 작업 삭제 시 연쇄 삭제된다. 작업 생성 시 입력하고 작업 상세에서 편집할 수 있다.
-- action: 'block'=차단(테스트 금지), 'allow'=허용(화이트리스트).
-- 실행 판정: 먼저 차단 규칙(전역 ∪ 작업 block)을 매칭해 적중 시 금지한다. 미적중이면서 해당 작업에
-- 활성화된 allow 규칙이 있으면 allow 중 하나에 적중해야 통과하며, 그렇지 않으면 '테스트 불가'로 처리한다.
-- =====================================================================
CREATE TABLE IF NOT EXISTS task_intercept_rules (
    id          BIGSERIAL PRIMARY KEY,
    task_id     BIGINT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    enabled     BOOLEAN NOT NULL DEFAULT true,
    action      TEXT NOT NULL DEFAULT 'block' CHECK (action IN ('block','allow')),
    kind        TEXT NOT NULL CHECK (kind IN (
                    'exact_domain', 'exact_ip', 'exact_url',
                    'fuzzy_domain', 'fuzzy_ip', 'fuzzy_url',
                    'cidr')),
    pattern     TEXT NOT NULL,
    note        TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_task_intercept_task ON task_intercept_rules(task_id);
-- 기존 DB 보완(초기 버전에 action 컬럼 없이 생성된 경우 IF NOT EXISTS로 추가).
ALTER TABLE task_intercept_rules ADD COLUMN IF NOT EXISTS action TEXT NOT NULL DEFAULT 'block';
DROP TRIGGER IF EXISTS trg_task_intercept_rules_upd ON task_intercept_rules;
CREATE TRIGGER trg_task_intercept_rules_upd BEFORE UPDATE ON task_intercept_rules
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- =====================================================================
-- M. 취약점 IM 알림 푸시
--
-- 세 테이블을 의도적으로 분리한 핵심 이유는 **영향 반경(blast radius)** 때문이다: 취약점을 기록하는 트랜잭션(RecordFindingTx,
-- 작업 행 잠금 보유)은 단순 블라인드 INSERT 1회만 허용하며 채널 테이블을 읽거나 사용자 필터 규칙을 실행하지 않는다.
-- 그렇지 않으면 잘못 설정된 webhook 필터 조건 하나가 트랜잭션을 오염·중단시켜 취약점 저장 자체가 실패할 수 있다.
--
--   notification_channels   채널 인스턴스 설정(가변, 자격 증명 포함, UI 관리)
--   notification_events     이벤트 사실(취약점 기록 트랜잭션 내 블라인드 삽입, 렌더링 스냅샷 포함)
--   notification_deliveries 발송 작업(트랜잭션 외부 fan-out으로 생성, 상태/재시도/배치 관리)
-- =====================================================================

-- 채널 인스턴스: 동일 kind로 여러 개 설정 가능(예: '긴급방', '일상방' 각각 slack 봇 1개).
-- kind 값은 server 측 화이트리스트로 검증하며 CHECK를 두지 않는다: findings.status와 마찬가지로
-- 향후 채널 추가 시 테이블 스키마 변경이 필요 없게 하기 위함이다.
CREATE TABLE IF NOT EXISTS notification_channels (
    id           BIGSERIAL PRIMARY KEY,
    name         TEXT NOT NULL,
    -- slack slack / teams teams / discord discord / webhook 범용 / telegram / email
    kind         TEXT NOT NULL,
    enabled      BOOLEAN NOT NULL DEFAULT true,
    -- 자격 증명(평문 저장, UI 마스킹 표시. server 측 maskChannelSecrets 참고). 6종 채널의 필드 차이가 크므로
    -- 채널별 NULL 컬럼을 늘리지 않고 단일 JSONB + Go 측 kind별 엄격 검증으로 처리한다:
    --   slack {webhook,secret}
    --   teams   {webhook,secret}
    --   discord    {webhook}
    --   webhook  {url,method,content_type,headers{},body_template}
    --   telegram {bot_token,chat_id,base_url}
    --   email    {host,port,username,password,from,to[],tls}
    config       JSONB NOT NULL DEFAULT '{}',
    -- 발송 시점: realtime 적중 즉시 발송 / digest 배치로 모아 전역 주기마다 1건으로 요약 발송.
    mode         TEXT NOT NULL DEFAULT 'realtime',
    -- 필터 조건, 모든 필드 선택 사항(생략=필터 없음):
    --   min_severity       ''|low|medium|high|critical
    --   task_ids/asset_ids 빈 배열=무제한, 비어 있지 않으면 교집합이 있어야 함
    --   vulnclass_include/exclude 키워드 배열(대소문자 구분 없는 부분 문자열). include 비어 있으면 전체 수신
    --   on_status_change   bool, realtime 모드에서만 유효
    filter       JSONB NOT NULL DEFAULT '{}',
    -- 분당 발송 상한. 0=제한 없음. 기본 20은 slack/discord 공식 상한에 맞춘 값이다.
    -- 상한 초과 시 메시지를 버리지 않고 다음 tick으로 발송을 지연한다.
    rate_per_min INTEGER NOT NULL DEFAULT 20,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
DROP TRIGGER IF EXISTS trg_notification_channels_upd ON notification_channels;
CREATE TRIGGER trg_notification_channels_upd BEFORE UPDATE ON notification_channels
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- 이벤트 사실. RecordFindingTx / 상태 변경 트랜잭션과 **동일 트랜잭션**으로 기록해 '취약점 저장'과
-- '알림 작업 생성'의 원자적 일관성을 보장한다(커밋은 성공했으나 큐에 들어가지 않아 메시지가 영구 유실되는 구간 제거).
-- snapshot은 의도적 중복이다: 취약점은 사후에 이름/심각도/상태가 바뀔 수 있으므로 발송 내용은 '발생 당시'를 반영해야 하며,
-- fan-out과 렌더링 시 findings/tasks/assets 여러 테이블을 다시 조회할 필요가 없다.
-- finding 삭제 시 이벤트는 연쇄 삭제하지 않는다: findings 테이블의 '작업 삭제 후에도 독립 보관' 시맨틱과 동일하다.
CREATE TABLE IF NOT EXISTS notification_events (
    id         BIGSERIAL PRIMARY KEY,
    -- finding_created | finding_status_changed
    kind       TEXT NOT NULL,
    finding_id BIGINT NOT NULL,
    snapshot   JSONB NOT NULL,
    -- fan-out 멱등 플래그: dispatcher가 이 컬럼으로 분배 대기 이벤트를 가져와 처리 후 true로 갱신한다.
    -- 발송 이력에서 이벤트를 역추적할 수 있도록 행 삭제 대신 컬럼을 사용한다.
    fanned_out BOOLEAN NOT NULL DEFAULT false,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_notification_events_pending
    ON notification_events(id) WHERE NOT fanned_out;

-- 발송 작업: 이벤트 1건 × 활성 채널 1개 = 1행. fan-out은 트랜잭션 외부에서 수행하므로 나중에 활성화한 채널은
-- 과거 이벤트를 소급 발송하지 않는다(agent_triggers의 '늦게 켠 trigger는 과거를 소급하지 않음' 시맨틱과 일치,
-- 채널 활성화 시 과거 적체분으로 도배되는 것을 방지).
-- channel_id 연쇄 삭제: 채널 설정이 사라지면 해당 발송 이력도 의미가 없다.
CREATE TABLE IF NOT EXISTS notification_deliveries (
    id          BIGSERIAL PRIMARY KEY,
    event_id    BIGINT NOT NULL REFERENCES notification_events(id) ON DELETE CASCADE,
    channel_id  BIGINT NOT NULL REFERENCES notification_channels(id) ON DELETE CASCADE,
    -- pending 대기 / sending 특정 dispatcher가 선점(리스 미만료) / sent 발송 완료 /
    -- failed 재시도 소진 또는 영구 실패(수동 재발송 가능) / skipped 채널 비활성화 또는 배치 취소.
    -- CHECK를 두지 않으며 findings.status와 동일하게 server 측 화이트리스트로 검증한다.
    state       TEXT NOT NULL DEFAULT 'pending',
    attempts    INTEGER NOT NULL DEFAULT 0,
    -- '다음 선점 가능 시각'과 '리스 만료 시각'을 겸한다: 선점 시 미래 시각으로 밀어 두면 리스가 형성되어
    -- '리스 미만료'와 '재시도 시각 미도달'을 같은 조건으로 표현할 수 있으므로 별도 lease_until 컬럼이 필요 없다.
    -- 프로세스 비정상 종료로 남은 sending 행은 리스 만료 후 다음 라운드에서 다시 선점된다.
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_error  TEXT NOT NULL DEFAULT '',
    -- digest 모드에서 동일 배치가 공유하며 realtime에서는 항상 NULL. 배치 전체를 1건으로 렌더링한 뒤 함께 sent 처리한다.
    batch_id    BIGINT,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    sent_at     TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_notification_deliveries_due
    ON notification_deliveries(next_attempt_at) WHERE state='pending';
CREATE INDEX IF NOT EXISTS idx_notification_deliveries_history
    ON notification_deliveries(id DESC);
CREATE INDEX IF NOT EXISTS idx_notification_deliveries_batch
    ON notification_deliveries(batch_id) WHERE batch_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_notification_deliveries_channel
    ON notification_deliveries(channel_id, id DESC);

-- ============================================================================
-- 취약점 인텔리전스 DB(vulnintel): 정기 동기화되는 공개 CVE/PoC 인텔리전스로, agent가 대상
-- 컴포넌트를 식별한 뒤 매번 모델 기억에 의존하지 않고 알려진 취약점과 기존 익스플로잇을 바로 검색하게 한다.
-- 데이터는 모두 공개 소스(NVD / CISA KEV)에서 수집하며 동기화는 전역 이그레스 프록시를 경유한다.
-- ============================================================================

-- CVE 마스터 테이블: NVD 레코드 기준으로 upsert한다(cve_id 유일). kev 컬럼은 CISA KEV 피드에서 별도 백필하며
-- 두 동기화 경로는 상대방이 기록한 컬럼을 덮어쓰지 않는다.
CREATE TABLE IF NOT EXISTS vuln_cves (
    id             BIGSERIAL PRIMARY KEY,
    cve_id         TEXT NOT NULL UNIQUE,
    -- nvd = NVD 전체/증분 레코드. 추후 OSV 등 제2 소스 병합을 위해 출처 표기를 유지한다.
    source         TEXT NOT NULL DEFAULT 'nvd',
    title          TEXT NOT NULL DEFAULT '',
    description    TEXT NOT NULL DEFAULT '',
    -- CVSS 점수에서 매핑: CRITICAL/HIGH/MEDIUM/LOW/NONE/UNKNOWN(점수 없을 때).
    severity       TEXT NOT NULL DEFAULT 'UNKNOWN',
    cvss_score     DOUBLE PRECISION,
    cvss_vector    TEXT NOT NULL DEFAULT '',
    published_at   TIMESTAMPTZ,
    modified_at    TIMESTAMPTZ,
    -- NVD configurations의 criteria 원문 배열(cpe:2.3:... 문자열, versionEndExcluding 등 버전 구간
    -- 문법 포함). LLM이 search_vulns 결과에서 버전 의미를 판정하며, 구조화된 구간 매칭은 후속 배치에서 다룬다.
    cpe_criteria   JSONB,
    refs           JSONB,
    -- CISA KEV 실제 악용(in-the-wild) 플래그와 등재일. kev.go 동기화로 백필한다.
    kev            BOOLEAN NOT NULL DEFAULT false,
    kev_date_added TIMESTAMPTZ,
    synced_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_vuln_cves_severity ON vuln_cves(severity);
CREATE INDEX IF NOT EXISTS idx_vuln_cves_published ON vuln_cves(published_at DESC);
CREATE INDEX IF NOT EXISTS idx_vuln_cves_kev ON vuln_cves(kev, published_at DESC) WHERE kev;
-- 약점 분류(CWE-79 같은 번호 배열): NVD weaknesses / GHSA cwes 두 소스에서 기록한다.
-- 용도: get_vuln/search_vulns가 CWE를 모델에 전달하고, CWE 태그가 붙은
-- 방법론 skill(server 측 LoadSkillTags의 cwe 태그)과 연계한다.
ALTER TABLE vuln_cves ADD COLUMN IF NOT EXISTS cwes TEXT[] NOT NULL DEFAULT '{}';
-- FIRST EPSS 일일 악용 확률 점수(0–1)와 백분위. epss_date는 해당 점수의 산정일이다.
-- 기존 CVE만 갱신하므로(epss.go) 인덱스나 NOT NULL을 두지 않는다: NULL은 '아직 EPSS 미수집'을 의미하며
-- '점수 0'과는 다르다. 정렬 시 COALESCE로 별도 처리한다.
ALTER TABLE vuln_cves ADD COLUMN IF NOT EXISTS epss DOUBLE PRECISION;
ALTER TABLE vuln_cves ADD COLUMN IF NOT EXISTS epss_percentile DOUBLE PRECISION;
ALTER TABLE vuln_cves ADD COLUMN IF NOT EXISTS epss_date DATE;

-- CPE criteria에서 추출한 (vendor, product) 역인덱스 테이블: search_vulns가 product명으로
-- 검색할 때 사용하는 인덱스다. vuln_cves.cve_id와 생명주기를 같이한다(CVE upsert 시 삭제 후 재삽입).
CREATE TABLE IF NOT EXISTS vuln_cpe_products (
    cve_id  TEXT NOT NULL,
    vendor  TEXT NOT NULL DEFAULT '',
    product TEXT NOT NULL,
    PRIMARY KEY (cve_id, vendor, product)
);
CREATE INDEX IF NOT EXISTS idx_vuln_cpe_product ON vuln_cpe_products(product);
-- 구조화된 버전 구간(NVD cpeMatch의 versionStart/End 필드, NULL=해당 경계 없음):
-- 동일 (cve, vendor, product)에 서로 다른 구간의 cpeMatch가 여러 개 있을 수 있으며 하나라도 적중하면
-- 해당 CVE가 그 버전에 영향을 주는 것으로 본다. 표시용 criteria 문자열은 vuln_cves.cpe_criteria에 유지하고
-- 여기 네 컬럼은 search_vulns의 구조화 버전 판정에 사용한다.
ALTER TABLE vuln_cpe_products ADD COLUMN IF NOT EXISTS version_start_incl TEXT;
ALTER TABLE vuln_cpe_products ADD COLUMN IF NOT EXISTS version_start_excl TEXT;
ALTER TABLE vuln_cpe_products ADD COLUMN IF NOT EXISTS version_end_incl   TEXT;
ALTER TABLE vuln_cpe_products ADD COLUMN IF NOT EXISTS version_end_excl   TEXT;

-- PoC/익스플로잇 집계(2차 배치에서 채움. 테이블만 선반영하고 get_poc 도구는 추후 연동).
CREATE TABLE IF NOT EXISTS vuln_pocs (
    id        BIGSERIAL PRIMARY KEY,
    cve_id    TEXT NOT NULL,
    -- github / exploit-db / nuclei …
    source    TEXT NOT NULL,
    url       TEXT NOT NULL,
    title     TEXT NOT NULL DEFAULT '',
    -- poc / exploit / template / advisory
    kind      TEXT NOT NULL DEFAULT 'poc',
    stars     INTEGER NOT NULL DEFAULT 0,
    synced_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (source, url)
);
CREATE INDEX IF NOT EXISTS idx_vuln_pocs_cve ON vuln_pocs(cve_id);

-- 동기화 워터마크: 데이터 소스당 1행. cursor에는 NVD lastModStartDate(ISO8601)를 저장하며
-- KEV는 커서 개념이 없으므로(전체 덮어쓰기) cursor를 비워 둔다.
--
-- page_cursor는 **윈도 내부의 페이지네이션 진행 위치**("<윈도시작>|<startIndex>" 형식)를 저장한다.
-- NVD의 120일 윈도 하나가 십수만 건(71페이지 × 약 17초 + 속도 제한 지연)에 달해 30분 MaxRuntime 내에
-- 끝나지 않는데, 커서가 '윈도' 단위로만 전진하면 윈도 내 실패 시 전체 윈도를 처음부터 재실행해 커서가
-- 같은 윈도에 영구 고착된다. 실측에서도 커서가 2026-06-10에 멈춰 마지막 윈도가 반복 타임아웃되면서
-- NVD 40만 건 중 14만 건 이후로 더 이상 채워지지 않았다.
CREATE TABLE IF NOT EXISTS vuln_sync_state (
    source        TEXT PRIMARY KEY,
    last_sync_at  TIMESTAMPTZ,
    cursor        TEXT NOT NULL DEFAULT '',
    total_synced  BIGINT NOT NULL DEFAULT 0,
    last_error    TEXT NOT NULL DEFAULT '',
    enabled       BOOLEAN NOT NULL DEFAULT true
);
ALTER TABLE vuln_sync_state ADD COLUMN IF NOT EXISTS page_cursor TEXT NOT NULL DEFAULT '';

-- CNA(채번기관) 식별자: NVD sourceIdentifier(예: KISA는 vuln@krcert.or.kr). KISA가 국제 CNA로
-- 발급한 국내 SW 취약점은 KVE- 대신 CVE- 번호로 등록되므로, 이 컬럼으로 역대 KISA 발급 CVE를
-- 정확히 태깅해 KVE 집계·PoC 큐(kisaKVEPredicate)에 포함한다. 백필: syncKISACNA(kisacna.go).
ALTER TABLE vuln_cves ADD COLUMN IF NOT EXISTS cna TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS vuln_cves_cna_idx ON vuln_cves(cna) WHERE cna <> '';

-- ── PoC 검증 랩(pocrunner, 2026-12-31): 격리 실행으로 '작동하는' PoC만 승격 저장 ──────────
-- 설계: docs/poc-validation-system-2026-12-31.md
-- 후보(poc_validation_candidates)는 수집 직후 전부 신뢰 불가(risk=unknown)이며, 정적 분류로
-- safe/suspicious/blocked 라벨을 받는다. blocked는 실행 큐에 들어가지 않는다. 격리 실행에서
-- 성공 오라클(marker/oast/matcher)이 관측된 후보만 verified_pocs로 승격한다. 실패도 사유를
-- 남겨(state=failed, last_error) 무한 재시도를 막는다.
CREATE TABLE IF NOT EXISTS poc_validation_candidates (
    id            BIGSERIAL PRIMARY KEY,
    cve_id        TEXT NOT NULL,
    source        TEXT NOT NULL,                      -- nuclei / github / exploit-db / knvd …
    url           TEXT NOT NULL DEFAULT '',
    runner        TEXT NOT NULL,                      -- nuclei | script
    payload       TEXT NOT NULL DEFAULT '',           -- PoC 본문 또는 nuclei 템플릿 상대 경로
    target_image  TEXT NOT NULL DEFAULT '',           -- 격리 대상 컨테이너 이미지(있으면)
    target_ready  TEXT NOT NULL DEFAULT '',           -- 대상 준비 완료 판정(헬스 명령/HTTP)
    risk          TEXT NOT NULL DEFAULT 'unknown',    -- 정적 분류: safe / suspicious / blocked / unknown
    state         TEXT NOT NULL DEFAULT 'pending',    -- pending / running / verified / failed / skipped
    attempts      INT  NOT NULL DEFAULT 0,
    last_error    TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (source, url, cve_id)
);
CREATE INDEX IF NOT EXISTS poc_cand_state_idx ON poc_validation_candidates(state, created_at);

-- PoC 본문 다운로드(격리 실행 전 수집). body는 내려받은 코드/템플릿 원문이며, 신뢰 불가 데이터로
-- 저장만 하고 여기서 실행하지 않는다. body_sha256/body_bytes로 무결성·중복을, content_type/fetched_at로
-- 출처 진단을 남긴다. 단일 파일로 해석 가능한 URL(github raw/blob, exploit-db id, 직접 raw)만 받는다.
ALTER TABLE poc_validation_candidates ADD COLUMN IF NOT EXISTS body         TEXT NOT NULL DEFAULT '';
ALTER TABLE poc_validation_candidates ADD COLUMN IF NOT EXISTS body_sha256  TEXT NOT NULL DEFAULT '';
ALTER TABLE poc_validation_candidates ADD COLUMN IF NOT EXISTS body_bytes   INT  NOT NULL DEFAULT 0;
ALTER TABLE poc_validation_candidates ADD COLUMN IF NOT EXISTS content_type TEXT NOT NULL DEFAULT '';
ALTER TABLE poc_validation_candidates ADD COLUMN IF NOT EXISTS fetched_at   TIMESTAMPTZ;

-- 격리 실행에서 작동이 관측된 PoC만 저장한다. payload는 검증 시점 스냅샷(이후 상류 변경과 분리),
-- env_digest는 재현 환경 지문(이미지 digest 등), evidence는 판정 근거 요약이다.
CREATE TABLE IF NOT EXISTS verified_pocs (
    id            BIGSERIAL PRIMARY KEY,
    candidate_id  BIGINT,
    cve_id        TEXT NOT NULL,
    source        TEXT NOT NULL,
    url           TEXT NOT NULL DEFAULT '',
    runner        TEXT NOT NULL,
    payload       TEXT NOT NULL,                      -- 검증된 PoC 본문/템플릿 스냅샷
    target_image  TEXT NOT NULL DEFAULT '',
    oracle        TEXT NOT NULL,                      -- marker | oast | matcher
    confidence    TEXT NOT NULL,                      -- confirmed | probable
    evidence      TEXT NOT NULL DEFAULT '',           -- 실행 로그/판정 근거 요약
    env_digest    TEXT NOT NULL DEFAULT '',           -- 재현 환경 지문(이미지 digest 등)
    verified_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (cve_id, source, url)
);

-- 작업 자동 종료용 진행 스냅샷(v0.5.0): 매 일반 계획 라운드마다 fact/finding/tested asset 카운트를 기록한다.
-- 연속 무증가 라운드 수가 임계값에 도달하고 실행 중인 의도가 없으면 엔진이 자동으로 작업을 종료한다.
-- round_no로 펜싱(fencing)하여 지연/중복 라운드가 중복 누적되지 않도록 한다.
CREATE TABLE IF NOT EXISTS task_progress (
    task_id       TEXT PRIMARY KEY,
    round_no      BIGINT NOT NULL DEFAULT 0,
    idle_rounds   INTEGER NOT NULL DEFAULT 0,
    fact_count    BIGINT NOT NULL DEFAULT 0,
    finding_count BIGINT NOT NULL DEFAULT 0,
    tested_count  BIGINT NOT NULL DEFAULT 0,
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);


-- ── 취약점 다중 키 중복 제거 및 병합(레드팀판 v0.9 이식, 2026-11-10) ──────────────────
-- root_cause_key는 Agent가 명시적으로 선언한다(동일 근본 원인의 다중 엔드포인트). merge_count는 병합된 출처 수를 기록하고,
-- merged_into_id는 병합된 레코드를 추적 가능하게 유지한다(물리 삭제 안 함). last_merged_at은 목록 정렬/알림에 사용한다.
ALTER TABLE findings ADD COLUMN IF NOT EXISTS root_cause_key TEXT NOT NULL DEFAULT '';
ALTER TABLE findings ADD COLUMN IF NOT EXISTS merge_count INT NOT NULL DEFAULT 0;
ALTER TABLE findings ADD COLUMN IF NOT EXISTS merged_into_id BIGINT REFERENCES findings(id) ON DELETE SET NULL;
ALTER TABLE findings ADD COLUMN IF NOT EXISTS last_merged_at TIMESTAMPTZ;
CREATE INDEX IF NOT EXISTS idx_findings_merged_into ON findings(merged_into_id) WHERE merged_into_id IS NOT NULL;

-- finding 하나는 여러 식별 키를 가질 수 있다: cve / root / endpoint / param(강한 키, 자동 병합),
-- asset_class / name(약한 키, 후보 제안만 수행), legacy(구 지문 호환).
CREATE TABLE IF NOT EXISTS finding_keys (
    finding_id BIGINT NOT NULL REFERENCES findings(id) ON DELETE CASCADE,
    dedup_key  TEXT NOT NULL,
    kind       TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (finding_id, dedup_key)
);
CREATE INDEX IF NOT EXISTS idx_finding_keys_key ON finding_keys(dedup_key);

-- 취약점 갱신 이력: 최초 제보, 자동/수동 병합, 증거 추가 연결, 보고서 및 상태 변경마다 1행을 남겨
-- 상세 페이지 타임라인과 보고서 출처 설명에 사용한다. findings.evidence/report는 현재 스냅샷을 유지한다.
CREATE TABLE IF NOT EXISTS finding_updates (
    id          BIGSERIAL PRIMARY KEY,
    finding_id  BIGINT NOT NULL REFERENCES findings(id) ON DELETE CASCADE,
    kind        TEXT NOT NULL,
    source_id   BIGINT REFERENCES findings(id) ON DELETE SET NULL,
    worker      TEXT NOT NULL DEFAULT '',
    intent_id   BIGINT,
    summary     TEXT NOT NULL DEFAULT '',
    evidence    TEXT NOT NULL DEFAULT '',
    report      TEXT NOT NULL DEFAULT '',
    asset_ids   JSONB NOT NULL DEFAULT '[]',
    traffic_ids JSONB NOT NULL DEFAULT '[]',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_finding_updates_finding ON finding_updates(finding_id, id DESC);

-- ============================================================================
-- 자격 증명 금고(v0.4.83): SSH 점프 호스트 이그레스 등 '비밀번호/개인키 저장이 필요한' 기능에서 사용한다.
-- 암호문 컬럼은 vault 패키지가 암복호화한다(XChaCha20-Poly1305, 마스터 키는 data/vault.key).
-- 이 파일에 테이블을 정의해 vault를 초기화하지 않는 진입점에서도 테이블이 존재하도록 보장하며 작업 삭제 시 정리할 수 있다.
-- ============================================================================
CREATE TABLE IF NOT EXISTS credentials (
    id BIGSERIAL PRIMARY KEY,
    task_id BIGINT NOT NULL DEFAULT 0,
    asset_id BIGINT NOT NULL DEFAULT 0,
    kind TEXT NOT NULL,
    username TEXT NOT NULL DEFAULT '',
    secret_enc BYTEA NOT NULL,
    secret_hint TEXT NOT NULL DEFAULT '',
    privilege TEXT NOT NULL DEFAULT '',
    meta JSONB NOT NULL DEFAULT '{}',
    expires_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_used_at TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_credentials_task ON credentials(task_id, asset_id);
CREATE TABLE IF NOT EXISTS credential_access_log (
    id BIGSERIAL PRIMARY KEY,
    credential_id BIGINT NOT NULL,
    task_id BIGINT NOT NULL DEFAULT 0,
    intent_id BIGINT NOT NULL DEFAULT 0,
    actor TEXT NOT NULL DEFAULT '',
    action TEXT NOT NULL,
    at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_credential_audit ON credential_access_log(credential_id, at DESC);

-- LLM 라우팅 전환 감사(llm_switch / llm_failover)를 작업별 이력으로 조회할 때 사용하는 부분 인덱스:
-- activity에 kind 필터 인덱스가 없으면 대형 세션의 작업 간 집계에서 풀 스캔으로 퇴화한다.
CREATE INDEX IF NOT EXISTS idx_act_llm_kind ON activity(exploration_id, id)
    WHERE kind IN ('llm_switch','llm_failover');

-- ============================================================================
-- Agent × LLM 설정의 reasoning effort 오버라이드(v0.4.121)
-- effort는 원래 llm_profiles.reasoning_effort에만 속해 있어 같은 Agent가 강도만 바꾸려 해도
-- 설정 전체를 복제해야 했다. 이 테이블은 '강도'를 '설정'에서 분리해 (agent_key, profile_id)가 적중하면
-- 해당 설정 자체의 reasoning_effort보다 우선한다. 빈 값은 저장하지 않는다(오버라이드 해제 = 행 삭제).
-- 요청 파라미터에만 영향을 주며 모델 선택/장애 조치/할당량은 바꾸지 않는다. 다른 설정으로 장애 조치되면
-- 이전 설정의 오버라이드를 승계하지 않고 (해당 Agent, 대상 설정) 기준으로 다시 해석한다.
-- ============================================================================
CREATE TABLE IF NOT EXISTS agent_profile_effort_overrides (
    agent_key        TEXT NOT NULL REFERENCES agents(key) ON DELETE CASCADE,
    profile_id       BIGINT NOT NULL REFERENCES llm_profiles(id) ON DELETE CASCADE,
    reasoning_effort TEXT NOT NULL,
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (agent_key, profile_id)
);
CREATE INDEX IF NOT EXISTS idx_apeo_profile ON agent_profile_effort_overrides(profile_id);
-- 런타임이 인식하는 5개 단계만 허용한다. 빈 값은 저장하지 않는다(오버라이드 해제 = 행 삭제).
ALTER TABLE agent_profile_effort_overrides
    DROP CONSTRAINT IF EXISTS agent_profile_effort_overrides_effort_check;
ALTER TABLE agent_profile_effort_overrides
    ADD CONSTRAINT agent_profile_effort_overrides_effort_check
    CHECK (reasoning_effort IN ('low','medium','high','xhigh','max'));

-- ============================================================================
-- 비동기 정리 큐(작업 삭제 후 트래픽/LLM/파일 배치 정리)
-- db/cleanup.go의 EnsureCleanupJobsTable과 일치시킨다. 모두 IF NOT EXISTS로 작성되어
-- 기존 DB 기동 시 멱등하게 업그레이드된다. done/failed 행은 감사 목적으로 보관하며, 동일 (task, kind)에는
-- pending/running 작업이 동시에 하나만 존재하게 해 동시 삭제로 인한 고비용 중복 정리를 방지한다.
-- ============================================================================
CREATE TABLE IF NOT EXISTS cleanup_jobs (
  id          BIGSERIAL PRIMARY KEY,
  task_id     BIGINT,
  kind        TEXT NOT NULL,
  payload     JSONB NOT NULL DEFAULT '{}'::jsonb,
  state       TEXT NOT NULL DEFAULT 'pending',
  attempts    INT NOT NULL DEFAULT 0,
  total       BIGINT NOT NULL DEFAULT 0,
  done        BIGINT NOT NULL DEFAULT 0,
  last_error  TEXT NOT NULL DEFAULT '',
  run_after   TIMESTAMPTZ NOT NULL DEFAULT now(),
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_cleanup_jobs_state ON cleanup_jobs(state, run_after, id);
CREATE INDEX IF NOT EXISTS idx_cleanup_jobs_task ON cleanup_jobs(task_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_cleanup_jobs_active
  ON cleanup_jobs(task_id, kind)
  WHERE state IN ('pending','running') AND task_id IS NOT NULL;

-- ============================================================================
-- 지식 베이스(KB v2): 항목 + 검색 로그.
--
-- skills/(패키지와 함께 배포되는 정적 방법론) 및 vuln_cves(외부 CVE 인텔리전스)와 상호 보완한다:
-- 여기에는 검색·재사용 가능한 실전 기법과 컴포넌트 경험을 저장한다. 항목은 기본 draft이며 지식 페이지에서
-- 사람이 채택(approved)해야 기본 검색에 노출된다(잘못된 경험 1건이 이후 모든 작업에 검색되어 지식 베이스를 자가 오염시키는 것을 방지).
--
-- search_text는 Go 측에서 생성(제목/설명/태그/명령/본문의 2-gram + 영문 토큰)하고
-- 내장 simple 사전으로 표현식 GIN 인덱스를 구성한다. pg_trgm / 벡터 확장에 의존하지 않는다.
-- ============================================================================
CREATE TABLE IF NOT EXISTS kb_entries (
    id            BIGSERIAL PRIMARY KEY,
    -- nkey = 정규화된 제목(소문자, 공백 축약), 유니크 인덱스가 중복 제거 키 역할을 한다
    nkey          TEXT NOT NULL UNIQUE,
    title         TEXT NOT NULL,
    description   TEXT NOT NULL DEFAULT '',
    detail        TEXT NOT NULL DEFAULT '',
    commands      JSONB NOT NULL DEFAULT '[]'::jsonb,
    tags          JSONB NOT NULL DEFAULT '[]'::jsonb,
    layer         TEXT NOT NULL DEFAULT 'general',   -- general/object/infra/weakness/evidence
    origin        TEXT NOT NULL DEFAULT 'manual',    -- seed/learned/manual
    status        TEXT NOT NULL DEFAULT 'draft',     -- draft/approved/deprecated
    confidence    TEXT NOT NULL DEFAULT 'observed',  -- observed/inferred
    source        TEXT NOT NULL DEFAULT '',
    task_id       BIGINT REFERENCES tasks(id) ON DELETE SET NULL,
    finding_id    BIGINT REFERENCES findings(id) ON DELETE SET NULL,
    uses          INTEGER NOT NULL DEFAULT 0,
    last_used_at  TIMESTAMPTZ,
    created_by    TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    -- v2 파생/구조화 필드: 검색과 패싯(facets)용. 기존 항목은 BackfillDerived로 백필한다.
    search_text   TEXT NOT NULL DEFAULT '',
    quality_score REAL NOT NULL DEFAULT 0,
    products      JSONB NOT NULL DEFAULT '[]'::jsonb,
    vuln_classes  JSONB NOT NULL DEFAULT '[]'::jsonb,
    platforms     JSONB NOT NULL DEFAULT '[]'::jsonb,
    cve_ids       JSONB NOT NULL DEFAULT '[]'::jsonb,
    license       TEXT NOT NULL DEFAULT '',
    verified_at   TIMESTAMPTZ
);
-- 기존 DB/부분 업그레이드 DB의 멱등 보완: CREATE에 모든 컬럼이 포함되어 있으며 여기는 폴백용이다.
ALTER TABLE kb_entries ADD COLUMN IF NOT EXISTS search_text TEXT NOT NULL DEFAULT '';
ALTER TABLE kb_entries ADD COLUMN IF NOT EXISTS quality_score REAL NOT NULL DEFAULT 0;
ALTER TABLE kb_entries ADD COLUMN IF NOT EXISTS products JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE kb_entries ADD COLUMN IF NOT EXISTS vuln_classes JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE kb_entries ADD COLUMN IF NOT EXISTS platforms JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE kb_entries ADD COLUMN IF NOT EXISTS cve_ids JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE kb_entries ADD COLUMN IF NOT EXISTS license TEXT NOT NULL DEFAULT '';
ALTER TABLE kb_entries ADD COLUMN IF NOT EXISTS verified_at TIMESTAMPTZ;
CREATE INDEX IF NOT EXISTS idx_kb_entries_status ON kb_entries(status, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_kb_entries_layer  ON kb_entries(layer);
CREATE INDEX IF NOT EXISTS idx_kb_entries_tags   ON kb_entries USING GIN(tags);
CREATE INDEX IF NOT EXISTS idx_kb_entries_fts ON kb_entries
    USING GIN (to_tsvector('simple', search_text));
CREATE INDEX IF NOT EXISTS idx_kb_entries_quality ON kb_entries(quality_score DESC, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_kb_entries_products ON kb_entries USING GIN(products);
CREATE INDEX IF NOT EXISTS idx_kb_entries_vulnclasses ON kb_entries USING GIN(vuln_classes);
CREATE INDEX IF NOT EXISTS idx_kb_entries_cveids ON kb_entries USING GIN(cve_ids);

-- 검색 로그: 질의어/필터/적중 id와 지연 시간만 기록하며 항목 본문이나 키는 기록하지 않는다.
-- actor/task_id는 귀속 필수 항목이다: 작업 내 도구 호출은 worker/planner/main + tasks.id를 기록하고,
-- 비작업 세션은 역할명 + 0을 기록한다(0은 '특정 작업 소속 아님'을 뜻하며 '미귀속'이 아니다).
CREATE TABLE IF NOT EXISTS kb_retrieval_logs (
    id         BIGSERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    actor      TEXT NOT NULL DEFAULT 'unknown',
    task_id    BIGINT NOT NULL DEFAULT 0,
    mode       TEXT NOT NULL DEFAULT 'v2',
    query      TEXT NOT NULL DEFAULT '',
    tokens     TEXT[] NOT NULL DEFAULT '{}',
    filters    JSONB,
    candidates INT NOT NULL DEFAULT 0,
    returned   INT NOT NULL DEFAULT 0,
    top_ids    BIGINT[] NOT NULL DEFAULT '{}',
    top_scores REAL[] NOT NULL DEFAULT '{}',
    latency_ms INT NOT NULL DEFAULT 0,
    clicked_id BIGINT,
    helpful    BOOLEAN
);
ALTER TABLE kb_retrieval_logs ADD COLUMN IF NOT EXISTS actor TEXT NOT NULL DEFAULT 'unknown';
ALTER TABLE kb_retrieval_logs ADD COLUMN IF NOT EXISTS task_id BIGINT NOT NULL DEFAULT 0;
ALTER TABLE kb_retrieval_logs ADD COLUMN IF NOT EXISTS mode TEXT NOT NULL DEFAULT 'v2';
CREATE INDEX IF NOT EXISTS idx_kb_retrieval_logs_time ON kb_retrieval_logs(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_kb_retrieval_logs_task ON kb_retrieval_logs(task_id) WHERE task_id > 0;
CREATE INDEX IF NOT EXISTS idx_kb_retrieval_logs_actor ON kb_retrieval_logs(actor, created_at DESC);

DROP TRIGGER IF EXISTS trg_kb_entries_upd ON kb_entries;
CREATE TRIGGER trg_kb_entries_upd BEFORE UPDATE ON kb_entries
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- Agent × LLM 설정의 독립 프롬프트 오버라이드(v0.4.123)
-- 독립 프롬프트는 원래 llm_profiles.prompt에만 존재해, 동일 설정을 여러 Agent가 공유할 때
-- 한 Agent의 편집이 모든 사용자에게 영향을 주었다. 이 테이블은 '프롬프트'를 '설정'에서 분리한다:
--   · 행 없음      = 설정 기본값 상속(llm_profiles.prompt, prompt_apply_inherited 제약 적용)
--   · 행 + 빈 본문 = 해당 Agent에서 명시적 미주입(비활성화)
--   · 행 + 비어 있지 않은 본문 = 설정 기본값 오버라이드(상속 스위치와 무관하게 항상 적용)
-- Agent나 설정 삭제 시 연쇄 정리되며, 같은 이름으로 재생성해도 이전 오버라이드는 상속되지 않는다.
-- ============================================================================
CREATE TABLE IF NOT EXISTS agent_profile_prompts (
    agent_key   TEXT   NOT NULL REFERENCES agents(key) ON DELETE CASCADE,
    profile_id  BIGINT NOT NULL REFERENCES llm_profiles(id) ON DELETE CASCADE,
    prompt      TEXT   NOT NULL DEFAULT '',
    prompt_mode TEXT   NOT NULL DEFAULT '',
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (agent_key, profile_id)
);
CREATE INDEX IF NOT EXISTS idx_app_prompt_profile ON agent_profile_prompts(profile_id);
-- 런타임이 인식하는 4개 값만 허용한다(''=미주입). 저장 경로에서 '비어 있지 않은 본문 + 빈 모드'를
-- prepend로 정규화하며, 이 제약은 DB 직접 수정에 대한 방어선이다.
ALTER TABLE agent_profile_prompts
    DROP CONSTRAINT IF EXISTS agent_profile_prompts_mode_check;
ALTER TABLE agent_profile_prompts
    ADD CONSTRAINT agent_profile_prompts_mode_check
    CHECK (prompt_mode IN ('','prepend','append','replace'));
-- llm_profiles.prompt와 동일한 불변식: 빈 본문 ⇔ 빈 모드(빈 본문=해당 Agent 미주입) 및
-- 65535 코드 포인트 상한. 저장 경로에서 이미 정규화하며 이 제약은 DB 직접 수정에 대한 방어선이다.
ALTER TABLE agent_profile_prompts
    DROP CONSTRAINT IF EXISTS agent_profile_prompts_shape_check;
ALTER TABLE agent_profile_prompts
    ADD CONSTRAINT agent_profile_prompts_shape_check
    CHECK ((prompt = '') = (prompt_mode = ''));
ALTER TABLE agent_profile_prompts
    DROP CONSTRAINT IF EXISTS agent_profile_prompts_len_check;
ALTER TABLE agent_profile_prompts
    ADD CONSTRAINT agent_profile_prompts_len_check
    CHECK (char_length(prompt) <= 65535);

-- ── 네이티브 C2(스크립트 임플란트): 리스너 / 페이로드 / 세션 / 작업 / 이벤트 ────────────────
-- 공개판 승인 경계: 임플란트 등록은 pending으로 저장되며 관리자가 승인(approve)해야 online이 된다.
-- 거부(rejected)는 종료 상태다. 세션 키 메모리 전용 보관 및 하트비트 만료 시 자동 오프라인 전환과 결합해
-- '세션 제어권 획득' 단계에 항상 수동 확인이 들어가도록 보장한다. 기존 listener/access_sessions와
-- 점진적으로 공존한다(이 테이블 그룹은 기존 테이블을 덮어쓰지 않음).
CREATE TABLE IF NOT EXISTS c2_listeners (
    id          BIGSERIAL PRIMARY KEY,
    task_id     BIGINT NOT NULL,
    name        TEXT NOT NULL,
    kind        TEXT NOT NULL CHECK (kind IN ('http','tcp')),
    bind_host   TEXT NOT NULL DEFAULT '127.0.0.1',
    port        INT  NOT NULL,
    path_token  TEXT NOT NULL,
    base_url    TEXT NOT NULL DEFAULT '',
    status      TEXT NOT NULL DEFAULT 'stopped',
    config      JSONB NOT NULL DEFAULT '{}',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    stopped_at  TIMESTAMPTZ
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_c2_listeners_path ON c2_listeners(path_token);
CREATE INDEX IF NOT EXISTS idx_c2_listeners_task ON c2_listeners(task_id, id DESC);

CREATE TABLE IF NOT EXISTS c2_payloads (
    id            BIGSERIAL PRIMARY KEY,
    listener_id   BIGINT NOT NULL REFERENCES c2_listeners(id) ON DELETE CASCADE,
    token_hash    TEXT NOT NULL,
    secret_ref    BIGINT NOT NULL DEFAULT 0, -- 금고 자격 증명 id(bootstrap secret), 평문 저장 안 함
    os            TEXT NOT NULL DEFAULT '',
    format        TEXT NOT NULL DEFAULT 'script',
    created_by    TEXT NOT NULL DEFAULT 'admin',
    expires_at    TIMESTAMPTZ,
    revoked_at    TIMESTAMPTZ,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_c2_payloads_token ON c2_payloads(token_hash);
CREATE INDEX IF NOT EXISTS idx_c2_payloads_listener ON c2_payloads(listener_id);

CREATE TABLE IF NOT EXISTS c2_sessions (
    id            BIGSERIAL PRIMARY KEY,
    listener_id   BIGINT NOT NULL REFERENCES c2_listeners(id) ON DELETE CASCADE,
    session_id    TEXT NOT NULL,
    host          TEXT NOT NULL DEFAULT '',
    username      TEXT NOT NULL DEFAULT '',
    os            TEXT NOT NULL DEFAULT '',
    arch          TEXT NOT NULL DEFAULT '',
    pid           INT  NOT NULL DEFAULT 0,
    remote_addr   TEXT NOT NULL DEFAULT '',
    status        TEXT NOT NULL DEFAULT 'pending', -- pending/online/offline/rejected
    first_seen    TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_seen     TIMESTAMPTZ NOT NULL DEFAULT now(),
    meta          JSONB NOT NULL DEFAULT '{}'
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_c2_sessions_sid ON c2_sessions(session_id);
CREATE INDEX IF NOT EXISTS idx_c2_sessions_listener ON c2_sessions(listener_id, last_seen DESC);

CREATE TABLE IF NOT EXISTS c2_tasks (
    id                BIGSERIAL PRIMARY KEY,
    session_id        BIGINT NOT NULL REFERENCES c2_sessions(id) ON DELETE CASCADE,
    command           TEXT NOT NULL,
    status            TEXT NOT NULL DEFAULT 'pending', -- pending/delivered/running/done/failed/cancelled
    approval_status   TEXT NOT NULL DEFAULT 'approved', -- approved/required/rejected
    output            TEXT NOT NULL DEFAULT '',
    output_truncated  BOOLEAN NOT NULL DEFAULT false,
    error             TEXT NOT NULL DEFAULT '',
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    started_at        TIMESTAMPTZ,
    finished_at       TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_c2_tasks_session ON c2_tasks(session_id, id DESC);
CREATE INDEX IF NOT EXISTS idx_c2_tasks_pending ON c2_tasks(session_id, status) WHERE status='pending';

CREATE TABLE IF NOT EXISTS c2_events (
    id           BIGSERIAL PRIMARY KEY,
    listener_id  BIGINT NOT NULL DEFAULT 0,
    session_id   BIGINT NOT NULL DEFAULT 0,
    level        TEXT NOT NULL DEFAULT 'info',
    category     TEXT NOT NULL DEFAULT '',
    message      TEXT NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_c2_events_listener ON c2_events(listener_id, id DESC);

-- ── Payload Lab: 템플릿/인코딩/해시/자체 점검 결과의 빌드 이력 ──────────────────────────
-- 산출물 파일은 data/payloads/ 아래에 두며 path에는 상대 경로를 저장한다. 플랫폼은 실행하거나 자동 전달하지 않는다.
CREATE TABLE IF NOT EXISTS payload_builds (
    id          BIGSERIAL PRIMARY KEY,
    task_id     BIGINT NOT NULL DEFAULT 0,
    template    TEXT NOT NULL,
    language    TEXT NOT NULL DEFAULT '',
    encoders    JSONB NOT NULL DEFAULT '[]',
    params      JSONB NOT NULL DEFAULT '{}',
    sha256      TEXT NOT NULL,
    size        INT  NOT NULL DEFAULT 0,
    path        TEXT NOT NULL DEFAULT '',
    created_by  TEXT NOT NULL DEFAULT 'admin',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_payload_builds_task ON payload_builds(task_id, id DESC);
CREATE INDEX IF NOT EXISTS idx_payload_builds_hash ON payload_builds(sha256);

-- ============================================================================
-- WebShell 대장(S2 내부판 v0.7.5 + v0.10 대장 이식): 관리자 수동 등록 및 실행 전용.
-- '인가됨'을 명시적으로 체크하고 작업에 바인딩해야 하며, 요청 템플릿은 자격 증명 금고에 암호화 저장하고 매 실행마다 감사 로그를 남긴다.
-- Agent는 이 인터페이스를 자동 호출하지 않는다(내부판의 agent 자동 등록/실행 도구는 이번 이식 범위 제외).
-- ============================================================================
CREATE TABLE IF NOT EXISTS webshells (
    id BIGSERIAL PRIMARY KEY,
    task_id BIGINT NOT NULL,
    asset_id BIGINT NOT NULL DEFAULT 0,
    name TEXT NOT NULL,
    url TEXT NOT NULL,
    method TEXT NOT NULL DEFAULT 'POST',
    credential_id BIGINT NOT NULL DEFAULT 0,
    body_template TEXT NOT NULL DEFAULT '',
    encoding TEXT NOT NULL DEFAULT 'raw', -- raw|base64
    authorized BOOLEAN NOT NULL DEFAULT false,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_used_at TIMESTAMPTZ,
    last_status INTEGER,
    kind TEXT NOT NULL DEFAULT '',      -- 유형: godzilla/behinder/antSword/사용자 지정…
    host TEXT NOT NULL DEFAULT '',
    os TEXT NOT NULL DEFAULT '',
    privilege TEXT NOT NULL DEFAULT '',
    path TEXT NOT NULL DEFAULT '',
    note TEXT NOT NULL DEFAULT '',
    finding_id BIGINT NOT NULL DEFAULT 0,
    source TEXT NOT NULL DEFAULT 'manual',
    updated_at TIMESTAMPTZ,
    last_checked_at TIMESTAMPTZ,
    last_error TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_webshells_task ON webshells(task_id, id DESC);

-- 매 실행(수동/생존 확인)의 감사 이력: 누가 언제 어느 shell에 어떤 명령을 보냈는지 기록한다.
CREATE TABLE IF NOT EXISTS webshell_audit (
    id BIGSERIAL PRIMARY KEY,
    webshell_id BIGINT NOT NULL,
    task_id BIGINT NOT NULL DEFAULT 0,
    actor TEXT NOT NULL DEFAULT '',
    command TEXT NOT NULL,
    status INTEGER NOT NULL DEFAULT 0,
    at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_webshell_audit ON webshell_audit(webshell_id, at DESC);
CREATE INDEX IF NOT EXISTS idx_webshell_audit_task ON webshell_audit(task_id);

-- ============================================================================
-- OAST 대역 외(OOB) 콜백 탐지(failsafe-artex/oast 이식, HTTP-only).
-- 작업별로 token을 발급해 payload에 주입하며 대상이 리스너로 역접속하면 무응답 시나리오
-- (블라인드 SSRF/XXE/무응답 인젝션)의 요청 성립을 증명한다. 스키마는 db/oast.go의
-- oastSchema 상수와 동기화를 유지하며 기동 시 EnsureOASTTables가 동일 DDL을 재실행한다(멱등).
-- ============================================================================
CREATE TABLE IF NOT EXISTS oast_tokens (
    token       TEXT PRIMARY KEY,
    task_id     BIGINT NOT NULL DEFAULT 0,
    label       TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at  TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_oast_tokens_task ON oast_tokens(task_id);

CREATE TABLE IF NOT EXISTS oast_interactions (
    id          BIGSERIAL PRIMARY KEY,
    token       TEXT NOT NULL,
    task_id     BIGINT NOT NULL DEFAULT 0,
    proto       TEXT NOT NULL DEFAULT 'http',
    method      TEXT NOT NULL DEFAULT '',
    host        TEXT NOT NULL DEFAULT '',
    path        TEXT NOT NULL DEFAULT '',
    peer        TEXT NOT NULL DEFAULT '',
    user_agent  TEXT NOT NULL DEFAULT '',
    body        TEXT NOT NULL DEFAULT '',
    received_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    finding_id  BIGINT NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_oast_interactions_token ON oast_interactions(token, id);
CREATE INDEX IF NOT EXISTS idx_oast_interactions_task ON oast_interactions(task_id, id);

DELETE FROM mcp_servers WHERE name = 'ScopeSentry' AND (url IS NULL OR url = '');

-- ============================================================================
-- Red/Purple Team 메타데이터(MITRE ATT&CK 기법 태그 및 블루팀 탐지 상태)
-- ============================================================================
ALTER TABLE findings ADD COLUMN IF NOT EXISTS mitre_techniques TEXT[] NOT NULL DEFAULT '{}';
ALTER TABLE findings ADD COLUMN IF NOT EXISTS detection_status TEXT NOT NULL DEFAULT 'untested';
ALTER TABLE findings ADD COLUMN IF NOT EXISTS detection_notes TEXT NOT NULL DEFAULT '';
