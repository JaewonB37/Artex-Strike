// pojun-maint는 오프라인 유지보수 도구다(v0.4.13): 기존 배포에 일회성 데이터 보정을 하며
// Web 로그인을 거치지 않는다. 작업은 두 종류다:
//
//	pojun-maint scan-artifacts  --config /opt/pojun/config.json
//	 모든 작업 디렉터리의 과거 이미지를 스캔해 증거 첨부로 추가 등록한다(v0.4.10의
//	 POST /api/tasks/{id}/artifacts/scan과 같은 로직이며 옛 작업을 일괄 보충할 때 쓴다).
//
//	pojun-maint reset-prompts --config /opt/pojun/config.json [--force]
//	 내장 agent 프롬프트를 현재 바이너리의 내장 버전으로 갱신한다(옛 DB의 prompt는 처음 설치했을 때의
//	 옛 버전이며 새 버전이 자동으로 덮어쓰지 않는다). 기본은 차이만 보고하고, --force를 줘야 다시 쓴다(해당
//	 agent의 사용자 편집을 덮어쓰므로 주의).
//
//	pojun-maint idscan --config /opt/pojun/config.json [--db FILE] [--out FILE]
//	 트래픽 인덱스를 오프라인 읽기 전용으로 스캔해 브랜드/역량/도구 기본값의 적중과 녹화 커버율을 통계한다(issue #40).
//	 PostgreSQL에 연결하지 않고, 네트워크 요청을 보내지 않고, 트래픽 DB에 쓰지 않는다.
package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/chu0119/pojun/agent"
	"github.com/chu0119/pojun/db"
	"github.com/chu0119/pojun/docpreview"
	"golang.org/x/crypto/bcrypt"
)

const (
	maxPerRun    = 60 // 한 번의 스캔에서 추가하는 최대 수. 임시 파일이 한꺼번에 모두 들어오는 것을 막는다
	artifactsDir = "artifacts"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: pojun-maint <scan-artifacts|previews|reset-prompts|reset-admin-password|reset-admin-mfa|fix-permissions|scope-audit|idscan|bench|library> --config <config.json> [--force] [--out file]")
		os.Exit(2)
	}
	cmd := os.Args[1]
	// idscan is offline and read-only: it needs neither PostgreSQL nor the shared
	// flag set (whose ExitOnError would reject --db/--tiers/--task-map with exit 2).
	if cmd == "idscan" {
		runIDScan(os.Args[2:])
		return
	}
	// library의 하위 명령은 각자 flag 집합이 있고 lint는 데이터베이스가 필요 없다.
	if cmd == "library" {
		runLibrary(os.Args[2:])
		return
	}
	// bench도 독립된 flag 집합이다: score/compare/validate는 각자 인자가 있어
	// scan-artifacts의 공용 flag와 섞을 수 없다.
	if cmd == "bench" {
		runBench(os.Args[2:])
		return
	}
	// 비상 조치: TOTP 상태를 삭제하고 jwt.key를 교체한다. 데이터베이스 연결이 필요 없다.
	if os.Args[1] == "reset-admin-mfa" {
		runResetAdminMFA(os.Args[2:])
		return
	}
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	cfgPath := fs.String("config", "/opt/pojun/config.json", "POJUN config.json 경로")
	dataDir := fs.String("data", "", "데이터 디렉터리(기본값은 config 디렉터리 아래 data)")
	force := fs.Bool("force", false, "reset-prompts: 사용자 편집을 덮어씀; previews: 이미 ready된 미리보기를 재생성")
	clearMFA := fs.Bool("clear-mfa", false, "reset-admin-password: TOTP 제2 요소도 함께 제거")
	taskID := fs.Int64("task", 0, "previews: 지정한 작업 ID만 처리")
	all := fs.Bool("all", false, "previews: 모든 작업 처리")
	outPath := fs.String("out", "", "scope-audit: 행별 결과를 JSON 파일로 기록(읽기 전용, 어떤 데이터도 삭제하지 않음)")
	_ = fs.Parse(os.Args[2:])

	dsn, err := loadDSN(*cfgPath)
	if err != nil {
		fail(err)
	}
	pg, err := db.Open(dsn)
	if err != nil {
		fail(fmt.Errorf("데이터베이스 연결 실패: %w", err))
	}
	if *dataDir == "" {
		*dataDir = filepath.Join(filepath.Dir(*cfgPath), "data")
	}
	if err := pg.EnsureTaskArtifactsTable(); err != nil {
		fail(fmt.Errorf("테이블 생성 실패: %w", err))
	}

	switch cmd {
	case "scan-artifacts":
		scanArtifacts(pg, *dataDir)
	case "previews":
		generatePreviews(pg, *dataDir, *taskID, *all, *force)
	case "reset-prompts":
		resetPrompts(pg, *force)
	case "reset-admin-password":
		resetAdminPassword(pg, *cfgPath, *dataDir, *clearMFA)
	case "fix-permissions":
		fixArtifactPermissions(*dataDir)
	case "scope-audit":
		auditAutoScope(pg, *outPath)
	default:
		fmt.Fprintln(os.Stderr, "unknown command:", cmd)
		os.Exit(2)
	}
}

