package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/chu0119/pojun/db"
	"github.com/chu0119/pojun/notify"
)

// 전역 설정 키(settings 키-값 테이블에 저장, 테이블 생성 불필요).
const (
	// settingNotifyEnabled는 알림 총 스위치. 기본 켬: 유지보수 중 한 번에 지혈하는 용도이며
	// 기능 활성 조건이 아니다 — 진짜 활성 조건은 「채널이 설정돼 있는가」.
	settingNotifyEnabled = "notify_enabled"
	// settingNotifyPublicBaseURL은 취약점 상세 링크를 만드는 외부 접근 주소(https://pojun.example.com 등).
	// 비면 메시지에 링크 버튼 없음. 프로젝트에 재사용할 외부 주소 설정이 없어 여기서 하나 추가.
	settingNotifyPublicBaseURL = "notify_public_base_url"
	// settingNotifyDigestMinutes는 요약 모드의 주기(분).
	settingNotifyDigestMinutes = "notify_digest_interval_min"
)

const (
	// notifyTick은 전달 엔진의 폴링 간격. 3초가 이 엔진 실시간성의 상한이며
	// 「취약점 DB 저장」에서 「메시지가 IM 도착」까지의 주된 지연 원인.
	notifyTick = 3 * time.Second
	// notifyLease는 전달을 가져갈 때의 임대 시간. 1회 전달의 최악 시간(notify 패키지 HTTP 클라이언트
	// 타임아웃 15초)보다 확실히 커야 한다. 아니면 같은 행을 두 dispatcher가 동시에 전달한다.
	notifyLease = 3 * time.Minute
	// notifyFanOutPerTick은 라운드당 분배 이벤트 수를 제한해, 채널을 처음 켤 때 과거 적체가 한 번에
	// 전달 작업으로 펼쳐지는 것을 막음.
	notifyFanOutPerTick = 200
	// notifyDefaultDigestMinutes는 요약 주기의 기본값.
	notifyDefaultDigestMinutes = 30
	// notifyUnlimitedBurstPerTick은 채널에 속도 제한이 없을 때의 라운드당 전달 상한.
	// 「채널 무제한 + 스캔으로 취약점 수천 건」이 라운드 루프를 장시간 블록하는 것을 막기 위해 있음.
	notifyUnlimitedBurstPerTick = 50
	// notifyMaxSendsPerChannelPerTick은 채널당 라운드마다 최대 전달 건수.
	//
	// 이 상한은 **임대 시간**에서 거꾸로 계산: 가져올 때 행에 임대(notifyLease = 3분)를 거는데, 라운드에서
	// 직렬 전달 건수가 많아 최악 시간이 임대를 넘으면 뒤의 것이 다 나가기 전에 임대가 만료된다. 단일
	// 프로세스는 상관없지만(Run은 goroutine 하나로 직렬, tick 재진입 없음) **두 프로세스가 같은 DB**를 쓰면
	// 상대가 임대 만료 행을 다시 가져가 중복 전송하고, attempts를 이중 증가시켜 원 프로세스가 전달 중인데
	// 실패로 판정한다.
	//
	// 값: 3분 임대 / 30초 1회 타임아웃 = 6은 **딱 임대를 다 쓰고** 여유 0이라 못 씀. 5로 하면 최악 150초에
	// 30초 여유. 이 관계는 TestNotifyTickBudgetFitsWithinLease가 고정 — notifyLease, notifySendTimeout,
	// 이 값 중 하나만 바꿔도 그 단언이 실패.
	notifyMaxSendsPerChannelPerTick = 5
	// notifySendTimeout은 1회 전달의 타임아웃. 위 상수의 값도 결정하며 둘의 곱이 notifyLease를 넘으면 안 됨
	// (TestNotifyTickBudgetFitsWithinLease 참조).
	notifySendTimeout = 30 * time.Second
)

// notifyBackoff는 실패 재시도의 백오프 순서이며 인덱스는 시도 횟수.
// 3번의 기회(첫 번 포함)가 db.MaxNotifyAttempts에 대응하며 둘은 함께 바꿔야 함.
var notifyBackoff = []time.Duration{
	time.Second,
	5 * time.Second,
	30 * time.Second,
}

