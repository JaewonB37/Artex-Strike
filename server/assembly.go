package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"path/filepath"
	"strconv"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/norma/skill"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/chu0119/pojun/agent"
	"github.com/chu0119/pojun/db"
	"github.com/chu0119/pojun/traffic"
)

// skillSummaryEndRE는 설명의 첫 의미 단위 끝을 찾는다. 한국어·영어 마침표는 공백이나 끝이 뒤따를 때만 인정해
// "v1.2"나 "example.com" 중간에서 자르지 않는다.
var skillSummaryEndRE = regexp.MustCompile(`[。；;\n]|\.(?:\s|$)`)

// wireAgentAugment connects the PG agent_visibility table into the agent runtime:
// an agent's visible skills are loaded from the filesystem and packed into one
// Skill meta-tool; its visible stdio MCP servers are spawned and expanded to
// mcp__server__tool. skillDir is the root directory of all skill subdirectories.
// hostTools, if set, returns runtime host tools (currently the traffic tools when
// capture is on) to add to EVERY agent's base list — the DB tools table then
// filters them per-agent binding. Empty/nil → no host tools this run (capture off).
func wireAgentAugment(pg *db.DB, skillDir string, hostTools func() ([]actool.CoreTool, map[string][]string)) {
	// 스킬 빠른 조회 블록을 system prompt에 주입(v0.4.60): Skill은 메타 도구라 모델은 system prompt가
	// 명시적으로 알려주지 않으면 거의 안 부른다(56k 호출 중 Skill은 8번, 작업 18은 0번).
	// 여기서는 agent의 바인딩 목록으로 「이름+언제 쓰나」 빠른 표를 만든다. 설명이 이미 발동 상황 기준으로
	// 작성돼 첫 문장만 자른다. registry 60s 캐시 — prompt는 run마다 렌더해 파일 21개를 매번 읽을 수 없다.
	// 스킬 빠른 조회 블록을 system prompt에 주입(v0.4.60): Skill은 메타 도구라 모델은 system prompt가
	// 명시적으로 알려주지 않으면 거의 안 부른다(56k 호출 중 Skill은 8번, 작업 18은 0번).
	// agent 바인딩 목록으로 「이름+언제 쓰나」 빠른 표를 만든다. registry 60s 캐시 — prompt는 run마다
	// 렌더해 파일 21개를 매번 읽을 수 없다.
	var (
		idxMu      sync.Mutex
		idxCacheAt time.Time
		idxDesc    map[string]string
	)
	loadDesc := func() map[string]string {
		idxMu.Lock()
		defer idxMu.Unlock()
		if time.Since(idxCacheAt) < time.Minute {
			return idxDesc
		}
		idxDesc = map[string]string{}
		if allReg, err := skill.LoadDir(skillDir); err == nil && allReg != nil {
			for _, sk := range allReg.List() {
				if sk.Dir == "" {
					continue
				}
				// 색인 줄 = 설명의 첫 의미 단위(마침표/세미콜론/줄바꿈까지)이며 문자 강제 절단 안 함:
				// 얼마나 자를지는 작성자의 문장이 정하고, 예산 초과 시에는 줄 단위로 「이름만」으로 강등(아래 maxRunes).
				d := strings.TrimSpace(sk.Description)
				if loc := skillSummaryEndRE.FindStringIndex(d); loc != nil && loc[0] > 0 {
					d = d[:loc[0]]
				}
				idxDesc[filepath.Base(sk.Dir)] = d
			}
		}
		idxCacheAt = time.Now()
		return idxDesc
	}
	agent.SkillIndexBlock = func(agentKey string) string {
		a, err := pg.GetAgentByKey(agentKey)
		if err != nil || a == nil {
			return ""
		}
		names, err := pg.AgentSkillNames(a.ID)
		if err != nil || len(names) == 0 {
			return ""
		}
		desc := loadDesc()
		const maxRunes = 6000 // v0.4.103: 빠른 조회 블록 예산(약 2-3k token), 스킬 증가가 컨텍스트를 밀어내는 것 방지
		var b strings.Builder
		b.WriteString("【기능 요약(이미 연결된 skill; 해당 상황에 맞으면 먼저 Skill 메타 도구로 전문을 불러온 뒤 착수)】\n")
		used := len([]rune(b.String()))
		truncated := false
		for _, n := range names {
			d := desc[n]
			line := "- " + n
			if d != "" {
				line += "：" + d
			}
			line += "\n"
			if used+len([]rune(line)) > maxRunes {
				// 예산을 다 써도 스킬 이름은 남김(이름이 라우팅 정보), 설명은 생략.
				short := "- " + n + "\n"
				if used+len([]rune(short)) > maxRunes {
					truncated = true
					continue
				}
				b.WriteString(short)
				used += len([]rune(short))
				truncated = true
				continue
			}
			b.WriteString(line)
			used += len([]rune(line))
		}
		if truncated {
			b.WriteString("(일부 기능 설명은 예산 때문에 생략; 이름으로 여전히 Skill(name=...) 로드 가능)\n")
		}
		b.WriteString("호출 방식: Skill(name=\"<이름>\"). 기능 안에 검증 기준/가짜 지점 목록/보고서 템플릿이 있으니 먼저 불러오면 누락과 오탐을 피할 수 있습니다.")
		return b.String()
	}
	agent.ToolAugment = func(ctx context.Context, agentKey string) ([]actool.CoreTool, agent.DeferredInfo, func()) {
		a, err := pg.GetAgentByKey(agentKey)
		if err != nil || a == nil {
			return nil, agent.DeferredInfo{}, nil
		}
		var extra []actool.CoreTool

		// --- skills: load visible skills into reg (used for the Skill meta-tool
		// and to know which MCP servers are skill-gated). ---
		var reg *skill.Registry
		if names, _ := pg.AgentSkillNames(a.ID); len(names) > 0 {
			nameSet := make(map[string]bool, len(names))
			for _, n := range names {
				nameSet[n] = true
			}
			if allReg, err := skill.LoadDir(skillDir); err == nil && allReg != nil {
				reg = skill.NewRegistry()
				for _, s := range allReg.List() {
					// match by directory name (Base of Dir), not by skill display Name
					if s.Dir != "" && nameSet[filepath.Base(s.Dir)] {
						reg.Add(s)
					}
				}
				if len(reg.List()) == 0 {
					reg = nil
				}
			}
		}
		// A server named by any visible skill's `mcps:` is skill-gated: its tools
		// are deferred + locked (not in the global block) until that skill loads.
		gated := map[string]bool{}
		if reg != nil {
			for _, s := range reg.List() {
				for _, srv := range s.MCPs {
					gated[srv] = true
				}
			}
		}

		// --- mcp: connect enabled servers that are directly visible to this agent
		// OR skill-gated (named in a visible skill's mcps field). Directly-visible
		// and NOT gated → global (unlocked from session start). Skill-gated →
		// deferred until that skill is invoked (regardless of direct visibility).
		var closers []io.Closer
		serverTools := map[string][]string{} // server name → its tool names
		var allNames, globalNames []string
		globalSet := map[string]bool{}
		{
			mcpIDs, _ := pg.AgentVisible(a.ID, "mcp")
			want := idSet(mcpIDs)
			all, _ := pg.ListMCP()
			for _, m := range all {
				if !m.Enabled {
					continue
				}
				directVisible := want[m.ID]
				skillGated := gated[m.Name]
				if !directVisible && !skillGated {
					continue // neither directly visible nor referenced by a visible skill
				}
				// 연결 실패는 당분간 재시도하지 않음: wireAgentAugment는 agent run마다 거치며,
				// 「이 장비에 node가 없는」 MCP(전형: npx로 띄우는 browser)가 worker 시작마다 오류를 찍어
				// 수십 라운드 뒤 로그가 이것뿐이라 진짜 문제가 묻힌다.
				// 실패 후 10분간은 바로 건너뛰며, 그동안 로그는 (첫 번) 한 줄만.
				if until, bad := mcpFailedUntil(m.Name); bad && time.Now().Before(until) {
					continue
				}
				cl, err := connectMCP(ctx, m)
				if err != nil {
					log.Printf("[mcp] %s 연결 실패: %v(10분 내 재시도 안 함)", m.Name, err)
					markMCPFailed(m.Name, 10*time.Minute)
					continue
				}
				clearMCPFailure(m.Name) // 연결됨: 실패 기록을 지우고 다음 라운드부터 정상 재연결
				closers = append(closers, cl)
				ts, err := cl.Tools(ctx)
				if err != nil {
					log.Printf("[mcp] %s tools/list 실패: %v", m.Name, err)
					continue
				}
				for _, t := range ts {
					extra = append(extra, t)
					allNames = append(allNames, t.Name())
					serverTools[m.Name] = append(serverTools[m.Name], t.Name())
					if directVisible && !skillGated {
						// directly visible and not gated → available from session start
						globalNames = append(globalNames, t.Name())
						globalSet[t.Name()] = true
					}
					// skill-gated tools stay out of globalNames; unlocked via unlockSkill()
				}
			}
		}

		// Shared call-gate: global MCP tools are unlocked from the start; skill-gated
		// ones are unlocked when their skill loads (or replayed from history — C2).
		unlock := actool.NewUnlockSet(globalNames...)
		unlockSkill := func(skillName string) {
			if reg == nil {
				return
			}
			if s, ok := reg.Get(skillName); ok {
				for _, srv := range s.MCPs {
					unlock.Add(serverTools[srv]...)
				}
			}
		}

		// Skill meta-tool: on load, unlock the skill's MCPs and reveal their names
		// (the ones not already in the global block).
		if reg != nil {
			reg.OnInvoke = func(s skill.Skill) string {
				unlockSkill(s.Name)
				var reveal []string
				for _, srv := range s.MCPs {
					for _, n := range serverTools[srv] {
						if !globalSet[n] {
							reveal = append(reveal, n)
						}
					}
				}
				return actool.RenderDeferredToolsBlock(reveal)
			}
			// Attribution for the usage ledger: ToolAugment only gets (ctx, agentKey),
			// so the run's task/session ids ride in on the ctx (agent.RunInfo). Read it
			// once here — this closure is rebuilt per run, so the captured value always
			// belongs to this run.
			extra = append(extra, meterSkillTool(reg.Tool(), pg, reg, a.Key, agent.RunInfoFrom(ctx)))
		}

		// host tools (traffic / orchestration / custom) — added to every agent's base;
		// ToolResolve then keeps them only for agents the tool is bound to. Custom
		// tools flagged deferred contribute their names to the deferred wiring so
		// their schema is withheld (SearchExtraTools/ExecuteExtraTool), same as MCP.
		if hostTools != nil {
			ht, deferredBinds := hostTools()
			extra = append(extra, ht...)
			for name, boundAgents := range deferredBinds {
				if !contains(boundAgents, a.Key) {
					continue // only defer names this agent is actually bound to
				}
				allNames = append(allNames, name)       // schema withheld from the prompt
				globalNames = append(globalNames, name) // advertised in the deferred block
				globalSet[name] = true
				if unlock != nil {
					unlock.Add(name) // global deferred → callable from the start
				}
			}
		}

		cleanup := func() {
			for _, c := range closers {
				_ = c.Close()
			}
		}
		def := agent.DeferredInfo{
			Deferred:    allNames,
			GlobalNames: globalNames,
			Unlock:      unlock,
			UnlockSkill: unlockSkill,
		}
		return extra, def, cleanup
	}
}

