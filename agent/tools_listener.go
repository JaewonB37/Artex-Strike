package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/chu0119/pojun/listener"

	actool "github.com/Autumn-27/norma/tool"
)

// 콜백 수신기 도구(레드팀 킬체인의 C2 전단계): 리버스 shell / OOB 콜백을 받아 증거로 남긴다.
// 설계 경계는 listener 패키지 주석 참고. 이 도구 세트는 '받기 + 세션 보기'만 맡고, 대화형 shell은
// agent가 Bash의 nc/socat으로 직접 처리한다.
//
// 승인 의미: 시작/중지는 차단 규칙 「[builtin] Start/stop callback listener」를 거친다(ask, 사람의 확인. 이 머신의
// 포트를 여는 것은 플랫폼 역량 경계의 변경이다). 세션 조회는 읽기 전용이라 차단을 거치지 않는다.

var listenerMgr *listener.Manager

// ConnectBack은 agent에게 주는 콜백 인자다(payload의 LHOST/LPORT).
type ConnectBack struct {
	Mode  string `json:"mode"`
	LHOST string `json:"lhost"`
	LPORT int    `json:"lport"`
	Via   string `json:"via,omitempty"`
}

// connectBackFn은 server가 주입한다: 리스닝 포트를 대상이 접속해야 할 주소로 해석한다
// (direct=이 머신의 네트워크 인터페이스, ssh/manual=공인망 중계). nil=미주입(127.0.0.1로 폴백).
var connectBackFn func(port int) ConnectBack

// SetConnectBackResolver wires the C2 egress resolver.
func SetConnectBackResolver(fn func(port int) ConnectBack) { connectBackFn = fn }

// resolveConnectBack은 콜백 주소를 해석하며, 주입되지 않았으면 보수적인 폴백을 쓴다.
func resolveConnectBack(port int) ConnectBack {
	if connectBackFn != nil {
		return connectBackFn(port)
	}
	return ConnectBack{Mode: "direct", LHOST: "127.0.0.1", LPORT: port,
		Via: "C2 출구가 설정되지 않아 127.0.0.1로 폴백합니다(같은 머신 테스트에서만 도달 가능)"}
}

// SetListenerManager wires the process-wide callback-listener manager.
func SetListenerManager(m *listener.Manager) { listenerMgr = m }

func listenerUnavailable() (actool.Result, bool) {
	if listenerMgr == nil {
		return actool.Errorf("리버스 연결 수신기 비활성(서버 미초기화)"), true
	}
	return actool.Result{}, false
}

// listenerStart는 리스너를 하나 띄운다(ask 게이트는 차단 규칙 계층에 있다).
func (t *ToolSet) listenerStart() actool.CoreTool {
	return writeTool(
		"listener_start",
		"【TCP 리버스 연결 수신기】를 시작합니다: 이 머신에서 포트를 열어 리버스 shell / OOB 콜백을 받고, 각 세션의 출처, 시간, 캡처 내용(앞 64KB)을 기록합니다. 적합한 용도: RCE를 얻은 뒤 먼저 리스닝을 띄우고 콜백을 트리거, OOB 블라인드 검증, 다중 세션 수집. 포트는 1024-65535로 제한. 대화형 shell은 Bash의 nc/socat과 함께 쓰세요(이 도구는 받기와 증거 보존만 담당).",
		obj(map[string]any{
			"name": str("리스너 이름(영숫자-_., 전역 고유), 예: task1-shell"),
			"port": intp("리스닝 포트(1024-65535), 예: 4444"),
		}, "name", "port"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			if r, un := listenerUnavailable(); un {
				return r, nil
			}
			var a struct {
				Name string `json:"name"`
				Port int    `json:"port"`
			}
			_ = json.Unmarshal(in, &a)
			l, err := listenerMgr.Start(strings.TrimSpace(a.Name), a.Port)
			if err != nil {
				return actool.Errorf("시작 실패: " + err.Error()), nil
			}
			cb := resolveConnectBack(l.Port)
			return jsonResult(map[string]any{
				"name":         l.Name,
				"port":         l.Port,
				"started_at":   l.StartedAt,
				"connect_back": cb,
				"note": "리스닝이 시작되었습니다. 대상 콜백을 트리거할 때 LHOST=" + cb.LHOST +
					"、LPORT=" + fmt.Sprint(cb.LPORT) +
					"(이 값을 기준으로 하고 로컬 주소는 쓰지 마세요). 콜백 후 listener_sessions로 세션을 확인하고, 대화형 작업은 Bash의 nc/socat으로 로컬 포트에 연결하세요.",
			})
		},
	)
}

// listenerStop은 리스너를 멈추고 최종 세션 스냅샷을 가져온다.
func (t *ToolSet) listenerStop() actool.CoreTool {
	return writeTool(
		"listener_stop",
		"리버스 연결 수신기 하나를 중지하고 전체 세션 기록(출처/시간/캡처 내용)을 반환합니다 — 마무리 보관이나 포트 변경 시 사용.",
		obj(map[string]any{
			"name": str("중지할 리스너 이름"),
		}, "name"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			if r, un := listenerUnavailable(); un {
				return r, nil
			}
			var a struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal(in, &a)
			sessions, err := listenerMgr.Stop(strings.TrimSpace(a.Name))
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return jsonResult(map[string]any{
				"stopped":  a.Name,
				"sessions": sessions,
			})
		},
	)
}

// listenerSessions는 리스너가 포착한 세션을 조회한다(읽기 전용).
func (t *ToolSet) listenerSessions() actool.CoreTool {
	return readTool(
		"listener_sessions",
		"리버스 연결 수신기가 캡처한 세션 목록을 봅니다: 콜백마다 출처 IP:포트, 연결 시간, 바이트 수, 캡처 내용 미리보기. 세션을 얻은 뒤 Bash로 더 깊이 들어갈 수 있으며(예: socat/nc 인수), 핵심 내용을 증거로 보고하세요.",
		obj(map[string]any{
			"name": str("리스너 이름"),
		}, "name"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			if r, un := listenerUnavailable(); un {
				return r, nil
			}
			var a struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal(in, &a)
			sessions, ok := listenerMgr.Get(strings.TrimSpace(a.Name))
			if !ok {
				return actool.Errorf(fmt.Sprintf("리스너 %q이(가) 없습니다(먼저 listener_start로 시작)", a.Name)), nil
			}
			return jsonResult(map[string]any{
				"name":     a.Name,
				"sessions": sessions,
				"note":     "preview는 각 세션이 캡처한 앞 64KB입니다. 대화형 인수는 Bash nc/socat으로 로컬 포트에 연결하세요",
			})
		},
	)
}
