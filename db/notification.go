package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/chu0119/pojun/notify"
)

// 이 파일은 IM 알림의 채널 설정과 이벤트 계층이다. 전달 작업의 획득과 상태 전이는
// db/notification_delivery.go를 참조한다.
//
// 두 불변식은 이 파일을 고칠 때 반드시 지킨다:
//
//  1. 취약점을 쓰는 트랜잭션(RecordFindingTx)은 InsertNotificationEventTx로 눈먼 삽입 한 번만 하며,
//     알림 관련 테이블을 읽지 않고 필터 매칭도 하지 않는다. 여기에 읽기를 넣으면 사용자가 잘못
//     설정한 필터 조건 때문에 취약점 쓰기 트랜잭션이 오염되거나 중단될 수 있다.
//  2. 필터 매칭은 절대 오류를 내지 않는다: 설정이 깨졌으면 모두 「매칭」으로 처리한다(notify.Match 참조).
//     더 보내는 것은 괜찮지만 빠뜨려서는 안 된다.

// ErrNotificationChannelNotFound 채널이 없음.
var ErrNotificationChannelNotFound = errors.New("알림 채널이 없습니다")

// 전달 상태.
const (
	NotifyStatePending = "pending" // 발송 대기
	NotifyStateSending = "sending" // 어떤 dispatcher가 가져갔고 임대가 만료되지 않음
	NotifyStateSent    = "sent"    // 전달 완료
	NotifyStateFailed  = "failed"  // 재시도 소진 또는 영구 실패, 수동 재발송 가능
	NotifyStateSkipped = "skipped" // 채널이 비활성화되어 더 보내지 않음
)

// 알림 모드.
const (
	NotifyModeRealtime = "realtime"
	NotifyModeDigest   = "digest"
)

// ValidNotifyMode는 알림 모드를 화이트리스트로 검사한다(findings.status와 같이 확장을 위해 DB CHECK를 쓰지 않는다).
func ValidNotifyMode(m string) bool {
	return m == NotifyModeRealtime || m == NotifyModeDigest
}