// Notifier는 취약점 알림의 전달 엔진.
//
// Scheduler와 나란히 독립 goroutine으로 실행(server.New 참조). 일부러 Scheduler의 tick을 재사용하지 않음:
// 알림의 실시간성 요구(3초)가 트리거의 업무 박자와 다르고, 서로의 실패가 연루되지 않는다 — 알림이 멈춰도
// agent 트리거에 영향 없어야 함.
type Notifier struct {
	s  *Server
	pg *db.DB

	// mu는 buckets를 보호. 채널 수가 적고 경합이 낮아 뮤텍스 하나면 충분하며 더 세분화할 가치가 없음.
	mu      sync.Mutex
	buckets map[int64]*notifyBucket
}

// notifyBucket은 채널 하나의 토큰 버킷.
//
// 「분당 카운트 후 초기화」 슬라이딩 윈도 대신 토큰 버킷을 쓰는 이유: 전자는 경계 효과가 나쁨:
// 창 끝에서 20건, 다음 순간 20건이면 플랫폼 입장에선 1초에 40건이라 속도 제한에 걸린다.
// 토큰 버킷은 일정 속도로 채워져 이런 버스트를 자연히 피함.
type notifyBucket struct {
	tokens   float64
	lastFill time.Time
}

func newNotifier(s *Server) *Notifier {
	return &Notifier{s: s, pg: s.m.pg, buckets: map[int64]*notifyBucket{}}
}

// Run은 ctx가 끝날 때까지 루프. server.New가 한 번 시작.
func (n *Notifier) Run(ctx context.Context) {
	if n.pg == nil {
		return
	}
	t := time.NewTicker(notifyTick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			n.step(ctx)
		}
	}
}

// step은 라운드 하나: 먼저 새 이벤트를 분배하고 만료 작업을 전달.
//
// 어느 단계든 실패하면 로그만 남기고 루프는 안 끊음 — 알림 시스템의 장애가 프로세스 문제로 번지면 안 됨.
// tick은 각각 독립이라 다음 라운드가 자연히 재시도.
func (n *Notifier) step(ctx context.Context) {
	if !n.enabled() {
		return
	}
	if _, _, err := n.pg.FanOutPendingEvents(ctx, notifyFanOutPerTick); err != nil {
		log.Printf("[notify] 이벤트 디스패치 실패: %v", err)
		return
	}
	channels, err := n.pg.ListNotificationChannels(ctx)
	if err != nil {
		log.Printf("[notify] 채널 읽기 실패: %v", err)
		return
	}
	baseURL := n.publicBaseURL()
	for _, ch := range channels {
		if !ch.IsEnabled() {
			continue
		}
		// 토큰 버킷의 계량 단위는 **메시지 건수**(HTTP 요청 수와 같음)이며 취약점 건수가 아니다.
		// 실시간 모드는 둘이 같음(취약점 하나에 메시지 하나). 요약 모드는 배치 전체가 메시지 하나라 토큰 하나만 소비.
		//
		// 두 모드 모두 먼저 토큰 버킷에 묻고 한도만큼 가져온다 — 순서를 바꾸면 안 됨. 아니면 속도 제한에 막힌
		// 전달이 이미 재시도 횟수를 소비한다.
		now := time.Now()
		if ch.Mode == db.NotifyModeDigest {
			tokens, claimLimit := digestTickPlan()
			if n.takeTokens(ch.ID, ch.RatePerMin, tokens, now) <= 0 {
				continue
			}
			n.stepDigest(ctx, ch, claimLimit, baseURL)
			continue
		}
		allow := n.takeTokens(ch.ID, ch.RatePerMin, notifyMaxSendsPerChannelPerTick, now)
		if allow <= 0 {
			continue
		}
		n.stepRealtime(ctx, ch, allow, baseURL)
	}
}

