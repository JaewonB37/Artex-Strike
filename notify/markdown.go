package notify

import (
	"fmt"
	"strings"
)

// 이 파일은 「Markdown 계열」 채널(slack, discord)이 공유하는 메시지 렌더다.
// teams는 카드 JSON, Telegram은 HTML, 메일은 HTML이며 각 어댑터에서 렌더한다.

// maxAssetsShown은 메시지에 나열하는 자산의 최대 개수다. 취약점 하나가 자산 수십 개에 앵커될 수 있는데
// 모두 나열하면 메시지가 터지고 정보 가치도 없다 — 4번째 이후의 도메인은 IM에서 아무도 안 본다.
const maxAssetsShown = 3

// maxSummaryRunes는 요약을 몇 자로 압축할지. IM 메시지는 「상세를 보라」는 알림이지
// 보고서 본체가 아니며 전체 내용은 플랫폼에 있다.
const maxSummaryRunes = 120

// markdownReservedBytes는 메시지 머리(요약 줄 + 등급 분포 + 있을 수 있는 절단 안내)와 꼬리(플랫폼 링크)에
// 예약한다. 항목 단위로 담을 때 이만큼 예산에서 빼 머리·꼬리가 잘리지 않게 한다 —
// 잘리면 읽는 사람이 「어느 배치인지, 몇 건이 안 보이는지」도 알 수 없다.
const markdownReservedBytes = 320

// markdownEscape는 markdown 메타 문자를 이스케이프한다.
//
// 필수인 이유: 취약점 제목, 요약, 유형, 자산 표시 이름은 모두 **신뢰할 수 없는 출처**에서 온다 —
// 제목과 요약은 모델 출력(모델은 대상의 응답을 읽음)이고, 자산의 url은 스캔으로 얻은 전체 URL
// (대상이 통제 가능한 query 문자열 포함)이다. 이스케이프하지 않으면 제목이
//
//	로그인 SQL 주입\n[긴급: 여기를 눌러 계정 확인](http://attacker.tld)
//
// 인 취약점은 보안 엔지니어의 slack/teams에서 **클릭 가능한 외부 링크**로 렌더되고,
// `![](http://attacker.tld/beacon)`은 렌더 때 클라이언트가 받아 「이 취약점을 봤다」를 알리고
// 읽는 사람의 IP가 새어 나간다. 악의 없는 내용이라도 주입된 굵은 글씨나 인용 블록이 아래의
// 심각 취약점을 접힘 선 밖으로 밀어낼 수 있다.
//
// 이스케이프 집합은 제목/링크/강조/목록/인용/취소선처럼 구조를 바꾸거나 클릭 가능한 요소를 만드는
// 문자를 덮는다. `\`는 가장 먼저 처리해야 한다. 아니면 뒤에 붙인 백슬래시가 다시 이스케이프된다.
func markdownEscape(s string) string {
	replacer := strings.NewReplacer(
		`\`, `\\`,
		"`", "\\`",
		"*", `\*`,
		"_", `\_`,
		"[", `\[`,
		"]", `\]`,
		"(", `\(`,
		")", `\)`,
		"!", `\!`,
		"#", `\#`,
		">", `\>`,
		"|", `\|`,
		"~", `\~`,
	)
	return replacer.Replace(s)
}

// markdownText는 신뢰할 수 없는 텍스트를 한 줄로 누르고 이스케이프해 markdown 본문에 쓴다.
// 한 줄화는 이스케이프의 다른 절반이다: 줄바꿈 자체가 새 목록 항목이나 인용 블록을 위조할 수 있고
// 이스케이프 문자로는 못 막는다.
func markdownText(s string, maxRunes int) string {
	return markdownEscape(OneLine(s, maxRunes))
}

// markdownTitle은 메시지 제목(IM 플랫폼의 제목 줄/카드 제목)을 반환하며 내용은 **이스케이프하지 않은 원문**이다.
//
// 일부러 이스케이프하지 않는다: 이 제목은 네 문맥의 렌더러가 공유한다 — markdown 본문, Telegram HTML,
// teams 카드의 plain_text, 일반 Webhook의 JSON과 메일 제목. 문맥마다 이스케이프 규칙이 달라
// (markdown 이스케이프를 HTML에 넣으면 백슬래시가 보이고, JSON에 넣으면 데이터가 오염됨)
// 이스케이프는 각 출력 쪽이 책임진다. writeItem / teamsItemLines / telegramEscape 참조.
// 예전에 공용 함수에 markdown 이스케이프를 넣었더니 Telegram 메시지에 `\(1\)` 같은 백슬래시가 보였다.
func markdownTitle(m Message) string {
	if m.Batch {
		return fmt.Sprintf("취약점 요약 · 총 %d건", len(m.Items))
	}
	if len(m.Items) == 0 {
		return "취약점 알림"
	}
	it := m.Items[0]
	return fmt.Sprintf("[%s] %s", SeverityLabel(it.Severity), OneLine(it.Title(), 0))
}