// NotificationChannel은 채널 인스턴스 설정이다. Config와 Filter는 원본 JSON으로 두고
// 해석은 notify 패키지에 맡긴다 — db 계층은 필드 의미를 모른다.
type NotificationChannel struct {
	ID     int64           `json:"id"`
	Name   string          `json:"name"`
	Kind   string          `json:"kind"`
	Mode   string          `json:"mode"`
	Config json.RawMessage `json:"config"`
	Filter json.RawMessage `json:"filter"`
	// Enabled가 포인터인 것은 「이 필드를 안 보냄」과 「명시적으로 false를 보냄」을 구분하기 위해서다 —
	// 프런트엔드 토글은 바뀐 필드만 제출한다.
	Enabled    *bool     `json:"enabled,omitempty"`
	RatePerMin int       `json:"rate_per_min"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// IsEnabled는 채널 활성 여부를 반환한다. Enabled가 nil(로드 안 됨)이면 활성으로 본다.
func (c *NotificationChannel) IsEnabled() bool { return c.Enabled == nil || *c.Enabled }

// NotificationEvent는 이벤트 사실 한 건이다.
type NotificationEvent struct {
	ID        int64           `json:"id"`
	Kind      string          `json:"kind"`
	FindingID int64           `json:"finding_id"`
	Snapshot  json.RawMessage `json:"snapshot"`
	CreatedAt time.Time       `json:"created_at"`
}

const notificationChannelCols = `id, name, kind, enabled, config, mode, filter, rate_per_min, created_at, updated_at`

func scanNotificationChannel(sc interface{ Scan(...any) error }) (*NotificationChannel, error) {
	var c NotificationChannel
	var enabled bool
	if err := sc.Scan(&c.ID, &c.Name, &c.Kind, &enabled, &c.Config, &c.Mode, &c.Filter, &c.RatePerMin, &c.CreatedAt, &c.UpdatedAt); err != nil {
		return nil, err
	}
	c.Enabled = &enabled
	return &c, nil
}

// ListNotificationChannels는 모든 채널 인스턴스를 활성 우선, 같은 순위는 id순으로 반환한다.
// 정렬을 SQL에 둔 것은 UI와 dispatcher가 같은 안정된 순서를 보게 하기 위해서다.
func (d *DB) ListNotificationChannels(ctx context.Context) ([]*NotificationChannel, error) {
	rows, err := d.QueryContext(ctx, `SELECT `+notificationChannelCols+` FROM notification_channels
ORDER BY enabled DESC, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*NotificationChannel{}
	for rows.Next() {
		c, err := scanNotificationChannel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// NotificationChannelByID는 채널 하나를 가져온다.
func (d *DB) NotificationChannelByID(ctx context.Context, id int64) (*NotificationChannel, error) {
	row := d.QueryRowContext(ctx, `SELECT `+notificationChannelCols+` FROM notification_channels WHERE id=$1`, id)
	c, err := scanNotificationChannel(row)
	if err == sql.ErrNoRows {
		return nil, ErrNotificationChannelNotFound
	}
	return c, err
}

// SaveNotificationChannel은 채널을 새로 만들거나 갱신한다.
//
// 갱신 때는 호출 측이 명시한 필드(nil/빈 값이 아닌)만 덮어쓴다. 프런트엔드가 일부만 고친 서랍 폼을
// 제출해도 되고, config에서 보여주지 않은 필드를 되보낼 필요가 없다 — 되보내면 오히려
// 「마스킹 값이 실제 키를 덮어쓰는」 사고가 난다.
func (d *DB) SaveNotificationChannel(ctx context.Context, c *NotificationChannel) (int64, error) {
	if c.Mode == "" {
		c.Mode = NotifyModeRealtime
	}
	// 여기서는 일부러 0을 가공하지 않는다: 0은 유효한 설정이며 「속도 제한 없음」을 뜻한다.
	//
	// 예전에는 `if c.RatePerMin <= 0 { c.RatePerMin = 기본값 }`이었다. 의도는 「지정 안 하면 안전한
	// 기본값」이었지만 「명시적 0」까지 삼켰다 — 문서, UI 안내, takeTokens는 모두 0을 제한 없음으로
	// 해석하는데 여기만 몰래 20(slack/discord/Telegram) 또는 100(teams)으로 바꿔, 운영자는 제한을 풀었다고
	// 생각했지만 실제로는 20/분에 걸리면서 아무 안내도 없었다.
	//
	// 「지정 안 함」과 「명시적 0」은 호출 측만 구분할 수 있다(요청 본문에 필드가 없음 vs 0을 명시).
	// 그래서 기본값은 server 계층이 필드가 없을 때 채운다. notifyCreateChannel 참조.
	if c.RatePerMin < 0 {
		return 0, errors.New("속도 제한 값은 음수일 수 없습니다")
	}
	if c.Config == nil {
		c.Config = json.RawMessage(`{}`)
	}
	if c.Filter == nil {
		c.Filter = json.RawMessage(`{}`)
	}
	enabled := c.IsEnabled()

	if c.ID == 0 {
		var id int64
		err := d.QueryRowContext(ctx, `INSERT INTO notification_channels(name,kind,enabled,config,mode,filter,rate_per_min)
VALUES($1,$2,$3,$4,$5,$6,$7) RETURNING id`,
			c.Name, c.Kind, enabled, string(c.Config), c.Mode, string(c.Filter), c.RatePerMin).Scan(&id)
		return id, err
	}
	res, err := d.ExecContext(ctx, `UPDATE notification_channels
SET name=$2, kind=$3, enabled=$4, config=$5, mode=$6, filter=$7, rate_per_min=$8
WHERE id=$1`,
		c.ID, c.Name, c.Kind, enabled, string(c.Config), c.Mode, string(c.Filter), c.RatePerMin)
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, ErrNotificationChannelNotFound
	}
	return c.ID, nil
}

// SetNotificationChannelEnabled는 활성/비활성을 전환한다.
//
// 채널을 끄면 아직 보내지 않은 전달도 skipped로 표시한다: 그러지 않으면 다시 켰을 때
// 「꺼져 있던 동안 쌓인」 옛 취약점이 한꺼번에 도착해, 시효가 지났고 신규로 오해하기 쉽다.
func (d *DB) SetNotificationChannelEnabled(ctx context.Context, id int64, enabled bool) error {
	return d.WithEvidenceTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE notification_channels SET enabled=$2 WHERE id=$1`, id, enabled)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotificationChannelNotFound
		}
		if !enabled {
			if _, err := tx.ExecContext(ctx, `UPDATE notification_deliveries SET state=$2, last_error=$3
WHERE channel_id=$1 AND state IN ($4,$5)`,
				id, NotifyStateSkipped, "채널이 비활성화되었습니다", NotifyStatePending, NotifyStateSending); err != nil {
				return err
			}
		}
		return nil
	})
}

// DeleteNotificationChannel은 채널을 삭제한다. 전달 이력은 외래 키로 함께 삭제된다
// (채널 설정이 없으면 이력을 해석할 수 없다).
func (d *DB) DeleteNotificationChannel(ctx context.Context, id int64) error {
	res, err := d.ExecContext(ctx, `DELETE FROM notification_channels WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotificationChannelNotFound
	}
	return nil
}

