package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/chu0119/pojun/notify"
)

var (
	ErrEvidenceConflict = errors.New("트래픽 증거가 변경되었습니다. 새로고침한 뒤 다시 시도하세요")
	ErrFindingNotFound  = errors.New("취약점이 없습니다")
	ErrEvidenceNotFound = errors.New("트래픽 증거가 없습니다")
)

// This lock covers the evidence filesystem as well as its SQL references. All
// processes sharing the database use it, including readers, exports and GC.
const findingEvidenceLockKey int64 = 7337741004

func (d *DB) WithEvidenceTx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, findingEvidenceLockKey); err != nil {
		return err
	}
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

type TrafficRef struct {
	TrafficID string `json:"traffic_id"`
	Role      string `json:"role"`
	Note      string `json:"note"`
}

func NormalizeTrafficRefs(refs []TrafficRef) ([]TrafficRef, error) {
	out := make([]TrafficRef, 0, len(refs))
	seen := map[string]bool{}
	for _, ref := range refs {
		ref.TrafficID = strings.TrimSpace(ref.TrafficID)
		if ref.TrafficID == "" {
			return nil, errors.New("traffic_id는 비어 있을 수 없습니다")
		}
		if ref.Role == "" {
			ref.Role = "supporting"
		}
		if !ValidTrafficRole(ref.Role) {
			return nil, fmt.Errorf("무효한 트래픽 용도 %q", ref.Role)
		}
		if !seen[ref.TrafficID] {
			out = append(out, ref)
			seen[ref.TrafficID] = true
		}
	}
	return out, nil
}

func ValidTrafficRole(role string) bool {
	return role == "baseline" || role == "proof" || role == "verification" || role == "supporting"
}

type TrafficEvidenceSnapshot struct {
	ID              string    `json:"id"`
	SourceTrafficID string    `json:"source_traffic_id"`
	CapturedAt      int64     `json:"captured_at"`
	URL             string    `json:"url"`
	Method          string    `json:"method"`
	Status          int       `json:"status"`
	ContentType     string    `json:"content_type"`
	ReqHead         string    `json:"req_head,omitempty"`
	RespHead        string    `json:"resp_head,omitempty"`
	ReqHash         string    `json:"req_hash"`
	RespHash        string    `json:"resp_hash"`
	ReqLen          int64     `json:"req_len"`
	RespLen         int64     `json:"resp_len"`
	CreatedAt       time.Time `json:"created_at"`
}

type FindingTrafficBinding struct {
	ID         int64                   `json:"id,string"`
	FindingID  int64                   `json:"finding_id,string"`
	SnapshotID string                  `json:"snapshot_id"`
	Role       string                  `json:"role"`
	Note       string                  `json:"note"`
	Position   int                     `json:"position"`
	CreatedAt  time.Time               `json:"created_at"`
	Snapshot   TrafficEvidenceSnapshot `json:"snapshot"`
}

type FindingTraffic struct {
	FindingID     int64                   `json:"finding_id,string"`
	Version       int64                   `json:"version"`
	ReportVersion int64                   `json:"report_version"`
	Bindings      []FindingTrafficBinding `json:"bindings"`
	// SkippedRefs는 이번 요청에서 해석할 수 없는 트래픽 참조다. 바인딩은 best-effort다: 유효한 것은
	// 그대로 달고, 무효한 것은 여기 기록하며, 기존 바인딩은 영향받지 않는다.
	SkippedRefs []TrafficRef `json:"skipped_traffic_refs,omitempty"`
}

type PreparedTrafficEvidence struct {
	Ref      TrafficRef
	Snapshot TrafficEvidenceSnapshot
}

// Normalize makes the snapshot's text columns safe for PostgreSQL. URL and the
// head blocks come straight off the wire, so a target answering with a non-UTF-8
// header (a GBK `Content-Disposition: filename=…`, a NUL byte) would otherwise
// abort the INSERT and roll back the whole finding — losing a confirmed finding
// over a malformed response header. Applied before hashing so the ID always
// matches the bytes that actually land in the table.
func (s TrafficEvidenceSnapshot) Normalize() TrafficEvidenceSnapshot {
	s.SourceTrafficID = utf8Clean(s.SourceTrafficID)
	s.URL = utf8Clean(s.URL)
	s.Method = utf8Clean(s.Method)
	s.ContentType = utf8Clean(s.ContentType)
	s.ReqHead = utf8Clean(s.ReqHead)
	s.RespHead = utf8Clean(s.RespHead)
	return s
}

