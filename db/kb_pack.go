package db

// 지식 베이스 콘텐츠 팩(KB packs).
//
// 팩 형식(파일을 읽기만 하며, 외부 데이터를 실행하거나 압축 해제하지 않는다):
//
//	skills/<skill>/kb-packs/<pack-id>/
//	  manifest.json   {id,name,version,schema,license,review_status,sources,entry_count,sha256}
//	  entries.jsonl   한 줄에 한 건(entries.json 배열/단일 객체도 지원)
//
// 팩은 skills 트리 안에 두어 기존 배포 패키지와 함께 배포하며, Docker/설치 스크립트의 복사 목록을
// 바꿀 필요가 없다. 시작 시드는 id+version 기준 멱등: 같은 버전은 한 번만 심는다. 버전을 바꿔야
// 다시 훑지만, 같은 제목 항목은 kb_entries의 nkey 유일 키가 막아 사용자 수정을 덮어쓰지 않는다.
//
// 외부 가져오기(pojun-maint library import)는 기본 draft이며, --status approved를 명시해야
// 기본 검색에 들어간다. 저장소와 함께 배포하는 skills 팩은 manifest.review_status대로 심는다.

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const kbPackManifestFile = "manifest.json"

// KBPackManifest는 콘텐츠 팩 메타데이터다. ReviewStatus가 팩과 함께 심는 항목의 초기 상태를 정한다:
// approved 팩은 사람이 표본 검토한 것으로 보고, 나머지는 모두 draft라 지식 페이지에서 승인해야 검색에 참여한다.
type KBPackManifest struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Version      string   `json:"version"`
	Schema       int      `json:"schema"`
	License      string   `json:"license"`
	ReviewStatus string   `json:"review_status"`
	Sources      []string `json:"sources"`
	EntryCount   int      `json:"entry_count"`
	SHA256       string   `json:"sha256"`
}

// KBPack은 해석되고 구조 검증을 마친 콘텐츠 팩이다.
type KBPack struct {
	Dir      string
	Manifest KBPackManifest
	Entries  []KBEntryInput
}

// LoadKBPack은 콘텐츠 팩 하나를 읽고 구조를 검사한다. DB에 쓰지 않으며 lint/import와 시작 시드가 함께 쓴다.
func LoadKBPack(dir string) (*KBPack, error) {
	raw, err := os.ReadFile(filepath.Join(dir, kbPackManifestFile))
	if err != nil {
		return nil, fmt.Errorf("manifest 읽기: %w", err)
	}
	var m KBPackManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("manifest 파싱: %w", err)
	}
	if m.Schema != 1 && m.Schema != 2 {
		return nil, fmt.Errorf("지원되지 않는 패키지 schema=%d(1/2만 지원)", m.Schema)
	}
	if strings.TrimSpace(m.ID) == "" || strings.TrimSpace(m.Version) == "" {
		return nil, fmt.Errorf("manifest에 id/version이 없습니다")
	}
	switch m.ReviewStatus {
	case "", "draft", "approved":
	default:
		return nil, fmt.Errorf("review_status=%q은(는) draft/approved만 가능합니다", m.ReviewStatus)
	}

	entriesPath := filepath.Join(dir, "entries.jsonl")
	data, err := os.ReadFile(entriesPath)
	if err != nil {
		if !os.IsNotExist(err) {
			return nil, fmt.Errorf("entries.jsonl 읽기: %w", err)
		}
		entriesPath = filepath.Join(dir, "entries.json")
		data, err = os.ReadFile(entriesPath)
		if err != nil {
			return nil, fmt.Errorf("entries.jsonl/entries.json 읽기: %w", err)
		}
	}
	if m.SHA256 != "" {
		// Git autocrlf가 .jsonl을 CRLF로 바꿀 수 있다. manifest에는 LF 내용의 해시가 기록되어 있으므로
		// 검사 전에 줄바꿈을 정규화해, Windows에서 새로 clone한 팩 전체가 손상으로 오판되지 않게 한다.
		hashData := bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
		sum := sha256.Sum256(hashData)
		got := hex.EncodeToString(sum[:])
		if !strings.EqualFold(got, strings.TrimSpace(m.SHA256)) {
			return nil, fmt.Errorf("entries 검증 실패: manifest=%s 실제=%s", m.SHA256, got)
		}
	}

	entries, err := decodeKBPackEntries(data, strings.HasSuffix(entriesPath, ".jsonl"))
	if err != nil {
		return nil, err
	}
	status := KBStatusDraft
	if m.ReviewStatus == "approved" {
		status = KBStatusApproved
	}
	for i := range entries {
		entries[i].Status = status
		if entries[i].Source == "" && len(m.Sources) == 1 {
			entries[i].Source = strings.TrimSpace(m.Sources[0])
		}
	}
	if m.EntryCount > 0 && len(entries) != m.EntryCount {
		return nil, fmt.Errorf("entry_count=%d, 실제 파싱 %d건", m.EntryCount, len(entries))
	}
	return &KBPack{Dir: dir, Manifest: m, Entries: entries}, nil
}

