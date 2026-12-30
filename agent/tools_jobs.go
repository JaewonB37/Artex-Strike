package agent

// 작업 수준 백그라운드 잡(v0.7.0): job_start / job_status / job_output / job_stop.
//
// ## 왜 필요한가
//
// 현장 진단에서 「중간까지 돌다가 사라진」 심층 공략이 많았고, 근본 원인 중 하나가 인텐트당 실경과 시간이었다. 긴 스캔, 무차별 대입,
// 다단계 익스플로잇 체인을 인텐트 하나 안에서 끝내야 하고 시간 초과면 곧바로 실패로 판정되며, 다음 인텐트는 0부터 다시 한다.
// 플랫폼에는 이미 Bash의 백그라운드 능력이 있지만 단일 run의 세션에 묶여 있어 run이 끝나면 프로세스를 돌볼 주체가 없고,
// 인텐트를 넘나드는 「잡 대장」도 없다.
//
// 이 도구 모음은 잡을 tasks/<id>/shared/jobs/에 저장한다:
//   - <name>.sh    잡 스크립트(끝에서 종료 코드를 기록)
//   - <name>.log   stdout+stderr
//   - <name>.json  메타데이터(pid/명령/시작 시각/시작한 인텐트)
//
// 따라서 worker A가 긴 무차별 대입을 시작 → run이 끝나도 프로세스는 영향받지 않음 → 이후 어느 인텐트든 job_status/
// job_output으로 결과를 가져온다. planner도 새 인텐트를 반복 배정하는 대신 잡을 폴링할 수 있다.
//
// ## 통제
//
// job_start는 Bash와 동등하며(임의 명령 실행) 이미 localExecToolNames에 등록되어 있다. 로그와 스크립트는
// 모두 작업 디렉터리 안에 있어 같은 감사 추적을 받는다.

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/chu0119/pojun/opsec"
	"github.com/chu0119/pojun/resource"
)

// jobLifecycleMu는 「잡 시작+등록」과 「일시 중지/삭제 정리」를 직렬화한다.
//
// job_start는 시작부터 메타데이터를 디스크에 기록할 때까지 읽기 잠금을 보유해야 하고, KillJobsForTaskDir는 쓰기 잠금을 보유한다.
// 이 잠금이 없으면 정리는 「프로세스는 시작됐지만 JSON이 아직 기록되지 않은」 잡을 스캔하지 못해, 일시 중지 후에도
// 백그라운드에서 대상을 계속 공격한다(issue #18). 잠금은 프로세스 내 전역이다. job 시작·중지 빈도가 매우 낮아
// 작업 디렉터리마다 잠금 테이블을 유지할 필요가 없다.
var jobLifecycleMu sync.RWMutex

// jobStartAfterStartHook은 테스트 전용이다. 프로세스는 시작됨(PID 있음), 메타데이터는 아직 기록 전. 운영에서는 항상 nil이다.
var jobStartAfterStartHook func(pid int)

type jobMeta struct {
	Name     string `json:"name"`
	Command  string `json:"command"`
	PID      int    `json:"pid"`
	Started  string `json:"started"`
	Script   string `json:"script"`
	Log      string `json:"log"`
	RCFile   string `json:"rc_file"`
	Intent   int64  `json:"intent_id,omitempty"`
	OwnerEnd string `json:"owner_end,omitempty"`
}

func (t *ToolSet) jobsDir() string {
	dir := t.sharedDir()
	if dir == "" {
		return ""
	}
	j := filepath.Join(dir, "jobs")
	if err := os.MkdirAll(j, 0o755); err != nil {
		return ""
	}
	return j
}

func sanitizeJobName(name string) string {
	clean := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			return r
		}
		return -1
	}, strings.TrimSpace(name))
	if clean == "" || len(clean) > 64 {
		return ""
	}
	return clean
}

