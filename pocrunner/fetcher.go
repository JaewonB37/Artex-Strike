package pocrunner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// Fetcher는 PoC 원문을 다운로드한다. 외부 연결은 반드시 주입된 Client(상위에서 전역 출구 프록시를
// 탄 클라이언트)로만 한다. 내려받은 본문은 신뢰 불가 데이터로 **저장만** 하고 여기서 실행하지 않는다.
type Fetcher struct {
	Client   *http.Client // 필수. 전역 출구 프록시를 탄 클라이언트를 주입한다(egress 정책 일원화).
	MaxBytes int64        // 본문 크기 상한(기본 1 MiB). 초과분은 잘라 저장한다.
}

// BodyResult는 다운로드 결과다.
type BodyResult struct {
	Body        string
	SHA256      string
	Bytes       int
	ContentType string
	Resolved    bool   // 단일 파일 raw URL로 해석되어 실제로 받았는지
	RawURL      string // 실제로 요청한 raw URL
}

const defaultMaxBodyBytes = 1 << 20 // 1 MiB

func (f Fetcher) maxBytes() int64 {
	if f.MaxBytes <= 0 {
		return defaultMaxBodyBytes
	}
	return f.MaxBytes
}

// FetchBody는 url을 단일 파일 raw URL로 해석해 본문을 받는다. 해석 불가(예: 저장소 루트 URL)면
// Resolved=false로 돌려주고 error는 내지 않는다(그 후보는 본문 없이 둔다). 네트워크/상태 오류만 error.
func (f Fetcher) FetchBody(ctx context.Context, url string) (BodyResult, error) {
	raw, ok := rawSourceURL(url)
	if !ok {
		return BodyResult{Resolved: false}, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return BodyResult{}, err
	}
	// 사용자 정보가 새지 않도록 일반 클라이언트 이름만 쓴다.
	req.Header.Set("User-Agent", "pocrunner")
	req.Header.Set("Accept", "text/plain, application/octet-stream, */*")

	resp, err := f.Client.Do(req)
	if err != nil {
		return BodyResult{}, fmt.Errorf("fetch %s: %w", raw, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return BodyResult{}, fmt.Errorf("fetch %s: status %d", raw, resp.StatusCode)
	}

	limited := io.LimitReader(resp.Body, f.maxBytes())
	data, err := io.ReadAll(limited)
	if err != nil {
		return BodyResult{}, fmt.Errorf("read %s: %w", raw, err)
	}
	sum := sha256.Sum256(data)
	return BodyResult{
		Body:        string(data),
		SHA256:      hex.EncodeToString(sum[:]),
		Bytes:       len(data),
		ContentType: resp.Header.Get("Content-Type"),
		Resolved:    true,
		RawURL:      raw,
	}, nil
}

// FetchPending은 아직 본문이 없는(body='') 후보를 최대 limit건 받아 저장한다. 해석 불가 URL은
// 건너뛰고(본문 없이 유지), 네트워크 오류 1건은 그 후보만 실패로 두고 계속한다.
// 반환: 실제로 본문을 저장한 건수.
func (f Fetcher) FetchPending(ctx context.Context, s *DBStore, limit int) (int, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.DB.QueryContext(ctx, `
		SELECT id, url FROM poc_validation_candidates
		WHERE body='' AND url <> '' AND risk <> 'blocked'
		ORDER BY created_at
		LIMIT $1`, limit)
	if err != nil {
		return 0, err
	}
	type cand struct {
		id  int64
		url string
	}
	var batch []cand
	for rows.Next() {
		var c cand
		if err := rows.Scan(&c.id, &c.url); err != nil {
			rows.Close()
			return 0, err
		}
		batch = append(batch, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	saved := 0
	for _, c := range batch {
		res, err := f.FetchBody(ctx, c.url)
		if err != nil {
			// 네트워크/상태 오류: 해당 후보만 사유 기록 후 계속(전체 중단 아님).
			_, _ = s.DB.ExecContext(ctx,
				`UPDATE poc_validation_candidates SET last_error=$2, updated_at=now() WHERE id=$1`,
				c.id, firstLine("본문 다운로드 실패: "+err.Error(), 300))
			continue
		}
		if !res.Resolved {
			continue // 단일 파일로 해석 불가 — 본문 없이 둔다.
		}
		if err := s.SaveCandidateBody(ctx, c.id, res); err != nil {
			return saved, err
		}
		saved++
	}
	return saved, nil
}

// rawSourceURL은 PoC URL을 단일 파일 raw URL로 해석하는 순수 함수다(테스트 가능).
// 해석 가능한 형태만 ok=true:
//   - github.com/<o>/<r>/blob/<ref>/<path>  → raw.githubusercontent.com/<o>/<r>/<ref>/<path>
//   - raw.githubusercontent.com/...         → 그대로
//   - github.com/<o>/<r>/raw/<ref>/<path>   → raw.githubusercontent.com/<o>/<r>/<ref>/<path>
//   - (www.)exploit-db.com/exploits/<id>    → www.exploit-db.com/download/<id>
//   - (www.)exploit-db.com/download/<id>    → 그대로
//   - .yaml/.yml/.py/.rb/.sh/.txt 등으로 끝나는 직접 raw 링크 → 그대로
//
// 저장소 루트(github.com/<o>/<r>)처럼 단일 파일이 아닌 URL은 ok=false(본문 미해석).
func rawSourceURL(u string) (string, bool) {
	s := strings.TrimSpace(u)
	low := strings.ToLower(s)
	if !(strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://")) {
		return "", false
	}

	host, path := splitHostPath(s)
	hl := strings.ToLower(host)

	switch {
	case hl == "raw.githubusercontent.com":
		return s, true

	case hl == "github.com" || hl == "www.github.com":
		// /<owner>/<repo>/(blob|raw)/<ref>/<path...>
		parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
		if len(parts) >= 5 && (parts[2] == "blob" || parts[2] == "raw") {
			owner, repo, ref := parts[0], parts[1], parts[3]
			rest := strings.Join(parts[4:], "/")
			return "https://raw.githubusercontent.com/" + owner + "/" + repo + "/" + ref + "/" + rest, true
		}
		return "", false // 저장소 루트/트리 등 — 단일 파일 아님

	case hl == "exploit-db.com" || hl == "www.exploit-db.com":
		parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
		if len(parts) >= 2 && parts[0] == "download" && parts[1] != "" {
			return "https://www.exploit-db.com/download/" + parts[1], true
		}
		if len(parts) >= 2 && parts[0] == "exploits" && parts[1] != "" {
			id := parts[1]
			if i := strings.IndexAny(id, "?#"); i >= 0 {
				id = id[:i]
			}
			return "https://www.exploit-db.com/download/" + id, true
		}
		return "", false

	default:
		// 직접 raw 파일 링크(확장자로 판단).
		clean := path
		if i := strings.IndexAny(clean, "?#"); i >= 0 {
			clean = clean[:i]
		}
		cl := strings.ToLower(clean)
		for _, ext := range []string{".yaml", ".yml", ".py", ".rb", ".sh", ".txt", ".ps1", ".pl", ".go", ".c", ".java", ".php", ".js"} {
			if strings.HasSuffix(cl, ext) {
				return s, true
			}
		}
		return "", false
	}
}

// splitHostPath는 URL에서 호스트(포트 제외, userinfo 제외)와 경로부를 뽑는다.
func splitHostPath(u string) (host, path string) {
	rest := u
	if i := strings.Index(rest, "://"); i >= 0 {
		rest = rest[i+3:]
	}
	slash := strings.IndexByte(rest, '/')
	if slash < 0 {
		host = rest
		path = "/"
	} else {
		host = rest[:slash]
		path = rest[slash:]
	}
	if i := strings.LastIndexByte(host, '@'); i >= 0 {
		host = host[i+1:]
	}
	if i := strings.IndexByte(host, ':'); i >= 0 {
		host = host[:i]
	}
	return host, path
}
