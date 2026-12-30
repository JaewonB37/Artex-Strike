package server

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

// Workspace file manager — browse / view / edit / download / upload / delete the
// shared work dir (s.m.dir), where all agents write their artifacts. Every path is
// confined to the work dir root (traversal via ".." is neutralised). All routes sit
// behind requireAuth (see Handler()).

const (
	maxWorkspaceRead   = 2 << 20   // 2 MiB: files bigger than this aren't inlined for view/edit (download instead)
	maxWorkspaceUpload = 512 << 20 // 512 MiB per upload request
)

// workspaceProtectedDirs는 작업 공간에서 **삭제할 수 없는** 시스템 내부 디렉터리.
//
// 작업 공간 루트는 s.m.dir(data 디렉터리)이며 시스템이 런타임 데이터를 바로 아래에 둠.
// 파일 관리자의 경로 제약은 「루트를 안 벗어남」만 보장하는데 루트 안의 이 하위 디렉터리는
// 시스템이 스스로 쓰는 것: 지우면 재생 불가이거나 다시 만드는 데 오래 걸림.
//
//	traffic          —— 트래픽 수집 DB(실측 3.3G / 34만 건). 지우면 과거 요청
//	                    응답이 전부 유실되고 취약점 보고서의 HTTP 증거 체인이 끊김.
//	evidence         —— 취약점에 바인딩된 트래픽 본문(sha256으로 blob 저장). 지우면
//	                    findings의 바인딩이 모두 널 포인터가 됨.
//	nuclei-templates —— 취약점 템플릿 라이브러리(실측 934M / 14077 템플릿). 지우면
//	                    git clone을 다시 해야 함.
//
// 작업 데이터(tasks / sessions / transcripts)는 이 목록에 **없음**: 특정
// 작업에 속하므로 지우려면 DELETE /api/tasks/{id}의 정식 경로를 타고 작업 공간에서
// 디렉터리 트리를 손쉽게 지우지 않음.
//
// 삭제만 막고 읽기/쓰기는 안 막음 — agent는 이 디렉터리에 써야 함.
// workspaceProtectedDirs에 TOTP 2차 요소 상태 디렉터리 추가(issue #34): 지우면
// 관리자가 2차 요소를 잃음(또는 로그인 불가 인스턴스가 남음).
var workspaceProtectedDirs = []string{"traffic", "evidence", "nuclei-templates", "mfa"}

// workspaceSecretNames는 플랫폼 자체의 키/자격 증명 파일: 작업 공간 **삭제**를 반드시 차단.
// jwt.key는 로그인 token을 자가 서명할 수 있고 vault.key는 자격 증명 보관함 마스터 키 — 파일 관리자로
// 지우면 인증과 암호화의 뿌리가 망가짐(옛 버전/수동 배치로 data 루트 아래 있을 때 대비).
var workspaceSecretNames = map[string]bool{
	"vault.key": true, "jwt.key": true, "sync_ed25519.key": true, "gh.env": true,
	// 사용자 정의 배치에서 config.json을 data 디렉터리에 두면 작업 공간 읽기 API가 일반 파일로
	// 반환(DB DSN 포함). 일회성 비밀번호도 같음. 키처럼 처리(#34, 내부판과 맞춤).
	"config.json": true, "initial-admin-password.txt": true,
}

// wsProtected reports whether an absolute path is one of the protected system
// directories (디렉터리 자체 또는 그 아래).
//
// 판정은 반드시 **심볼릭 링크를 해석한 실제 경로** 기준: 작업 공간의 alias -> traffic은
// 문면상 data/alias지만 실제 쓰기는 traffic으로 떨어짐. 문면 접두로만 판단하면
// 심볼릭 링크에 보호 디렉터리를 관통해 쓰는 길을 남김.
func (s *Server) wsProtected(abs string) bool {
	baseReal := filepath.Clean(s.m.dir)
	if resolved, err := filepath.EvalSymlinks(baseReal); err == nil {
		baseReal = filepath.Clean(resolved)
	}
	real, ok := evalExistingPath(abs)
	if !ok {
		// 해석 불가(권한/이상 경로)면 보수적으로 거부. 정상 쓰기를 막더라도
		// 안전을 증명 못 하는 대상은 통과시키지 않음.
		return true
	}
	for _, name := range workspaceProtectedDirs {
		if pathWithin(filepath.Join(baseReal, name), real) {
			return true
		}
	}
	return false
}

