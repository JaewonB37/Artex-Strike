// Package port_oast는 대역 외 콜백 탐지(OAST)의 HTTP 수신 측을 구현하며
// failsafe-artex/oast(HTTP 전용 단계)에서 이식했다.
//
// 원리: agent가 oast_token으로 추측 불가하고 작업에 묶인 콜백 token을 발급해, token이 담긴
// URL/호스트 이름을 payload에 주입한다. 대상(또는 그 서버 구성요소)이 리스너에 다시 접속하면
// 요청이 성립함이 증명된다 — WAF가 에코를 삼키거나 앱 계층에 에코가 없는 상황(블라인드 SSRF, XXE,
// 에코 없는 SQLi/RCE의 HTTP 대역 외 유출)의 「안 보임 = 불확실」 문제를 해결한다. 콜백은 oast_poll로
// 회수하며, 적중하면 server가 주입한 훅이 Artex Strike 발견 초안(finding draft)을 자동 생성한다.
//
// 보안 성질(원본 구현 계승):
//   - 기본 꺼짐. 운영자가 config.json의 oast 절에서 명시적으로 켠다.
//   - 리스너는 loopback이 아닌 주소 바인딩을 거부한다. 공인 도달성은 운영자가 터널/포트 포워딩으로
//     직접 해결하며(external_base로 공인 입구 설정), 리스너 자체는 공인에 직접 바인딩하지 않는다.
//   - 모르거나 만료됐거나 속도 초과인 콜백은 정상 응답을 주되 DB에 저장하지 않아, 미인증 잡음으로
//     DB가 차지 않는다. 요청 본문은 저장 전 상한에서 자른다.
//   - Artex Strike의 기존 listener(리버스 수신기)와 역할 구분: listener는 agent가 필요 시 띄우는 TCP 세션
//     수신기(리버스 shell/OOB 연결 수신)이고, port_oast는 시작 때 설정으로 켜는 HTTP token 콜백
//     증명기다. 포트, 테이블, 도구가 완전히 독립이라 공존할 수 있다.
//
// DNS/SMTP 수신은 원본 저장소에서도 deliberate follow-up이며 이번에도 하지 않는다: HTTP 콜백이
// 에코 없는 상황의 대부분(약 90%)을 이미 덮는다.
package port_oast

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/JaewonB37/Artex-Strike/db"
)

// TokenLength는 콜백 token의 base32 문자 수. 12자는 60비트 엔트로피로, 수명이 짧은 작업 token에는
// 추측 범위를 훨씬 넘는다.
const TokenLength = 12

const (
	// DefaultTTL은 발급 token의 기본 유효 기간.
	DefaultTTL = time.Hour
	// MaxTTL은 발급 token의 최대 유효 기간.
	MaxTTL = 24 * time.Hour
	// MaxBodyBytes는 콜백 요청 본문을 저장 전에 자르는 상한.
	MaxBodyBytes = 64 << 10
	// maxTokenPerSec / maxGlobalPerSec는 콜백 속도 제한(token당 초당 / 전역 초당).
	maxTokenPerSec = 20
	maxGlobalPerS  = 200
)

// tokenAlphabet은 소문자 base32 문자 집합(a-z2-7)을 만든다.
var tokenAlphabet = base32.StdEncoding.WithPadding(base32.NoPadding)

// Store는 port_oast가 필요로 하는 저장 능력이며 *db.DB가 만족한다. 인터페이스로 둔 것은 패키지 내
// 테스트가 메모리 구현으로 전체 의미를 돌릴 수 있게 하기 위해서다(PostgreSQL 의존 없음).
type Store interface {
	EnsureOASTTables() error
	InsertOASTToken(token string, taskID int64, label string, expiresAt time.Time) error
	LookupOASTToken(token string) (db.OASTToken, bool, error)
	InsertOASTInteraction(in db.OASTInteraction) (int64, error)
	ListOASTInteractions(token string, afterID int64, limit int) ([]db.OASTInteraction, error)
	MarkOASTInteractionFinding(id, findingID int64) error
}