func readJobMeta(dir, name string) (jobMeta, bool) {
	var m jobMeta
	b, err := os.ReadFile(filepath.Join(dir, name+".json"))
	if err != nil {
		return m, false
	}
	if json.Unmarshal(b, &m) != nil {
		return m, false
	}
	return m, true
}

// jobState는 (상태, 종료 코드)를 반환한다. 상태: running|finished|failed|unknown.
// jobState는 (상태, 종료 코드)를 반환한다. 상태: running|finished|failed|unknown.
func jobState(m jobMeta) (string, int) {
	if b, err := os.ReadFile(m.RCFile); err == nil {
		code := -1
		// echo > rc는 「먼저 생성/비우고 그다음 쓰기」라서 폴링이 마침 빈 파일을 읽을 수 있다. 숫자를 파싱할 수 없을 때
		// failed로 취급해서는 안 되며(방금 끝난 잡을 실패로 오보함) 프로세스 생존 판정으로 돌아간다.
		if n, _ := fmt.Sscanf(strings.TrimSpace(string(b)), "%d", &code); n == 1 {
			if code == 0 {
				return "finished", 0
			}
			return "failed", code
		}
	}
	if m.PID > 0 {
		// 방금 시작한 래퍼 프로세스는 아직 exec를 마치지 않아 /proc cmdline이 부모 프로세스의 것일 수 있다.
		// 시작 후 5s 구간에는 귀속 검증을 하지 않아 새 잡을 PID 재사용으로 오판하지 않게 한다.
		startedAt, startErr := time.Parse(time.RFC3339, m.Started)
		inStartup := startErr == nil && time.Since(startedAt) < 5*time.Second
		if !inStartup && !jobOwnsProcess(m) {
			// PID가 이미 시스템에서 재사용됨: 메타데이터는 지난 실행의 잔재이므로 running으로 볼 수 없고,
			// 작업 일시 중지/삭제 때 이 PID로 프로세스 그룹을 죽여서는 더더욱 안 된다.
			return "failed", -1
		}
		if alive, known := jobProcessAlive(m.PID); known && !alive {
			// Windows에서는 「프로세스 종료」와 「rc 파일이 보임」 사이에 짧은 틈이 있다. 방금 끝난
			// 잡을 바로 failed로 보고해서는 안 된다. 시작 후 5s 안에는 running으로 처리하고 그 뒤에야 크래시로 인정한다.
			if started, err := time.Parse(time.RFC3339, m.Started); err == nil && time.Since(started) < 5*time.Second {
				return "running", -1
			}
			return "failed", -1 // 프로세스는 종료됐지만 rc를 남기지 않음(크래시/외부에서 kill)
		}
		return "running", -1
	}
	return "unknown", -1
}