func idSet(ids []int64) map[int64]bool {
	m := make(map[int64]bool, len(ids))
	for _, id := range ids {
		m[id] = true
	}
	return m
}

// seedPrompts writes each built-in agent's code-default prompt body into
// agent_prompts on startup — first-insert only (SeedPromptIfEmpty is a no-op once
// any version exists), so the DB becomes the authoritative editable source while
// user edits survive restarts. Runs after seedBuiltins has created the agent rows.
func seedPrompts(pg *db.DB) {
	for key, tmpl := range agent.BuiltinPromptSeeds() {
		a, err := pg.GetAgentByKey(key)
		if err != nil || a == nil {
			log.Printf("[prompts] seed %s 건너뜀: agent가 없음 (%v)", key, err)
			continue
		}
		upgraded, err := pg.SeedPromptVersioned(a.ID, tmpl)
		if err != nil {
			log.Printf("[prompts] seed %s 실패: %v", key, err)
			continue
		}
		if upgraded {
			// 내장 프롬프트 개선이 이제 버전과 함께 배포됨. 사용자가 손본 것(updated_by != system)은 영향 없음.
			log.Printf("[prompts] %s 내장 프롬프트를 현재 버전으로 동기화했습니다", key)
		}
	}
}

// wireTools seeds the built-in tool catalog (idempotent, first-insert only so page
// edits survive restart) and wires the DB tools table into the agent runtime: at
// tool-assembly time each built-in tool is filtered by its agent binding / enabled
// flag and, if kept, wrapped so the model sees the DB-overridden description/schema
// and缺省入参 get injected. MCP/skill/host tools have no row and pass through.
func wireTools(pg *db.DB, domainReg map[string]actool.CoreTool) {
	agent.FindingTrafficBindingEnabled = func() bool { return pg.GetBool(settingAgentTrafficBinding, false) }
	// 증거 첨부 목록(v0.4.9): agent의 list_artifacts 도구가 이 작업의 등록된 첨부를 읽음.
	agent.ListTaskArtifacts = func(taskID string) ([]db.TaskArtifact, error) { return pg.ListTaskArtifacts(taskID) }
	// 경험 계층(v0.4.94): playbook 포착/매칭과 변형 디스패치의 db 통로.
	if err := pg.EnsurePlaybookSchema(); err != nil {
		log.Printf("[playbook] schema 초기화 실패: %v", err)
	}
	agent.CapturePlaybookFn = func(taskID int64, findingID int64, marker string) (int64, error) {
		return pg.CapturePlaybook(taskID, findingID, marker)
	}
	// merge_findings의 DB 저장 콜백(7차 A9): planner가 같은 작업의 중복 취약점 기록을 병합.
	agent.MergeFindingsFn = func(ctx context.Context, taskID, targetID int64, sourceIDs []int64, reason string) (*db.DBFinding, error) {
		return pg.MergeFindings(ctx, taskID, targetID, sourceIDs, reason)
	}
	agent.FindingAssetInfoFn = func(findingID int64) (string, int64, []string, string, int64, bool) {
		var assetIDsJSON []byte
		if err := pg.QueryRow(`SELECT asset_ids FROM findings WHERE id=$1`, findingID).Scan(&assetIDsJSON); err != nil {
			return "", 0, nil, "", 0, false
		}
		var ids []int64
		if json.Unmarshal(assetIDsJSON, &ids) != nil || len(ids) == 0 {
			return "", 0, nil, "", 0, false
		}
		var rootDomain, url string
		var techs []string
		var simhash int64
		var assetID int64
		if err := pg.QueryRow(`SELECT COALESCE(root_domain,''), COALESCE(simhash,0), COALESCE(technologies,'{}'::text[]), COALESCE(url,''), id FROM assets WHERE id=$1`, ids[0]).
			Scan(&rootDomain, &simhash, &techs, &url, &assetID); err != nil || assetID == 0 {
			return "", 0, nil, "", 0, false
		}
		return rootDomain, simhash, techs, url, assetID, true
	}
	agent.SimilarEndpointsFn = func(taskID int64, rootDomain string, simhash int64, excludeID int64, limit int) ([]db.Asset, error) {
		return pg.SimilarHTTPEndpoints(taskID, rootDomain, simhash, excludeID, limit)
	}
	agent.SimilarTechEndpointsFn = func(taskID int64, techs []string, excludeID int64, limit int) ([]db.Asset, error) {
		return pg.SimilarTechEndpoints(taskID, techs, excludeID, limit)
	}
	agent.MatchPlaybooksFn = func(taskID int64, vulnClass string, techs []string, rootDomain string, limit int) []db.Playbook {
		return pg.MatchPlaybooks(taskID, vulnClass, techs, rootDomain, limit)
	}
	agent.TaskRootAndTechsFn = func(taskID int64) (string, []string) {
		var rootDomain string
		if err := pg.QueryRow(`SELECT COALESCE(root_domain,'') FROM assets WHERE task_ids @> ARRAY[$1::bigint] AND root_domain <> '' LIMIT 1`, taskID).Scan(&rootDomain); err != nil {
			return "", nil
		}
		var techs []string
		if err := pg.QueryRow(`SELECT COALESCE(array_agg(DISTINCT t), '{}') FROM unnest((SELECT array_agg(technologies) FROM assets WHERE task_ids @> ARRAY[$1::bigint] AND technologies <> '{}')) AS t`, taskID).Scan(&techs); err != nil {
			techs = nil
		}
		return rootDomain, techs
	}
	agent.VariantIntentsEnabledFn = func() bool { return variantIntentsFromPG(pg) }
	agent.PlaybookInjectEnabledFn = func() bool { return playbookInjectFromPG(pg) }
	agent.TaskArtifactQuota = func(taskID string) (count int, bytes int64, maxCount int, maxBytes int64) {
		count, bytes, _ = pg.CountTaskArtifacts(taskID)
		maxCount, maxBytes = pg.ArtifactQuota()
		return
	}
	// reporter의 chat 세션에는 작업 컨텍스트가 없음(v0.4.20): 도구가 finding_id로 소속 작업을 역조회하도록
	// 허용해 list_artifacts가 항상 빈 값을 반환하지 않게 함.
	agent.FindingTaskID = func(findingID int64) (string, error) {
		f, err := pg.GetFinding(findingID)
		if err != nil {
			return "", err
		}
		if f == nil || f.TaskID == nil {
			return "", fmt.Errorf("finding %d에 속한 작업이 없습니다", findingID)
		}
		return strconv.FormatInt(*f.TaskID, 10), nil
	}
	// reporter는 첨부 목록을 봐야 스크린샷을 인용할 수 있음(worker는 builtinToolsByAgent가 자동 바인딩).
	if err := pg.AddAgentToToolBinding("reporter", []string{"list_artifacts"}); err != nil {
		log.Printf("[tools] reporter의 list_artifacts 바인딩 실패: %v", err)
	}
	// Seed the built-in domain tools (first-insert only; DO NOTHING preserves edits).
	// No startup prune: rows we didn't seed are left alone so future user-defined
	// custom tools (system=false, added via the UI) survive restarts.
	for _, s := range agent.BuiltinToolSeeds() {
		schema, _ := json.Marshal(s.Schema)
		agents, _ := json.Marshal(s.Agents)
		if err := pg.SeedTool(s.Key, s.Desc, schema, agents); err != nil {
			log.Printf("[tools] seed %s 실패: %v", s.Key, err)
		}
		// 내장 도구에 추가된 인자는 옛 DB에 보충해야 함 — SeedTool은 삽입만 하고 수정하지 않아, 아니면 모델이
		// 옛 schema로 호출해 새 인자가 없는 것과 같다(retire_intent.superseded_by, report_finding의 중복 제거
		// 인자, add_intent.requires_intents가 모두 이렇게 누락됐었다). MergeToolSchemaProperty는 속성이 없을 때만
		// 삽입하고 사용자 정의를 덮지 않아, 모든 내장 도구의 전체 속성에 멱등 보충을 한다.
		if props, ok := s.Schema["properties"].(map[string]any); ok {
			for name, prop := range props {
				if err := pg.MergeToolSchemaProperty(s.Key, name,
					map[string]any{name: prop}, s.Desc); err != nil {
					log.Printf("[tools] %s.%s 보충 시드 실패: %v", s.Key, name, err)
				}
			}
		}
	}
	// evidence_check(v0.4.71) 옛 DB 보충 바인딩: SeedTool **뒤**여야 함 — 새 DB 첫 기동 때 행이 아직 없어
	// 먼저 UPDATE를 돌리면 0행 매칭이라 mainagent/pentest/reporter/retester가 이 도구를 못 받는다.
	for _, agentKey := range []string{"pentest", "retester", "reporter", "mainagent"} {
		if err := pg.AddAgentToToolBinding(agentKey, []string{"evidence_check"}); err != nil {
			log.Printf("[tools] %s의 evidence_check 바인딩 실패: %v", agentKey, err)
		}
	}
	// Seed the traffic host tools so they're bindable per-agent like built-ins.
	// Default binding = worker (preserves prior behavior). Their runtime availability
	// is still gated by the global capture switch (hostTools() returns them only when
	// capture is on), so an off-capture binding simply never surfaces the tool.
	trafficAgents, _ := json.Marshal([]string{"worker"})
	for _, t := range traffic.SeedToolMetas() {
		schema, _ := json.Marshal(t.InputSchema())
		if err := pg.SeedTool(t.Name(), t.Description(), schema, trafficAgents); err != nil {
			log.Printf("[tools] seed %s 실패: %v", t.Name(), err)
		}
	}
	// bashInteractiveShellNote is appended to Bash's description ONLY for agents whose
	// interactive_shell is on, so Bash points at shell_open for interactive programs
	// without ever referencing a tool that isn't injected (§14.1/§14.2).
	const bashInteractiveShellNote = "\n\n【대화형 입력】이 필요한 프로그램(msfconsole / ssh 대화형 로그인 / mysql, psql, python 등 REPL / 비밀번호나 yes/no 프롬프트 / nc 리버스 shell)은 Bash를 쓰지 마세요(stdin이 없어 멈춤). 대신 shell_open으로 대화형 세션을 여세요(끝나면 shell_close). 일회성 비대화형 명령은 여전히 Bash를 쓰세요."
	agent.ToolResolve = func(ctx context.Context, agentKey string, tools []actool.CoreTool) []actool.CoreTool {
		rows, err := pg.ListTools()
		if err != nil {
			log.Printf("[tools] 도구 테이블 읽기 실패, 코드 기본값으로 허용: %v", err)
			return tools
		}
		byKey := make(map[string]*db.Tool, len(rows))
		for _, t := range rows {
			byKey[t.Key] = t
		}
		runInfo := agent.RunInfoFrom(ctx)
		resolve := func(t actool.CoreTool, row *db.Tool) actool.CoreTool {
			var schema map[string]any
			if len(row.Schema) > 0 {
				_ = json.Unmarshal(row.Schema, &schema)
			}
			return meterTool(agent.DecorateTool(t, row.Description, schema), pg, row.Key, agentKey, runInfo)
		}
		out := tools[:0:0]
		for _, t := range tools {
			row, known := byKey[t.Name()]
			if !known { // MCP/skill/host tool: no row → untouched
				out = append(out, t)
				continue
			}
			if !row.Enabled || !contains(row.Agents, agentKey) {
				continue // disabled globally or not bound to this agent → drop
			}
			out = append(out, resolve(t, row))
		}
		// inject: domain tools bound to this agent in the DB but absent from the
		// incoming list. Covers agents (Auto, custom) whose base only has DefaultTools
		// and therefore never includes ToolSet-backed domain tools. Per-task instances
		// in the base always win: inList is built from the original incoming list so a
		// worker's own upsert_asset is never shadowed by the server-level registry copy.
		if len(domainReg) > 0 {
			inList := make(map[string]bool, len(tools))
			for _, t := range tools {
				inList[t.Name()] = true
			}
			for _, row := range rows {
				if row.Kind == "shell" || !row.Enabled || !contains(row.Agents, agentKey) || inList[row.Key] {
					continue
				}
				inst, ok := domainReg[row.Key]
				if !ok {
					continue // not a domain tool; custom/host tools are injected via hostTools()
				}
				out = append(out, resolve(inst, row))
			}
		}
		// 이 agent의 실행 설정: 로컬 실행 스위치 + 대화형 shell. 둘 다 여기서 한 번 가져옴.
		ag, _ := pg.GetAgentByKey(agentKey)
		// localExec 기본 true: agent 행을 못 읽으면 「금지 안 함」으로 처리하며, 조회 한 번 실패로
		// worker/planner의 Bash를 떼서는 안 된다(작업 전체가 못 돈다).
		localExec := ag == nil || ag.LocalExec
		// 로컬 실행을 끔 = 실행류 도구를 뗌. Bash/Write/Edit 등은 SDK DefaultTools라 **tools 테이블 행이 없어**,
		// ToolResolve의 「바인딩 안 됨은 버림」이 적용되지 않는다(rows에 없음 → 그대로 허용). 그래서 여기서
		// 명시적으로 뗀다. 남는 것은 읽기 검사류(Read/LS/Glob/Grep) + 플랫폼 도구라, auto 같은 편성 agent가
		// 일을 하려면 「작업 디스패치」 길뿐 — 이것이 설계 의도다: 실측에서 Auto에 Bash를 남기면 대화 안에서
		// 바로 Python 스캐너를 짜 대역을 훑고 작업은 하나도 안 만들었다(사용자 피드백 「작업을 안 나누고 계속
		// 직접 실행」이 이것).
		if !localExec {
			out = agent.DropLocalExecTools(out)
		}
		// shell hints: user-defined kind="shell" tools are not callable — they are
		// environment declarations that tell the model which command-line tools are
		// installed. Collect the ones bound to this agent and append to Bash's description.
		var shellHints []string
		for _, row := range rows {
			if row.Kind == "shell" && row.Enabled && contains(row.Agents, agentKey) {
				shellHints = append(shellHints, "- "+row.Key+": "+row.Description)
			}
		}
		// 세 보충 조각은 모두 Bash의 description에 붙는다: 본 장비 네트워크 능력(euid/capability로 실시간 판정),
		// 설치된 명령행 도구, 대화형 shell 안내. Bash를 뗀 agent는 당연히 아무것도 안 보임 —
		// 아니면 설명에 「명령을 실행할 수 있다」는 암시가 남아 도구 집합과 모순된다.
		interactive := !actool.InteractiveShellDisabled() && ag != nil && ag.InteractiveShell
		var bashNote string
		if localExec {
			bashNote = agent.EnvCapabilityNote()
			// 자원 적응을 안 켜면 빈 문자열이며 Bash 설명은 업그레이드 전과 동일.
			bashNote += agent.ResourceCapabilityNote()
			if len(shellHints) > 0 {
				bashNote += "\n\n다음 도구는 이 bash 환경에 설치되어 있어 Bash로 바로 호출할 수 있습니다:\n" + strings.Join(shellHints, "\n")
			}
			if interactive {
				bashNote += bashInteractiveShellNote
			}
		}
		if bashNote != "" {
			for i, t := range out {
				if t.Name() == "Bash" {
					out[i] = agent.DecorateTool(t, t.Description()+bashNote, t.InputSchema())
					break
				}
			}
		}
		// interactive shell: gated purely by the agent's interactive_shell flag (like
		// web_search), NOT by tools-table binding. When on, inject the 5 shell_* tools
		// and COUPLE the Bash description addendum so it points at shell_open — and never
		// dangles when off. See docs/交互式shell设计.md §14.2.
		// 로컬 실행을 끄면 함께 끈다: PTY 세션은 관리되지 않는 명령 실행 통로를 주는 것과 같다.
		if localExec && interactive {
			out = append(out, actool.ShellSessionTools()...)
		}
		return out
	}
}