// auditAutoScope는 자동 범위 귀속 규칙으로 source=auto 범위 행을 재생해
// 「유지해야 함/정리 권장」 목록을 출력한다. 읽기 전용이며, 삭제하려면 반드시 먼저 pg_dump로 백업하고 사람이 확인한 뒤 실행해야 한다.
func auditAutoScope(pg *db.DB, outPath string) {
	items, err := pg.Assets().AuditAutoScope()
	if err != nil {
		fail(fmt.Errorf("감사 실패: %w", err))
	}
	byReason := map[string]int{}
	tasks := map[int64]bool{}
	bad := 0
	for _, it := range items {
		byReason[it.Reason]++
		tasks[it.TaskID] = true
		if !it.Allowed {
			bad++
		}
	}
	fmt.Printf("auto 범위 행 %d(작업 %d개): 유지해야 함 %d, 정리 권장 %d\n", len(items), len(tasks), len(items)-bad, bad)
	for _, reason := range []string{"ok", "no-baseline", "infra-blacklist", "outside-baseline"} {
		if n := byReason[reason]; n > 0 {
			fmt.Printf("  %-18s %d\n", reason, n)
		}
	}
	if bad > 0 {
		fmt.Println("\n정리 권장(상위 50건만 나열; --out으로 전체 JSON 확보 가능):")
		shown := 0
		for _, it := range items {
			if it.Allowed {
				continue
			}
			target := it.Domain
			if target == "" {
				target = it.Net
			}
			fmt.Printf("  task=%d kind=%s value=%s reason=%s\n", it.TaskID, it.Kind, target, it.Reason)
			shown++
			if shown >= 50 {
				break
			}
		}
	}
	if outPath != "" {
		raw, err := json.MarshalIndent(items, "", "  ")
		if err != nil {
			fail(err)
		}
		if err := os.WriteFile(outPath, raw, 0o600); err != nil {
			fail(err)
		}
		fmt.Printf("\n전체 목록을 %s에 기록함(0600)\n", outPath)
	}
	fmt.Println("\n주의: 이 명령은 읽기 전용이며 어떤 범위 행도 삭제하지 않습니다; 정리는 먼저 백업하고 수동 확인이 필요합니다.")
}

func fail(err error) {
	fmt.Fprintf(os.Stderr, "[x] %v\n", err)
	os.Exit(1)
}