// wsSecret reports whether the path is a platform secret file (by basename after
// symlink resolution, or anything under data/tls — key.pem/ca.key let an attacker
// impersonate site certificates and reuse the ACME account key).
func (s *Server) wsSecret(abs string) bool {
	real, ok := evalExistingPath(abs)
	if !ok {
		return false // 없거나 해석 불가한 대상은 상위에서 404로 처리
	}
	if workspaceSecretNames[strings.ToLower(filepath.Base(real))] {
		return true
	}
	// data/tls 아래 key.pem / ca.key도 플랫폼 자격 증명: 가져가면 사이트 인증서를 사칭하고
	// ACME 계정 개인 키를 재사용할 수 있어 디렉터리 전체를 키로 처리(파일 이름만이 아님).
	baseReal := filepath.Clean(s.m.dir)
	if resolved, err := filepath.EvalSymlinks(baseReal); err == nil {
		baseReal = filepath.Clean(resolved)
	}
	if pathWithin(filepath.Join(baseReal, "mfa"), real) {
		return true
	}
	return pathWithin(filepath.Join(baseReal, "tls"), real)
}

// evalExistingPath resolves abs to its real path. The target itself may not
// exist yet (write/mkdir/upload): resolve the nearest existing ancestor and
// re-append the remaining suffix, so a symlinked parent still resolves to the
// directory the OS will actually write into.
func evalExistingPath(abs string) (string, bool) {
	abs = filepath.Clean(abs)
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved), true
	} else if !os.IsNotExist(err) {
		return "", false
	}
	parent := filepath.Dir(abs)
	for {
		if resolved, err := filepath.EvalSymlinks(parent); err == nil {
			rel, err := filepath.Rel(parent, abs)
			if err != nil {
				return "", false
			}
			return filepath.Clean(filepath.Join(resolved, rel)), true
		} else if !os.IsNotExist(err) {
			return "", false
		}
		next := filepath.Dir(parent)
		if next == parent {
			return "", false
		}
		parent = next
	}
}

// wsResolve maps a user-supplied relative path to an absolute path INSIDE the work
// dir. It returns ok=false if the path would escape the root. filepath.Clean on a
// rooted copy collapses any ".." so nothing can climb above the root.
func (s *Server) wsResolve(rel string) (string, bool) {
	base := filepath.Clean(s.m.dir)
	rel = strings.TrimPrefix(strings.TrimSpace(rel), "/")
	clean := filepath.Clean("/" + rel) // e.g. "/a/../../etc" → "/etc" (still rooted at "/")
	abs := filepath.Clean(filepath.Join(base, clean))
	if abs != base && !strings.HasPrefix(abs, base+string(os.PathSeparator)) {
		return "", false
	}
	// 심볼릭 링크는 두 번째 검증 필요: Clean+HasPrefix는 문면 판단이라 작업 공간 안의 링크가
	// /etc나 JWT key를 가리킬 수 있음. 존재하는 대상은 실제 경로를 해석하고 새 대상은
	// 가장 가까운 존재 부모 디렉터리를 해석한 뒤 수용. check-then-use 방어이며 openat 경쟁 수정은 아님.
	baseReal := base
	if resolved, err := filepath.EvalSymlinks(base); err == nil {
		baseReal = filepath.Clean(resolved)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		if !pathWithin(baseReal, resolved) {
			return "", false
		}
		return abs, true
	} else if !os.IsNotExist(err) {
		return "", false
	}
	// 대상이 아직 없음: 가장 가까운 존재 부모 디렉터리를 검증하고 나머지 접미는 검증된 실제 부모 아래에 생성.
	parent := filepath.Dir(abs)
	for {
		if resolved, err := filepath.EvalSymlinks(parent); err == nil {
			return abs, pathWithin(baseReal, resolved)
		} else if !os.IsNotExist(err) {
			return "", false
		}
		next := filepath.Dir(parent)
		if next == parent {
			return "", false
		}
		parent = next
	}
}

func pathWithin(base, target string) bool {
	base = filepath.Clean(base)
	target = filepath.Clean(target)
	return target == base || strings.HasPrefix(target, base+string(os.PathSeparator))
}

// wsRel renders an absolute path back as a workspace-relative path (forward slashes).
func (s *Server) wsRel(abs string) string {
	base := filepath.Clean(s.m.dir)
	rel, err := filepath.Rel(base, abs)
	if err != nil || rel == "." {
		return ""
	}
	return filepath.ToSlash(rel)
}

type wsEntry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	Dir   bool   `json:"dir"`
	Size  int64  `json:"size"`
	MTime int64  `json:"mtime"` // unix millis
}

