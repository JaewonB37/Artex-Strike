package server

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/chu0119/pojun/db"
	"github.com/chu0119/pojun/docpreview"
)

// 증거 첨부 한도(v0.5.0). 기본 「샘플 전략」: worker는 증명용 샘플만 저장하고 전체 데이터는 작업
// 작업 디렉터리에 남겨 보고서와 함께 배포하지 않는다. 한도는 전량 PII/초대형 파일의 오저장을 막는다.
const (
	maxArtifactFileBytes = 20 << 20  // 파일당 20MB
	maxTaskArtifactCount = 300       // 작업당 최대 300개(실전 작업의 증거가 100을 자주 넘음)
	maxTaskArtifactBytes = 500 << 20 // 작업당 총량 500MB
)

// artifactKindByExt는 확장자로 첨부 유형을 추정(보고서의 구역 표시용).
func artifactKindByExt(name string) (kind, mime string) {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png":
		return "image", "image/png"
	case ".jpg", ".jpeg":
		return "image", "image/jpeg"
	case ".gif":
		return "image", "image/gif"
	case ".webp":
		return "image", "image/webp"
	case ".json":
		return "data", "application/json"
	case ".csv":
		return "spreadsheet", "text/csv"
	case ".txt", ".log":
		return "log", "text/plain"
	case ".html", ".htm":
		return "html", "text/html"
	case ".xml":
		return "data", "application/xml"
	case ".pdf":
		return "pdf", "application/pdf"
	case ".doc":
		return "document", "application/msword"
	case ".docx":
		return "document", "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	case ".odt":
		return "document", "application/vnd.oasis.opendocument.text"
	case ".rtf":
		return "document", "application/rtf"
	case ".xls":
		return "spreadsheet", "application/vnd.ms-excel"
	case ".xlsx":
		return "spreadsheet", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	case ".ods":
		return "spreadsheet", "application/vnd.oasis.opendocument.spreadsheet"
	case ".ppt":
		return "presentation", "application/vnd.ms-powerpoint"
	case ".pptx":
		return "presentation", "application/vnd.openxmlformats-officedocument.presentationml.presentation"
	case ".odp":
		return "presentation", "application/vnd.oasis.opendocument.presentation"
	}
	return "other", "application/octet-stream"
}

// sanitizeArtifactName은 경로 구분자와 제어 문자를 제거하고 길이를 제한.
func sanitizeArtifactName(name string) string {
	name = strings.ReplaceAll(name, "\\", "_")
	name = strings.ReplaceAll(name, "/", "_")
	name = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		name = "artifact"
	}
	if len([]rune(name)) > 120 {
		name = string([]rune(name)[:120])
	}
	return name
}

// taskArtifactsDir 작업의 첨부 디렉터리(data/tasks/<taskID>/artifacts).
func (s *Server) taskArtifactsDir(taskID string) string {
	return filepath.Join(s.m.dir, "tasks", taskID, "artifacts")
}

// resolveArtifactPath는 증거 파일 경로를 해석: runDir 상대이며 ..로 작업 루트로 돌아가는 것은 허용
// (worker가 tasks/<id>/i<N>/에서 tasks/<id>/miniapp/<appid>/source/... 를 등록하는 등).
// 그러나 최종은 taskRoot 안이어야 한다. 양쪽을 symlink 해석한 뒤 비교해 링크로 작업 디렉터리를
// 벗어나는 것을 막는다.
func resolveArtifactPath(taskRoot, runDir, relPath string) (string, error) {
	if strings.TrimSpace(relPath) == "" {
		return "", fmt.Errorf("path는 비어 있을 수 없습니다")
	}
	if strings.TrimSpace(runDir) == "" {
		return "", fmt.Errorf("runDir은 비어 있을 수 없습니다")
	}
	clean := filepath.Clean(relPath)
	if filepath.IsAbs(clean) {
		return "", fmt.Errorf("path는 상대 경로여야 합니다(runDir 또는 작업 루트 기준)")
	}
	abs := filepath.Join(runDir, clean)
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	root := taskRoot
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path가 작업 디렉터리 범위를 벗어났습니다")
	}
	return abs, nil
}

