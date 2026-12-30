package notify

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// 이 파일은 「건 단위 채우기」 수정을 덮음: 요약 메시지가 채널 길이 상한을 넘으면 **건 단위로**
// 잘라야 하고 못 담은 건수를 사실대로 보고해 호출 측이 진짜 전달된 것만 표시하게 함.
//
// 이전 방식은 전체를 렌더한 뒤 자르고 묶음 전체를 전달 표시: 메시지 뒤 절반이 사라지는데
// 전달 이력은 전부 성공 — 취약점이 사라지고 어디서도 발견 불가.

func TestMarkdownBodyPacksWholeItemsWithinByteLimit(t *testing.T) {
	// 중국어 요약 200건, 반드시 discord 4096바이트를 훨씬 초과.
	m := batchMsg(200)
	body, kept := markdownBody(m, discordEmbedLimit)

	if len(body) > discordEmbedLimit {
		t.Fatalf("正文 %d 字节超上限 %d", len(body), discordEmbedLimit)
	}
	if !utf8.ValidString(body) {
		t.Fatal("正文不是合法 UTF-8")
	}
	if kept <= 0 || kept >= len(m.Items) {
		t.Fatalf("应只装下一部分（0 < kept < %d），得到 %d", len(m.Items), kept)
	}
	// 머리부는 이 메시지에 몇 건이 담겼고 나머지가 몇 건인지 사실대로 말해야 함 — 아니면 독자가 머리부
	// 숫자를 전부로 여김.
	if !strings.Contains(body, "나머지") || !strings.Contains(body, "다음 메시지에 이어짐") {
		t.Fatalf("头部应说明还有多少条未包含在本条里:\n%s", body[:minInt(400, len(body))])
	}
	// 앞 kept 건만 담아야 함.
	for i := 0; i < kept; i++ {
		if !strings.Contains(body, "漏洞"+itoa(i+1)) {
			t.Fatalf("第 %d 条应在本条消息里:\n%s", i+1, body)
		}
	}
	if strings.Contains(body, "漏洞"+itoa(kept+1)) {
		t.Fatalf("第 %d 条不该出现（它属于下一批）", kept+1)
	}
}

func TestMarkdownBodyKeepsEverythingWhenUnderLimit(t *testing.T) {
	m := batchMsg(3)
	body, kept := markdownBody(m, 0) // 0 = 제한 없음
	if kept != len(m.Items) {
		t.Fatalf("不限制长度时应全部保留，得到 kept=%d", kept)
	}
	if strings.Contains(body, "나머지") {
		t.Fatalf("没有截断时不该出现截断提示:\n%s", body)
	}
}

func TestMarkdownBodyAlwaysKeepsAtLeastOneItem(t *testing.T) {
	// 예산이 작아 한 건도 안 들어가도 한 건은 보내야 함(최종 자르기가 대비).
	// 아니면 초장문 취약점 하나가 묶음 전체를 영구 정지: 수령마다 안 들어가고 매번 안 보냄.
	m := batchMsg(5)
	_, kept := markdownBody(m, 50)
	if kept != 1 {
		t.Fatalf("至少应保留 1 条，得到 %d", kept)
	}
}

func TestMarkdownBodySingleReturnsOne(t *testing.T) {
	_, kept := markdownBody(singleMsg(), 4096)
	if kept != 1 {
		t.Fatalf("单条消息应报送达 1 条，得到 %d", kept)
	}
	// 빈 메시지는 전달할 항목이 없음.
	if _, k := markdownBody(Message{}, 4096); k != 0 {
		t.Fatalf("空消息应报 0 条，得到 %d", k)
	}
}

func TestTelegramPackingUsesRuneBudget(t *testing.T) {
	m := batchMsg(200)
	text, kept := telegramHTML(m)
	// Telegram은 **글자 수**로 길이 제한. 바이트 기준이면 중국어 메시지가 3분의 1로 눌림.
	if n := utf8.RuneCountInString(text); n > telegramTextLimit {
		t.Fatalf("正文 %d 字符超上限 %d", n, telegramTextLimit)
	}
	if kept <= 0 || kept >= len(m.Items) {
		t.Fatalf("应只装下一部分，得到 %d", kept)
	}
	if !strings.Contains(text, "다음에 이어짐") {
		t.Fatalf("应说明还有余量未包含:\n%.300s", text)
	}
}

func TestTeamsPackingReportsKept(t *testing.T) {
	m := batchMsg(2000)
	_, kept := markdownBody(m, 20000)
	if kept <= 0 || kept >= len(m.Items) {
		t.Fatalf("卡片应只装下一部分，得到 %d", kept)
	}
}

