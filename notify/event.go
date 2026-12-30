package notify

// Snapshot은 notification_events.snapshot JSONB 열의 계약이다. 쓰는 쪽은 db 계층의 취약점 저장
// 트랜잭션, 읽는 쪽은 server 계층의 전달 엔진과 필터 매칭이다. 「알림 영역」의 페이로드라 이 패키지에
// 정의하며, db는 직렬화만 하고 필드 의미를 모른다.
//
// 취약점 필드를 중복 저장하고 렌더 때 다시 조회하지 않는 이유: 취약점은 나중에 이름/등급/상태가
// 바뀌는데 알림 내용은 **발생 당시**의 결론을 담아야 한다 — 다시 조회하면 「나중에 low로 바뀜」 같은
// 위험한 오도가 생긴다. 또한 fan-out과 렌더가 findings/tasks/assets 세 테이블을 JOIN할 필요가 없다.
type Snapshot struct {
	// 이벤트 유형: finding_created / finding_status_changed
	Kind      string  `json:"kind"`
	FindingID int64   `json:"finding_id"`
	TaskID    int64   `json:"task_id"`
	VulnClass string  `json:"vulnclass"`
	Name      string  `json:"name"`
	Severity  string  `json:"severity"`
	Summary   string  `json:"summary"`
	AssetIDs  []int64 `json:"asset_ids"`
	// kind=finding_status_changed일 때만 비어 있지 않다.
	FromStatus string `json:"from_status,omitempty"`
	ToStatus   string `json:"to_status,omitempty"`
}

// Item은 알릴 취약점 하나이며 채널이 렌더한다.
type Item struct {
	FindingID int64
	Name      string
	VulnClass string
	Severity  string
	Summary   string
	// Assets는 해석한 자산 표시 이름(도메인/IP 등). server 계층이 채운다 —
	// 이 패키지는 DB를 건드리지 않아 이름을 못 얻는다.
	Assets []string
	// DetailURL은 취약점 상세 링크. 비면 public_base_url 미설정이며 렌더 때 생략.
	DetailURL string
	// 상태 변경 이벤트 전용. 둘 다 비어 있지 않으면 「처리 대기 → 수정됨」으로 렌더.
	FromStatus string
	ToStatus   string
}

// IsStatusChange는 이 항목이 상태 변경 이벤트인지 알려준다.
func (i Item) IsStatusChange() bool { return i.FromStatus != "" || i.ToStatus != "" }

// Title은 항목의 표시 제목: 사람이 붙인 name 우선, 없으면 취약점 유형 vulnclass,
// 둘 다 비면 자리표시자 — 빈 제목은 절대 출력하지 않는다.
func (i Item) Title() string {
	if i.Name != "" {
		return i.Name
	}
	if i.VulnClass != "" {
		return i.VulnClass
	}
	return "(이름 없는 취약점)"
}

// Message는 채널 발송 한 번의 전체 내용이다.
type Message struct {
	// 단일 알림은 길이 1, 요약 알림(digest)은 배치 전체.
	// 빈 슬라이스는 불법이며 호출 측이 최소 1건을 보장해야 한다.
	Items []Item
	// Batch=true면 요약 메시지로 렌더(제목 교체, 시간 창과 건수 포함).
	Batch bool
	// WindowMinutes는 요약 주기(분)이며 Batch=true일 때 문구 「최근 N분」에만 쓴다.
	// 렌더 때 time.Since를 계산하지 않고 설정에서 명시 전달하는 것은 의도적이다: 렌더가 결정적이어야
	// 테스트하기 좋다.
	WindowMinutes int
	// HomeURL은 플랫폼 패널 주소(전역 public_base_url). 비면 패널 입구를 넣지 않는다.
	HomeURL string
}
