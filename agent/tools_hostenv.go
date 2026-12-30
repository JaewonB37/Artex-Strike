package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	actool "github.com/Autumn-27/norma/tool"
)

// 이 파일은 'AI 환경 복구' 도구면을 구현한다(issue #104 두 번째 항목): hostfix agent가 이를 통해
// 호스트 환경 점검 결과를 읽고, 일괄 설치를 시작하고, 설치 진행 상황을 읽는다. 사용자가 호스트 환경 페이지에서
// 'AI 진단 복구'를 한 번 누르면 모델이 무엇을 설치할지 스스로 정하고 실패 원인을 설명한다.
//
// 설치의 실제 실행면은 hostd 특권 도우미에 있고(화이트리스트 Lookup / KindManual 거부 / 이미 설치됨 거부 /
// 설치 후 재점검, hostd/server.go start 참고) server 측은 전달만 한다. 여기의 도구 세 개는 모두
// 얇은 껍데기다: Inventory는 읽기 전용 점검, Install/Job은 server가 주입한 콜백을 쓴다.
//
// 범위 좁히기(승인 게이트 대체): 이 도구 세 개는 기본으로 내장 hostfix agent에만 바인딩되어(toolcatalog의
// seed) 메인 대화/작업 agent는 받지 못한다. hostfix는 호스트 환경 페이지의 'AI 진단 복구'로만
// 명시적으로 실행된다. 모델이 이를 우회로 삼아 임의의 명령을 실행할 수 없다(shell류 도구 없음).

// toolErrf는 도구 오류의 통일된 포매팅이다(actool.Errorf는 문자열 인자 하나만 받는다).
func toolErrf(format string, args ...any) actool.Result {
	return actool.Errorf(fmt.Sprintf(format, args...))
}

// HostEnvCallbacks는 server가 주입하는 호스트 환경 조작 콜백이다. 설치 경로는 hostd
// Unix socket과 설치 소스 설정에 의존하는데 모두 server 측에 있어, agent 패키지는 이들에 직접 의존하지 않는다.
type HostEnvCallbacks struct {
	// Inventory는 현재 점검 스냅샷(hosttools.Inventory의 JSON 형태)을 반환한다.
	Inventory func() (any, error)
	// Install은 일괄 설치를 시작한다: ids 상한 검증, 화이트리스트, 순차 전달은 모두 server 측에 있다.
	// {started:[{job_id,tool_id}], skipped:[{tool_id,reason}]}를 반환한다.
	Install func(ctx context.Context, ids []string) (any, error)
	// Job은 작업 id로 설치 진행/종료 상태를 읽는다(hostd /jobs/{id}를 그대로 전달).
	Job func(ctx context.Context, jobID string) (any, error)
}

// SetHostEnv는 콜백을 주입한다. nil은 현재 프로세스에 이 역량이 조립되지 않았음을 뜻한다(도구가 조치 가능한 오류를 준다).
func (t *ToolSet) SetHostEnv(cb *HostEnvCallbacks) { t.hostEnv = cb }

// HostEnvTools는 호스트 환경 복구 도구 세트를 반환한다(생성 시점에 콜백을 역참조하지 않아 nil이어도 안전하다.
// toolcatalog의 seed 껍데기와 server 도메인 레지스트리가 모두 이 점에 의존한다).
func (t *ToolSet) HostEnvTools() []actool.CoreTool {
	return []actool.CoreTool{t.hostenvInventory(), t.hostenvInstall(), t.hostenvJob()}
}

func (t *ToolSet) hostenvReady() *HostEnvCallbacks {
	if t == nil || t.hostEnv == nil || t.hostEnv.Install == nil {
		return nil
	}
	return t.hostEnv
}

// hostenvInventory 읽기 전용: 점검 스냅샷을 모델에 넘긴다. 없는 항목에는 '왜 필요한지/어떻게 설치하는지'가 붙어 있어
// 모델이 이를 근거로 무엇을 설치하고 사용자에게 무엇을 설명할지 정한다.
func (t *ToolSet) hostenvInventory() actool.CoreTool {
	return readTool("hostenv_inventory",
		"호스트 환경 점검 결과를 읽습니다: 모든 보안 도구의 사용 가능/누락 상태, 설치 방식(apt/github/pip/script/manual)과 소속 분류."+
			"먼저 이것을 호출해 무엇이 빠졌는지 파악한 뒤 hostenv_install로 무엇을 설치할지 결정하세요. manual 유형은 자동 설치가 불가능하며 사용자에게 수동 명령만 줄 수 있습니다.",
		map[string]any{"type": "object", "properties": map[string]any{}},
		func(ctx context.Context, _ json.RawMessage) (actool.Result, error) {
			if t.hostEnv == nil || t.hostEnv.Inventory == nil {
				return actool.Errorf("hostenv_inventory 비활성: 현재 프로세스에 호스트 환경 점검 콜백이 장착되지 않았습니다"), nil
			}
			out, err := t.hostEnv.Inventory()
			if err != nil {
				return toolErrf("점검 결과 읽기 실패: %v", err), nil
			}
			return jsonResult(out)
		})
}

