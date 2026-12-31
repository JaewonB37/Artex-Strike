package pocrunner

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/JaewonB37/Artex-Strike/db"
)

// DBStore는 poc_validation_candidates / verified_pocs(db/schema.sql) 위의 Store 구현이다.
type DBStore struct{ DB *db.DB }

// NewDBStore wraps an opened database. 테이블은 schema.sql의 멱등 마이그레이션이 만든다.
func NewDBStore(d *db.DB) *DBStore { return &DBStore{DB: d} }

var _ Store = (*DBStore)(nil)

// InsertCandidate는 후보를 큐에 넣는다(멱등: (source,url,cve_id) 충돌 시 러너/위험도 갱신, 상태는 유지).
func (s *DBStore) InsertCandidate(ctx context.Context, c Candidate) error {
	risk := c.Risk
	if risk == "" {
		risk = RiskUnknown
	}
	_, err := s.DB.ExecContext(ctx, `
		INSERT INTO poc_validation_candidates
		  (cve_id, source, url, runner, payload, target_image, target_ready, risk)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
		ON CONFLICT (source, url, cve_id) DO UPDATE SET
		  runner=EXCLUDED.runner, payload=EXCLUDED.payload,
		  target_image=EXCLUDED.target_image, target_ready=EXCLUDED.target_ready,
		  risk=EXCLUDED.risk, updated_at=now()`,
		c.CVEID, c.Source, c.URL, string(c.Runner), c.Payload, c.TargetImage, c.TargetReady, string(risk))
	if err != nil {
		return fmt.Errorf("insert candidate %s: %w", c.CVEID, err)
	}
	return nil
}

// NextPending은 blocked가 아닌 다음 pending 후보 하나를 원자적으로 running으로 잠그고 반환한다.
// 여러 워커가 동시에 돌아도 같은 후보를 두 번 집지 않도록 FOR UPDATE SKIP LOCKED를 쓴다.
func (s *DBStore) NextPending(ctx context.Context) (Candidate, bool, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Candidate{}, false, err
	}
	defer func() { _ = tx.Rollback() }()

	var c Candidate
	var runner, risk string
	err = tx.QueryRowContext(ctx, `
		SELECT id, cve_id, source, url, runner, payload, body, target_image, target_ready, risk, attempts
		FROM poc_validation_candidates
		WHERE state='pending' AND risk <> 'blocked'
		ORDER BY created_at
		FOR UPDATE SKIP LOCKED
		LIMIT 1`).Scan(&c.ID, &c.CVEID, &c.Source, &c.URL, &runner, &c.Payload, &c.Body,
		&c.TargetImage, &c.TargetReady, &risk, &c.Attempts)
	if err == sql.ErrNoRows {
		return Candidate{}, false, nil
	}
	if err != nil {
		return Candidate{}, false, err
	}
	c.Runner = Runner(runner)
	c.Risk = Risk(risk)

	if _, err = tx.ExecContext(ctx, `
		UPDATE poc_validation_candidates
		SET state='running', attempts=attempts+1, updated_at=now()
		WHERE id=$1`, c.ID); err != nil {
		return Candidate{}, false, err
	}
	if err = tx.Commit(); err != nil {
		return Candidate{}, false, err
	}
	c.Attempts++
	return c, true, nil
}

// SaveVerified는 후보를 verified로 표시하고 verified_pocs에 승격 저장한다(한 트랜잭션).
func (s *DBStore) SaveVerified(ctx context.Context, c Candidate, v Verdict, r RunResult, envDigest string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err = tx.ExecContext(ctx, `
		UPDATE poc_validation_candidates SET state='verified', last_error='', updated_at=now()
		WHERE id=$1`, c.ID); err != nil {
		return err
	}
	evidence := v.Evidence
	if r.Stdout != "" {
		evidence = evidence + "\n--- stdout ---\n" + clip(r.Stdout, 2000)
	}
	// 승격 스냅샷: 다운로드한 본문이 있으면 그 원문을, 없으면 payload(URL/템플릿 경로)를 저장한다.
	snapshot := c.Payload
	if c.Body != "" {
		snapshot = c.Body
	}
	if _, err = tx.ExecContext(ctx, `
		INSERT INTO verified_pocs
		  (candidate_id, cve_id, source, url, runner, payload, target_image, oracle, confidence, evidence, env_digest)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
		ON CONFLICT (cve_id, source, url) DO UPDATE SET
		  payload=EXCLUDED.payload, oracle=EXCLUDED.oracle, confidence=EXCLUDED.confidence,
		  evidence=EXCLUDED.evidence, env_digest=EXCLUDED.env_digest, verified_at=now()`,
		c.ID, c.CVEID, c.Source, c.URL, string(c.Runner), snapshot, c.TargetImage,
		string(v.Oracle), string(v.Confidence), evidence, envDigest); err != nil {
		return fmt.Errorf("promote verified poc %s: %w", c.CVEID, err)
	}
	return tx.Commit()
}

// SaveCandidateBody는 다운로드한 PoC 원문을 후보에 저장한다(실행 아님, 저장만).
// script 러너는 본문을 payload로도 복사해 샌드박스가 바로 쓰게 한다(nuclei는 템플릿 경로 유지).
func (s *DBStore) SaveCandidateBody(ctx context.Context, id int64, b BodyResult) error {
	_, err := s.DB.ExecContext(ctx, `
		UPDATE poc_validation_candidates
		SET body=$2, body_sha256=$3, body_bytes=$4, content_type=$5, fetched_at=now(),
		    payload = CASE WHEN runner='script' AND $2 <> '' THEN $2 ELSE payload END,
		    updated_at=now()
		WHERE id=$1`, id, b.Body, b.SHA256, b.Bytes, b.ContentType)
	if err != nil {
		return fmt.Errorf("save candidate body %d: %w", id, err)
	}
	return nil
}

// MarkFailed는 후보를 failed로 표시하고 사유를 남긴다(무한 재시도 방지).
func (s *DBStore) MarkFailed(ctx context.Context, c Candidate, reason string) error {
	_, err := s.DB.ExecContext(ctx, `
		UPDATE poc_validation_candidates SET state='failed', last_error=$2, updated_at=now()
		WHERE id=$1`, c.ID, firstLine(reason, 500))
	return err
}

// MarkSkipped는 실행하지 않고 건너뛴 후보를 기록한다(blocked, 샌드박스 불가 등).
func (s *DBStore) MarkSkipped(ctx context.Context, c Candidate, reason string) error {
	_, err := s.DB.ExecContext(ctx, `
		UPDATE poc_validation_candidates SET state='skipped', last_error=$2, updated_at=now()
		WHERE id=$1`, c.ID, firstLine(reason, 500))
	return err
}
