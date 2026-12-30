package vulnintel

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// KevEntry is one record of the CISA Known Exploited Vulnerabilities catalog.
type KevEntry struct {
	CVEID        string
	Vendor       string
	Product      string
	DateAdded    time.Time
	Description  string
	RansomwareUse string
}

// KevCatalog is the parsed feed (also carries catalogVersion for the watermark).
type KevCatalog struct {
	Version        string
	DateReleased   time.Time
	Count          int
	Vulnerabilities []KevEntry
}

// FetchKEV downloads and parses the KEV JSON feed. Full-catalog semantics: the
// file is small (~2k entries) and replaced wholesale daily, so there is no
// incremental cursor — every sync overwrites the kev flags it can match.
func (c *NvdClient) FetchKEV(ctx context.Context) (*KevCatalog, error) {
	// KEV는 cisa.gov이며 NVD의 Base와 무관. 전에는 여기서 c.Base로 URL을 만들었는데
	// NewNvdClient가 Base를 services.nvd.nist.gov로 설정해 매번
	// https://services.nvd.nist.gov/sites/default/files/feeds/... 를 요청해 404 XHTML
	// 오류 페이지를 받았다 — KEV 동기화가 한 번도 성공한 적 없고 DB에 in-the-wild 표시가 하나도 없었음.
	// 테스트는 Base로 덮어쓰므로(httptest) Base 우선, 기본 cisa.gov를 유지.
	base := c.Base
	if base == "" || base == "https://services.nvd.nist.gov" {
		base = "https://www.cisa.gov"
	}
	// KEV lives on cisa.gov regardless of the NVD base override; only tests swap it.
	feedURLs := []string{base + "/sites/default/files/feeds/known_exploited_vulnerabilities.json"}
	if base == "https://www.cisa.gov" {
		// CISA 공식이 GitHub에 같은 카탈로그 파일을 동기화(분 단위 지연): cisa.gov는 흔히
		// Akamai가 지역/출구 IP별로 403을 내므로 cisa.gov에 의존하지 않는 fallback을 하나 둠.
		feedURLs = append(feedURLs, "https://raw.githubusercontent.com/cisagov/kev-data/develop/known_exploited_vulnerabilities.json")
	}
	var resp *http.Response
	var lastErr error
	for _, feedURL := range feedURLs {
		if _, err := url.Parse(feedURL); err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, feedURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "application/json")
		resp, err = c.HTTP.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode == http.StatusOK {
			lastErr = nil
			break
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		resp.Body.Close()
		lastErr = fmt.Errorf("kev feed status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		resp = nil
	}
	if resp == nil {
		return nil, lastErr
	}
	defer resp.Body.Close()
	var raw struct {
		CatalogVersion  string `json:"catalogVersion"`
		DateReleased    string `json:"dateReleased"`
		Count           int    `json:"count"`
		Vulnerabilities []struct {
			CVEID               string `json:"cveID"`
			VendorProject       string `json:"vendorProject"`
			Product             string `json:"product"`
			DateAdded           string `json:"dateAdded"`
			ShortDescription    string `json:"shortDescription"`
			KnownRansomwareUse  string `json:"knownRansomwareCampaignUse"`
		} `json:"vulnerabilities"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, fmt.Errorf("kev feed decode: %w", err)
	}
	cat := &KevCatalog{Version: raw.CatalogVersion, Count: raw.Count}
	if t, e := time.Parse("2006-01-02", strings.TrimSpace(raw.DateReleased)); e == nil {
		cat.DateReleased = t
	}
	for _, v := range raw.Vulnerabilities {
		if v.CVEID == "" {
			continue
		}
		e := KevEntry{
			CVEID:         strings.TrimSpace(v.CVEID),
			Vendor:        strings.TrimSpace(v.VendorProject),
			Product:       strings.TrimSpace(v.Product),
			Description:   strings.TrimSpace(v.ShortDescription),
			RansomwareUse: strings.TrimSpace(v.KnownRansomwareUse),
		}
		// KEV dates are "2024-01-02" (date only).
		if t, perr := time.Parse("2006-01-02", strings.TrimSpace(v.DateAdded)); perr == nil {
			e.DateAdded = t
		}
		cat.Vulnerabilities = append(cat.Vulnerabilities, e)
	}
	return cat, nil
}