func (t *ToolSet) jobStart() actool.CoreTool {
	return writeTool(
		"job_start",
		"작업 단위 백그라운드에서 긴 작업(긴 스캔/무차별 대입/리스닝/다단계 익스플로잇)을 시작합니다. run이 끝나도 프로세스는 계속 실행되며,"+
			"이후 어떤 의도나 planner도 job_status/job_output으로 결과를 가져올 수 있습니다.\n"+
			"작업은 tasks/<id>/shared/jobs/에 저장됩니다: 스크립트, 로그, 종료 코드. 단일 의도 예산을 넘는 동작에 적합합니다."+
			"일회성 짧은 명령은 여전히 Bash를 쓰세요.\n"+
			"자원 자동 조절이 켜져 있으면 전역/작업별 백그라운드 작업 상한의 제약을 받으며, 초과하면 대기열에 들어갑니다. 긴 작업을 여러 병렬 작업으로 쪼개지 마세요.\n"+
			"주의: 시작 직후 job_output을 반복 호출하며 헛돌지 마세요 — 다른 일을 먼저 하고, 시간이 지난 뒤나 의도를 바꿔서 확인하세요.",
		obj(map[string]any{
			"name":    str("작업 이름(영숫자-_, 같은 이름이면 이전 작업을 덮어씀)"),
			"command": str("실행할 bash 명령(작업 디렉터리는 작업 shared 디렉터리)"),
			"env":     str("추가 환경 변수, 'K=V&K2=V2'(선택)"),
		}, "name", "command"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				Name    string `json:"name"`
				Command string `json:"command"`
				Env     string `json:"env"`
			}
			_ = json.Unmarshal(in, &a)
			name := sanitizeJobName(a.Name)
			if name == "" || name != strings.TrimSpace(a.Name) {
				return actool.Errorf("name이 잘못되었습니다: 문자/숫자/-/_만 허용(경로 구분자나 점 불가)"), nil
			}
			if strings.TrimSpace(a.Command) == "" {
				return actool.Errorf("command는 비어 있을 수 없습니다"), nil
			}
			dir := t.jobsDir()
			if dir == "" {
				return actool.Errorf("작업 공유 디렉터리를 쓸 수 없습니다(runDir 미주입)"), nil
			}
			// 자원 계획 게이트(기본 꺼짐): 전역/작업별 백그라운드 잡 상한을 넘으면 줄을 서서 기다린다.
			// 슬롯은 잡 프로세스가 종료된 뒤 반환된다. 계획이 꺼져 있으면 즉시 빈 release를 반환하며 동작은
			// 업그레이드 전과 완전히 같다.
			releaseJob, gateErr := resource.AcquireJob(ctx, t.taskID)
			if gateErr != nil {
				return actool.Errorf(fmt.Sprintf("자원 자동 조절: 현재 백그라운드 작업이 상한에 도달해 대기 시간이 초과되었습니다(작업 동시성을 낮추거나 잠시 후 다시 시도): %v", gateErr)), nil
			}
			started := false
			defer func() {
				if !started {
					releaseJob()
				}
			}()
			// 일시 중지/삭제 정리(KillJobsForTaskDir)는 쓰기 잠금을 보유한다. 여기서는 「시작 + 메타데이터 기록」
			// 전체를 쓰기 잠금 안에 넣는다. ① 정리는 시작 전에 끝나거나(이어지는 ctx 검사가 거부) 등록이
			// 끝난 뒤에 스캔해 종료하므로 도중에 시작된 잡을 놓치지 않는다. ② 같은 이름의 동시 시작이 직렬화된다.
			// 읽기 잠금이라면 같은 이름의 job_start 둘이 모두 「기존 잡 없음」을 읽고 각자 시작할 수 있고,
			// 나중에 쓴 쪽이 meta를 덮어써 먼저 시작한 프로세스는 정리가 찾지 못하는 고아가 된다(감사 F3).
			// job 시작 빈도는 매우 낮아 직렬화 비용은 체감되지 않는다.
			jobLifecycleMu.Lock()
			defer jobLifecycleMu.Unlock()
			if err := ctx.Err(); err != nil {
				return actool.Errorf("작업이 일시 중지되었거나 실행이 취소되어 백그라운드 작업 시작을 거부합니다"), nil
			}
			script := filepath.Join(dir, name+".sh")
			logPath := filepath.Join(dir, name+".log")
			rcPath := filepath.Join(dir, name+".rc")
			metaPath := filepath.Join(dir, name+".json")
			_ = os.Remove(rcPath)
			// Git Bash(개발 머신)는 백슬래시 경로와 잘 맞지 않으므로 스크립트 안에서는 모두 슬래시를 쓴다.
			scriptEnv := filepath.ToSlash(script)
			rcEnv := filepath.ToSlash(rcPath)
			workEnv := filepath.ToSlash(filepath.Dir(dir))
			body := "#!/usr/bin/env bash\nset -uo pipefail\ncd " + shellQuote(workEnv) + "\n" +
				a.Command + "\nrc=$?\necho $rc > " + shellQuote(rcEnv) + "\nexit $rc\n"
			if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
				return actool.Errorf("작업 스크립트 쓰기 실패: " + err.Error()), nil
			}
			logEnv := filepath.ToSlash(logPath)
			// 헤더는 따로 쓰고, 자식 프로세스는 shell 리다이렉션으로 로그를 쓴다(부모 프로세스의 핸들 보유에 의존하지 않음.
			// Windows에서는 부모 프로세스가 핸들을 닫으면 자식 프로세스의 이후 쓰기가 조용히 실패함).
			if lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
				fmt.Fprintf(lf, "\n=== job %s start %s ===\n", name, time.Now().Format(time.RFC3339))
				_ = lf.Close()
			}
			// 같은 이름의 잡 재실행: 아직 돌고 있는 기존 프로세스 그룹을 먼저 멈춰 스캔 두 개가 동시에 대상을 치지 않게 한다.
			if old, ok := readJobMeta(dir, name); ok {
				if st, _ := jobState(old); st == "running" {
					_ = jobKillGroup(old.PID)
					jobWaitGone(old.PID, 2*time.Second)
				}
			}
			// 자원 계획이 켜져 있으면 잡 안쪽에 timeout(실경과 시간)과 nice(우선순위 낮춤)를 씌운다.
			// timeout은 반드시 안쪽에 있어야 시간 초과 후에도 이 계층이 rc를 기록할 수 있다. 꺼져 있으면 둘 다
			// 아무 작업도 하지 않아 명령줄이 업그레이드 전과 바이트 단위로 같다.
			inner := resource.PlanTimeoutPrefix() + `bash "$0" >> "$2" 2>&1`
			prog, pargs := resource.WrapJobCommand(resolveBash(), []string{"-c",
				inner + `; rc=$?; echo $rc > "$1"; exit $rc`,
				scriptEnv, rcEnv, logEnv})
			cmd := exec.Command(prog, pargs...)
			cmd.Dir = filepath.Dir(dir)
			// 독립 프로세스 그룹: job_stop은 그룹 전체를 죽여 안쪽 스크립트/자식 프로세스가 함께 끝난다(더 이상 바깥 래퍼 shell만 죽이지 않음).
			cmd.SysProcAttr = jobSysProcAttr()
			// 백그라운드 잡은 포그라운드 Bash와 반드시 같은 출구를 써야 한다. 작업 출구 프록시를 상속하고, 부모 프로세스에
			// 남아 있을 수 있는 프록시 변수를 덮어쓴다(그러지 않으면 긴 스캔이 실제 IP로 직접 연결되고 MITM에도 트래픽이 없음).
			// 자격 증명 제거(ScrubCredentials)+신원 환경(CURL_HOME/SQLMAP_AGENT)이 폴백이며,
			// 사용자 정의 env는 신원 키를 덮어쓸 수 없다.
			env := mergeProxyEnv(opsec.ScrubCredentials(os.Environ()), t.egressProxy, t.egressCA)
			env = append(env, opsec.IdentityChildEnv()...)
			for _, kv := range strings.Split(a.Env, "&") {
				k, v, ok := strings.Cut(kv, "=")
				if ok && strings.TrimSpace(k) != "" && !opsec.IsIdentityEnvKey(k) {
					env = append(env, strings.TrimSpace(k)+"="+v)
				}
			}
			cmd.Env = env
			if err := ctx.Err(); err != nil {
				return actool.Errorf("작업이 일시 중지되었거나 실행이 취소되어 백그라운드 작업 시작을 거부합니다"), nil
			}
			if err := cmd.Start(); err != nil {
				return actool.Errorf("작업 시작 실패: " + err.Error()), nil
			}
			started = true
			if jobStartAfterStartHook != nil {
				jobStartAfterStartHook(cmd.Process.Pid)
			}
			pid := cmd.Process.Pid
			// 잡은 run을 넘어 살아남는다. 백그라운드 Wait로 거두며 Release를 써서는 안 된다. Release는 자식 프로세스를 회수하지 않아
			// 잡마다 좀비가 하나씩 남고, 장기 실행 시 컨테이너 pids limit을 가득 채운다(이후 모든 exec 실패).
			// 슬롯은 잡이 실제로 종료된 뒤 반환된다(자원 계획이 꺼져 있으면 releaseJob은 아무 작업도 하지 않음).
			go func() {
				_ = cmd.Wait()
				releaseJob()
			}()
			m := jobMeta{
				Name: name, Command: a.Command, PID: pid,
				Started: time.Now().Format(time.RFC3339),
				Script:  script, Log: logPath, RCFile: rcPath,
				Intent: t.ownerNode,
			}
			b, err := json.MarshalIndent(m, "", "  ")
			if err == nil {
				err = os.WriteFile(metaPath, b, 0o644)
			}
			if err != nil {
				// 메타데이터를 쓸 수 없음 = 이 프로세스는 영원히 잡 대장에 없어 일시 중지/삭제가 찾지 못한다.
				// 즉시 그룹 전체를 죽인다. 추적할 수 없는 백그라운드 프로세스를 남겨서는 안 된다.
				_ = jobKillGroup(pid)
				jobWaitGone(pid, 2*time.Second)
				return actool.Errorf("작업 메타데이터 쓰기 실패(프로세스 종료됨): " + err.Error()), nil
			}
			return jsonResult(map[string]any{
				"name":   name,
				"pid":    pid,
				"log":    logPath,
				"script": script,
				"note":   "작업이 백그라운드에서 실행 중입니다. job_status/job_output으로 확인하세요. 바로 반복 폴링하지 말고 다른 일을 먼저 하세요.",
			})
		},
	)
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// resolveBash는 사용할 bash를 고른다. Windows의 PATH에서는 System32\bash.exe가 먼저 잡히는 일이 흔하므로
// (WSL 실행기라 C:/ 로컬 경로를 볼 수 없음) Git for Windows의 bash를 우선 쓴다.
func resolveBash() string {
	if runtime.GOOS == "windows" {
		for _, p := range []string{
			`C:\Program Files\Git\bin\bash.exe`,
			`C:\Program Files\Git\usr\bin\bash.exe`,
			`C:\Program Files (x86)\Git\bin\bash.exe`,
		} {
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				return p
			}
		}
	}
	if p, err := exec.LookPath("bash"); err == nil {
		return p
	}
	return "bash"
}