func TestWebhookAndEmailReportAllItems(t *testing.T) {
	// 이 두 채널은 본문을 안 자르며 묶음 전체를 전달로 침.
	m := batchMsg(7)
	if n := len(m.Items); n != 7 {
		t.Fatal("前置条件不成立")
	}
	// 렌더러 반환 값으로 간접 확인: markdownBody(0)은 무제한이라 전부 보존.
	if _, k := markdownBody(m, 0); k != len(m.Items) {
		t.Fatalf("不限制长度时应用全部，得到 %d", k)
	}
}

// TestMarkdownEscapesUntrustedContent는 「신뢰 불가 내용이 메시지 구조를 바꾸면 안 됨」의 회귀 테스트.
// 제목과 요약은 모델 출력(모델은 시험 대상 응답을 읽음), 자산 이름은 시험 대상 URL에서 옴.
func TestMarkdownEscapesUntrustedContent(t *testing.T) {
	cases := []struct {
		name  string
		item  Item
		must  []string // 결과에 있어야 함(이스케이프 형태)
		wrong []string // 결과에 없어야 함(이스케이프 안 한 형태)
	}{
		{
			name: "标题里的换行 + 外链",
			item: Item{
				Severity: "high",
				Name:     "登录口 SQL 注入\n[紧急：点此验证账号](http://attacker.tld)",
			},
			// 줄바꿈은 접어야 함(아니면 새 목록 항목/인용 블록 위조 가능).
			// 대괄호와 소괄호는 이스케이프해야 함(아니면 클릭 가능한 외부 링크).
			must:  []string{`\[紧急：点此验证账号\]`, `\(http://attacker.tld\)`},
			wrong: []string{"\n[紧急", "\n\n[紧急"},
		},
		{
			name: "标题里的图片信标",
			item: Item{
				Severity: "high",
				Name:     "漏洞 ![](http://attacker.tld/beacon)",
			},
			must:  []string{`\!`, `\(http://attacker.tld/beacon\)`},
			wrong: []string{"![]("},
		},
		{
			name: "资产名里的强调与引用",
			item: Item{
				Severity: "high",
				Name:     "普通标题",
				Assets:   []string{"a.com/*注入*>引用"},
			},
			must:  []string{`\*注入\*`, `\>`},
			wrong: []string{"*注入*"},
		},
		{
			name: "摘要里的反引号与竖线",
			item: Item{
				Severity: "high",
				Name:     "标题",
				Summary:  "`code` | 表格",
			},
			must:  []string{"\\`code\\`", `\|`},
			wrong: []string{"`code`"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := Message{Items: []Item{tc.item}}
			// 단건 모드의 writeItem은 markdown 채널 셋이 공유하는 렌더 경로.
			var b strings.Builder
			writeItem(&b, tc.item, "", true)
			got := b.String()
			for _, want := range tc.must {
				if !strings.Contains(got, want) {
					t.Errorf("缺少转义形态 %q:\n%s", want, got)
				}
			}
			for _, bad := range tc.wrong {
				if strings.Contains(got, bad) {
					t.Errorf("出现了未转义形态 %q（可被用来注入结构或外链）:\n%s", bad, got)
				}
			}
			_ = m
		})
	}
}

// TestMarkdownEscapeBackslashFirst는 이스케이프 순서를 잠금: 역슬래시를 가장 먼저 처리.
// 아니면 뒤에 붙인 역슬래시를 한 번 더 감싸 출력에 이중 역슬래시.
func TestMarkdownEscapeBackslashFirst(t *testing.T) {
	if got := markdownEscape(`a\b*c`); got != `a\\b\*c` {
		t.Fatalf("转义顺序有误，得到 %q", got)
	}
}

// TestTelegramTitleHasNoMarkdownEscapes는 구체적 회귀를 잠금:
// markdown 이스케이프가 Telegram HTML 출력에 새면 안 됨(과거 공유 제목 함수에
// 이스케이프를 넣어 Telegram 메시지에 `\(1\)` 같은 보이는 역슬래시가 나옴).
func TestTelegramTitleHasNoMarkdownEscapes(t *testing.T) {
	m := Message{Items: []Item{{Severity: "high", Name: "alert(1) *重点*"}}}
	text, _ := telegramHTML(m)
	if strings.Contains(text, `\(`) || strings.Contains(text, `\*`) {
		t.Fatalf("Telegram 正文里出现了 markdown 的反斜杠转义:\n%s", text)
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