func TrafficSnapshotID(snapshot TrafficEvidenceSnapshot) string {
	snapshot = snapshot.Normalize()
	snapshot.ID = ""
	snapshot.CreatedAt = time.Time{}
	raw, _ := json.Marshal(snapshot)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// LockTaskEvidenceTx serializes writes with archive queueing (which locks the
// same task row). Once queued, its snapshot must not acquire new evidence.
func LockTaskEvidenceTx(tx *sql.Tx, taskID int64) error {
	if taskID == 0 {
		return nil
	}
	var deleted sql.NullTime
	if err := tx.QueryRow(`SELECT deleted_at FROM tasks WHERE id=$1 FOR UPDATE`, taskID).Scan(&deleted); err != nil {
		return err
	}
	if deleted.Valid {
		return ErrTaskArchiveState
	}
	var state string
	err := tx.QueryRow(`SELECT state FROM task_archives WHERE task_id=$1`, taskID).Scan(&state)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil && state != ArchiveFailed {
		return ErrTaskArchiveState
	}
	return nil
}

func LockFindingEvidenceTx(tx *sql.Tx, findingID int64, version *int64) error {
	var taskID sql.NullInt64
	if err := tx.QueryRow(`SELECT task_id FROM findings WHERE id=$1`, findingID).Scan(&taskID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrFindingNotFound
		}
		return err
	}
	if err := LockTaskEvidenceTx(tx, taskID.Int64); err != nil {
		return err
	}
	var current int64
	if err := tx.QueryRow(`SELECT evidence_version FROM findings WHERE id=$1 FOR UPDATE`, findingID).Scan(&current); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrFindingNotFound
		}
		return err
	}
	if version != nil && *version != current {
		return ErrEvidenceConflict
	}
	return nil
}

func InsertEvidenceSnapshotTx(tx *sql.Tx, s TrafficEvidenceSnapshot) error {
	if s.ID != TrafficSnapshotID(s) {
		return errors.New("증거 스냅샷 메타데이터 해시가 일치하지 않습니다")
	}
	// The ID was computed over the normalized form; store those same bytes.
	id := s.ID
	s = s.Normalize()
	s.ID = id
	if s.CreatedAt.IsZero() {
		s.CreatedAt = time.Now().UTC()
	}
	_, err := tx.Exec(`INSERT INTO traffic_evidence_snapshots
(id,source_traffic_id,captured_at,url,method,status,content_type,req_head,resp_head,req_hash,resp_hash,req_len,resp_len,created_at)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14) ON CONFLICT(id) DO NOTHING`,
		s.ID, s.SourceTrafficID, s.CapturedAt, s.URL, s.Method, s.Status, s.ContentType, s.ReqHead, s.RespHead, s.ReqHash, s.RespHash, s.ReqLen, s.RespLen, s.CreatedAt)
	return err
}

