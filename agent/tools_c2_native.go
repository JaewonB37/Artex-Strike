package agent

// 네이티브 C2 도구: 스크립트 임플란트(PowerShell/Python)의 리스너, 페이로드, 세션, 승인,
// 작업과 이벤트. 공용망 beacon 엔드포인트는 관리자 JWT 체계 안에 있지 않다. 도구 호출은 여전히 작업 경계,
// 로컬 실행 게이트, 감사의 제약을 받는다.
//
// 공개 버전의 승인 경계(내부 버전과의 차이): 임플란트 등록은 pending으로만 저장된다. 관리자/메인 Agent가
// c2_session_approve로 명시적으로 통과시키며, 거부하면 종료 상태가 된다. 세션은 승인되지 않으면 작업을 받을 수 없다
// (서버 측 EnqueueTask도 pending 세션을 거부하는 이중 안전장치).

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/chu0119/pojun/db"
)

type NativeC2Store interface {
	C2CreateListener(ctx context.Context, taskID int64, name, bindHost, baseURL string, port int) (*db.C2Listener, error)
	C2StartListener(ctx context.Context, taskID, listenerID int64) error
	C2StopListener(ctx context.Context, taskID, listenerID int64) error
	C2GeneratePayload(ctx context.Context, taskID, listenerID int64, osName, format string, ttlMinutes int) (map[string]any, error)
	C2ListListeners(ctx context.Context, taskID int64) ([]db.C2Listener, error)
	C2ListSessions(ctx context.Context, taskID, listenerID int64) ([]db.C2Session, error)
	C2ApproveSession(ctx context.Context, taskID, sessionID int64) error
	C2RejectSession(ctx context.Context, taskID, sessionID int64) error
	C2EnqueueTask(ctx context.Context, taskID, sessionID int64, command string, requireApproval bool) (*db.C2Task, error)
	C2ListTasks(ctx context.Context, taskID, sessionID int64) ([]db.C2Task, error)
	C2ApproveTask(ctx context.Context, taskID, taskRowID int64, approve bool) error
	C2CancelTask(ctx context.Context, taskID, taskRowID int64) error
	C2ListEvents(ctx context.Context, taskID, listenerID int64) ([]db.C2Event, error)
}

var nativeC2 NativeC2Store

func SetNativeC2Store(s NativeC2Store) { nativeC2 = s }

func (t *ToolSet) c2nUnavailable() (actool.Result, bool) {
	if nativeC2 == nil {
		return actool.Errorf("네이티브 C2가 비활성입니다(서버 미초기화)"), true
	}
	if t.taskID <= 0 {
		return actool.Errorf("이 도구에는 작업 컨텍스트가 필요합니다"), true
	}
	return actool.Result{}, false
}

func (t *ToolSet) c2ListenerCreate() actool.CoreTool {
	return writeTool("c2_listener_create",
		"네이티브 C2 HTTP 리스너(스크립트 임플란트 콜백용)를 만들고 즉시 시작합니다. 임플란트가 도달할 수 있는 base_url(리버스 프록시/TLS 종료는 직접 책임)과 1024-65535 포트가 필요합니다. 리스너가 로컬 포트에 바인딩하는 것은 능력 경계 변경입니다. 생성 후 payload는 c2_payload로 만듭니다. 임플란트가 온라인이 되면 수동 승인(c2_session_approve)이 필요합니다.",
		obj(map[string]any{
			"name":      str("리스너 이름(비워 둘 수 있음)"),
			"bind_host": str("바인딩 주소, 기본 127.0.0.1. 대상이 직접 연결해야 하면 0.0.0.0"),
			"port":      intp("리스닝 포트 1024-65535"),
			"base_url":  str("임플란트 콜백 기본 주소, 예: https://c2.example.com:8443(필수)"),
		}, "port", "base_url"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			if r, bad := t.c2nUnavailable(); bad {
				return r, nil
			}
			var a struct {
				Name     string `json:"name"`
				BindHost string `json:"bind_host"`
				Port     int    `json:"port"`
				BaseURL  string `json:"base_url"`
			}
			_ = json.Unmarshal(in, &a)
			l, err := nativeC2.C2CreateListener(ctx, t.taskID, a.Name, a.BindHost, a.BaseURL, a.Port)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			b, _ := json.Marshal(l)
			return actool.Text(string(b)), nil
		})
}

func (t *ToolSet) c2ListenerStart() actool.CoreTool {
	return writeTool("c2_listener_start", "존재하지만 실행 중이 아닌 네이티브 C2 리스너를 시작합니다.",
		obj(map[string]any{"listener_id": idp("리스너 id")}, "listener_id"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			if r, bad := t.c2nUnavailable(); bad {
				return r, nil
			}
			id := c2Pid(in, "listener_id")
			if id <= 0 {
				return actool.Errorf("listener_id는 필수입니다"), nil
			}
			if err := nativeC2.C2StartListener(ctx, t.taskID, id); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return actool.Text(fmt.Sprintf("리스너 %d이(가) 시작되었습니다", id)), nil
		})
}

