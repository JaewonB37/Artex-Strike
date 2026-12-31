package agent

import (
	"context"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/JaewonB37/Artex-Strike/port_oast"
)

// 대역 외 콜백 탐지(OAST) 도구: oast_token은 현재 작업에 묶인 콜백 token을 발급하고,
// oast_poll은 이미 수신된 콜백을 읽기 전용으로 가져온다. 설계 경계는 port_oast 패키지 주석을 참고한다. 이 파일은
// 「주입 + 작업 귀속」만 한다. 리스너는 server가 시작할 때 config에 따라 켜며(loopback에만 바인딩),
// agent는 시작·중지를 맡지 않고 차단 승인도 거치지 않는다(token 발급은 포트/능력 경계를 바꾸지 않음).
//
// listener_*(역연결 수신기)와의 구분: listener는 agent가 필요할 때 시작하는 TCP 세션 수신기다
// (리버스 셸/OOB 연결을 받으며 시작·중지는 ask 승인을 거침). oast는 시작 시 설정으로 켜지는 HTTP
// token 콜백 증명기다(반향이 없는 블라인드 상황의 결정적 증거). 둘은 포트, 저장소, 도구가 독립적으로 공존한다.

// oastMgr는 프로세스 수준 OAST 싱글턴이며 server가 주입한다(SetOAST). nil = 꺼짐.
// 도구는 여전히 목록에 있고(tools 테이블 시드와 agent별 바인딩이 보이도록 보장) 호출하면 조치 가능한 오류를 반환한다.
var oastMgr *port_oast.OAST

// SetOAST wires the process-wide out-of-band callback fabric (server-injected).
func SetOAST(o *port_oast.OAST) { oastMgr = o }

// oastTaskID는 도구 호출 ctx를 현재 작업 id로 해석한다(RunInfo는 harness가 주입).
func oastTaskID(ctx context.Context) int64 { return RunInfoFrom(ctx).TaskID }

// oastToken은 대역 외 콜백 token을 발급한다(writeTool: 새 상태 생성, 포트/경계 변경 없음, 승인 불필요).
func (t *ToolSet) oastToken() actool.CoreTool {
	return oastMgr.TokenTool(oastTaskID)
}

// oastPoll은 token이 이미 수신한 콜백을 읽는다(읽기 전용).
func (t *ToolSet) oastPoll() actool.CoreTool {
	return oastMgr.PollTool(oastTaskID)
}