// Config는 리스너와 콜백 주소 구성을 제어한다.
type Config struct {
	// ListenAddr는 수신 주소이며 loopback 호스트(127.0.0.1 / ::1 / localhost)만 받는다.
	ListenAddr string
	// ExternalBase는 외부에서 닿는 콜백 기본 주소(운영자가 만든 터널의 HTTPS 엔드포인트 등).
	// 비면 발급 URL이 loopback 리스너를 가리켜 같은 장비 테스트에서만 쓸 수 있다.
	ExternalBase string
	// Zone은 선택: 설정하면 host 형태 콜백(token.zone)을 발급해 호스트 이름만 필요한 payload에 맞춘다.
	// DNS 수신은 띄우지 않으며 와일드카드 도메인을 터널로 향하게 하는 것은 운영자 책임.
	Zone string
}

// Token은 발급한 콜백 token과 agent가 주입해야 할 주소다.
type Token struct {
	Token        string    `json:"token"`
	CallbackURL  string    `json:"callback_url"`
	CallbackHost string    `json:"callback_host,omitempty"`
	ExpiresAt    time.Time `json:"expires_at"`
}

// CallbackHook은 콜백 적중을 DB에 저장한 뒤 호출되며, 그를 위해 만든 발견 초안 id를 반환한다
// (<=0은 이번에 연동 안 함). server가 findings 쓰기 구현을 주입해 패키지 의존 역전을 피한다.
type CallbackHook func(it db.OASTInteraction) (findingID int64, err error)

// OAST는 실행 중인 HTTP 콜백 리스너이며 뒤에는 OAST 테이블이 있다.
type OAST struct {
	store   Store
	cfg     Config
	server  *http.Server
	ln      net.Listener
	limiter *rateLimiter
	now     func() time.Time

	hookMu sync.RWMutex
	hook   CallbackHook

	closeOnce sync.Once
	done      chan struct{}
}

// Open은 설정을 검증하고 OAST 테이블이 있게 한 뒤 loopback 리스너를 띄운다. Close로 멈춘다.
func Open(store Store, cfg Config) (*OAST, error) {
	if store == nil {
		return nil, errors.New("port_oast: store is required")
	}
	if err := validateConfig(&cfg); err != nil {
		return nil, err
	}
	if err := store.EnsureOASTTables(); err != nil {
		return nil, fmt.Errorf("port_oast: ensure tables: %w", err)
	}
	ln, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		return nil, fmt.Errorf("port_oast: listen on %s: %w", cfg.ListenAddr, err)
	}
	o := &OAST{
		store:   store,
		cfg:     cfg,
		ln:      ln,
		limiter: newRateLimiter(maxGlobalPerS, maxTokenPerSec),
		now:     time.Now,
		done:    make(chan struct{}),
	}
	o.server = &http.Server{
		Handler:           http.HandlerFunc(o.handle),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	go func() {
		defer close(o.done)
		if err := o.server.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("[oast] listener stopped: %v", err)
		}
	}()
	return o, nil
}

func validateConfig(cfg *Config) error {
	host, port, err := net.SplitHostPort(cfg.ListenAddr)
	if err != nil {
		return fmt.Errorf("port_oast: invalid listen addr %q: %w", cfg.ListenAddr, err)
	}
	if !isLoopbackHost(host) {
		return fmt.Errorf("port_oast: listen host %q is not loopback; expose the listener through a tunnel instead", host)
	}
	if port != "" {
		p, err := strconv.Atoi(port)
		if err != nil || p < 0 || p > 65535 {
			return fmt.Errorf("port_oast: invalid listen port %q", port)
		}
	}
	cfg.ListenAddr = net.JoinHostPort(host, port)

	if cfg.ExternalBase != "" {
		u, err := url.Parse(cfg.ExternalBase)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return fmt.Errorf("port_oast: external_base must be an absolute http(s) URL")
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			return fmt.Errorf("port_oast: external_base must use http or https")
		}
		cfg.ExternalBase = strings.TrimRight(cfg.ExternalBase, "/")
	}
	if cfg.Zone != "" {
		if strings.ContainsAny(cfg.Zone, "/: \t") || !strings.Contains(cfg.Zone, ".") {
			return fmt.Errorf("port_oast: zone must be a bare DNS zone such as oast.example.com")
		}
		cfg.Zone = strings.TrimSuffix(strings.ToLower(cfg.Zone), ".")
	}
	return nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