func decodeKBPackEntries(data []byte, jsonl bool) ([]KBEntryInput, error) {
	if !jsonl {
		// entries.json은 옛 시드와 같은 형식: 단일 객체 또는 배열.
		var one kbSeedEntry
		if err := json.Unmarshal(data, &one); err == nil && strings.TrimSpace(one.Title) != "" {
			return []KBEntryInput{kbSeedEntryToInput(one)}, nil
		}
		var many []kbSeedEntry
		if err := json.Unmarshal(data, &many); err != nil {
			return nil, fmt.Errorf("entries.json 파싱: %w", err)
		}
		out := make([]KBEntryInput, 0, len(many))
		for _, e := range many {
			if strings.TrimSpace(e.Title) == "" {
				continue
			}
			out = append(out, kbSeedEntryToInput(e))
		}
		return out, nil
	}

	out := []KBEntryInput{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64*1024), 8<<20) // 항목 본문 상한 20k자, 8MB면 충분하다
	line := 0
	for sc.Scan() {
		line++
		text := strings.TrimSpace(sc.Text())
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		var e kbSeedEntry
		if err := json.Unmarshal([]byte(text), &e); err != nil {
			return nil, fmt.Errorf("entries.jsonl %d번째 줄: %w", line, err)
		}
		if strings.TrimSpace(e.Title) == "" {
			return nil, fmt.Errorf("entries.jsonl %d번째 줄에 title이 없습니다", line)
		}
		out = append(out, kbSeedEntryToInput(e))
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("entries.jsonl 읽기: %w", err)
	}
	return out, nil
}

// DiscoverKBPacks는 root 아래 모든 <skill>/kb-packs/<id> 디렉터리(manifest.json 포함)를 반환한다.
// root가 없으면 빈 값을 반환한다(skills를 설치하지 않은 배포가 이 때문에 시작에 실패해서는 안 된다).
func DiscoverKBPacks(root string) ([]string, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return nil, nil
	}
	pattern := filepath.Join(root, "*", "kb-packs", "*")
	dirs, err := filepath.Glob(pattern)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, kbPackManifestFile)); err != nil {
			continue
		}
		out = append(out, dir)
	}
	sort.Strings(out)
	return out, nil
}

// SeedKBPacks는 root 아래 모든 콘텐츠 팩을 훑어 멱등하게 심는다. 팩 하나의 실패는 다른 팩을 막지
// 않으며, errs 기록(server 시작 로그 / maint 출력)은 호출 측이 맡는다.
func (d *DB) SeedKBPacks(root string) (seeded, skipped int, errs []error) {
	dirs, err := DiscoverKBPacks(root)
	if err != nil {
		return 0, 0, []error{err}
	}
	for _, dir := range dirs {
		p, err := LoadKBPack(dir)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", dir, err))
			continue
		}
		flag := kbPackFlag(p.Manifest.ID, p.Manifest.Version)
		if v, _, _ := d.GetSetting(flag); v == "done" {
			skipped++
			continue
		}
		if err := d.SeedKBPack(p); err != nil {
			errs = append(errs, fmt.Errorf("%s@%s: %w", p.Manifest.ID, p.Manifest.Version, err))
			continue
		}
		seeded++
	}
	return seeded, skipped, errs
}

// SeedKBPack은 콘텐츠 팩 하나를 id+version 기준으로 멱등하게 심는다.
func (d *DB) SeedKBPack(p *KBPack) error {
	if p == nil {
		return fmt.Errorf("빈 지식 팩")
	}
	return d.SeedKBEntriesBatch(kbPackFlag(p.Manifest.ID, p.Manifest.Version), p.Entries)
}

// kbPackFlag는 영숫자와 ._-만 담는 setting key를 만든다.
func kbPackFlag(id, version string) string {
	return "kb_pack_" + safeFlagPart(id) + "_" + safeFlagPart(version)
}

func safeFlagPart(s string) string {
	s = strings.TrimSpace(strings.ToLower(s))
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "pack"
	}
	return out
}