func (t *ToolSet) c2ListenerStop() actool.CoreTool {
	return writeTool("c2_listener_stop", "네이티브 C2 리스너를 중지합니다. 온라인 세션은 offline으로 표시되고 기록은 보존됩니다.",
		obj(map[string]any{"listener_id": idp("리스너 id")}, "listener_id"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			if r, bad := t.c2nUnavailable(); bad {
				return r, nil
			}
			id := c2Pid(in, "listener_id")
			if id <= 0 {
				return actool.Errorf("listener_id는 필수입니다"), nil
			}
			if err := nativeC2.C2StopListener(ctx, t.taskID, id); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return actool.Text(fmt.Sprintf("리스너 %d이(가) 중지되었습니다", id)), nil
		})
}

func (t *ToolSet) c2Payload() actool.CoreTool {
	return writeTool("c2_payload",
		"네이티브 C2 HTTP 리스너용 스크립트 임플란트를 생성합니다(Windows는 PowerShell 7, Linux는 Python이며 cryptography 필요). 스크립트 본문과 만료 시간을 반환합니다. 스크립트에는 bootstrap secret이 있어 한 번만 반환되며, 스크립트 내용을 로그나 감사에 쓰지 마세요. 생성 후 Bash/파일로 대상에 전달해 시작하는 것은 당신이 합니다.",
		obj(map[string]any{
			"listener_id": idp("리스너 id"),
			"os":          str("대상 시스템: windows / linux(스크립트 유형 결정)"),
			"format":      str("선택 format: python(기본, 크로스 플랫폼) 또는 powershell(Windows 우선)"),
			"ttl_minutes": intp("payload 유효 기간(분), 기본 1440, 최대 43200"),
		}, "listener_id", "os"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			if r, bad := t.c2nUnavailable(); bad {
				return r, nil
			}
			var a struct {
				ListenerID json.RawMessage `json:"listener_id"`
				OS         string          `json:"os"`
				Format     string          `json:"format"`
				TTLMinutes int             `json:"ttl_minutes"`
			}
			_ = json.Unmarshal(in, &a)
			id := pid(a.ListenerID)
			if id <= 0 {
				return actool.Errorf("listener_id는 필수입니다"), nil
			}
			out, err := nativeC2.C2GeneratePayload(ctx, t.taskID, id, a.OS, a.Format, a.TTLMinutes)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return jsonResult(out)
		})
}

func (t *ToolSet) c2Sessions() actool.CoreTool {
	return readTool("c2_sessions", "리스너 하나(또는 이 작업 전체)의 네이티브 C2 세션을 나열합니다: 호스트/사용자/OS/마지막 하트비트/상태(pending=승인 대기).",
		obj(map[string]any{"listener_id": idp("선택: 특정 리스너의 세션만 보기")}),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			if r, bad := t.c2nUnavailable(); bad {
				return r, nil
			}
			rows, err := nativeC2.C2ListSessions(ctx, t.taskID, c2Pid(in, "listener_id"))
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return jsonResult(map[string]any{"sessions": rows})
		})
}

// c2SessionApprove는 승인 대기 중인 임플란트 세션 하나를 승인/거부한다(공개 버전의 승인 경계).
func (t *ToolSet) c2SessionApprove() actool.CoreTool {
	return writeTool("c2_session_approve",
		"승인 대기(pending) 중인 네이티브 C2 임플란트 세션을 승인하거나 거부합니다. 승인해야만 작업을 내릴 수 있습니다. 거부는 종료 상태입니다(세션 키가 폐기되며, 임플란트가 다시 등록하면 새 승인 대기 레코드가 생성됨). 인가 범위 안임이 확인된 호스트만 승인하세요.",
		obj(map[string]any{
			"session_id": idp("C2 세션 id(c2_sessions가 반환한 id)"),
			"approve":    map[string]any{"type": "boolean", "description": "true=온라인 승인, false=거부(종료 상태)"},
		}, "session_id", "approve"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			if r, bad := t.c2nUnavailable(); bad {
				return r, nil
			}
			var a struct {
				SessionID json.RawMessage `json:"session_id"`
				Approve   bool            `json:"approve"`
			}
			_ = json.Unmarshal(in, &a)
			id := pid(a.SessionID)
			if id <= 0 {
				return actool.Errorf("session_id는 필수입니다"), nil
			}
			if a.Approve {
				if err := nativeC2.C2ApproveSession(ctx, t.taskID, id); err != nil {
					return actool.Errorf(err.Error()), nil
				}
				return actool.Text(fmt.Sprintf("세션 %d이(가) 온라인으로 승인되었습니다", id)), nil
			}
			if err := nativeC2.C2RejectSession(ctx, t.taskID, id); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return actool.Text(fmt.Sprintf("세션 %d이(가) 거부되었습니다(종료 상태)", id)), nil
		})
}