func (t *ToolSet) jobStatus() actool.CoreTool {
	return readTool(
		"job_status",
		"백그라운드 작업 상태를 봅니다(running/finished/failed + 종료 코드 + 로그 끝부분). name을 주지 않으면 전체 작업 나열;"+
			"name을 주면 해당 작업의 최근 출력을 봅니다.",
		obj(map[string]any{
			"name":       str("작업 이름(선택; 생략=전체 나열)"),
			"tail_lines": intp("단일 작업일 때 반환할 로그 끝 줄 수, 기본 40, 최대 400"),
		}),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				Name      string `json:"name"`
				TailLines int    `json:"tail_lines"`
			}
			_ = json.Unmarshal(in, &a)
			dir := t.jobsDir()
			if dir == "" {
				return actool.Errorf("작업 공유 디렉터리를 쓸 수 없습니다(runDir 미주입)"), nil
			}
			if strings.TrimSpace(a.Name) != "" {
				name := sanitizeJobName(a.Name)
				if name == "" {
					return actool.Errorf("name이 잘못되었습니다"), nil
				}
				m, ok := readJobMeta(dir, name)
				if !ok {
					return actool.Errorf("작업이 없습니다: " + name), nil
				}
				state, code := jobState(m)
				tail := a.TailLines
				if tail <= 0 {
					tail = 40
				}
				if tail > 400 {
					tail = 400
				}
				out := map[string]any{
					"name": name, "state": state, "exit_code": code,
					"pid": m.PID, "started": m.Started, "log": m.Log,
					"tail": tailLines(m.Log, tail),
				}
				if st, err := os.Stat(m.Log); err == nil {
					out["log_bytes"] = st.Size()
				}
				return jsonResult(out)
			}
			// 전부 나열
			entries, _ := os.ReadDir(dir)
			jobs := []map[string]any{}
			for _, e := range entries {
				if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
					continue
				}
				name := strings.TrimSuffix(e.Name(), ".json")
				m, ok := readJobMeta(dir, name)
				if !ok {
					continue
				}
				state, code := jobState(m)
				item := map[string]any{"name": name, "state": state, "exit_code": code, "started": m.Started}
				if st, err := os.Stat(m.Log); err == nil {
					item["log_bytes"] = st.Size()
					item["log_mtime"] = st.ModTime().Format(time.RFC3339)
				}
				jobs = append(jobs, item)
			}
			return jsonResult(map[string]any{"count": len(jobs), "jobs": jobs,
				"note": "running 작업은 의도를 넘어 살아 있습니다. failed는 job_output으로 원인을 찾으세요."})
		},
	)
}