func contains(ss []string, v string) bool {
	for _, s := range ss {
		if s == v {
			return true
		}
	}
	return false
}

// buildDomainReg builds a name→CoreTool registry from a server-level ToolSet
// (real AssetStore, nil ExplorationStore, taskID=0). Used by ToolResolve to inject
// domain tools into agents (Auto, custom) that don't own a per-task ToolSet.
// nil as → returns nil (no injection, graceful degradation).
//
// The nil ExplorationStore is deliberate — these instances are task-less by
// construction — so every tool here must tolerate it. Asset/company tools do
// (they only need the AssetStore); the exploration-graph tools refuse with a
// clear message via ToolSet.needExploration. Binding one of them to a task-less
// agent in the tools table is therefore a useless tool, not a crash.
func buildDomainReg(s *Server, as *db.AssetStore) map[string]actool.CoreTool {
	if as == nil {
		return nil
	}
	serverTS := agent.NewToolSet(nil, "")
	serverTS.SetAssetStore(as, as.Companies())
	if s != nil && s.m != nil {
		serverTS.SetRedTeamDB(s.m.PG())
	}
	// 호스트 환경 수리 3종(issue #104): 설치 경로의 콜백은 server만 줄 수 있다
	// (hostd socket + 설치 출처 설정). seed 껍데기/작업 수준 ToolSet에 콜백이 없으면
	// 도구 스스로 「미활성」의 조치 가능한 오류를 준다.
	serverTS.SetHostEnv(s.hostEnvCallbacks())
	reg := make(map[string]actool.CoreTool)
	for _, t := range serverTS.AllDomainTools() {
		reg[t.Name()] = t
	}
	return reg
}

func jsonStrSlice(raw json.RawMessage) []string {
	var out []string
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return out
}

func jsonStrMap(raw json.RawMessage) map[string]string {
	out := map[string]string{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return out
}
