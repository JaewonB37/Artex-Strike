package db

import (
	"strings"
	"testing"
)

// v0.4.60: 내장 작업 Playbook 씨앗 — 두 묶음 템플릿 저장, 멱등, 검색 가능.
func TestSeedBuiltinTaskPlaybooks(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer d.Close()
	// 깨끗한 묶음: 이 테스트의 과거 파종 표시와 같은 이름 템플릿 청소(공유 테스트 DB).
	_, _ = d.Exec(`DELETE FROM task_templates WHERE name LIKE 'Playbook%'`)
	_, _ = d.Exec(`DELETE FROM settings WHERE key IN ('task_playbooks_v1','task_playbooks_v2')`)

	if err := d.seedBuiltinTaskPlaybooks(); err != nil {
		t.Fatalf("seed v1: %v", err)
	}
	if err := d.seedBuiltinTaskPlaybooksV2(); err != nil {
		t.Fatalf("seed v2: %v", err)
	}
	list, err := d.ListTaskTemplates()
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, tpl := range list {
		if strings.HasPrefix(tpl.Name, "Playbook:") {
			count++
			if !strings.Contains(tpl.Goal, "[Internal workflow") && !strings.Contains(tpl.Goal, "[Deliverables") {
				t.Errorf("playbook %q 缺少结构化工作流段", tpl.Name)
			}
		}
	}
	want := len(builtinTaskPlaybooks) + len(builtinTaskPlaybooksV2)
	if count != want {
		t.Fatalf("playbook 数=%d want %d", count, want)
	}
	// 멱등: 한 번 더 돌려도 추가·오류 없음(flag 이미 done).
	before := len(list)
	if err := d.seedBuiltinTaskPlaybooks(); err != nil {
		t.Fatalf("second seed v1: %v", err)
	}
	if err := d.seedBuiltinTaskPlaybooksV2(); err != nil {
		t.Fatalf("second seed v2: %v", err)
	}
	after, _ := d.ListTaskTemplates()
	if len(after) != before {
		t.Fatalf("重复种子不应新增：before=%d after=%d", before, len(after))
	}
}

// 옛 DB 마이그레이션: v1이 done일 때도 v2는 삽입해야 함(첫 묶음 flag 설계의 알려진 함정).
func TestSeedBuiltinTaskPlaybooksV2OnOldDB(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer d.Close()
	_, _ = d.Exec(`DELETE FROM task_templates WHERE name LIKE 'Playbook%'`)
	_, _ = d.Exec(`DELETE FROM settings WHERE key IN ('task_playbooks_v1','task_playbooks_v2')`)
	// 옛 DB 모사: v1은 실행 완료, v2는 실행한 적 없음.
	if _, err := d.Exec(`INSERT INTO settings(key,value) VALUES ('task_playbooks_v1','done') ON CONFLICT (key) DO UPDATE SET value='done'`); err != nil {
		t.Fatalf("set v1 done: %v", err)
	}
	if err := d.seedBuiltinTaskPlaybooks(); err != nil {
		t.Fatalf("seed v1: %v", err)
	}
	if err := d.seedBuiltinTaskPlaybooksV2(); err != nil {
		t.Fatalf("seed v2: %v", err)
	}
	list, err := d.ListTaskTemplates()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, tpl := range list {
		if strings.Contains(tpl.Name, "Mini-Program") {
			found = true
		}
	}
	if !found {
		t.Fatalf("v2 模板未插入（v1=done 不应阻塞 v2）")
	}
}