// jobLogLineMax는 한 줄의 보존 상한이다. 긴 스캔은 매우 긴 줄(진행 표시줄 / base64)을 토해 낼 수 있어
// 줄 전체를 메모리에 읽으면 프로세스가 무너진다. 초과분은 잘라 내고 표시한다.
const jobLogLineMax = 4 << 10

// readLogLine은 한 줄을 읽고 jobLogLineMax를 넘는 뒷부분은 버린다(IO는 끝까지 소비해야 줄 번호가 틀리지 않음).
func readLogLine(r *bufio.Reader) (string, bool, error) {
	var sb strings.Builder
	truncated := false
	for {
		frag, err := r.ReadSlice('\n')
		if sb.Len() < jobLogLineMax {
			room := jobLogLineMax - sb.Len()
			if len(frag) > room {
				sb.Write(frag[:room])
				truncated = true
			} else {
				sb.Write(frag)
			}
		} else if len(frag) > 0 {
			truncated = true
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		line := strings.TrimRight(sb.String(), "\r\n")
		if truncated {
			line += " …(줄이 너무 길어 잘림)"
		}
		if err == io.EOF {
			if line == "" {
				return "", false, io.EOF
			}
			return line, true, nil
		}
		if err != nil {
			return line, line != "", err
		}
		return line, true, nil
	}
}

// readJobLog는 로그의 [offset, offset+limit) 줄 윈도와 총 줄 수를 반환한다.
//
// offset == 0은 「끝부분 limit줄 읽기」를 뜻한다. 링 버퍼로 마지막 limit줄만 보존해
// 메모리가 로그 크기에 따라 늘지 않는다(옛 구현은 os.ReadFile로 전체를 읽어 수 GB 스캔 로그에서 바로 OOM).
func readJobLog(path string, offset, limit int) (window []string, total int, err error) {
	if limit <= 0 {
		limit = 1 // 링 버퍼는 나머지 연산이 필요해 0이면 panic
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 64<<10)
	if offset <= 0 {
		ring := make([]string, limit)
		filled, pos := 0, 0
		for {
			line, ok, rerr := readLogLine(r)
			if ok {
				ring[pos] = line
				pos = (pos + 1) % limit
				if filled < limit {
					filled++
				}
				total++
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				return nil, total, rerr
			}
		}
		out := make([]string, 0, filled)
		for i := 0; i < filled; i++ {
			out = append(out, ring[(pos-filled+i+limit)%limit])
		}
		return out, total, nil
	}
	for {
		line, ok, rerr := readLogLine(r)
		if ok {
			if total >= offset && len(window) < limit {
				window = append(window, line)
			}
			total++
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return window, total, rerr
		}
	}
	return window, total, nil
}

func tailLines(path string, n int) string {
	lines, _, err := readJobLog(path, 0, n)
	if err != nil {
		return ""
	}
	return strings.Join(lines, "\n")
}

func (t *ToolSet) jobOutput() actool.CoreTool {
	return readTool(
		"job_output",
		"백그라운드 작업 로그를 읽습니다(기본 끝 200줄). 로그가 크면 offset/lines로 페이지를 넘기세요. 전체 로그는"+
			"tasks/<id>/shared/jobs/<name>.log에 있으며 Bash grep을 쓸 수 있습니다.",
		obj(map[string]any{
			"name":   str("작업 이름"),
			"lines":  intp("반환 줄 수, 기본 200, 최대 1000"),
			"offset": intp("시작 줄 번호(0부터), 페이지 넘김용; 생략=끝부분 읽기"),
		}, "name"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				Name   string `json:"name"`
				Lines  int    `json:"lines"`
				Offset int    `json:"offset"`
			}
			_ = json.Unmarshal(in, &a)
			name := sanitizeJobName(a.Name)
			if name == "" {
				return actool.Errorf("name이 잘못되었습니다"), nil
			}
			dir := t.jobsDir()
			if dir == "" {
				return actool.Errorf("작업 공유 디렉터리를 쓸 수 없습니다(runDir 미주입)"), nil
			}
			m, ok := readJobMeta(dir, name)
			if !ok {
				return actool.Errorf("작업이 없습니다: " + name), nil
			}
			lines := a.Lines
			if lines <= 0 {
				lines = 200
			}
			if lines > 1000 {
				lines = 1000
			}
			start := a.Offset
			if start < 0 {
				start = 0
			}
			window, total, err := readJobLog(m.Log, start, lines)
			if err != nil {
				return actool.Errorf("로그 읽기 실패: " + err.Error()), nil
			}
			from := start
			if start == 0 && len(window) < total {
				from = total - len(window) // offset=0은 「끝부분 읽기」이므로 시작 줄을 실제 윈도로 역산한다
			}
			if from > total {
				from = total
			}
			end := from + len(window)
			state, code := jobState(m)
			res := map[string]any{
				"name": name, "state": state, "exit_code": code,
				"total_lines": total, "from_line": from, "to_line": end,
				"output": strings.Join(window, "\n"),
			}
			if end < total {
				res["next_offset"] = end
			}
			return jsonResult(res)
		})
}

