package server

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// 로컬 테스트 환경 실측: POST /api/tasks에 설명 길이 상한이 없어 1 MiB 설명이 그대로 201로 DB에 저장되었다.
// 설명은 planner/worker 프롬프트 접두사에 포함되고 작업 목록에도 그대로 반환되므로 매 라운드 토큰을 낭비한다.
func TestValidateTaskText(t *testing.T) {
	if err := validateTaskText("description", strings.Repeat("a", maxTaskTextLen)); err != nil {
		t.Fatalf("恰好上限应通过: %v", err)
	}
	if err := validateTaskText("description", strings.Repeat("a", maxTaskTextLen+1)); err == nil {
		t.Fatal("超限 1 字节应拒绝")
	}
	if err := validateTaskText("goal", strings.Repeat("攻", maxTaskTextLen/3)); err != nil {
		t.Fatalf("中文在上限内应通过: %v", err)
	}
}

func TestCreateTaskRejectsOversizedDescription(t *testing.T) {
	body := `{"description":"` + strings.Repeat("a", maxTaskTextLen+1) + `","goal":"g"}`
	rec := httptest.NewRecorder()
	// 검증은 DB/Manager 접근 전에 수행되므로 빈 Server로 충분하다.
	(&Server{}).createTask(rec, httptest.NewRequest("POST", "/api/tasks", strings.NewReader(body)))
	if rec.Code != 400 {
		t.Fatalf("超长描述应 400，得到 %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "description이(가) 너무 깁니다") {
		t.Fatalf("错误文案应指出字段，得到 %s", rec.Body.String())
	}
}
