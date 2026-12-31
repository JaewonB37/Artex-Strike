package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/JaewonB37/Artex-Strike/db"
	"github.com/JaewonB37/Artex-Strike/evidence"
)

// 약한 키 병합 후보는 모델에게 돌려줘야 함(대조 실험 실측: 같은 작업에서 LFI×2/CSRF×2/RCE×2 중복 보고
// — 제목 표현을 바꾸면 강한 지문을 우회하는데 약한 키 후보는 페이지의 사람 검토에만 줘서 모델이 자신이
// 중복 보고한 것을 몰랐음). 여기서 검증: 같은 엔드포인트+같은 인자, 다른 name(강한 지문 우회)의 두 번째 보고는
// 회신에 「중복 가능 알림」+ 후보 id가 있어야 함.
func TestReportFindingWeakKeyMergeCandidatesInReceipt(t *testing.T) {
	d := testDB(t)
	defer d.Close()
	task, err := d.CreateTask("weak key merge", "fixture", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(task.ID)
	ts := NewToolSet(nil, "")
	ts.ts, ts.taskID = d.Exploration(task.ExplorationID), task.ID
	ts.SetFindingRecorder(evidence.New(d, nil, t.TempDir()))
	ts.notifyFinding = func(int64, string) {}

	call := func(body string) db.RecordedFinding {
		t.Helper()
		res, err := ts.addFinding().Call(t.Context(), json.RawMessage(body), nil)
		if err != nil {
			t.Fatalf("report_finding: %v", err)
		}
		flat := res.Flatten()
		parts := strings.SplitN(flat, "\n", 2)
		if len(parts) != 2 {
			t.Fatalf("unexpected receipt: %s", flat)
		}
		var out db.RecordedFinding
		if err := json.Unmarshal([]byte(parts[1]), &out); err != nil {
			t.Fatalf("receipt json: %v", err)
		}
		return out
	}

	first := call(`{"vulnclass":"任意文件读取","name":"任意文件读取","severity":"high","summary":"fi 模块 page 参数本地文件包含","evidence":"$ curl -s 'http://192.0.2.1/vulnerabilities/fi/?page=../../../../../etc/passwd' → HTTP 200 OK；GET /vulnerabilities/fi/?page=../../../../../etc/passwd HTTP/1.1 → 响应 200，正文回显 root:x:0:0:root:/root:/bin/bash daemon:x:1:1:daemon:/usr/sbin:/usr/sbin/nologin，路径穿越读取成功，命令输出完整可复现","endpoint":"http://192.0.2.1/vulnerabilities/fi/","parameter":"page"}`)
	if first.FindingID <= 0 {
		t.Fatalf("first report failed: %+v", first)
	}
	if len(first.MergeCandidates) != 0 {
		t.Fatalf("first report should have no candidates: %+v", first.MergeCandidates)
	}

	second := call(`{"vulnclass":"本地文件包含","name":"LFI 本地文件包含","severity":"high","summary":"文件包含模块 fi 的 page 参数可穿越读任意文件","evidence":"$ curl -s 'http://192.0.2.1/vulnerabilities/fi/?page=....//....//....//etc/passwd' → HTTP 200 OK；GET /vulnerabilities/fi/?page=....//....//....//etc/passwd → 响应 200，正文含 daemon:x:1:1:daemon:/usr/sbin 与 root:x:0:0 两行 passwd 原文，换 payload 同样穿越成功，回显完整","endpoint":"http://192.0.2.1/vulnerabilities/fi/","parameter":"page"}`)
	if second.FindingID <= 0 || second.Duplicate {
		t.Fatalf("second report should be a new row (different name): %+v", second)
	}
	if len(second.MergeCandidates) == 0 {
		t.Fatalf("weak-key candidates missing on second report: %+v", second)
	}
}