func (t *ToolSet) jobStop() actool.CoreTool {
	return writeTool(
		"job_stop",
		"백그라운드 작업 하나를 중지하고(SIGKILL) 종료 코드를 다시 읽습니다. 이미 끝난 작업이면 no-op입니다.",
		obj(map[string]any{
			"name": str("작업 이름"),
		}, "name"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal(in, &a)
			name := sanitizeJobName(a.Name)
			if name == "" {
				return actool.Errorf("name이 잘못되었습니다"), nil
			}
			dir := t.jobsDir()
			if dir == "" {
				return actool.Errorf("작업 공유 디렉터리를 쓸 수 없습니다(runDir 미주입)"), nil
			}
			m, ok := readJobMeta(dir, name)
			if !ok {
				return actool.Errorf("작업이 없습니다: " + name), nil
			}
			state, code := jobState(m)
			stopped := false
			if state == "running" && m.PID > 0 {
				if err := jobKillGroup(m.PID); err == nil {
					stopped = true
					// SIGKILL은 비동기다. 프로세스가 실제로 종료된 뒤 반환한다. 그러지 않으면 호출 측(테스트/일시 중지/삭제
					// 정리)이 곧바로 프로세스 상태를 검사할 때 잔재를 보고 「죽이지 못함」으로 오판한다.
					jobWaitGone(m.PID, 2*time.Second)
					// 바깥 래퍼 프로세스도 함께 죽어 rc가 더는 기록되지 않는다. 137(SIGKILL) 표시를 보충한다.
					// 그러지 않으면 PID>0 때문에 jobState가 영원히 running으로 표시한다.
					_ = os.WriteFile(m.RCFile, []byte("137"), 0o644)
					code = 137
				}
			}
			return jsonResult(map[string]any{
				"name": name, "stopped": stopped, "state_before": state, "exit_code": code,
				"note": "중지 대상은 프로세스 그룹 전체입니다(스크립트와 그 자식 프로세스).",
			})
		},
	)
}