func AddFindingTrafficTx(tx *sql.Tx, findingID int64, prepared []PreparedTrafficEvidence) error {
	var position int
	if err := tx.QueryRow(`SELECT COALESCE(MAX(position)+1,0) FROM finding_traffic_bindings WHERE finding_id=$1`, findingID).Scan(&position); err != nil {
		return err
	}
	changed := false
	for _, item := range prepared {
		if err := InsertEvidenceSnapshotTx(tx, item.Snapshot); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE traffic_evidence_snapshots SET unreferenced_at=NULL WHERE id=$1`, item.Snapshot.ID); err != nil {
			return err
		}
		// 명시적 proof 승격(내부판 v0.12.69에서 가져옴, 6차 A8): 병합/재바인딩에 proof가 있으면
		// 역할을 승격하고 비고를 교체한다 — 그러지 않으면 원본의 proof가 대상의 기존 자동 supporting과
		// 충돌해 DO NOTHING에 조용히 삼켜진다(증거 강등). proof가 아닌 충돌은 대상의 proof를 낮추지 않는다.
		res, err := tx.Exec(`INSERT INTO finding_traffic_bindings(finding_id,snapshot_id,role,note,position)
VALUES($1,$2,$3,$4,$5)
ON CONFLICT(finding_id,snapshot_id) DO UPDATE SET
    role='proof', note=EXCLUDED.note
WHERE EXCLUDED.role='proof'
  AND (finding_traffic_bindings.role <> 'proof' OR finding_traffic_bindings.note IS DISTINCT FROM EXCLUDED.note)`, findingID, item.Snapshot.ID, item.Ref.Role, item.Ref.Note, position)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n > 0 {
			changed = true
			position++
		}
	}
	if changed {
		return bumpEvidenceVersionTx(tx, findingID)
	}
	return nil
}

func bumpEvidenceVersionTx(tx *sql.Tx, findingID int64) error {
	_, err := tx.Exec(`UPDATE findings SET evidence_version=evidence_version+1 WHERE id=$1`, findingID)
	return err
}

func FindingTrafficTx(tx *sql.Tx, findingID int64) (*FindingTraffic, error) {
	out := &FindingTraffic{FindingID: findingID, Bindings: []FindingTrafficBinding{}}
	if err := tx.QueryRow(`SELECT evidence_version,report_evidence_version FROM findings WHERE id=$1`, findingID).Scan(&out.Version, &out.ReportVersion); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrFindingNotFound
		}
		return nil, err
	}
	rows, err := tx.Query(`SELECT b.id,b.finding_id,b.snapshot_id,b.role,b.note,b.position,b.created_at,to_jsonb(s)
FROM finding_traffic_bindings b JOIN traffic_evidence_snapshots s ON s.id=b.snapshot_id WHERE b.finding_id=$1 ORDER BY b.position,b.id`, findingID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var b FindingTrafficBinding
		var raw []byte
		if err := rows.Scan(&b.ID, &b.FindingID, &b.SnapshotID, &b.Role, &b.Note, &b.Position, &b.CreatedAt, &raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &b.Snapshot); err != nil {
			return nil, err
		}
		out.Bindings = append(out.Bindings, b)
	}
	return out, rows.Err()
}

func (d *DB) GetFindingTraffic(ctx context.Context, findingID int64) (out *FindingTraffic, err error) {
	err = d.WithEvidenceTx(ctx, func(tx *sql.Tx) error { var e error; out, e = FindingTrafficTx(tx, findingID); return e })
	return
}

func (d *DB) EditFindingTraffic(ctx context.Context, findingID, bindingID, version int64, role, note *string, remove bool, order []int64) error {
	if role != nil && !ValidTrafficRole(*role) {
		return errors.New("무효한 트래픽 용도")
	}
	return d.WithEvidenceTx(ctx, func(tx *sql.Tx) error {
		if err := LockFindingEvidenceTx(tx, findingID, &version); err != nil {
			return err
		}
		if order != nil {
			current, err := FindingTrafficTx(tx, findingID)
			if err != nil {
				return err
			}
			if len(order) != len(current.Bindings) {
				return ErrEvidenceConflict
			}
			ids := map[int64]bool{}
			for _, b := range current.Bindings {
				ids[b.ID] = true
			}
			for position, id := range order {
				if !ids[id] {
					return ErrEvidenceConflict
				}
				delete(ids, id)
				if _, err := tx.Exec(`UPDATE finding_traffic_bindings SET position=$1 WHERE finding_id=$2 AND id=$3`, position, findingID, id); err != nil {
					return err
				}
			}
		} else {
			var res sql.Result
			var err error
			if remove {
				res, err = tx.Exec(`DELETE FROM finding_traffic_bindings WHERE finding_id=$1 AND id=$2`, findingID, bindingID)
			} else {
				res, err = tx.Exec(`UPDATE finding_traffic_bindings SET role=COALESCE($3,role),note=COALESCE($4,note) WHERE finding_id=$1 AND id=$2`, findingID, bindingID, role, note)
			}
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if n == 0 {
				return ErrEvidenceNotFound
			}
		}
		return bumpEvidenceVersionTx(tx, findingID)
	})
}

type RecordFindingInput struct {
	TaskID, ExplorationID, IntentID                      int64
	VulnClass, Name, Severity, Summary, Evidence, Worker string
	AssetIDs                                             []int64
	// VerificationStrategy(v0.4.102): 이 취약점의 검증 전략(http_diff/dual_identity/
	// effect_proof/poc_replay/oracle/manual). finding 노드 payload에 저장해
	// audit_finding의 결정적 재검토에 쓴다. findings 테이블의 행 구조는 바꾸지 않는다.
	VerificationStrategy string
	// v0.9 다중 키 중복 제거: 같은 근본 원인의 다른 악용면/데이터 확장은 같은 RootCauseKey를 넘겨야 한다.
	// MergeIntoFindingID는 병합 대상을 명시한다(최우선). SurfaceNote는 이번 악용면을 설명하며
	// 갱신 기록에 남는다. Endpoint/HTTPMethod/Parameter는 선택이며 엔드포인트/파라미터 키 생성에 쓴다.
	RootCauseKey       string
	MergeIntoFindingID int64
	SurfaceNote        string
	Endpoint           string
	HTTPMethod         string
	Parameter          string
	// CrossTaskNotifyDedup(v0.6.18): 같은 지문의 취약점이 다른 작업에 이미 있으면 이번 작업의
	// 중복 기록에 대해서는 알림 이벤트를 넣지 않는다(고객 피드백: 작업 간 중복 취약점이 「계속 방송됨」).
	// 취약점 자체는 그대로 저장한다 — 작업별 발견 기록은 서로 독립이며, 다시 방해하지 않을 뿐이다.
	CrossTaskNotifyDedup bool
}

type RecordedFinding struct {
	FindingID int64           `json:"finding_id,string"`
	NodeID    int64           `json:"finding_node_id,string"`
	Traffic   *FindingTraffic `json:"traffic"`
	// Duplicate=true는 이번 보고가 같은 작업의 같은 지문 취약점에 일치해 증거를 원래 기록에
	// 병합했음(새로 만들지 않음)을 뜻한다. 호출 측은 이를 근거로 모델에게 반복 보고를 멈추라고 알려야 한다.
	Duplicate bool `json:"-"`
	// CrossTaskDupTasks(v0.6.18): 비어 있지 않으면 같은 지문의 취약점이 다른 작업에도 있다(이번 알림은
	// CrossTaskNotifyDedup에 따라 억제됨). 호출 측은 이를 근거로 응답에서 모델에게 「작업 간 중복」을 알린다.
	CrossTaskDupTasks []int64 `json:"-"`
	// SkippedRefs는 이번 제출에서 해석할 수 없는(트래픽 ID가 없거나 본문을 읽을 수 없는) 참조다.
	// 취약점 자체는 그대로 저장한다 — ID 하나를 잘못 짚었다고 확인된 취약점을 잃어서는 안 된다 — 다만
	// 호출 측은 이 ID들을 그대로 모델에 돌려주어 어떤 증거가 붙지 않았는지 알게 해야 한다.
	SkippedRefs []TrafficRef `json:"skipped_traffic_refs,omitempty"`
	// MergeCandidates는 약한 키가 일치한 「중복 가능」 기록이다(자동 병합하지 않음). 페이지에서 사람이 재검토한다.
	MergeCandidates []int64 `json:"merge_candidates,omitempty"`
}

// FindingFingerprint는 (vulnclass, name, sorted asset_ids)를 정규화한 보고 지문이다.
// 정규화: 소문자화, 공백 압축. 자산은 id순 정렬로 보고 순서 차이를 없앤다.
// normalizeFindingName은 취약점 이름의 괄호 주석 잡음과 문장부호·공백 차이를 제거해 지문의 일부로 쓴다.
// 운영 실측(작업 #11 납품 점검): 같은 취약점이 「（完整证据）/（更新证据）/ (SQLite)」 같은
// 접미사만 바꿔 지문을 우회했고, 보고 22건 중 14건이 같은 취약점의 껍데기만 바꾼 중복이었다 —
// 보고 페이지가 도배되어 고객이 보기에 매우 나빴다. 표시 이름은 그대로 두고 지문에만 정규화한 이름을 쓴다.
func normalizeFindingName(name string) string {
	s := findingBrackets.ReplaceAllString(name, " ")
	return strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(s))), " ")
}

var findingBrackets = regexp.MustCompile(`[（(【\[][^）)】\]]*[）)】\]]`)

// findingLocator는 이름/증거에서 「위치 키」(CVE, URL 경로, 포트)를 뽑아 지문에 쓴다.
// 자산 앵커가 없으면 옛 지문은 「부류|이름」으로 퇴화해 엔드포인트/파라미터가 다른 같은 부류의
// 취약점이 병합된다. 위치 키가 있으면 구분하면서도 「같은 취약점을 증거만 바꿔 다시 보고」는 병합한다.
var (
	findingCVERe = regexp.MustCompile(`(?i)\bCVE-\d{4}-\d{4,}\b`)
	// 제외 문자는 반각과 전각 문장부호를 모두 포함한다. 전에는 전각 왼쪽 괄호(U+FF08)를 빼지 않아
	// 「http://host（설명 문구」 전체가 URL에 삼켜져 해석에 실패하고 쓰레기 키가 생겼다.
	findingURLRe  = regexp.MustCompile(`(?i)https?://[^\s"'<>（）()【】\[\]，,。；;]+`)
	findingPathRe = regexp.MustCompile(`(/[a-zA-Z0-9_\-./]{3,})`)
	findingPortRe = regexp.MustCompile(`(?i)(?:端口|port|포트)\s*[:=]?\s*(\d{1,5})`)
)