// digestTickPlan은 요약 채널의 이번 라운드 토큰 소비와 배치 크기 상한을 반환.
//
// 두 반환값은 **서로 다른 차원**이며 이것이 함수로 분리한 이유:
//
//   - tokens는 메시지 건수. 취약점 배치 하나가 메시지 하나로 합쳐져 HTTP 요청 한 번이라 항상 1.
//     그래서 rate_per_min은 digest에도 적용(분당 최대 그 수의 요약 메시지).
//   - claimLimit은 배치에 담는 최대 취약점 수. 메모리 상한에만 묶이며 요청 예산과 무관.
//
// 예전에는 rate_per_min을 digest에도 적용하려고 라운드 요청 예산(notifyMaxSendsPerChannelPerTick,
// 임대에서 역산)을 그대로 배치 크기로 넘겼다. 결과: rate_per_min=20인 채널은 3초 tick에 토큰 1개만
// 보충돼 요약 메시지마다 취약점 1개만 담음 — digest가 「요약 문구를 단 실시간 알림」으로 퇴화해 읽는
// 사람은 「최근 30분 신규 취약점 1개」의 연속을 받고 db.MaxDigestBatchSize에 영영 못 닿았다.
//
// 이 증상은 종단 테스트에서 잘 안 드러남(기존 사례는 stepDigest에 충분히 큰 limit를 수동으로 줘 step의
// 한도 계산을 우회)이라 결정을 여기에 모아 TestDigestTickPlanDecouplesBatchSizeFromSendBudget이 고정.
func digestTickPlan() (tokens, claimLimit int) {
	return 1, db.MaxDigestBatchSize
}

// stepRealtime은 채널의 실시간 작업을 가져와 전달. 취약점 하나에 메시지 하나.
func (n *Notifier) stepRealtime(ctx context.Context, ch *db.NotificationChannel, allow int, baseURL string) {
	deliveries, err := n.pg.ClaimRealtimeDeliveries(ctx, ch.ID, allow, notifyLease)
	if err != nil {
		log.Printf("[notify] 실시간 투입 수령 실패 channel=%d: %v", ch.ID, err)
		return
	}
	if len(deliveries) == 0 {
		return
	}
	channel, cfg, ok := n.adapt(ch)
	if !ok {
		_ = n.pg.FailDeliveries(ctx, deliveryIDs(deliveries), fmt.Sprintf("채널 유형 %q이(가) 등록되지 않았습니다", ch.Kind))
		return
	}
	for _, dl := range deliveries {
		msg, err := n.renderSingle(ctx, dl, baseURL)
		if err != nil {
			// 렌더 실패는 로컬 데이터 문제라 재시도해도 안 나음.
			_ = n.pg.FailDeliveries(ctx, []int64{dl.ID}, err.Error())
			continue
		}
		n.send(ctx, channel, cfg, msg, []*db.NotificationDelivery{dl})
	}
}

// stepDigest는 배치가 만료되면 채널의 대기 전달을 메시지 하나로 모아 보냄.
func (n *Notifier) stepDigest(ctx context.Context, ch *db.NotificationChannel, allow int, baseURL string) {
	window := n.digestInterval()
	due, err := n.pg.DigestBatchDue(ctx, ch.ID, window)
	if err != nil {
		log.Printf("[notify] 집계 배치 판단 실패 channel=%d: %v", ch.ID, err)
		return
	}
	if !due {
		return
	}
	deliveries, err := n.pg.ClaimDigestBatch(ctx, ch.ID, allow, notifyLease)
	if err != nil {
		log.Printf("[notify] 집계 배치 수령 실패 channel=%d: %v", ch.ID, err)
		return
	}
	if len(deliveries) == 0 {
		return
	}
	channel, cfg, ok := n.adapt(ch)
	if !ok {
		_ = n.pg.FailDeliveries(ctx, deliveryIDs(deliveries), fmt.Sprintf("채널 유형 %q이(가) 등록되지 않았습니다", ch.Kind))
		return
	}
	msg, included, err := n.renderBatch(ctx, deliveries, baseURL, int(window.Minutes()))
	if err != nil {
		_ = n.pg.FailDeliveries(ctx, deliveryIDs(deliveries), err.Error())
		return
	}
	// 스냅샷이 깨져 메시지에 못 들어간 전달은 명시적으로 실패 처리해야 함. 안 그러면 included 밖에
	// 남아 메시지에도 실패 목록에도 없음 — 전송 성공 때 이들의 상태가 이후의 일괄 표시에서 빠져
	// 영원히 sending에 머물다가 임대 만료로 반복해 가져와진다.
	if skipped := excludeDeliveries(deliveries, included); len(skipped) > 0 {
		reason := "이벤트 스냅샷을 해석할 수 없어 이 취약점을 메시지로 렌더링할 수 없습니다"
		if fErr := n.pg.FailDeliveries(ctx, deliveryIDs(skipped), reason); fErr != nil {
			log.Printf("[notify] 잘못된 스냅샷 투입 표시 실패 channel=%s ids=%v: %v", ch.Kind, deliveryIDs(skipped), fErr)
		}
		log.Printf("[notify] 스냅샷을 해석할 수 없는 투입 %d건 건너뜀 channel=%d", len(skipped), ch.ID)
	}
	// 메시지에 들어간 것만 send에 넘김: included[i]와 msg.Items[i]가 엄격히 대응하며,
	// send는 이 대응으로 「채널이 앞 K건을 담았다고 알림」을 올바른 전달 행에 적용.
	n.send(ctx, channel, cfg, msg, included)
}