// loadDSN은 config.json의 database 절에서 DSN을 만든다(서버와 같은 원천).
func loadDSN(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("설정 읽기 실패: %w", err)
	}
	var c struct {
		Database struct {
			DSN      string `json:"dsn"`
			Host     string `json:"host"`
			Port     int    `json:"port"`
			User     string `json:"user"`
			Password string `json:"password"`
			DBName   string `json:"dbname"`
			SSLMode  string `json:"sslmode"`
		} `json:"database"`
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return "", err
	}
	d := c.Database
	// config.PostgresDSN과 일관되게 유지한다: install.sh 외의 배포 방식에서는 dsn을 직접 적을 수 있다.
	if strings.TrimSpace(d.DSN) != "" {
		return strings.TrimSpace(d.DSN), nil
	}
	if d.Host == "" || d.User == "" || d.DBName == "" {
		return "", fmt.Errorf("config.json에 database 설정이 없습니다")
	}
	if d.Port == 0 {
		d.Port = 5432
	}
	if d.SSLMode == "" {
		d.SSLMode = "disable"
	}
	return fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=%s",
		d.Host, d.Port, d.User, d.Password, d.DBName, d.SSLMode), nil
}

// scanArtifacts는 모든 작업 디렉터리를 스캔해 이미지를 추가 등록한다(중복 제거/수량 제한/artifacts 자체는 무시).
func scanArtifacts(pg *db.DB, dataDir string) {
	tasks, err := pg.ListTasks()
	if err != nil {
		fail(fmt.Errorf("작업 읽기 실패: %w", err))
	}
	totalAdded, totalSkipped := 0, 0
	for _, t := range tasks {
		taskID := strconv.FormatInt(t.ID, 10)
		root := filepath.Join(dataDir, "tasks", taskID)
		artDir := filepath.Join(root, artifactsDir)
		if _, err := os.Stat(root); err != nil {
			continue
		}
		existing := map[string]bool{}
		if list, e := pg.ListTaskArtifacts(taskID); e == nil {
			for _, a := range list {
				existing[a.SHA256] = true
			}
		}
		count, bytesUsed, _ := pg.CountTaskArtifacts(taskID)
		// #50: 한도는 서버와 같은 원천을 쓴다(settings로 덮어쓸 수 있으며 더는 상수를 따로 복사하지 않는다).
		maxCount, maxBytes := pg.ArtifactQuota()
		added, skipped := 0, 0
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil
			}
			if d.IsDir() {
				if path == artDir {
					return filepath.SkipDir
				}
				return nil
			}
			if d.Type()&os.ModeSymlink != 0 {
				return nil
			}
			switch strings.ToLower(filepath.Ext(path)) {
			case ".png", ".jpg", ".jpeg", ".gif", ".webp",
				".pdf", ".doc", ".docx", ".odt", ".rtf",
				".xls", ".xlsx", ".ods", ".csv",
				".ppt", ".pptx", ".odp":
			default:
				return nil
			}
			info, e := d.Info()
			if e != nil || info.Size() <= 0 || info.Size() > db.ArtifactMaxFileBytesDefault {
				return nil
			}
			if added >= maxPerRun || count+added >= maxCount {
				return nil
			}
			if bytesUsed+info.Size() > maxBytes {
				return nil
			}
			sha, e := fileSHA(path)
			if e != nil {
				return nil
			}
			if existing[sha] {
				skipped++
				return nil
			}
			if e := register(pg, dataDir, taskID, path, root, sha, info.Size()); e != nil {
				fmt.Printf("  [warn] task %s %s: %v\n", taskID, filepath.Base(path), e)
				return nil
			}
			existing[sha] = true
			bytesUsed += info.Size()
			added++
			return nil
		})
		if added > 0 || skipped > 0 {
			fmt.Printf("[task %s] %d장 보완 등록, 중복 %d장 건너뜀\n", taskID, added, skipped)
		}
		totalAdded += added
		totalSkipped += skipped
	}
	fmt.Printf("\n완료: 총 %d장 보완 등록, %d장 건너뜀\n", totalAdded, totalSkipped)
}

