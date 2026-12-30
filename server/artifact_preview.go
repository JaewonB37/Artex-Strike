package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/chu0119/pojun/db"
	"github.com/chu0119/pojun/docpreview"
)

// 문서 미리보기(v0.4.21): Word/Excel/PPT/PDF를 샘플링해 이미지로 렌더, 작업 증거 카드와 보고서에 사용.
// 미리보기는 sidecar 파일(artifacts/previews/<id>/page-N.jpg)이며 DB에 중복 저장하지 않고 첨부 100개
// 한도에도 안 들어간다. 작업당 100MB 상한으로 따로 보호.
const (
	maxPreviewPages      = docpreview.DefaultPages
	maxTaskPreviewBytes  = 100 << 20
	previewQueueCapacity = 64
)

// ensurePreviewWorker는 단일 worker를 지연 시작. LibreOffice 변환은 동시 실행하면 profile 잠금을 다퉈
// 프로세스 전체가 변환 하나만(큐 직렬) 돌린다. 느리지만 안정. worker는 Shutdown이 멈추고 종료를
// 기다린다 — 데이터 디렉터리에 미리보기 이미지를 쓰므로 디렉터리 삭제 뒤에 살아 있으면 안 된다.
func (s *Server) ensurePreviewWorker() {
	// previewMu serializes the lazy start with stopPreviewWorker: either the
	// worker exists before the stop closes previewStop, or the stop is observed
	// here and no worker is created.
	s.previewMu.Lock()
	defer s.previewMu.Unlock()
	s.previewOnce.Do(func() {
		if s.previewStopped.Load() {
			return
		}
		s.previewQ = make(chan int64, previewQueueCapacity)
		s.previewStop = make(chan struct{})
		s.previewWG.Add(1)
		go func() {
			defer s.previewWG.Done()
			for {
				select {
				case <-s.previewStop:
					return
				case id := <-s.previewQ:
					s.generateArtifactPreview(id)
				}
			}
		}()
	})
}

// stopPreviewWorker closes the queue and waits for the conversion worker to
// exit. Shutdown calls it after cancelling the server context.
func (s *Server) stopPreviewWorker() {
	s.previewMu.Lock()
	s.previewStopped.Store(true)
	if s.previewStop != nil {
		close(s.previewStop) // stopOnce in Shutdown guards a single close
	}
	s.previewMu.Unlock()
	s.previewWG.Wait()
}

// enqueueArtifactPreview는 문서 첨부를 미리보기 큐에 넣는다. force=true는 수동 재시도로 이미 ready인
// 미리보기를 덮어쓴다. 기본은 ready/pending 기록을 건너뜀.
func (s *Server) enqueueArtifactPreview(a *db.TaskArtifact, force bool) {
	if a == nil || a.ID <= 0 || !docpreview.Supports(a.Name) {
		return
	}
	// ready만 건너뛴다. pending은 계속 투입해야 한다 — 새 첨부는 Insert 전에 pending으로 표시되어,
	// 여기서 pending을 「이미 대기」로 보면 영원히 멈춘다(v0.4.22 실측). 진짜 중복 투입은 아래의
	// previewIDs 진행 중 표가 막는다.
	if !force && a.PreviewState == "ready" {
		return
	}
	pg := s.m.PG()
	if pg == nil {
		return
	}
	s.ensurePreviewWorker()
	s.previewMu.Lock()
	if s.previewIDs == nil {
		s.previewIDs = make(map[int64]bool)
	}
	if s.previewIDs[a.ID] {
		s.previewMu.Unlock()
		return
	}
	s.previewIDs[a.ID] = true
	s.previewMu.Unlock()
	_ = pg.SetTaskArtifactPreview(a.ID, "pending", 0, "")
	go func() {
		defer func() {
			s.previewMu.Lock()
			delete(s.previewIDs, a.ID)
			s.previewMu.Unlock()
		}()
		select {
		case s.previewQ <- a.ID:
		case <-s.previewStop:
		case <-time.After(5 * time.Second):
			_ = pg.SetTaskArtifactPreview(a.ID, "failed", 0, "미리보기 큐가 바쁩니다. 잠시 후 수동으로 다시 시도하세요")
		}
	}()
}

