package agent

import (
	"log"
	"path/filepath"

	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/noaadapter"
)

// noaWarn returns a diagnostics sink tagging non-fatal noa messages with the
// session, routed through the package logger (agents have no per-instance one).
func noaWarn(session string) func(string) {
	return func(msg string) { log.Printf("[noa] %s: %s", session, msg) }
}

// noa는 norma v0.4.0이 도입한 '모델 주도 컨텍스트 압축' 메커니즘이며, 플랫폼 실험 기능으로서 사용자가
// 시스템 설정에서 켜고 끈다. 내장 compaction과는 상호 배타적이다: noaadapter.Enable이 유일한 입구로, 한 번에
// 컨텍스트 인수기(Compactor), Compress 도구, 상주 프롬프트 세 단락을 붙인다. Enable을 호출하지 않으면 꺼진 상태다
// (내장 compaction은 그대로 동작). 스위치는 agent마다 주입된 noaEnabledFn이 해석하고 run마다 한 번
// 읽으므로, 전환은 이후에 시작되는 run에만 영향을 주며 agent를 다시 만들 필요가 없다.

// enableNoa는 리졸버가 켜짐을 보고하면 noa를 opts에 연결한다. archiveRoot는 압축 원문을 영속화하는 기준 디렉터리이고
// (전역 workDir을 쓰며, 모든 agent가 <workDir>/noa 아래에 모여 작업/인텐트 디렉터리로 흩어지지 않는다), sessionID는
// 그 아래 보관 하위 디렉터리의 이름이다(전역에서 고유하므로 같은 기준 디렉터리 안에서 충돌하지 않는다).
//
// noa는 실험 기능이다: 연결에 실패해도 실제 작업을 중단시켜서는 안 된다. 오류가 나면 onWarn으로 보고하고 내장 압축으로 되돌아간다.
// 활성화에 성공하면 opts.Compaction을 비워, agentcore가 '두 컨텍스트 관리자가 동시에 설정됨'으로 경고하지 않게 한다.
func enableNoa(opts *agentcore.Options, enabled func() bool, archiveRoot, sessionID string, onWarn func(string)) {
	if enabled == nil || !enabled() {
		return
	}
	if opts.OnWarn == nil {
		opts.OnWarn = onWarn
	}
	if err := noaadapter.Enable(opts, noaadapter.Options{
		ArchiveBaseDir: filepath.Join(archiveRoot, "noa"),
		SessionID:      sessionID,
		OnWarn:         onWarn,
	}); err != nil {
		if onWarn != nil {
			onWarn("noa 압축 활성화 실패, 내장 압축으로 대체: " + err.Error())
		}
		return
	}
	// Compactor가 Compaction을 덮어쓰지만 둘이 함께 있으면 agentcore가 매번 경고하므로 명시적으로 비운다.
	opts.Compaction = nil
}