func findingLocator(in RecordFindingInput) string {
	text := in.Name + " " + in.Summary + " " + in.Evidence
	if m := findingCVERe.FindString(text); m != "" {
		return strings.ToUpper(m)
	}
	if m := findingURLRe.FindString(text); m != "" {
		if u, err := url.Parse(m); err == nil && u.Host != "" {
			return strings.ToLower(u.Host + u.EscapedPath())
		}
		// 해석에 실패해도 원문 소문자로 되돌리지 않는다: 문장부호가 붙은 조각이 지문에 들어가
		// 같은 취약점이 문구 차이로 다른 지문이 된다. 경로/포트 특징을 계속 시도한다.
	}
	if m := findingPathRe.FindString(text); m != "" {
		return strings.ToLower(strings.TrimRight(m, "/."))
	}
	if m := findingPortRe.FindStringSubmatch(text); len(m) == 2 {
		return "port:" + m[1]
	}
	return ""
}

func FindingFingerprint(in RecordFindingInput) string {
	norm := func(s string) string { return strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(s))), " ") }
	ids := append([]int64{}, in.AssetIDs...)
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	parts := make([]string, len(ids))
	for i, v := range ids {
		parts[i] = strconv.FormatInt(v, 10)
	}
	loc := findingLocator(in)
	// 자산 앵커도 위치 키도 없으면: 지문이 「부류|이름」만 남아, 병합하면 다른 엔드포인트의 실제 발견이
	// 하나로 잘못 합쳐진다. 빈 문자열 = 중복 제거에 참여하지 않음(RecordFindingTx가 병합을 건너뛴다).
	if len(ids) == 0 && loc == "" {
		return ""
	}
	namePart := normalizeFindingName(in.Name)
	// 같은 CVE의 제목은 표현이 자주 바뀐다(“Apache RCE”/“Apache RCE 2차 확인”). CVE를 기준으로 하고
	// 이름은 지문에 넣지 않아, 같은 취약점이 중복 행이 되는 것을 막는다.
	if strings.HasPrefix(loc, "CVE-") {
		namePart = ""
	}
	raw := norm(in.VulnClass) + "|" + namePart + "|" + strings.Join(parts, ",") + "|" + loc
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:16]) // 128-bit면 충분하다. 긴 인덱스 키를 피한다
}