// GET /api/workspace/list?path=<rel>
func (s *Server) wsList(w http.ResponseWriter, r *http.Request) {
	abs, ok := s.wsResolve(r.URL.Query().Get("path"))
	if !ok {
		writeErr(w, 400, "잘못된 경로")
		return
	}
	fi, err := os.Stat(abs)
	if err != nil {
		writeErr(w, 404, "경로가 없습니다")
		return
	}
	// 키 디렉터리(data/tls, data/mfa)는 디렉터리 목록도 안 줌: 내용을 못 읽어도
	// 개인 키 파일의 존재, 크기, 갱신 시각을 확인해 후속 공격에 쓸 수 있음.
	if s.wsSecret(abs) {
		writeErr(w, 403, "시스템 키 디렉터리는 탐색할 수 없습니다")
		return
	}
	if !fi.IsDir() {
		writeErr(w, 400, "디렉터리가 아닙니다")
		return
	}
	ents, err := os.ReadDir(abs)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	out := make([]wsEntry, 0, len(ents))
	for _, e := range ents {
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, wsEntry{
			Name:  e.Name(),
			Path:  s.wsRel(filepath.Join(abs, e.Name())),
			Dir:   e.IsDir(),
			Size:  info.Size(),
			MTime: info.ModTime().UnixMilli(),
		})
	}
	// 디렉터리가 앞, 각자 이름순 정렬.
	sort.Slice(out, func(i, j int) bool {
		if out[i].Dir != out[j].Dir {
			return out[i].Dir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	writeJSON(w, 200, map[string]any{"path": s.wsRel(abs), "entries": out})
}

// GET /api/workspace/read?path=<rel> — inline text for view/edit. Binary or oversize
// files return {binary:true}/{too_large:true} with no content (use download instead).
func (s *Server) wsRead(w http.ResponseWriter, r *http.Request) {
	abs, ok := s.wsResolve(r.URL.Query().Get("path"))
	if !ok {
		writeErr(w, 400, "잘못된 경로")
		return
	}
	if s.wsSecret(abs) {
		writeErr(w, 403, "시스템 키 파일은 읽을 수 없습니다")
		return
	}
	fi, err := os.Stat(abs)
	if err != nil {
		writeErr(w, 404, "파일이 없습니다")
		return
	}
	if fi.IsDir() {
		writeErr(w, 400, "디렉터리이므로 파일로 읽을 수 없습니다")
		return
	}
	if fi.Size() > maxWorkspaceRead {
		writeJSON(w, 200, map[string]any{"path": s.wsRel(abs), "size": fi.Size(), "too_large": true, "binary": true})
		return
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		writeJSON(w, 200, map[string]any{"path": s.wsRel(abs), "size": fi.Size(), "binary": true})
		return
	}
	writeJSON(w, 200, map[string]any{"path": s.wsRel(abs), "size": fi.Size(), "binary": false, "content": string(data)})
}

// POST /api/workspace/write  {path, content} — create/overwrite a text file.
func (s *Server) wsWrite(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	abs, ok := s.wsResolve(req.Path)
	if !ok || abs == filepath.Clean(s.m.dir) {
		writeErr(w, 400, "잘못된 경로")
		return
	}
	if s.wsSecret(abs) {
		writeErr(w, 403, "시스템 키 파일은 쓸 수 없습니다")
		return
	}
	// 시스템 데이터 디렉터리의 파일을 덮어써도 데이터가 망가짐(traffic 색인, 증거 blob).
	if s.wsProtected(abs) {
		writeErr(w, 403, "시스템 데이터 디렉터리는 쓸 수 없습니다("+strings.Join(workspaceProtectedDirs, " / ")+"）")
		return
	}
	if fi, err := os.Stat(abs); err == nil && fi.IsDir() {
		writeErr(w, 400, "대상이 디렉터리입니다")
		return
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if err := os.WriteFile(abs, []byte(req.Content), 0o644); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "path": s.wsRel(abs)})
}

// POST /api/workspace/mkdir  {path}
func (s *Server) wsMkdir(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	abs, ok := s.wsResolve(req.Path)
	if !ok || abs == filepath.Clean(s.m.dir) {
		writeErr(w, 400, "잘못된 경로")
		return
	}
	if s.wsSecret(abs) {
		writeErr(w, 403, "플랫폼 키 디렉터리는 쓸 수 없습니다")
		return
	}
	if s.wsProtected(abs) {
		writeErr(w, 403, "시스템 데이터 디렉터리는 쓸 수 없습니다("+strings.Join(workspaceProtectedDirs, " / ")+"）")
		return
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "path": s.wsRel(abs)})
}

