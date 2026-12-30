package db

import (
	"database/sql"
	"encoding/json"
	"fmt"
	neturl "net/url"
	"strings"
	"time"
)

// Playbook 무기고(v0.4.94 경험 계층, Voyager 패러다임 구현): validator PASS인 critical/high 취약점이
// 보고되면 성공한 공격 체인 스냅샷을 자동 저장한다. 같은 부류의 대상(같은 기술 스택/루트 도메인)에
// 새 의도를 보낼 때 Top3를 검색해 planner 상황에 주입한다 — 「플랫폼은 쓸수록 강해진다」.
//
// steps는 코드가 조립한 스냅샷이다(LLM 요약 없음): 의도 원문 + 가설/판정 기준 + 핵심 사실
// + 기계 검증 표시이며 모든 사실은 이미 DB에 있다. 명시적으로 하지 않는 것: LLM 요약, 관리 UI(v0.4.95).

// PlaybookStep은 성공 공격 체인의 스냅샷 단위다.
type PlaybookStep struct {
	Intent          string   `json:"intent"`                     // 그 취약점을 낸 의도 원문
	Hypothesis      string   `json:"hypothesis,omitempty"`       // 의도 가설
	SuccessCriteria string   `json:"success_criteria,omitempty"` // 성공 판정 기준
	Facts           []string `json:"facts,omitempty"`            // 취약점을 뒷받침하는 핵심 fact 텍스트
	EvidenceExcerpt string   `json:"evidence_excerpt,omitempty"` // 증거 앞 500자
	ValidateMarker  string   `json:"validate_marker,omitempty"`  // validate:<token>:pass
}

// Playbook은 재사용 가능한 성공 공격 체인이다.
type Playbook struct {
	ID         int64          `json:"id"`
	Name       string         `json:"name"`
	VulnClass  string         `json:"vulnclass"`
	Severity   string         `json:"severity"`
	RootDomain string         `json:"root_domain,omitempty"`
	Techs      []string       `json:"techs,omitempty"`
	URLPattern string         `json:"url_pattern,omitempty"` // 정규화한 경로 패턴(숫자/hex 정규화)
	Steps      []PlaybookStep `json:"steps"`
	FindingID  int64          `json:"finding_id,omitempty"`
	TaskID     int64          `json:"task_id,omitempty"`
	UsedCount  int            `json:"used_count"`
	LastUsedAt *time.Time     `json:"last_used_at,omitempty"`
	CreatedAt  time.Time      `json:"created_at"`
}

// playbookFindingRow는 CapturePlaybook 내부의 finding 스냅샷이다.
type playbookFindingRow struct {
	VulnClass string
	Severity  string
	Name      string
	Summary   string
	Evidence  string
	NodeID    sql.NullInt64
	AssetIDs  []byte
}

// EnsurePlaybookSchema는 테이블/인덱스를 만든다(멱등, 테스트와 옛 DB 공용).
func (d *DB) EnsurePlaybookSchema() error {
	// 멱등 마이그레이션(v0.9.70): playbook은 작업 수준 경험이며 전역 공유 저장소가 아니다. 옛 테이블의
	// 유일 키 (key,root_domain)은 A 작업의 성공 체인을 B 작업이 검색하게 했고 steps에는 증거 발췌도
	// 있었다. (key,root_domain,task_id)로 통일한다. 과거 NULL 행은 task 0으로 옮기며(실제 작업에 매칭되지
	// 않음), 보존이 필요하면 finding_id로 채운다.
	_, err := d.Exec(`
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
    task_id     BIGINT NOT NULL DEFAULT 0,
    used_count  INTEGER NOT NULL DEFAULT 1,
    last_used_at TIMESTAMPTZ,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
ALTER TABLE playbooks ADD COLUMN IF NOT EXISTS task_id BIGINT;
UPDATE playbooks SET task_id = 0 WHERE task_id IS NULL;
ALTER TABLE playbooks ALTER COLUMN task_id SET DEFAULT 0;
ALTER TABLE playbooks ALTER COLUMN task_id SET NOT NULL;
DROP INDEX IF EXISTS uq_playbooks_key;
CREATE UNIQUE INDEX IF NOT EXISTS uq_playbooks_key ON playbooks(key, root_domain, task_id);
CREATE INDEX IF NOT EXISTS idx_playbooks_tech ON playbooks USING gin(techs);
CREATE INDEX IF NOT EXISTS idx_playbooks_task ON playbooks(task_id, vulnclass);
`)
	return err
}