// SetKBPackStatus는 팩 안 모든 항목의 초기 상태를 덮어쓴다(외부 가져오기의 기본 draft용).
func SetKBPackStatus(p *KBPack, status string) error {
	if !ValidKBStatus(status) {
		return fmt.Errorf("%w: unknown status %q", ErrKBEntryInvalid, status)
	}
	for i := range p.Entries {
		p.Entries[i].Status = status
	}
	return nil
}

// ValidateKBPack은 콘텐츠 완전성 검사다(lint와 단위 테스트 공용, DB 연결 없음). 반환하는 문제는
// 모두 치명 오류다: source 누락, 재현 가능한 명령 누락, 검증 방법 누락, 경계 설명 누락, 제목 중복,
// 항목 필드 상한 초과. 파괴적 명령/키/공인 IP는 pojun-maint library lint가 추가로 검사한다.
func ValidateKBPack(p *KBPack) []error {
	if p == nil {
		return []error{fmt.Errorf("빈 지식 팩")}
	}
	var errs []error
	m := p.Manifest
	if strings.TrimSpace(m.ID) == "" || strings.TrimSpace(m.Version) == "" {
		errs = append(errs, fmt.Errorf("manifest에 id/version이 없습니다"))
	}
	if strings.TrimSpace(m.Name) == "" {
		errs = append(errs, fmt.Errorf("manifest에 name이 없습니다"))
	}
	if strings.TrimSpace(m.License) == "" {
		errs = append(errs, fmt.Errorf("manifest에 license가 없습니다(외부 출처는 반드시 라이선스/사용 방식을 명시)"))
	}
	if len(m.Sources) == 0 {
		errs = append(errs, fmt.Errorf("manifest sources가 비어 있습니다(원본 출처 URL/표준 번호를 반드시 나열)"))
	}
	if m.EntryCount > 0 && len(p.Entries) != m.EntryCount {
		errs = append(errs, fmt.Errorf("entry_count=%d, 실제 %d건", m.EntryCount, len(p.Entries)))
	}
	seen := map[string]string{}
	for i, e := range p.Entries {
		label := fmt.Sprintf("%d번째 《%s》", i+1, e.Title)
		key := kbNKey(e.Title)
		if key == "" {
			errs = append(errs, fmt.Errorf("%s에 title이 없습니다", label))
			continue
		}
		if prev, ok := seen[key]; ok {
			errs = append(errs, fmt.Errorf("%s이(가) 《%s》와 제목이 중복됩니다", label, prev))
		} else {
			seen[key] = e.Title
		}
		if strings.TrimSpace(e.Source) == "" {
			errs = append(errs, fmt.Errorf("%s에 source가 없습니다(추적 가능해야 함)", label))
		}
		if strings.TrimSpace(e.Description) == "" && strings.TrimSpace(e.Detail) == "" {
			errs = append(errs, fmt.Errorf("%s의 description/detail이 모두 비어 있습니다", label))
		}
		if len(e.Commands) == 0 {
			errs = append(errs, fmt.Errorf("%s에 재현 가능한 명령이 없습니다", label))
		}
		if !kbHasVerification(e) {
			errs = append(errs, fmt.Errorf("%s에 검증 방법이 없습니다(detail에 「검증」 또는 「재현」 설명 필요)", label))
		}
		if !kbHasBoundary(e) {
			errs = append(errs, fmt.Errorf("%s에 경계/오탐 설명이 없습니다(detail에 「오탐/경계/전제/적용/제한」 중 하나 필요)", label))
		}
		if err := ValidateKBEntryInput(e); err != nil {
			errs = append(errs, fmt.Errorf("%s %v", label, err))
		}
	}
	return errs
}

func kbHasVerification(e KBEntryInput) bool {
	return strings.Contains(e.Detail, "验证") || strings.Contains(e.Detail, "复现") ||
		strings.Contains(e.Detail, "검증") || strings.Contains(e.Detail, "재현")
}

func kbHasBoundary(e KBEntryInput) bool {
	for _, k := range []string{"误报", "边界", "前置", "适用", "限制", "오탐", "경계", "전제", "적용", "제한", "해당 없음"} {
		if strings.Contains(e.Detail, k) {
			return true
		}
	}
	return false
}

// ValidateKBEntryInput은 lint/import에 노출하는 항목 검사다(Create의 정규화 규칙 재사용).
func ValidateKBEntryInput(in KBEntryInput) error {
	_, _, err := normalizeKBEntryInput(in)
	return err
}
