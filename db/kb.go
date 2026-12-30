package db

// 지식 베이스(KB v2).
//
// skills/(패키지와 함께 배포하는 정적 방법론), vuln_cves(외부 CVE 정보)와 상호 보완한다:
// 여기에는 「실전에서 쌓은 방법과 기법」을 저장하며, agent가 작업 중 검색하고(kb_search)
// 사람이 지식 페이지에서 관리한다. 외부 지식 팩은 기본 draft이며 사람이 채택해야 기본 검색에 들어간다.
//
// 설계 제약:
//   - 새 지식은 기본 status=draft로 기본 검색에 참여하지 않는다. 잘못된 경험 하나가 이후 모든
//     작업에 검색되면 지식 베이스가 스스로 오염된다. 사람이 채택해야 approved가 된다.
//   - 중복 제거 키는 「정규화한 제목」(nkey)이며, 같은 제목의 반복 기록은 uses만 누적하고 쓰레기를 쌓지 않는다.
//   - 검색은 search_text + FTS/facets로 거칠게 거른 뒤 Go 쪽에서 RRF 융합한다. 중국어용 형태소
//     분석 확장을 설치하지 않기 위해서이며, 항목 규모(수백~수천)에서 충분히 빠르다.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"
)

const (
	MaxKBTitleRunes       = 200
	MaxKBDescriptionRunes = 2000
	MaxKBDetailRunes      = 20000
	MaxKBCommands         = 50
	MaxKBCommandRunes     = 2000
	MaxKBTags             = 32
	MaxKBTagRunes         = 48
	// MaxKBPageSize는 페이지당 반환 건수를 제한한다(프런트엔드 페이징과 API 공용).
	MaxKBPageSize = 200
)

// 지식 계층. 일반 지식은 general에 두고, 보안 운영은 object/infra/weakness/evidence
// 네 계층(대상/인프라/약점/증거)으로 정리할 수 있다.
const (
	KBLayerGeneral  = "general"
	KBLayerObject   = "object"
	KBLayerInfra    = "infra"
	KBLayerWeakness = "weakness"
	KBLayerEvidence = "evidence"
)

const (
	KBStatusDraft      = "draft"
	KBStatusApproved   = "approved"
	KBStatusDeprecated = "deprecated"
)

const (
	KBOriginSeed    = "seed"
	KBOriginLearned = "learned"
	KBOriginManual  = "manual"
)

const (
	KBConfidenceObserved = "observed"
	KBConfidenceInferred = "inferred"
)

var (
	ErrKBEntryInvalid      = errors.New("invalid kb entry")
	ErrKBEntryNameConflict = errors.New("kb entry already exists")
	ErrKBEntryNotFound     = errors.New("kb entry not found")
)

// ValidKBLayer는 지식 계층을 검사한다.
func ValidKBLayer(v string) bool {
	switch v {
	case KBLayerGeneral, KBLayerObject, KBLayerInfra, KBLayerWeakness, KBLayerEvidence:
		return true
	}
	return false
}

// ValidKBStatus는 항목 상태를 검사한다.
func ValidKBStatus(v string) bool {
	switch v {
	case KBStatusDraft, KBStatusApproved, KBStatusDeprecated:
		return true
	}
	return false
}

// ValidKBOrigin은 출처 유형을 검사한다.
func ValidKBOrigin(v string) bool {
	switch v {
	case KBOriginSeed, KBOriginLearned, KBOriginManual:
		return true
	}
	return false
}

// ValidKBConfidence는 신뢰도를 검사한다.
func ValidKBConfidence(v string) bool {
	switch v {
	case KBConfidenceObserved, KBConfidenceInferred:
		return true
	}
	return false
}

// KBEntry는 지식 베이스의 지식 한 건이다.
type KBEntry struct {
	ID          int64      `json:"id"`
	NKey        string     `json:"-"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	Detail      string     `json:"detail"`
	Commands    []string   `json:"commands"`
	Tags        []string   `json:"tags"`
	Layer       string     `json:"layer"`
	Origin      string     `json:"origin"`
	Status      string     `json:"status"`
	Confidence  string     `json:"confidence"`
	Source      string     `json:"source"`
	TaskID      *int64     `json:"task_id,omitempty"`
	FindingID   *int64     `json:"finding_id,omitempty"`
	Uses        int        `json:"uses"`
	LastUsedAt  *time.Time `json:"last_used_at,omitempty"`
	CreatedBy   string     `json:"created_by"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	// v2 구조화 필드: 검색/필터용. 옛 항목은 비어 있다.
	QualityScore float64    `json:"quality_score,omitempty"`
	Products     []string   `json:"products,omitempty"`
	VulnClasses  []string   `json:"vuln_classes,omitempty"`
	Platforms    []string   `json:"platforms,omitempty"`
	CVEIDs       []string   `json:"cve_ids,omitempty"`
	License      string     `json:"license,omitempty"`
	VerifiedAt   *time.Time `json:"verified_at,omitempty"`
}