// generatePreviews는 과거 Office/PDF 첨부에 샘플 미리보기를 보충 생성한다(v0.4.21).
// 사용법: --task <id> 또는 --all. --force는 이미 ready인 것도 다시 생성한다.
func generatePreviews(pg *db.DB, dataDir string, onlyTask int64, all, force bool) {
	fmt.Printf("[previews] LibreOffice/pdftoppm 가용성: soffice=%v pdftoppm=%v\n", func() bool {
		s, _ := docpreview.Available()
		return s
	}(), func() bool {
		_, p := docpreview.Available()
		return p
	}())
	var taskIDs []string
	if onlyTask > 0 {
		taskIDs = []string{strconv.FormatInt(onlyTask, 10)}
	} else if all {
		ids, err := pg.ListArtifactTaskIDs()
		if err != nil {
			fail(err)
		}
		taskIDs = ids
	} else {
		fail(fmt.Errorf("previews에는 --task <id> 또는 --all이 필요합니다"))
	}
	totalReady, totalSkip, totalFail := 0, 0, 0
	for _, taskID := range taskIDs {
		list, err := pg.ListTaskArtifacts(taskID)
		if err != nil {
			fmt.Printf("[task %s] 첨부 읽기 실패: %v\n", taskID, err)
			continue
		}
		for _, a := range list {
			if !docpreview.Supports(a.Name) {
				continue
			}
			if !force && a.PreviewState == "ready" && a.PreviewPages > 0 {
				totalSkip++
				continue
			}
			src := filepath.Join(dataDir, a.Storage)
			outDir := filepath.Join(dataDir, "tasks", taskID, "artifacts", "previews", strconv.FormatInt(a.ID, 10))
			pages, err := docpreview.Generate(context.Background(), src, outDir, docpreview.DefaultPages)
			if err != nil {
				state := "failed"
				if errors.Is(err, docpreview.ErrSofficeMissing) || errors.Is(err, docpreview.ErrPdftoppmMissing) {
					state = "skipped"
				}
				_ = pg.SetTaskArtifactPreview(a.ID, state, 0, err.Error())
				fmt.Printf("[task %s] #%d %s → %s：%v\n", taskID, a.ID, a.Name, state, err)
				totalFail++
				continue
			}
			_ = pg.SetTaskArtifactPreview(a.ID, "ready", pages, "")
			fmt.Printf("[task %s] #%d %s → ready(%d페이지)\n", taskID, a.ID, a.Name, pages)
			totalReady++
		}
	}
	fmt.Printf("\n완료: 생성 %d, 건너뜀 %d, 실패 %d\n", totalReady, totalSkip, totalFail)
}

func fileSHA(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func register(pg *db.DB, dataDir, taskID, path, taskRoot, sha string, size int64) error {
	base := filepath.Base(path)
	name := base
	if decoded, err := url.QueryUnescape(base); err == nil && decoded != "" {
		name = decoded
	}
	rel, _ := filepath.Rel(taskRoot, path)
	dstRel := filepath.Join("tasks", taskID, artifactsDir,
		fmt.Sprintf("%d-%s", time.Now().UnixNano(), sanitize(name)))
	dst := filepath.Join(dataDir, dstRel)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	// 0644: pojun-maint를 root로 실행할 때 0600이면 서비스 프로세스(pojun 사용자)가
	// 읽지 못해 http.ServeFile이 바로 403 「이미지를 열 수 없음」을 낸다. v0.4.18에서 수정.
	// 디렉터리 자체는 700이고 pojun 소유이므로 파일 0644가 다른 사용자에게 노출되지 않는다.
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		return err
	}
	kind, mime := kindByExt(name)
	a := &db.TaskArtifact{
		TaskID: taskID, Name: name, Kind: kind, Mime: mime,
		SizeBytes: size, SHA256: sha, Note: "작업 디렉터리 이력 파일:" + rel,
		Storage: dstRel,
	}
	if err := pg.InsertTaskArtifact(context.Background(), a); err != nil {
		_ = os.Remove(dst)
		return err
	}
	return nil
}

func sanitize(name string) string {
	name = strings.ReplaceAll(name, "/", "_")
	name = strings.ReplaceAll(name, "\\", "_")
	return name
}