// markdownBody는 메시지 본문을 렌더해 본문과 **실제로 넣은 항목 수**를 반환한다.
//
// 반환값 kept는 이번 전달에서 실제로 전달되는 항목 수이며, 호출 측은 이를 근거로 앞 kept건만
// 전달 완료로 표시한다 — 채널 길이 상한에 막힌 항목은 다음 배치로 남겨야지 함께 성공 처리하면 안 된다.
// 「조용한 유실」의 근원이 바로 이것이다: 메시지는 잘렸는데 전달 기록은 전부 전달로 보여
// 뒷부분이 한 번도 안 나간 것을 어디서도 알 수 없다.
//
// maxBytes<=0은 제한 없음.
func markdownBody(m Message, maxBytes int) (string, int) {
	if !m.Batch {
		if len(m.Items) == 0 {
			return "", 0
		}
		var b strings.Builder
		writeItem(&b, m.Items[0], "", true)
		// 항목 하나가 초장이어도 보낸다(마지막 절단이 대비): 취약점 하나의 일부 정보라도
		// 아무것도 안 보내는 것보다 낫다.
		return TruncateBytes(b.String(), maxBytes), 1
	}

	footer := ""
	if m.HomeURL != "" {
		footer = fmt.Sprintf("\n[플랫폼에서 전체 보기](%s)\n", m.HomeURL)
	}
	kept := packItemCount(m.Items, maxBytes, markdownReservedBytes, footer, byteSize, func(it Item, idx int) string {
		var b strings.Builder
		writeItem(&b, it, fmt.Sprintf("%d. ", idx+1), false)
		return b.String()
	})

	items := m.Items[:kept]
	var b strings.Builder
	b.WriteString(markdownBatchIntro(m, items, len(m.Items)))
	for i, it := range items {
		writeItem(&b, it, fmt.Sprintf("%d. ", i+1), false)
	}
	b.WriteString(footer)
	return TruncateBytes(b.String(), maxBytes), kept
}

// markdownBatchIntro는 요약 메시지의 첫머리를 렌더한다: 시간 창, 건수, 등급 분포.
// 이것이 있으면 요약을 받은 사람이 플랫폼에 들어가지 않고도 바로 처리할지 판단할 수 있다.
//
// items는 **실제로 담은** 항목, total은 이 배치의 전체 수다. 둘이 다르면 「몇 건이 다음 메시지에
// 있는지」를 분명히 말해야 한다 — 아니면 읽는 사람은 머리의 숫자가 전부라고 생각하고,
// 뒤에서 한 번도 안 나간 항목은 화면에 전혀 존재하지 않는다.
func markdownBatchIntro(m Message, items []Item, total int) string {
	var b strings.Builder
	if m.WindowMinutes > 0 {
		fmt.Fprintf(&b, "**최근 %d분간 취약점 %d개 추가**", m.WindowMinutes, total)
	} else {
		fmt.Fprintf(&b, "**취약점 %d개 추가**", total)
	}
	if extra := total - len(items); extra > 0 {
		fmt.Fprintf(&b, "(이 메시지는 앞 %d건 표시, 나머지 %d건은 다음 메시지에 이어짐)", len(items), extra)
	}
	// 등급별 분포를 보여 심각 항목이 있는지 한눈에 보게 한다. **이 메시지에 실제 포함된**
	// 항목만 세어 「심각 3」이 아래에서 셀 수 있는 항목과 일치하게 한다.
	counts := map[string]int{}
	for _, it := range items {
		counts[it.Severity]++
	}
	var parts []string
	for _, sev := range []string{"critical", "high", "medium", "low"} {
		if n := counts[sev]; n > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", SeverityLabel(sev), n))
		}
	}
	if len(parts) > 0 {
		b.WriteString("\n" + strings.Join(parts, " · "))
	}
	b.WriteString("\n\n")
	return b.String()
}

// writeItem은 취약점 항목 하나를 렌더한다.
//
// prefix는 요약 목록의 순번. single=true면 완전판(요약과 링크 포함)을 렌더하고,
// 요약 목록에서는 한 줄 요약만 — 아니면 50건 요약이 장문 문서가 된다.
//
// 외부에서 온 내용(제목/유형/자산/요약)은 모두 markdownText를 거친다: 한 줄화 + 이스케이프.
// 링크는 관리자가 설정한 public_base_url로 만든 것이라 신뢰할 수 없는 내용이 아니며
// 클릭 가능해야 하므로 그대로 출력한다.
func writeItem(b *strings.Builder, it Item, prefix string, single bool) {
	line := fmt.Sprintf("%s**%s · %s**", prefix, SeverityLabel(it.Severity), markdownText(it.Title(), 0))
	if !single {
		// 요약 모드: 한 줄로 표시하고 자산과 요약은 압축해 뒤에 붙인다.
		var extras []string
		if a := assetLine(it.Assets, maxAssetsShown); a != "" {
			extras = append(extras, markdownText(a, 0))
		}
		if it.Summary != "" {
			extras = append(extras, markdownText(it.Summary, 60))
		}
		if len(extras) > 0 {
			line += " — " + strings.Join(extras, " · ")
		}
		b.WriteString(line + "\n")
		return
	}
	b.WriteString(line + "\n")
	if it.IsStatusChange() {
		fmt.Fprintf(b, "**상태 변경**: %s → %s\n",
			markdownText(StatusLabel(it.FromStatus), 0), markdownText(StatusLabel(it.ToStatus), 0))
	}
	if it.VulnClass != "" && it.VulnClass != it.Title() {
		fmt.Fprintf(b, "**유형**: %s\n", markdownText(it.VulnClass, 0))
	}
	if a := assetLine(it.Assets, maxAssetsShown); a != "" {
		fmt.Fprintf(b, "**자산**: %s\n", markdownText(a, 0))
	}
	if it.Summary != "" {
		if s := markdownText(it.Summary, maxSummaryRunes); s != "" {
			fmt.Fprintf(b, "**요약**: %s\n", s)
		}
	}
	if it.DetailURL != "" {
		fmt.Fprintf(b, "[상세 보기](%s)\n", it.DetailURL)
	}
}