// send는 전달하고 결과에 따라 상태를 바꿈.
//
// 같은 배치의 전달(요약 모드는 수십 건 가능)은 전송 결과 하나를 공유: 전달되거나 배치 전체 재시도.
// 건별 재시도 안 함 — 요약 메시지는 하나라 일부만 다시 보내면 배치 의미가 어긋남.
//
// 유일한 예외는 **채널 길이 상한에 의한 분할**: 채널이 실제로 앞 K건만 담았다고 알리면,
// K+1번째부터는 다음 배치로 남겨야지 함께 성공 처리하면 안 됨. 아니면 잘린 취약점이 메시지에도
// 실패 목록에도 없이 완전히 사라진다.
func (n *Notifier) send(ctx context.Context, channel notify.Channel, cfg map[string]any, msg notify.Message, deliveries []*db.NotificationDelivery) {
	// 1회 전달에 상한을 둬 어떤 채널의 멈춤이 이번 라운드의 나머지 채널을 끌고 가지 않게.
	sendCtx, cancel := context.WithTimeout(ctx, notifySendTimeout)
	defer cancel()
	delivered, err := channel.Send(sendCtx, cfg, msg)
	if err == nil && delivered > 0 {
		if delivered > len(deliveries) {
			// 채널이 보고한 건수가 전달 수를 넘을 수는 없음. 정말 일어나면 렌더 계층의 계산 오류이며
			// 전부 전달로 처리하고 문제를 기록. 기록을 어지럽히는 것보다 낫다.
			log.Printf("[notify] 채널이 보고한 송달 건수 %d이(가) 투입 수 %d을(를) 초과 channel=%s, 전부 송달로 처리",
				delivered, len(deliveries), channel.Kind())
			delivered = len(deliveries)
		}
		sent, rest := deliveries[:delivered], deliveries[delivered:]
		if err := n.pg.MarkDeliveriesSent(ctx, deliveryIDs(sent)); err != nil {
			log.Printf("[notify] 송달 완료 표시 실패 channel=%s ids=%v: %v", channel.Kind(), deliveryIDs(sent), err)
		}
		if len(rest) > 0 {
			// 이 메시지가 채널 길이 상한에 도달: 남은 것은 즉시 큐로 되돌려 다음 tick이 이어 보냄.
			// RescheduleDeliveries가 아닌 DeferDeliveries — 실패가 아니라 재시도 예산을 쓰면 안 됨
			// (가져올 때 이미 낙관적으로 +1 했고 거기서 다시 뺀다).
			if err := n.pg.DeferDeliveries(ctx, deliveryIDs(rest),
				fmt.Sprintf("이 메시지가 채널 길이 상한에 도달해 앞 %d건만 송달하고 나머지는 다음 배치로 남김", delivered)); err != nil {
				log.Printf("[notify] 분할 연속 발송 큐 등록 실패 channel=%s ids=%v: %v", channel.Kind(), deliveryIDs(rest), err)
			}
		}
		return
	}
	if err == nil {
		// 채널이 오류도 안 내고 몇 건 전달했는지도 안 알림. 실패로 처리(백오프)해
		// 이 전달이 반복해 가져와지며 표시는 영영 안 되는 것을 피함.
		err = fmt.Errorf("채널이 송달 건수를 보고하지 않음(delivered=%d)", delivered)
	}

	// 실패 처리를 **건별**로 결정하고 배치 전체의 최대 시도 횟수로 판단하지 않음.
	//
	// 예전에는 `if maxAttempts(deliveries) >= MaxNotifyAttempts`로 배치 전체를 사망 판정했는데 배치 안의
	// 시도 횟수가 다르다: 두 번 재시도한 옛 전달(attempts=2)이 같은 배치의 새 전달(attempts=1)까지 failed로
	// 끌고 가 — 새 취약점이 재시도 한 번 못 쓰고 영구 유실. 「옛 행이 새 행을 끌어내리지 않게」와 정반대.
	permanent := notify.IsPermanent(err)
	var failIDs, exhaustedIDs []int64
	byDelay := map[time.Duration][]int64{}
	for _, dl := range deliveries {
		switch {
		case permanent:
			failIDs = append(failIDs, dl.ID)
		case dl.Attempts >= db.MaxNotifyAttempts:
			exhaustedIDs = append(exhaustedIDs, dl.ID)
		default:
			delay := notifyBackoff[min(dl.Attempts, len(notifyBackoff)-1)]
			byDelay[delay] = append(byDelay[delay], dl.ID)
		}
	}

	if len(failIDs) > 0 {
		if fErr := n.pg.FailDeliveries(ctx, failIDs, err.Error()); fErr != nil {
			log.Printf("[notify] 실패 상태 표시 오류 channel=%s ids=%v: %v", channel.Kind(), failIDs, fErr)
		}
	}
	if len(exhaustedIDs) > 0 {
		reason := fmt.Sprintf("%d회 재시도 후에도 실패: %s", db.MaxNotifyAttempts, err)
		if fErr := n.pg.FailDeliveries(ctx, exhaustedIDs, reason); fErr != nil {
			log.Printf("[notify] 실패 상태 표시 오류 channel=%s ids=%v: %v", channel.Kind(), exhaustedIDs, fErr)
		}
	}
	// 지연 값으로 묶어 재배치: 백오프가 3단계뿐이라 그룹 수가 자연히 적어 건마다 UPDATE를 따로 보낼 필요 없음
	// (500건 배치가 500번 왕복하게 됨).
	for delay, group := range byDelay {
		if rErr := n.pg.RescheduleDeliveries(ctx, group, delay, err.Error()); rErr != nil {
			log.Printf("[notify] 투입 재배치 실패 channel=%s ids=%v: %v", channel.Kind(), group, rErr)
		}
	}
	if len(failIDs)+len(exhaustedIDs) > 0 {
		log.Printf("[notify] 투입 실패 channel=%d kind=%s 영구 실패=%d 재시도 소진=%d 재시도 대기=%d: %s",
			deliveries[0].ChannelID, channel.Kind(), len(failIDs), len(exhaustedIDs), len(byDelay), err)
	}
}