// RecordArtifact는 작업 작업 디렉터리의 파일 하나를 증거 첨부로 등록: 경로 경계와 한도 검사 →
// sha256 계산(같은 작업 같은 내용 중복 제거) → 작업 첨부 디렉터리로 복사 → DB 저장.
// relPath는 runDir(worker의 작업 디렉터리) 상대이며 tasks/<taskID>/ 안이어야 한다.
func (s *Server) RecordArtifact(taskID, findingID int64, runDir, relPath, name, kind, sourceURL, note string) (*db.TaskArtifact, error) {
	pg := s.m.PG()
	if pg == nil {
		return nil, fmt.Errorf("PG를 사용할 수 없습니다")
	}
	taskKey := strconv.FormatInt(taskID, 10)
	taskRoot := filepath.Join(s.m.dir, "tasks", taskKey)
	abs, err := resolveArtifactPath(taskRoot, runDir, relPath)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, fmt.Errorf("파일이 없거나 읽을 수 없습니다: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("일반 파일만 지원합니다")
	}
	if info.Size() <= 0 {
		return nil, fmt.Errorf("파일이 비어 있습니다")
	}
	if info.Size() > maxArtifactFileBytes {
		return nil, fmt.Errorf("파일이 단일 첨부 상한(20MB)을 초과합니다: %d바이트", info.Size())
	}
	// 할당량과 중복 제거는 같은 트랜잭션 안이어야 한다(db.InsertTaskArtifactWithinQuota 참조).
	// 여기서는 파일 수준 검사만 해 COUNT와 INSERT 사이의 동시성 창을 피한다.
	return s.recordArtifactAbs(abs, taskKey, findingID, name, kind, sourceURL, note, info.Size())
}

// listTaskArtifacts 작업 첨부 목록(저장 경로 제외).
func (s *Server) listTaskArtifacts(w http.ResponseWriter, r *http.Request) {
	taskID := r.PathValue("id")
	pg := s.m.PG()
	if pg == nil {
		writeErr(w, 500, "PG를 사용할 수 없습니다")
		return
	}
	list, err := pg.ListTaskArtifacts(taskID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if list == nil {
		list = []db.TaskArtifact{}
	}
	// #50: 할당량을 목록과 함께 반환해 프런트엔드와 list_artifacts 도구가 남은 공간을 볼 수 있다.
	count, bytes, _ := pg.CountTaskArtifacts(taskID)
	maxCount, maxBytes := pg.ArtifactQuota()
	writeJSON(w, 200, map[string]any{
		"artifacts": list,
		"quota": map[string]any{
			"count": count, "bytes": bytes,
			"max_count": maxCount, "max_bytes": maxBytes,
		},
	})
}

// deleteTaskArtifact는 작업 첨부 하나를 삭제(#50: 예전 오류 문구는 「삭제하라」였는데 삭제 기능이 없었음).
// 먼저 DB 행(task_id 한정)을 지우고 파일 삭제. 파일 삭제 실패는 로그만 — 할당량은 이미 풀려 롤백 안 함.
func (s *Server) deleteTaskArtifact(w http.ResponseWriter, r *http.Request) {
	taskID := r.PathValue("id")
	aid, err := strconv.ParseInt(r.PathValue("aid"), 10, 64)
	if err != nil || aid <= 0 {
		writeErr(w, 400, "잘못된 첨부 ID")
		return
	}
	pg := s.m.PG()
	if pg == nil {
		writeErr(w, 500, "PG를 사용할 수 없습니다")
		return
	}
	path, size, err := pg.DeleteTaskArtifact(taskID, aid)
	if err != nil {
		writeErr(w, 404, "첨부가 없거나 이 작업에 속하지 않습니다")
		return
	}
	s.removeTaskArtifactFiles(taskID, aid, path)
	writeJSON(w, 200, map[string]any{"ok": true, "freed_bytes": size})
}

// removeTaskArtifactFiles는 첨부 본 파일, 썸네일 캐시, 문서 미리보기 디렉터리를 삭제.
// storage_path는 data 디렉터리 상대 경로. 과거 구현은 상대 경로를 그대로 os.Remove해
// 컨테이너의 cwd=/app, data=/app/data에서 파일을 영영 못 지웠다. 삭제 실패는 로그만:
// DB 행은 지웠고 할당량도 풀렸으니 sidecar 정리 실패로 API를 500으로 만들면 안 된다.
func (s *Server) removeTaskArtifactFiles(taskID string, aid int64, storage string) {
	if s == nil || s.m == nil {
		return
	}
	base := filepath.Join(s.m.dir, filepath.FromSlash(storage))
	root := filepath.Clean(s.m.dir)
	clean := filepath.Clean(base)
	if root != "" && !strings.HasPrefix(clean, root+string(os.PathSeparator)) {
		log.Printf("[artifacts] data 디렉터리 밖 파일 삭제 거부(DB에서는 삭제됨) storage=%s", storage)
		return
	}
	for _, path := range []string{clean, clean + ".thumb.jpg"} {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			log.Printf("[artifacts] 첨부 파일 삭제 실패(DB에서는 삭제됨) path=%s: %v", path, err)
		}
	}
	if err := os.RemoveAll(s.previewDir(taskID, aid)); err != nil {
		log.Printf("[artifacts] 첨부 미리보기 디렉터리 삭제 실패(DB에서는 삭제됨) task=%s id=%d: %v", taskID, aid, err)
	}
}