func (t *ToolSet) c2Task() actool.CoreTool {
	return writeTool("c2_task",
		"【승인되어 온라인인】 네이티브 C2 세션에 명령을 내립니다. 기본은 즉시 전달하며, require_approval=true이면 작업이 승인 대기에 들어가 사람이나 c2_task_approve가 허용해야 합니다. pending(미승인) 세션에는 내릴 수 없습니다. 명령과 출력은 감사 기록됩니다.",
		obj(map[string]any{
			"session_id":       idp("C2 세션 id(c2_sessions가 반환한 id이며 session_id 문자열이 아님)"),
			"command":          str("실행할 명령"),
			"require_approval": map[string]any{"type": "boolean", "description": "true=승인 후 전달"},
		}, "session_id", "command"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			if r, bad := t.c2nUnavailable(); bad {
				return r, nil
			}
			var a struct {
				SessionID       json.RawMessage `json:"session_id"`
				Command         string          `json:"command"`
				RequireApproval bool            `json:"require_approval"`
			}
			_ = json.Unmarshal(in, &a)
			sid := pid(a.SessionID)
			if sid <= 0 || strings.TrimSpace(a.Command) == "" {
				return actool.Errorf("session_id와 command는 필수입니다"), nil
			}
			task, err := nativeC2.C2EnqueueTask(ctx, t.taskID, sid, a.Command, a.RequireApproval)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return jsonResult(task)
		})
}

func (t *ToolSet) c2Tasks() actool.CoreTool {
	return readTool("c2_tasks", "네이티브 C2 세션의 작업 이력(상태/승인/출력)을 봅니다.",
		obj(map[string]any{"session_id": idp("C2 세션 id")}, "session_id"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			if r, bad := t.c2nUnavailable(); bad {
				return r, nil
			}
			rows, err := nativeC2.C2ListTasks(ctx, t.taskID, c2Pid(in, "session_id"))
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return jsonResult(map[string]any{"tasks": rows})
		})
}

func (t *ToolSet) c2TaskApprove() actool.CoreTool {
	return writeTool("c2_task_approve", "승인 대기 중인 네이티브 C2 작업을 승인하거나 거부합니다.",
		obj(map[string]any{
			"task_id": idp("작업 행 id"),
			"approve": map[string]any{"type": "boolean", "description": "true=승인, false=거부"},
		}, "task_id", "approve"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			if r, bad := t.c2nUnavailable(); bad {
				return r, nil
			}
			var a struct {
				TaskID  json.RawMessage `json:"task_id"`
				Approve bool            `json:"approve"`
			}
			_ = json.Unmarshal(in, &a)
			id := pid(a.TaskID)
			if id <= 0 {
				return actool.Errorf("task_id는 필수입니다"), nil
			}
			if err := nativeC2.C2ApproveTask(ctx, t.taskID, id, a.Approve); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return actool.Text(fmt.Sprintf("작업 %d의 승인 상태가 갱신되었습니다", id)), nil
		})
}

func (t *ToolSet) c2TaskCancel() actool.CoreTool {
	return writeTool("c2_task_cancel", "아직 끝나지 않은 네이티브 C2 작업을 취소합니다.",
		obj(map[string]any{"task_id": idp("작업 행 id")}, "task_id"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			if r, bad := t.c2nUnavailable(); bad {
				return r, nil
			}
			id := c2Pid(in, "task_id")
			if id <= 0 {
				return actool.Errorf("task_id는 필수입니다"), nil
			}
			if err := nativeC2.C2CancelTask(ctx, t.taskID, id); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return actool.Text(fmt.Sprintf("작업 %d이(가) 취소되었습니다", id)), nil
		})
}

func (t *ToolSet) c2Events() actool.CoreTool {
	return readTool("c2_events", "네이티브 C2 이벤트(시작/중지/온라인/작업/승인/오류)를 봅니다.",
		obj(map[string]any{"listener_id": idp("선택: 특정 리스너만 보기")}),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			if r, bad := t.c2nUnavailable(); bad {
				return r, nil
			}
			rows, err := nativeC2.C2ListEvents(ctx, t.taskID, c2Pid(in, "listener_id"))
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return jsonResult(map[string]any{"events": rows})
		})
}

// NativeC2Tools is the shared native-C2 tool slice.
func (t *ToolSet) NativeC2Tools() []actool.CoreTool {
	return []actool.CoreTool{
		t.c2ListenerCreate(), t.c2ListenerStart(), t.c2ListenerStop(), t.c2Payload(),
		t.c2Sessions(), t.c2SessionApprove(), t.c2Task(), t.c2Tasks(), t.c2TaskApprove(), t.c2TaskCancel(), t.c2Events(),
	}
}

// c2Pid parses an optional id field from a raw tool input.
func c2Pid(in json.RawMessage, key string) int64 {
	var m map[string]json.RawMessage
	if json.Unmarshal(in, &m) != nil {
		return 0
	}
	raw, ok := m[key]
	if !ok {
		return 0
	}
	return pid(raw)
}