// excludeDeliveries는 all 중 keep에 없는 것을 반환(포인터 동일성 비교).
// 「메시지에 못 들어간」 전달을 찾는 용도 — 명시적으로 처리해야 하며 회색 지대에 남기면 안 됨.
func excludeDeliveries(all, keep []*db.NotificationDelivery) []*db.NotificationDelivery {
	inKeep := make(map[*db.NotificationDelivery]bool, len(keep))
	for _, dl := range keep {
		inKeep[dl] = true
	}
	var out []*db.NotificationDelivery
	for _, dl := range all {
		if !inKeep[dl] {
			out = append(out, dl)
		}
	}
	return out
}

// adapt는 채널 구현을 가져와 설정을 해석.
// ok=false는 유형이 미등록이며 무한 재시도 대신 바로 실패 처리해야 함.
func (n *Notifier) adapt(ch *db.NotificationChannel) (notify.Channel, map[string]any, bool) {
	channel, ok := notify.Get(ch.Kind)
	if !ok {
		return nil, nil, false
	}
	var cfg map[string]any
	if len(ch.Config) > 0 {
		// 설정 해석 실패 시 빈 map: 채널 자체의 Validate가 「어느 필드가 빠졌는지」를 알려주며
		// JSON 해석 오류보다 사용자 수정에 도움이 된다.
		_ = json.Unmarshal(ch.Config, &cfg)
	}
	if cfg == nil {
		cfg = map[string]any{}
	}
	return channel, cfg, true
}