// patchTaskArtifact는 첨부 귀속 변경(v0.4.20). body {finding_id}:
// 0 = 작업 수준으로 되돌림. 0 아니면 이 작업의 취약점이어야 함.
func (s *Server) patchTaskArtifact(w http.ResponseWriter, r *http.Request) {
	taskID := r.PathValue("id")
	aid, err := strconv.ParseInt(r.PathValue("aid"), 10, 64)
	if err != nil || aid <= 0 {
		writeErr(w, 400, "bad artifact id")
		return
	}
	pg := s.m.PG()
	if pg == nil {
		writeErr(w, 500, "PG를 사용할 수 없습니다")
		return
	}
	a, err := pg.GetTaskArtifact(aid)
	if err != nil || a == nil || a.TaskID != taskID {
		writeErr(w, 404, "artifact not found")
		return
	}
	var req struct {
		FindingID int64 `json:"finding_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, "bad json")
		return
	}
	if req.FindingID < 0 {
		writeErr(w, 400, "finding_id는 음수일 수 없습니다")
		return
	}
	if req.FindingID > 0 {
		f, err := pg.GetFinding(req.FindingID)
		if err != nil || f == nil || f.TaskID == nil || strconv.FormatInt(*f.TaskID, 10) != taskID {
			writeErr(w, 400, "finding이 이 작업에 속하지 않습니다")
			return
		}
	}
	updated, err := pg.UpdateTaskArtifactFinding(aid, req.FindingID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"artifact": updated})
}

// serveTaskArtifact는 첨부 하나를 제공:
//   - 이미지는 기본 inline(프런트엔드 <img>로 바로 미리보기), ?download=1은 강제 다운로드.
//   - ?thumb=1은 긴 변 480의 JPEG 썸네일 반환(디스크 캐시 .thumb.jpg) — 목록 페이지는 썸네일을 써
//     3MB 원본 수십 장을 한 번에 로드해 일부가 실패하는 것을 피한다.
//   - 이미지가 아니면 모두 attachment 다운로드.
func (s *Server) serveTaskArtifact(w http.ResponseWriter, r *http.Request) {
	pg := s.m.PG()
	if pg == nil {
		writeErr(w, 500, "PG를 사용할 수 없습니다")
		return
	}
	id, err := strconv.ParseInt(r.PathValue("aid"), 10, 64)
	if err != nil {
		writeErr(w, 400, "invalid artifact id")
		return
	}
	a, err := pg.GetTaskArtifact(id)
	if err != nil || a == nil || a.TaskID != r.PathValue("id") {
		writeErr(w, 404, "artifact not found")
		return
	}
	abs := filepath.Join(s.m.dir, a.Storage)
	if _, err := os.Stat(abs); err != nil {
		writeErr(w, 404, "attachment file missing")
		return
	}
	// MIME이 빌 수 있음(과거 등록/스캔 보충 등록). 이때는 kind로 판단 — 아니면 이미지가 일반 파일로
	// attachment 처리돼 브라우저가 바로 오류(v0.4.16 수정).
	isImage := a.Kind == "image" || strings.HasPrefix(strings.ToLower(a.Mime), "image/")
	q := r.URL.Query()
	switch {
	case isImage && q.Get("thumb") != "":
		thumb := abs + ".thumb.jpg"
		if _, err := os.Stat(thumb); err != nil {
			if err := writeThumbnail(abs, thumb, 480); err != nil {
				// 썸네일 생성 실패면 원본으로 되돌림. 적어도 표시는 된다.
				w.Header().Set("Content-Type", a.Mime)
				w.Header().Set("Cache-Control", "private, max-age=300")
				http.ServeFile(w, r, abs)
				return
			}
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "private, max-age=3600")
		http.ServeFile(w, r, thumb)
	case isImage && q.Get("download") == "":
		w.Header().Set("Content-Type", a.Mime)
		w.Header().Set("Content-Disposition", "inline")
		w.Header().Set("Cache-Control", "private, max-age=600")
		http.ServeFile(w, r, abs)
	default:
		w.Header().Set("Content-Type", a.Mime)
		w.Header().Set("Content-Disposition", attachmentDisposition(sanitizeArtifactName(a.Name)))
		http.ServeFile(w, r, abs)
	}
}

// writeThumbnail은 JPEG 썸네일(긴 변 maxEdge)을 만들어 디스크 캐시에 쓴다.
// ImageMagick 호출을 우선(4K 대형 이미지도 밀리초. Go의 픽셀 단위 축소는 요청 타임아웃까지 느림 —
// 실측 3072x4096 한 장에 1–2s, 프런트엔드가 6–12장 동시 로드하면 다수 실패, v0.4.16 수정).
// ImageMagick이 없거나 실패하면 순수 Go 구현으로 대비.
func writeThumbnail(src, dst string, maxEdge int) error {
	if bin := findImageMagick(); bin != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, src,
			"-auto-orient",
			"-resize", fmt.Sprintf("%dx%d>", maxEdge, maxEdge),
			"-quality", "82",
			dst)
		if err := cmd.Run(); err == nil {
			if st, err := os.Stat(dst); err == nil && st.Size() > 0 {
				return nil
			}
		}
		_ = os.Remove(dst)
	}
	return writeThumbnailGo(src, dst, maxEdge)
}

// findImageMagick은 사용 가능한 ImageMagick 명령 경로를 반환(빈 값 = 사용 불가).
// -version 출력 검증이 필수: Windows 내장 convert.exe는 디스크 변환 도구로 이름만 같고
// ImageMagick이 아니다(잘못 쓰면 디스크를 망칠 위험).
func findImageMagick() string {
	for _, name := range []string{"magick", "convert"} {
		p, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		out, err := exec.Command(p, "-version").Output()
		if err != nil || !strings.Contains(string(out), "ImageMagick") {
			continue
		}
		return p
	}
	return ""
}

// writeThumbnailGo는 순수 Go 대비 구현(쌍선형 축소).
func writeThumbnailGo(src, dst string, maxEdge int) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	img, _, err := image.Decode(f)
	f.Close()
	if err != nil {
		return err
	}
	b := img.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw <= 0 || sh <= 0 {
		return fmt.Errorf("empty image")
	}
	scale := math.Min(float64(maxEdge)/float64(sw), float64(maxEdge)/float64(sh))
	if scale >= 1 {
		scale = 1
	}
	tw, th := int(float64(sw)*scale), int(float64(sh)*scale)
	if tw < 1 {
		tw = 1
	}
	if th < 1 {
		th = 1
	}
	out := image.NewRGBA(image.Rect(0, 0, tw, th))
	for y := 0; y < th; y++ {
		sy := (float64(y)+0.5)*float64(sh)/float64(th) - 0.5
		y0 := int(math.Floor(sy))
		fy := sy - float64(y0)
		if y0 < 0 {
			y0 = 0
			fy = 0
		}
		y1 := y0 + 1
		if y1 >= sh {
			y1 = sh - 1
		}
		for x := 0; x < tw; x++ {
			sx := (float64(x)+0.5)*float64(sw)/float64(tw) - 0.5
			x0 := int(math.Floor(sx))
			fx := sx - float64(x0)
			if x0 < 0 {
				x0 = 0
				fx = 0
			}
			x1 := x0 + 1
			if x1 >= sw {
				x1 = sw - 1
			}
			r0, g0, b0, _ := img.At(b.Min.X+x0, b.Min.Y+y0).RGBA()
			r1, g1, b1, _ := img.At(b.Min.X+x1, b.Min.Y+y0).RGBA()
			r2, g2, b2, _ := img.At(b.Min.X+x0, b.Min.Y+y1).RGBA()
			r3, g3, b3, _ := img.At(b.Min.X+x1, b.Min.Y+y1).RGBA()
			topR := float64(r0)*(1-fx) + float64(r1)*fx
			topG := float64(g0)*(1-fx) + float64(g1)*fx
			topB := float64(b0)*(1-fx) + float64(b1)*fx
			botR := float64(r2)*(1-fx) + float64(r3)*fx
			botG := float64(g2)*(1-fx) + float64(g3)*fx
			botB := float64(b2)*(1-fx) + float64(b3)*fx
			out.SetRGBA(x, y, color.RGBA{
				R: uint8((topR*(1-fy) + botR*fy) / 257),
				G: uint8((topG*(1-fy) + botG*fy) / 257),
				B: uint8((topB*(1-fy) + botB*fy) / 257),
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: 80}); err != nil {
		return err
	}
	return os.WriteFile(dst, buf.Bytes(), 0o644)
}

// exportTaskArtifacts는 작업의 모든 첨부를 zip으로: artifacts/<name> + manifest.json.
// manifest에는 출처 URL, 수집 시각, sha256, 설명을 기록 — SRC 증거 제출에 필요.
func (s *Server) exportTaskArtifacts(w http.ResponseWriter, r *http.Request) {
	taskID := r.PathValue("id")
	pg := s.m.PG()
	if pg == nil {
		writeErr(w, 500, "PG를 사용할 수 없습니다")
		return
	}
	list, err := pg.ListTaskArtifacts(taskID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if len(list) == 0 {
		writeErr(w, 404, "이 작업에는 증거 첨부가 없습니다")
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="task-%s-artifacts.zip"`, taskID))
	zw := zip.NewWriter(w)
	defer zw.Close()
	manifest := make([]map[string]any, 0, len(list))
	seen := map[string]int{}
	for _, a := range list {
		abs := filepath.Join(s.m.dir, a.Storage)
		data, err := os.ReadFile(abs)
		if err != nil {
			continue // 파일을 잃은 등록은 건너뛰고 manifest에는 사실대로 빠짐
		}
		name := a.Name
		if n := seen[name]; n > 0 {
			ext := filepath.Ext(name)
			name = strings.TrimSuffix(name, ext) + fmt.Sprintf("-%d", n+1) + ext
		}
		seen[a.Name]++
		fw, err := zw.Create("artifacts/" + name)
		if err != nil {
			continue
		}
		_, _ = fw.Write(data)
		manifest = append(manifest, map[string]any{
			"id": a.ID, "finding_id": a.FindingID, "file": "artifacts/" + name, "name": a.Name, "kind": a.Kind,
			"mime": a.Mime, "size_bytes": a.SizeBytes, "sha256": a.SHA256,
			"source_url": a.SourceURL, "note": a.Note,
			"created_at": a.CreatedAt.Format(time.RFC3339),
		})
	}
	mf, _ := json.MarshalIndent(map[string]any{
		"task_id":     taskID,
		"exported_at": time.Now().UTC().Format(time.RFC3339),
		"policy":      "증거 정책(v0.4.34): 1차 당사자 공식 제출은 첨부를 모두 평문 그대로 유지하며 마스킹·비식별화하지 않습니다. 대형 데이터 세트는 전체 보관 가능(상한 300건/500MB)하며, 초과하면 핵심 샘플과 목록을 우선 보존하세요.",
		"artifacts":   manifest,
	}, "", "  ")
	if fw, err := zw.Create("manifest.json"); err == nil {
		_, _ = fw.Write(mf)
	}
}