// KBEntryInput은 생성/되쓰기 페이로드다(정규화 후 사용).
type KBEntryInput struct {
	Title       string
	Description string
	Detail      string
	Commands    []string
	Tags        []string
	Layer       string
	Origin      string
	Status      string
	Confidence  string
	Source      string
	TaskID      *int64
	FindingID   *int64
	CreatedBy   string
	Products    []string
	VulnClasses []string
	Platforms   []string
	CVEIDs      []string
	License     string
}

// KBEntryPatch는 명시적으로 설정한 필드만 바꾼다.
type KBEntryPatch struct {
	Title          *string
	Description    *string
	Detail         *string
	Commands       []string
	SetCommands    bool
	Tags           []string
	SetTags        bool
	Layer          *string
	Status         *string
	Confidence     *string
	Source         *string
	Products       []string
	SetProducts    bool
	VulnClasses    []string
	SetVulnClasses bool
	Platforms      []string
	SetPlatforms   bool
	CVEIDs         []string
	SetCVEIDs      bool
	License        *string
}

// KBFilter는 관리 페이지의 필터 조건이다(정확 일치 + 제목/본문 부분 검색).
type KBFilter struct {
	Query       string
	Layer       string
	Status      string
	Origin      string
	Tags        []string
	MinQuality  float64
	Products    []string
	VulnClasses []string
}

// KBSearchQuery는 agent 검색 조건이다.
type KBSearchQuery struct {
	Query             string
	Tags              []string
	Layers            []string
	Limit             int
	IncludeDraft      bool // 기본 false: 초안은 검색에 참여하지 않는다
	IncludeDeprecated bool
	// NoLog가 true면 검색 로그를 끈다(평가/읽기 전용 DB용).
	NoLog bool
	// Mode: auto(기본 v2, 실패 시 legacy로 대체) / v2 / legacy.
	Mode        string
	MinQuality  float64
	Products    []string
	VulnClasses []string
	CVEIDs      []string
	// Actor/TaskID는 검색 로그 귀속의 필수 항목이다. Actor가 비면 "unknown"으로 저장한다.
	// TaskID=0은 작업이 아닌 세션(채팅/평가)이며, 작업 안의 호출은 실제 tasks.id를 넘겨야 한다.
	Actor  string
	TaskID int64
}

// KBSearchHit는 점수가 붙은 검색 결과다(요약만 반환, 본문은 Get으로).
type KBSearchHit struct {
	*KBEntry
	Score    float64  `json:"score"`
	Snippet  string   `json:"snippet,omitempty"`
	Channels []string `json:"channels,omitempty"`
}

const kbEntryCols = `id, nkey, title, description, detail, commands, tags, layer, origin,
       status, confidence, source, task_id, finding_id, uses, last_used_at,
       created_by, created_at, updated_at, quality_score, products, vuln_classes,
       platforms, cve_ids, license, verified_at`

// KBStore는 지식 베이스 저장소다. 전역 공유(작업 간)이며 생성 후 오래 보유한다.
//
// learnedStatus는 agent가 되쓰는 항목의 기본 상태다: 기본 draft(검토 대기)이며, 운영자가 설정에서
// approved(자동 반영)로 바꿀 수 있다. atomic에 저장해 설정 변경 시 핫 업데이트하며 실행 중인 작업에 영향이 없다.
type KBStore struct {
	db            *DB
	learnedStatus atomic.Value // string
}

// KB는 지식 베이스 저장소를 반환한다.
func (d *DB) KB() *KBStore { return &KBStore{db: d} }

// SetLearnedStatus는 agent가 되쓰는 항목의 기본 상태(draft/approved)를 설정한다.
func (s *KBStore) SetLearnedStatus(status string) {
	if !ValidKBStatus(status) {
		return
	}
	s.learnedStatus.Store(status)
}

func (s *KBStore) defaultLearnedStatus() string {
	if v, ok := s.learnedStatus.Load().(string); ok && v != "" {
		return v
	}
	return KBStatusDraft
}