// renderSingle은 취약점 하나의 메시지를 렌더.
func (n *Notifier) renderSingle(ctx context.Context, dl *db.NotificationDelivery, baseURL string) (notify.Message, error) {
	snap, err := parseSnapshot(dl)
	if err != nil {
		return notify.Message{}, err
	}
	item, err := n.itemFor(ctx, snap, baseURL)
	if err != nil {
		return notify.Message{}, err
	}
	return notify.Message{Items: []notify.Item{item}, HomeURL: baseURL}, nil
}

// renderBatch는 요약 메시지를 렌더. 스냅샷을 하나씩 해석 — 하나가 깨지면 그것만 건너뛰고
// 배치 전체를 끌고 가지 않음.
//
// 반환값 included와 msg.Items는 **엄격히 1:1**(i번째 전달 ↔ i번째 항목).
// 이 대응은 필수 요건: 호출 측은 「채널이 앞 K건 담았다고 알림」으로 앞 K개 전달을 전달 완료로 표시한다.
// 깨진 스냅샷을 건너뛰면서 included에서 빼지 않으면 인덱스가 어긋나 — 실패해야 할 깨진 항목이 전달로
// 표시되고 정상 항목이 미전달로 오판된다. 깨진 것은 호출 측이 명시적으로 실패 표시(stepDigest 참조).
func (n *Notifier) renderBatch(ctx context.Context, deliveries []*db.NotificationDelivery, baseURL string, windowMinutes int) (notify.Message, []*db.NotificationDelivery, error) {
	items := make([]notify.Item, 0, len(deliveries))
	included := make([]*db.NotificationDelivery, 0, len(deliveries))
	for _, dl := range deliveries {
		snap, err := parseSnapshot(dl)
		if err != nil {
			// 깨진 스냅샷은 메시지에도 included에도 안 들어감 — 처리는 호출 측 책임
			// (「전달됨」에 섞어 넘기지 않고 명시적으로 실패 표시).
			log.Printf("[notify] 집계 배치에서 해석할 수 없는 스냅샷 건너뜀 delivery=%d: %v", dl.ID, err)
			continue
		}
		item, err := n.itemFor(ctx, snap, baseURL)
		if err != nil {
			return notify.Message{}, nil, err
		}
		items = append(items, item)
		included = append(included, dl)
	}
	if len(items) == 0 {
		return notify.Message{}, nil, fmt.Errorf("집계 배치 %d건 투입이 모두 해석 불가", len(deliveries))
	}
	return notify.Message{
		Items:         items,
		Batch:         true,
		WindowMinutes: windowMinutes,
		HomeURL:       baseURL,
	}, included, nil
}

// itemFor는 이벤트 스냅샷을 알릴 항목으로 렌더하며 자산 이름과 상세 링크도 해석.
func (n *Notifier) itemFor(ctx context.Context, snap notify.Snapshot, baseURL string) (notify.Item, error) {
	assets, err := n.pg.NotificationAssetNames(ctx, snap.AssetIDs)
	if err != nil {
		// 자산 이름 해석 실패가 알림을 막으면 안 됨: 이름을 못 읽는 것이 알림을 못 받는 것보다 훨씬 가벼움.
		// 메시지에서 자산 줄 하나가 빠질 뿐.
		log.Printf("[notify] 자산 이름 해석 실패 finding=%d: %v", snap.FindingID, err)
	}
	item := notify.Item{
		FindingID:  snap.FindingID,
		Name:       snap.Name,
		VulnClass:  snap.VulnClass,
		Severity:   snap.Severity,
		Summary:    snap.Summary,
		Assets:     assets,
		FromStatus: snap.FromStatus,
		ToStatus:   snap.ToStatus,
	}
	if baseURL != "" {
		// 상세 페이지 라우트는 web/src/app/(main)/function/findings/detail/page.tsx 참조.
		// query 인자 id에서 취약점 id를 읽음.
		item.DetailURL = fmt.Sprintf("%s/function/findings/detail?id=%d", baseURL, snap.FindingID)
	}
	return item, nil
}

