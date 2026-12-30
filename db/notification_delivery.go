package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// 이 파일은 전달 작업의 획득과 상태 전이다.
//
// 획득은 긴 트랜잭션이 아닌 「임대」를 쓴다: 행을 sending으로 두고 next_attempt_at을 미래로 밀어
// 임대 만료 시각으로 삼고, 트랜잭션을 커밋한 뒤 네트워크 전달을 한다. 전달 중 DB 잠금을 잡지 않는다 —
// 네트워크 요청은 몇 초 걸릴 수 있고(클라이언트 타임아웃 15초) 행 잠금을 쥐면 같은 DB의 다른 쓰기가 밀린다.
//
// 대가는 전달 중 프로세스가 죽으면 행이 sending에 남는 것이다. 이는 **자가 치유**된다: 임대가 만료되면
// next_attempt_at이 과거가 되어 다음 획득에서 같은 행을 다시 가져온다(획득 조건의
// state IN ('pending','sending') 참조). 재시도 횟수는 획득 시 이미 +1이므로 죽어도 무한 재시도가 되지
// 않는다 — MaxNotifyAttempts번을 다 쓰면 failed가 되어 사람의 처리를 기다린다.

// MaxNotifyAttempts는 전달 하나의 최대 시도 횟수(최초 포함)다.
// 전달 엔진이 아니라 여기에 정의한 것은 상태 기계 자체의 정책이며 엔진은 실행자일 뿐이기 때문이다.
const MaxNotifyAttempts = 3

// MaxDigestBatchSize는 요약 배치 하나에 합칠 전달의 최대 개수다.
//
// 존재 이유는 자원이다: 요약 주기 안에 취약점 수만 건이 나올 수 있다(전체 스캔 한 번이면 가능하다).
// 상한이 없으면 획득이 모든 행을 메모리에 읽어 초장문 메시지 하나로 만들고, 채널 길이 상한에 대부분
// 잘린다 — 메모리 낭비이자 잘린 취약점의 **조용한 유실**이다. 상한을 두면 넘친 것은 DB에 남아 다음
// 배치가 되고 다음 주기에 자연히 나가 사라지지 않는다.
//
// 500의 근거: 렌더링한 메시지가 discord의 4096바이트 상한 안에서 아직 「읽을 내용이 있는」 규모다.
// 더 크게 해도 잘리는 위치가 뒤로 갈 뿐이다.
const MaxDigestBatchSize = 500

// NotificationDelivery는 전달 작업 하나이며 렌더에 필요한 채널 설정과 이벤트 스냅샷을 담는다.
type NotificationDelivery struct {
	ID            int64           `json:"id"`
	EventID       int64           `json:"event_id"`
	ChannelID     int64           `json:"channel_id"`
	State         string          `json:"state"`
	Attempts      int             `json:"attempts"`
	NextAttemptAt time.Time       `json:"next_attempt_at"`
	LastError     string          `json:"last_error"`
	BatchID       *int64          `json:"batch_id,omitempty"`
	CreatedAt     time.Time       `json:"created_at"`
	SentAt        *time.Time      `json:"sent_at,omitempty"`
	Snapshot      json.RawMessage `json:"snapshot,omitempty"`
	// 조인해 읽은 렌더 컨텍스트, JSON에는 넣지 않는다(server 계층이 DTO를 조립).
	Channel *NotificationChannel `json:"-"`
	// FindingID/EventKind는 이벤트에서 가져와 이력 목록이 취약점 상세로 바로 이동하게 한다.
	FindingID int64  `json:"finding_id,string"`
	EventKind string `json:"event_kind"`
	// ChannelName/ChannelKind는 목록 표시용 중복 필드로, 프런트엔드의 2차 조회를 없앤다.
	ChannelName string `json:"channel_name"`
	ChannelKind string `json:"channel_kind"`
}

const notificationDeliveryCols = `d.id, d.event_id, d.channel_id, d.state, d.attempts, d.next_attempt_at,
       d.last_error, d.batch_id, d.created_at, d.sent_at`

// joinedDeliveryQuery는 전달 행의 공통 읽기 형태다: 전달 + 이벤트 스냅샷 + 채널 설정.
// 메시지 하나를 렌더하는 데 셋 모두 필요하며, 따로 조회하면 왕복이 세 번이 된다.
const joinedDeliveryQuery = `SELECT ` + notificationDeliveryCols + `,
       e.snapshot, e.kind, e.finding_id,
       c.id, c.name, c.kind, c.enabled, c.config, c.mode, c.filter, c.rate_per_min
FROM notification_deliveries d
JOIN notification_events e ON e.id = d.event_id
JOIN notification_channels c ON c.id = d.channel_id`