func scanKBEntry(row interface{ Scan(...any) error }) (KBEntry, error) {
	var e KBEntry
	var cmdRaw, tagRaw, prodRaw, classRaw, platRaw, cveRaw []byte
	if err := row.Scan(&e.ID, &e.NKey, &e.Title, &e.Description, &e.Detail,
		&cmdRaw, &tagRaw, &e.Layer, &e.Origin, &e.Status, &e.Confidence,
		&e.Source, &e.TaskID, &e.FindingID, &e.Uses, &e.LastUsedAt,
		&e.CreatedBy, &e.CreatedAt, &e.UpdatedAt, &e.QualityScore,
		&prodRaw, &classRaw, &platRaw, &cveRaw, &e.License, &e.VerifiedAt); err != nil {
		return e, err
	}
	e.Commands = []string{}
	if len(cmdRaw) > 0 {
		if err := json.Unmarshal(cmdRaw, &e.Commands); err != nil {
			return e, err
		}
	}
	e.Tags = []string{}
	if len(tagRaw) > 0 {
		if err := json.Unmarshal(tagRaw, &e.Tags); err != nil {
			return e, err
		}
	}
	e.Products = jsonStrings(prodRaw)
	e.VulnClasses = jsonStrings(classRaw)
	e.Platforms = jsonStrings(platRaw)
	e.CVEIDs = jsonStrings(cveRaw)
	return e, nil
}