// playbookKey는 중복 제거 키를 정규화한다: vulnclass + 경로 패턴(숫자 구간→N, hex 구간→H).
// 같은 부류 취약점의 같은 경로 패턴 = 같은 경험이며, 행을 쌓지 않고 used_count++.
func playbookKey(vulnclass, url string) string {
	u, err := neturl.Parse(url)
	if err != nil {
		return strings.ToLower(vulnclass)
	}
	var segs []string
	for _, seg := range strings.Split(strings.Trim(u.Path, "/"), "/") {
		if seg == "" {
			continue
		}
		switch {
		case simUUIDRE.MatchString(seg):
			segs = append(segs, "U")
		case simHexRE.MatchString(seg):
			segs = append(segs, "H")
		case simNumRE.MatchString(seg):
			segs = append(segs, "N")
		default:
			segs = append(segs, strings.ToLower(seg))
		}
	}
	return strings.ToLower(vulnclass) + "|" + strings.Join(segs, "/")
}

// playbookURLPattern은 URL 경로 패턴을 정규화한다(query 제거).
func playbookURLPattern(raw string) string {
	u, err := neturl.Parse(raw)
	if err != nil {
		return ""
	}
	var segs []string
	for _, seg := range strings.Split(strings.Trim(u.Path, "/"), "/") {
		if seg == "" {
			continue
		}
		switch {
		case simUUIDRE.MatchString(seg):
			segs = append(segs, "U")
		case simHexRE.MatchString(seg):
			segs = append(segs, "H")
		case simNumRE.MatchString(seg):
			segs = append(segs, "N")
		default:
			segs = append(segs, strings.ToLower(seg))
		}
	}
	return strings.Join(segs, "/")
}

// CapturePlaybook은 저장된 finding에서 playbook을 조립해 저장한다(agent 보고 콜백이 호출).
// 같은 key+root_domain이 있으면 used_count++ / techs 병합 / 더 심각한 severity 선택 /
// steps 추가(부풀지 않게 상한 5개).
// 조립 내용은 모두 DB의 사실이다: finding 본체 + 연결 자산(technologies/URL) +
// 원천 의도(derived_from을 거슬러 hypothesis/success_criteria/원문) + 기계 검증 표시.
func (d *DB) CapturePlaybook(taskID int64, findingID int64, validateMarker string) (int64, error) {
	if d == nil {
		return 0, fmt.Errorf("db nil")
	}
	var f playbookFindingRow
	err := d.QueryRow(`SELECT vulnclass, severity, name, summary, evidence, node_id, asset_ids FROM findings WHERE id=$1`, findingID).
		Scan(&f.VulnClass, &f.Severity, &f.Name, &f.Summary, &f.Evidence, &f.NodeID, &f.AssetIDs)
	if err != nil {
		return 0, fmt.Errorf("finding %d이(가) 없습니다: %w", findingID, err)
	}
	// 연결 자산: URL과 기술 스택(URL이 있는 첫 번째를 취함)
	var rootDomain, url string
	var techs []string
	if len(f.AssetIDs) > 0 {
		var ids []int64
		if json.Unmarshal(f.AssetIDs, &ids) == nil && len(ids) > 0 {
			var techJSON string
			row := d.QueryRow(`SELECT COALESCE(root_domain,''), COALESCE(url,''), COALESCE(array_to_json(technologies)::text,'[]') FROM assets WHERE id=$1`, ids[0])
			if err := row.Scan(&rootDomain, &url, &techJSON); err != nil {
				techs = nil
			} else {
				_ = json.Unmarshal([]byte(techJSON), &techs)
			}
		}
	}
	urlPattern := playbookURLPattern(url)
	step := PlaybookStep{EvidenceExcerpt: clipStrPlaybook(f.Evidence, 500), ValidateMarker: validateMarker}
	if f.NodeID.Valid {
		// 원천 의도 스냅샷: finding 노드에서 derived_from을 따라 intent 노드까지 거슬러 올라간다
		var text, payload string
		err := d.QueryRow(`
SELECT COALESCE(payload->>'text',''), COALESCE(payload->>'summary','')
FROM exploration_nodes WHERE id = (
    SELECT parent_id FROM exploration_edges WHERE child_id = $1 AND rel = 'derived_from' LIMIT 1
)`, f.NodeID.Int64).Scan(&text, &payload)
		if err == nil {
			step.Intent = text
			var ip struct {
				Hypothesis      string `json:"hypothesis"`
				SuccessCriteria string `json:"success_criteria"`
			}
			if json.Unmarshal([]byte(payload), &ip) == nil {
				step.Hypothesis = ip.Hypothesis
				step.SuccessCriteria = ip.SuccessCriteria
			}
		}
		// 핵심 facts: finding과 부모가 같은 선행 fact 노드(≤3개)
		factRows, ferr := d.Query(`
SELECT COALESCE(payload->>'text','') FROM exploration_nodes
WHERE kind='fact' AND id IN (
    SELECT parent_id FROM exploration_edges WHERE child_id = $1 AND rel='derived_from'
) ORDER BY id LIMIT 3`, f.NodeID.Int64)
		if ferr == nil {
			defer factRows.Close()
			for factRows.Next() {
				var t string
				if factRows.Scan(&t) == nil && strings.TrimSpace(t) != "" {
					step.Facts = append(step.Facts, clipStrPlaybook(t, 200))
				}
			}
		}
	}
	stepsJSON, err := json.Marshal([]PlaybookStep{step})
	if err != nil {
		return 0, err
	}
	name := fmt.Sprintf("%s · %s", f.VulnClass, firstNonEmpty(f.Name, clipStrPlaybook(f.Summary, 60), urlPattern))
	key := playbookKey(f.VulnClass, url)

	// severity는 새것과 옛것 중 더 심각한 쪽을 취한다(등급은 Go에서 정해 사용자 정의 SQL 함수에 의존하지 않는다).
	sev := f.Severity
	var oldSev string
	_ = d.QueryRow(`SELECT severity FROM playbooks WHERE key=$1 AND root_domain=$2 AND task_id=$3`, key, rootDomain, taskID).Scan(&oldSev)
	if severityRank(oldSev) < severityRank(sev) {
		sev = oldSev
	}
	var id int64
	err = d.QueryRow(`
INSERT INTO playbooks(name, key, vulnclass, severity, root_domain, techs, url_pattern, steps, finding_id, task_id)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8::jsonb,$9,$10)
ON CONFLICT (key, root_domain, task_id) DO UPDATE SET
    used_count = playbooks.used_count + 1,
    last_used_at = now(),
    techs = (SELECT ARRAY(SELECT DISTINCT unnest(playbooks.techs || EXCLUDED.techs))),
    severity = $11,
    steps = CASE WHEN jsonb_array_length(playbooks.steps) < 5
                 THEN playbooks.steps || EXCLUDED.steps ELSE playbooks.steps END
RETURNING id`,
		name, key, f.VulnClass, sev, rootDomain, techs, urlPattern, stepsJSON, findingID, taskID, sev,
	).Scan(&id)
	return id, err
}