// RecordNotificationEventTx는 호출 측 트랜잭션 안에서 알림 이벤트를 **가능한 한** 기록한다.
//
// 취약점 쓰기 경로에서 알림 관련 변경은 이것뿐이다: INSERT 한 번, 테이블을 읽지 않고, 채널을 모르며,
// 필터도 돌리지 않는다. 커밋되면 「취약점 저장」과 「알림 작업 존재」가 원자적으로 일치해,
// 커밋은 됐는데 큐에 못 들어가 메시지가 영구히 사라지는 틈이 없다.
//
// 두 가지 핵심 설계는 임의가 아니다:
//
//  1. **왜 SAVEPOINT인가**: PostgreSQL은 트랜잭션 안의 문장 하나가 오류 나면 트랜잭션 전체가
//     aborted 상태가 되어 이후 모든 문장(COMMIT 포함)이 실패한다. 그래서 「이 INSERT의 오류는 무시하고
//     호출 측이 계속 커밋」은 PG에서 불가능하다 — savepoint로 오류를 이 문장에 격리하지 않으면
//     「전체 롤백」만 남는다.
//
//  2. **왜 전체 롤백이 틀렸는가**: 알림은 편의 기능이고 취약점 기록이 제품 본체다. 알림 테이블의
//     문제(옛 DB 미마이그레이션, 디스크의 순간 장애)로 고위험 취약점이 저장되지 못해서는 안 된다.
//     그래서 오류를 격리하고 로그를 남긴 뒤 false를 반환해 취약점 쓰기는 그대로 커밋한다 — 대가는
//     알림 한 건의 유실이다. error가 아닌 bool을 반환하는 것은 의도적이다: 호출 측이 쓰기 성패에
//     영향을 주는 오류로 취급해서는 안 된다.
func RecordNotificationEventTx(ctx context.Context, tx *sql.Tx, kind string, findingID int64, snap notify.Snapshot) bool {
	raw, err := json.Marshal(snap)
	if err != nil {
		log.Printf("[notify] 푸시 이벤트 직렬화 실패 finding=%d: %v", findingID, err)
		return false
	}
	if _, err := tx.ExecContext(ctx, `SAVEPOINT notify_event`); err != nil {
		log.Printf("[notify] 저장점 생성 실패 finding=%d: %v", findingID, err)
		return false
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO notification_events(kind,finding_id,snapshot) VALUES($1,$2,$3)`,
		kind, findingID, string(raw)); err != nil {
		log.Printf("[notify] 푸시 이벤트 쓰기 실패 finding=%d(취약점 기록에는 영향 없음): %v", findingID, err)
		// savepoint로 되돌려 트랜잭션을 aborted 상태에서 살려낸다.
		if _, rbErr := tx.ExecContext(ctx, `ROLLBACK TO SAVEPOINT notify_event`); rbErr != nil {
			log.Printf("[notify] 저장점 롤백 실패 finding=%d: %v", findingID, rbErr)
		}
		return false
	}
	// savepoint를 해제해 긴 트랜잭션에 쓸모없는 savepoint가 쌓이지 않게 한다.
	_, _ = tx.ExecContext(ctx, `RELEASE SAVEPOINT notify_event`)
	return true
}

// AddNotificationEvent는 InsertNotificationEventTx의 독립 트랜잭션 버전이며, 기존 트랜잭션 밖의
// 호출 지점(채널의 「테스트 메시지 보내기」처럼 실제 finding이 없는 경우)에 쓴다.
func (d *DB) AddNotificationEvent(ctx context.Context, kind string, findingID int64, snap notify.Snapshot) (int64, error) {
	raw, err := json.Marshal(snap)
	if err != nil {
		return 0, fmt.Errorf("알림 이벤트 스냅샷 직렬화 실패: %w", err)
	}
	var id int64
	err = d.QueryRowContext(ctx, `INSERT INTO notification_events(kind,finding_id,snapshot) VALUES($1,$2,$3) RETURNING id`,
		kind, findingID, string(raw)).Scan(&id)
	return id, err
}

// FanOutPendingEvents는 아직 분배하지 않은 취약점 이벤트를 현재 활성 채널에 따라 전달 작업으로
// 펼치고, 이번에 처리한 이벤트 수와 새로 만든 전달 수를 반환한다.
//
// 전체가 한 트랜잭션이다: 이벤트는 FOR UPDATE SKIP LOCKED로 가져가므로 여러 프로세스가 동시에
// 돌아도 각자 다른 행을 잡는다(프로젝트의 보관 큐 획득과 같은 방식, db/task_archives.go의
// completeNextArchiveJob 참조).
//
// 필터 매칭은 일부러 SQL이 아니라 Go에서 한다: 채널 필터는 선택 필드 묶음 JSONB라 여섯 가지 조합을
// SQL로 표현하면 관리하기 어렵다. 채널은 「사람이 설정한 몇 개」이므로 전부 읽어 메모리에서 하나씩
// 비교하는 편이 빠르고 테스트하기도 좋다.
//
// 어느 채널에도 맞지 않는 이벤트도 fanned_out으로 표시한다 — 아니면 분배 대기 집합에 영원히 남아
// tick마다 다시 훑는다.
func (d *DB) FanOutPendingEvents(ctx context.Context, limit int) (eventCount, deliveryCount int, err error) {
	if limit <= 0 {
		limit = 200
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback() //nolint:errcheck // 커밋 성공 후에는 no-op

	channels, err := listEnabledNotificationChannelsTx(ctx, tx)
	if err != nil {
		return 0, 0, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, kind, finding_id, snapshot FROM notification_events
WHERE NOT fanned_out ORDER BY id FOR UPDATE SKIP LOCKED LIMIT $1`, limit)
	if err != nil {
		return 0, 0, err
	}
	var (
		events      []NotificationEvent
		parsedSnaps []notify.Snapshot
	)
	for rows.Next() {
		var ev NotificationEvent
		if err := rows.Scan(&ev.ID, &ev.Kind, &ev.FindingID, &ev.Snapshot); err != nil {
			rows.Close()
			return 0, 0, err
		}
		var snap notify.Snapshot
		// 스냅샷은 우리가 직접 쓴 것이라 이론상 반드시 해석된다. 해석 실패는 전달 흐름을 막지 않으며,
		// 이 이벤트는 필드가 모두 비어 필터가 있는 채널은 모두 건너뛴다 — 깨진 행 하나가 큐 전체를
		// 막느니 알림 하나를 덜 보낸다.
		_ = json.Unmarshal(ev.Snapshot, &snap)
		// kind는 행의 값을 기준으로 한다: 스냅샷의 것은 렌더용 사본이라 옛 버전이 썼을 수 있다.
		snap.Kind = ev.Kind
		events = append(events, ev)
		parsedSnaps = append(parsedSnaps, snap)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, 0, err
	}
	if len(events) == 0 {
		return 0, 0, tx.Commit()
	}

	type pending struct {
		eventID   int64
		channelID int64
	}
	var toInsert []pending
	for i, snap := range parsedSnaps {
		for _, ch := range channels {
			if !notify.Match(notify.ParseFilter(ch.Filter), snap) {
				continue
			}
			toInsert = append(toInsert, pending{eventID: events[i].ID, channelID: ch.ID})
		}
	}
	if len(toInsert) > 0 {
		var (
			vals []string
			args []any
		)
		for _, p := range toInsert {
			vals = append(vals, fmt.Sprintf("($%d,$%d)", len(args)+1, len(args)+2))
			args = append(args, p.eventID, p.channelID)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO notification_deliveries(event_id,channel_id) VALUES `+strings.Join(vals, ","), args...); err != nil {
			return 0, 0, err
		}
	}

	// 이번 이벤트를 분배 완료로 표시한다. 어느 채널에도 안 맞는 것도 함께 표시한다(함수 주석 참조).
	ids := make([]string, 0, len(events))
	markArgs := make([]any, 0, len(events))
	for _, ev := range events {
		markArgs = append(markArgs, ev.ID)
		ids = append(ids, fmt.Sprintf("$%d", len(markArgs)))
	}
	if _, err := tx.ExecContext(ctx, `UPDATE notification_events SET fanned_out=true WHERE id IN (`+strings.Join(ids, ",")+`)`, markArgs...); err != nil {
		return 0, 0, err
	}
	return len(events), len(toInsert), tx.Commit()
}

// listEnabledNotificationChannelsTx는 트랜잭션 안에서 활성 채널을 가져온다. 수가 적어 페이징도
// 캐시도 없다 — 캐시는 「설정 변경이 언제 반영되나」라는 순서 문제를 새로 만든다.
func listEnabledNotificationChannelsTx(ctx context.Context, tx *sql.Tx) ([]*NotificationChannel, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, name, kind, config, mode, filter, rate_per_min
FROM notification_channels WHERE enabled ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*NotificationChannel{}
	for rows.Next() {
		var c NotificationChannel
		if err := rows.Scan(&c.ID, &c.Name, &c.Kind, &c.Config, &c.Mode, &c.Filter, &c.RatePerMin); err != nil {
			return nil, err
		}
		out = append(out, &c)
	}
	return out, rows.Err()
}

// NotificationAssetNames는 자산 id를 알림 메시지용 짧은 표시 이름으로 바꾼다.
//
// 순서는 입력과 같고 길이는 더 짧을 수 있다(없는 id는 건너뜀). 입력 순서를 유지하는 것은 같은
// 취약점의 메시지가 여러 전달에서 자산 순서가 흔들리지 않게 하기 위해서다 — 아니면 재시도 후 받은
// 메시지의 순서가 바뀌어 「자산이 바뀌었다」고 오해한다.
func (d *DB) NotificationAssetNames(ctx context.Context, ids []int64) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	ph, args := placeholders(1, ids)
	rows, err := d.QueryContext(ctx, `SELECT id, type, domain, ip, url, app_name, bundle_id FROM assets WHERE id IN (`+ph+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	labels := map[int64]string{}
	for rows.Next() {
		var (
			id                int64
			typ               string
			domain, ip, url   sql.NullString
			appName, bundleID sql.NullString
		)
		if err := rows.Scan(&id, &typ, &domain, &ip, &url, &appName, &bundleID); err != nil {
			return nil, err
		}
		labels[id] = assetDisplayName(typ, domain.String, ip.String, url.String, appName.String, bundleID.String)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(ids))
	seen := map[int64]bool{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		if label, ok := labels[id]; ok && label != "" {
			out = append(out, label)
		}
	}
	return out, nil
}

// assetDisplayName은 자산 유형에 따라 가장 알아보기 좋은 식별자를 고른다.
// 마지막은 빈 문자열을 반환해 「이름을 못 얻는 자산」의 표시는 호출 측이 정하게 한다 — 이 함수는
// 자리표시자를 지어내지 않는다. 아니면 「자산#42」 같은 소음이 알림에 섞여 실제 도메인처럼 읽힌다.
func assetDisplayName(typ, domain, ip, url, appName, bundleID string) string {
	pick := func(vals ...string) string {
		for _, v := range vals {
			if strings.TrimSpace(v) != "" {
				return v
			}
		}
		return ""
	}
	switch typ {
	case "root_domain", "subdomain":
		return domain
	case "ip":
		return ip
	case "app":
		return pick(appName, bundleID)
	case "service", "endpoint":
		return pick(url, domain, ip)
	default:
		return pick(domain, ip, url, appName)
	}
}

// SetFindingStatusWithNotify는 취약점 처리 상태를 갱신하고 같은 트랜잭션에서 상태 변경 알림
// 이벤트를 등록한다.
//
// from=변경 전 상태, found=취약점 존재 여부, notified=이벤트 등록 성공 여부를 반환한다.
//
// 의도적인 동작 셋:
//   - 상태가 실제로 안 바뀌면 이벤트를 등록하지 않는다. 서랍의 같은 값 중복 제출이나 자동화
//     스크립트의 멱등 재실행이 알림 소음을 내서는 안 된다.
//   - 취약점이 없으면 found=false를 반환하고 아무것도 쓰지 않으며, 호출 측이 404로 바꾼다.
//   - 이벤트 등록 실패는 상태 갱신에 영향이 없다(RecordNotificationEventTx의 savepoint 설명 참조).
//     따라서 notified=false여도 상태는 이미 바뀌었으며 호출 측은 오류로 처리하면 안 된다.
func (d *DB) SetFindingStatusWithNotify(ctx context.Context, id int64, status string) (from string, found bool, notified bool, err error) {
	err = d.WithEvidenceTx(ctx, func(tx *sql.Tx) error {
		var txErr error
		from, found, _, notified, txErr = SetFindingStatusTx(ctx, tx, id, status)
		return txErr
	})
	return from, found, notified, err
}

// SetFindingStatusTx는 **호출 측 트랜잭션** 안에서 취약점 상태를 갱신하고 상태 변경 알림 이벤트를 등록한다.
//
// 트랜잭션 수준 함수로 뺀 것은 상태를 바꾸는 모든 경로가 같은 의미를 공유하게 하기 위해서다 —
// 이전에는 patchFinding만 알림 버전을 썼고, **재테스트 결론이 「수정됨」일 때**(finding_retests의
// `UPDATE findings SET status=...`)는 DB에 직접 써서 `on_status_change`를 설정한 채널이 이런 전이를
// 전혀 받지 못했다: 화면에서 상태가 조용히 바뀌고 운영자는 플랫폼을 열어야 알았다.
//
// from=변경 전 상태, found=존재 여부, changed=실제로 바뀌었는지, notified=이벤트 등록 성공
// (등록 실패는 상태 갱신에 영향 없음, RecordNotificationEventTx 참조)을 반환한다.
func SetFindingStatusTx(ctx context.Context, tx *sql.Tx, id int64, status string) (from string, found bool, changed bool, notified bool, err error) {
	var (
		vulnclass, name, severity, summary string
		taskID                             sql.NullInt64
		assetIDs                           []byte
	)
	scanErr := tx.QueryRowContext(ctx, `SELECT vulnclass, name, severity, summary, task_id, asset_ids, status
FROM findings WHERE id=$1 FOR UPDATE`, id).
		Scan(&vulnclass, &name, &severity, &summary, &taskID, &assetIDs, &from)
	if scanErr == sql.ErrNoRows {
		return "", false, false, false, nil
	}
	if scanErr != nil {
		return "", false, false, false, scanErr
	}
	found = true
	if from == status {
		// 상태가 실제로 바뀌지 않았으면 이벤트를 등록하지 않는다: 같은 값 중복 제출, 멱등 재실행은
		// 알림 소음을 내서는 안 된다.
		return from, true, false, false, nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE findings SET status=$2 WHERE id=$1`, id, status); err != nil {
		return from, true, false, false, err
	}
	var assets []int64
	_ = json.Unmarshal(assetIDs, &assets)
	notified = RecordNotificationEventTx(ctx, tx, notify.EventFindingStatusChanged, id, notify.Snapshot{
		Kind:       notify.EventFindingStatusChanged,
		FindingID:  id,
		TaskID:     taskID.Int64,
		VulnClass:  vulnclass,
		Name:       name,
		Severity:   severity,
		Summary:    summary,
		AssetIDs:   assets,
		FromStatus: from,
		ToStatus:   status,
	})
	return from, true, true, notified, nil
}

// NotificationStats는 알림 페이지 상단의 개요 수치다.
type NotificationStats struct {
	Channels     int   `json:"channels"`
	ChannelsOn   int   `json:"channels_on"`
	Pending      int   `json:"pending"`
	Failed       int   `json:"failed"`
	SentToday    int   `json:"sent_today"`
	BacklogAgeMS int64 `json:"backlog_age_ms"` // 가장 오래된 발송 대기 전달이 지난 밀리초
}

// NotificationStatsSnapshot은 알림 시스템의 건강도를 요약한다.
// BacklogAgeMS는 「알림이 막혔는가」의 가장 직접적인 지표다 — pending 수보다 훨씬 유용하다.
// 적체 3건과 적체 3건의 차이가 3초와 3시간일 수 있기 때문이다.
func (d *DB) NotificationStatsSnapshot(ctx context.Context) (*NotificationStats, error) {
	var s NotificationStats
	if err := d.QueryRowContext(ctx, `SELECT
    (SELECT count(*) FROM notification_channels),
    (SELECT count(*) FROM notification_channels WHERE enabled),
    (SELECT count(*) FROM notification_deliveries WHERE state IN ($1,$2)),
    (SELECT count(*) FROM notification_deliveries WHERE state=$3),
    (SELECT count(*) FROM notification_deliveries WHERE state=$4 AND sent_at >= date_trunc('day', now())),
    COALESCE((SELECT EXTRACT(EPOCH FROM (now() - min(created_at))) * 1000 FROM notification_deliveries WHERE state=$1), 0)::bigint`,
		NotifyStatePending, NotifyStateSending, NotifyStateFailed, NotifyStateSent).
		Scan(&s.Channels, &s.ChannelsOn, &s.Pending, &s.Failed, &s.SentToday, &s.BacklogAgeMS); err != nil {
		return nil, err
	}
	return &s, nil
}

// PruneNotificationsBefore는 알림 이력을 정리한다(저장소 순찰이 호출): 먼저 종료 상태이고 cutoff보다
// 이른 전달(sent/failed/skipped)을 지우고, 다음으로 분배가 끝났고 cutoff보다 이르며 어떤 전달도
// 참조하지 않는 이벤트를 지운다. pending/sending은 절대 지우지 않는다 — 재시도/임대 중일 수 있다.
// 분배 전 이벤트도 남긴다(fan-out이 아직 안 돌았을 수 있다). 지운 전달 수와 이벤트 수를 반환한다.
func (d *DB) PruneNotificationsBefore(ctx context.Context, cutoff time.Time) (deliveries, events int64, err error) {
	res, err := d.ExecContext(ctx, `DELETE FROM notification_deliveries
WHERE created_at < $1 AND state IN ('sent','failed','skipped')`, cutoff)
	if err != nil {
		return 0, 0, err
	}
	deliveries, _ = res.RowsAffected()
	res, err = d.ExecContext(ctx, `DELETE FROM notification_events e
WHERE e.fanned_out AND e.created_at < $1
  AND NOT EXISTS (SELECT 1 FROM notification_deliveries d WHERE d.event_id = e.id)`, cutoff)
	if err != nil {
		return deliveries, 0, err
	}
	events, _ = res.RowsAffected()
	return deliveries, events, nil
}