func scanNotificationDelivery(sc interface{ Scan(...any) error }) (*NotificationDelivery, error) {
	var (
		dl        NotificationDelivery
		lastErr   sql.NullString
		batchID   sql.NullInt64
		sentAt    sql.NullTime
		snapshot  []byte
		eventKind string
		channel   NotificationChannel
		chEnabled bool
	)
	if err := sc.Scan(&dl.ID, &dl.EventID, &dl.ChannelID, &dl.State, &dl.Attempts, &dl.NextAttemptAt,
		&lastErr, &batchID, &dl.CreatedAt, &sentAt,
		&snapshot, &eventKind, &dl.FindingID,
		&channel.ID, &channel.Name, &channel.Kind, &chEnabled, &channel.Config, &channel.Mode, &channel.Filter, &channel.RatePerMin); err != nil {
		return nil, err
	}
	dl.LastError = lastErr.String
	if batchID.Valid {
		dl.BatchID = &batchID.Int64
	}
	if sentAt.Valid {
		dl.SentAt = &sentAt.Time
	}
	dl.Snapshot = json.RawMessage(snapshot)
	dl.EventKind = eventKind
	dl.ChannelName = channel.Name
	dl.ChannelKind = channel.Kind
	channel.Enabled = &chEnabled
	dl.Channel = &channel
	return &dl, nil
}

// claimQuery는 획득 한 번을 기술한다: sel로 후보를 골라 잠근 뒤 sending으로 두고 임대를 연장한다.
// sel 안의 lease 위치는 호출 측이 $n 자리표시로 두고 직접 넘긴다.
type claimQuery struct {
	sql  string
	args []any
}

// ClaimRealtimeDeliveries는 어떤 채널의 만료된 실시간 전달을 최대 limit건 가져온다.
//
// 「전체에서 한 묶음 가져와 골라 보내기」가 아니라 **채널별**로 가져오는 것은 의도적이다: 속도 제한은
// 전달 엔진이 채널별로 관리하며, 이번에 이 채널이 몇 건 보낼 수 있는지 먼저 알고 그만큼만 가져와야
// 속도 제한이 재시도 횟수를 소모하지 않는다. 먼저 가져오고 버리면 제한에 걸린 행은 이미 attempts가
// 올라가 3회 예산이 순수한 대기에 소진되어 failed가 된다.
//
// 조건에는 「임대가 만료된 sending」이 포함된다 — 죽은 프로세스의 자가 치유 지점이다. lease는 전달 한
// 번의 최악 시간(채널 HTTP 클라이언트 타임아웃 15초)보다 충분히 커야 하며, 아니면 같은 행을 두
// dispatcher가 동시에 보낸다. 비활성 채널도 함께 막는다: 비활성화 때 기존 전달을 skipped로 표시했지만,
// 비활성화와 획득이 겹칠 때의 누락을 한 번 더 막는다.
func (d *DB) ClaimRealtimeDeliveries(ctx context.Context, channelID int64, limit int, lease time.Duration) ([]*NotificationDelivery, error) {
	if limit <= 0 {
		return nil, nil
	}
	return d.claimDeliveries(ctx, lease, claimQuery{
		sql: `SELECT dd.id FROM notification_deliveries dd
JOIN notification_channels c ON c.id = dd.channel_id
WHERE dd.channel_id = $1 AND dd.state IN ($2,$3) AND dd.next_attempt_at <= now()
  AND c.enabled AND c.mode = $4
ORDER BY dd.next_attempt_at, dd.id
FOR UPDATE OF dd SKIP LOCKED
LIMIT $5`,
		args: []any{channelID, NotifyStatePending, NotifyStateSending, NotifyModeRealtime, limit},
	}, nil)
}

