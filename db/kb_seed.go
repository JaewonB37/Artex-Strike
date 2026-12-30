package db

// 내장/지식 팩 항목의 시드와 로드.
//
// 시드 본문은 skills/<skill>/kb-packs/<id>/{manifest.json,entries.jsonl}에 두고 스킬 디렉터리와
// 함께 배포해 사람이 검토하고 버전 관리하기 쉽게 한다. 시작 시 server가 읽어 SeedKBPacks를 호출해
// 멱등하게 심는다: settings flag에 id+version을 기록해 심은 것은 건너뛰며, 사용자의 이후
// 수정/삭제를 되살리지 않는다.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// kbSeedEntry는 시드/지식 팩 JSON의 구조다. KBEntryInput과의 차이는 실행 시점 필드
// (task_id / created_by)가 없고 layer/confidence/source를 생략할 수 있다는 점이다.
// Verification/Boundary는 선택적 명시 필드이며, 없으면 detail의 「검증/오탐」 절이 대신한다
// (lint가 둘 중 하나는 있는지 검사한다).
type kbSeedEntry struct {
	Title        string   `json:"title"`
	Description  string   `json:"description"`
	Detail       string   `json:"detail"`
	Commands     []string `json:"commands"`
	Tags         []string `json:"tags"`
	Layer        string   `json:"layer"`
	Confidence   string   `json:"confidence"`
	Source       string   `json:"source"`
	Products     []string `json:"products"`
	VulnClasses  []string `json:"vuln_classes"`
	Platforms    []string `json:"platforms"`
	CVEIDs       []string `json:"cve_ids"`
	License      string   `json:"license"`
	Verification string   `json:"verification,omitempty"`
	Boundary     string   `json:"boundary,omitempty"`
}

// LoadKBSeeds는 시드 디렉터리(*.json, 파일마다 한 건 또는 배열) 또는 단일 파일을 읽는다.
func LoadKBSeeds(path string) ([]KBEntryInput, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	var files []string
	if info.IsDir() {
		entries, err := os.ReadDir(path)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
				continue
			}
			files = append(files, filepath.Join(path, e.Name()))
		}
		sort.Strings(files)
	} else {
		files = []string{path}
	}

	out := []KBEntryInput{}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", f, err)
		}
		// 파일 하나는 단일 객체일 수도, 배열일 수도 있다.
		var one kbSeedEntry
		if err := json.Unmarshal(raw, &one); err == nil && one.Title != "" {
			out = append(out, kbSeedEntryToInput(one))
			continue
		}
		var many []kbSeedEntry
		if err := json.Unmarshal(raw, &many); err != nil {
			return nil, fmt.Errorf("parse %s: %w", f, err)
		}
		for _, e := range many {
			if e.Title == "" {
				continue
			}
			out = append(out, kbSeedEntryToInput(e))
		}
	}
	return out, nil
}

func kbSeedEntryToInput(e kbSeedEntry) KBEntryInput {
	layer := e.Layer
	if layer == "" {
		layer = KBLayerGeneral
	}
	conf := e.Confidence
	if conf == "" {
		conf = KBConfidenceObserved
	}
	detail := strings.TrimSpace(e.Detail)
	if v := strings.TrimSpace(e.Verification); v != "" && !strings.Contains(detail, v) {
		detail += "\n\n검증: " + v
	}
	if b := strings.TrimSpace(e.Boundary); b != "" && !strings.Contains(detail, b) {
		detail += "\n\n경계/오탐: " + b
	}
	return KBEntryInput{
		Title:       e.Title,
		Description: e.Description,
		Detail:      detail,
		Commands:    e.Commands,
		Tags:        e.Tags,
		Layer:       layer,
		Origin:      KBOriginSeed,
		Status:      KBStatusApproved, // 시드는 사람이 정리한 것이라 바로 쓸 수 있다
		Confidence:  conf,
		Source:      e.Source,
		CreatedBy:   "system",
		Products:    e.Products,
		VulnClasses: e.VulnClasses,
		Platforms:   e.Platforms,
		CVEIDs:      e.CVEIDs,
		License:     e.License,
	}
}

// SeedKBEntriesBatch는 호출 측이 준 setting flag로 항목 묶음을 멱등하게 심는다.
// 콘텐츠 팩(kb_pack_<id>_<version>)과 수동 가져오기가 함께 쓰며, flag가 done이면 묶음 전체를 건너뛰어
// 같은 버전은 한 번만 심고 사용자가 지운 항목을 되살리지 않는다.
func (d *DB) SeedKBEntriesBatch(flag string, entries []KBEntryInput) error {
	if v, _, _ := d.GetSetting(flag); v == "done" {
		return nil
	}
	if len(entries) == 0 {
		// 시드가 없으면 배치 표시를 먼저 남겨 시작 때마다 다시 훑지 않게 한다.
		return d.SetSetting(flag, "done")
	}
	s := d.KB()
	for _, in := range entries {
		if in.Origin == "" {
			in.Origin = KBOriginSeed
		}
		if in.Status == "" {
			in.Status = KBStatusApproved
		}
		if _, err := s.Create(in); err != nil {
			if err == ErrKBEntryNameConflict {
				continue
			}
			return fmt.Errorf("kb seed %q: %w", in.Title, err)
		}
	}
	return d.SetSetting(flag, "done")
}