// ctx는 호출 측이 이번 트랜잭션에 쓰는 컨텍스트를 넘긴다(내부에서 context.Background를 쓰지 않는다):
// 트랜잭션 안에서 추가하는 알림 이벤트 기록도 호출 측의 취소와 타임아웃을 따라야 한다.
func RecordFindingTx(ctx context.Context, tx *sql.Tx, in RecordFindingInput, prepared []PreparedTrafficEvidence) (*RecordedFinding, error) {
	if err := LockTaskEvidenceTx(tx, in.TaskID); err != nil {
		return nil, err
	}
	if in.TaskID > 0 {
		var expID int64
		if err := tx.QueryRow(`SELECT exploration_id FROM tasks WHERE id=$1`, in.TaskID).Scan(&expID); err != nil {
			return nil, err
		}
		if expID != in.ExplorationID {
			return nil, errors.New("취약점이 속한 작업과 탐색 기록이 일치하지 않습니다")
		}
	}
	if in.IntentID > 0 {
		var ok bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM exploration_nodes WHERE id=$1 AND exploration_id=$2 AND kind='intent')`, in.IntentID, in.ExplorationID).Scan(&ok); err != nil {
			return nil, err
		}
		if !ok {
			return nil, errors.New("intent_id는 이 작업의 의도여야 합니다(연관 작업 의도는 읽기 전용)")
		}
	}
	// ── 같은 작업 내 지문 중복 제거: 같은 (vulnclass,name,assets)는 같은 취약점의 중복 보고로 보고,
	// 행을 하나 더 넣지 않고 증거를 기존 기록에 병합한다 — 「A를 보고하고 A를 또 보고」하는 것을
	// 모델의 자각에 기대지 않고 쓰기 계층에서 강제로 막는다.
	// v0.6.22: **자산 앵커를 더 이상 요구하지 않는다**. 운영 실측(납품 점검 작업 #11): worker는 취약점
	// 보고 때 대개 asset_ids를 넘기지 않아(자산 기록 0), 옛 로직은 중복 제거를 통째로 건너뛰었고 같은
	// 지문이 한 작업에 4~7행 들어갔다. 지문에는 이미 자산 집합이 들어가므로(빈 집합도 해시에 참여)
	// 같은 지문은 같은 (부류,이름,자산집합) 삼중항이다. 앵커가 없을 때의 「다른 포트의 같은 이름 취약점」
	// 모호성은 병합을 감수한다(증거는 늘기만 하고 잃지 않는다). 중복 도배가 고객에게 주는 피해가 훨씬 크다.
	// resolved/fixed/false_positive/ignored는 이미 종료 상태 또는 수동 결론이라 병합에 참여하지 않는다
	// (수정 후 재현 = 새로 여는 게 맞고, 오탐 후 재확인 = 판정 뒤집기다).
	// vulnclass 정규화(변형 표기→표준 분류): 쓰는 즉시 정규화해 집계 뷰와 지문 중복 제거가 모두
	// 표준값을 기준으로 한다 — SQLi와 SQL注入은 이제 같은 분류, 같은 지문이다.
	in.VulnClass = NormalizeVulnClass(in.VulnClass)
	fp := FindingFingerprint(in)
	keys := FindingDedupKeys(in, fp)
	// v0.9: 다중 키 병합. 이름이 빈 표본은 자동 병합에 참여하지 않는다: 이름도 자산도 비면 분류만 남아
	// 「같은 분류의 실제로 다른 두 발견」을 잘못 합친다(v0.6.22 전체 테스트 실측).
	if in.TaskID > 0 && strings.TrimSpace(in.Name) != "" {
		targetID, err := findFindingMergeTargetTx(tx, in, fp, keys)
		if err != nil {
			return nil, err
		}
		if targetID > 0 {
			out, err := mergeReportIntoTargetTx(ctx, tx, targetID, in, prepared, keys)
			if err != nil {
				return nil, err
			}
			return out, nil
		}
	}
	// 강한 키가 안 맞으면: 여전히 옛 지문으로 대비하고(과거 행에는 finding_keys가 없을 수 있다),
	// 약한 키 후보도 함께 호출 측에 돌려 「중복 가능」 알림에 쓰며 자동 병합하지 않는다.
	var mergeCandidates []int64
	payloadMap := map[string]any{"vulnclass": in.VulnClass, "name": in.Name, "severity": in.Severity, "summary": in.Summary, "evidence": map[string]any{"by": in.Worker, "poc": in.Evidence}}
	if s := strings.TrimSpace(in.VerificationStrategy); s != "" {
		payloadMap["verification_strategy"] = s
	}
	payload, _ := json.Marshal(payloadMap)
	out := &RecordedFinding{}
	if err := tx.QueryRow(`INSERT INTO exploration_nodes(exploration_id,kind,payload,priority,state,origin)
VALUES($1,'finding',$2,9,'confirmed',$3) RETURNING id`, in.ExplorationID, string(payload), in.Worker).Scan(&out.NodeID); err != nil {
		return nil, err
	}
	for _, asset := range in.AssetIDs {
		if _, err := tx.Exec(`INSERT INTO exploration_anchors(node_id,asset_id) VALUES($1,$2) ON CONFLICT DO NOTHING`, out.NodeID, asset); err != nil {
			return nil, err
		}
	}
	if in.IntentID > 0 {
		if _, err := tx.Exec(`INSERT INTO exploration_edges(exploration_id,src_id,rel,dst_id) VALUES($1,$2,$3,$4)`, in.ExplorationID, in.IntentID, RelYields, out.NodeID); err != nil {
			return nil, err
		}
	}
	assets := in.AssetIDs
	if assets == nil {
		assets = []int64{}
	}
	raw, _ := json.Marshal(assets)
	rootKey := normalizeRootCauseKey(in.RootCauseKey)
	if err := tx.QueryRow(`INSERT INTO findings(task_id,node_id,vulnclass,name,severity,summary,evidence,worker,asset_ids,fingerprint,root_cause_key)
VALUES(NULLIF($1,0),$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) RETURNING id`, in.TaskID, out.NodeID, in.VulnClass, in.Name, in.Severity, in.Summary, in.Evidence, in.Worker, string(raw), fp, rootKey).Scan(&out.FindingID); err != nil {
		return nil, err
	}
	if err := insertFindingKeysTx(tx, out.FindingID, keys); err != nil {
		return nil, err
	}
	if err := insertFindingUpdateTx(tx, out.FindingID, "initial", 0, in, in.Summary, in.Evidence, prepared); err != nil {
		return nil, err
	}
	mergeCandidates = weakFindingCandidatesTx(tx, out.FindingID, keys)
	out.MergeCandidates = mergeCandidates
	// **같은 트랜잭션** 안에서 알림 이벤트를 등록한다: 커밋되면 「취약점 저장」과 「알림 작업 존재」가
	// 원자적으로 일치해, 커밋은 됐는데 큐에 못 들어가 메시지가 영구히 사라지는 틈이 없다.
	// 여기의 실패는 savepoint에 격리되어 취약점 쓰기에 영향이 없으므로(함수 주석 참조) 반환값을 무시한다.
	// v0.6.18 작업 간 중복 제거: 같은 지문의 취약점이 삭제되지 않은 다른 작업에 이미 있으면 알림을
	// 다시 보내지 않는다(고객 피드백: 작업 간 중복 취약점이 「계속 방송됨」). 취약점 기록 자체는 남긴다.
	// 빈 지문(자산 앵커도 위치 키도 없음)은 중복 제거에 참여하지 않는다: 「지문으로 판정하지 않음」을
	// 뜻하며, 빈 문자열로 조회하면 다른 작업의 모든 빈 지문/과거 기록을 같은 취약점으로 보고 알림을 억제하며 중복이라 거짓 보고한다.
	if in.CrossTaskNotifyDedup && fp != "" {
		var dupTasks []int64
		dupRows, dupErr := tx.Query(`SELECT f.task_id FROM findings f
JOIN tasks t ON t.id=f.task_id AND t.deleted_at IS NULL
WHERE f.fingerprint=$1 AND f.task_id<>$2
  AND EXISTS (SELECT 1 FROM findings f2 WHERE f2.task_id=f.task_id AND f2.fingerprint=$1
              AND f2.status IN ('pending','in_progress','confirmed'))
GROUP BY f.task_id ORDER BY f.task_id`, fp, in.TaskID)
		if dupErr == nil {
			for dupRows.Next() {
				var tid int64
				if _ = dupRows.Scan(&tid); tid > 0 {
					dupTasks = append(dupTasks, tid)
				}
			}
			_ = dupRows.Close()
		}
		if len(dupTasks) > 0 {
			out.CrossTaskDupTasks = dupTasks
		}
	}
	if in.CrossTaskNotifyDedup && len(out.CrossTaskDupTasks) > 0 {
		// 알림 억제: 작업 간 중복은 더 방해하지 않는다(기록 자체는 남고 페이지에서 보인다).
	} else {
		RecordNotificationEventTx(ctx, tx, notify.EventFindingCreated, out.FindingID, notify.Snapshot{
			Kind:      notify.EventFindingCreated,
			FindingID: out.FindingID,
			TaskID:    in.TaskID,
			VulnClass: in.VulnClass,
			Name:      in.Name,
			Severity:  in.Severity,
			Summary:   in.Summary,
			AssetIDs:  assets,
		})
	}
	if err := AddFindingTrafficTx(tx, out.FindingID, prepared); err != nil {
		return nil, err
	}
	var err error
	out.Traffic, err = FindingTrafficTx(tx, out.FindingID)
	return out, err
}

// RecordFinding is the atomic legacy/no-recorder path used by tools and tests.
func (s *ExplorationStore) RecordFinding(ctx context.Context, in RecordFindingInput) (out *RecordedFinding, err error) {
	in.ExplorationID = s.expID
	err = s.db.WithEvidenceTx(ctx, func(tx *sql.Tx) error { var e error; out, e = RecordFindingTx(ctx, tx, in, nil); return e })
	return
}

func (d *DB) FindingIDByNodeID(nodeID int64) (id int64, err error) {
	err = d.QueryRow(`SELECT id FROM findings WHERE node_id=$1`, nodeID).Scan(&id)
	return
}

// PopulateFindingTrafficIDs only enriches already-visible nodes. It performs no
// discovery or ID guessing, and leaves the legacy node ID unchanged.
func (s *ExplorationStore) PopulateFindingTrafficIDs(nodes []*Node) error {
	byID := map[int64]*Node{}
	var args []any
	var placeholders []string
	for _, n := range nodes {
		if n == nil || n.Kind != KindFinding || byID[n.ID] != nil {
			continue
		}
		byID[n.ID] = n
		args = append(args, n.ID)
		placeholders = append(placeholders, fmt.Sprintf("$%d", len(args)))
	}
	if len(args) == 0 {
		return nil
	}
	rows, err := s.db.Query(`SELECT f.id,f.node_id,(SELECT count(*) FROM finding_traffic_bindings b WHERE b.finding_id=f.id) FROM findings f WHERE f.node_id IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var findingID, nodeID int64
		var count int
		if err := rows.Scan(&findingID, &nodeID, &count); err != nil {
			return err
		}
		n := byID[nodeID]
		n.FindingID, n.FindingNodeID, n.TrafficCount = findingID, nodeID, count
	}
	return rows.Err()
}

