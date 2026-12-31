package vulnintel

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const (
	defaultKNVDInfoRSS   = "https://knvd.krcert.or.kr/rss/security/info"
	defaultKNVDNoticeRSS = "https://knvd.krcert.or.kr/rss/security/notice"
)

// kisaKVEPredicate는 KISA/KrCERT(KVE/KNVD) 관련 레코드를 식별하는 공통 SQL 술어다.
// status 집계(status.go)와 PoC 큐 선정(sync.go)이 어긋나지 않도록 한곳에서 정의한다.
//
// 포함 근거:
//   - source='knvd' / cve_id LIKE 'KVE-%' / description LIKE '[KISA KNVD]%' : KNVD RSS 직수집분.
//   - refs LIKE '%krcert.or.kr%' : KrCERT/KNVD 참조(knvd.krcert.or.kr ⊂ krcert.or.kr 이므로 함께 포함).
//   - refs LIKE '%boho.or.kr%' : 구 KISA 도메인(boho). KISA가 국제 CNA로 발급한 국내 SW CVE가
//     KVE- 대신 CVE- 번호로 NVD에 등록되며 이 ref를 다는 경우가 많아, RSS 외 과거분을 집계에 포함한다.
//
// 이전에는 '%knvd.krcert.or.kr%'만 매칭해 boho.or.kr/비-knvd krcert.or.kr ref만 가진 KISA 발급 CVE가
// 누락됐다(KVE 집계가 RSS 직수집분 수준으로만 보이던 원인 중 하나).
const kisaKVEPredicate = `(source='knvd' OR cve_id LIKE 'KVE-%' OR description LIKE '[KISA KNVD]%' ` +
	`OR refs::text LIKE '%krcert.or.kr%' OR refs::text LIKE '%boho.or.kr%' ` +
	`OR cna LIKE '%krcert.or.kr%')`

var (
	knvdIDRe  = regexp.MustCompile(`(?i)\b(KVE|CVE)-\d{4}-\d{4,7}\b`)
	knvdPocRe = regexp.MustCompile(`https?://(?:github\.com/[^\s<>"'\)\]]+|(?:www\.)?exploit-db\.com/exploits/\d+)`)
	htmlTagRe = regexp.MustCompile(`<[^>]+>`)
	multiSpRe = regexp.MustCompile(`\s+`)
)

// KNVDItem은 KISA KNVD RSS 피드에서 추출한 취약점/공지 1건.
type KNVDItem struct {
	IDs         []string
	Title       string
	Description string
	Link        string
	PoCURLs     []string
	PublishedAt time.Time
}

type knvdRSS struct {
	Channel struct {
		Items []struct {
			Title       string `xml:"title"`
			Link        string `xml:"link"`
			Description string `xml:"description"`
			PubDate     string `xml:"pubDate"`
		} `xml:"item"`
	} `xml:"channel"`
}

// ParseKNVDRSS parses KISA KNVD RSS 2.0 XML and extracts KVE/CVE identifiers with cleaned Korean descriptions.
func ParseKNVDRSS(r io.Reader) ([]KNVDItem, error) {
	var feed knvdRSS
	if err := xml.NewDecoder(r).Decode(&feed); err != nil {
		return nil, fmt.Errorf("parse knvd rss: %w", err)
	}
	var out []KNVDItem
	for _, it := range feed.Channel.Items {
		title := strings.TrimSpace(html.UnescapeString(it.Title))
		rawDesc := html.UnescapeString(it.Description)
		rawDesc = strings.ReplaceAll(rawDesc, "<br>", "\n")
		rawDesc = strings.ReplaceAll(rawDesc, "<br/>", "\n")
		rawDesc = strings.ReplaceAll(rawDesc, "<br />", "\n")
		cleanDesc := strings.TrimSpace(multiSpRe.ReplaceAllString(htmlTagRe.ReplaceAllString(rawDesc, " "), " "))

		combined := title + " " + cleanDesc
		matches := knvdIDRe.FindAllString(combined, -1)
		seen := map[string]bool{}
		var ids []string
		for _, m := range matches {
			id := strings.ToUpper(strings.TrimSpace(m))
			if id != "" && !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
		if len(ids) == 0 {
			continue
		}

		var pocURLs []string
		pocSeen := map[string]bool{}
		for _, pu := range knvdPocRe.FindAllString(combined, -1) {
			pu = strings.TrimRight(strings.TrimSpace(pu), ".,;:")
			if pu != "" && !pocSeen[pu] {
				pocSeen[pu] = true
				pocURLs = append(pocURLs, pu)
			}
		}

		pub := parseKNVDDate(it.PubDate)
		desc := "[KISA KNVD] " + title
		if cleanDesc != "" {
			if len([]rune(cleanDesc)) > 500 {
				cleanDesc = string([]rune(cleanDesc)[:500]) + "…"
			}
			desc += " — " + cleanDesc
		}
		out = append(out, KNVDItem{
			IDs:         ids,
			Title:       title,
			Description: desc,
			Link:        strings.TrimSpace(it.Link),
			PoCURLs:     pocURLs,
			PublishedAt: pub,
		})
	}
	return out, nil
}

func parseKNVDDate(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC1123Z, time.RFC1123, time.RFC822Z, time.RFC822, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

func fetchKNVDFeed(ctx context.Context, hc *http.Client, feedURL string) ([]KNVDItem, error) {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(2 * time.Second):
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, feedURL, nil)
		if err != nil {
			return nil, err
		}
		resp, err := hc.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			return nil, fmt.Errorf("knvd rss status %d", resp.StatusCode)
		}
		items, err := ParseKNVDRSS(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			return nil, err
		}
		return items, nil
	}
	return nil, lastErr
}