// artifactImageData는 이미지 첨부 하나를 읽는다(보고서 docx 삽입용).
func (s *Server) artifactImageData(a *db.TaskArtifact) ([]byte, bool) {
	if a == nil || a.Kind != "image" {
		return nil, false
	}
	data, err := os.ReadFile(filepath.Join(s.m.dir, a.Storage))
	if err != nil {
		return nil, false
	}
	return data, true
}

// artifactListJSON은 보고서 생성 때 첨부 목록을 「첨부」 장에 쓰는 용도.
func artifactListJSON(list []db.TaskArtifact) []map[string]any {
	out := make([]map[string]any, 0, len(list))
	for _, a := range list {
		out = append(out, map[string]any{
			"id": a.ID, "finding_id": a.FindingID, "name": a.Name, "kind": a.Kind, "size_bytes": a.SizeBytes,
			"note": a.Note, "source_url": a.SourceURL,
		})
	}
	return out
}

// recordArtifactAbs는 절대 경로로 첨부를 등록(호출 측이 경로 경계 검사를 이미 완료).
func (s *Server) recordArtifactAbs(abs, taskKey string, findingID int64, name, kind, sourceURL, note string, size int64) (*db.TaskArtifact, error) {
	pg := s.m.PG()
	if pg == nil {
		return nil, fmt.Errorf("PG를 사용할 수 없습니다")
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return nil, fmt.Errorf("파일 읽기 실패: %w", err)
	}
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	size = int64(len(data))

	// 중복 제거를 할당량 검사보다 앞에 둔다: 같은 파일 재등록은 「상한 도달」이 아니라 기존 기록을 반환해야 함.
	// v0.4.20: 스크린샷은 report_finding 전에(finding_id를 못 얻음) 생기는 일이 많아, 나중에 같은 파일을
	// 보충 등록할 때 중복 제거 때문에 귀속을 잃으면 안 된다 — 옛 기록이 작업 수준이면 보충 바인딩.
	// 이미 다른 취약점에 귀속된 것은 빼앗지 않음(A의 증거를 B로 옮기지 않게).
	reuse := func(existing *db.TaskArtifact) *db.TaskArtifact {
		if findingID > 0 && existing.FindingID == 0 {
			if updated, uerr := pg.UpdateTaskArtifactBinding(existing.ID, findingID, note, sourceURL); uerr == nil {
				existing = updated
			}
		}
		s.enqueueArtifactPreview(existing, false)
		return existing
	}
	existing, err := pg.FindTaskArtifactBySHA(context.Background(), taskKey, sha, size)
	if err != nil {
		return nil, fmt.Errorf("첨부 중복 제거 검사 실패: %w", err)
	}
	if existing != nil {
		return reuse(existing), nil
	}

	if strings.TrimSpace(name) == "" {
		name = filepath.Base(abs)
	}
	name = sanitizeArtifactName(name)
	autoKind, autoMime := artifactKindByExt(name)
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind == "" || kind == "auto" {
		kind = autoKind
	}
	dir := s.taskArtifactsDir(taskKey)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("첨부 디렉터리 생성 실패: %w", err)
	}
	storage := filepath.Join("tasks", taskKey, "artifacts",
		fmt.Sprintf("%d-%s", time.Now().UnixNano(), name))
	dst := filepath.Join(s.m.dir, storage)
	if err := os.WriteFile(dst, data, 0o600); err != nil {
		return nil, fmt.Errorf("첨부 쓰기 실패: %w", err)
	}
	a := &db.TaskArtifact{
		TaskID: taskKey, FindingID: findingID, Name: name, Kind: kind, Mime: autoMime,
		SizeBytes: size, SHA256: sha, SourceURL: sourceURL,
		Note: note, Storage: storage,
	}
	if docpreview.Supports(name) {
		a.PreviewState = "pending" // 프런트엔드에 바로 「생성 중」 표시, worker가 이어받아 덮어씀
	}
	maxCount, maxBytes := pg.ArtifactQuota()
	saved, duplicate, err := pg.InsertTaskArtifactWithinQuota(context.Background(), a, maxCount, maxBytes)
	if err != nil {
		_ = os.Remove(dst)
		return nil, fmt.Errorf("첨부 등록 실패: %w", err)
	}
	if duplicate {
		// 같은 파일 동시 등록: 내 사본은 DB에 안 들어갔으니 지우고 기존 기록 재사용.
		_ = os.Remove(dst)
		return reuse(saved), nil
	}
	// Office/PDF 첨부는 샘플 미리보기를 비동기 생성(v0.4.21). save_evidence를 막지 않음.
	s.enqueueArtifactPreview(saved, false)
	return saved, nil
}