// Close는 리스너를 멈추며 여러 번 호출해도 된다.
func (o *OAST) Close() error {
	var err error
	o.closeOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err = o.server.Shutdown(ctx)
		<-o.done
	})
	return err
}

// Addr는 실제 바인딩된 수신 주소를 반환한다(ListenAddr가 :0일 때 유용).
func (o *OAST) Addr() string { return o.ln.Addr().String() }

// ExternalBase는 설정한 외부 콜백 기본 주소를 반환한다. 빈 값 = loopback만.
func (o *OAST) ExternalBase() string { return o.cfg.ExternalBase }

// SetCallbackHook은 콜백 적중 훅을 주입한다(server가 발견 초안 작성에 사용). 스레드 안전하며 nil로 취소.
func (o *OAST) SetCallbackHook(h CallbackHook) {
	o.hookMu.Lock()
	o.hook = h
	o.hookMu.Unlock()
}

func (o *OAST) hookFn() CallbackHook {
	o.hookMu.RLock()
	defer o.hookMu.RUnlock()
	return o.hook
}

// Mint는 작업용 새 token을 발급한다. ttl은 [1분, 24시간]으로 자른다.
func (o *OAST) Mint(taskID int64, label string, ttl time.Duration) (Token, error) {
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	if ttl > MaxTTL {
		ttl = MaxTTL
	}
	if ttl < time.Minute {
		ttl = time.Minute
	}
	label = strings.TrimSpace(label)
	if len(label) > 200 {
		label = label[:200]
	}

	var lastErr error
	for range 5 {
		token, err := randomToken()
		if err != nil {
			return Token{}, err
		}
		expires := o.now().Add(ttl)
		if err := o.store.InsertOASTToken(token, taskID, label, expires); err != nil {
			lastErr = err
			continue
		}
		out := Token{Token: token, ExpiresAt: expires}
		if o.cfg.ExternalBase != "" {
			out.CallbackURL = o.cfg.ExternalBase + "/t/" + token
		} else {
			out.CallbackURL = "http://" + o.Addr() + "/t/" + token
		}
		if o.cfg.Zone != "" {
			out.CallbackHost = token + "." + o.cfg.Zone
		}
		return out, nil
	}
	return Token{}, fmt.Errorf("port_oast: could not allocate a token: %w", lastErr)
}

// Poll은 afterID 이후의 token 콜백을 반환한다. taskID가 0이 아니면 token은 그 작업 것이어야 한다.
func (o *OAST) Poll(taskID int64, token string, afterID int64, limit int) ([]db.OASTInteraction, error) {
	if !validToken(token) {
		return nil, errors.New("port_oast: malformed token")
	}
	row, ok, err := o.store.LookupOASTToken(token)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("port_oast: unknown token")
	}
	if taskID != 0 && row.TaskID != 0 && row.TaskID != taskID {
		return nil, errors.New("port_oast: token belongs to another task")
	}
	return o.store.ListOASTInteractions(token, afterID, limit)
}

func randomToken() (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("port_oast: random token: %w", err)
	}
	out := strings.ToLower(tokenAlphabet.EncodeToString(buf))
	if len(out) < TokenLength {
		return "", errors.New("port_oast: random token is too short")
	}
	return out[:TokenLength], nil
}

func validToken(token string) bool {
	if len(token) != TokenLength {
		return false
	}
	for _, r := range token {
		if (r < 'a' || r > 'z') && (r < '2' || r > '7') {
			return false
		}
	}
	return true
}