func jsonStrings(raw []byte) []string {
	out := []string{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return out
}

func marshalKBStrings(items []string) ([]byte, error) {
	if items == nil {
		items = []string{}
	}
	return json.Marshal(items)
}

// kbNKey는 중복 제거 키다: 제목의 공백을 접고 소문자로 바꾼다. 제목이 같아도 표현이 다르면 자동
// 병합하지 않는다 — 서로 다른 경험을 하나로 잘못 접는 것보다 두 건을 남겨 사람이 합치는 편이 낫다.
func kbNKey(title string) string {
	return strings.ToLower(strings.Join(strings.Fields(title), " "))
}

func kbNormalizeTags(tags []string) ([]string, error) {
	if len(tags) > MaxKBTags {
		return nil, fmt.Errorf("%w: too many tags (max %d)", ErrKBEntryInvalid, MaxKBTags)
	}
	out := make([]string, 0, len(tags))
	seen := map[string]bool{}
	for _, tag := range tags {
		t := strings.ToLower(strings.TrimSpace(tag))
		if t == "" || seen[t] {
			continue
		}
		if utf8.RuneCountInString(t) > MaxKBTagRunes {
			return nil, fmt.Errorf("%w: tag %q too long", ErrKBEntryInvalid, t)
		}
		seen[t] = true
		out = append(out, t)
	}
	sort.Strings(out)
	return out, nil
}

func kbNormalizeCommands(cmds []string) ([]string, error) {
	if len(cmds) > MaxKBCommands {
		return nil, fmt.Errorf("%w: too many commands (max %d)", ErrKBEntryInvalid, MaxKBCommands)
	}
	out := make([]string, 0, len(cmds))
	for _, c := range cmds {
		c = strings.TrimSpace(utf8Clean(c))
		if c == "" {
			continue
		}
		if utf8.RuneCountInString(c) > MaxKBCommandRunes {
			return nil, fmt.Errorf("%w: one command exceeds %d characters", ErrKBEntryInvalid, MaxKBCommandRunes)
		}
		out = append(out, c)
	}
	return out, nil
}

func normalizeKBEntryInput(in KBEntryInput) (KBEntryInput, string, error) {
	in.Title = strings.Join(strings.Fields(utf8Clean(in.Title)), " ")
	in.Description = strings.TrimSpace(utf8Clean(in.Description))
	in.Detail = strings.TrimSpace(utf8Clean(in.Detail))
	in.Source = strings.TrimSpace(utf8Clean(in.Source))
	in.CreatedBy = strings.TrimSpace(utf8Clean(in.CreatedBy))

	switch {
	case in.Title == "":
		return in, "", fmt.Errorf("%w: title is required", ErrKBEntryInvalid)
	case utf8.RuneCountInString(in.Title) > MaxKBTitleRunes:
		return in, "", fmt.Errorf("%w: title exceeds %d characters", ErrKBEntryInvalid, MaxKBTitleRunes)
	case utf8.RuneCountInString(in.Description) > MaxKBDescriptionRunes:
		return in, "", fmt.Errorf("%w: description exceeds %d characters", ErrKBEntryInvalid, MaxKBDescriptionRunes)
	case utf8.RuneCountInString(in.Detail) > MaxKBDetailRunes:
		return in, "", fmt.Errorf("%w: detail exceeds %d characters", ErrKBEntryInvalid, MaxKBDetailRunes)
	}

	var err error
	if in.Commands, err = kbNormalizeCommands(in.Commands); err != nil {
		return in, "", err
	}
	if in.Tags, err = kbNormalizeTags(in.Tags); err != nil {
		return in, "", err
	}

	if in.Layer == "" {
		in.Layer = KBLayerGeneral
	}
	if !ValidKBLayer(in.Layer) {
		return in, "", fmt.Errorf("%w: unknown layer %q", ErrKBEntryInvalid, in.Layer)
	}
	if in.Origin == "" {
		in.Origin = KBOriginManual
	}
	if !ValidKBOrigin(in.Origin) {
		return in, "", fmt.Errorf("%w: unknown origin %q", ErrKBEntryInvalid, in.Origin)
	}
	if in.Status == "" {
		in.Status = KBStatusDraft
	}
	if !ValidKBStatus(in.Status) {
		return in, "", fmt.Errorf("%w: unknown status %q", ErrKBEntryInvalid, in.Status)
	}
	if in.Confidence == "" {
		in.Confidence = KBConfidenceObserved
	}
	if !ValidKBConfidence(in.Confidence) {
		return in, "", fmt.Errorf("%w: unknown confidence %q", ErrKBEntryInvalid, in.Confidence)
	}
	in.Products = normalizeKBFacetList(in.Products)
	in.VulnClasses = normalizeKBFacetList(in.VulnClasses)
	in.Platforms = normalizeKBFacetList(in.Platforms)
	in.CVEIDs = normalizeKBFacetList(in.CVEIDs)
	in.License = strings.TrimSpace(utf8Clean(in.License))
	return in, kbNKey(in.Title), nil
}

func kbUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// Create는 지식을 새로 만든다. 같은 제목이 있으면 ErrKBEntryNameConflict를 반환한다.
func (s *KBStore) Create(in KBEntryInput) (*KBEntry, error) {
	in, nkey, err := normalizeKBEntryInput(in)
	if err != nil {
		return nil, err
	}
	cmdJSON, err := marshalKBStrings(in.Commands)
	if err != nil {
		return nil, err
	}
	tagJSON, err := marshalKBStrings(in.Tags)
	if err != nil {
		return nil, err
	}
	in.Products, in.VulnClasses, in.Platforms, in.CVEIDs = inferKBFacets(in)
	searchText := BuildKBSearchText(in)
	prodJSON, _ := marshalKBStrings(in.Products)
	classJSON, _ := marshalKBStrings(in.VulnClasses)
	platJSON, _ := marshalKBStrings(in.Platforms)
	cveJSON, _ := marshalKBStrings(in.CVEIDs)
	quality := ComputeKBQuality(in, 0, nil)
	e, err := scanKBEntry(s.db.QueryRow(`
INSERT INTO kb_entries(title, nkey, description, detail, commands, tags, layer,
                       origin, status, confidence, source, task_id, finding_id, created_by,
                       search_text, products, vuln_classes, platforms, cve_ids, license,
                       quality_score, verified_at)
VALUES ($1,$2,$3,$4,$5::jsonb,$6::jsonb,$7,$8,$9,$10,$11,$12,$13,$14,
        $15,$16::jsonb,$17::jsonb,$18::jsonb,$19::jsonb,$20,$21,
        CASE WHEN $9='approved' THEN now() END)
ON CONFLICT (nkey) DO NOTHING
RETURNING `+kbEntryCols,
		in.Title, nkey, in.Description, in.Detail, cmdJSON, tagJSON, in.Layer,
		in.Origin, in.Status, in.Confidence, in.Source, in.TaskID, in.FindingID, in.CreatedBy,
		searchText, prodJSON, classJSON, platJSON, cveJSON, in.License, quality))
	if err == sql.ErrNoRows {
		return nil, ErrKBEntryNameConflict
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

// UpsertLearned는 agent가 배운 지식을 쓴다: 같은 제목이 있으면 uses만 누적하고 원래 항목을
// 반환하며, 사람이 정리한 본문은 덮어쓰지 않는다. created는 이번에 새로 만들었는지를 뜻한다.
func (s *KBStore) UpsertLearned(in KBEntryInput) (*KBEntry, bool, error) {
	in.Origin = KBOriginLearned
	if in.Status == "" {
		in.Status = s.defaultLearnedStatus()
	}
	in, nkey, err := normalizeKBEntryInput(in)
	if err != nil {
		return nil, false, err
	}
	cmdJSON, err := marshalKBStrings(in.Commands)
	if err != nil {
		return nil, false, err
	}
	tagJSON, err := marshalKBStrings(in.Tags)
	if err != nil {
		return nil, false, err
	}
	in.Products, in.VulnClasses, in.Platforms, in.CVEIDs = inferKBFacets(in)
	searchText := BuildKBSearchText(in)
	prodJSON, _ := marshalKBStrings(in.Products)
	classJSON, _ := marshalKBStrings(in.VulnClasses)
	platJSON, _ := marshalKBStrings(in.Platforms)
	cveJSON, _ := marshalKBStrings(in.CVEIDs)
	quality := ComputeKBQuality(in, 0, nil)
	var e KBEntry
	var cmdRaw, tagRaw, prodRaw, classRaw, platRaw, cveRaw []byte
	var inserted bool
	err = s.db.QueryRow(`
INSERT INTO kb_entries(title, nkey, description, detail, commands, tags, layer,
                       origin, status, confidence, source, task_id, finding_id, created_by,
                       search_text, products, vuln_classes, platforms, cve_ids, license,
                       quality_score, verified_at)
VALUES ($1,$2,$3,$4,$5::jsonb,$6::jsonb,$7,$8,$9,$10,$11,$12,$13,$14,
        $15,$16::jsonb,$17::jsonb,$18::jsonb,$19::jsonb,$20,$21,
        CASE WHEN $9='approved' THEN now() END)
ON CONFLICT (nkey) DO UPDATE
   SET uses = kb_entries.uses + 1, last_used_at = now()
RETURNING `+kbEntryCols+`, (xmax = 0)`,
		in.Title, nkey, in.Description, in.Detail, cmdJSON, tagJSON, in.Layer,
		in.Origin, in.Status, in.Confidence, in.Source, in.TaskID, in.FindingID, in.CreatedBy,
		searchText, prodJSON, classJSON, platJSON, cveJSON, in.License, quality,
	).Scan(&e.ID, &e.NKey, &e.Title, &e.Description, &e.Detail,
		&cmdRaw, &tagRaw, &e.Layer, &e.Origin, &e.Status, &e.Confidence,
		&e.Source, &e.TaskID, &e.FindingID, &e.Uses, &e.LastUsedAt,
		&e.CreatedBy, &e.CreatedAt, &e.UpdatedAt, &e.QualityScore,
		&prodRaw, &classRaw, &platRaw, &cveRaw, &e.License, &e.VerifiedAt, &inserted)
	if err != nil {
		return nil, false, err
	}
	e.Commands = []string{}
	_ = json.Unmarshal(cmdRaw, &e.Commands)
	e.Tags = []string{}
	_ = json.Unmarshal(tagRaw, &e.Tags)
	e.Products = jsonStrings(prodRaw)
	e.VulnClasses = jsonStrings(classRaw)
	e.Platforms = jsonStrings(platRaw)
	e.CVEIDs = jsonStrings(cveRaw)
	return &e, inserted, nil
}

// Get은 id로 한 건을 가져온다. 없으면 ErrKBEntryNotFound를 반환한다.
func (s *KBStore) Get(id int64) (*KBEntry, error) {
	e, err := scanKBEntry(s.db.QueryRow(`SELECT `+kbEntryCols+` FROM kb_entries WHERE id=$1`, id))
	if err == sql.ErrNoRows {
		return nil, ErrKBEntryNotFound
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

// GetByNKey는 중복 제거 키로 한 건을 가져온다(되쓰기 중복 판정용).
func (s *KBStore) GetByNKey(nkey string) (*KBEntry, error) {
	e, err := scanKBEntry(s.db.QueryRow(`SELECT `+kbEntryCols+` FROM kb_entries WHERE nkey=$1`, nkey))
	if err == sql.ErrNoRows {
		return nil, ErrKBEntryNotFound
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

// kbTextOR은 질의를 token으로 나눠 「아무 단어나 일치」하는 ILIKE 1차 필터 조건을 만든다.
//
// `%q%` 전체 문자열 매칭은 쓸 수 없다: 지식 항목의 표기는 질의와 글자 그대로 같은 경우가 거의 없어
// (「ThinkPHP RCE」로 찾는데 본문은 「ThinkPHP 路由 RCE」), 전체 매칭은 1차 필터에서 버려 뒤의
// 점수 계산이 아무리 정확해도 소용없다.
func kbTextOR(alias, query string, args []any) (string, []any) {
	tokens := kbTokenize(query)
	if len(tokens) == 0 {
		return "", args
	}
	seen := map[string]bool{}
	ors := make([]string, 0, len(tokens))
	for _, t := range tokens {
		if seen[t] {
			continue
		}
		if len(ors) >= 8 { // 1차 필터 조건은 무한정 늘리지 않는다
			break
		}
		seen[t] = true
		args = append(args, "%"+escapeLike(t)+"%")
		n := len(args)
		ors = append(ors, fmt.Sprintf(
			`(%[1]s.title ILIKE $%[2]d ESCAPE '\' OR %[1]s.description ILIKE $%[2]d ESCAPE '\' OR %[1]s.detail ILIKE $%[2]d ESCAPE '\')`,
			alias, n))
	}
	if len(ors) == 0 {
		return "", args
	}
	return "(" + strings.Join(ors, " OR ") + ")", args
}

// kbWhere는 관리 페이지 필터 조건을 만든다(페이징과 건수 공용).
func kbWhere(f KBFilter) (string, []any) {
	var conds []string
	var args []any
	add := func(col, val string) {
		if val == "" {
			return
		}
		args = append(args, val)
		conds = append(conds, fmt.Sprintf("k.%s = $%d", col, len(args)))
	}
	add("layer", f.Layer)
	add("status", f.Status)
	add("origin", f.Origin)
	if q := strings.TrimSpace(f.Query); q != "" {
		var clause string
		clause, args = kbTextOR("k", q, args)
		if clause != "" {
			conds = append(conds, clause)
		}
	}
	for _, tag := range f.Tags {
		tag = strings.ToLower(strings.TrimSpace(tag))
		if tag == "" {
			continue
		}
		raw, _ := json.Marshal([]string{tag})
		args = append(args, raw)
		conds = append(conds, fmt.Sprintf("k.tags @> $%d::jsonb", len(args)))
	}
	addFacet := func(col string, values []string) {
		for _, v := range values {
			v = strings.ToLower(strings.TrimSpace(v))
			if v == "" {
				continue
			}
			raw, _ := json.Marshal([]string{v})
			args = append(args, raw)
			conds = append(conds, fmt.Sprintf("k.%s @> $%d::jsonb", col, len(args)))
		}
	}
	addFacet("products", f.Products)
	addFacet("vuln_classes", f.VulnClasses)
	if f.MinQuality > 0 {
		args = append(args, f.MinQuality)
		conds = append(conds, fmt.Sprintf("k.quality_score >= $%d", len(args)))
	}
	if len(conds) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

// List는 관리 페이지의 한 페이지 데이터와 총수를 반환한다. page는 1부터.
func (s *KBStore) List(f KBFilter, page, pageSize int) ([]*KBEntry, int, error) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > MaxKBPageSize {
		pageSize = MaxKBPageSize
	}
	where, args := kbWhere(f)

	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM kb_entries k`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if total == 0 || page > (total-1)/pageSize+1 {
		return []*KBEntry{}, total, nil
	}

	pageArgs := append(append([]any{}, args...), pageSize, (page-1)*pageSize)
	q := fmt.Sprintf(`SELECT %s FROM kb_entries k%s
ORDER BY k.updated_at DESC, k.id DESC
LIMIT $%d OFFSET $%d`, kbEntryCols, where, len(args)+1, len(args)+2)
	rows, err := s.db.Query(q, pageArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []*KBEntry{}
	for rows.Next() {
		e, err := scanKBEntry(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, &e)
	}
	return out, total, rows.Err()
}

// Facets는 구조화 차원별 값의 개수를 반환한다(관리 페이지 필터용). 지정한 상태만 세며 빈 상태는
// 전체다. 결과는 개수 내림차순, 값 오름차순이며 차원당 최대 50개.
func (s *KBStore) Facets(status string) (map[string][]KBFacet, error) {
	out := map[string][]KBFacet{}
	for _, col := range []string{"products", "vuln_classes", "platforms", "cve_ids"} {
		args := []any{}
		where := "k." + col + " IS NOT NULL"
		if status != "" && ValidKBStatus(status) {
			args = append(args, status)
			where += fmt.Sprintf(" AND k.status=$%d", len(args))
		}
		q := fmt.Sprintf(`SELECT value, COUNT(*) FROM kb_entries k,
			LATERAL jsonb_array_elements_text(k.%s) AS value
			WHERE %s GROUP BY value ORDER BY COUNT(*) DESC, value ASC LIMIT 50`, col, where)
		rows, err := s.db.Query(q, args...)
		if err != nil {
			return nil, err
		}
		items := []KBFacet{}
		for rows.Next() {
			var f KBFacet
			if err := rows.Scan(&f.Value, &f.Count); err != nil {
				rows.Close()
				return nil, err
			}
			items = append(items, f)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
		out[col] = items
	}
	return out, nil
}

// KBFacet은 facet 값 하나와 그 항목 수다.
type KBFacet struct {
	Value string `json:"value"`
	Count int    `json:"count"`
}

// KBRetrievalStats는 최근 N일의 검색 품질 요약이다.
type KBRetrievalStats struct {
	Days          int     `json:"days"`
	Total         int     `json:"total"`
	ZeroResult    int     `json:"zero_result"`
	ZeroRate      float64 `json:"zero_result_rate"`
	P95LatencyMS  float64 `json:"p95_latency_ms"`
	Actors        int     `json:"actors"`
	AttributedPct float64 `json:"attributed_rate"`
}

// RetrievalStats는 최근 days일의 검색 로그를 집계한다.
//
// days는 반드시 텍스트 파라미터로 바인딩한다: pgx는 int를 int4로 추론하는데 SQL의
// `$1::text || ' days'`는 text를 기대하므로 7을 그대로 넘기면
// "cannot cast type integer to text"가 난다(운영에서 이 때문에 500이 났다). 여기서 먼저 문자열로
// 바꾸고 SQL에서도 ::text를 명시해 두 계층 모두 바인딩 타입을 보장한다.
func (s *KBStore) RetrievalStats(days int) (*KBRetrievalStats, error) {
	if days <= 0 {
		days = 7
	}
	if days > 90 {
		days = 90
	}
	st := &KBRetrievalStats{Days: days}
	err := s.db.QueryRow(`SELECT count(*),
		count(*) FILTER (WHERE returned=0),
		COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY latency_ms),0),
		count(DISTINCT actor),
		count(*) FILTER (WHERE actor <> '' AND actor <> 'unknown' AND task_id > 0)
		FROM kb_retrieval_logs
		WHERE created_at > now() - ($1::text || ' days')::interval`, strconv.Itoa(days)).
		Scan(&st.Total, &st.ZeroResult, &st.P95LatencyMS, &st.Actors, &st.AttributedPct)
	if err != nil {
		return nil, err
	}
	if st.Total > 0 {
		st.ZeroRate = float64(st.ZeroResult) / float64(st.Total)
		st.AttributedPct = st.AttributedPct / float64(st.Total)
	}
	return st, nil
}

// Patch는 지정한 필드를 원자적으로 갱신한다.
func (s *KBStore) Patch(id int64, p KBEntryPatch) (*KBEntry, error) {
	if p.Title == nil && p.Description == nil && p.Detail == nil && !p.SetCommands &&
		!p.SetTags && p.Layer == nil && p.Status == nil && p.Confidence == nil && p.Source == nil &&
		!p.SetProducts && !p.SetVulnClasses && !p.SetPlatforms && !p.SetCVEIDs && p.License == nil {
		return nil, fmt.Errorf("%w: no fields supplied", ErrKBEntryInvalid)
	}
	var nkey *string
	if p.Title != nil {
		title := strings.Join(strings.Fields(utf8Clean(*p.Title)), " ")
		if title == "" {
			return nil, fmt.Errorf("%w: title is required", ErrKBEntryInvalid)
		}
		if utf8.RuneCountInString(title) > MaxKBTitleRunes {
			return nil, fmt.Errorf("%w: title exceeds %d characters", ErrKBEntryInvalid, MaxKBTitleRunes)
		}
		key := kbNKey(title)
		p.Title = &title
		nkey = &key
	}
	if p.Layer != nil && !ValidKBLayer(*p.Layer) {
		return nil, fmt.Errorf("%w: unknown layer %q", ErrKBEntryInvalid, *p.Layer)
	}
	if p.Status != nil && !ValidKBStatus(*p.Status) {
		return nil, fmt.Errorf("%w: unknown status %q", ErrKBEntryInvalid, *p.Status)
	}
	if p.Confidence != nil && !ValidKBConfidence(*p.Confidence) {
		return nil, fmt.Errorf("%w: unknown confidence %q", ErrKBEntryInvalid, *p.Confidence)
	}
	var cmds []string
	var err error
	if p.SetCommands {
		if cmds, err = kbNormalizeCommands(p.Commands); err != nil {
			return nil, err
		}
	}
	var tags []string
	if p.SetTags {
		if tags, err = kbNormalizeTags(p.Tags); err != nil {
			return nil, err
		}
	}
	cmdJSON, _ := marshalKBStrings(cmds)
	tagJSON, _ := marshalKBStrings(tags)
	prodJSON, _ := marshalKBStrings(normalizeKBFacetList(p.Products))
	classJSON, _ := marshalKBStrings(normalizeKBFacetList(p.VulnClasses))
	platJSON, _ := marshalKBStrings(normalizeKBFacetList(p.Platforms))
	cveJSON, _ := marshalKBStrings(normalizeKBFacetList(p.CVEIDs))

	e, err := scanKBEntry(s.db.QueryRow(`UPDATE kb_entries
SET title      = CASE WHEN $2 THEN $3::text ELSE title END,
    nkey       = CASE WHEN $2 THEN $4::text ELSE nkey END,
    description= CASE WHEN $5 THEN $6::text ELSE description END,
    detail     = CASE WHEN $7 THEN $8::text ELSE detail END,
    commands   = CASE WHEN $9 THEN $10::jsonb ELSE commands END,
    tags       = CASE WHEN $11 THEN $12::jsonb ELSE tags END,
    layer      = CASE WHEN $13 THEN $14::text ELSE layer END,
    status     = CASE WHEN $15 THEN $16::text ELSE status END,
    confidence = CASE WHEN $17 THEN $18::text ELSE confidence END,
    source     = CASE WHEN $19 THEN $20::text ELSE source END,
    products   = CASE WHEN $21 THEN $22::jsonb ELSE products END,
    vuln_classes = CASE WHEN $23 THEN $24::jsonb ELSE vuln_classes END,
    platforms  = CASE WHEN $25 THEN $26::jsonb ELSE platforms END,
    cve_ids    = CASE WHEN $27 THEN $28::jsonb ELSE cve_ids END,
    license    = CASE WHEN $29 THEN $30::text ELSE license END
WHERE id=$1
RETURNING `+kbEntryCols,
		id,
		p.Title != nil, p.Title, nkey,
		p.Description != nil, p.Description,
		p.Detail != nil, p.Detail,
		p.SetCommands, cmdJSON,
		p.SetTags, tagJSON,
		p.Layer != nil, p.Layer,
		p.Status != nil, p.Status,
		p.Confidence != nil, p.Confidence,
		p.Source != nil, p.Source,
		p.SetProducts, prodJSON,
		p.SetVulnClasses, classJSON,
		p.SetPlatforms, platJSON,
		p.SetCVEIDs, cveJSON,
		p.License != nil, p.License,
	))
	if err == sql.ErrNoRows {
		return nil, ErrKBEntryNotFound
	}
	if kbUniqueViolation(err) {
		return nil, ErrKBEntryNameConflict
	}
	if err != nil {
		return nil, err
	}
	return s.refreshKBDerived(context.Background(), e.ID)
}

// SetStatus는 항목 상태를 전환한다(승인/폐기/초안으로 되돌리기).
func (s *KBStore) SetStatus(id int64, status string) (*KBEntry, error) {
	if !ValidKBStatus(status) {
		return nil, fmt.Errorf("%w: unknown status %q", ErrKBEntryInvalid, status)
	}
	return s.Patch(id, KBEntryPatch{Status: &status})
}

// MarkUsed는 채택 1회를 기록한다. 정렬과 품질 판단에 쓴다.
func (s *KBStore) MarkUsed(id int64) error {
	res, err := s.db.Exec(`UPDATE kb_entries SET uses = uses + 1, last_used_at = now() WHERE id=$1`, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrKBEntryNotFound
	}
	return nil
}

// Delete는 한 건을 지우고 존재 여부를 반환한다.
func (s *KBStore) Delete(id int64) (bool, error) {
	res, err := s.db.Exec(`DELETE FROM kb_entries WHERE id=$1`, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// CountByStatus는 상태별 항목 수를 반환한다(관리 페이지 통계).
func (s *KBStore) CountByStatus() (map[string]int, error) {
	rows, err := s.db.Query(`SELECT status, COUNT(*) FROM kb_entries GROUP BY status`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			return nil, err
		}
		out[st] = n
	}
	return out, rows.Err()
}

// kbTokenize는 검색어를 나눈다: 중국어/일본어는 bigram(단일 글자가 「边界/界面」을 섞는 것을 방지),
// 나머지는 연속한 글자/숫자를 단어로 본다. 형태소 분석 의존성은 넣지 않는다.
func kbTokenize(s string) []string {
	out := []string{}
	var cur strings.Builder
	var han []rune
	flushWord := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	// 중국어는 bigram으로 나눈다: 단일 글자는 「边界」와 「界面」을 섞어 1차 필터와 점수가 모두 왜곡된다.
	// 한 글자짜리 문자열(예 「路」)만 단일 글자로 대체한다. 일본어 가나도 같다.
	flushHan := func() {
		if len(han) == 1 {
			out = append(out, string(han[0]))
		}
		for i := 0; i+1 < len(han); i++ {
			out = append(out, string(han[i:i+2]))
		}
		han = han[:0]
	}
	for _, r := range strings.ToLower(s) {
		switch {
		case unicode.Is(unicode.Han, r), unicode.Is(unicode.Hiragana, r), unicode.Is(unicode.Katakana, r):
			flushWord()
			han = append(han, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			flushHan()
			cur.WriteRune(r)
		default:
			flushWord()
			flushHan()
		}
	}
	flushWord()
	flushHan()
	return out
}

// escapeLike는 ILIKE 와일드카드를 이스케이프해 사용자 입력이 글자 그대로 매칭되게 한다.
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