// takeTokens는 채널 토큰 버킷에서 **최대 want개**를 가져가 실제 수를 반환.
//
// 토큰 하나 = 메시지 하나(HTTP 요청 한 번). 실시간 모드는 호출 측이 원하는 수만큼,
// 요약 모드는 배치 전체가 메시지 하나라 1을 넘김.
//
// 버킷 용량은 채널의 분당 상한이며 일정 속도로 보충. ratePerMin<=0은 제한 없음이며
// 유한하지만 충분히 큰 값을 반환해 라운드 루프가 무한 적체에 끌리지 않게.
//
// want 상한은 필수: 없으면 버킷을 통째로 비울 수밖에 없는데, 호출 측도 라운드 상한이 있어
// 더 가져간 토큰은 못 쓰고 다음 보충 전에 사라짐 — 모아 둔 버스트 용량에 영영 못 닿고
// 「이번 라운드에 대기 전달이 전혀 없어도」 똑같이 차감된다.
func (n *Notifier) takeTokens(channelID int64, ratePerMin, want int, now time.Time) int {
	if want <= 0 {
		return 0
	}
	if ratePerMin <= 0 {
		return min(want, notifyUnlimitedBurstPerTick)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	b := n.buckets[channelID]
	if b == nil {
		b = &notifyBucket{tokens: float64(ratePerMin), lastFill: now}
		n.buckets[channelID] = b
	}
	// 경과한 실제 시간만큼 보충, 속도는 초당 ratePerMin/60.
	if elapsed := now.Sub(b.lastFill).Seconds(); elapsed > 0 {
		b.tokens = minF(float64(ratePerMin), b.tokens+elapsed*float64(ratePerMin)/60)
		b.lastFill = now
	}
	// 아주 작은 epsilon을 더하고 정수화: 토큰 수는 부동소수점 누적이라 두 번에 나눠 채우면
	// 0.5 + 0.5가 0.9999999999가 되어 int()가 0으로 잘라 — 수학상 가득 찬 버킷에서 토큰을 못 꺼냄.
	// 1e-9는 토큰 하나보다 훨씬 작아 진짜 부족분은 통과 안 시킴.
	take := min(int(b.tokens+1e-9), want)
	if take <= 0 {
		return 0
	}
	b.tokens -= float64(take)
	return take
}

// enabled는 총 스위치를 읽음.
func (n *Notifier) enabled() bool {
	return n.pg.GetBool(settingNotifyEnabled, true)
}

// publicBaseURL은 링크용 외부 주소를 반환(끝 슬래시 제거).
func (n *Notifier) publicBaseURL() string {
	v, ok, err := n.pg.GetSetting(settingNotifyPublicBaseURL)
	if err != nil || !ok {
		return ""
	}
	return trimTrailingSlash(v)
}

// digestInterval은 요약 주기를 반환하며 불법이거나 미설정이면 기본값.
func (n *Notifier) digestInterval() time.Duration {
	v, ok, err := n.pg.GetSetting(settingNotifyDigestMinutes)
	if err != nil || !ok {
		return time.Duration(notifyDefaultDigestMinutes) * time.Minute
	}
	m := 0
	if _, err := fmt.Sscanf(v, "%d", &m); err != nil || m <= 0 {
		return time.Duration(notifyDefaultDigestMinutes) * time.Minute
	}
	return time.Duration(m) * time.Minute
}

// parseSnapshot은 전달에 대응하는 이벤트의 스냅샷을 해석.
func parseSnapshot(dl *db.NotificationDelivery) (notify.Snapshot, error) {
	var snap notify.Snapshot
	if len(dl.Snapshot) == 0 {
		return snap, fmt.Errorf("투입 %d의 이벤트 스냅샷이 비어 있음", dl.ID)
	}
	if err := json.Unmarshal(dl.Snapshot, &snap); err != nil {
		return snap, fmt.Errorf("투입 %d의 이벤트 스냅샷 해석 실패: %w", dl.ID, err)
	}
	if snap.Kind == "" {
		// 이벤트 유형은 이벤트 행 기준. 스냅샷 안의 것은 옛 버전이 썼을 수 있음.
		snap.Kind = dl.EventKind
	}
	return snap, nil
}

func deliveryIDs(deliveries []*db.NotificationDelivery) []int64 {
	out := make([]int64, 0, len(deliveries))
	for _, dl := range deliveries {
		out = append(out, dl.ID)
	}
	return out
}

func trimTrailingSlash(s string) string {
	for len(s) > 0 && s[len(s)-1] == '/' {
		s = s[:len(s)-1]
	}
	return s
}

func minF(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}