func (o *OAST) handle(w http.ResponseWriter, r *http.Request) {
	// 최대 MaxBodyBytes 바이트만 읽고 초대형 본문 전체를 버퍼링하지 않는다.
	body, _ := readLimited(r.Body, MaxBodyBytes)
	token := tokenFromRequest(r)
	if !validToken(token) {
		ok(w)
		return
	}
	if !o.limiter.allow(token, o.now()) {
		ok(w)
		return
	}

	row, found, err := o.store.LookupOASTToken(token)
	if err != nil {
		log.Printf("[oast] token lookup: %v", err)
		ok(w)
		return
	}
	if !found || o.now().After(row.ExpiresAt) {
		ok(w)
		return
	}

	bodyText := strings.ToValidUTF8(string(body), "�")
	if len(bodyText) > MaxBodyBytes {
		bodyText = bodyText[:MaxBodyBytes]
	}
	it := db.OASTInteraction{
		Token:     token,
		TaskID:    row.TaskID,
		Proto:     "http",
		Method:    truncate(r.Method, 16),
		Host:      truncate(r.Host, 255),
		Path:      truncate(r.URL.RequestURI(), 2048),
		Peer:      truncate(remoteHost(r.RemoteAddr), 64),
		UserAgent: truncate(r.UserAgent(), 512),
		Body:      bodyText,
		Received:  o.now(),
	}
	id, err := o.store.InsertOASTInteraction(it)
	if err != nil {
		log.Printf("[oast] record interaction: %v", err)
		ok(w)
		return
	}
	// 콜백 적중 → 발견 초안 연동(server 주입). 훅 실패는 로그만 남긴다: 증거는 이미 저장됐고
	// 초안 연동은 덤이므로 리스너 가용성에 영향을 주지 않는다.
	if id > 0 {
		if h := o.hookFn(); h != nil {
			it.ID = id
			if fid, err := h(it); err != nil {
				log.Printf("[oast] finding draft hook: %v", err)
			} else if fid > 0 {
				if err := o.store.MarkOASTInteractionFinding(id, fid); err != nil {
					log.Printf("[oast] link finding draft: %v", err)
				}
			}
		}
	}
	ok(w)
}

func ok(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok\n"))
}

// tokenFromRequest는 요청에서 콜백 token을 식별한다: 경로 /t/<token>/... 또는 호스트 이름의 첫 라벨
// <token>.zone(포트가 붙은 Host 헤더 포함).
func tokenFromRequest(r *http.Request) string {
	path := strings.Trim(r.URL.Path, "/")
	if strings.HasPrefix(path, "t/") {
		first, _, _ := strings.Cut(strings.TrimPrefix(path, "t/"), "/")
		return strings.ToLower(first)
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	first, _, _ := strings.Cut(strings.ToLower(host), ".")
	if validToken(first) {
		return first
	}
	return ""
}

func remoteHost(addr string) string {
	if h, _, err := net.SplitHostPort(addr); err == nil {
		return h
	}
	return addr
}

func readLimited(r io.Reader, limit int) ([]byte, error) {
	return io.ReadAll(io.LimitReader(r, int64(limit)))
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// rateLimiter는 전역 및 token별 초당 예산을 집행한다. 초과 콜백은 버리고 저장하지 않는다.
type rateLimiter struct {
	mu      sync.Mutex
	second  int64
	global  int
	per     map[string]int
	globalM int
	tokenM  int
}

func newRateLimiter(globalMax, tokenMax int) *rateLimiter {
	return &rateLimiter{per: map[string]int{}, globalM: globalMax, tokenM: tokenMax}
}

func (l *rateLimiter) allow(token string, now time.Time) bool {
	sec := now.Unix()
	l.mu.Lock()
	defer l.mu.Unlock()
	if sec != l.second {
		l.second = sec
		l.global = 0
		l.per = map[string]int{}
	}
	if l.global >= l.globalM || l.per[token] >= l.tokenM {
		return false
	}
	l.global++
	l.per[token]++
	return true
}