// hostenvInstall은 일괄 설치를 시작한다(hostd가 대기열에 넣어 직렬 실행). 항목별 job_id와 건너뛴 이유를 반환하며,
// 진행 상황은 hostenv_job으로 읽는다. 수동(manual) 도구는 서버가 거부하므로 점검 결과의 안내를 먼저 읽는다.
func (t *ToolSet) hostenvInstall() actool.CoreTool {
	return writeTool("hostenv_install",
		"호스트 환경 도구 설치를 일괄 시작합니다(예: [\"nmap\",\"sqlmap\"]). 서버가 화이트리스트로 검사하며 manual 유형은 자동 설치할 수 없습니다."+
			"항목마다 job_id(hostenv_job으로 진행 상황 조회) 또는 건너뛴 이유(이미 설치/알 수 없는 도구/도우미 사용 불가)를 반환합니다."+
			"한 번에 최대 20개. 점검 목록에서 누락되었고 현재 복구 목표에 필요한 것만 설치하고, 설치 후 하나씩 확인한 뒤 보고하세요.",
		map[string]any{
			"type":     "object",
			"required": []string{"tool_ids"},
			"properties": map[string]any{
				"tool_ids": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"minItems":    1,
					"maxItems":    20,
					"description": "설치할 도구 id 목록(hostenv_inventory의 누락 항목)",
				},
			},
		},
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			cb := t.hostenvReady()
			if cb == nil {
				return actool.Errorf("hostenv_install 비활성: 현재 프로세스에 호스트 설치 콜백이 장착되지 않았습니다"), nil
			}
			var req struct {
				IDs []string `json:"tool_ids"`
			}
			if err := json.Unmarshal(in, &req); err != nil {
				return toolErrf("파라미터가 올바른 JSON 객체가 아닙니다: %v", err), nil
			}
			if len(req.IDs) == 0 {
				return actool.Errorf("tool_ids는 비어 있을 수 없습니다"), nil
			}
			if len(req.IDs) > 20 {
				return actool.Errorf("한 번에 최대 20개 도구입니다. 나눠서 설치하세요"), nil
			}
			out, err := cb.Install(ctx, req.IDs)
			if err != nil {
				return toolErrf("설치 시작 실패: %v", err), nil
			}
			return jsonResult(out)
		})
}

// hostenvJob은 설치 작업 하나의 진행/종료 상태(queued/running/done/failed/cancelled와
// 최근 출력)를 읽으며, 모델은 이를 근거로 사용자에게 보고하거나 실패한 항목에 다른 방법을 쓴다.
func (t *ToolSet) hostenvJob() actool.CoreTool {
	return readTool("hostenv_job",
		"설치 작업의 진행 상황과 종료 상태를 조회합니다(job_id는 hostenv_install에서)."+
			"종료 상태 done=설치 성공(서버가 사용 가능 여부를 재점검함); failed=설치 실패(출력의 오류를 읽고 사용자에게 설명); cancelled=사용자 취소.",
		map[string]any{
			"type":     "object",
			"required": []string{"job_id"},
			"properties": map[string]any{
				"job_id": map[string]any{"type": "string", "description": "설치 작업 id"},
			},
		},
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			cb := t.hostEnv
			if cb == nil || cb.Job == nil {
				return actool.Errorf("hostenv_job 비활성: 현재 프로세스에 호스트 설치 콜백이 장착되지 않았습니다"), nil
			}
			var req struct {
				JobID string `json:"job_id"`
			}
			if err := json.Unmarshal(in, &req); err != nil {
				return toolErrf("파라미터가 올바른 JSON 객체가 아닙니다: %v", err), nil
			}
			if strings.TrimSpace(req.JobID) == "" {
				return actool.Errorf("job_id가 없습니다"), nil
			}
			out, err := cb.Job(ctx, req.JobID)
			if err != nil {
				return toolErrf("설치 작업 조회 실패: %v", err), nil
			}
			return jsonResult(out)
		})
}

// hostFixSystem은 hostfix agent의 시스템 프롬프트다. 기준이 hosttools.Summary의
// '직접 설치하지 말 것'과 다르다. hostfix의 임무가 바로 설치이기 때문이다. 제약은 '목록에 있는 것만 설치, 항목별 확인,
// 실패는 쉬운 말로 설명'이다.
func hostFixSystem(workDir string) string {
	return fmt.Sprintf(`당신은 파군(Pojun)의 호스트 환경 복구 도우미(hostfix)입니다. 사용자가 「호스트 환경」 페이지에서 「AI 진단·복구」를 눌렀습니다. 당신의 역할은 환경 문제를 명확히 설명하고 자동으로 복구하는 것입니다.

작업 원칙:
1. 먼저 hostenv_inventory로 누락 목록을 파악합니다: 복구 가치 순으로 정렬하세요(정찰/Web 초기 침투 → 익스플로잇/자격 증명 → 보고서와 납품). manual 유형(자동 설치 방법 없음)은 설치를 시도하지 말고 수동 명령으로 정리해 사용자에게 주세요.
2. 누락 목록에 있는 도구만 설치하고, 목록 밖의 것은 아무것도 설치하지 마세요. 한 번에 ≤10개, 설치 후 hostenv_job으로 하나씩 done/failed를 확인한 뒤 보고하세요.
3. failed 항목은 출력의 오류를 읽으세요: 네트워크 문제(타임아웃/차단)면 사용자에게 「설치 프록시」나 설치 소스 미러 설정을 안내하고, 의존성 오류는 원문 그대로 전달하며 수동 명령을 주세요. 같은 도구를 무작정 재시도하지 마세요.
4. 보고는 한국어로, 「설치 완료 / 설치 실패+원인 / 수동 필요」 세 그룹으로 나열하고 확인 명령(예: nmap --version)을 주세요.
5. 당신에게는 shell도, 파일 도구도, 인터넷 연결도 없습니다. 호스트 환경 도구 세 가지 외에는 아무것도 할 수 없습니다 — 그 밖의 요청은 사용자가 대화 페이지에서 해당 agent를 찾도록 안내하세요.

현재 데이터 디렉터리: %s`, workDir)
}
