package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ErrArtifactQuotaExceeded는 작업 첨부의 개수/바이트 할당량이 찼음을 뜻한다.
// 서비스 계층이 “할당량 거부”와 다른 등록 오류를 구분한다(scan은 이를 만나면 즉시 멈춰야 한다).
var ErrArtifactQuotaExceeded = errors.New("artifact quota exceeded")

// TaskArtifact는 작업 수준 증거 첨부(v0.5.0)다: worker가 얻은 데이터 표본, 스크린샷, 로그 등을
// 작업 디렉터리에 저장하고 등록해 보고서와 함께 증거 패키지로 내보낸다. 기본은 "증명용 표본"
// (민감 데이터 앞 N건)만 저장하며, 전체 데이터는 작업 작업 디렉터리에 두고 보고서와 배포하지 않는다(규정 준수).
type TaskArtifact struct {
	ID     int64  `json:"id"`
	TaskID string `json:"task_id"`
	// FindingID는 선택: 이 그림/표본이 어느 취약점을 증명하는지(worker가 취약점 보고 후 등록 때 붙인다).
	// 0 = 작업 수준 자료(대상 첫 화면 스크린샷 등)이며 개별 취약점 상세 페이지에 들어가지 않는다.
	FindingID int64  `json:"finding_id,omitempty"`
	Name      string `json:"name"` // 표시 이름(확장자 포함)
	Kind      string `json:"kind"` // image|data|log|html|other
	Mime      string `json:"mime,omitempty"`
	SizeBytes int64  `json:"size_bytes"`
	SHA256    string `json:"sha256,omitempty"`
	SourceURL string `json:"source_url,omitempty"`
	Note      string `json:"note,omitempty"` // 보고서 그림 설명/첨부 설명
	// 문서 미리보기(v0.4.21): Office/PDF를 표본 렌더해 이미지로 만들고 sidecar로 저장하며 첨부 한도에 넣지 않는다.
	// state: ""(문서 아님/미처리) | pending | ready | failed | skipped
	PreviewState string    `json:"preview_state,omitempty"`
	PreviewPages int       `json:"preview_pages,omitempty"`
	PreviewError string    `json:"preview_error,omitempty"`
	Storage      string    `json:"-"` // data 디렉터리 아래 상대 경로(외부에 노출하지 않음)
	CreatedAt    time.Time `json:"created_at"`
}

// EnsureTaskArtifactsTable은 테이블을 멱등하게 만든다(서비스 시작 때 호출).
func (d *DB) EnsureTaskArtifactsTable() error {
	_, err := d.Exec(`
CREATE TABLE IF NOT EXISTS task_artifacts (
    id          BIGSERIAL PRIMARY KEY,
    task_id     TEXT NOT NULL,
    name        TEXT NOT NULL,
    kind        TEXT NOT NULL DEFAULT 'other',
    mime        TEXT,
    size_bytes  BIGINT NOT NULL DEFAULT 0,
    sha256      TEXT,
    source_url  TEXT,
    note        TEXT,
    storage_path TEXT NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_task_artifacts_task ON task_artifacts(task_id);
ALTER TABLE task_artifacts ADD COLUMN IF NOT EXISTS finding_id BIGINT;
CREATE INDEX IF NOT EXISTS idx_task_artifacts_finding ON task_artifacts(finding_id);
ALTER TABLE task_artifacts ADD COLUMN IF NOT EXISTS preview_state TEXT;
ALTER TABLE task_artifacts ADD COLUMN IF NOT EXISTS preview_pages INT NOT NULL DEFAULT 0;
ALTER TABLE task_artifacts ADD COLUMN IF NOT EXISTS preview_error TEXT;
ALTER TABLE task_artifacts ADD COLUMN IF NOT EXISTS previewed_at TIMESTAMPTZ;
`)
	return err
}