// scanTaskArtifactDir는 작업 작업 디렉터리의 과거 이미지를 스캔해 보충 등록(v0.4.10).
// 상황: 옛 작업은 첨부 기능 출시 전에 사진을 작업 디렉터리에 받아 두어, 바로 프런트엔드와 보고서에
// 나타나게 해야 한다. 60장 제한, 기존 건 건너뜀(sha256 중복 제거), artifacts 자체는 건너뜀.
func (s *Server) scanTaskArtifactDir(taskID string) (added, skipped, truncated int, err error) {
	pg := s.m.PG()
	if pg == nil {
		return 0, 0, 0, fmt.Errorf("PG를 사용할 수 없습니다")
	}
	root := filepath.Join(s.m.dir, "tasks", taskID)
	artifactsDir := s.taskArtifactsDir(taskID)
	existing := map[string]bool{}
	if list, e := pg.ListTaskArtifacts(taskID); e == nil {
		for _, a := range list {
			existing[a.SHA256] = true
		}
	}
	const limit = 60
	walkErr := filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			if path == artifactsDir {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(path))
		switch ext {
		case ".png", ".jpg", ".jpeg", ".gif", ".webp",
			".pdf", ".doc", ".docx", ".odt", ".rtf",
			".xls", ".xlsx", ".ods", ".csv",
			".ppt", ".pptx", ".odp":
		default:
			return nil
		}
		if added >= limit {
			truncated++
			return nil
		}
		info, e := d.Info()
		if e != nil || info.Size() <= 0 || info.Size() > maxArtifactFileBytes {
			return nil
		}
		// sha256 사전 검사(큰 파일을 읽은 뒤에야 중복을 알게 되는 것 방지)
		f, e := os.Open(path)
		if e != nil {
			return nil
		}
		h := sha256.New()
		if _, e = io.Copy(h, f); e != nil {
			f.Close()
			return nil
		}
		f.Close()
		sum := hex.EncodeToString(h.Sum(nil))
		if existing[sum] {
			skipped++
			return nil
		}
		// 파일 이름 URL 디코드(과거 사진에 %E7%AD%BE 형태가 흔함), 캡션이 읽히게.
		base := filepath.Base(path)
		if decoded, e := url.QueryUnescape(base); e == nil && decoded != "" {
			base = decoded
		}
		rel, _ := filepath.Rel(root, path)
		_, e = s.recordArtifactAbs(path, taskID, 0, base, "auto", "", "작업 디렉터리 이력 파일:"+rel, info.Size())
		if e != nil {
			// 할당량이 차면 보충 등록을 멈추고 이 오류를 API에 전달. 다른 단일 파일 오류는 계속 스캔.
			if errors.Is(e, db.ErrArtifactQuotaExceeded) {
				return e
			}
			return nil
		}
		existing[sum] = true
		added++
		return nil
	})
	return added, skipped, truncated, walkErr
}

// scanTaskArtifacts는 작업 작업 디렉터리의 과거 이미지를 스캔해 보충 등록(v0.4.10).
// POST /api/tasks/{id}/artifacts/scan
func (s *Server) scanTaskArtifacts(w http.ResponseWriter, r *http.Request) {
	taskID := r.PathValue("id")
	added, skipped, truncated, err := s.scanTaskArtifactDir(taskID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"added": added, "skipped": skipped, "truncated": truncated,
		"note": "작업 작업 디렉터리의 이미지와 문서(Word/Excel/PPT/PDF)를 증거 첨부로 보충 등록했습니다(한 번에 최대 60개). 임시 파일까지 포함되지 않도록 작업 종료 후 실행하는 것을 권장합니다.",
	})
}