// ---------- 취약점 번호의 기준(내부판 v0.12.69에서 가져옴, 5차 A1) ----------
//
// findings.id(취약점 기록 기본키)와 findings.node_id(탐색 노드 ID)는 서로 독립된 두 시퀀스라,
// 같은 숫자가 A 기록의 기본키이면서 B 기록의 node_id일 수 있다. report_finding 첫 줄은
// 노드 ID를, JSON은 기록 ID를 반환한다 — 모델은 둘 중 어느 것이든 update_finding_report에 넘길 수 있다.
// 기준이 없으면 두 해석을 모두 시도하고, 서로 다른 두 기록에 동시에 맞으면 쓰기를 거부한다
// (ErrFindingIDAmbiguous, 오류 문구가 어느 파라미터를 쓸지 안내). 기준이 불분명할 때 한쪽에 조용히 쓰지 않는다.

type FindingRefKind string

const (
	// FindingRefAuto: 두 기준을 모두 시도한다. 하나만 맞거나 둘이 같은 기록이면 그대로 쓰고,
	// 서로 다른 두 기록에 동시에 맞으면 ErrFindingIDAmbiguous를 반환하며 어느 쪽에도 쓰지 않는다.
	FindingRefAuto FindingRefKind = ""
	// FindingRefNode: 탐색 노드 ID로만(report_finding 첫 줄 「finding recorded: <id>」).
	FindingRefNode FindingRefKind = "node"
	// FindingRefRecord: 취약점 기록 ID로만(findings.id, report_finding 반환 JSON의 finding_id).
	FindingRefRecord FindingRefKind = "record"
)

