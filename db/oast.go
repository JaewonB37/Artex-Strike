package db

import (
	"database/sql"
	"errors"
	"time"
)

// OAST(Out-of-band Application Security Testing) 대역 외 콜백 탐지의 영속화.
//
// failsafe-artex/oast에서 이식(HTTP-only 단계): token을 작업별로 발급해 payload에 주입하고,
// 알려진 token을 지닌 콜백은 모두 oast_interactions에 추가한다. token과 interaction은 실행 중
// 갱신/삭제하지 않으며 증거 사슬은 append-only이고 보존은 운영자가 책임진다.
//
// 테이블 구조는 db/schema.sql의 OAST 절과 일치시킨다(두 곳을 함께 관리). EnsureOASTTables는
// 수신기 시작 때 같은 DDL을 실행해 기능이 자기 완결적이고 멱등이며 schema 적용에 의존하지 않는다.

const oastSchema = `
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
`

// OASTToken은 발급한 콜백 token 하나다.
type OASTToken struct {
	Token     string    `json:"token"`
	TaskID    int64     `json:"task_id"`
	Label     string    `json:"label"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// OASTInteraction은 수신기가 받은 대역 외 콜백 하나다. Body는 텍스트로 저장하며 잘린 미리보기일 수
// 있다(쓰기 전 port_oast 계층에서 상한까지 자른다). FindingID는 적중 후 자동 생성한 발견 초안 id
// (0 = 연동 없음).
type OASTInteraction struct {
	ID        int64     `json:"id"`
	Token     string    `json:"token"`
	TaskID    int64     `json:"task_id"`
	Proto     string    `json:"proto"`
	Method    string    `json:"method"`
	Host      string    `json:"host"`
	Path      string    `json:"path"`
	Peer      string    `json:"peer"`
	UserAgent string    `json:"user_agent"`
	Body      string    `json:"body"`
	Received  time.Time `json:"received_at"`
	FindingID int64     `json:"finding_id,omitempty"`
}

// EnsureOASTTables는 OAST 테이블을 만든다(없을 때). OAST는 기본 꺼짐이며, 운영자가 수신기를 켤 때
// port_oast.Open이 이 메서드를 호출한다.
func (d *DB) EnsureOASTTables() error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	if err := coordinateWithSchemaMigration(tx); err != nil {
		return err
	}
	if _, err := tx.Exec(oastSchema); err != nil {
		return err
	}
	return tx.Commit()
}

// InsertOASTToken은 갓 발급한 token을 기록한다. token은 무작위이며 기본키라, 충돌하면 남의 token을
// 덮지 않고 삽입이 실패한다(호출 측이 재시도로 대비).
func (d *DB) InsertOASTToken(token string, taskID int64, label string, expiresAt time.Time) error {
	_, err := d.Exec(`
INSERT INTO oast_tokens(token, task_id, label, expires_at)
VALUES($1,$2,$3,$4)`, token, taskID, label, expiresAt)
	return err
}

// LookupOASTToken은 token 행을 반환한다. 모르는 token이면 ok=false. 만료 판단은 호출 측이 한다
// (만료 token 행은 감사 궤적으로 남긴다).
func (d *DB) LookupOASTToken(token string) (OASTToken, bool, error) {
	var t OASTToken
	err := d.QueryRow(`
SELECT token, task_id, label, created_at, expires_at
FROM oast_tokens WHERE token=$1`, token).
		Scan(&t.Token, &t.TaskID, &t.Label, &t.CreatedAt, &t.ExpiresAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return OASTToken{}, false, nil
		}
		return OASTToken{}, false, err
	}
	return t, true, nil
}

// InsertOASTInteraction은 콜백 하나를 추가하고 id를 반환한다. received_at은 열 기본값 now()다.
func (d *DB) InsertOASTInteraction(in OASTInteraction) (int64, error) {
	var id int64
	err := d.QueryRow(`
INSERT INTO oast_interactions(token, task_id, proto, method, host, path, peer, user_agent, body)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)
RETURNING id`,
		in.Token, in.TaskID, in.Proto, in.Method, in.Host, in.Path, in.Peer, in.UserAgent, in.Body).Scan(&id)
	return id, err
}

// ListOASTInteractions는 어떤 token의 콜백을 id 오름차순, afterID 초과로 반환한다.
// limit은 1..100으로 자른다.
func (d *DB) ListOASTInteractions(token string, afterID int64, limit int) ([]OASTInteraction, error) {
	if limit < 1 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	rows, err := d.Query(`
SELECT id, token, task_id, proto, method, host, path, peer, user_agent, body, received_at, finding_id
FROM oast_interactions
WHERE token=$1 AND id>$2
ORDER BY id
LIMIT $3`, token, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []OASTInteraction{}
	for rows.Next() {
		var in OASTInteraction
		if err := rows.Scan(&in.ID, &in.Token, &in.TaskID, &in.Proto, &in.Method, &in.Host,
			&in.Path, &in.Peer, &in.UserAgent, &in.Body, &in.Received, &in.FindingID); err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, rows.Err()
}

// MarkOASTInteractionFinding은 콜백 하나를 적중한 발견 초안에 연결한다(콜백→finding 연동).
func (d *DB) MarkOASTInteractionFinding(id, findingID int64) error {
	_, err := d.Exec(`UPDATE oast_interactions SET finding_id=$2 WHERE id=$1`, id, findingID)
	return err
}

// OASTFirstFindingID는 token이 이미 연동한 발견 초안 id를 반환한다(같은 token은 초안 하나만 만들고
// 이후 콜백은 같은 곳에 붙인다). 아직 연동이 없으면 0.
func (d *DB) OASTFirstFindingID(token string) (int64, error) {
	var id int64
	err := d.QueryRow(`
SELECT finding_id FROM oast_interactions
WHERE token=$1 AND finding_id>0
ORDER BY id LIMIT 1`, token).Scan(&id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		}
		return 0, err
	}
	return id, nil
}
