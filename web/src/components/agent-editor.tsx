"use client";

import * as React from "react";

import Link from "next/link";

import {
  EyeIcon,
  GitBranchIcon,
  GitCompareIcon,
  PencilIcon,
  RotateCcwIcon,
  SaveIcon,
  Trash2Icon,
  XIcon,
} from "lucide-react";
import { toast } from "sonner";

import { Markdown } from "@/components/markdown";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Separator } from "@/components/ui/separator";
import { Switch } from "@/components/ui/switch";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Textarea } from "@/components/ui/textarea";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { api } from "@/lib/api";
import { EFFORT_LEVELS, fromStore, toStore } from "@/lib/effort";
import { tfNow } from "@/lib/i18n/now";
import type {
  Agent,
  AgentDetail,
  AgentEffortProfile,
  AgentTrigger,
  MCPServer,
  PromptVar,
  PromptVersion,
  Settings,
  SkillItem,
  Tool,
} from "@/lib/types";
import { cn } from "@/lib/utils";

// Traffic tools are host tools gated by the global 트래픽 캡처 switch: bindable, but
// only usable when capture is on. Keep this list in sync with traffic.SeedToolMetas.
const TRAFFIC_TOOL_KEYS = new Set(["traffic_search", "traffic_get"]);

// AgentEditor is the tabbed editor for one agent, used inside the agents-page
// drawer (and reused full-page for deep links). Tabs: 설정과 프롬프트 / MCP / Skill /
// Tools. Config + prompt save as before; visibility + tool bindings toggle live.
export function AgentEditor({ agentKey, onSaved }: { agentKey: string; onSaved?: () => void }) {
  const [detail, setDetail] = React.useState<AgentDetail | null>(null);
  const [activeTab, setActiveTab] = React.useState("prompt");
  const [versions, setVersions] = React.useState<PromptVersion[]>([]);
  const [variables, setVariables] = React.useState<PromptVar[]>([]);
  const [mcp, setMcp] = React.useState<MCPServer[]>([]);
  const [skills, setSkills] = React.useState<SkillItem[]>([]);
  const [tools, setTools] = React.useState<Tool[]>([]);
  const [loaded, setLoaded] = React.useState(false);
  const [viewVer, setViewVer] = React.useState<PromptVersion | null>(null);
  const [diffVer, setDiffVer] = React.useState<PromptVersion | null>(null);

  const [prompt, setPrompt] = React.useState("");
  const [mcpVisible, setMcpVisible] = React.useState<number[]>([]);
  const [skillVisible, setSkillVisible] = React.useState<string[]>([]);
  const [preview, setPreview] = React.useState("");
  const [maxTurns, setMaxTurns] = React.useState("0");
  const [runSecs, setRunSecs] = React.useState("600");
  // "" = 따름(바인딩 안 됨). 그 외에는 profile id 문자열
  const [llmProfileId, setLlmProfileId] = React.useState("");
  const [llmProfiles, setLlmProfiles] = React.useState<NonNullable<AgentDetail["llm_profiles"]>>([]);
  // (Agent, LLM 설정)의 effort 덮어쓰기. profiles에는 이미 각 설정의 해석 결과와 출처가 들어 있다.
  const [effortRows, setEffortRows] = React.useState<AgentEffortProfile[]>([]);
  const [effortBusy, setEffortBusy] = React.useState<number | null>(null);
  const [showAllEffort, setShowAllEffort] = React.useState(false);
  const [webSearch, setWebSearch] = React.useState(false);
  const [interactiveShell, setInteractiveShell] = React.useState(false);
  const [localExec, setLocalExec] = React.useState(true);
  const [wrapup, setWrapup] = React.useState("");
  const [wrapupDefault, setWrapupDefault] = React.useState("");
  const [wrapupTurns, setWrapupTurns] = React.useState("0");
  const [wrapupTurnsDefault, setWrapupTurnsDefault] = React.useState(5);
  // 작업 단위 시간 초과 마무리 문구(worker/planner 전용)
  const [ttSupported, setTtSupported] = React.useState(false);
  const [ttWrapup, setTtWrapup] = React.useState("");
  const [ttWrapupDefault, setTtWrapupDefault] = React.useState("");
  const [ttTurns, setTtTurns] = React.useState("0");
  const [ttTurnsDefault, setTtTurnsDefault] = React.useState(5);
  const [settings, setSettings] = React.useState<Settings | null>(null);

  React.useEffect(() => {
    api
      .mcpServers()
      .then(setMcp)
      .catch(() => {});
    api
      .skills()
      .then(setSkills)
      .catch(() => {});
    api
      .tools()
      .then(setTools)
      .catch(() => {});
    api
      .settings()
      .then(setSettings)
      .catch(() => {});
  }, []);
  // global gates: traffic tools need 트래픽 캡처, web search needs the master switch.
  const captureOn = !!settings?.traffic_capture;
  const webSearchGlobalOn = !!settings?.web_search_enabled;

  const reload = React.useCallback(() => {
    api
      .getAgent(agentKey)
      .then((d) => {
        setDetail(d);
        setPrompt(d.prompt ?? "");
        setVariables(d.variables ?? []);
        setVersions(d.versions ?? []);
        setMcpVisible(d.visibility?.mcp ?? []);
        setSkillVisible(d.visibility?.skill ?? []);
        setMaxTurns(String(d.agent?.max_turns ?? 0));
        setRunSecs(String(d.agent?.run_seconds ?? 600));
        setLlmProfileId(d.agent?.llm_profile_id != null ? String(d.agent.llm_profile_id) : "");
        setLlmProfiles(d.llm_profiles ?? []);
        setWebSearch(!!d.agent?.web_search);
        setInteractiveShell(!!d.agent?.interactive_shell);
        setLocalExec(d.agent?.local_exec !== false);
        setWrapup(d.wrapup_prompt ?? "");
        setWrapupDefault(d.wrapup_default ?? "");
        setWrapupTurns(String(d.wrapup_max_turns ?? 0));
        setWrapupTurnsDefault(d.wrapup_max_turns_default ?? 5);
        setTtSupported(!!d.task_timeout_wrapup_supported);
        setTtWrapup(d.task_timeout_wrapup_prompt ?? "");
        setTtWrapupDefault(d.task_timeout_wrapup_default ?? "");
        setTtTurns(String(d.task_timeout_wrapup_max_turns ?? 0));
        setTtTurnsDefault(d.task_timeout_wrapup_max_turns_default ?? 5);
      })
      .catch(() => setDetail(null))
      .finally(() => setLoaded(true));
    api
      .agentEffortOverrides(agentKey)
      .then((r) => setEffortRows(r.profiles ?? []))
      .catch(() => setEffortRows([]));
  }, [agentKey]);

  const saveEffort = React.useCallback(
    async (profileId: number, value: string) => {
      setEffortBusy(profileId);
      try {
        await api.setAgentEffortOverride(agentKey, profileId, toStore(value));
        const r = await api.agentEffortOverrides(agentKey);
        setEffortRows(r.profiles ?? []);
        toast.success(tfNow("ag.i030", "저장됨: 다음 모델 호출부터 적용, 실행 중인 system prompt는 재구성 안 함"));
      } catch (e) {
        toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message }));
      } finally {
        setEffortBusy(null);
      }
    },
    [agentKey],
  );

  // 기본으로는 실제로 관련 있는 설정(바인딩됨 / 전역 활성 / 덮어쓰기 있음)만 보여 주고 나머지는 접는다.
  const effortVisible = React.useMemo(() => {
    if (showAllEffort) return effortRows;
    const relevant = effortRows.filter(
      (p) => p.is_default || p.source === "override" || String(p.profile_id) === llmProfileId,
    );
    return relevant.length > 0 ? relevant : effortRows.slice(0, 3);
  }, [effortRows, showAllEffort, llmProfileId]);
  const effortHidden = effortRows.length - effortVisible.length;
  React.useEffect(() => {
    reload();
  }, [reload]);

  async function doPreview() {
    try {
      const r = await api.previewAgentPrompt(agentKey, prompt);
      setPreview(r.error ? tfNow("ag.i031", "렌더링 오류: {error}", { error: r.error }) : r.rendered);
    } catch (e) {
      setPreview(tfNow("ag.i032", "미리보기 실패: {message}", { message: (e as Error).message }));
    }
  }
  async function savePrompt() {
    try {
      const r = await api.saveAgentPrompt(agentKey, prompt);
      toast.success(tfNow("ag.i033", "버전 v{version}으로 저장됨", { version: r.version }));
      reload();
      onSaved?.();
    } catch (e) {
      toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message }));
    }
  }
  async function resetPrompt() {
    try {
      const r = await api.resetAgentPrompt(agentKey);
      toast.success(tfNow("ag.i034", "내장 기본값으로 복원(v{version})", { version: r.version }));
      reload();
    } catch (e) {
      toast.error(tfNow("llm.i275", "복원 실패: {message}", { message: (e as Error).message }));
    }
  }
  async function saveWrapup() {
    try {
      const turns = Math.max(0, Math.floor(Number(wrapupTurns) || 0));
      await api.saveAgentWrapup(agentKey, wrapup, turns);
      toast.success(
        wrapup.trim() || turns > 0
          ? tfNow("ag.i035", "마무리 구성 저장됨(다음 실행부터 적용)")
          : tfNow("ag.i036", "비움, 내장 기본값 사용"),
      );
      reload();
    } catch (e) {
      toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message }));
    }
  }
  async function resetWrapup() {
    try {
      await api.resetAgentWrapup(agentKey);
      toast.success(tfNow("ag.i037", "내장 기본값으로 복원됨"));
      reload();
    } catch (e) {
      toast.error(tfNow("llm.i275", "복원 실패: {message}", { message: (e as Error).message }));
    }
  }
  async function saveTaskTimeoutWrapup() {
    try {
      const turns = Math.max(0, Math.floor(Number(ttTurns) || 0));
      await api.saveAgentTaskTimeoutWrapup(agentKey, ttWrapup, turns);
      toast.success(tfNow("ag.i038", "작업 타임아웃 마무리 구성 저장됨(다음 실행부터 적용)"));
      reload();
    } catch (e) {
      toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message }));
    }
  }
  async function resetTaskTimeoutWrapup() {
    try {
      await api.resetAgentTaskTimeoutWrapup(agentKey);
      toast.success(tfNow("ag.i037", "내장 기본값으로 복원됨"));
      reload();
    } catch (e) {
      toast.error(tfNow("llm.i275", "복원 실패: {message}", { message: (e as Error).message }));
    }
  }
  async function saveConfig() {
    try {
      // 이 agent에 실제로 표시된 필드만 제출해, 표시되지 않은 항목(예: goals의 max_turns)을 기본값으로 덮어쓰지 않게 한다.
      const patch: Parameters<typeof api.saveAgentConfig>[1] = {
        llm_profile_id: llmProfileId === "" ? null : Number(llmProfileId),
      };
      if (showConfig) {
        patch.max_turns = Math.max(0, Math.floor(Number(maxTurns) || 0));
        patch.run_seconds = Math.max(0, Math.floor(Number(runSecs) || 0));
      }
      if (showWebSearch) patch.web_search = webSearch;
      if (showInteractiveShell) patch.interactive_shell = interactiveShell;
      if (showLocalExec) patch.local_exec = localExec;
      await api.saveAgentConfig(agentKey, patch);
      toast.success(tfNow("ag.i039", "실행 구성 저장됨(즉시 적용)"));
      reload();
    } catch (e) {
      toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message }));
    }
  }
  // applyVis optimistically updates, persists, and toasts success/failure. On
  // failure it reverts to the prior selection so the UI never lies about state.
  async function applyVis(nextMcp: number[], nextSkill: string[], okMsg: string) {
    const prevMcp = mcpVisible;
    const prevSkill = skillVisible;
    setMcpVisible(nextMcp);
    setSkillVisible(nextSkill);
    try {
      await api.setAgentVisibility(agentKey, nextMcp, nextSkill);
      toast.success(okMsg);
      onSaved?.(); // refresh the list so the card's MCP/Skill counts stay in sync
    } catch (e) {
      setMcpVisible(prevMcp);
      setSkillVisible(prevSkill);
      toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message }));
    }
  }
  function toggleMcp(id: number) {
    const on = mcpVisible.includes(id);
    const name = mcp.find((m) => m.id === id)?.name ?? String(id);
    applyVis(
      on ? mcpVisible.filter((x) => x !== id) : [...mcpVisible, id],
      skillVisible,
      tfNow("ag.i040", "{on}MCP「{name}」에 표시", {
        on: on ? tfNow("c2n.i007", "취소됨") : tfNow("llm.poolOn", "켜짐"),
        name: name,
      }),
    );
  }
  function toggleSkill(name: string) {
    const on = skillVisible.includes(name);
    applyVis(
      mcpVisible,
      on ? skillVisible.filter((x) => x !== name) : [...skillVisible, name],
      tfNow("ag.i041", "{on}Skill「{name}」에 표시", {
        on: on ? tfNow("c2n.i007", "취소됨") : tfNow("llm.poolOn", "켜짐"),
        name: name,
      }),
    );
  }
  async function toggleTool(t: Tool) {
    const on = t.agents.includes(agentKey);
    const nextAgents = on ? t.agents.filter((k) => k !== agentKey) : [...t.agents, agentKey];
    // optimistic update
    setTools((ts) => ts.map((x) => (x.key === t.key ? { ...x, agents: nextAgents } : x)));
    try {
      await api.saveTool(t.key, {
        description: t.description,
        schema: t.schema,
        agents: nextAgents,
        enabled: t.enabled,
      });
      toast.success(
        tfNow("ag.i042", "{on}도구「{key}」", {
          on: on ? tfNow("ag.i043", "바인딩 해제됨") : tfNow("ag.i044", "바인딩됨"),
          key: t.key,
        }),
      );
      onSaved?.(); // refresh the list so the card's 도구 count stays in sync
    } catch (e) {
      toast.error(tfNow("ag.i045", "도구 바인딩 저장 실패: {message}", { message: (e as Error).message }));
      reload();
      api
        .tools()
        .then(setTools)
        .catch(() => {});
    }
  }

  if (loaded && !detail) {
    return <div className="p-6 text-center text-muted-foreground text-sm">{tfNow("shell.i175", "Agent를 찾을 수 없음:")}{agentKey}</div>;
  }
  // config is meaningless for the conversational main agent and the fixed-budget
  // goals decomposer; every other agent (workers, custom assistants) honors it.
  const showConfig = agentKey !== "mainagent" && agentKey !== "goals";
  // web search applies to every conversational/executing agent except the one-shot
  // goals decomposer; it's gated by the global master switch.
  const showWebSearch = agentKey !== "goals";
  // interactive shell (영구 PTY 세션 도구군) 도 goals를 제외한 agent에 열려 있다. 전역 게이트 없음.
  const showInteractiveShell = agentKey !== "goals";
  // 로컬 실행(Bash/파일 쓰기): goals(일회성 분해기, 원래 Bash가 없음)를 제외한 모든 agent에 열려 있다.
  // 끄면 그 agent에는 읽기 전용 점검 도구 + 플랫폼 도구만 남아 일을 작업으로 내려보내야 한다. Auto는 기본으로 꺼져 있다.
  const showLocalExec = agentKey !== "goals";
  // 모든 agent(goals/mainagent 포함)는 어떤 LLM 위에서 돌아가므로 '기본 모델' 바인딩은 모든 agent에 열려 있다.
  const showLLM = true;
  // triggers (P3) only attach to custom agents.
  const isCustom = !!detail && !detail.agent?.builtin;

  return (
    <Tabs value={activeTab} onValueChange={setActiveTab} className="flex min-h-0 flex-1 flex-col">
      <div className="mx-4 mt-2 flex items-center gap-2">
        <TabsList className="w-fit max-w-full justify-start overflow-x-auto">
          <TabsTrigger value="prompt" className="shrink-0">
            {tfNow("ag.i046", "구성과 프롬프트")}
          </TabsTrigger>
          <TabsTrigger value="wrapup" className="shrink-0">
            {tfNow("ag.i047", "마무리 프롬프트")}
          </TabsTrigger>
          <TabsTrigger value="mcp" className="shrink-0">
            MCP
          </TabsTrigger>
          <TabsTrigger value="skill" className="shrink-0">
            Skill
          </TabsTrigger>
          <TabsTrigger value="tools" className="shrink-0">
            Tools
          </TabsTrigger>
          {isCustom && (
            <TabsTrigger value="triggers" className="shrink-0">
              {tfNow("llm.i234", "트리거")}
            </TabsTrigger>
          )}
        </TabsList>
        <Button asChild variant="outline" size="sm" className="ml-auto shrink-0">
          <Link href={`/system/agents/chain?key=${encodeURIComponent(agentKey)}`}>
            <GitBranchIcon /> {tfNow("ag.i004", "전체 체인")}
          </Link>
        </Button>
      </div>

      {/* 설정 + 프롬프트 */}
      <TabsContent value="prompt" className="min-h-0 flex-1 overflow-y-auto px-4 pb-4">
        <div className="grid gap-4">
          {(showLLM || showConfig || showWebSearch || showInteractiveShell || showLocalExec) && (
            <div className="grid gap-3 rounded-md border p-3">
              {showLLM && (
                <div className="grid gap-1.5">
                  <Label htmlFor="llm-profile" className="text-xs">
                    {tfNow("ag.i048", "기본 모델(LLM 구성)")}
                  </Label>
                  <div className="flex flex-wrap items-center gap-3">
                    <Select
                      value={llmProfileId || "__follow__"}
                      onValueChange={(v) => setLlmProfileId(v === "__follow__" ? "" : v)}
                    >
                      <SelectTrigger id="llm-profile" className="h-8 w-72">
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        <SelectItem value="__follow__">{tfNow("ag.i049", "작업 / 전역 활성 구성 따름")}</SelectItem>
                        {llmProfiles.map((p) => (
                          <SelectItem key={p.id} value={String(p.id)}>
                            {p.name}（{p.model}）{p.is_default ? tfNow("ag.i050", " · 기본") : ""}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                    <span className="max-w-md text-muted-foreground text-xs">
                      {tfNow("shell.i176", "고정된 LLM 구성을 에이전트에 바인딩합니다(적용하려면 \"구성 저장\" 클릭). 우선순위: 에이전트 바인딩 > 작업/세션 사양 > 전역 활성화.")}
                    </span>
                  </div>
                </div>
              )}
              {showLLM && (
                <div className="grid gap-1.5 border-t pt-3">
                  <div className="flex flex-wrap items-center gap-2">
                    <Label className="text-xs">{tfNow("ag.i051", "사고 강도 재정의(LLM 구성별)")}</Label>
                    <span className="text-muted-foreground text-[11px]">
                      {tfNow("shell.i177", "Reasoning_effort만 변경됩니다. 다음에 모델을 호출할 때 적용되며 실행 중인 시스템 프롬프트는 다시 빌드되지 않습니다. 장애 조치 시 대상 구성에 따라 다시 해결합니다.")}
                    </span>
                  </div>
                  <div className="grid gap-1">
                    {effortVisible.map((p) => (
                      <div key={p.profile_id} className="flex flex-wrap items-center gap-2 rounded border px-2 py-1.5">
                        <span className="min-w-0 max-w-[220px] truncate text-xs" title={`${p.name}（${p.model}）`}>
                          {p.name}
                          <span className="text-muted-foreground"> · {p.model || tfNow("ag.i052", "모델 미입력")}</span>
                        </span>
                        {p.is_default && (
                          <Badge variant="secondary" className="px-1.5 py-0 text-[10px]">
                            {tfNow("ag.i053", "전역 활성")}
                          </Badge>
                        )}
                        {!p.has_key && (
                          <Badge variant="outline" className="px-1.5 py-0 text-[10px] text-destructive">
                            {tfNow("ag.i054", "키 없음")}
                          </Badge>
                        )}
                        <span className="text-muted-foreground text-[11px]">
                          {tfNow("shell.i178", "프로파일 기본값:")}{p.profile_effort || tfNow("llm.i101", "미설정")}
                        </span>
                        <Badge
                          variant={p.source === "override" ? "default" : "outline"}
                          className="px-1.5 py-0 text-[10px]"
                        >
                          {p.source === "override"
                            ? tfNow("ag.i055", "재정의 적용 중")
                            : p.source === "profile"
                              ? tfNow("ag.i056", "구성 따름")
                              : tfNow("llm.i101", "미설정")}
                        </Badge>
                        <div className="ml-auto flex items-center gap-2">
                          <Select
                            value={fromStore(p.source === "override" ? p.effort : "")}
                            onValueChange={(v) => void saveEffort(p.profile_id, v)}
                            disabled={effortBusy === p.profile_id}
                          >
                            <SelectTrigger className="h-7 w-40 text-xs">
                              <SelectValue />
                            </SelectTrigger>
                            <SelectContent>
                              {EFFORT_LEVELS.map((e) => (
                                <SelectItem key={e.value} value={e.value}>
                                  {e.label}
                                </SelectItem>
                              ))}
                            </SelectContent>
                          </Select>
                        </div>
                      </div>
                    ))}
                    {effortRows.length === 0 && (
                      <p className="text-muted-foreground text-xs">{tfNow("ag.i057", "(구성 가능한 LLM 프로파일 없음)")}</p>
                    )}
                  </div>
                  {!showAllEffort && effortHidden > 0 && (
                    <Button
                      type="button"
                      variant="ghost"
                      size="sm"
                      className="w-fit text-xs"
                      onClick={() => setShowAllEffort(true)}
                    >
                      {tfNow("shell.i179", "나머지")} {effortHidden} {tfNow("shell.i180", "개 설정 더 보기")}
                    </Button>
                  )}
                  {showAllEffort && (
                    <Button
                      type="button"
                      variant="ghost"
                      size="sm"
                      className="w-fit text-xs"
                      onClick={() => setShowAllEffort(false)}
                    >
                      {tfNow("shell.i181", "관련 설정만 보기")}
                    </Button>
                  )}
                </div>
              )}
              <div className="flex flex-wrap items-end gap-3">
                {showConfig && (
                  <>
                    <div className="grid gap-1.5">
                      <Label htmlFor="max-turns" className="text-xs">
                        {tfNow("ag.i058", "최대 루프 횟수(0 = 무제한)")}
                      </Label>
                      <Input
                        id="max-turns"
                        type="number"
                        min={0}
                        className="h-8 w-32"
                        value={maxTurns}
                        onChange={(e) => setMaxTurns(e.target.value)}
                      />
                    </div>
                    <div className="grid gap-1.5">
                      <Label htmlFor="run-seconds" className="text-xs">
                        {tfNow("ag.i059", "실행 시간(초, 0 = 무제한)")}
                      </Label>
                      <Input
                        id="run-seconds"
                        type="number"
                        min={0}
                        className="h-8 w-32"
                        value={runSecs}
                        onChange={(e) => setRunSecs(e.target.value)}
                      />
                    </div>
                  </>
                )}
                <Button size="sm" variant="outline" onClick={saveConfig}>
                  <SaveIcon /> {tfNow("c2.saveConfig", "설정 저장")}
                </Button>
              </div>
              {showWebSearch && (
                <div className="flex items-center gap-3 border-t pt-3">
                  <Switch
                    id="web-search"
                    checked={webSearch}
                    disabled={!webSearchGlobalOn}
                    onCheckedChange={setWebSearch}
                  />
                  <div className="grid gap-0.5">
                    <Label htmlFor="web-search" className="text-sm">
                      {tfNow("icept.i033", "웹 검색")}
                    </Label>
                    <span className="text-muted-foreground text-xs">
                      {webSearchGlobalOn
                        ? tfNow("ag.i060", "이 Agent에 활성화(위에서 저장 시 적용)하면 web_search로 검색 가능")
                        : tfNow("ag.i061", "먼저 「시스템 설정」에서 웹 검색 활성화 및 백엔드 구성 필요")}
                    </span>
                  </div>
                </div>
              )}
              {showLocalExec && (
                <div className="flex items-center gap-3 border-t pt-3">
                  <Switch id="local-exec" checked={localExec} onCheckedChange={setLocalExec} />
                  <div className="grid gap-0.5">
                    <Label htmlFor="local-exec" className="text-sm">
                      {tfNow("ag.i062", "로컬 명령 실행")}
                    </Label>
                    <span className="text-muted-foreground text-xs">
                      {tfNow("shell.i182", "닫은 후(적용하려면 위를 클릭) 에이전트에는 더 이상 Bash/파일 쓰기/대화형 셸이 없으며 읽기 전용 검사 및 플랫폼 도구만 남습니다. 실용적인 작업을 수행하려면 generate_task를 사용하여 작업을 디스패치해야 합니다. Platform Operation Assistant Auto는 기본적으로 꺼져 있습니다.")}
                    </span>
                  </div>
                </div>
              )}
              {showInteractiveShell && (
                <div className="flex items-center gap-3 border-t pt-3">
                  <Switch
                    id="interactive-shell"
                    checked={interactiveShell}
                    disabled={!localExec}
                    onCheckedChange={setInteractiveShell}
                  />
                  <div className="grid gap-0.5">
                    <Label htmlFor="interactive-shell" className="text-sm">
                      {tfNow("ag.i063", "대화형 셸")}
                    </Label>
                    <span className="text-muted-foreground text-xs">
                      {localExec
                        ? tfNow(
                            "ag.i064",
                            "이 Agent에 활성화(위 저장 시 적용)하면 지속 PTY 세션 도구(shell_open/send/read/close/list)로 msfconsole/ssh/REPL 등 대화형 프로그램 구동 가능",
                          )
                        : tfNow("ag.i065", "먼저 「로컬 명령 실행」 활성화 필요 — 대화형 셸 자체가 이 호스트에서 명령을 실행합니다")}
                    </span>
                  </div>
                </div>
              )}
            </div>
          )}

          <div className="grid gap-2">
            <Label className="text-muted-foreground text-xs">
              {tfNow("ag.i066", "변수(클릭해 플레이스홀더 삽입, 렌더링 시 런타임 데이터로 대체)")}
            </Label>
            <div className="flex flex-wrap gap-2">
              {variables.map((v) => (
                <Tooltip key={v.name}>
                  <TooltipTrigger asChild>
                    <button
                      type="button"
                      onClick={() => setPrompt((p) => `${p}{{.${v.name}}}`)}
                      className="inline-flex items-center gap-1 rounded-md border bg-muted/40 px-2 py-1 font-mono text-xs hover:bg-muted"
                    >
                      {`{{.${v.name}}}`}
                      <Badge variant="secondary" className="px-1 py-0 text-[10px]">
                        {v.source}
                      </Badge>
                    </button>
                  </TooltipTrigger>
                  <TooltipContent className="max-w-xs">
                    <p className="font-medium">{v.description}</p>
                    <p className="mt-1 text-muted-foreground">{tfNow("shell.i183", "예:")}{v.example}</p>
                  </TooltipContent>
                </Tooltip>
              ))}
              {variables.length === 0 && (
                <span className="text-muted-foreground text-xs">{tfNow("ag.i067", "(변수 없음)")}</span>
              )}
            </div>
          </div>

          <Textarea
            className="font-mono text-xs"
            rows={16}
            value={prompt}
            placeholder={tfNow("ag.i068", "비우면 내장 기본 프롬프트 사용")}
            onChange={(e) => setPrompt(e.target.value)}
          />

          <div className="flex flex-wrap gap-2">
            <Dialog>
              <DialogTrigger asChild>
                <Button variant="outline" size="sm" onClick={doPreview}>
                  <EyeIcon /> {tfNow("shell.i184", "렌더링 미리보기")}
                </Button>
              </DialogTrigger>
              <DialogContent className="sm:max-w-2xl">
                <DialogHeader>
                  <DialogTitle>{tfNow("ag.i069", "렌더링 미리보기")}</DialogTitle>
                  <DialogDescription>{tfNow("shell.i185", "모든")} {`{{.Var}}`} {tfNow("shell.i186", "은(는) 백엔드에서 예시 값으로 치환됨.")}</DialogDescription>
                </DialogHeader>
                <div className="max-h-[60vh] overflow-auto rounded-md border bg-muted/30 p-3">
                  <Markdown text={preview} />
                </div>
              </DialogContent>
            </Dialog>
            <Button size="sm" onClick={savePrompt}>
              <SaveIcon /> {tfNow("shell.i187", "새 버전으로 저장")}
            </Button>
            <Button variant="outline" size="sm" onClick={resetPrompt}>
              <RotateCcwIcon /> {tfNow("ag.i080", "기본값 복원")}
            </Button>
          </div>

          <Separator />
          <div className="grid gap-2">
            <Label className="text-muted-foreground text-xs">{tfNow("ag.i070", "버전 기록")}</Label>
            <ul className="grid gap-1">
              {versions.map((ver, i) => (
                <li
                  key={ver.version}
                  className="flex items-center gap-2 rounded-md px-1 py-0.5 text-xs hover:bg-muted/50"
                >
                  <span className="shrink-0 font-mono">v{ver.version}</span>
                  {i === 0 && (
                    <Badge variant="secondary" className="shrink-0 px-1.5 py-0">
                      {tfNow("prox.i057", "현재")}
                    </Badge>
                  )}
                  <span className="flex-1 truncate text-muted-foreground">{ver.note}</span>
                  {ver.ts && (
                    <span className="shrink-0 text-muted-foreground/60 tabular-nums">
                      {new Date(ver.ts).toLocaleDateString("zh-CN", {
                        month: "2-digit",
                        day: "2-digit",
                        hour: "2-digit",
                        minute: "2-digit",
                      })}
                    </span>
                  )}
                  <Button variant="ghost" size="icon-sm" className="size-6 shrink-0" onClick={() => setViewVer(ver)}>
                    <EyeIcon className="size-3" />
                  </Button>
                  {i > 0 && versions[0] && (
                    <Button variant="ghost" size="icon-sm" className="size-6 shrink-0" onClick={() => setDiffVer(ver)}>
                      <GitCompareIcon className="size-3" />
                    </Button>
                  )}
                </li>
              ))}
              {versions.length === 0 && (
                <li className="text-muted-foreground text-xs">
                  {tfNow("ag.i071", "(저장된 버전 없음, 내장 기본값 사용 중)")}
                </li>
              )}
            </ul>
          </div>

          {/* 버전 보기 dialog */}
          <Dialog
            open={!!viewVer}
            onOpenChange={(o) => {
              if (!o) setViewVer(null);
            }}
          >
            <DialogContent className="sm:max-w-2xl">
              <DialogHeader>
                <DialogTitle>
                  v{viewVer?.version}
                  {viewVer?.version === versions[0]?.version && (
                    <Badge variant="secondary" className="ml-2 px-1.5 py-0 align-middle">
                      {tfNow("prox.i057", "현재")}
                    </Badge>
                  )}
                </DialogTitle>
                <DialogDescription>
                  {viewVer?.note || tfNow("ag.i072", "(메모 없음)")}
                  {viewVer?.ts && (
                    <span className="ml-2 text-muted-foreground/60">
                      {new Date(viewVer.ts).toLocaleString("zh-CN")}
                    </span>
                  )}
                </DialogDescription>
              </DialogHeader>
              <pre className="max-h-[55vh] overflow-auto whitespace-pre-wrap rounded-md bg-muted p-3 font-mono text-xs">
                {viewVer?.template_text || tfNow("shell.i033", "(비어 있음)")}
              </pre>
              <div className="flex justify-end gap-2">
                {viewVer && viewVer.version !== versions[0]?.version && (
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={() => {
                      if (viewVer) {
                        setDiffVer(viewVer);
                        setViewVer(null);
                      }
                    }}
                  >
                    <GitCompareIcon className="mr-1 size-3.5" /> {tfNow("shell.i188", "현재 버전과 비교")}
                  </Button>
                )}
                <Button
                  size="sm"
                  onClick={() => {
                    if (viewVer) {
                      setPrompt(viewVer.template_text);
                      setViewVer(null);
                      toast.success(
                        tfNow("ag.i073", "v{version}을 에디터에 로드, 확인 후 「새 버전으로 저장」 클릭", {
                          version: viewVer.version,
                        }),
                      );
                    }
                  }}
                >
                  {tfNow("shell.i189", "에디터에 불러오기")}
                </Button>
              </div>
            </DialogContent>
          </Dialog>

          {/* 버전 비교 dialog */}
          <Dialog
            open={!!diffVer}
            onOpenChange={(o) => {
              if (!o) setDiffVer(null);
            }}
          >
            <DialogContent className="sm:max-w-3xl">
              <DialogHeader>
                <DialogTitle>
                  {tfNow("shell.i190", "버전 비교: v")}{diffVer?.version} → v{versions[0]?.version}{tfNow("shell.i191", "(현재)")}
                </DialogTitle>
                <DialogDescription>
                  <span className="inline-flex items-center gap-3 text-xs">
                    <span className="rounded bg-red-500/15 px-1.5 py-0.5 text-red-600 dark:text-red-400">
                      {tfNow("ag.i074", "- 삭제")}
                    </span>
                    <span className="rounded bg-green-500/15 px-1.5 py-0.5 text-green-600 dark:text-green-400">
                      {tfNow("ag.i075", "+ 추가")}
                    </span>
                  </span>
                </DialogDescription>
              </DialogHeader>
              <DiffView oldText={diffVer?.template_text ?? ""} newText={versions[0]?.template_text ?? ""} />
            </DialogContent>
          </Dialog>
        </div>
      </TabsContent>

      {/* 마무리 프롬프트 */}
      <TabsContent value="wrapup" className="min-h-0 flex-1 overflow-y-auto px-4 pb-4">
        <div className="grid gap-3">
          <p className="text-muted-foreground text-xs leading-relaxed">
            {tfNow("shell.i192", "이 Agent가")}<b>{tfNow("tasks.timeout", "시간 초과")}</b>
            {tfNow("wsh.i026", "또는")}
            <b>{tfNow("ag.i076", "단계 소진")}</b>{tfNow("shell.i193", "종료되면 시스템은 이 \"종료 프롬프트 단어\"를 삽입하고 종료 라운드를 실행합니다. 먼저 식별되었지만 라이브러리에 삭제되지 않은 콘텐츠를 다시 쓴 다음 요약을 출력합니다(미완성 작업을 방지하기 위해). 내장된 기본값을 사용하려면 비워 두세요.")}
          </p>
          <div className="flex items-center gap-2">
            <Label className="text-xs">{tfNow("ag.i077", "마무리 프롬프트 본문")}</Label>
            {wrapup.trim() ? (
              <Badge variant="secondary" className="px-1.5 py-0">
                {tfNow("ag.custom", "커스텀")}
              </Badge>
            ) : (
              <Badge variant="outline" className="px-1.5 py-0">
                {tfNow("ag.i078", "내장 기본값 사용")}
              </Badge>
            )}
          </div>
          <Textarea
            className="font-mono text-xs"
            rows={10}
            value={wrapup}
            placeholder={wrapupDefault || tfNow("ag.i079", "비우면 내장 기본 마무리 프롬프트 사용")}
            onChange={(e) => setWrapup(e.target.value)}
          />
          <div className="grid gap-1.5">
            <Label htmlFor="wrapup-turns" className="text-xs">
              {tfNow("shell.i194", "마감 라운드 수(마감 단계의 최대 라운드 수, 0 = 내장된 기본값 사용)")} {wrapupTurnsDefault} {tfNow("shell.i195", "턴)")}
            </Label>
            <Input
              id="wrapup-turns"
              type="number"
              min={0}
              className="h-8 w-32"
              value={wrapupTurns}
              onChange={(e) => setWrapupTurns(e.target.value)}
            />
          </div>
          <div className="flex gap-2">
            <Button size="sm" onClick={saveWrapup}>
              {tfNow("common.save", "저장")}
            </Button>
            <Button size="sm" variant="outline" onClick={resetWrapup}>
              {tfNow("ag.i080", "기본값 복원")}
            </Button>
          </div>
          {wrapupDefault && (
            <>
              <Separator />
              <div className="grid gap-1.5">
                <Label className="text-muted-foreground text-xs">{tfNow("ag.i081", "내장 기본값(읽기 전용, 참고용)")}</Label>
                <pre className="max-h-40 overflow-y-auto whitespace-pre-wrap rounded-md border bg-muted/30 p-2 text-muted-foreground text-xs">
                  {wrapupDefault}
                </pre>
              </div>
            </>
          )}

          {ttSupported && (
            <>
              <Separator className="my-2" />
              <p className="text-muted-foreground text-xs leading-relaxed">
                <b>{tfNow("ag.i082", "작업 타임아웃 마무리")}</b>
                {tfNow("ag.i083", "(위의 per-run 마무리와는")}
                <b>{tfNow("ag.i084", "별개의 두")}</b>
                {tfNow("ag.i085", "세트): ")}
                <b>{tfNow("ag.i086", "전체 작업")}</b>{tfNow("shell.i196", "제한 시간 제한에 도달하여 종료되려고 할 때 삽입됩니다. 실행별 의미 체계는 반대인 경우가 많습니다(예: planner: 실행별은 \"중지하지 말고 계속 계획을 세우세요\"라고 말하고 작업 시간 제한은 \"지점에 도달하면 중지하고 최종 결정을 내립니다\"라고 말합니다). 내장된 기본값을 사용하려면 비워 두세요.")}
              </p>
              <div className="flex items-center gap-2">
                <Label className="text-xs">{tfNow("ag.i087", "작업 타임아웃 마무리 프롬프트 본문")}</Label>
                {ttWrapup.trim() ? (
                  <Badge variant="secondary" className="px-1.5 py-0">
                    {tfNow("ag.custom", "커스텀")}
                  </Badge>
                ) : (
                  <Badge variant="outline" className="px-1.5 py-0">
                    {tfNow("ag.i078", "내장 기본값 사용")}
                  </Badge>
                )}
              </div>
              <Textarea
                className="font-mono text-xs"
                rows={10}
                value={ttWrapup}
                placeholder={ttWrapupDefault || tfNow("ag.i088", "비우면 내장 기본 작업 타임아웃 마무리 프롬프트 사용")}
                onChange={(e) => setTtWrapup(e.target.value)}
              />
              <div className="grid gap-1.5">
                <Label htmlFor="tt-turns" className="text-xs">
                  {tfNow("shell.i197", "종료 라운드 수(0=내장된 기본값 사용")} {ttTurnsDefault} {tfNow("shell.i195", "턴)")}
                </Label>
                <Input
                  id="tt-turns"
                  type="number"
                  min={0}
                  className="h-8 w-32"
                  value={ttTurns}
                  onChange={(e) => setTtTurns(e.target.value)}
                />
              </div>
              <div className="flex gap-2">
                <Button size="sm" onClick={saveTaskTimeoutWrapup}>
                  {tfNow("common.save", "저장")}
                </Button>
                <Button size="sm" variant="outline" onClick={resetTaskTimeoutWrapup}>
                  {tfNow("ag.i080", "기본값 복원")}
                </Button>
              </div>
              {ttWrapupDefault && (
                <div className="grid gap-1.5">
                  <Label className="text-muted-foreground text-xs">
                    {tfNow("ag.i081", "내장 기본값(읽기 전용, 참고용)")}
                  </Label>
                  <pre className="max-h-40 overflow-y-auto whitespace-pre-wrap rounded-md border bg-muted/30 p-2 text-muted-foreground text-xs">
                    {ttWrapupDefault}
                  </pre>
                </div>
              )}
            </>
          )}
        </div>
      </TabsContent>

      {/* MCP 가시성 */}
      <TabsContent value="mcp" className="min-h-0 flex-1 overflow-y-auto px-4 pb-4">
        <p className="mb-3 text-muted-foreground text-xs">{tfNow("ag.i089", "이 Agent에 표시할 MCP 서버를 체크하세요.")}</p>
        <div className="grid gap-2">
          {mcp.map((m) => (
            <label key={m.id} className="flex items-center gap-2 rounded-md border p-2 text-sm">
              <Checkbox checked={mcpVisible.includes(m.id)} onCheckedChange={() => toggleMcp(m.id)} />
              {m.name}
              <span className="ml-auto text-muted-foreground text-xs">{m.transport}</span>
            </label>
          ))}
          {mcp.length === 0 && (
            <span className="text-muted-foreground text-xs">{tfNow("ag.i090", "(MCP 없음)")}</span>
          )}
        </div>
      </TabsContent>

      {/* Skill 가시성 */}
      <TabsContent value="skill" className="min-h-0 flex-1 overflow-y-auto px-4 pb-4">
        <p className="mb-3 text-muted-foreground text-xs">{tfNow("ag.i091", "이 Agent에 표시할 Skill을 체크하세요.")}</p>
        <div className="grid gap-2">
          {skills.map((s) => (
            <label key={s.name} className="flex items-center gap-2 rounded-md border p-2 text-sm">
              <Checkbox checked={skillVisible.includes(s.name)} onCheckedChange={() => toggleSkill(s.name)} />
              <span className="font-mono text-xs">{s.name}</span>
              {s.description && <span className="ml-auto truncate text-muted-foreground text-xs">{s.description}</span>}
            </label>
          ))}
          {skills.length === 0 && (
            <span className="text-muted-foreground text-xs">{tfNow("ag.i092", "(Skill 없음)")}</span>
          )}
        </div>
      </TabsContent>

      {/* Tools 바인딩 */}
      <TabsContent value="tools" className="min-h-0 flex-1 overflow-y-auto px-4 pb-4">
        <p className="mb-3 text-muted-foreground text-xs">{tfNow("ag.i093", "이 Agent에 바인딩할 내장 도구를 체크하세요.")}</p>
        <div className="grid gap-2">
          {tools.map((t) => {
            const isTraffic = TRAFFIC_TOOL_KEYS.has(t.key);
            const gated = isTraffic && !captureOn; // traffic tools need 트래픽 캡처 on
            return (
              <label
                key={t.key}
                className={cn("flex items-center gap-2 rounded-md border p-2 text-sm", gated && "opacity-60")}
              >
                <Checkbox
                  checked={t.agents.includes(agentKey)}
                  disabled={gated}
                  onCheckedChange={() => toggleTool(t)}
                />
                <span className="font-mono text-xs">{t.key}</span>
                {isTraffic && (
                  <Badge variant="secondary" className="px-1 py-0 text-[9px]">
                    {tfNow("traffic.title", "트래픽")}
                  </Badge>
                )}
                {!t.enabled && (
                  <Badge variant="outline" className="px-1 py-0 text-[9px] text-destructive">
                    {tfNow("traffic.disabled", "중지됨")}
                  </Badge>
                )}
                {gated ? (
                  <span className="ml-auto text-muted-foreground text-xs">{tfNow("ag.i094", "트래픽 캡처 활성화 필요")}</span>
                ) : (
                  t.description && (
                    <span className="ml-auto line-clamp-1 max-w-[55%] text-muted-foreground text-xs">
                      {t.description}
                    </span>
                  )
                )}
              </label>
            );
          })}
          {tools.length === 0 && (
            <span className="text-muted-foreground text-xs">{tfNow("ag.i095", "(도구 없음)")}</span>
          )}
        </div>
      </TabsContent>

      {/* 트리거(P3, 사용자 정의 agent 전용) */}
      {isCustom && (
        <TabsContent value="triggers" className="min-h-0 flex-1 overflow-y-auto px-4 pb-4">
          <AgentTriggersTab agentKey={agentKey} agent={detail?.agent} />
        </TabsContent>
      )}
    </Tabs>
  );
}

// ---------- Diff helpers ----------

type DiffLine = { type: "same" | "add" | "del"; text: string };

function computeDiff(oldText: string, newText: string): DiffLine[] {
  const a = oldText.split("\n");
  const b = newText.split("\n");
  const m = a.length;
  const n = b.length;
  const dp: number[][] = Array.from({ length: m + 1 }, () => new Array(n + 1).fill(0));
  for (let i = 1; i <= m; i++)
    for (let j = 1; j <= n; j++)
      dp[i][j] = a[i - 1] === b[j - 1] ? dp[i - 1][j - 1] + 1 : Math.max(dp[i - 1][j], dp[i][j - 1]);
  const result: DiffLine[] = [];
  let i = m;
  let j = n;
  while (i > 0 || j > 0) {
    if (i > 0 && j > 0 && a[i - 1] === b[j - 1]) {
      result.unshift({ type: "same", text: a[i - 1] });
      i--;
      j--;
    } else if (j > 0 && (i === 0 || dp[i][j - 1] >= dp[i - 1][j])) {
      result.unshift({ type: "add", text: b[j - 1] });
      j--;
    } else {
      result.unshift({ type: "del", text: a[i - 1] });
      i--;
    }
  }
  return result;
}

function DiffView({ oldText, newText }: { oldText: string; newText: string }) {
  const lines = React.useMemo(() => computeDiff(oldText, newText), [oldText, newText]);
  return (
    <pre className="max-h-[60vh] overflow-auto rounded-md border bg-muted/30 p-2 font-mono text-xs leading-5">
      {lines.map((l, idx) => (
        <div
          key={idx}
          className={cn(
            "whitespace-pre-wrap px-1",
            l.type === "del" && "bg-red-500/15 text-red-700 dark:text-red-400",
            l.type === "add" && "bg-green-500/15 text-green-700 dark:text-green-400",
            l.type === "same" && "text-muted-foreground",
          )}
        >
          <span className="mr-1 select-none opacity-50">{l.type === "del" ? "-" : l.type === "add" ? "+" : " "}</span>
          {l.text}
        </div>
      ))}
    </pre>
  );
}

// AgentTriggersTab manages a custom agent's P3 triggers: list + add + delete.
// Each trigger fires (예약/finding 발견/목표 달성/작업 시간 초과/도구 호출, 복수 선택 가능) → a new conversation runs
// in parallel with the base user message + auto context appended by the backend.
function AgentTriggersTab({ agentKey, agent }: { agentKey: string; agent?: Agent }) {
  const [triggers, setTriggers] = React.useState<AgentTrigger[]>([]);
  const [tools, setTools] = React.useState<Tool[]>([]);
  // 트리거 후 처리 정책(agent별). 초깃값은 agent detail에서 오며 바꾸면 바로 저장된다.
  const [runMode, setRunMode] = React.useState<"serial" | "parallel">(agent?.trigger_run_mode ?? "serial");
  const [mergeMode, setMergeMode] = React.useState<"by_task" | "all" | "none">(agent?.trigger_merge_mode ?? "all");
  const [maxParallel, setMaxParallel] = React.useState(String(agent?.trigger_max_parallel ?? 5));
  React.useEffect(() => {
    setRunMode(agent?.trigger_run_mode ?? "serial");
    setMergeMode(agent?.trigger_merge_mode ?? "all");
    setMaxParallel(String(agent?.trigger_max_parallel ?? 5));
  }, [agent?.trigger_run_mode, agent?.trigger_merge_mode, agent?.trigger_max_parallel]);

  async function saveBehavior(patch: {
    trigger_run_mode?: "serial" | "parallel";
    trigger_merge_mode?: "by_task" | "all" | "none";
    trigger_max_parallel?: number;
  }) {
    try {
      await api.saveAgentConfig(agentKey, patch);
    } catch (e) {
      toast.error(tfNow("ag.i096", "정책 저장 실패: {message}", { message: (e as Error).message }));
    }
  }
  const [onInterval, setOnInterval] = React.useState(false);
  const [intervalSec, setIntervalSec] = React.useState("60");
  const [onFinding, setOnFinding] = React.useState(false);
  const [onGoalMet, setOnGoalMet] = React.useState(false);
  const [onTaskTimeout, setOnTaskTimeout] = React.useState(false);
  const [onToolCall, setOnToolCall] = React.useState(false);
  const [onTaskCreate, setOnTaskCreate] = React.useState(false);
  const [intervalMsg, setIntervalMsg] = React.useState("");
  const [findingMsg, setFindingMsg] = React.useState("");
  const [goalMsg, setGoalMsg] = React.useState("");
  const [taskTimeoutMsg, setTaskTimeoutMsg] = React.useState("");
  const [toolCallMsg, setToolCallMsg] = React.useState("");
  const [taskCreateMsg, setTaskCreateMsg] = React.useState("");
  const [toolNames, setToolNames] = React.useState<string[]>([]);
  const [saving, setSaving] = React.useState(false);
  // null = 추가 모드, null 아님 = 해당 id의 트리거 편집 중.
  const [editingId, setEditingId] = React.useState<number | null>(null);

  const reload = React.useCallback(() => {
    api
      .agentTriggers(agentKey)
      .then(setTriggers)
      .catch(() => setTriggers([]));
  }, [agentKey]);
  React.useEffect(() => {
    reload();
  }, [reload]);
  React.useEffect(() => {
    api
      .tools()
      .then(setTools)
      .catch(() => setTools([]));
  }, []);

  function toggleTool(key: string) {
    setToolNames((prev) => (prev.includes(key) ? prev.filter((k) => k !== key) : [...prev, key]));
  }

  // resetForm은 폼을 비우고 '추가' 모드로 돌아간다.
  function resetForm() {
    setEditingId(null);
    setOnInterval(false);
    setIntervalSec("60");
    setOnFinding(false);
    setOnGoalMet(false);
    setOnTaskTimeout(false);
    setOnToolCall(false);
    setOnTaskCreate(false);
    setIntervalMsg("");
    setFindingMsg("");
    setGoalMsg("");
    setTaskTimeoutMsg("");
    setToolCallMsg("");
    setTaskCreateMsg("");
    setToolNames([]);
  }

  // startEdit은 기존 트리거를 폼에 채우고 '편집' 모드로 들어간다.
  function startEdit(t: AgentTrigger) {
    setEditingId(t.id);
    setOnInterval(t.interval_sec > 0);
    setIntervalSec(t.interval_sec > 0 ? String(t.interval_sec) : "60");
    setOnFinding(t.on_finding);
    setOnGoalMet(t.on_goal_met);
    setOnTaskTimeout(t.on_task_timeout);
    setOnToolCall(t.on_tool_call);
    setOnTaskCreate(t.on_task_create);
    setIntervalMsg(t.interval_message);
    setFindingMsg(t.finding_message);
    setGoalMsg(t.goal_message);
    setTaskTimeoutMsg(t.task_timeout_message);
    setToolCallMsg(t.tool_call_message);
    setTaskCreateMsg(t.task_create_message);
    setToolNames(t.tool_names ?? []);
  }

  // submit은 editingId에 따라 '추가' 또는 '수정 저장'을 한다. 편집할 때는 그 트리거의 활성 상태를 유지한다.
  async function submit() {
    const n = onInterval ? Math.max(1, Math.floor(Number(intervalSec) || 0)) : 0;
    if (n === 0 && !onFinding && !onGoalMet && !onTaskTimeout && !onToolCall && !onTaskCreate) {
      toast.error(tfNow("ag.i097", "트리거 조건을 하나 이상 선택하세요"));
      return;
    }
    if (onToolCall && toolNames.length === 0) {
      toast.error(tfNow("ag.i098", "도구 호출 트리거는 도구를 하나 이상 선택해야 합니다"));
      return;
    }
    const body = {
      interval_sec: n,
      on_finding: onFinding,
      on_goal_met: onGoalMet,
      on_task_timeout: onTaskTimeout,
      on_tool_call: onToolCall,
      on_task_create: onTaskCreate,
      interval_message: intervalMsg.trim(),
      finding_message: findingMsg.trim(),
      goal_message: goalMsg.trim(),
      task_timeout_message: taskTimeoutMsg.trim(),
      tool_call_message: toolCallMsg.trim(),
      task_create_message: taskCreateMsg.trim(),
      tool_names: onToolCall ? toolNames : [],
    };
    setSaving(true);
    try {
      if (editingId != null) {
        const cur = triggers.find((x) => x.id === editingId);
        await api.updateTrigger(editingId, { ...body, enabled: cur?.enabled ?? true });
        toast.success(tfNow("ag.i099", "변경 저장됨"));
      } else {
        await api.createTrigger(agentKey, { ...body, enabled: true });
        toast.success(tfNow("ag.i100", "트리거 추가됨"));
      }
      resetForm();
      reload();
    } catch (e) {
      toast.error(
        (editingId != null ? tfNow("ag.i101", "저장 실패:") : tfNow("ag.i102", "추가 실패:")) + (e as Error).message,
      );
    } finally {
      setSaving(false);
    }
  }
  async function toggleEnabled(t: AgentTrigger) {
    try {
      await api.updateTrigger(t.id, {
        enabled: !t.enabled,
        interval_sec: t.interval_sec,
        on_finding: t.on_finding,
        on_goal_met: t.on_goal_met,
        on_task_timeout: t.on_task_timeout,
        on_tool_call: t.on_tool_call,
        on_task_create: t.on_task_create,
        interval_message: t.interval_message,
        finding_message: t.finding_message,
        goal_message: t.goal_message,
        task_timeout_message: t.task_timeout_message,
        tool_call_message: t.tool_call_message,
        task_create_message: t.task_create_message,
        tool_names: t.tool_names,
      });
      reload();
    } catch (e) {
      toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message }));
    }
  }
  async function del(id: number) {
    try {
      await api.deleteTrigger(id);
      if (editingId === id) resetForm();
      reload();
    } catch (e) {
      toast.error(tfNow("chat.i029", "삭제 실패: {message}", { message: (e as Error).message }));
    }
  }

  function condLabel(t: AgentTrigger): string {
    const parts: string[] = [];
    if (t.interval_sec > 0) parts.push(tfNow("ag.i103", "{intervalSec}초마다", { intervalSec: t.interval_sec }));
    if (t.on_finding) parts.push(tfNow("ag.i104", "finding 발견 시"));
    if (t.on_goal_met) parts.push(tfNow("ag.i105", "목표 달성 시"));
    if (t.on_task_timeout) parts.push(tfNow("ag.i106", "작업 타임아웃 시"));
    if (t.on_tool_call) parts.push(tfNow("ag.i107", "도구 호출({length})", { length: t.tool_names.length }));
    if (t.on_task_create) parts.push(tfNow("ag.i108", "작업 생성 시"));
    return parts.join(" · ") || tfNow("ag.i109", "(무조건)");
  }

  return (
    <div className="grid gap-4">
      <p className="text-muted-foreground text-xs">
        {tfNow("shell.i198", "트리거를 사용하면 이 사용자 지정 에이전트가 트리거될 때마다 자동으로 실행될 수 있습니다.")}<b>{tfNow("ag.i110", "새 세션으로 실행")}</b>{tfNow("shell.i199", "(대화 페이지에 표시됨) 여러 트리거 조건을 선택할 수 있습니다. 시스템은 귀하가 작성한 기본 메시지에 \"이번에 트리거된 이유 + 관련 작업/발견/목표\"를 자동으로 추가합니다.")}
      </p>

      {/* 트리거 후 처리 정책 */}
      <div className="grid gap-3 rounded-md border p-3">
        <Label className="text-muted-foreground text-xs">
          {tfNow("ag.i111", "트리거 후 처리 정책(트리거를 큐잉/병합하는 방식)")}
        </Label>
        <div className="flex flex-wrap items-center gap-4">
          <div className="grid gap-1">
            <Label className="text-xs">{tfNow("ag.i112", "실행 모드")}</Label>
            <Select
              value={runMode}
              onValueChange={(v) => {
                const rm = v as "serial" | "parallel";
                setRunMode(rm);
                saveBehavior({ trigger_run_mode: rm });
              }}
            >
              <SelectTrigger size="sm" className="h-8 w-40">
                <SelectValue />
              </SelectTrigger>
              <SelectContent position="popper">
                <SelectItem value="serial">{tfNow("ag.i113", "직렬(큐잉, 한 번에 하나)")}</SelectItem>
                <SelectItem value="parallel">{tfNow("ag.i114", "병렬(각각 동시 세션)")}</SelectItem>
              </SelectContent>
            </Select>
          </div>

          <div className="grid gap-1">
            <Label className="text-xs">{tfNow("ag.i115", "병합 모드")}</Label>
            <Select
              value={mergeMode}
              disabled={runMode === "parallel"}
              onValueChange={(v) => {
                const mm = v as "by_task" | "all" | "none";
                setMergeMode(mm);
                saveBehavior({ trigger_merge_mode: mm });
              }}
            >
              <SelectTrigger size="sm" className="h-8 w-44">
                <SelectValue />
              </SelectTrigger>
              <SelectContent position="popper">
                <SelectItem value="by_task">{tfNow("ag.i116", "작업별 병합")}</SelectItem>
                <SelectItem value="all">{tfNow("ag.i117", "전부 하나로 병합")}</SelectItem>
                <SelectItem value="none">{tfNow("ag.i118", "병합 안 함")}</SelectItem>
              </SelectContent>
            </Select>
          </div>

          {runMode === "parallel" && (
            <div className="grid gap-1">
              <Label htmlFor="tr-maxpar" className="text-xs">
                {tfNow("ag.i119", "최대 동시(0 = 무제한)")}
              </Label>
              <Input
                id="tr-maxpar"
                type="number"
                min={0}
                className="h-8 w-28"
                value={maxParallel}
                onChange={(e) => setMaxParallel(e.target.value)}
                onBlur={() => {
                  const n = Math.max(0, Math.floor(Number(maxParallel) || 0));
                  setMaxParallel(String(n));
                  saveBehavior({ trigger_max_parallel: n });
                }}
              />
            </div>
          )}
        </div>
        <p className="text-muted-foreground text-xs">
          {runMode === "parallel"
            ? tfNow("ag.i120", "병렬: 트리거마다 즉시 세션을 동시 실행, 병합 없음; 최대 동시 초과분은 슬롯 대기.")
            : mergeMode === "by_task"
              ? tfNow("ag.i121", "직렬·작업별 병합: 같은 agent는 한 번에 하나; 큐에 쌓인 같은 작업의 이벤트는 한 세션으로 병합.")
              : mergeMode === "all"
                ? tfNow("ag.i122", "직렬·전부 병합: 한 번에 하나; 큐에서 꺼낼 때 쌓인 모든 트리거를 한 세션으로 병합.")
                : tfNow("ag.i123", "직렬·병합 안 함: 한 번에 하나; 각 트리거가 각자의 세션.")}
        </p>
      </div>

      {/* 트리거 추가 / 편집 */}
      <div className="grid gap-3 rounded-md border p-3">
        <Label className="text-muted-foreground text-xs">
          {editingId != null
            ? tfNow("ag.i124", "트리거 #{editingid} 편집(완료 후 「변경 저장」)", { editingid: editingId })
            : tfNow("ag.i125", "새 트리거(조건마다 별도 사용자 메시지 가능)")}
        </Label>

        {/* 예약 */}
        <div className="grid gap-1.5">
          <label className="flex items-center gap-2 text-sm">
            <Checkbox checked={onInterval} onCheckedChange={(v) => setOnInterval(!!v)} /> {tfNow("shell.i200", "예약 트리거")}
          </label>
          {onInterval && (
            <div className="grid gap-1.5">
              <div className="flex items-center gap-2">
                <Label htmlFor="tr-interval" className="text-xs">
                  {tfNow("ag.i126", "매")}
                </Label>
                <Input
                  id="tr-interval"
                  type="number"
                  min={1}
                  className="h-8 w-24"
                  value={intervalSec}
                  onChange={(e) => setIntervalSec(e.target.value)}
                />
                <span className="text-muted-foreground text-xs">{tfNow("ag.i127", "초")}</span>
              </div>
              <Textarea
                className="text-xs"
                rows={2}
                value={intervalMsg}
                placeholder={tfNow("ag.i128", "정기 트리거 시 agent에게 보낼 말, 예: 모든 작업 순찰")}
                onChange={(e) => setIntervalMsg(e.target.value)}
              />
            </div>
          )}
        </div>

        {/* finding */}
        <div className="grid gap-1.5">
          <label className="flex items-center gap-2 text-sm">
            <Checkbox checked={onFinding} onCheckedChange={(v) => setOnFinding(!!v)} /> {tfNow("shell.i201", "발견 항목이 발견되면 트리거됩니다.")}
          </label>
          {onFinding && (
            <Textarea
              className="text-xs"
              rows={2}
              value={findingMsg}
              placeholder={tfNow("ag.i129", "finding 발견 시 agent에게 보낼 말(시스템이 작업·finding 상세 첨부)")}
              onChange={(e) => setFindingMsg(e.target.value)}
            />
          )}
        </div>

        {/* 목표 달성 */}
        <div className="grid gap-1.5">
          <label className="flex items-center gap-2 text-sm">
            <Checkbox checked={onGoalMet} onCheckedChange={(v) => setOnGoalMet(!!v)} /> {tfNow("shell.i202", "목표 달성 시 트리거")}
          </label>
          {onGoalMet && (
            <Textarea
              className="text-xs"
              rows={2}
              value={goalMsg}
              placeholder={tfNow("ag.i130", "목표 달성 시 agent에게 보낼 말(시스템이 작업·달성 목표 첨부)")}
              onChange={(e) => setGoalMsg(e.target.value)}
            />
          )}
        </div>

        {/* 작업 시간 초과 */}
        <div className="grid gap-1.5">
          <label className="flex items-center gap-2 text-sm">
            <Checkbox checked={onTaskTimeout} onCheckedChange={(v) => setOnTaskTimeout(!!v)} /> {tfNow("shell.i203", "작업 시간 초과 시 트리거")}
          </label>
          {onTaskTimeout && (
            <Textarea
              className="text-xs"
              rows={2}
              value={taskTimeoutMsg}
              placeholder={tfNow("ag.i131", "작업 타임아웃 시 agent에게 보낼 말(시스템이 작업 번호·목표 첨부)")}
              onChange={(e) => setTaskTimeoutMsg(e.target.value)}
            />
          )}
        </div>

        {/* 도구 호출 */}
        <div className="grid gap-1.5">
          <label className="flex items-center gap-2 text-sm">
            <Checkbox checked={onToolCall} onCheckedChange={(v) => setOnToolCall(!!v)} /> {tfNow("shell.i204", "도구 호출 시 트리거")}
          </label>
          {onToolCall && (
            <div className="grid gap-1.5">
              <div className="text-muted-foreground text-xs">
                {tfNow("shell.i205", "모니터링할 도구를 선택합니다(적어도 하나). 작업 실행 중에 매번 이러한 도구")}<b>{tfNow("ag.i132", "호출 완료")}</b>{tfNow("shell.i206", "마다 트리거. 선택됨")}{" "}
                {toolNames.length} {tfNow("settings.i435", "개.")}
              </div>
              <div className="max-h-40 overflow-y-auto rounded-md border p-2">
                {tools.length === 0 && (
                  <span className="text-muted-foreground text-xs">{tfNow("ag.i133", "(도구 목록 비어 있음)")}</span>
                )}
                <div className="grid gap-1">
                  {tools.map((tool) => (
                    <label key={tool.key} className="flex items-start gap-2 text-xs">
                      <Checkbox
                        className="mt-0.5"
                        checked={toolNames.includes(tool.key)}
                        onCheckedChange={() => toggleTool(tool.key)}
                      />
                      <span className="min-w-0">
                        <span className="font-medium">{tool.key}</span>
                        {tool.description && (
                          <span className="line-clamp-1 text-muted-foreground"> {tool.description}</span>
                        )}
                      </span>
                    </label>
                  ))}
                </div>
              </div>
              <Textarea
                className="text-xs"
                rows={2}
                value={toolCallMsg}
                placeholder={tfNow("ag.i134", "도구 호출 시 agent에게 보낼 말(시스템이 작업 정보·도구 인수·반환 첨부)")}
                onChange={(e) => setToolCallMsg(e.target.value)}
              />
            </div>
          )}
        </div>

        {/* 작업 생성 */}
        <div className="grid gap-1.5">
          <label className="flex items-center gap-2 text-sm">
            <Checkbox checked={onTaskCreate} onCheckedChange={(v) => setOnTaskCreate(!!v)} /> {tfNow("shell.i207", "작업 생성 시 트리거")}
          </label>
          {onTaskCreate && (
            <Textarea
              className="text-xs"
              rows={2}
              value={taskCreateMsg}
              placeholder={tfNow("ag.i135", "작업 생성 시 agent에게 보낼 말(시스템이 작업 번호·목표 첨부)")}
              onChange={(e) => setTaskCreateMsg(e.target.value)}
            />
          )}
        </div>

        <div className="flex items-center gap-2">
          <Button size="sm" onClick={submit} disabled={saving}>
            <SaveIcon /> {editingId != null ? tfNow("tasks.i511", "변경 저장") : tfNow("ag.i136", "트리거 추가")}
          </Button>
          {editingId != null && (
            <Button size="sm" variant="ghost" onClick={resetForm} disabled={saving}>
              <XIcon /> {tfNow("shell.i208", "편집 취소")}
            </Button>
          )}
        </div>
      </div>

      {/* 기존 트리거 */}
      <div className="grid gap-2">
        <Label className="text-muted-foreground text-xs">{tfNow("ag.i137", "기존 트리거")}</Label>
        {triggers.length === 0 && <span className="text-muted-foreground text-xs">{tfNow("ag.i138", "(없음)")}</span>}
        {triggers.map((t) => (
          <div
            key={t.id}
            className={cn(
              "flex items-start gap-2 rounded-md border p-2 text-sm",
              editingId === t.id && "border-primary bg-primary/5",
            )}
          >
            <Switch checked={t.enabled} onCheckedChange={() => toggleEnabled(t)} className="mt-0.5" />
            <div className="min-w-0 flex-1">
              <div className="flex flex-wrap items-center gap-1.5">
                <span className="font-medium">{condLabel(t)}</span>
                {!t.enabled && (
                  <Badge variant="outline" className="px-1 py-0 text-[9px] text-destructive">
                    {tfNow("traffic.disabled", "중지됨")}
                  </Badge>
                )}
              </div>
              <div className="grid gap-0.5 text-muted-foreground text-xs">
                {t.interval_sec > 0 && t.interval_message && (
                  <div className="line-clamp-1">{tfNow("shell.i209", "예약:")}{t.interval_message}</div>
                )}
                {t.on_finding && t.finding_message && <div className="line-clamp-1">finding：{t.finding_message}</div>}
                {t.on_goal_met && t.goal_message && <div className="line-clamp-1">{tfNow("tasks.i606", "목표:")}{t.goal_message}</div>}
                {t.on_task_timeout && t.task_timeout_message && (
                  <div className="line-clamp-1">{tfNow("shell.i210", "시간 초과:")}{t.task_timeout_message}</div>
                )}
                {t.on_task_create && t.task_create_message && (
                  <div className="line-clamp-1">{tfNow("shell.i211", "작업 생성:")}{t.task_create_message}</div>
                )}
                {t.on_tool_call && (
                  <>
                    <div className="line-clamp-1">{tfNow("shell.i212", "도구:")}{t.tool_names.join("、") || tfNow("ag.i139", "(미선택)")}</div>
                    {t.tool_call_message && <div className="line-clamp-1">{tfNow("shell.i213", "메시지:")}{t.tool_call_message}</div>}
                  </>
                )}
              </div>
            </div>
            <Button
              variant="ghost"
              size="icon-sm"
              className="text-muted-foreground hover:text-foreground"
              onClick={() => startEdit(t)}
              title={tfNow("common.edit", "편집")}
            >
              <PencilIcon className="size-3.5" />
            </Button>
            <Button
              variant="ghost"
              size="icon-sm"
              className="text-muted-foreground hover:text-destructive"
              onClick={() => del(t.id)}
              title={tfNow("common.delete", "삭제")}
            >
              <Trash2Icon className="size-3.5" />
            </Button>
          </div>
        ))}
      </div>
    </div>
  );
}