// FindingRef는 기준이 붙은 취약점 참조다.
type FindingRef struct {
	ID   int64
	Kind FindingRefKind
}

// ErrFindingIDAmbiguous: id가 어느 취약점 기록의 기본키이면서 다른 기록의 node_id인데
// 호출 측이 기준을 알려주지 않은 경우다. errors.As로 *FindingIDAmbiguityError를 얻을 수 있다.
var ErrFindingIDAmbiguous = errors.New("취약점 id가 모호합니다")

// FindingIDAmbiguityError는 맞은 두 기록을 담아, 오류 문구가 모델에게 어느 파라미터를 쓸지 알려줄 수 있게 한다.
type FindingIDAmbiguityError struct {
	ID                       int64
	RecordID, RecordTaskID   int64
	RecordName               string
	NodeRecordID, NodeTaskID int64
	NodeName                 string
}

func (e *FindingIDAmbiguityError) Error() string {
	return fmt.Sprintf("취약점 id %d이(가) 모호합니다: 이것은 취약점 기록 #%d(작업 #%d「%s」)의 기록 ID이면서, 동시에 다른 취약점(기록 #%d, 작업 #%d「%s」)의 탐색 노드 ID입니다",
		e.ID, e.RecordID, e.RecordTaskID, e.RecordName, e.NodeRecordID, e.NodeTaskID, e.NodeName)
}

