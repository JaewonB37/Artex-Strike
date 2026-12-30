package agent

import (
	"testing"

	actool "github.com/Autumn-27/norma/tool"
)

// local_exec를 끈 agent는 로컬 실행/파일 쓰기 도구를 모두 버리고 읽기 전용 검사와 플랫폼 도구만 남겨야 함 —
// 아니면 「spawn_task로 일 배분」은 프롬프트 한 줄일 뿐이고 모델 손에 Bash가 남아 실측에서 직접 손을 댄다.
func TestDropLocalExecTools(t *testing.T) {
	base := actool.DefaultTools()
	// 플랫폼/편성 도구는 SDK 행이 없으므로 그대로 유지해야 함.
	spawn := actool.Build(actool.Spec{Name: "spawn_task", Description: "d"})
	// shell_*은 대화형 PTY 세션 계열: Bash와 같은 일의 다른 입구라 역시 제거해야 함.
	shellOpen := actool.Build(actool.Spec{Name: "shell_open", Description: "d"})
	base = append(base, spawn, shellOpen)

	kept := DropLocalExecTools(base)
	have := map[string]bool{}
	for _, tl := range kept {
		have[tl.Name()] = true
	}
	for _, banned := range []string{"Bash", "Write", "Edit", "MultiEdit", "NotebookEdit", "shell_open"} {
		if have[banned] {
			t.Errorf("%s 应被摘掉（本地执行已关闭）", banned)
		}
	}
	for _, want := range []string{"Read", "LS", "Glob", "Grep", "spawn_task"} {
		if !have[want] {
			t.Errorf("%s 应保留（只读检查 / 平台工具）", want)
		}
	}
}