// syncKNVD pulls KISA KNVD RSS feeds (info + notice) and stores KVE/CVE entries into vuln_cves
// without overwriting existing NVD CVSS/EPSS/KEV fields.
func syncKNVD(ctx context.Context, st *Store, cfg Config) error {
	transport, err := newFallbackTransport(cfg.ProxyURL)
	if err != nil {
		_ = st.recordError(ctx, "knvd", err)
		return err
	}
	hc := &http.Client{Timeout: 30 * time.Second, Transport: transport}

	var all []KNVDItem
	var errs []string
	for _, feedURL := range []string{defaultKNVDInfoRSS, defaultKNVDNoticeRSS} {
		items, ferr := fetchKNVDFeed(ctx, hc, feedURL)
		if ferr != nil {
			errs = append(errs, ferr.Error())
			log.Printf("[vulnintel] knvd fetch %s: %v", feedURL, ferr)
			continue
		}
		all = append(all, items...)
	}

	upserted := 0
	var firstUpsertErr string
	for _, it := range all {
		refsRaw, _ := json.Marshal([]string{it.Link})
		var pubPtr *time.Time
		if !it.PublishedAt.IsZero() {
			t := it.PublishedAt
			pubPtr = &t
		}
		for _, id := range it.IDs {
			_, qerr := st.db.ExecContext(ctx, `INSERT INTO vuln_cves (cve_id, source, title, description, published_at, modified_at, refs)
				VALUES ($1, 'knvd', $2, $3, $4, $5, $6::jsonb)
				ON CONFLICT (cve_id) DO UPDATE SET
				  title = CASE WHEN COALESCE(vuln_cves.title,'')='' THEN EXCLUDED.title ELSE vuln_cves.title END,
				  description = CASE WHEN COALESCE(vuln_cves.description,'')='' THEN EXCLUDED.description ELSE vuln_cves.description END,
				  refs = CASE
				    WHEN vuln_cves.refs IS NULL THEN EXCLUDED.refs
				    WHEN vuln_cves.refs::text LIKE '%knvd.krcert.or.kr%' THEN vuln_cves.refs
				    ELSE vuln_cves.refs || EXCLUDED.refs
				  END,
				  synced_at = now()`,
				id, it.Title, it.Description, pubPtr, pubPtr, string(refsRaw))
			if qerr != nil {
				if firstUpsertErr == "" {
					firstUpsertErr = qerr.Error()
				}
				log.Printf("[vulnintel] knvd upsert %s: %v", id, qerr)
				continue
			}
			upserted++
			for _, pu := range it.PoCURLs {
				src := "github"
				kind := "poc"
				if strings.Contains(strings.ToLower(pu), "exploit-db.com") {
					src = "exploit-db"
					kind = "exploit"
				}
				if perr := st.UpsertPoC(ctx, PoC{
					CVEID:  id,
					Source: src,
					URL:    pu,
					Title:  it.Title,
					Kind:   kind,
				}); perr != nil {
					log.Printf("[vulnintel] knvd poc upsert %s: %v", id, perr)
				}
			}
		}
	}
	if upserted == 0 && firstUpsertErr != "" {
		errs = append(errs, firstUpsertErr)
	}

	state, err := st.GetSyncState(ctx, "knvd")
	if err != nil {
		return err
	}
	state.Enabled = true
	state.LastSyncAt = nowPtr()
	state.TotalSynced = int64(upserted)
	if len(errs) > 0 && upserted == 0 {
		state.LastError = strings.Join(errs, "; ")
	} else {
		state.LastError = ""
	}
	if err := st.SaveSyncState(ctx, state); err != nil {
		return err
	}
	log.Printf("[vulnintel] knvd synced: %d entries", upserted)
	if len(errs) > 0 && upserted == 0 {
		return fmt.Errorf("knvd sync failed: %s", strings.Join(errs, "; "))
	}
	return nil
}