// DELETE /api/workspace/delete?path=<rel> — removes a file or a directory tree
// (confined to the work dir; the root itself can't be deleted).
func (s *Server) wsDelete(w http.ResponseWriter, r *http.Request) {
	abs, ok := s.wsResolve(r.URL.Query().Get("path"))
	if !ok {
		writeErr(w, 400, "잘못된 경로")
		return
	}
	if abs == filepath.Clean(s.m.dir) {
		writeErr(w, 400, "작업 공간 루트 디렉터리는 삭제할 수 없습니다")
		return
	}
	if s.wsProtected(abs) {
		writeErr(w, 403, "시스템 데이터 디렉터리는 삭제할 수 없습니다("+strings.Join(workspaceProtectedDirs, " / ")+"）")
		return
	}
	if s.wsSecret(abs) {
		writeErr(w, 403, "플랫폼 키 파일은 삭제할 수 없습니다")
		return
	}
	if _, err := os.Stat(abs); err != nil {
		writeErr(w, 404, "경로가 없습니다")
		return
	}
	if err := os.RemoveAll(abs); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// GET /api/workspace/download?path=<rel> — stream a file as an attachment.
func (s *Server) wsDownload(w http.ResponseWriter, r *http.Request) {
	abs, ok := s.wsResolve(r.URL.Query().Get("path"))
	if !ok {
		writeErr(w, 400, "잘못된 경로")
		return
	}
	if s.wsSecret(abs) {
		writeErr(w, 403, "시스템 키 파일은 다운로드할 수 없습니다")
		return
	}
	fi, err := os.Stat(abs)
	if err != nil || fi.IsDir() {
		writeErr(w, 404, "파일이 없습니다")
		return
	}
	name := filepath.Base(abs)
	// RFC 5987 filename* keeps non-ASCII names intact; plain filename is the fallback.
	w.Header().Set("Content-Disposition", "attachment; filename=\""+sanitizeFilename(name)+"\"; filename*=UTF-8''"+url.PathEscape(name))
	http.ServeFile(w, r, abs)
}

// POST /api/workspace/upload?path=<dir> — multipart form field "file" (one or more).
func (s *Server) wsUpload(w http.ResponseWriter, r *http.Request) {
	dirAbs, ok := s.wsResolve(r.URL.Query().Get("path"))
	if !ok {
		writeErr(w, 400, "잘못된 경로")
		return
	}
	if s.wsProtected(dirAbs) {
		writeErr(w, 403, "시스템 데이터 디렉터리는 쓸 수 없습니다("+strings.Join(workspaceProtectedDirs, " / ")+"）")
		return
	}
	if fi, err := os.Stat(dirAbs); err != nil || !fi.IsDir() {
		writeErr(w, 400, "대상 디렉터리가 없습니다")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxWorkspaceUpload)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeErr(w, 400, "업로드 파싱 실패 또는 크기 제한 초과: "+err.Error())
		return
	}
	files := r.MultipartForm.File["file"]
	if len(files) == 0 {
		writeErr(w, 400, "업로드 파일이 없습니다(폼 필드 file)")
		return
	}
	saved := 0
	for _, hdr := range files {
		name := filepath.Base(hdr.Filename) // strip any path component
		if name == "" || name == "." || name == ".." {
			continue
		}
		destAbs, okd := s.wsResolve(filepath.Join(s.wsRel(dirAbs), name))
		if s.wsSecret(destAbs) {
			writeErr(w, 403, "플랫폼 키 파일은 쓸 수 없습니다")
			continue
		}
		if !okd {
			continue
		}
		// 디렉터리 자체는 안전해도 같은 이름 파일이 보호 디렉터리를 가리키는 심볼릭 링크일 수 있음. 각
		// 최종 대상을 실제 경로로 한 번 더 확인해야 함.
		if s.wsProtected(destAbs) {
			writeErr(w, 403, "시스템 데이터 디렉터리는 쓸 수 없습니다("+strings.Join(workspaceProtectedDirs, " / ")+"）")
			return
		}
		if err := saveUpload(hdr, destAbs); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		saved++
	}
	writeJSON(w, 200, map[string]any{"uploaded": saved})
}

func saveUpload(hdr *multipart.FileHeader, dest string) error {
	src, err := hdr.Open()
	if err != nil {
		return err
	}
	defer src.Close()
	out, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, src)
	return err
}

// sanitizeFilename strips characters unsafe for a Content-Disposition filename token.
func sanitizeFilename(name string) string {
	name = strings.ReplaceAll(name, "\"", "")
	name = strings.ReplaceAll(name, "\\", "")
	name = strings.ReplaceAll(name, "\n", "")
	name = strings.ReplaceAll(name, "\r", "")
	return name
}
