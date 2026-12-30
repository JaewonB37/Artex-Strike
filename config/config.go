// Package config loads runtime configuration from a JSON file, with environment
// variables taking precedence. Currently it carries the PostgreSQL connection.
package config

import (
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// Database is the PostgreSQL connection config. Either set DSN directly, or set
// the component fields and a DSN is assembled from them.
type Database struct {
	DSN      string `json:"dsn"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	User     string `json:"user"`
	Password string `json:"password"`
	DBName   string `json:"dbname"`
	SSLMode  string `json:"sslmode"`
}

// OASTConfig는 대역 외 콜백 탐지(OAST)의 설정 절이다.
type OASTConfig struct {
	// Enabled는 HTTP 콜백 리스너를 켠다. 기본은 꺼짐이며, 켜도 loopback
	// (listen_addr)에만 바인딩한다. 공인망 접근은 운영자가 터널/포트 포워딩으로 직접 해결한다.
	Enabled bool `json:"enabled"`
	// ListenAddr는 수신 주소이며 loopback 호스트만 받는다(기본 127.0.0.1:16515).
	ListenAddr string `json:"listen_addr"`
	// ExternalBase는 외부에서 접근 가능한 콜백 기본 주소다(예: 터널의 https 엔드포인트). 비어 있으면
	// 발급하는 콜백 URL이 loopback 리스너를 가리키므로 같은 머신 테스트에서만 쓸 수 있다.
	ExternalBase string `json:"external_base"`
	// Zone은 선택 사항: 설정하면 host 형태의 콜백(token.zone)도 추가로 발급해 호스트 이름만
	// 필요한 payload에 맞춘다. DNS 수신은 시작하지 않으며 운영자가 와일드카드 도메인을 터널로 연결해야 한다.
	Zone string `json:"zone"`
}

// Config is the on-disk config file shape.
type Config struct {
	Database Database   `json:"database"`
	SkillDir string     `json:"skill_dir"`
	OAST     OASTConfig `json:"oast"`
	Egress   Egress     `json:"egress"`
	// UI는 최초 설치 언어 선택이 반영되는 절이다(v0.4.138): install.sh --lang이 기록하고,
	// server가 시작할 때 settings 테이블에 ui_locale이 없으면 한 번 시딩한다. 업그레이드는 덮어쓰지 않는다.
	UI struct {
		Locale string `json:"locale"`
	} `json:"ui"`
}

// Egress는 출구 관련 파일 수준 설정이다. LLM 등 나머지 출구 정책은 여전히 앱 내부 설정을 쓰며,
// 여기에는 프로세스 시작 전에 적용되어야 하는 투명 프록시 전달(발신 신원 숨김) 설정만 둔다.
type Egress struct {
	Transparent Transparent `json:"transparent"`
}

// Transparent는 투명 프록시 전달 설정이다(egress.transparent 절에 대응).
// 필드 의미는 server 쪽 egress.TransparentConfig와 일대일 대응한다. 이 패키지는 JSON
// 형태만 다루고 검증하지 않는다(검증은 egress 패키지의 Open에서 수행, fail-closed).
type Transparent struct {
	// Enabled는 투명 프록시 전달을 켠다(기본 false). 켜면 Linux에서 raw socket과 DNS도
	// 강제로 프록시 체인에 넣는다. Windows/macOS는 SOCKS5 모드로 낮아진다.
	Enabled bool `json:"enabled"`
	// ListenSocks5는 로컬 SOCKS5 수신 주소다(기본 127.0.0.1:1080).
	ListenSocks5 string `json:"listen_socks5"`
	// ListenTCP는 투명 TCP REDIRECT 수신 주소다(기본 127.0.0.1:1081, Linux 전용).
	ListenTCP string `json:"listen_tcp"`
	// ListenDNS는 DNS 전달 UDP 수신 주소다(기본 127.0.0.1:1053).
	ListenDNS string `json:"listen_dns"`
	// Upstream은 업스트림 프록시 체인 진입점 socks5://[user:pass@]host:port이다. sing-box의 로컬
	// mixed-port는 "sing-box"라고 적거나(server가 시작할 때 현재 포트로 해석) 직접
	// socks5://127.0.0.1:<port>를 적을 수 있고, 외부 socks5 서버를 가리켜도 된다.
	Upstream string `json:"upstream"`
	// RemoteDNS는 원격 DNS 서버 host:port다(기본 1.1.1.1:53, 도메인 이름 가능).
	RemoteDNS string `json:"remote_dns"`
	// NetNS는 선택 사항: iptables 규칙을 적용할 네트워크 네임스페이스(Linux, 비어 있으면 로컬).
	NetNS string `json:"netns"`
	// ApplyIPTables는 플랫폼이 REDIRECT 규칙을 자동으로 걸고 정리할지다(기본 false, 꺼져 있으면
	// 시작 로그에 같은 규칙을 출력해 수동 실행하게 한다). Linux에서만 적용.
	ApplyIPTables bool `json:"apply_iptables"`
	// ExcludeCIDRs는 REDIRECT 예외 대역이다(기본 루프백 + RFC1918 사설망, 전량 강제 차단 시에는 []를 명시).
	ExcludeCIDRs []string `json:"exclude_cidrs"`
}

// BaseDir is the directory that anchors all runtime artifacts (config.json and
// the data/ store). It is the directory the running binary lives in, so a
// distributed executable keeps its files next to itself on any OS (Windows,
// Linux, …) regardless of the working directory it is launched from.
//
// When launched via `go run`, the binary is throwaway: it sits either in a temp
// build dir (cache miss → fresh link) OR straight inside the Go build cache
// (cache hit → run from $GOCACHE/.../...-d). We detect both and fall back to the
// current working directory so dev artifacts (data/, transcripts) and config
// resolve against the project dir, not the throwaway binary's location.
func BaseDir() string {
	exe, err := os.Executable()
	if err != nil {
		return "."
	}
	dir := filepath.Dir(exe)
	if isGoRunDir(dir) {
		return "." // throwaway `go run` binary → use CWD
	}
	return dir
}

// isGoRunDir reports whether dir is where `go run` parked its executable: under
// the system temp dir (cache miss), or anywhere inside a Go build cache
// (…/go-build/…, the cache-hit case — NOT under os.TempDir(), which is why the
// old temp-only check failed intermittently). In both cases the binary is
// throwaway, so config/data must resolve against the CWD.
func isGoRunDir(dir string) bool {
	if tmp := os.TempDir(); tmp != "" {
		if rel, err := filepath.Rel(tmp, dir); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	for _, seg := range strings.Split(filepath.ToSlash(dir), "/") {
		if seg == "go-build" {
			return true
		}
	}
	return false
}

// Path returns the config file path. Resolution order:
//  1. env POJUN_CONFIG (explicit override)
//  2. ./config.json in the current working directory (running from the project
//     dir — robust no matter where `go run` placed the temp/cached binary)
//  3. config.json next to the executable (a distributed binary keeps it beside)
//
// The first existing file wins. If none exist, the CWD path is returned so the
// "not found" message points at the project dir the user most likely expected.
func Path() string {
	if v := strings.TrimSpace(os.Getenv("POJUN_CONFIG")); v != "" {
		return v
	}
	var candidates []string
	if cwd, err := os.Getwd(); err == nil {
		candidates = append(candidates, filepath.Join(cwd, "config.json"))
	}
	candidates = append(candidates, filepath.Join(BaseDir(), "config.json"))
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return candidates[0]
}

// Load reads and parses the config file. A missing/unreadable file yields a zero
// Config (so callers fall back to defaults) rather than an error.
// configErrOnce는 설정 해석 오류를 한 번만 알린다: Load는 여러 곳에서 자주 호출되므로 로그를 반복해 찍는 것은 의미가 없다.
var configErrOnce sync.Once

func Load() Config {
	var c Config
	b, err := os.ReadFile(Path())
	if err != nil {
		return c
	}
	if err := json.Unmarshal(b, &c); err != nil {
		// 조용히 기본값으로 되돌리면 운영자가 전혀 알 수 없으므로 로그를 한 번 남기고, 여전히 0 값을 반환한다.
		configErrOnce.Do(func() {
			log.Printf("[config] 설정 파일 %s 파싱 실패, 기본값으로 폴백함: %v", Path(), err)
		})
		return Config{}
	}
	return c
}

// SkillDir returns the skill root directory with precedence:
//
//	env POJUN_SKILL_DIR  >  config file (skill_dir)  >  BaseDir()/skills
//
// The directory is created if it does not exist.
func SkillDir() string {
	var d string
	if v := strings.TrimSpace(os.Getenv("POJUN_SKILL_DIR")); v != "" {
		d = v
	} else if v := strings.TrimSpace(Load().SkillDir); v != "" {
		d = v
	} else {
		d = filepath.Join(BaseDir(), "skills")
	}
	_ = os.MkdirAll(d, 0o755)
	return d
}

// PostgresDSN resolves the connection string with precedence:
//
//	env POJUN_PG_DSN  >  config file (database.dsn, or assembled from fields)
//
// There is NO built-in fallback: when neither source supplies a database config,
// it returns an error naming the config path it inspected, so startup fails loudly
// instead of silently connecting to a wrong default. source describes where the
// DSN came from (for startup logging).
func PostgresDSN() (dsn, source string, err error) {
	if v := strings.TrimSpace(os.Getenv("POJUN_PG_DSN")); v != "" {
		return v, "환경 변수 POJUN_PG_DSN", nil
	}
	// 테스트 프로세스 표식(엔지니어링 검토 PJ-001): 두 DSN env가 모두 없을 때 TestMain이 켜며,
	// 테스트가 config.json을 통해 조용히 운영 업무 DB에 연결하는 것을 금지한다.
	if os.Getenv("POJUN_TEST_NO_CONFIG_DSN") == "1" {
		return "", "", fmt.Errorf("테스트용 독립 데이터베이스가 설정되지 않았습니다: POJUN_TEST_PG_DSN(권장) 또는 POJUN_PG_DSN을 설정하세요. 테스트 프로세스는 config.json으로 폴백할 수 없습니다(PJ-001)")
	}
	db := Load().Database
	if d := strings.TrimSpace(db.DSN); d != "" {
		return d, "설정 파일 " + Path() + " (database.dsn)", nil
	}
	if db.Host != "" || db.DBName != "" || db.User != "" {
		return db.buildDSN(), "설정 파일 " + Path() + " (database 필드)", nil
	}
	return "", "", fmt.Errorf("데이터베이스 설정을 찾지 못함: 환경 변수 POJUN_PG_DSN이 설정되지 않았고, 설정 파일 %s에 database(dsn 또는 host/user/dbname)가 없습니다. 이 설정 파일을 만들거나 환경 변수를 설정한 뒤 다시 시도하세요", Path())
}

// TestPostgresDSN은 *_test.go 전용이다(엔지니어링 검토 PJ-001 개선):
// POJUN_TEST_PG_DSN(권장)과 POJUN_PG_DSN 두 환경 변수만 인정하며 config.json으로는 절대 되돌아가지 않는다.
// 그렇지 않으면 테스트가 조용히 운영 업무 DB에 연결된다(개발/운영을 같은 머신에 배포하면
// 실제 업무 데이터를 테스트 대상으로 쓰는 셈이다). 둘 다 없으면 오류를 반환하고 호출자가 skip한다.
func TestPostgresDSN() (dsn, source string, err error) {
	if v := strings.TrimSpace(os.Getenv("POJUN_TEST_PG_DSN")); v != "" {
		return v, "환경 변수 POJUN_TEST_PG_DSN", nil
	}
	if v := strings.TrimSpace(os.Getenv("POJUN_PG_DSN")); v != "" {
		return v, "환경 변수 POJUN_PG_DSN", nil
	}
	return "", "", fmt.Errorf("테스트에는 독립 데이터베이스가 필요합니다: POJUN_TEST_PG_DSN(권장) 또는 POJUN_PG_DSN을 설정하세요. 테스트는 config.json으로 폴백할 수 없습니다")
}

func (d Database) buildDSN() string {
	host := d.Host
	if host == "" {
		host = "127.0.0.1"
	}
	port := d.Port
	if port == 0 {
		port = 5432
	}
	ssl := d.SSLMode
	if ssl == "" {
		ssl = "disable"
	}
	u := url.URL{
		Scheme: "postgres",
		Host:   host + ":" + strconv.Itoa(port),
		Path:   "/" + d.DBName,
	}
	if d.User != "" {
		if d.Password != "" {
			u.User = url.UserPassword(d.User, d.Password)
		} else {
			u.User = url.User(d.User)
		}
	}
	u.RawQuery = url.Values{"sslmode": {ssl}}.Encode()
	return u.String()
}

// String is a redacted view of the resolved DSN (password masked) for logging.
func Redact(dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil {
		return dsn
	}
	if u.User != nil {
		if _, hasPw := u.User.Password(); hasPw {
			u.User = url.UserPassword(u.User.Username(), "****")
		}
	}
	return fmt.Sprintf("%s", u.String())
}