// DigestBatchDue는 채널에 만료된 배치가 모였는지 알려준다: 발송 대기가 있고 **가장 오래된 것**의
// 나이가 요약 주기에 도달했다.
//
// 판정 기준은 벽시계가 아니라 가장 오래된 전달의 나이다: 갓 만든 채널이 정각에 맞추느라 한 건짜리
// 「요약」을 바로 내지 않고, 오래 쌓인 배치가 한 주기를 더 헛되이 기다리지 않는다.
//
// ClaimDigestBatch와 분리한 것은 의미가 다르기 때문이다: 이 함수는 「보낼 때인가」만 답하고,
// 획득은 그 채널의 **모든** 발송 대기 행(나이가 안 찬 것 포함)을 가져간다 — 아니면 한 주기가 여러
// 메시지로 쪼개져 요약의 의미가 없다.
func (d *DB) DigestBatchDue(ctx context.Context, channelID int64, minAge time.Duration) (bool, error) {
	var due bool
	err := d.QueryRowContext(ctx, `SELECT EXISTS (
  SELECT 1 FROM notification_deliveries d
  JOIN notification_channels c ON c.id = d.channel_id
  WHERE d.channel_id = $1 AND d.state IN ($2,$3) AND c.enabled
  GROUP BY d.channel_id
  HAVING min(d.created_at) <= now() - make_interval(secs => $4)
)`, channelID, NotifyStatePending, NotifyStateSending, int64(minAge.Seconds())).Scan(&due)
	return due, err
}

// ClaimDigestBatch는 채널의 현재 만료된 발송 대기 전달을 요약 배치 하나로 가져오며, 배치당 최대
// MaxDigestBatchSize건이다.
//
// 같은 배치의 모든 전달은 batch_id를 공유하며, 집합의 최소 id를 배치 번호로 쓴다(안정적이고 읽기 쉽고
// 별도 시퀀스가 필요 없다). 재시도 때는 COALESCE로 원래 배치 번호를 유지해 「이 N건은 함께 보냈다」가
// 여러 번 재시도해도 성립한다.
//
// 무작위가 아니라 id 오름차순 앞 N건: 가장 먼저 생긴 전달이 먼저 나가, 적체 때 「새 취약점이 먼저
// 나가고 옛 것이 영원히 밀리는」 기아가 없다.
func (d *DB) ClaimDigestBatch(ctx context.Context, channelID int64, limit int, lease time.Duration) ([]*NotificationDelivery, error) {
	if limit <= 0 {
		return nil, nil
	}
	// limit은 **메모리 상한**이며 호출 측은 MaxDigestBatchSize를 넘긴다. 더 큰 값을 넘기지 않게 여기서도
	// 한 번 자른다.
	//
	// 「속도 제한 할당」을 배치 크기로 받지 않는 것은 의도적이다: 속도 제한의 단위는 메시지 수다 — 배치
	// 하나는 메시지 하나를 보내 토큰 하나를 쓰며 server 계층의 takeTokens가 차감한다 — 「배치에 취약점
	// 몇 건」과는 다른 차원이다. 예전에 rate_per_min을 digest에 적용하려고 회차 요청 예산을 배치 크기로
	// 넘겼더니, rate=20/min 채널이 배치당 취약점 1건만 담아 digest가 요약 문구를 단 실시간 알림으로
	// 퇴화했다. 속도 제한을 바꾸려면 takeTokens의 want를 바꾸고 여기는 건드리지 말라.
	if limit > MaxDigestBatchSize {
		limit = MaxDigestBatchSize
	}
	out, err := d.claimDeliveries(ctx, lease, claimQuery{
		sql: `SELECT dd.id FROM notification_deliveries dd
JOIN notification_channels c ON c.id = dd.channel_id
WHERE dd.channel_id = $1 AND dd.state IN ($2,$3) AND dd.next_attempt_at <= now() AND c.enabled
ORDER BY dd.id
FOR UPDATE OF dd SKIP LOCKED
LIMIT $4`,
		args: []any{channelID, NotifyStatePending, NotifyStateSending, limit},
	}, func(tx *sql.Tx, ids []int64) error {
		batchID := ids[0]
		for _, id := range ids {
			if id < batchID {
				batchID = id
			}
		}
		ph, idArgs := placeholders(2, ids)
		_, err := tx.ExecContext(ctx, `UPDATE notification_deliveries SET batch_id = COALESCE(batch_id, $1)
WHERE id IN (`+ph+`)`, append([]any{batchID}, idArgs...)...)
		return err
	})
	return out, err
}