func (e *FindingIDAmbiguityError) Unwrap() error { return ErrFindingIDAmbiguous }

type findingRefRow struct {
	id     int64
	taskID int64
	name   string
	found  bool
}

func lookupFindingRef(tx *sql.Tx, where string, id int64) (findingRefRow, error) {
	var r findingRefRow
	err := tx.QueryRow(`SELECT f.id, COALESCE(f.task_id,0), COALESCE(NULLIF(f.name,''), NULLIF(f.vulnclass,''), '미분류')
FROM findings f WHERE `+where+` LIMIT 1`, id).Scan(&r.id, &r.taskID, &r.name)
	if errors.Is(err, sql.ErrNoRows) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	r.found = true
	return r, nil
}

// resolveFindingRefTx는 기준에 따라 ref를 findings.id로 해석한다(0 = 대응 기록 없음).
func resolveFindingRefTx(tx *sql.Tx, ref FindingRef) (int64, error) {
	if ref.ID <= 0 {
		return 0, nil
	}
	switch ref.Kind {
	case FindingRefRecord:
		r, err := lookupFindingRef(tx, `f.id=$1`, ref.ID)
		if err != nil || !r.found {
			return 0, err
		}
		return r.id, nil
	case FindingRefNode:
		r, err := lookupFindingRef(tx, `f.node_id=$1`, ref.ID)
		if err != nil || !r.found {
			return 0, err
		}
		return r.id, nil
	}
	byRecord, err := lookupFindingRef(tx, `f.id=$1`, ref.ID)
	if err != nil {
		return 0, err
	}
	byNode, err := lookupFindingRef(tx, `f.node_id=$1`, ref.ID)
	if err != nil {
		return 0, err
	}
	switch {
	case byRecord.found && byNode.found && byRecord.id == byNode.id:
		return byRecord.id, nil
	case byRecord.found && byNode.found:
		return 0, &FindingIDAmbiguityError{
			ID:           ref.ID,
			RecordID:     byRecord.id,
			RecordTaskID: byRecord.taskID,
			RecordName:   byRecord.name,
			NodeRecordID: byNode.id,
			NodeTaskID:   byNode.taskID,
			NodeName:     byNode.name,
		}
	case byRecord.found:
		return byRecord.id, nil
	case byNode.found:
		return byNode.id, nil
	}
	return 0, nil
}

// SetFindingReportVersion은 취약점 보고서를 쓴다. ref.Kind는 id의 기준이다(FindingRefKind 참조).
// FindingRefAuto가 서로 다른 두 기록에 맞으면 ErrFindingIDAmbiguous를 반환하고 둘 다 쓰지 않는다.
func (d *DB) SetFindingReportVersion(ctx context.Context, ref FindingRef, report string, version *int64) (n int64, err error) {
	err = d.WithEvidenceTx(ctx, func(tx *sql.Tx) error {
		id, err := resolveFindingRefTx(tx, ref)
		if err != nil {
			return err
		}
		if id <= 0 {
			return nil
		}
		if err := LockFindingEvidenceTx(tx, id, version); err != nil {
			return err
		}
		res, err := tx.Exec(`UPDATE findings SET report=$2,report_evidence_version=COALESCE($3::bigint,CASE WHEN evidence_version=0 THEN 0 ELSE -1 END) WHERE id=$1`, id, report, version)
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	return
}

// SetFindingReportVersionByNodeID는 이름 그대로 탐색 노드 ID로 해석한다(FindingRefNode).
// 모든 호출 측이 node_id를 넘기므로(report_finding 첫 줄의 「finding recorded: <id>」),
// Auto로 두 기준을 함께 시도하면 그 node_id가 우연히 다른 취약점의 기록 ID와 겹칠 때
// ErrFindingIDAmbiguous로 잘못 거부된다(공유 DB에서 ID 정렬에 따라 간헐 발생). 기록 ID로
// 쓰려는 새 호출 측은 FindingRefRecord 기준으로 SetFindingReportVersion을 직접 쓴다.
func (d *DB) SetFindingReportVersionByNodeID(ctx context.Context, nodeID int64, report string, version *int64) (n int64, err error) {
	return d.SetFindingReportVersion(ctx, FindingRef{ID: nodeID, Kind: FindingRefNode}, report, version)
}