func kindByExt(name string) (string, string) {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png":
		return "image", "image/png"
	case ".jpg", ".jpeg":
		return "image", "image/jpeg"
	case ".gif":
		return "image", "image/gif"
	case ".webp":
		return "image", "image/webp"
	}
	return "other", "application/octet-stream"
}

// resetPrompts는 내장 agent 프롬프트를 현재 바이너리 버전과 비교하고 선택적으로 다시 쓴다.
func resetPrompts(pg *db.DB, force bool) {
	seeds := agent.BuiltinPromptSeeds()
	// reporter / retester는 BuiltinPromptSeeds에 없다(server가
	// first-insert 때 자체 상수로 seed한다). 유지보수 시에는 함께 비교와 다시 쓰기에 포함한다.
	seeds["reporter"] = agent.ReporterDefaultPrompt
	seeds["retester"] = agent.RetesterDefaultPrompt
	list, err := pg.ListAgents()
	if err != nil {
		fail(fmt.Errorf("agents 읽기 실패: %w", err))
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Key < list[j].Key })
	changed := 0
	for _, a := range list {
		tmpl, ok := seeds[a.Key]
		if !ok {
			continue
		}
		cur, err := pg.CurrentPrompt(a.ID)
		if err != nil {
			cur = ""
		}
		if cur == tmpl {
			fmt.Printf("[%s] 이미 최신\n", a.Key)
			continue
		}
		changed++
		if !force {
			fmt.Printf("[%s] 내장 버전과 다름(현재 %d바이트, 내장 %d바이트); --force를 붙여 되쓰기\n",
				a.Key, len(cur), len(tmpl))
			continue
		}
		ver, err := pg.ResetPromptToDefault(a.ID, tmpl)
		if err != nil {
			fmt.Printf("[%s] 되쓰기 실패: %v\n", a.Key, err)
			continue
		}
		fmt.Printf("[%s] 내장 버전 v%d로 업데이트함\n", a.Key, ver)
	}
	fmt.Printf("\n완료: agent %d개에 차이 있음\n", changed)
}

// fixArtifactPermissions는 과거 첨부의 권한을 고친다(v0.4.18): 초기 pojun-maint는 root로
// 0600 첨부를 썼고 서비스 프로세스(pojun 사용자)가 읽지 못해 이미지가 403이 났다. 모두
// 디렉터리 0750 / 파일 0644로 바꾼다(artifacts 디렉터리는 작업 디렉터리 아래에 있어 외부에 노출되지 않는다).
func fixArtifactPermissions(dataDir string) {
	root := filepath.Join(dataDir, "tasks")
	fixed := 0
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			if d.Name() == artifactsDir {
				_ = os.Chmod(path, 0o750)
			}
			return nil
		}
		if filepath.Base(filepath.Dir(path)) != artifactsDir {
			return nil
		}
		if err := os.Chmod(path, 0o644); err == nil {
			fixed++
		}
		return nil
	})
	fmt.Printf("완료: 첨부 파일 권한 %d개 수정(디렉터리 0750 / 파일 0644)\n", fixed)
}

