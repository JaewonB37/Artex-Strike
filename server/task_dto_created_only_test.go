package server

import "testing"

// TestTaskDTOCreatedOnlyFlag는 「생성됨」 파생 로직을 검증한다. 일시 정지 상태 + 실행 이력 없음(first_run이 비어 있음)일 때만
// 「생성됨」이며, 실행 후 일시 정지되면 일반 일시 정지 상태다. 프런트엔드는 이 플래그로 라벨과 색상을 바꾼다.
func TestTaskDTOCreatedOnlyFlag(t *testing.T) {
	only := &Task{ID: "1", ExpID: 1, Status: "created", Paused: true}
	dto := taskDTO(only, "created")
	if !dto.CreatedOnly {
		t.Fatal("仅创建任务（paused + 未运行）必须带 created_only=true")
	}
	if dto.FirstRunUnix != 0 {
		t.Fatalf("未运行任务 first_run_unix 应为 0，得到 %d", dto.FirstRunUnix)
	}

	ranThenPaused := &Task{ID: "2", ExpID: 2, Status: "paused", Paused: true, FirstRunAt: 1700000000}
	dto2 := taskDTO(ranThenPaused, "paused")
	if dto2.CreatedOnly {
		t.Fatal("跑过之后被暂停的任务不能标成仅创建")
	}
	if dto2.FirstRunUnix != 1700000000 {
		t.Fatalf("时间字段未透出: first=%d", dto2.FirstRunUnix)
	}

	// 종료 상태에서 복구된 후 first_run_at이 초기화될 수 있지만, status가 이미 running이므로 일시 정지 시에는 여전히 「일시 정지됨」이다.
	revived := &Task{ID: "4", ExpID: 4, Status: "running", Paused: true, FirstRunAt: 0}
	if dto4 := taskDTO(revived, "running"); dto4.CreatedOnly {
		t.Fatal("终态复活后 first_run_at 为空的暂停任务不能标成仅创建")
	}

	// 종료 상태 작업은 first_run이 비어 있어도 「생성됨」으로 표시하면 안 된다(예: 사람이 직접 마무리한 경우).
	terminal := &Task{ID: "3", ExpID: 3, Status: "timeout", Paused: true}
	if dto3 := taskDTO(terminal, "timeout"); dto3.CreatedOnly {
		t.Fatal("终态任务不能标成仅创建")
	}
}