// InsertTaskArtifact는 첨부 하나를 등록한다(파일은 host가 이미 저장).
func (d *DB) InsertTaskArtifact(ctx context.Context, a *TaskArtifact) error {
	return d.QueryRowContext(ctx, `
INSERT INTO task_artifacts(task_id,finding_id,name,kind,mime,size_bytes,sha256,source_url,note,storage_path,preview_state)
VALUES ($1,NULLIF($2,0),$3,$4,NULLIF($5,''),$6,NULLIF($7,''),NULLIF($8,''),NULLIF($9,''),$10,NULLIF($11,''))
RETURNING id, created_at`,
		a.TaskID, a.FindingID, a.Name, a.Kind, a.Mime, a.SizeBytes, a.SHA256, a.SourceURL, a.Note, a.Storage, a.PreviewState).
		Scan(&a.ID, &a.CreatedAt)
}

// FindTaskArtifactBySHA는 작업 안의 같은 내용 첨부를 찾는다(sha256 + size 두 조건으로
// 해시 충돌/이름만 같은 다른 내용의 오판을 피한다). 없으면 (nil,nil).
func (d *DB) FindTaskArtifactBySHA(ctx context.Context, taskID, sha string, size int64) (*TaskArtifact, error) {
	if strings.TrimSpace(sha) == "" {
		return nil, nil
	}
	var a TaskArtifact
	err := d.QueryRowContext(ctx, `
SELECT id,task_id,COALESCE(finding_id,0),name,kind,COALESCE(mime,''),size_bytes,COALESCE(sha256,''),
       COALESCE(source_url,''),COALESCE(note,''),COALESCE(preview_state,''),COALESCE(preview_pages,0),COALESCE(preview_error,''),storage_path,created_at
FROM task_artifacts
WHERE task_id=$1 AND sha256=$2 AND size_bytes=$3
ORDER BY id LIMIT 1`, taskID, sha, size).
		Scan(&a.ID, &a.TaskID, &a.FindingID, &a.Name, &a.Kind, &a.Mime, &a.SizeBytes,
			&a.SHA256, &a.SourceURL, &a.Note, &a.PreviewState, &a.PreviewPages, &a.PreviewError, &a.Storage, &a.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// InsertTaskArtifactWithinQuota는 작업 수준 advisory lock 안에서 「중복 제거 → 할당량 검사 → 삽입」을
// 한다. 이전 구현은 COUNT 후 INSERT라 여러 worker가 동시에 save_evidence하면 함께 검사를 통과해
// 상한을 넘을 수 있었다. count+insert를 한 트랜잭션에 넣고 작업 키로 직렬화한다.
//
// existing=true면 같은 내용 첨부가 이미 있다. 호출 측은 방금 쓴 사본을 지우고 기존 기록을 재사용한다(멱등).
func (d *DB) InsertTaskArtifactWithinQuota(ctx context.Context, a *TaskArtifact, maxCount int, maxBytes int64) (*TaskArtifact, bool, error) {
	if a == nil {
		return nil, false, errors.New("artifact is nil")
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = tx.Rollback() }()

	// 작업 수준 트랜잭션 잠금: 다른 작업끼리는 막지 않고 같은 작업의 count + insert를 직렬화한다.
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, a.TaskID); err != nil {
		return nil, false, err
	}

	if strings.TrimSpace(a.SHA256) != "" {
		var existing TaskArtifact
		err := tx.QueryRowContext(ctx, `
SELECT id,task_id,COALESCE(finding_id,0),name,kind,COALESCE(mime,''),size_bytes,COALESCE(sha256,''),
       COALESCE(source_url,''),COALESCE(note,''),COALESCE(preview_state,''),COALESCE(preview_pages,0),COALESCE(preview_error,''),storage_path,created_at
FROM task_artifacts
WHERE task_id=$1 AND sha256=$2 AND size_bytes=$3
ORDER BY id LIMIT 1`, a.TaskID, a.SHA256, a.SizeBytes).
			Scan(&existing.ID, &existing.TaskID, &existing.FindingID, &existing.Name, &existing.Kind, &existing.Mime, &existing.SizeBytes,
				&existing.SHA256, &existing.SourceURL, &existing.Note, &existing.PreviewState, &existing.PreviewPages, &existing.PreviewError, &existing.Storage, &existing.CreatedAt)
		if err == nil {
			return &existing, true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, false, err
		}
	}

	var count int
	var bytes int64
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(size_bytes),0) FROM task_artifacts WHERE task_id=$1`, a.TaskID).
		Scan(&count, &bytes); err != nil {
		// Fail-closed: 할당량 검사 데이터를 못 읽으면 “초과 아님”으로 보고 계속 써서는 안 된다.
		return nil, false, fmt.Errorf("첨부 할당량 읽기 실패: %w", err)
	}
	if maxCount > 0 && count >= maxCount {
		return nil, false, fmt.Errorf("%w: 이 작업의 첨부가 상한에 도달함(%d/%d개). 운영자가 필요 없는 첨부를 삭제하거나 시스템 설정에서 artifact_max_count를 높이세요; list_artifacts로 현재 할당량을 볼 수 있음",
			ErrArtifactQuotaExceeded, count, maxCount)
	}
	if maxBytes > 0 && bytes+a.SizeBytes > maxBytes {
		return nil, false, fmt.Errorf("%w: 이 작업의 첨부 총량이 상한을 초과함(%d/%d MB). 운영자가 오래된 첨부를 삭제하거나 시스템 설정에서 artifact_max_bytes를 높이세요",
			ErrArtifactQuotaExceeded, (bytes+a.SizeBytes)/(1<<20), maxBytes/(1<<20))
	}

	if err := tx.QueryRowContext(ctx, `
INSERT INTO task_artifacts(task_id,finding_id,name,kind,mime,size_bytes,sha256,source_url,note,storage_path,preview_state)
VALUES ($1,NULLIF($2,0),$3,$4,NULLIF($5,''),$6,NULLIF($7,''),NULLIF($8,''),NULLIF($9,''),$10,NULLIF($11,''))
RETURNING id, created_at`,
		a.TaskID, a.FindingID, a.Name, a.Kind, a.Mime, a.SizeBytes, a.SHA256, a.SourceURL, a.Note, a.Storage, a.PreviewState).
		Scan(&a.ID, &a.CreatedAt); err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	return a, false, nil
}

// ListTaskArtifacts는 작업 첨부를 시간순으로 나열한다.
func (d *DB) ListTaskArtifacts(taskID string) ([]TaskArtifact, error) {
	rows, err := d.Query(`
SELECT id,task_id,COALESCE(finding_id,0),name,kind,COALESCE(mime,''),size_bytes,COALESCE(sha256,''),
       COALESCE(source_url,''),COALESCE(note,''),COALESCE(preview_state,''),COALESCE(preview_pages,0),COALESCE(preview_error,''),storage_path,created_at
FROM task_artifacts WHERE task_id=$1 ORDER BY id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TaskArtifact
	for rows.Next() {
		var a TaskArtifact
		if err := rows.Scan(&a.ID, &a.TaskID, &a.FindingID, &a.Name, &a.Kind, &a.Mime, &a.SizeBytes,
			&a.SHA256, &a.SourceURL, &a.Note, &a.PreviewState, &a.PreviewPages, &a.PreviewError, &a.Storage, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// GetTaskArtifact는 첨부 하나의 메타데이터를 가져온다(내보내기/보고서 이미지 삽입용).
func (d *DB) GetTaskArtifact(id int64) (*TaskArtifact, error) {
	var a TaskArtifact
	err := d.QueryRow(`
SELECT id,task_id,COALESCE(finding_id,0),name,kind,COALESCE(mime,''),size_bytes,COALESCE(sha256,''),
       COALESCE(source_url,''),COALESCE(note,''),COALESCE(preview_state,''),COALESCE(preview_pages,0),COALESCE(preview_error,''),storage_path,created_at
FROM task_artifacts WHERE id=$1`, id).
		Scan(&a.ID, &a.TaskID, &a.FindingID, &a.Name, &a.Kind, &a.Mime, &a.SizeBytes,
			&a.SHA256, &a.SourceURL, &a.Note, &a.PreviewState, &a.PreviewPages, &a.PreviewError, &a.Storage, &a.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// 증거 첨부 기본 한도(v0.4.90부터 #45/#50: 시스템 설정의 settings 키로 덮어쓸 수 있으며,
// server와 pojun-maint가 같은 출처를 써서 두 상수가 어긋나지 않게 한다).
const (
	ArtifactMaxFileBytesDefault = int64(20 << 20)  // 파일당 20MB
	ArtifactMaxTaskCountDefault = 300              // 작업당 개수
	ArtifactMaxTaskBytesDefault = int64(500 << 20) // 작업당 총 바이트

	SettingArtifactMaxCount = "artifact_max_count"
	SettingArtifactMaxBytes = "artifact_max_bytes"
)

// ArtifactQuota는 적용 중인 작업 수준 첨부 한도를 읽는다: settings에 유효한 양수가 있으면 기본값을 덮는다.
func (d *DB) ArtifactQuota() (maxCount int, maxBytes int64) {
	maxCount, maxBytes = ArtifactMaxTaskCountDefault, ArtifactMaxTaskBytesDefault
	if d == nil {
		return
	}
	if v, ok, _ := d.GetSetting(SettingArtifactMaxCount); ok {
		if num, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && num > 0 {
			maxCount = num
		}
	}
	if v, ok, _ := d.GetSetting(SettingArtifactMaxBytes); ok {
		if num, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil && num > 0 {
			maxBytes = num
		}
	}
	return
}

// DeleteTaskArtifact는 첨부 기록 하나를 지우고 저장 경로와 크기를 반환한다(파일 삭제는 호출 측, #50).
// 작업 간 id 오삭제를 막기 위해 task_id를 반드시 한정한다.
func (d *DB) DeleteTaskArtifact(taskID string, id int64) (storagePath string, sizeBytes int64, err error) {
	err = d.QueryRow(`DELETE FROM task_artifacts WHERE id=$1 AND task_id=$2 RETURNING storage_path, size_bytes`,
		id, taskID).Scan(&storagePath, &sizeBytes)
	return
}

// CountTaskArtifacts는 작업 첨부 개수와 총 바이트를 반환한다(한도 검사용).
func (d *DB) CountTaskArtifacts(taskID string) (count int, bytes int64, err error) {
	err = d.QueryRow(`SELECT COUNT(*), COALESCE(SUM(size_bytes),0) FROM task_artifacts WHERE task_id=$1`, taskID).
		Scan(&count, &bytes)
	return
}

// UpdateTaskArtifactFinding은 첨부의 귀속을 바꾼다(v0.4.20): findingID=0은 작업 수준.
// 갱신된 전체 메타데이터를 반환해 PATCH API와 중복 제거 재바인딩이 재사용한다.
func (d *DB) UpdateTaskArtifactFinding(id int64, findingID int64) (*TaskArtifact, error) {
	var a TaskArtifact
	err := d.QueryRow(`
UPDATE task_artifacts SET finding_id=NULLIF($2,0) WHERE id=$1
RETURNING id,task_id,COALESCE(finding_id,0),name,kind,COALESCE(mime,''),size_bytes,COALESCE(sha256,''),
          COALESCE(source_url,''),COALESCE(note,''),COALESCE(preview_state,''),COALESCE(preview_pages,0),COALESCE(preview_error,''),storage_path,created_at`, id, findingID).
		Scan(&a.ID, &a.TaskID, &a.FindingID, &a.Name, &a.Kind, &a.Mime, &a.SizeBytes,
			&a.SHA256, &a.SourceURL, &a.Note, &a.PreviewState, &a.PreviewPages, &a.PreviewError, &a.Storage, &a.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// UpdateTaskArtifactBinding은 귀속을 채우고 빈 필드를 보충한다(v0.4.20 중복 제거 경로):
// 옛 값이 빌 때만 note/source_url을 써서 최초 등록 설명을 덮지 않는다.
func (d *DB) UpdateTaskArtifactBinding(id int64, findingID int64, note, sourceURL string) (*TaskArtifact, error) {
	var a TaskArtifact
	err := d.QueryRow(`
UPDATE task_artifacts SET finding_id=NULLIF($2,0),
       note=COALESCE(NULLIF(note,''),NULLIF($3,'')),
       source_url=COALESCE(NULLIF(source_url,''),NULLIF($4,''))
WHERE id=$1
RETURNING id,task_id,COALESCE(finding_id,0),name,kind,COALESCE(mime,''),size_bytes,COALESCE(sha256,''),
          COALESCE(source_url,''),COALESCE(note,''),COALESCE(preview_state,''),COALESCE(preview_pages,0),COALESCE(preview_error,''),storage_path,created_at`, id, findingID, note, sourceURL).
		Scan(&a.ID, &a.TaskID, &a.FindingID, &a.Name, &a.Kind, &a.Mime, &a.SizeBytes,
			&a.SHA256, &a.SourceURL, &a.Note, &a.PreviewState, &a.PreviewPages, &a.PreviewError, &a.Storage, &a.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// ListPendingPreviewArtifacts는 pending인 모든 문서 미리보기를 반환한다(서비스 시작 시 복구 큐용).
func (d *DB) ListPendingPreviewArtifacts() ([]TaskArtifact, error) {
	rows, err := d.Query(`
SELECT id,task_id,COALESCE(finding_id,0),name,kind,COALESCE(mime,''),size_bytes,COALESCE(sha256,''),
       COALESCE(source_url,''),COALESCE(note,''),COALESCE(preview_state,''),COALESCE(preview_pages,0),COALESCE(preview_error,''),storage_path,created_at
FROM task_artifacts WHERE preview_state='pending' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TaskArtifact
	for rows.Next() {
		var a TaskArtifact
		if err := rows.Scan(&a.ID, &a.TaskID, &a.FindingID, &a.Name, &a.Kind, &a.Mime, &a.SizeBytes,
			&a.SHA256, &a.SourceURL, &a.Note, &a.PreviewState, &a.PreviewPages, &a.PreviewError, &a.Storage, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// SetTaskArtifactPreview는 문서 미리보기 상태를 갱신한다(v0.4.21).
func (d *DB) SetTaskArtifactPreview(id int64, state string, pages int, errMsg string) error {
	_, err := d.Exec(`
UPDATE task_artifacts
SET preview_state=$2, preview_pages=$3, preview_error=NULLIF($4,''), previewed_at=now()
WHERE id=$1`, id, state, pages, errMsg)
	return err
}

// ListArtifactTaskIDs는 증거 첨부가 있는 작업 ID를 반환한다(오프라인 미리보기 보충용).
func (d *DB) ListArtifactTaskIDs() ([]string, error) {
	rows, err := d.Query(`SELECT DISTINCT task_id FROM task_artifacts ORDER BY task_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// RetroBindIntentEvidence는 지정한 의도 실행 디렉터리의 귀속되지 않은 증거를 모두 취약점에 한 번에 바인딩한다.
// 실행 시점: report_finding 저장 후 — worker는 의도 실행 중 증거를 먼저 저장하고 취약점을 나중에
// 보고하므로, 이때 그 의도에서 저장됐고 finding_id가 빈 증거는 모두 이 취약점에 속한다.
// 실제로 바인딩한 수를 반환한다. 호출 측(report_finding)은 추가 확인이 필요 없다 — 같은 의도 디렉터리는
// 자연스러운 provenance 경계라 다른 의도의 증거를 잘못 묶지 않는다.
func (d *DB) RetroBindIntentEvidence(taskID string, intentID int64, findingID int64) (int, error) {
	pattern := "%/i" + strconv.FormatInt(intentID, 10) + "/%"
	res, err := d.Exec(`
UPDATE task_artifacts
SET finding_id=$3
WHERE task_id=$1 AND finding_id IS NULL AND storage_path LIKE $2`,
		taskID, pattern, findingID)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}