// recoverPendingPreviews는 서비스 기동 때 지난 프로세스 종료 전에 못 끝낸 미리보기를 다시 큐에 넣는다
// (v0.4.23). 아니면 pending 기록이 계속 「생성 중」에 머문다.
func (s *Server) recoverPendingPreviews() {
	pg := s.m.PG()
	if pg == nil {
		return
	}
	list, err := pg.ListPendingPreviewArtifacts()
	if err != nil || len(list) == 0 {
		return
	}
	log.Printf("[artifact-preview] 미완료 미리보기 %d개 복구", len(list))
	for i := range list {
		s.enqueueArtifactPreview(&list[i], false)
	}
}

// generateArtifactPreview는 실제 변환을 수행(worker가 직렬 호출).
func (s *Server) generateArtifactPreview(id int64) {
	pg := s.m.PG()
	if pg == nil {
		return
	}
	a, err := pg.GetTaskArtifact(id)
	if err != nil || a == nil {
		return
	}
	if !docpreview.Supports(a.Name) {
		_ = pg.SetTaskArtifactPreview(id, "skipped", 0, "문서 유형이 아니어서 미리보기가 필요 없습니다")
		return
	}
	if s.taskPreviewBytes(a.TaskID) > maxTaskPreviewBytes {
		_ = pg.SetTaskArtifactPreview(id, "skipped", 0, "이 작업의 미리보기 이미지 총량이 상한(100MB)에 도달했습니다. 정리한 뒤 다시 시도하세요")
		return
	}
	src := filepath.Join(s.m.dir, a.Storage)
	outDir := s.previewDir(a.TaskID, id)
	pages, err := docpreview.Generate(context.Background(), src, outDir, maxPreviewPages)
	if err != nil {
		state, msg := "failed", err.Error()
		if errors.Is(err, docpreview.ErrSofficeMissing) || errors.Is(err, docpreview.ErrPdftoppmMissing) {
			state = "skipped"
			msg += "; 원클릭 설치 또는 「호스트 환경」 페이지에서 libreoffice + poppler-utils를 설치하세요"
		}
		_ = pg.SetTaskArtifactPreview(id, state, 0, msg)
		log.Printf("[artifact-preview] #%d %s: %v", id, a.Name, err)
		return
	}
	_ = pg.SetTaskArtifactPreview(id, "ready", pages, "")
}

func (s *Server) previewDir(taskID string, artifactID int64) string {
	return filepath.Join(s.taskArtifactsDir(taskID), "previews", strconv.FormatInt(artifactID, 10))
}

// taskPreviewBytes는 이 작업에 생성된 미리보기 총량을 센다(디스크 무한 점유 방지).
func (s *Server) taskPreviewBytes(taskID string) int64 {
	root := filepath.Join(s.taskArtifactsDir(taskID), "previews")
	var total int64
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d == nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil && info.Mode().IsRegular() {
			total += info.Size()
		}
		return nil
	})
	return total
}

// serveArtifactPreview는 미리보기 페이지(page-1.jpg…)를 제공: 이미지는 인라인, 캐시 가능.
func (s *Server) serveArtifactPreview(w http.ResponseWriter, r *http.Request) {
	taskID := r.PathValue("id")
	aid, err := strconv.ParseInt(r.PathValue("aid"), 10, 64)
	if err != nil || aid <= 0 {
		writeErr(w, 400, "bad artifact id")
		return
	}
	page, err := strconv.Atoi(r.PathValue("page"))
	if err != nil || page <= 0 {
		writeErr(w, 400, "bad page")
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
	if a.PreviewState != "ready" || page > a.PreviewPages {
		writeErr(w, 404, "preview not ready")
		return
	}
	file := filepath.Join(s.previewDir(taskID, aid), fmt.Sprintf("page-%d.jpg", page))
	if st, err := os.Stat(file); err != nil || !st.Mode().IsRegular() {
		writeErr(w, 404, "preview file missing")
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Content-Disposition", "inline")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	http.ServeFile(w, r, file)
}

// regenerateArtifactPreview는 문서 미리보기를 수동 재시도(또는 첫 생성).
func (s *Server) regenerateArtifactPreview(w http.ResponseWriter, r *http.Request) {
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
	if !docpreview.Supports(a.Name) {
		writeErr(w, 400, "이 첨부는 문서 유형이 아니어서 미리보기를 생성할 필요가 없습니다")
		return
	}
	s.enqueueArtifactPreview(a, true)
	writeJSON(w, 202, map[string]any{"state": "pending", "artifact_id": aid})
}