// claimDeliveries는 「선택 + sending 설정과 임대 연장 + 전체 행 읽기」를 한 트랜잭션에서 실행한다.
// postClaim은 선택적 추가 단계다(요약 배치가 batch_id를 쓰는 데 사용).
func (d *DB) claimDeliveries(ctx context.Context, lease time.Duration, cq claimQuery, postClaim func(*sql.Tx, []int64) error) ([]*NotificationDelivery, error) {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck // 커밋 성공 후에는 no-op

	ids, err := selectForClaim(ctx, tx, cq.sql, cq.args...)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, tx.Commit()
	}
	// sending으로 두고 next_attempt_at을 미래로 민다: 그 미래 시각이 곧 임대 만료 시각이라
	// 「임대 미만료」와 「재시도 시각 전」이 같은 조건식을 쓰며 열을 늘릴 필요가 없다.
	ph, idArgs := placeholders(3, ids)
	if _, err := tx.ExecContext(ctx, `UPDATE notification_deliveries
SET state=$1, attempts=attempts+1, next_attempt_at=now()+make_interval(secs => $2)
WHERE id IN (`+ph+`)`,
		append([]any{NotifyStateSending, lease.Seconds()}, idArgs...)...); err != nil {
		return nil, err
	}
	if postClaim != nil {
		if err := postClaim(tx, ids); err != nil {
			return nil, err
		}
	}
	out, err := loadDeliveriesTx(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	return out, tx.Commit()
}