// MatchPlaybooks는 같은 부류 대상의 과거 성공 선례를 검색한다: vulnclass 일치 또는 기술 스택 교집합,
// used_count DESC로 Top limit. root_domain이 같은 것을 앞에 둔다(같은 대상 계열의 신뢰도가 가장 높다).
func (d *DB) MatchPlaybooks(taskID int64, vulnclass string, techs []string, rootDomain string, limit int) []Playbook {
	if d == nil || taskID <= 0 || limit <= 0 {
		return nil
	}
	rows, err := d.Query(`
SELECT id, name, vulnclass, severity, COALESCE(root_domain,''), COALESCE(array_to_json(techs)::text,'[]'),
       COALESCE(url_pattern,''), steps, used_count, last_used_at, task_id
FROM playbooks
WHERE task_id = $1
  AND (vulnclass = $2 OR techs && $3::text[])
ORDER BY (root_domain = $4) DESC, used_count DESC, last_used_at DESC NULLS LAST
LIMIT $5`, taskID, vulnclass, techs, rootDomain, limit)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []Playbook
	for rows.Next() {
		var p Playbook
		var techJSON string
		var stepsJSON []byte
		if err := rows.Scan(&p.ID, &p.Name, &p.VulnClass, &p.Severity, &p.RootDomain, &techJSON,
			&p.URLPattern, &stepsJSON, &p.UsedCount, &p.LastUsedAt, &p.TaskID); err != nil {
			continue
		}
		_ = json.Unmarshal([]byte(techJSON), &p.Techs)
		_ = json.Unmarshal(stepsJSON, &p.Steps)
		out = append(out, p)
	}
	return out
}

// MarkPlaybookUsed는 「선례를 참고함」 1회를 명시적으로 기록한다.
func (d *DB) MarkPlaybookUsed(id int64) {
	if d == nil || id <= 0 {
		return
	}
	_, _ = d.Exec(`UPDATE playbooks SET used_count = used_count + 1, last_used_at = now() WHERE id=$1`, id)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func clipStrPlaybook(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

// severityRank는 심각할수록 크다(critical=4). playbook severity에서 더 심각한 쪽을 고를 때 쓴다.
func severityRank(s string) int {
	switch strings.ToLower(s) {
	case "critical":
		return 4
	case "high":
		return 3
	case "medium":
		return 2
	case "low":
		return 1
	}
	return 0
}
