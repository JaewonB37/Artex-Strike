package db

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// FindingRedTeamMeta stores MITRE ATT&CK technique tags and Purple Team detection feedback for a finding.
type FindingRedTeamMeta struct {
	MitreTechniques []string `json:"mitre_techniques"`
	DetectionStatus string   `json:"detection_status"`
	DetectionNotes  string   `json:"detection_notes"`
}

var mitreIDPattern = regexp.MustCompile(`^T\d{4}(?:\.\d{3})?$`)

// NormalizeMitreIDs uppercases, trims, validates, and deduplicates MITRE ATT&CK technique IDs.
func NormalizeMitreIDs(raw []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(raw))
	for _, r := range raw {
		id := strings.ToUpper(strings.TrimSpace(r))
		if !mitreIDPattern.MatchString(id) || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// ValidDetectionStatus validates Purple Team detection feedback states.
func ValidDetectionStatus(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "untested", "alerted", "logged", "blocked", "missed":
		return true
	default:
		return false
	}
}

// UpdateFindingRedTeamMeta updates MITRE ATT&CK tags and detection feedback on a finding row.
func (d *DB) UpdateFindingRedTeamMeta(findingID int64, techniques []string, detStatus, detNotes string) error {
	norm := NormalizeMitreIDs(techniques)
	status := strings.ToLower(strings.TrimSpace(detStatus))
	if status == "" {
		status = "untested"
	}
	if !ValidDetectionStatus(status) {
		return fmt.Errorf("invalid detection_status %q (expected untested|alerted|logged|blocked|missed)", detStatus)
	}
	notes := strings.TrimSpace(detNotes)
	res, err := d.Exec(
		`UPDATE findings SET mitre_techniques=$1, detection_status=$2, detection_notes=$3 WHERE id=$4`,
		norm, status, notes, findingID,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// GetFindingsRedTeamMeta fetches Red/Purple Team metadata for a batch of finding IDs.
func (d *DB) GetFindingsRedTeamMeta(findingIDs []int64) (map[int64]FindingRedTeamMeta, error) {
	out := make(map[int64]FindingRedTeamMeta, len(findingIDs))
	if len(findingIDs) == 0 {
		return out, nil
	}
	rows, err := d.Query(
		`SELECT id, COALESCE(mitre_techniques, '{}'), COALESCE(detection_status, 'untested'), COALESCE(detection_notes, '')
		 FROM findings WHERE id = ANY($1)`,
		findingIDs,
	)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var m FindingRedTeamMeta
		if err := rows.Scan(&id, &m.MitreTechniques, &m.DetectionStatus, &m.DetectionNotes); err != nil {
			return out, err
		}
		if m.MitreTechniques == nil {
			m.MitreTechniques = []string{}
		}
		out[id] = m
	}
	return out, rows.Err()
}

// AttackTimelineEvent represents one chronological event in a task's attack timeline.
type AttackTimelineEvent struct {
	At              time.Time `json:"at"`
	Kind            string    `json:"kind"` // finding | credential
	Title           string    `json:"title"`
	Severity        string    `json:"severity,omitempty"`
	Techniques      []string  `json:"techniques,omitempty"`
	DetectionStatus string    `json:"detection_status,omitempty"`
	Target          string    `json:"target,omitempty"`
}

// CredentialMatrixRow is a safe metadata-only view of a task credential (never includes plaintext secrets).
type CredentialMatrixRow struct {
	ID              int64     `json:"id"`
	TaskID          int64     `json:"task_id"`
	AssetID         int64     `json:"asset_id"`
	Kind            string    `json:"kind"`
	Username        string    `json:"username"`
	SecretHint      string    `json:"secret_hint"`
	Privilege       string    `json:"privilege"`
	VerifiedTargets []string  `json:"verified_targets"`
	Note            string    `json:"note"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// AttackPathSummary aggregates a task's entry assets, verified credentials, findings, and Purple Team metrics.
type AttackPathSummary struct {
	EntryAssets         []string              `json:"entry_assets"`
	VerifiedCredentials []CredentialMatrixRow `json:"verified_credentials"`
	CriticalFindings    []AttackTimelineEvent `json:"critical_findings"`
	MitreTechniques     []string              `json:"mitre_techniques"`
	DetectionSummary    map[string]int        `json:"detection_summary"`
}

// ListTaskCredentialMatrix returns masked credential metadata and verified target lists for a task.
func (d *DB) ListTaskCredentialMatrix(taskID int64) ([]CredentialMatrixRow, error) {
	rows, err := d.Query(
		`SELECT id, task_id, asset_id, kind, username, secret_hint, privilege, meta, COALESCE(last_used_at, created_at)
		 FROM credentials WHERE task_id=$1 ORDER BY id DESC`,
		taskID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CredentialMatrixRow{}
	for rows.Next() {
		var r CredentialMatrixRow
		var metaRaw []byte
		if err := rows.Scan(&r.ID, &r.TaskID, &r.AssetID, &r.Kind, &r.Username, &r.SecretHint, &r.Privilege, &metaRaw, &r.UpdatedAt); err != nil {
			return nil, err
		}
		var meta struct {
			VerifiedTargets []string `json:"verified_targets"`
			Note            string   `json:"note"`
		}
		if len(metaRaw) > 0 {
			_ = json.Unmarshal(metaRaw, &meta)
		}
		if meta.VerifiedTargets == nil {
			meta.VerifiedTargets = []string{}
		}
		r.VerifiedTargets = meta.VerifiedTargets
		r.Note = meta.Note
		out = append(out, r)
	}
	return out, rows.Err()
}

// UpsertTaskCredentialMatrix inserts or updates metadata-only credential tracking (never stores plaintext secrets).
func (d *DB) UpsertTaskCredentialMatrix(taskID, assetID int64, kind, username, secretHint, privilege string, verifiedTargets []string, note string) (int64, error) {
	kind = strings.TrimSpace(kind)
	if kind == "" {
		kind = "password"
	}
	username = strings.TrimSpace(username)
	if username == "" {
		return 0, fmt.Errorf("username is required")
	}
	secretHint = strings.TrimSpace(secretHint)
	privilege = strings.TrimSpace(privilege)
	note = strings.TrimSpace(note)

	var existingID int64
	var metaRaw []byte
	err := d.QueryRow(
		`SELECT id, meta FROM credentials WHERE task_id=$1 AND kind=$2 AND username=$3 ORDER BY id DESC LIMIT 1`,
		taskID, kind, username,
	).Scan(&existingID, &metaRaw)

	mergedMap := map[string]bool{}
	var mergedTargets []string
	addTarget := func(t string) {
		t = strings.TrimSpace(t)
		if t != "" && !mergedMap[t] {
			mergedMap[t] = true
			mergedTargets = append(mergedTargets, t)
		}
	}

	meta := map[string]any{}
	if err == nil {
		_ = json.Unmarshal(metaRaw, &meta)
		if prev, ok := meta["verified_targets"].([]any); ok {
			for _, item := range prev {
				if s, ok := item.(string); ok {
					addTarget(s)
				}
			}
		}
	}
	for _, t := range verifiedTargets {
		addTarget(t)
	}
	sort.Strings(mergedTargets)
	if mergedTargets == nil {
		mergedTargets = []string{}
	}
	meta["verified_targets"] = mergedTargets
	if note != "" {
		meta["note"] = note
	}
	newMeta, _ := json.Marshal(meta)

	if err == nil && existingID > 0 {
		_, uerr := d.Exec(
			`UPDATE credentials
			 SET asset_id = CASE WHEN $1 > 0 THEN $1 ELSE asset_id END,
			     secret_hint = CASE WHEN $2 <> '' THEN $2 ELSE secret_hint END,
			     privilege = CASE WHEN $3 <> '' THEN $3 ELSE privilege END,
			     meta = $4,
			     last_used_at = now()
			 WHERE id = $5`,
			assetID, secretHint, privilege, newMeta, existingID,
		)
		return existingID, uerr
	}

	var id int64
	ierr := d.QueryRow(
		`INSERT INTO credentials(task_id, asset_id, kind, username, secret_enc, secret_hint, privilege, meta, last_used_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, now())
		 RETURNING id`,
		taskID, assetID, kind, username, []byte{}, secretHint, privilege, newMeta,
	).Scan(&id)
	return id, ierr
}

// TaskAttackTimeline returns chronological findings and credential discoveries for a task.
func (d *DB) TaskAttackTimeline(taskID int64) ([]AttackTimelineEvent, error) {
	events := []AttackTimelineEvent{}

	frows, err := d.Query(
		`SELECT created_at, COALESCE(NULLIF(name,''), vulnclass), severity,
		        COALESCE(mitre_techniques, '{}'), COALESCE(detection_status, 'untested')
		 FROM findings WHERE task_id=$1 ORDER BY created_at ASC`,
		taskID,
	)
	if err != nil {
		return nil, err
	}
	defer frows.Close()
	for frows.Next() {
		var e AttackTimelineEvent
		e.Kind = "finding"
		if err := frows.Scan(&e.At, &e.Title, &e.Severity, &e.Techniques, &e.DetectionStatus); err != nil {
			return nil, err
		}
		events = append(events, e)
	}
	if err := frows.Err(); err != nil {
		return nil, err
	}

	creds, err := d.ListTaskCredentialMatrix(taskID)
	if err == nil {
		for _, c := range creds {
			events = append(events, AttackTimelineEvent{
				At:     c.UpdatedAt,
				Kind:   "credential",
				Title:  fmt.Sprintf("%s (%s)", c.Username, c.Kind),
				Target: strings.Join(c.VerifiedTargets, ", "),
			})
		}
	}

	sort.SliceStable(events, func(i, j int) bool {
		return events[i].At.Before(events[j].At)
	})
	return events, nil
}

// TaskAttackPath builds the end-to-end attack path and Purple Team detection summary for a task.
func (d *DB) TaskAttackPath(taskID int64) (*AttackPathSummary, error) {
	summary := &AttackPathSummary{
		EntryAssets:         []string{},
		VerifiedCredentials: []CredentialMatrixRow{},
		CriticalFindings:    []AttackTimelineEvent{},
		MitreTechniques:     []string{},
		DetectionSummary: map[string]int{
			"alerted":  0,
			"logged":   0,
			"blocked":  0,
			"missed":   0,
			"untested": 0,
		},
	}

	// Entry assets (up to 15 unique scope/linked assets)
	arows, err := d.Query(
		`SELECT DISTINCT COALESCE(NULLIF(a.url,''), NULLIF(a.domain,''), NULLIF(a.ip,''), '') AS label
		 FROM task_assets ta JOIN assets a ON a.id = ta.asset_id
		 WHERE ta.task_id=$1
		 LIMIT 15`,
		taskID,
	)
	if err == nil {
		defer arows.Close()
		for arows.Next() {
			var lbl string
			if err := arows.Scan(&lbl); err == nil && strings.TrimSpace(lbl) != "" {
				summary.EntryAssets = append(summary.EntryAssets, lbl)
			}
		}
	}

	if creds, cerr := d.ListTaskCredentialMatrix(taskID); cerr == nil {
		summary.VerifiedCredentials = creds
	}

	timeline, err := d.TaskAttackTimeline(taskID)
	if err != nil {
		return nil, err
	}
	techSet := map[string]bool{}
	for _, ev := range timeline {
		if ev.Kind != "finding" {
			continue
		}
		summary.CriticalFindings = append(summary.CriticalFindings, ev)
		st := strings.ToLower(strings.TrimSpace(ev.DetectionStatus))
		if st == "" {
			st = "untested"
		}
		summary.DetectionSummary[st]++
		for _, tid := range ev.Techniques {
			techSet[tid] = true
		}
	}
	for tid := range techSet {
		summary.MitreTechniques = append(summary.MitreTechniques, tid)
	}
	sort.Strings(summary.MitreTechniques)
	return summary, nil
}

// TaskAttackNavigator generates a MITRE ATT&CK Navigator v4.5 Enterprise layer JSON for a task.
func (d *DB) TaskAttackNavigator(taskID int64) (map[string]any, error) {
	timeline, err := d.TaskAttackTimeline(taskID)
	if err != nil {
		return nil, err
	}
	type techAgg struct {
		score    int
		comments []string
		missed   bool
	}
	agg := map[string]*techAgg{}
	for _, ev := range timeline {
		if ev.Kind != "finding" {
			continue
		}
		for _, tid := range ev.Techniques {
			a, ok := agg[tid]
			if !ok {
				a = &techAgg{}
				agg[tid] = a
			}
			a.score++
			if strings.EqualFold(ev.DetectionStatus, "missed") {
				a.missed = true
			}
			a.comments = append(a.comments, fmt.Sprintf("[%s/%s] %s", strings.ToUpper(ev.Severity), ev.DetectionStatus, ev.Title))
		}
	}
	techs := make([]map[string]any, 0, len(agg))
	keys := make([]string, 0, len(agg))
	for k := range agg {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		a := agg[k]
		color := "#f59e0b"
		if a.missed {
			color = "#dc2626"
		}
		techs = append(techs, map[string]any{
			"techniqueID": k,
			"score":       a.score,
			"color":       color,
			"comment":     strings.Join(a.comments, "; "),
			"enabled":     true,
		})
	}
	return map[string]any{
		"name":        fmt.Sprintf("Artex Strike Task #%d", taskID),
		"versions":    map[string]string{"attack": "15", "navigator": "4.9.5", "layer": "4.5"},
		"domain":      "enterprise-attack",
		"description": "Auto-generated MITRE ATT&CK layer from Artex Strike findings.",
		"techniques":  techs,
	}, nil
}

// RoEPolicy defines Rules of Engagement operational guardrails stored in settings["roe.policy"].
type RoEPolicy struct {
	WindowEnabled          bool   `json:"window_enabled"`
	StartHour              int    `json:"start_hour"`
	EndHour                int    `json:"end_hour"`
	Timezone               string `json:"timezone"`
	MaxAuthAttemptsPerUser int    `json:"max_auth_attempts_per_user"`
	LockoutCooldownMinutes int    `json:"lockout_cooldown_minutes"`
	Notes                  string `json:"notes"`
}

const roePolicySettingKey = "roe.policy"

// DefaultRoEPolicy returns conservative defaults for authorized engagements.
func DefaultRoEPolicy() RoEPolicy {
	return RoEPolicy{
		WindowEnabled:          false,
		StartHour:              9,
		EndHour:                18,
		Timezone:               "Asia/Seoul",
		MaxAuthAttemptsPerUser: 3,
		LockoutCooldownMinutes: 30,
		Notes:                  "",
	}
}

// CheckWindow reports whether the given timestamp falls inside the allowed engagement window.
func (p RoEPolicy) CheckWindow(now time.Time) (bool, string) {
	if !p.WindowEnabled {
		return true, "시간창 제한이 비활성화되어 있습니다."
	}
	loc := time.Local
	if strings.TrimSpace(p.Timezone) != "" {
		if l, err := time.LoadLocation(strings.TrimSpace(p.Timezone)); err == nil {
			loc = l
		}
	}
	h := now.In(loc).Hour()
	allowed := false
	if p.StartHour <= p.EndHour {
		allowed = h >= p.StartHour && h < p.EndHour
	} else {
		// Overnight window (e.g., 22:00 ~ 06:00)
		allowed = h >= p.StartHour || h < p.EndHour
	}
	if allowed {
		return true, fmt.Sprintf("허용 시간창(%02d:00~%02d:00 %s) 내입니다.", p.StartHour, p.EndHour, loc.String())
	}
	return false, fmt.Sprintf("현재 시각(%02d시 %s)은 허용 시간창(%02d:00~%02d:00) 외입니다.", h, loc.String(), p.StartHour, p.EndHour)
}

// GetRoEPolicy loads the active RoE policy from settings, falling back to DefaultRoEPolicy.
func (d *DB) GetRoEPolicy() (RoEPolicy, error) {
	p := DefaultRoEPolicy()
	raw, ok, err := d.GetSetting(roePolicySettingKey)
	if err != nil {
		return p, err
	}
	if !ok || strings.TrimSpace(raw) == "" {
		return p, nil
	}
	_ = json.Unmarshal([]byte(raw), &p)
	if p.StartHour < 0 || p.StartHour > 23 {
		p.StartHour = 9
	}
	if p.EndHour < 0 || p.EndHour > 23 {
		p.EndHour = 18
	}
	if p.MaxAuthAttemptsPerUser <= 0 {
		p.MaxAuthAttemptsPerUser = 3
	}
	if p.LockoutCooldownMinutes <= 0 {
		p.LockoutCooldownMinutes = 30
	}
	if strings.TrimSpace(p.Timezone) == "" {
		p.Timezone = "Asia/Seoul"
	}
	return p, nil
}

// SaveRoEPolicy validates and persists the RoE policy into settings.
func (d *DB) SaveRoEPolicy(p RoEPolicy) error {
	if p.StartHour < 0 || p.StartHour > 23 || p.EndHour < 0 || p.EndHour > 23 {
		return fmt.Errorf("start_hour and end_hour must be between 0 and 23")
	}
	if p.MaxAuthAttemptsPerUser <= 0 {
		p.MaxAuthAttemptsPerUser = 3
	}
	if p.LockoutCooldownMinutes <= 0 {
		p.LockoutCooldownMinutes = 30
	}
	if strings.TrimSpace(p.Timezone) == "" {
		p.Timezone = "Asia/Seoul"
	}
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return d.SetSetting(roePolicySettingKey, string(b))
}