// resetAdminPassword는 관리자 비밀번호를 오프라인에서 재설정한다(v0.9.56).
// 16자리 일회용 비밀번호를 생성하고 "비밀번호 변경 필수" 표시를 설정하며 jwt.key를 교체한다(시작 후 옛 세션은 모두 무효).
// 관리자가 콘솔에 출력된 일회용 비밀번호를 잃어버렸거나 모든 세션을 강제로 회수해야 할 때 쓴다.
func resetAdminPassword(pg *db.DB, cfgPath, dataDir string, clearMFA bool) {
	const chars = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	gen := func(n int) string {
		buf := make([]byte, n)
		for i := range buf {
			idx, err := rand.Int(rand.Reader, big.NewInt(int64(len(chars))))
			if err != nil {
				fail(fmt.Errorf("랜덤 문자열 생성 실패: %w", err))
			}
			buf[i] = chars[idx.Int64()]
		}
		return string(buf)
	}

	pw := gen(16)
	hash, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	if err != nil {
		fail(fmt.Errorf("비밀번호 암호화 실패: %w", err))
	}
	if err := pg.SetSetting("auth.password_hash", string(hash)); err != nil {
		fail(fmt.Errorf("관리자 비밀번호 쓰기 실패: %w", err))
	}
	// 서명 key 교체: 서비스를 재시작하면 새 key를 읽어 발급된 모든 token이 즉시 무효가 된다.
	// 일반 설치는 config.json이 바이너리와 함께 /opt/pojun에 있다. 사용자 배치에서 config를
	// 다른 곳에 두면 이 파일이 서비스 keyDir과 같은 원천을 쓰도록 해야 한다.
	keyPath := filepath.Join(filepath.Dir(cfgPath), "jwt.key")
	if err := os.WriteFile(keyPath, []byte(gen(32)), 0o600); err != nil {
		fmt.Fprintf(os.Stderr, "경고: jwt.key 교체 실패(이전 token은 여전히 유효): %v\n", err)
	}
	content := fmt.Sprintf("사용자명: POJUN\n일회용 비밀번호: %s\n로그인 후 즉시 비밀번호를 변경해야 합니다; 변경 성공 시 이 파일은 자동 삭제됩니다.\n", pw)
	path := filepath.Join(dataDir, "initial-admin-password.txt")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		fmt.Fprintf(os.Stderr, "경고: 비밀번호 파일 쓰기 실패: %v\n", err)
	}
	fmt.Printf("관리자 비밀번호가 재설정됨(pojun 서비스 재시작 후 적용):\n사용자명: POJUN\n일회용 비밀번호: %s\n파일: %s (0600)\n", pw, path)
	if clearMFA {
		totpPath := filepath.Join(dataDir, "mfa", "totp.json")
		if err := os.Remove(totpPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(os.Stderr, "경고: TOTP 상태 제거 실패: %v\n", err)
		}
		fmt.Println("TOTP 제2 요소가 제거됨(상태 파일 삭제, 즉시 적용).")
	}
}

// runResetAdminMFA는 기기를 분실했을 때의 로컬 비상 조치다: data/mfa/totp.json을 삭제하고
// jwt.key를 교체한다. HTTP 우회 경로는 전혀 받지 않으며 이 머신의 root/pojun 사용자만 실행할 수 있다.
func runResetAdminMFA(args []string) {
	fs := flag.NewFlagSet("reset-admin-mfa", flag.ExitOnError)
	cfgPath := fs.String("config", "/opt/pojun/config.json", "POJUN config.json 경로")
	dataDir := fs.String("data", "", "데이터 디렉터리(기본값은 config 디렉터리 아래 data)")
	_ = fs.Parse(args)
	if *dataDir == "" {
		*dataDir = filepath.Join(filepath.Dir(*cfgPath), "data")
	}
	totpPath := filepath.Join(*dataDir, "mfa", "totp.json")
	if err := os.Remove(totpPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		fail(fmt.Errorf("TOTP 상태 삭제 실패: %w", err))
	}
	const chars = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	buf := make([]byte, 32)
	for i := range buf {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(chars))))
		if err != nil {
			fail(fmt.Errorf("jwt key 생성 실패: %w", err))
		}
		buf[i] = chars[n.Int64()]
	}
	keyPath := filepath.Join(filepath.Dir(*cfgPath), "jwt.key")
	if err := os.WriteFile(keyPath, buf, 0o600); err != nil {
		fmt.Fprintf(os.Stderr, "경고: jwt.key 교체 실패(이전 token은 여전히 유효): %v\n", err)
	}
	fmt.Printf("TOTP 상태 삭제함: %s\njwt.key 교체함: %s\nTOTP 삭제는 즉시 적용; JWT 교체는 pojun 서비스 재시작 후 적용.\n", totpPath, keyPath)
}
