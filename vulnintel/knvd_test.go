package vulnintel

import (
	"strings"
	"testing"
)

func TestParseKNVDRSS(t *testing.T) {
	sample := `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0">
  <channel>
    <title>보안취약점 정보포털</title>
    <item>
      <title>KVE-2025-0123 | 국내 그룹웨어 SQL 인젝션 취약점</title>
      <link>https://knvd.krcert.or.kr/info/vuln/public/detail?id=abc123</link>
      <description>□ 개요&lt;br&gt;o 국내 그룹웨어 인증 우회 및 SQLi 취약점(KVE-2025-0123, CVE-2025-99999)&lt;br&gt;</description>
      <pubDate>Tue, 15 Dec 2026 06:53:37 GMT</pubDate>
    </item>
    <item>
      <title>CVE-2026-76146 | 지니언스 Genian SSL PNS 운영체제 명령어 삽입</title>
      <link>https://knvd.krcert.or.kr/info/vuln/public/detail?id=def456</link>
      <description>원격에서 임의 명령 실행 가능</description>
      <pubDate>Tue, 15 Dec 2026 07:00:00 GMT</pubDate>
    </item>
    <item>
      <title>ID 없는 일반 공지</title>
      <link>https://knvd.krcert.or.kr/info/vuln/notice/detail?id=skip</link>
      <description>식별자 없음</description>
    </item>
  </channel>
</rss>`

	items, err := ParseKNVDRSS(strings.NewReader(sample))
	if err != nil {
		t.Fatalf("ParseKNVDRSS failed: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("len(items) = %d, want 2", len(items))
	}
	if len(items[0].IDs) != 2 || items[0].IDs[0] != "KVE-2025-0123" || items[0].IDs[1] != "CVE-2025-99999" {
		t.Errorf("items[0].IDs = %v, want [KVE-2025-0123 CVE-2025-99999]", items[0].IDs)
	}
	if !strings.HasPrefix(items[0].Description, "[KISA KNVD]") {
		t.Errorf("items[0].Description = %q, want [KISA KNVD] prefix", items[0].Description)
	}
	if strings.Contains(items[0].Description, "<br>") {
		t.Errorf("items[0].Description still contains HTML tag: %q", items[0].Description)
	}
	if items[0].PublishedAt.IsZero() {
		t.Error("items[0].PublishedAt should be parsed")
	}
	if len(items[1].IDs) != 1 || items[1].IDs[0] != "CVE-2026-76146" {
		t.Errorf("items[1].IDs = %v, want [CVE-2026-76146]", items[1].IDs)
	}
}