func selectForClaim(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func loadDeliveriesTx(ctx context.Context, tx *sql.Tx, ids []int64) ([]*NotificationDelivery, error) {
	ph, args := placeholders(1, ids)
	rows, err := tx.QueryContext(ctx, joinedDeliveryQuery+` WHERE d.id IN (`+ph+`) ORDER BY d.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*NotificationDelivery{}
	for rows.Next() {
		dl, err := scanNotificationDelivery(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, dl)
	}
	return out, rows.Err()
}

// MarkDeliveriesSent는 전달 묶음을 전달 완료로 표시한다.
func (d *DB) MarkDeliveriesSent(ctx context.Context, ids []int64) error {
	ph, args := placeholders(2, ids)
	if len(args) == 0 {
		return nil
	}
	_, err := d.ExecContext(ctx, `UPDATE notification_deliveries
SET state=$1, sent_at=now(), last_error='' WHERE id IN (`+ph+`)`, append([]any{NotifyStateSent}, args...)...)
	return err
}

// RescheduleDeliveries는 전달 묶음을 pending으로 되돌리고 재시도 시각을 뒤로 민다.
//
// 새 중간 상태를 만들지 않고 pending으로 되돌리는 것은 「남은 기회」를 한 곳(MaxNotifyAttempts)에서만
// 표현해 재시도 정책에 따라 상태 기계 분기가 부풀지 않게 하기 위해서다.
func (d *DB) RescheduleDeliveries(ctx context.Context, ids []int64, delay time.Duration, errMsg string) error {
	ph, args := placeholders(4, ids)
	if len(args) == 0 {
		return nil
	}
	_, err := d.ExecContext(ctx, `UPDATE notification_deliveries
SET state=$1, next_attempt_at=now()+make_interval(secs => $2), last_error=$3
WHERE id IN (`+ph+`)`,
		append([]any{NotifyStatePending, delay.Seconds(), truncateNotifyError(errMsg)}, args...)...)
	return err
}

// DeferDeliveries는 전달 묶음을 pending(즉시 재획득 가능)으로 되돌리고 **획득 때 센 시도 1회를 취소**한다.
//
// 용도는 하나다: 요약 메시지를 채널 길이 상한에 따라 나눠 보낼 때, 이번에 못 담은 항목은 다음 배치로
// 남긴다. 이는 실패가 아니므로 재시도 예산을 쓰면 안 된다 — 획득 때 attempts가 낙관적으로 +1이 됐으므로
// 여기서 되돌려야 한다. 아니면 500건 적체가 20건씩 25조각이 되고, 뒤쪽 항목은 3번째 조각에서
// MaxNotifyAttempts에 의해 failed가 된다. 아무 오류도 없었는데 말이다.
//
// GREATEST(...,0)은 「사람이 재발송으로 attempts를 0으로 만든 뒤 여기 온」 경우를 막아 음수가 되지 않게 한다.
func (d *DB) DeferDeliveries(ctx context.Context, ids []int64, reason string) error {
	ph, args := placeholders(3, ids)
	if len(args) == 0 {
		return nil
	}
	_, err := d.ExecContext(ctx, `UPDATE notification_deliveries
SET state=$1, attempts=GREATEST(attempts-1, 0), next_attempt_at=now(), last_error=$2
WHERE id IN (`+ph+`)`,
		append([]any{NotifyStatePending, truncateNotifyError(reason)}, args...)...)
	return err
}

// FailDeliveries는 전달 묶음을 최종 실패로 표시하고 사람이 전달 이력에서 재발송하길 기다린다.
func (d *DB) FailDeliveries(ctx context.Context, ids []int64, errMsg string) error {
	// 자리표시는 $3부터: $1은 state, $2는 last_error.
	ph, args := placeholders(3, ids)
	if len(args) == 0 {
		return nil
	}
	_, err := d.ExecContext(ctx, `UPDATE notification_deliveries SET state=$1, last_error=$2 WHERE id IN (`+ph+`)`,
		append([]any{NotifyStateFailed, truncateNotifyError(errMsg)}, args...)...)
	return err
}

// RetryNotificationDelivery는 전달 하나를 수동 재발송한다: pending으로 되돌리고 재시도 횟수를 0으로,
// 즉시 만료로 둔다. 횟수를 비우는 것은 의도적이다 — 사람이 「재발송」을 누른 것은 앞의 실패 원인이
// 처리됐다는 뜻이라 옛 횟수로 제한할 이유가 없다.
func (d *DB) RetryNotificationDelivery(ctx context.Context, id int64) error {
	res, err := d.ExecContext(ctx, `UPDATE notification_deliveries
SET state=$2, attempts=0, next_attempt_at=now(), last_error=''
WHERE id=$1 AND state IN ($3,$4)`, id, NotifyStatePending, NotifyStateFailed, NotifyStateSkipped)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("투입 %d이(가) 없거나 현재 상태가 재발송을 허용하지 않습니다", id)
	}
	return nil
}

// NotificationDeliveryFilter는 전달 이력의 조회 조건이다.
type NotificationDeliveryFilter struct {
	ChannelID int64
	State     string
	EventKind string
}

func (f NotificationDeliveryFilter) where() (string, []any) {
	var conds []string
	var args []any
	if f.ChannelID > 0 {
		args = append(args, f.ChannelID)
		conds = append(conds, fmt.Sprintf("d.channel_id=$%d", len(args)))
	}
	if f.State != "" {
		args = append(args, f.State)
		conds = append(conds, fmt.Sprintf("d.state=$%d", len(args)))
	}
	if f.EventKind != "" {
		args = append(args, f.EventKind)
		conds = append(conds, fmt.Sprintf("e.kind=$%d", len(args)))
	}
	if len(conds) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

// ListNotificationDeliveries는 전달 이력을 최신순으로 페이지 반환한다.
func (d *DB) ListNotificationDeliveries(ctx context.Context, f NotificationDeliveryFilter, page, pageSize int) ([]*NotificationDelivery, int, error) {
	if page < 1 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 200 {
		pageSize = 50
	}
	where, args := f.where()

	var total int
	if err := d.QueryRowContext(ctx, `SELECT count(*) FROM notification_deliveries d
JOIN notification_events e ON e.id = d.event_id`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	q := fmt.Sprintf("%s%s ORDER BY d.id DESC LIMIT $%d OFFSET $%d",
		joinedDeliveryQuery, where, len(args)+1, len(args)+2)
	rows, err := d.QueryContext(ctx, q, append(args, pageSize, (page-1)*pageSize)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []*NotificationDelivery{}
	for rows.Next() {
		dl, err := scanNotificationDelivery(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, dl)
	}
	return out, total, rows.Err()
}

// truncateNotifyError는 오류 메시지를 열이 받을 수 있는 길이로 자른다. 채널의 응답 본문은 길 수 있고
// (자체 서버를 향한 일반 Webhook이 특히), 자르지 않으면 이력 목록 페이로드가 부푼다.
func truncateNotifyError(msg string) string {
	const max = 500
	if len(msg) <= max {
		return msg
	}
	// 문자 경계까지 물러나 UTF-8 문자 절반이 남아 프런트엔드가 깨져 보이지 않게 한다.
	cut := max
	for cut > 0 && !isUTF8Start(msg[cut]) {
		cut--
	}
	return msg[:cut] + "…"
}

func isUTF8Start(b byte) bool { return b&0xC0 != 0x80 }

// placeholders는 start부터 시작하는 $n 자리표시 문자열과 그 인자를 만들어 IN (...)에 쓴다.
// 예: start=3, ids=[7,8] → "$3,$4", [7,8].
func placeholders(start int, ids []int64) (string, []any) {
	ph := make([]string, 0, len(ids))
	args := make([]any, 0, len(ids))
	for i, id := range ids {
		ph = append(ph, fmt.Sprintf("$%d", start+i))
		args = append(args, id)
	}
	return strings.Join(ph, ","), args
}
