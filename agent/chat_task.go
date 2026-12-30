package agent

import (
	"context"
	"os"
	"time"

	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/chu0119/pojun/db"
	"github.com/chu0119/pojun/intercept"
)

// TaskChatSpec describes one task-bound conversation turn(S2가 내부 버전
// chat_task.go에서 이관했으며 공개 버전 역량에 맞춰 줄였다). 공개 버전은 현재 '계획 교정'(PlanReview)에만 쓴다:
// 세션은 일반 대화 스레드(activities + transcript)지만 agent는 작업 그래프와 한 묶음의
// 읽기 전용 + 제어면 도구를 받는다. 실행류 도구, WebFetch, SDK 기본 도구 세트는 절대 받지 못한다.
type TaskChatSpec struct {
	TaskID int64
	Goal   string
	Store  *db.ExplorationStore
	// WorkDir은 이 세션의 작업 디렉터리(<data>/sessions/conv-<id>)다. 세션 페이지의 업로드 디렉터리와 일치해야
	// follow-up 메시지에 있는 첨부 파일 경로를 해석할 수 있다.
	WorkDir   string
	SessionID string // transcript session id ("exp<expID>-planreview-<convID>")

	// PlanReview=true이면 '계획 교정' 읽기 전용 + 제어 도구 세트를 쓴다. 콜백은 server가 주입하여
	// pause/steer/kill이 실제로 엔진에 전달되게 하고, hint/제안은 작업 자체의 planner 깨우기 통로를 쓴다.
	KillWork   func(intentID int64) error
	SteerWork  func(intentID int64, msg string) error
	Notify     func()
	NotifyHint func([]string)
}

// ChatInTask runs ONE task-bound conversation turn. It is ChatAgent.Chat plus the
// task tool set and task prompt framing — the same execution core, without the
// coordinator tools or any target-facing tool.(공개 버전은 PlanReview 통로만 구현한다.
// 전문가 실행면(ExpertTools)은 내부 버전 전문가 팩에 의존하므로 이번 이관 범위에 없다.)
func (c *ChatAgent) ChatInTask(ctx context.Context, agentKey string, spec TaskChatSpec,
	message string, maxTurns int, maxDuration time.Duration, webSearch bool,
	emit func(db.Activity)) (string, error) {
	if !specPlanReviewOnly(agentKey, &spec) {
		return "", errChatInTaskUnsupported
	}
	ws := c.webSearch
	if !webSearch {
		ws.Enabled = false
	}
	// 계획 교정은 항상 읽기 전용 + 제어면이다.
	if spec.WorkDir == "" {
		spec.WorkDir = c.workDir
	}
	_ = os.MkdirAll(spec.WorkDir, 0o755)
	ctx = intercept.WithReviewWorkingDirectory(ctx, spec.WorkDir)

	tsx := NewToolSet(spec.Store, "human")
	tsx.SetVision(c.vision())
	if spec.KillWork != nil {
		tsx.killWork = spec.KillWork
	}
	if spec.SteerWork != nil {
		tsx.steerWork = spec.SteerWork
	}
	if spec.Notify != nil {
		tsx.SetNotify(spec.Notify)
	}
	if spec.NotifyHint != nil {
		tsx.SetNotifyHint(spec.NotifyHint)
	}
	tsx.SetTaskID(spec.TaskID)
	tsx.SetEgressProxy(c.proxyAddr, c.proxyCACert)
	tsx.SetRunDir(spec.WorkDir)
	// RunInfo must exist before tool metering/로그 so this expert run attributes
	// to the task.
	ctx = WithRunInfo(ctx, RunInfo{TaskID: spec.TaskID, ExplorationID: explorationID(spec.Store), SessionID: spec.SessionID, Kind: KindChat})

	// 선별한 도구 세트를 그대로 쓰며 AugmentTools/ToolResolve를 거치지 않는다: 계획 교정은 읽기 전용 + 제어면이므로
	// skill/MCP를 불러오지 않고 tools 테이블의 바인딩 필터도 받지 않는다(agent key가 내장 planreview라
	// 바인딩 테이블에 해당 행이 없고, 바인딩으로 필터링하면 도구 전체가 걸러진다).
	base := tsx.PlanReviewTools()

	sysPrompt := planReviewSystem(agentKey, spec.Goal, c.workDir, spec.WorkDir)
	system, boundary := deferredSystem(sysPrompt, DeferredInfo{})
	opts := agentcore.Options{
		Provider:       c.prov,
		SystemPrompt:   system,
		DynamicBoundary: boundary,
		Tools:          base,
		PermissionMode: permission.ModeBypass,
		// 읽기 전용 + 제어면: WebFetch/웹 검색은 모두 끈다(임의의 대상 URL을 읽어 디스크에 저장할 수 있는 도구는
		// 실행면과 같다).
		EnableWebFetch:  false,
		EnableWebSearch: false,
		BashEnv:         bashChildEnv(c.proxyAddr, c.proxyCACert),
		WorkingDir:      spec.WorkDir,
		MaxTurns:        maxTurns,
		MaxDuration:     maxDuration,
		Compaction:      compactionConfig(c.window),
		Todos:           actool.NewTodoStore(),
		ToolOutputDir:   cmdOutDir(spec.WorkDir),
		Settlement:      wrapupSettlement(agentKey, nil),
		NonStreaming:    c.nonStreaming(),
		MaxTokens:       effectiveMaxTokens(agentKey, c.maxTokens()),
	}
	if c.guard != nil {
		opts.Hooks = wrapToolLog(c.guard.Hooks(), KindChat, "")
	} else {
		opts.Hooks = toolLogSink(KindChat)
	}
	if c.tx != nil && spec.SessionID != "" {
		opts.Transcript = c.tx
		opts.SessionID = spec.SessionID
	}
	enableNoa(&opts, c.noaEnabledFn, c.workDir, spec.SessionID, noaWarn(spec.SessionID))
	ctx = attachSideCapture(ctx, &opts)
	s := agentcore.NewSession(opts)
	defer s.Close()
	if c.tx != nil && spec.SessionID != "" {
		_ = s.Resume(spec.SessionID)
	}
	text, _, err := captureRunSession(ctx, s, message, func(r db.Activity) {
		if emit != nil {
			r.Worker = agentKey
			emit(r)
		}
	})
	return text, err
}

// specPlanReviewOnly keeps ChatInTask honest: the public build only mounts the
// plan-review control-plane conversation. Future task experts must opt in
// explicitly instead of silently inheriting the expert toolset.
func specPlanReviewOnly(agentKey string, spec *TaskChatSpec) bool {
	return agentKey == "planreview" && spec != nil && spec.Store != nil
}

// errChatInTaskUnsupported marks a task-chat request the public build cannot
// mount (no expert toolset without the internal expert-pack infra).
var errChatInTaskUnsupported = errChatUnsupported{}

type errChatUnsupported struct{}

func (errChatUnsupported) Error() string {
	return "작업에 연결된 대화는 현재 계획 수정(planreview)만 지원합니다"
}
