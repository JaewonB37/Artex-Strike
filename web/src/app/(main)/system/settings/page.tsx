"use client";

import * as React from "react";

import {
  CpuIcon,
  DatabaseIcon,
  FlaskConicalIcon,
  GaugeIcon,
  KeyboardIcon,
  RadioTowerIcon,
  SearchIcon,
  ShieldAlertIcon,
  ShieldCheckIcon,
  TimerResetIcon,
  WalletIcon,
} from "lucide-react";
import { toast } from "sonner";

import { PageHeader } from "@/components/page-header";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { api } from "@/lib/api";
import { withBase } from "@/lib/base-path";
import { CHAT_SEND_MODE_OPTIONS, type ChatSendMode, setChatSendMode, useChatSendMode } from "@/lib/chat-send-mode";
import { useT } from "@/lib/i18n/i18n-provider";
import { tfNow } from "@/lib/i18n/now";
import type { Settings } from "@/lib/types";

import { HostAllowlistCard } from "./_components/host-allowlist-card";
import { LanguageCard } from "./_components/language-card";
import { MFACard } from "./_components/mfa-card";
import { PathPrefixCard } from "./_components/path-prefix-card";
import { PeakValleyCard } from "./_components/peak-valley-card";
import { ResourceCard } from "./_components/resource-card";
import { TLSCard } from "./_components/tls-card";
import { UpdateCard } from "./_components/update-card";

const SETTING_SECTIONS = [
  { id: "version", title: "settings.section.version" },
  { id: "uilang", title: "settings.section.uilang" },
  { id: "network", title: "settings.section.network" },
  { id: "security", title: "settings.section.security" },
  { id: "runtime", title: "settings.section.runtime" },
  { id: "model", title: "settings.section.model" },
  { id: "prefs", title: "settings.section.prefs" },
  { id: "maintenance", title: "settings.section.maintenance" },
];

export default function SystemSettingsPage() {
  const { t, tf } = useT();
  // A2 구역화: 기본으로 일상 설정 항목만 표시하고, 스위치를 켜면 고급 카드(제약 주입/예산/압축/실험 등)를 추가한다.
  const [showAdvanced, setShowAdvanced] = React.useState(false);
  // scope_auto_approve(Agent 자율 승인): off/covered/all, 기본값 all(내부 버전과 동일).
  const [scopeAutoApprove, setScopeAutoApprove] = React.useState("all");
  const [trafficCapture, setTrafficCapture] = React.useState(false);
  const [trafficMode, setTrafficMode] = React.useState<"off" | "evidence" | "full">("off");
  const [retentionCfg, setRetentionCfg] = React.useState({
    evidenceHours: 24,
    evidenceMaxGB: 2,
    llmKeepDays: 0,
    llmMaxRows: 0,
  });
  const [savingRetention, setSavingRetention] = React.useState(false);
  const [agentTrafficBinding, setAgentTrafficBinding] = React.useState(false);
  const [webSearch, setWebSearch] = React.useState(false);
  const [backend, setBackend] = React.useState("ddgs");
  // DeepSeek 독립 검색 자격 증명(v0.12.47 이관): base_url은 평문으로 표시하고, key는 설정 여부만 표시한다.
  const [dsBaseUrl, setDsBaseUrl] = React.useState("");
  const [dsKeyInput, setDsKeyInput] = React.useState("");
  const [dsKeySet, setDsKeySet] = React.useState(false);
  const [braveKeySet, setBraveKeySet] = React.useState(false);
  const [braveKeyInput, setBraveKeyInput] = React.useState("");
  const [tavilyKeySet, setTavilyKeySet] = React.useState(false);
  const [tavilyKeyInput, setTavilyKeyInput] = React.useState("");
  const [savingTavilyKey, setSavingTavilyKey] = React.useState(false);
  const [proxyInput, setProxyInput] = React.useState("");
  const [savingProxy, setSavingProxy] = React.useState(false);
  const [globalProxyInput, setGlobalProxyInput] = React.useState("");
  const [savedGlobalProxy, setSavedGlobalProxy] = React.useState(""); // #33: 상태 안내는 초안이 아니라 저장된 값을 따른다
  const [artMaxCount, setArtMaxCount] = React.useState("");
  const [artMaxBytes, setArtMaxBytes] = React.useState("");
  const [savingArtifactQuota, setSavingArtifactQuota] = React.useState(false);
  const [savingGlobalProxy, setSavingGlobalProxy] = React.useState(false);
  const [testing, setTesting] = React.useState(false);
  const [loaded, setLoaded] = React.useState(false);
  // 설정 로드 실패 메시지(빈 문자열=정상); 실패 시 페이지 상단에 오류와 재시도 버튼 표시.
  const [loadError, setLoadError] = React.useState("");
  // 진단 패키지 내보내기
  const [diagDetail, setDiagDetail] = React.useState(false);
  const [exportingDiag, setExportingDiag] = React.useState(false);
  const [saving, setSaving] = React.useState(false);
  const [savingKey, setSavingKey] = React.useState(false);
  const [pyInterp, setPyInterp] = React.useState("");
  const [workers, setWorkers] = React.useState("3");
  const [savingWorkers, setSavingWorkers] = React.useState(false);
  // 작업 자동 마무리(v0.5.0).
  const [autoFinishEnabled, setAutoFinishEnabled] = React.useState(true);
  const [autoFinishIdle, setAutoFinishIdle] = React.useState("3");
  const [autoFinishMin, setAutoFinishMin] = React.useState("5");
  const [autoFinishCoverage, setAutoFinishCoverage] = React.useState("0");
  const [autoFinishMax, setAutoFinishMax] = React.useState("80");
  const [autopilotDefault, setAutopilotDefault] = React.useState(true);
  const [autopilotStall, setAutopilotStall] = React.useState("8");
  const [autopilotMaxExt, setAutopilotMaxExt] = React.useState("10");
  const [autopilotWaves, setAutopilotWaves] = React.useState("2");
  const [intentQueueLimit, setIntentQueueLimit] = React.useState("8");
  const [intentRequiresGate, setIntentRequiresGate] = React.useState(false);
  const [intentBudgetEnabled, setIntentBudgetEnabled] = React.useState(true);
  const [intentBudgetTokens, setIntentBudgetTokens] = React.useState("3000000");
  const [intentBudgetMinutes, setIntentBudgetMinutes] = React.useState("0");
  const [intentBudgetMode, setIntentBudgetMode] = React.useState("soft");
  const [savingIntentBudget, setSavingIntentBudget] = React.useState(false);
  // 작업 수준 예산(v0.4.101): 0=제한 없음. warn_pct에 도달하면 알리고 100%에서 마무리한다.
  const [taskBudgetTokens, setTaskBudgetTokens] = React.useState("0");
  const [taskBudgetUSD, setTaskBudgetUSD] = React.useState("0");
  const [taskBudgetMinutes, setTaskBudgetMinutes] = React.useState("0");
  const [taskBudgetWarnPct, setTaskBudgetWarnPct] = React.useState("80");
  const [savingTaskBudget, setSavingTaskBudget] = React.useState(false);
  const [savingAutoFinish, setSavingAutoFinish] = React.useState(false);
  // 콜드 노드 압축의 출력 예산과 실제 경과 시간 상한. 0=기본값 사용(65536 token / 20분).
  const [compactionTokens, setCompactionTokens] = React.useState("0");
  const [compactionTimeout, setCompactionTimeout] = React.useState("0");
  const [compactionMembers, setCompactionMembers] = React.useState("0");
  const [savingCompaction, setSavingCompaction] = React.useState(false);
  // B10: 압축기에 고정할 LLM 설정. "0"=플래너를 따름(기존 동작). 선택지는 LLM 설정 목록에서 오며,
  // 로드에 실패해도 페이지를 막지 않고 「플래너를 따름」 한 항목만 표시한다.
  const [compactorProfile, setCompactorProfile] = React.useState("0");
  const [llmProfileOpts, setLlmProfileOpts] = React.useState<{ id: string; name: string }[]>([]);
  // 작업 제약 주입 범위(기본은 모두 켜짐).
  const [injectPlanner, setInjectPlanner] = React.useState(true);
  const [injectWorker, setInjectWorker] = React.useState(true);
  // 실험 기능: noa 컨텍스트 압축(기본 꺼짐).
  const [noaCompaction, setNoaCompaction] = React.useState(false);
  // 순수 프런트엔드 환경설정: /api/settings를 거치지 않고 localStorage를 직접 읽고 쓴다.
  const sendMode = useChatSendMode();

  const apply = React.useCallback((s: Settings) => {
    setTrafficCapture(!!s.traffic_capture);
    setTrafficMode(s.traffic_mode ?? (s.traffic_capture ? "full" : "off"));
    setRetentionCfg({
      evidenceHours: s.traffic_evidence_window_hours ?? 24,
      evidenceMaxGB: s.traffic_evidence_max_gb ?? 2,
      llmKeepDays: s.storage_llm_keep_days ?? 0,
      llmMaxRows: s.storage_llm_max_rows ?? 0,
    });
    setAgentTrafficBinding(!!s.agent_traffic_binding);
    setWebSearch(!!s.web_search_enabled);
    setBackend(s.web_search_backend || "ddgs");
    setBraveKeySet(!!s.brave_key_set);
    setTavilyKeySet(!!s.tavily_key_set);
    setDsBaseUrl(s.web_search_base_url ?? "");
    setScopeAutoApprove(s.scope_auto_approve || "all");
    setDsKeySet(!!s.web_search_api_key_set);
    setProxyInput(s.web_search_proxy ?? "");
    setGlobalProxyInput(s.global_proxy ?? "");
    setSavedGlobalProxy(s.global_proxy ?? "");
    setArtMaxCount(String(s.artifact_max_count ?? ""));
    setArtMaxBytes(String(Math.round((s.artifact_max_bytes ?? 0) / (1024 * 1024)) || ""));
    setPyInterp(s.python_interpreter ?? "");
    setWorkers(String(s.workers ?? 3));
    setCompactionTokens(String(s.compaction_max_tokens ?? 0));
    setCompactionTimeout(String(s.compaction_timeout_seconds ?? 0));
    setCompactionMembers(String(s.compaction_max_members ?? 0));
    setCompactorProfile(String(s.compactor_profile_id ?? 0));
    setInjectPlanner(s.constraints_inject_planner !== false);
    setInjectWorker(s.constraints_inject_worker !== false);
    setNoaCompaction(!!s.noa_compaction);
    setAutoFinishEnabled(s.auto_finish_enabled !== false);
    setAutoFinishIdle(String(s.auto_finish_idle_rounds ?? 3));
    setAutoFinishMin(String(s.auto_finish_min_rounds ?? 5));
    setAutoFinishCoverage(String(s.auto_finish_coverage_pct ?? 0));
    setAutoFinishMax(String(s.auto_finish_max_rounds ?? 80));
    setAutopilotDefault(s.autopilot_default !== false);
    setAutopilotStall(String(s.autopilot_stall_minutes ?? 8));
    setAutopilotMaxExt(String(s.autopilot_max_extensions ?? 10));
    setAutopilotWaves(String(s.autopilot_extend_waves ?? 2));
    setIntentQueueLimit(String(s.intent_queue_limit ?? 8));
    setIntentRequiresGate(!!s.intent_requires_gate);
    setIntentBudgetEnabled(s.intent_budget_enabled !== false);
    setIntentBudgetTokens(String(s.intent_budget_tokens ?? 3000000));
    setIntentBudgetMinutes(String(s.intent_budget_minutes ?? 0));
    setIntentBudgetMode(s.intent_budget_mode === "hard" ? "hard" : "soft");
    setTaskBudgetTokens(String(s.task_budget_tokens ?? 0));
    setTaskBudgetUSD(String(s.task_budget_usd ?? 0));
    setTaskBudgetMinutes(String(s.task_budget_minutes ?? 0));
    setTaskBudgetWarnPct(String(s.task_budget_warn_pct ?? 80));
  }, []);

  const saveWorkers = () => {
    const n = Number(workers);
    if (!Number.isInteger(n) || n <= 0) {
      toast.error(tfNow("settings.i170", "동시 수는 0보다 큰 정수여야 합니다"));
      return;
    }
    setSavingWorkers(true);
    api
      .setSettings({ workers: n })
      .then((s) => {
        apply(s);
        toast.success(tfNow("settings.i171", "동시 worker agent 수 저장됨(이후 시작 작업에 적용)"));
      })
      .catch((e) => toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message })))
      .finally(() => setSavingWorkers(false));
  };

  const saveAutoFinish = () => {
    const idle = Number(autoFinishIdle);
    const min = Number(autoFinishMin);
    const cov = Number(autoFinishCoverage);
    const max = Number(autoFinishMax);
    if (!Number.isInteger(idle) || idle < 2 || idle > 20) {
      toast.error(tfNow("settings.i172", "연속 신규 없음 라운드는 2–20이어야 합니다"));
      return;
    }
    if (!Number.isInteger(min) || min < 1 || min > 50) {
      toast.error(tfNow("settings.i173", "최소 계획 라운드는 1–50이어야 합니다"));
      return;
    }
    if (!Number.isInteger(cov) || cov < 0 || cov > 100) {
      toast.error(tfNow("settings.i174", "커버리지 임계값은 0–100(0 = 끄기)"));
      return;
    }
    if (!Number.isInteger(max) || max < 0 || max > 500) {
      toast.error(tfNow("settings.i175", "최대 계획 라운드는 0–500(0 = 무제한)"));
      return;
    }
    // 자율 진행 + 디스패치 조절을 같은 카드에서 검증한다(v0.4.68에서 이관한 매개변수의 백엔드 구간)
    const stall = Number(autopilotStall);
    const maxExt = Number(autopilotMaxExt);
    const waves = Number(autopilotWaves);
    const queueLimit = Number(intentQueueLimit);
    if (!Number.isInteger(stall) || stall < 3 || stall > 120) {
      toast.error("정체 판정 창은 3–120분 사이여야 합니다");
      return;
    }
    if (!Number.isInteger(maxExt) || maxExt < 0 || maxExt > 10) {
      toast.error("deadline 연장 상한은 0–10 사이여야 합니다");
      return;
    }
    if (!Number.isInteger(waves) || waves < 0 || waves > 10) {
      toast.error("추가 라운드 횟수는 0–10 사이여야 합니다");
      return;
    }
    if (!Number.isInteger(queueLimit) || queueLimit < 0 || queueLimit > 200) {
      toast.error("인텐트 대기열 상한은 0–200 사이여야 합니다(0 = 제한 끔)");
      return;
    }
    setSavingAutoFinish(true);
    api
      .setSettings({
        auto_finish_enabled: autoFinishEnabled,
        auto_finish_idle_rounds: idle,
        auto_finish_min_rounds: min,
        auto_finish_coverage_pct: cov,
        auto_finish_max_rounds: max,
        autopilot_default: autopilotDefault,
        autopilot_stall_minutes: stall,
        autopilot_max_extensions: maxExt,
        autopilot_extend_waves: waves,
        intent_queue_limit: queueLimit,
        intent_requires_gate: intentRequiresGate,
      })
      .then((s) => {
        apply(s);
		toast.success(tfNow("settings.autopilotSaveOk", "자동 마무리 / 자율 진행 설정을 저장했습니다(다음 계획 라운드부터 적용)"));
      })
      .catch((e) => toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message })))
      .finally(() => setSavingAutoFinish(false));
  };

  const saveIntentBudget = () => {
    const tokens = Number(intentBudgetTokens);
    if (!Number.isInteger(tokens) || tokens < 500000 || tokens > 20000000) {
      toast.error(tfNow("settings.i177", "인텐트 token 예산은 500000–20000000이어야 합니다"));
      return;
    }
    const mins = Number(intentBudgetMinutes);
    if (!Number.isInteger(mins) || mins < 0 || mins > 240) {
      toast.error(tfNow("settings.i178", "월클럭 예산은 0–240분(0 = 끄기)"));
      return;
    }
    if (intentBudgetMode !== "soft" && intentBudgetMode !== "hard") {
      toast.error(tfNow("settings.i179", "예산 모드는 soft / hard만 지원"));
      return;
    }
    setSavingIntentBudget(true);
    api
      .setSettings({
        intent_budget_enabled: intentBudgetEnabled,
        intent_budget_tokens: tokens,
        intent_budget_minutes: mins,
        intent_budget_mode: intentBudgetMode,
      })
      .then((s) => {
        apply(s);
        toast.success(tfNow("settings.i180", "인텐트 예산 저장됨(이후 시작 인텐트에 적용)"));
      })
      .catch((e) => toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message })))
      .finally(() => setSavingIntentBudget(false));
  };

  const saveTaskBudget = () => {
    const tokens = Number(taskBudgetTokens);
    if (!Number.isInteger(tokens) || (tokens !== 0 && (tokens < 100000 || tokens > 2000000000))) {
      toast.error(tfNow("settings.i181", "작업 token 예산은 0(무제한) 또는 100000–2000000000"));
      return;
    }
    const usd = Number(taskBudgetUSD);
    if (!Number.isFinite(usd) || usd < 0 || usd > 1000000) {
      toast.error(tfNow("settings.i182", "작업 USD 예산은 0–1000000(0 = 무제한)"));
      return;
    }
    const mins = Number(taskBudgetMinutes);
    if (!Number.isInteger(mins) || mins < 0 || mins > 10080) {
      toast.error(tfNow("settings.i183", "작업 월클럭 예산은 0–10080분(0 = 무제한)"));
      return;
    }
    const warn = Number(taskBudgetWarnPct);
    if (!Number.isInteger(warn) || warn < 50 || warn > 95) {
      toast.error(tfNow("settings.i184", "경고 임계값은 50–95(%)"));
      return;
    }
    setSavingTaskBudget(true);
    api
      .setSettings({
        task_budget_tokens: tokens,
        task_budget_usd: usd,
        task_budget_minutes: mins,
        task_budget_warn_pct: warn,
      })
      .then((s) => {
        apply(s);
        toast.success(tfNow("settings.i185", "작업 수준 예산 저장됨(각 계획 라운드 전에 확인)"));
      })
      .catch((e) => toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message })))
      .finally(() => setSavingTaskBudget(false));
  };

  const saveCompaction = () => {
    const t = Number(compactionTokens);
    const to = Number(compactionTimeout);
    const m = Number(compactionMembers);
    if (!Number.isInteger(t) || t < 0) {
      toast.error(tfNow("settings.i186", "출력 예산은 0 이상의 정수(0 = 기본값)"));
      return;
    }
    if (!Number.isInteger(to) || to < 0) {
      toast.error(tfNow("settings.i187", "타임아웃은 0 이상의 정수 초(0 = 기본값)"));
      return;
    }
    if (!Number.isInteger(m) || m < 0) {
      toast.error(tfNow("settings.i188", "블록당 노드 수는 0 이상의 정수(0 = 기본값)"));
      return;
    }
    setSavingCompaction(true);
    api
      .setSettings({
        compaction_max_tokens: t,
        compaction_timeout_seconds: to,
        compaction_max_members: m,
      })
      .then((s) => {
        apply(s);
        toast.success(tfNow("settings.i189", "압축 파라미터 저장됨(이후 시작 작업에 적용)"));
      })
      .catch((e) => toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message })))
      .finally(() => setSavingCompaction(false));
  };

  const savePython = () => {
    setSaving(true);
    api
      .setSettings({ python_interpreter: pyInterp.trim() })
      .then((s) => {
        apply(s);
        toast.success(tfNow("settings.i190", "Python 인터프리터 구성 저장됨"));
      })
      .catch((e) => toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message })))
      .finally(() => setSaving(false));
  };
  const detectPython = () => {
    setSaving(true);
    api
      .detectPython()
      .then((r) => setPyInterp(r.python_interpreter))
      .catch((e) => {
        toast.error(tf("settings.pythonDetectFailed", "탐지 실패: {message}", { message: (e as Error).message }));
      })
      .finally(() => setSaving(false));
  };

  React.useEffect(() => {
    api
      .settings()
      .then(apply)
      // 엔지니어링 리뷰 N-FE-2: 기존에는 메인 로드 실패를 조용히 무시해 폼에 기본값이 표시되고, 사용자가
      // 기본값을 현재 상태로 오인해 덮어쓸 위험이 있었음. 명시적 오류 상태 + 재시도 제공.
      .catch((e) => {
        setLoadError((e as Error).message);
      })
      .finally(() => setLoaded(true));
    // B10: 압축기 모델 드롭다운에는 설정 목록이 필요하다. best-effort라 실패해도 선택지 몇 개가 줄어들 뿐이다.
    api
      .llmProfiles()
      .then((ps) => setLlmProfileOpts(ps.map((p) => ({ id: p.id, name: p.name }))))
      .catch(() => setLlmProfileOpts([]));
  }, [apply]);

  const changeTrafficMode = (mode: "off" | "evidence" | "full") => {
    const prev = trafficMode;
    setTrafficMode(mode); // optimistic
    setTrafficCapture(mode !== "off");
    setSaving(true);
    api
      .setSettings({ traffic_mode: mode })
      .then(apply)
      .catch(() => {
        setTrafficMode(prev);
        setTrafficCapture(prev !== "off");
      })
      .finally(() => setSaving(false));
  };

  const saveRetention = () => {
    const c = retentionCfg;
    if (!Number.isInteger(c.evidenceHours) || c.evidenceHours < 0 || c.evidenceHours > 8760) {
      toast.error(tfNow("settings.i191", "증거 모드 보존은 0–8760시간(0 = 시간 기반 정리 없음)"));
      return;
    }
    if (!Number.isInteger(c.evidenceMaxGB) || c.evidenceMaxGB < 0 || c.evidenceMaxGB > 4096) {
      toast.error(tfNow("settings.i192", "증거 모드 용량 상한은 0–4096 GB(0 = 무제한)"));
      return;
    }
    if (!Number.isInteger(c.llmKeepDays) || c.llmKeepDays < 0 || c.llmKeepDays > 3650) {
      toast.error(tfNow("settings.i193", "LLM 감사 보존은 0–3650일(0 = 끄기)"));
      return;
    }
    if (!Number.isInteger(c.llmMaxRows) || c.llmMaxRows < 0 || c.llmMaxRows > 10000000) {
      toast.error(tfNow("settings.i194", "LLM 감사 행수 상한은 0–10000000(0 = 무제한)"));
      return;
    }
    setSavingRetention(true);
    api
      .setSettings({
        traffic_evidence_window_hours: c.evidenceHours,
        traffic_evidence_max_gb: c.evidenceMaxGB,
        storage_llm_keep_days: c.llmKeepDays,
        storage_llm_max_rows: c.llmMaxRows,
      })
      .then((s) => {
        apply(s);
        toast.success(tfNow("settings.i195", "보존 정책 저장됨(백그라운드 순찰이 실행, 즉시 삭제 안 함)"));
      })
      .catch((e) => toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message })))
      .finally(() => setSavingRetention(false));
  };

  const toggleInjectPlanner = (v: boolean) => {
    setInjectPlanner(v); // optimistic
    api
      .setSettings({ constraints_inject_planner: v })
      .then(apply)
      .catch(() => setInjectPlanner(!v)); // revert on failure
  };

  const toggleAgentTrafficBinding = (v: boolean) => {
    setAgentTrafficBinding(v);
    setSaving(true);
    api
      .setSettings({ agent_traffic_binding: v })
      .then((s) => {
        apply(s);
        toast.success(
          v ? tfNow("settings.i196", "Agent 자동 트래픽 바인딩 활성화됨") : tfNow("settings.i197", "Agent 자동 트래픽 바인딩 비활성화됨"),
        );
      })
      .catch((e) => {
        setAgentTrafficBinding(!v);
        toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message }));
      })
      .finally(() => setSaving(false));
  };

  const toggleInjectWorker = (v: boolean) => {
    setInjectWorker(v); // optimistic
    api
      .setSettings({ constraints_inject_worker: v })
      .then(apply)
      .catch(() => setInjectWorker(!v)); // revert on failure
  };

  const toggleNoaCompaction = (v: boolean) => {
    setNoaCompaction(v); // optimistic
    api
      .setSettings({ noa_compaction: v })
      .then((s) => {
        apply(s);
        toast.success(
          v
            ? tfNow("settings.i198", "noa 컨텍스트 압축 활성화됨(이후 시작 실행에 적용)")
            : tfNow("settings.i199", "noa 컨텍스트 압축 비활성화됨(내장 압축 복원)"),
        );
      })
      .catch((e) => {
        setNoaCompaction(!v); // revert on failure
        toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message }));
      });
  };

  // B10: 압축기에 고정할 설정. onValueChange 즉시 저장한다(낙관적 갱신). 이후 시작하는 작업과
  // 실행 중인 작업의 다음 회차부터 적용되며, 백엔드는 저장할 때 작업의 agent 집합을 다시 만든다.
  const saveCompactorProfile = (v: string) => {
    const prev = compactorProfile;
    setCompactorProfile(v);
    api
      .setSettings({ compactor_profile_id: Number(v) })
      .then((s) => {
        apply(s);
        toast.success(
          Number(v) > 0
            ? tfNow("settings.i200", "압축기 모델 저장됨(이후 시작 작업에 적용)")
            : tfNow("settings.i201", "압축기를 플래너 따르기로 복원"),
        );
      })
      .catch((e) => {
        setCompactorProfile(prev); // revert on failure
        toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message }));
      });
  };

  // Persist a web-search patch (enable and/or backend). Optimistic with refetch.
  const saveWebSearch = (patch: Partial<Settings>) => {
    setSaving(true);
    api
      .setSettings(patch)
      .then((s) => {
        apply(s);
        toast.success(tfNow("settings.i202", "웹 검색 구성 저장됨"));
      })
      .catch((e) => {
        toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message }));
        api
          .settings()
          .then(apply)
          .catch(() => undefined);
      })
      .finally(() => setSaving(false));
  };

  const saveScopeAutoApprove = (v: string) => {
    const prev = scopeAutoApprove;
    setScopeAutoApprove(v);
    api
      .setSettings({ scope_auto_approve: v })
      .then((s) => {
        apply(s);
        toast.success(
          v === "all"
            ? tfNow("settings.i203", "Agent 범위 신청을 전부 자동 승인(위험 범위 검사는 유지)")
            : v === "covered"
              ? tfNow("settings.i204", "승인된 소속 범위에 맞을 때만 자동 승인")
              : tfNow("settings.i205", "수동 승인으로 전환: Agent 신청은 pending으로 — 작업 페이지에서 건별 승인"),
        );
      })
      .catch((e) => {
        setScopeAutoApprove(prev);
        toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message }));
      });
  };

  // DeepSeek 독립 검색 자격 증명(네이티브 /v1/tools/search 인터페이스): brave/tavily와 같은
  // 「비워 두면 유지, 입력하면 덮어쓰기」 방식. base_url은 백엔드와 같은 정규화 미리보기를 한 뒤 저장한다.
  const saveDsCreds = () => {
    const patch: Partial<Settings> = { web_search_base_url: dsBaseUrl.trim() };
    if (dsKeyInput.trim() !== "") patch.web_search_api_key = dsKeyInput.trim();
    setSaving(true);
    api
      .setSettings(patch)
      .then((s) => {
        apply(s);
        setDsKeyInput("");
        toast.success(tfNow("settings.i206", "DeepSeek 검색 자격 증명 저장됨"));
      })
      .catch((e) => {
        toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message }));
        api
          .settings()
          .then(apply)
          .catch(() => undefined);
      })
      .finally(() => setSaving(false));
  };

  // 백엔드 parseDeepSeekBase와 같은 규칙: 도메인만 있으면 https를 붙이고, 루트 주소 / /v1 / 전체 엔드포인트 / 옛
  // anthropic 주소를 모두 최종 요청 엔드포인트로 정규화하여 표시한다.
  const dsEndpointPreview = (() => {
    let b = dsBaseUrl.trim();
    if (b === "") return "https://api.deepseek.com/v1/tools/search";
    if (!b.includes("://")) b = "https://" + b;
    b = b.replace(/\/+$/, "");
    if (/\/chat\/completions$|\/messages$/.test(b)) {
      return b.replace(/\/chat\/completions$|\/messages$/, "/tools/search");
    }
    if (/\/v\d+$/.test(b)) return b + "/tools/search";
    if (/\/v\d+\/tools\/search$/.test(b)) return b;
    return b + "/v1/tools/search";
  })();

  const saveBraveKey = () => {
    setSavingKey(true);
    api
      .setSettings({ brave_search_api_key: braveKeyInput })
      .then((s) => {
        apply(s);
        setBraveKeyInput("");
        toast.success(tfNow("settings.i207", "Brave API 키 저장됨"));
      })
      .catch((e) => toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message })))
      .finally(() => setSavingKey(false));
  };

  const saveTavilyKey = () => {
    setSavingTavilyKey(true);
    api
      .setSettings({ tavily_search_api_key: tavilyKeyInput })
      .then((s) => {
        apply(s);
        setTavilyKeyInput("");
        toast.success(tfNow("settings.i208", "Tavily API 키 저장됨"));
      })
      .catch((e) => toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message })))
      .finally(() => setSavingTavilyKey(false));
  };

  const saveProxy = () => {
    setSavingProxy(true);
    api
      .setSettings({ web_search_proxy: proxyInput.trim() })
      .then((s) => {
        apply(s);
        toast.success(
          proxyInput.trim()
            ? tfNow("settings.i209", "egress 프록시 저장됨")
            : tfNow("settings.i210", "egress 프록시 삭제됨(직접 연결)"),
        );
      })
      .catch((e) => toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message })))
      .finally(() => setSavingProxy(false));
  };

  const saveGlobalProxy = () => {
    setSavingGlobalProxy(true);
    api
      .setSettings({ global_proxy: globalProxyInput.trim() })
      .then((s) => {
        apply(s);
        toast.success(
          globalProxyInput.trim()
            ? tfNow("settings.i211", "전역 프록시 저장됨")
            : tfNow("settings.i212", "전역 프록시 삭제됨(직접 연결)"),
        );
      })
      .catch((e) => toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message })))
      .finally(() => setSavingGlobalProxy(false));
  };

  // #45/#50: 증거 첨부 한도(빈 값=기본값 300건 / 500MB로 복원).
  const saveArtifactQuota = () => {
    const cnt = parseInt(artMaxCount, 10);
    const mb = parseInt(artMaxBytes, 10);
    setSavingArtifactQuota(true);
    api
      .setSettings({
        artifact_max_count: Number.isFinite(cnt) && cnt > 0 ? cnt : 0,
        artifact_max_bytes: Number.isFinite(mb) && mb > 0 ? mb * 1024 * 1024 : 0,
      })
      .then((st) => {
        apply(st);
        toast.success(tfNow("settings.i213", "증거 첨부 한도 저장됨"));
      })
      .catch((e) => toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message })))
      .finally(() => setSavingArtifactQuota(false));
  };

  // Run a real "test" search ("test") against the CURRENT form values (backend +
  // proxy + entered key), falling back to saved values server-side. Toasts result.
  const runTest = () => {
    setTesting(true);
    api
      .testWebSearch({
        web_search_backend: backend,
        web_search_proxy: proxyInput.trim(),
        brave_search_api_key: braveKeyInput,
        tavily_search_api_key: tavilyKeyInput,
        web_search_base_url: dsBaseUrl.trim(),
        web_search_api_key: dsKeyInput.trim(),
      })
      .then((r) => {
        if (r.ok)
          toast.success(
            tfNow("settings.i214", "검색 테스트 성공 · {backend}이(가) {count}개 결과 반환", {
              backend: r.backend,
              count: r.count,
            }),
          );
        else
          toast.error(
            tfNow("settings.i215", "검색 테스트 실패: {error}", { error: r.error || tfNow("llm.i263", "알 수 없는 오류") }),
          );
      })
      .catch((e) => toast.error(tfNow("settings.i216", "검색 테스트 실패: {message}", { message: (e as Error).message })))
      .finally(() => setTesting(false));
  };

  // brave-free selected but no key stored and none being entered → tool stays off.
  const braveNeedsKey = webSearch && backend === "brave-free" && !braveKeySet;

  async function exportDiagnostics() {
    if (exportingDiag) return;
    setExportingDiag(true);
    try {
      await api.exportDiagnostics({ detail: diagDetail });
      toast.success(tfNow("settings.i217", "진단 번들 다운로드 시작됨"));
    } catch (e) {
      toast.error(tfNow("findings.i031", "내보내기 실패: {message}", { message: (e as Error).message }));
    } finally {
      setExportingDiag(false);
    }
  }

  return (
    <div className="flex flex-1 flex-col gap-4 md:gap-6">
      <PageHeader eyebrow={t("settings.eyebrow")} title={t("settings.title")} description={t("settings.description")} />

      {/* 메인 설정 로드 실패 시 기본값이 현재 상태로 오인되어 덮어쓰이지 않도록 명시적 오류/재시도 표시 */}
      {loadError !== "" && (
        <div
          role="alert"
          className="flex flex-wrap items-center gap-x-3 gap-y-2 rounded-md border border-destructive/40 bg-destructive/10 px-3 py-2 text-sm"
        >
          <span className="text-destructive">
            {tf("settings.loadFailed", "설정을 불러오지 못해 현재 기본값을 표시 중입니다: {message}", { message: loadError })}
          </span>
          <Button
            size="sm"
            variant="outline"
            onClick={() => {
              setLoadError("");
              api
                .settings()
                .then(apply)
                .catch((e) => setLoadError((e as Error).message))
                .finally(() => setLoaded(true));
            }}
          >
            {tf("common.retry", "다시 시도")}
          </Button>
        </div>
      )}

      {/* 2열 그리드 + 구역 제목(내부 버전 참고): 카드를 의미별로 묶고 같은 행은 높이를 맞춘다.
          구역 제목 자체가 col-span-2 그리드 항목이므로 항상 새 구역의 행 맨 앞에 온다. */}
      {/* A2 구역화: 상단 고정 도구 행(고급 설정 스위치 + 구역 앵커 내비게이션). 구역 의미는 내부 버전에 맞추고 카드는 모두 유지한다. */}
      <div className="sticky top-[calc(var(--statusbar-h)+var(--console-topbar))] z-10 flex flex-wrap items-center gap-x-4 gap-y-2 rounded-xl bg-card px-4 py-2.5 ring-1 ring-foreground/10 shadow-xs">
        <div className="flex items-center gap-2">
          <Switch id="show-advanced" checked={showAdvanced} onCheckedChange={setShowAdvanced} />
          <Label htmlFor="show-advanced" className="font-normal text-muted-foreground text-sm">
            {t("settings.showAdvanced")}
          </Label>
        </div>
        <nav className="flex min-w-0 flex-1 items-center gap-1 overflow-x-auto">
          {SETTING_SECTIONS.map((sec) => (
            <a
              key={sec.id}
              href={`#${sec.id}`}
              className="whitespace-nowrap rounded-md px-2 py-1 text-xs text-muted-foreground hover:bg-muted hover:text-foreground"
            >
              {t(sec.title)}
            </a>
          ))}
        </nav>
      </div>
      <div className="space-y-10">
        <section id="version" className="scroll-mt-24 space-y-4">
          <h2 className="text-xs font-semibold uppercase tracking-wider text-muted-foreground">
            {t("settings.section.version")}
          </h2>
          <div className="grid grid-cols-1 items-stretch gap-4 md:gap-6 lg:grid-cols-2 [&_[data-slot=card]]:h-full [&_[data-slot=card-content]]:flex-1">
            <div className="order-2 lg:col-span-2 [&_[data-slot=card]]:h-full">
              <UpdateCard />
            </div>
          </div>
        </section>
        <section id="uilang" className="scroll-mt-24 space-y-4">
          <h2 className="text-xs font-semibold uppercase tracking-wider text-muted-foreground">
            {t("settings.section.uilang")}
          </h2>
          <div className="grid grid-cols-1 items-stretch gap-4 md:gap-6 lg:grid-cols-2 [&_[data-slot=card]]:h-full [&_[data-slot=card-content]]:flex-1">
            <div className="order-13 lg:col-span-2 [&_[data-slot=card]]:h-full">
              <LanguageCard />
            </div>

          </div>
        </section>
        <section id="network" className="scroll-mt-24 space-y-4">
          <h2 className="text-xs font-semibold uppercase tracking-wider text-muted-foreground">
            {t("settings.section.network")}
          </h2>
          <div className="grid grid-cols-1 items-stretch gap-4 md:gap-6 lg:grid-cols-2 [&_[data-slot=card]]:h-full [&_[data-slot=card-content]]:flex-1">
            <Card className="order-13">
              <CardHeader>
                <CardTitle className="flex items-center gap-2 text-base">
                  <RadioTowerIcon className="size-4" />
                  {tfNow("dashboard.trafficCapture", "트래픽 캡처")}
                </CardTitle>
                <CardDescription>
                  {tfNow("settings.i339", "3단계:")}<b>{tfNow("settings.i218", "완전히 끄기")}</b>
                  {tfNow("settings.i219", "(기본) 기록하지 않고 프록시 주입도 안 함;")}
                  <b>{tfNow("settings.i220", "증거 관련만")}</b>{tfNow("settings.i340", "정상적으로 캡처하되 취약점/증거와 관련된 트래픽만 오랫동안 보관하고 나머지는 자동으로 짧은 기간 내에 정리됩니다.")}<b>{tfNow("settings.i221", "전량 저장")}</b>{tfNow("settings.i341", "\"시스템 유지관리 → 트래픽 유지\" 일수에 따라 저장합니다. 전환이 적용된 후 즉시 에이전트를 다시 구축합니다.")}
                </CardDescription>
              </CardHeader>
              <CardContent className="flex flex-wrap items-center justify-between gap-4">
                <Label htmlFor="traffic-mode" className="font-normal text-muted-foreground text-sm">
                  {trafficMode === "off"
                    ? tfNow("settings.i222", "꺼짐 · 기록·프록시 주입 없음")
                    : trafficMode === "evidence"
                      ? tfNow("settings.i223", "증거 관련만 · 증거 미바인딩 트래픽은 짧은 창으로 정리")
                      : tfNow("settings.i224", "전량 저장 · 보존 정책으로 정리")}
                </Label>
                <Select
                  value={trafficMode}
                  onValueChange={(v) => changeTrafficMode(v as "off" | "evidence" | "full")}
                  disabled={!loaded || saving}
                >
                  <SelectTrigger id="traffic-mode" className="w-44">

                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="off">{tfNow("settings.i218", "완전히 끄기")}</SelectItem>
                    <SelectItem value="evidence">{tfNow("settings.i220", "증거 관련만")}</SelectItem>
                    <SelectItem value="full">{tfNow("settings.i221", "전량 저장")}</SelectItem>
                  </SelectContent>
                </Select>
              </CardContent>
            </Card>
            <Card className="order-14">
              <CardHeader>
                <CardTitle className="flex items-center gap-2 text-base">
                  <RadioTowerIcon className="size-4" />
                  {tfNow("settings.i342", "에이전트가 자동으로 트래픽을 바인딩합니다.")}
                </CardTitle>
                <CardDescription id="agent-traffic-binding-description">
                  {tfNow("settings.i343", "기본적으로 꺼져 있습니다. 활성화되면 취약점이 데이터베이스에 로그인될 때 트리거되는 보고 에이전트가 기존 HTTP 요청/응답을 확인하고 해당 트래픽의 상관 관계를 확인한 다음 보고서를 작성합니다.")}
                  <b>{tfNow("settings.i225", "패킷 조회와 추가 도구 호출은 Token 사용량을 늘립니다.")}</b>
                  <br />
                  {tfNow("settings.i344", "TCP, 패킷 캡처 없음 또는 일치하는 트래픽 없음은 여전히 ​​정상적으로 보고될 수 있습니다. 이 스위치는 트래픽 캡처, 수동 바인딩 및 저장된 증거 보기에 영향을 주지 않습니다. 이는 다음 에이전트 라운드부터 적용됩니다. 새로운 자동 바인딩은 종료 후 즉시 거부됩니다.")}
                </CardDescription>
              </CardHeader>
              <CardContent className="flex items-center justify-between gap-4">
                <Label htmlFor="agent-traffic-binding" className="font-normal text-muted-foreground text-sm">
                  {agentTrafficBinding
                    ? tfNow("settings.i226", "켜짐 · Token 사용량 증가")
                    : tfNow("settings.i227", "꺼짐 · 수동 바인딩 가능")}
                </Label>
                <Switch
                  id="agent-traffic-binding"
                  aria-describedby="agent-traffic-binding-description"
                  checked={agentTrafficBinding}
                  disabled={!loaded || saving}
                  onCheckedChange={toggleAgentTrafficBinding}
                />
              </CardContent>
            </Card>
            <Card className="order-15">
              <CardHeader>
                <CardTitle className="flex items-center gap-2 text-base">
                  <RadioTowerIcon className="size-4" />
                  {tfNow("shell.egress.global", "글로벌 프록시")}
                </CardTitle>
                <CardDescription>
                  {tfNow("settings.i345", "모든 에이전트의")}<b>{tfNow("settings.i228", "대상 트래픽")}</b>
                  {tfNow("settings.i229", "이 프록시로 외부 통신(소스 IP 숨김 / 점프). 지원")} <b>http / https / socks5</b>
                  {tfNow("settings.i346", ", 가져올 수 있습니다")} <code>user:pass</code> {tfNow("settings.i347", "인증. 비워두세요 = 직접 연결됩니다.")}
                  <br />
                  {tfNow("common.on", "켜짐")}<b>{tfNow("ov.capture", "트래픽 캡처")}</b>
                  {tfNow("settings.i230", "일 때, 기록 프록시의")}
                  <b>{tfNow("settings.i231", "업스트림")}</b>{tfNow("settings.i348", "(모든 트래픽은 여전히 ​​데이터베이스로 삭제된 다음 이 에이전트를 통해 네트워크 밖으로 나갑니다.) 캡처가 꺼지면 에이전트의 bash/WebFetch가 네트워크에서 직접 삽입됩니다. 네트워크 검색 에이전트 및 LLM 에이전트로부터 독립적입니다. 프로그램 업데이트 확인 및 다운로드를 위해서는 호스트 환경에 '설치된 에이전트'를 먼저 사용하며, 글로벌 에이전트는 설정되지 않은 경우에만 사용됩니다.")}
                  <br />
                  <b>{tfNow("tasks.i035", "힌트")}</b>
                  {tfNow("settings.i232", ": socks5는")}
                  <b>{tfNow("settings.i233", "캡처 꺼짐")}</b>
                  {tfNow("settings.i234", "일 때 각 CLI 도구의")} <code>ALL_PROXY</code> {tfNow("settings.i349", "지원(curl을 사용할 수 있으며 일부 도구에서는 이를 무시할 수 있음) 양말5를 주로 사용하는 경우 트래픽 캡처를 활성화하는 것이 좋습니다. 이 경로는 MITM에서 개인적으로 다이얼되며 도구는 눈에 띄지 않고 안정적으로 적용됩니다.")}
                </CardDescription>
              </CardHeader>
              <CardContent className="flex flex-col gap-2">
                <Label htmlFor="global-proxy" className="font-normal text-muted-foreground text-sm">
                  {tfNow("settings.i350", "프록시 주소")}
                </Label>
                <div className="flex items-center gap-2">
                  <Input
                    id="global-proxy"
                    autoComplete="off"
                    placeholder={tfNow(
                      "settings.i235",
                      "socks5://user:pass@host:1080 또는 http://host:port(비우면 직접)",
                    )}
                    value={globalProxyInput}
                    disabled={!loaded || savingGlobalProxy}
                    onChange={(e) => setGlobalProxyInput(e.target.value)}
                  />
                  <Button type="button" onClick={saveGlobalProxy} disabled={!loaded || savingGlobalProxy}>
                    {tfNow("common.save", "저장")}
                  </Button>
                </div>
                <p className="text-muted-foreground text-xs">
                  {savedGlobalProxy.trim()
                    ? tfNow("settings.i236", "구성됨 · 모든 대상 트래픽이 이 프록시 경유")
                    : tfNow("settings.i237", "미구성 · 대상 트래픽 직접 연결")}
                  {globalProxyInput.trim() !== savedGlobalProxy.trim() && (
                    <span className="ml-2 rounded bg-amber-500/15 px-1.5 py-0.5 text-amber-600 dark:text-amber-400">
                      {tfNow("settings.i351", "저장되지 않은 변경사항이 있습니다. · 저장 후 적용됩니다.")}
                    </span>
                  )}
                </p>
              </CardContent>
            </Card>
            {showAdvanced && (
              <Card className="order-16">
                <CardHeader>
                  <CardTitle className="flex items-center gap-2 text-base">
                    <DatabaseIcon className="size-4" />
                    {tfNow("settings.i352", "보존 거버넌스")}
                  </CardTitle>
                  <CardDescription>
                    {tfNow("settings.i353", "증거 모드는 청소만 합니다.")}<b>{tfNow("settings.i238", "증거 미바인딩")}</b>
                    {tfNow("settings.i354", "교통의; 취약점/증거와 관련된 기록은 항상 유지됩니다. LLM 감사는 최대 일수/행 수(0=해제)를 기준으로 일괄적으로 정리됩니다. 정책은 백그라운드 순찰(6시간마다)에 의해 실행되며 저장 후 즉시 삭제되지 않습니다.")}
                  </CardDescription>
                </CardHeader>
                <CardContent className="flex flex-col gap-3">
                  <div className="grid grid-cols-2 gap-3">
                    <label className="flex flex-col gap-1 text-sm">
                      <span>{tfNow("settings.i239", "증거 모드 보존(시간)")}</span>
                      <Input
                        type="number"
                        min={0}
                        max={8760}
                        className="font-mono text-sm"
                        value={retentionCfg.evidenceHours}
                        disabled={!loaded || savingRetention}
                        onChange={(e) => setRetentionCfg({ ...retentionCfg, evidenceHours: Number(e.target.value) })}
                      />
                    </label>
                    <label className="flex flex-col gap-1 text-sm">
                      <span>{tfNow("settings.i240", "증거 모드 상한(GB, 0 = 무제한)")}</span>
                      <Input
                        type="number"
                        min={0}
                        max={4096}
                        className="font-mono text-sm"
                        value={retentionCfg.evidenceMaxGB}
                        disabled={!loaded || savingRetention}
                        onChange={(e) => setRetentionCfg({ ...retentionCfg, evidenceMaxGB: Number(e.target.value) })}
                      />
                    </label>
                    <label className="flex flex-col gap-1 text-sm">
                      <span>{tfNow("settings.i241", "LLM 감사 보존(일, 0 = 끄기)")}</span>
                      <Input
                        type="number"
                        min={0}
                        max={3650}
                        className="font-mono text-sm"
                        value={retentionCfg.llmKeepDays}
                        disabled={!loaded || savingRetention}
                        onChange={(e) => setRetentionCfg({ ...retentionCfg, llmKeepDays: Number(e.target.value) })}
                      />
                    </label>
                    <label className="flex flex-col gap-1 text-sm">
                      <span>{tfNow("settings.i242", "LLM 감사 행수 상한(0 = 무제한)")}</span>
                      <Input
                        type="number"
                        min={0}
                        max={10000000}
                        className="font-mono text-sm"
                        value={retentionCfg.llmMaxRows}
                        disabled={!loaded || savingRetention}
                        onChange={(e) => setRetentionCfg({ ...retentionCfg, llmMaxRows: Number(e.target.value) })}
                      />
                    </label>
                  </div>
                  <div>
                    <Button size="sm" onClick={saveRetention} disabled={!loaded || savingRetention}>
                      {savingRetention ? tfNow("common.saving", "저장 중…") : tfNow("settings.i243", "보존 정책 저장")}
                    </Button>
                  </div>
                </CardContent>
              </Card>
            )}
            {/* HTTPS와 인증서: 「네트워크 및 트래픽」과 같은 구역이며 두 열에 걸친다. */}
            <div className="order-17 lg:col-span-2">
              <TLSCard />
            </div>
          </div>
        </section>
        <section id="security" className="scroll-mt-24 space-y-4">
          <h2 className="text-xs font-semibold uppercase tracking-wider text-muted-foreground">
            {t("settings.section.security")}
          </h2>
          <div className="grid grid-cols-1 items-stretch gap-4 md:gap-6 lg:grid-cols-2 [&_[data-slot=card]]:h-full [&_[data-slot=card-content]]:flex-1">
            <div className="order-13b lg:col-span-2 [&_[data-slot=card]]:h-full">
              <MFACard />
            </div>
            <div className="order-14 lg:col-span-2 [&_[data-slot=card]]:h-full">
              <HostAllowlistCard />
            </div>
            <div className="order-15 lg:col-span-2 [&_[data-slot=card]]:h-full">
              <PathPrefixCard />
              <Card>
                <CardHeader>
                  <CardTitle className="flex items-center gap-2 text-base">
                    <ShieldCheckIcon className="size-4" />
                    {tfNow("settings.i355", "Agent 범위 적용 자동 승인")}
                  </CardTitle>
                  <CardDescription>
                    {tfNow("settings.i356", "Agent가 add_task_scope를 사용하여 권한 범위 확장을 신청할 때 승인 기준입니다. 위험 범위 확인은 항상 유효합니다. 공개 접미사, 지나치게 넓은 네트워크 세그먼트(0.0.0.0/0 등) 및 의심되는 작업 대상 철자 변형에 대한 응용 프로그램은 거부됩니다. Remove_task_scope를 사용하여 에이전트를 철회할 수 있습니다.")}<b>{tfNow("settings.i244", "직접 추가")}</b>
                    {tfNow("settings.i357", "운영자/가져오기/시스템-자동 라인의 범위는 보호됩니다.")}
                  </CardDescription>
                </CardHeader>
                <CardContent className="flex flex-col gap-3">
                  <div className="flex flex-col gap-2">
                    {[
                      [
                        "all",
                        tfNow("settings.i245", "Agent 자체 승인(전부 자동 승인, 기본)"),
                        tfNow("settings.i246", "신청 즉시 approved; SRC/버그바운티 등 Agent 자율 추진에 적합"),
                      ],
                      [
                        "covered",
                        tfNow("settings.i247", "승인된 소속에 맞을 때만 자동 승인"),
                        tfNow(
                          "settings.i248",
                          "후보가 작업/기업 승인 범위에 포함되거나 기업 자산이 등록된 경우만 승인, 나머지는 pending",
                        ),
                      ],
                      [
                        "off",
                        tfNow("settings.i249", "수동 승인(건별 승인)"),
                        tfNow(
                          "settings.i250",
                          "Agent 신청은 pending; 작업 페이지 「테스트 범위」 카드에서 건별 승인/거부 — 승인 전 연결 차단",
                        ),
                      ],
                    ].map(([v, label, desc]) => (
                      <label
                        key={v}
                        className="flex cursor-pointer items-start gap-3 rounded-md border border-border/60 p-3 text-sm"
                        data-checked={scopeAutoApprove === v}
                      >
                        <input
                          type="radio"
                          name="scope-auto-approve"
                          className="mt-0.5"
                          checked={scopeAutoApprove === v}
                          disabled={!loaded || saving}
                          onChange={() => saveScopeAutoApprove(v)}
                        />
                        <span>
                          <span className="font-medium">{label}</span>
                          <span className="block text-muted-foreground text-xs">{desc}</span>
                        </span>
                      </label>
                    ))}
                  </div>
                  <p className="text-muted-foreground text-xs">
                    {tfNow("settings.i358", "현재 구경:")}
                    {scopeAutoApprove === "all"
                      ? tfNow("settings.i251", "Agent 자체 승인")
                      : scopeAutoApprove === "covered"
                        ? tfNow("settings.i252", "소속 일치 시 승인")
                        : tfNow("settings.i253", "수동 승인")}
                    {tfNow("settings.i359", ". 정책이 확대되면 보류 중인 재고는 새 직경에 따라 자동으로 마감됩니다.")}
                  </p>
                </CardContent>
              </Card>
            </div>
          </div>
        </section>
        <section id="runtime" className="scroll-mt-24 space-y-4">
          <h2 className="text-xs font-semibold uppercase tracking-wider text-muted-foreground">
            {t("settings.section.runtime")}
          </h2>
          <div className="grid grid-cols-1 items-stretch gap-4 md:gap-6 lg:grid-cols-2 [&_[data-slot=card]]:h-full [&_[data-slot=card-content]]:flex-1">
            <Card className="order-22">
              <CardHeader>
                <CardTitle className="flex items-center gap-2 text-base">
                  <CpuIcon className="size-4" />
                  {tfNow("settings.i360", "작업 동시성 · 작업 에이전트 수")}
                </CardTitle>
                <CardDescription>
                  {tfNow("settings.i361", "작업당 동시에 실행할 워커 에이전트 수(기본값 3) 값이 클수록 동시 프로브 수가 많아지고 소비량이 많아집니다. 수정 후")}
                  <b>{tfNow("settings.i254", "이후 시작 작업에 적용")}</b>{tfNow("settings.i362", ", 실행 중인 작업은 영향을 받지 않습니다.")}
                </CardDescription>
              </CardHeader>
              <CardContent className="flex flex-col gap-3">
                <div className="flex items-center gap-2">
                  <Input
                    type="number"
                    min={1}
                    className="w-32 font-mono text-sm"
                    placeholder="3"
                    value={workers}
                    disabled={!loaded || savingWorkers}
                    onChange={(e) => setWorkers(e.target.value)}
                  />
                  <Button onClick={saveWorkers} disabled={!loaded || savingWorkers}>
                    {tfNow("common.save", "저장")}
                  </Button>
                </div>
              </CardContent>
            </Card>
            <Card className="order-23">
              <CardHeader>
                <CardTitle className="flex items-center gap-2 text-base">
                  <TimerResetIcon className="size-4" />
                  {tfNow("settings.i363", "작업이 자동으로 종료됩니다")}
                </CardTitle>
                <CardDescription>
                  {tfNow("settings.i364", "끝에 도달하면 종료됩니다.")}<b>{tfNow("settings.i255", "연속 N 라운드 신규 없음")}</b>
                  {tfNow("settings.i365", "(사실/조사결과/측정자산은 성장이 없으며, 실행할 의사도 없음),")}
                  <b>{tfNow("settings.i256", "커버리지 달성")}</b>
                  {tfNow("settings.i257", "(끌 수 있음), 또는 도달")}
                  <b>{tfNow("settings.i258", "최대 계획 라운드")}</b>{tfNow("settings.i366", "자동으로 종료됩니다. 목표는 달성(goal_met)되었다고 플래너가 판단하고, 실행할 의사가 없으면 바로 종료됩니다. 결말이 통일됐네")} <code>done</code>{tfNow("settings.i367", ", 이유는 활동 스트림에 기록됩니다. 일시 중지/대기열에 있는 작업은 결정되지 않습니다.")}
                </CardDescription>
              </CardHeader>
              <CardContent className="flex flex-col gap-4">
                <div className="flex items-center justify-between gap-4 rounded-lg border px-3 py-2">
                  <div className="flex flex-col">
                    <span className="text-sm font-medium">{tfNow("settings.i259", "자동 마무리 활성화")}</span>
                    <span className="text-muted-foreground text-xs">
                      {tfNow("settings.i260", "끄면 작업 타임아웃이나 목표 달성으로만 종료")}
                    </span>
                  </div>
                  <Switch
                    checked={autoFinishEnabled}
                    disabled={!loaded || savingAutoFinish}
                    onCheckedChange={setAutoFinishEnabled}
                  />
                </div>
                <div className="grid gap-3 sm:grid-cols-2">
                  <label className="flex flex-col gap-1 text-sm">
                    <span>{tfNow("settings.i261", "연속 신규 없음 라운드(2–20)")}</span>
                    <Input
                      type="number"
                      min={2}
                      max={20}
                      className="w-full font-mono text-sm sm:w-40"
                      value={autoFinishIdle}
                      disabled={!loaded || savingAutoFinish}
                      onChange={(e) => setAutoFinishIdle(e.target.value)}
                    />
                  </label>
                  <label className="flex flex-col gap-1 text-sm">
                    <span>{tfNow("settings.i262", "최소 계획 라운드(1–50)")}</span>
                    <Input
                      type="number"
                      min={1}
                      max={50}
                      className="w-full font-mono text-sm sm:w-40"
                      value={autoFinishMin}
                      disabled={!loaded || savingAutoFinish}
                      onChange={(e) => setAutoFinishMin(e.target.value)}
                    />
                  </label>
                  <label className="flex flex-col gap-1 text-sm">
                    <span>{tfNow("settings.i263", "커버리지 임계값 %(0 = 끄기)")}</span>
                    <Input
                      type="number"
                      min={0}
                      max={100}
                      className="w-full font-mono text-sm sm:w-40"
                      value={autoFinishCoverage}
                      disabled={!loaded || savingAutoFinish}
                      onChange={(e) => setAutoFinishCoverage(e.target.value)}
                    />
                  </label>
                  <label className="flex flex-col gap-1 text-sm">
                    <span>{tfNow("settings.i264", "최대 계획 라운드(0 = 무제한)")}</span>
                    <Input
                      type="number"
                      min={0}
                      max={500}
                      className="w-full font-mono text-sm sm:w-40"
                      value={autoFinishMax}
                      disabled={!loaded || savingAutoFinish}
                      onChange={(e) => setAutoFinishMax(e.target.value)}
                    />
                  </label>
                </div>
                <div>
                  <Button onClick={saveAutoFinish} disabled={!loaded || savingAutoFinish}>
                    {savingAutoFinish ? tfNow("common.saving", "저장 중…") : tfNow("common.save", "저장")}
                  </Button>
                </div>
              </CardContent>
            </Card>
            <Card className="order-25">
              <CardHeader>
                <CardTitle className="flex items-center gap-2 text-base">
                  <WalletIcon className="size-4" />
                  {tfNow("settings.i368", "작업별 예산(토큰/USD/벽시계)")}
                </CardTitle>
                <CardDescription>
                  {tfNow("settings.i369", "인텐트 수준 예산 책정을 보완합니다. 이 예산은 전체 작업(계획자 라운드, 압축, 보고 등, 모든 모델 호출)을 포함합니다. 조기 경고 임계값에 도달하면 수렴 알림이 삽입됩니다. 100%에 도달하면 바로 종료되고(더 이상 최종 계획 라운드를 실행하지 않음) 최종 상태는 완료 대신 \"미완성\"으로 기록됩니다. 세 가지 항목 모두")} <b>{tfNow("ntf.i090", "0 = 무제한")}</b>{tfNow("settings.i370", ";수정 후 각 계획 단계 전에 확인하십시오. USD는 내장된 참조 가격을 기준으로 추정되며 일부 모델은 가격이 없을 때 0으로 계산됩니다(하한으로만).")}
                </CardDescription>
              </CardHeader>
              <CardContent className="flex flex-col gap-4">
                <div className="flex flex-wrap items-end gap-3">
                  <label className="flex flex-col gap-1 text-sm">
                    <span>{tfNow("settings.i265", "작업 token 상한(0 = 무제한)")}</span>
                    <Input
                      type="number"
                      min={0}
                      step={100000}
                      className="w-full font-mono text-sm sm:w-52"
                      value={taskBudgetTokens}
                      disabled={!loaded || savingTaskBudget}
                      onChange={(e) => setTaskBudgetTokens(e.target.value)}
                    />
                  </label>
                  <label className="flex flex-col gap-1 text-sm">
                    <span>{tfNow("settings.i266", "작업 USD 상한(0 = 무제한)")}</span>
                    <Input
                      type="number"
                      min={0}
                      step={0.01}
                      className="w-full font-mono text-sm sm:w-40"
                      value={taskBudgetUSD}
                      disabled={!loaded || savingTaskBudget}
                      onChange={(e) => setTaskBudgetUSD(e.target.value)}
                    />
                  </label>
                  <label className="flex flex-col gap-1 text-sm">
                    <span>{tfNow("settings.i267", "작업 월클럭 상한(분, 0 = 무제한)")}</span>
                    <Input
                      type="number"
                      min={0}
                      max={10080}
                      className="w-full font-mono text-sm sm:w-48"
                      value={taskBudgetMinutes}
                      disabled={!loaded || savingTaskBudget}
                      onChange={(e) => setTaskBudgetMinutes(e.target.value)}
                    />
                  </label>
                  <label className="flex flex-col gap-1 text-sm">
                    <span>{tfNow("settings.i268", "경고 임계값(%, 50–95)")}</span>
                    <Input
                      type="number"
                      min={50}
                      max={95}
                      className="w-full font-mono text-sm sm:w-32"
                      value={taskBudgetWarnPct}
                      disabled={!loaded || savingTaskBudget}
                      onChange={(e) => setTaskBudgetWarnPct(e.target.value)}
                    />
                  </label>
                </div>
                <div>
                  <Button onClick={saveTaskBudget} disabled={!loaded || savingTaskBudget}>
                    {savingTaskBudget ? tfNow("common.saving", "저장 중…") : tfNow("common.save", "저장")}
                  </Button>
                </div>
              </CardContent>
            </Card>
            {showAdvanced && (
              <div className="order-21 lg:col-span-1 [&_[data-slot=card]]:h-full">
                <PeakValleyCard />
              </div>
            )}
            {showAdvanced && (
              <Card className="order-21">
                <CardHeader>
                  <CardTitle className="flex items-center gap-2 text-base">
                    <ShieldAlertIcon className="size-4" />
                    {tfNow("settings.i371", "운영 제약 주입")}
                  </CardTitle>
                  <CardDescription>
                    {tfNow("settings.i372", "활성화한 후 각 작업의 값을 변경합니다.")}<b>{tfNow("ov.constraintsTitle", "조작 제약")}</b>
                    {tfNow("settings.i373", "(작업 개요의 \"작업 제약 조건\"에서 유지되는 허용/거부 항목) 탐색 경계의 프레임을 지정하기 위해 해당 에이전트의 시스템 프롬프트에 입력합니다(예: \"현재 포트만 테스트\" 및 \"블라스팅 없음\").")}
                    <br />
                    {tfNow("settings.i374", "개별적으로 제어하여 주입 가능")} <b>{tfNow("settings.i269", "planner")}</b>
                    {tfNow("settings.i032", "와")} <b>{tfNow("settings.i270", "worker")}</b>
                    {tfNow("settings.i375", "; 둘 다 기본적으로 활성화되어 있습니다. 스위치는 즉시 적용되며(다음 읽기 라운드) 에이전트를 다시 빌드할 필요가 없습니다. 닫은 후에는 에이전트에 더 이상 제약 조건이 표시되지 않습니다.")}
                  </CardDescription>
                </CardHeader>
                <CardContent className="flex flex-col gap-4">
                  <div className="flex items-center justify-between gap-4">
                    <Label htmlFor="inject-planner" className="font-normal text-muted-foreground text-sm">
                      {tfNow("settings.i376", "플래너 주입")}
                      {injectPlanner ? tfNow("settings.i271", " · 켜짐") : tfNow("settings.i272", " · 꺼짐")}
                    </Label>
                    <Switch
                      id="inject-planner"
                      checked={injectPlanner}
                      disabled={!loaded}
                      onCheckedChange={toggleInjectPlanner}
                    />
                  </div>
                  <div className="flex items-center justify-between gap-4">
                    <Label htmlFor="inject-worker" className="font-normal text-muted-foreground text-sm">
                      {tfNow("settings.i377", "집행자(워커) 주입")}
                      {injectWorker ? tfNow("settings.i271", " · 켜짐") : tfNow("settings.i272", " · 꺼짐")}
                    </Label>
                    <Switch
                      id="inject-worker"
                      checked={injectWorker}
                      disabled={!loaded}
                      onCheckedChange={toggleInjectWorker}
                    />
                  </div>
                </CardContent>
              </Card>
            )}
            {showAdvanced && (
              <Card className="order-24">
                <CardHeader>
                  <CardTitle className="flex items-center gap-2 text-base">
                    <GaugeIcon className="size-4" />
                    {tfNow("settings.i378", "인텐트 수준의 소프트 예산 및 반복적인 통화 차단")}
                  </CardTitle>
                  <CardDescription>
                    {tfNow("settings.i379", "단일 인텐트가 예산에 토큰을 축적한 후 시스템은 이를 실행 중인 워커에 주입합니다.")}
                    <b>{tfNow("settings.i273", "마무리 알림")}</b>{tfNow("settings.i380", ": 탐색 확장을 중지하고 기존 결론을 다시 작성하고 종료합니다(소프트 알림, 프로세스를 종료하지 마세요. 작업 시간 초과 및 자동 종료는 여전히 최종 보장입니다). 기본 300만 - 작업 5에서 측정된 평균 단일 인텐트는 약 300만이며 초과 인텐트는 일반적으로 유휴 상태입니다.")}
                    <br />
                    {tfNow("settings.i381", "반복적인 통화 차단은 이 스위치와 연관되어 있습니다. 동일한 도구 + 동일한 입력 매개변수가 연속 3회 차단되고 수정 프롬프트가 피드백됩니다(동일한 문자열은 최대 2회 차단될 수 있으며 그 후 막히지 않고 해제됩니다). 수정 후")}<b>{tfNow("settings.i274", "이후 시작 인텐트에 적용")}</b>。
                  </CardDescription>
                </CardHeader>
                <CardContent className="flex flex-col gap-4">
                  <div className="flex items-center justify-between gap-4 rounded-lg border px-3 py-2">
                    <div className="flex flex-col">
                      <span className="text-sm font-medium">{tfNow("settings.i275", "인텐트 예산 알림 활성화")}</span>
                      <span className="text-muted-foreground text-xs">
                        {tfNow("settings.i276", "끄면 알림 미주입, 중복 호출 차단도 안 함")}
                      </span>
                    </div>
                    <Switch
                      checked={intentBudgetEnabled}
                      disabled={!loaded || savingIntentBudget}
                      onCheckedChange={setIntentBudgetEnabled}
                    />
                  </div>
                  <div className="flex flex-wrap items-end gap-3">
                    <label className="flex flex-col gap-1 text-sm">
                      <span>{tfNow("settings.i277", "인텐트당 token 예산(500000–20000000)")}</span>
                      <Input
                        type="number"
                        min={500000}
                        max={20000000}
                        step={100000}
                        className="w-full font-mono text-sm sm:w-48"
                        value={intentBudgetTokens}
                        disabled={!loaded || savingIntentBudget}
                        onChange={(e) => setIntentBudgetTokens(e.target.value)}
                      />
                    </label>
                    <label className="flex flex-col gap-1 text-sm">
                      <span>{tfNow("settings.i278", "월클럭 예산(분, 0 = 끄기)")}</span>
                      <Input
                        type="number"
                        min={0}
                        max={240}
                        className="w-full font-mono text-sm sm:w-32"
                        value={intentBudgetMinutes}
                        disabled={!loaded || savingIntentBudget}
                        onChange={(e) => setIntentBudgetMinutes(e.target.value)}
                      />
                    </label>
                    <label className="flex flex-col gap-1 text-sm">
                      <span>{tfNow("settings.i279", "예산 초과 모드")}</span>
                      <Select value={intentBudgetMode} onValueChange={setIntentBudgetMode}>
                        <SelectTrigger className="w-40">
                          <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                          <SelectItem value="soft">{tfNow("settings.i280", "soft(한 번 알림)")}</SelectItem>
                          <SelectItem value="hard">{tfNow("settings.i281", "hard(강제 마무리)")}</SelectItem>
                        </SelectContent>
                      </Select>
                    </label>
                  </div>
                  <div>
                    <Button onClick={saveIntentBudget} disabled={!loaded || savingIntentBudget}>
                      {savingIntentBudget ? tfNow("common.saving", "저장 중…") : tfNow("common.save", "저장")}
                    </Button>
                  </div>
                </CardContent>
              </Card>
            )}
            <ResourceCard className="order-26 lg:col-span-2" />
          </div>
        </section>
        <section id="model" className="scroll-mt-24 space-y-4">
          <h2 className="text-xs font-semibold uppercase tracking-wider text-muted-foreground">
            {t("settings.section.model")}
          </h2>
          <div className="grid grid-cols-1 items-stretch gap-4 md:gap-6 lg:grid-cols-2 [&_[data-slot=card]]:h-full [&_[data-slot=card-content]]:flex-1">
            {showAdvanced && (
              <Card className="order-32">
                <CardHeader>
                  <CardTitle className="flex items-center gap-2 text-base">
                    <CpuIcon className="size-4" />
                    {tfNow("settings.i382", "컨텍스트 압축 매개변수")}
                  </CardTitle>
                  <CardDescription>
                    {tfNow("settings.i383", "콜드 노드 압축(완료된 탐색 결론을 요약으로 압축)은")}<b>{tfNow("settings.i282", "백그라운드")}</b>{tfNow("settings.i384", "실행되며 에이전트의 작업을 차단하지 않습니다. 더 오래 기다리면 나중에 요약이 나오는 데에만 영향을 미칩니다.")}
                    <br />
                    <b>{tfNow("settings.i283", "출력 예산")}</b>{tfNow("settings.i385", "이는 \"사고 + 텍스트\"가 공유하는 할당량입니다. 사고 모델(적응적 사고를 강제하는 모델)의 사고 길이는 이 할당량에 따라 선형적으로 확장됩니다. 할당량이 너무 작으면 계속 생각하고 텍스트 한 단어도 뱉어낼 수 없습니다. 실제 측정 1500 / 2048 / 4096 / 8192는 모두 빈 텍스트로 나타났습니다. 기본값은 65536입니다.")}
                    <br />
                    <b>{tfNow("settings.i284", "블록당 노드 상한")}</b>{tfNow("settings.i386", "하나의 요청에 몇 개의 노드를 포함할지 결정합니다. 실제 측정에 따르면 9개 노드 중 3개 블록 중 1개가 여전히 실패하고 6개 노드가 안정적으로 종료될 수 있습니다. 따라서 매우 큰 연결 블록을 나누어야 합니다. 기본값 6.")}
                    <br />
                    {tfNow("settings.i387", "기본값을 사용하려면 두 항목을 모두 0으로 채웁니다. 수정 후")}<b>{tfNow("settings.i254", "이후 시작 작업에 적용")}</b>。
                  </CardDescription>
                </CardHeader>
                <CardContent className="flex flex-col gap-3">
                  <div className="flex flex-wrap items-center gap-2">
                    <Label htmlFor="compaction-tokens" className="w-40 shrink-0 text-sm">
                      {tfNow("settings.i388", "출력 예산(토큰)")}
                    </Label>
                    <Input
                      id="compaction-tokens"
                      type="number"
                      min={0}
                      step={1024}
                      className="w-full font-mono text-sm sm:w-40"
                      placeholder={tfNow("settings.i285", "0 = 기본 65536")}
                      value={compactionTokens}
                      disabled={!loaded || savingCompaction}
                      onChange={(e) => setCompactionTokens(e.target.value)}
                    />
                    <Label htmlFor="compaction-timeout" className="w-40 shrink-0 text-sm">
                      {tfNow("settings.i389", "단일 시간 초과(초)")}
                    </Label>
                    <Input
                      id="compaction-timeout"
                      type="number"
                      min={0}
                      step={60}
                      className="w-full font-mono text-sm sm:w-40"
                      placeholder={tfNow("settings.i286", "0 = 기본 1200")}
                      value={compactionTimeout}
                      disabled={!loaded || savingCompaction}
                      onChange={(e) => setCompactionTimeout(e.target.value)}
                    />
                    <Label htmlFor="compaction-members" className="w-40 shrink-0 text-sm">
                      {tfNow("settings.i284", "블록당 노드 상한")}
                    </Label>
                    <Input
                      id="compaction-members"
                      type="number"
                      min={0}
                      className="w-full font-mono text-sm sm:w-40"
                      placeholder={tfNow("settings.i287", "0 = 기본 6")}
                      value={compactionMembers}
                      disabled={!loaded || savingCompaction}
                      onChange={(e) => setCompactionMembers(e.target.value)}
                    />
                    <Button onClick={saveCompaction} disabled={!loaded || savingCompaction}>
                      {tfNow("common.save", "저장")}
                    </Button>
                  </div>
                  {/* B10: 압축기 모델. 플래너가 비싼 모델을 쓸 때 기계적인 콜드 노드 압축을 저렴한 모델에 고정해 비용을 아낀다.
                한 번에 한 건씩 보내는 설계라 압축은 대화보다 속도에 훨씬 민감하므로, 값싸고 빠른 모델이 오히려 더 잘 맞는다. */}
                  <div className="flex flex-wrap items-center gap-2">
                    <Label htmlFor="compactor-profile" className="w-40 text-sm">
                      {tfNow("settings.i390", "압축기 모델")}
                    </Label>
                    <Select value={compactorProfile} onValueChange={saveCompactorProfile}>
                      <SelectTrigger id="compactor-profile" className="w-72">
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        <SelectItem value="0">{tfNow("settings.i288", "플래너 따름(기본)")}</SelectItem>
                        {llmProfileOpts.map((p) => (
                          <SelectItem key={p.id} value={p.id}>
                            {p.name}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                    <span className="text-muted-foreground text-xs">
                      {tfNow("settings.i391", "콜드 노드 압축은 백그라운드에서 일회성 호출로, 저가 모델의 비용을 절약하는 데 적합합니다. 고정된 구성이 삭제되거나 키가 없으면 자동으로 다음 플래너로 대체됩니다. 할당량이 소진되면 바인딩 의미에 따라 직접 실패합니다(구성을 변경하거나 \"다음 플래너\"로 다시 변경).")}
                    </span>
                  </div>
                </CardContent>
              </Card>
            )}
            {showAdvanced && (
              <Card className="order-31">
                <CardHeader>
                  <CardTitle className="flex items-center gap-2 text-base">
                    <FlaskConicalIcon className="size-4" />
                    {tfNow("settings.i392", "실험적 기능")}
                  </CardTitle>
                  <CardDescription>
                    {tfNow("settings.i393", "메커니즘은 아직 검증 중이며 기본적으로 꺼져 있습니다. 에이전트 동작이 변경되거나 안정성에 영향을 미칠 수 있으므로 영향을 이해한 후 활성화하시기 바랍니다.")}
                    <br />
                    <b>{tfNow("settings.i289", "noa 컨텍스트 압축")}</b>{tfNow("settings.i394", ": 긴 대화 기록은 모델(normav0.4.0)에 의해 적극적으로 압축됩니다. 네 가지 유형의 에이전트(")}
                    <b>{tfNow("settings.i290", "planner / worker / 메인 Agent / 대화")}</b>{tfNow("settings.i395", ") 내장된 압축 대신 noa를 사용하여 컨텍스트를 인계받습니다. 압축된 원본 텍스트는 쉽게 역추적할 수 있도록 작업 작업 디렉터리에 보관됩니다. 에이전트를 재구축할 필요 없이 스위치가 즉시 적용됩니다(후속 실행 시 적용). 내장된 압축은 종료 후 즉시 복원됩니다.")}
                  </CardDescription>
                </CardHeader>
                <CardContent className="flex items-center justify-between gap-4">
                  <Label htmlFor="noa-compaction" className="font-normal text-muted-foreground text-sm">
                    {tfNow("settings.i289", "noa 컨텍스트 압축")}
                    {noaCompaction ? tfNow("settings.i271", " · 켜짐") : tfNow("settings.i272", " · 꺼짐")}
                  </Label>
                  <Switch
                    id="noa-compaction"
                    checked={noaCompaction}
                    disabled={!loaded}
                    onCheckedChange={toggleNoaCompaction}
                  />
                </CardContent>
              </Card>
            )}
          </div>
        </section>
        <section id="prefs" className="scroll-mt-24 space-y-4">
          <h2 className="text-xs font-semibold uppercase tracking-wider text-muted-foreground">
            {t("settings.section.prefs")}
          </h2>
          <div className="grid grid-cols-1 items-stretch gap-4 md:gap-6 lg:grid-cols-2 [&_[data-slot=card]]:h-full [&_[data-slot=card-content]]:flex-1">
            <Card className="order-41">
              <CardHeader>
                <CardTitle className="flex items-center gap-2 text-base">
                  <SearchIcon className="size-4" />
                  {tfNow("settings.i332", "웹 검색")}
                </CardTitle>
                <CardDescription>
                  {tfNow("settings.i333", "이것은 웹 검색의 ")}
                  <b>{tfNow("settings.i291", "마스터 스위치 + 소스 구성")}</b>
                  {tfNow("settings.i292", ". 켜야")}
                  <b>{tfNow("settings.i293", "각 Agent 구성에서 활성화 가능")}</b>
                  {tfNow("settings.i334", "에서 개별 활성화 선택")}
                  <b>web_search</b>
                  {tfNow("settings.i294", "(제목/링크/요약만 반환, 본문 미수집 — 수집은 WebFetch 담당). 웹 검색")}
                  <b>{tfNow("settings.i295", "은(는)")}</b>
                  {tfNow("settings.i335", "기록 프록시 — 트래픽 캡처와 독립.")}
                  <br />
                  {tfNow("settings.i336", "선택 가능한 소스: ")}
                  <b>DuckDuckGo（ddgs）</b>
                  {tfNow("settings.i296", "을(를) 거치지 않음(키 불필요),")}
                  <b>{tfNow("settings.i297", "Brave(무료판)")}</b>
                  {tfNow("settings.i337", "(Brave API 키 필요), ")}
                  <b>Tavily</b>
                  {tfNow("settings.i298", "(Tavily API 키 필요) 또는")} <b>DeepSeek</b>
                  {tfNow("settings.i338", "(현재 LLM 구성 재사용). 마스터 스위치가 꺼지면 각 Agent의 웹 검색 스위치는 사용 불가.")}
                </CardDescription>
              </CardHeader>
              <CardContent className="flex flex-col gap-4">
                <div className="flex items-center justify-between gap-4">
                  <Label htmlFor="web-search" className="font-normal text-muted-foreground text-sm">
                    {webSearch
                      ? tfNow("settings.i299", "마스터 켜짐 · 각 Agent 구성에서 개별 활성화 가능")
                      : tfNow("settings.i300", "꺼짐 · 각 Agent는 웹 검색 활성화 불가")}
                  </Label>
                  <Switch
                    id="web-search"
                    checked={webSearch}
                    disabled={!loaded || saving}
                    onCheckedChange={(v) => {
                      setWebSearch(v); // optimistic
                      saveWebSearch({ web_search_enabled: v });
                    }}
                  />
                </div>

                {webSearch && (
                  <div className="flex items-center justify-between gap-4">
                    <Label className="font-normal text-muted-foreground text-sm">
                      {tfNow("settings.i301", "검색 소스")}
                    </Label>
                    <Select
                      value={backend}
                      disabled={!loaded || saving}
                      onValueChange={(v) => {
                        setBackend(v); // optimistic
                        saveWebSearch({ web_search_backend: v });
                      }}
                    >
                      <SelectTrigger className="w-48 shrink-0">
                        <SelectValue placeholder={tfNow("settings.i302", "소스 선택")} />
                      </SelectTrigger>
                      <SelectContent>
                        <SelectItem value="ddgs">
                          {tfNow("settings.i303", "DuckDuckGo(ddgs · 무료, 키 불필요)")}
                        </SelectItem>
                        <SelectItem value="brave-free">{tfNow("settings.i304", "Brave(무료판 · 키 필요)")}</SelectItem>
                        <SelectItem value="tavily">{tfNow("settings.i305", "Tavily(키 필요)")}</SelectItem>
                        <SelectItem value="deepseek">{tfNow("settings.i306", "DeepSeek(공식)")}</SelectItem>
                      </SelectContent>
                    </Select>
                  </div>
                )}

                {webSearch && backend === "deepseek" && (
                  <div className="flex flex-col gap-3 rounded-md border border-border/60 bg-muted/30 p-3">
                    <p className="text-muted-foreground text-xs leading-relaxed">
                      {tfNow("settings.i396", "걷다")} <b>{tfNow("settings.i307", "DeepSeek 네이티브 검색 API")}</b>（<code>POST /v1/tools/search</code>
                      {tfNow("settings.i397", "): 성공적인 요청에 따라 청구됩니다(1,000회당 5위안).")}<b>{tfNow("settings.i308", "모델 호출 소모 없음")}</b>
                      {tfNow("settings.i309", "; query 그대로 전달,")}
                      <code>site:</code>/<code>lang:</code>/<code>after:</code>{" "}
                      {tfNow("settings.i398", "모든 공식 검색 구문을 사용할 수 있습니다. 초록은 발췌된 것이며 텍스트는 여전히 WebFetch에 의해 크롤링됩니다. 아래에 독립적으로 저장된 자격 증명을 사용하는 데 우선 순위를 부여하고 키가 구성되지 않은 경우 대체합니다.")}<b>{tfNow("settings.i310", "활성 LLM 구성")}</b>{tfNow("settings.i399", "(공식 https 엔드포인트에만 해당) 공식 도메인 이름은 필수입니다. https; 타사 전송/인트라넷 게이트웨이는 http를 허용합니다(보안을 직접 확인하세요).")}
                    </p>
                    <div className="flex flex-col gap-1">
                      <Label htmlFor="ds-base-url" className="font-normal text-muted-foreground text-sm">
                        {tfNow("settings.i400", "기본 URL(비워두기 = https://api.deepseek.com, 루트 주소//v1/전체 엔드포인트 허용)")}
                      </Label>
                      <Input
                        id="ds-base-url"
                        autoComplete="off"
                        placeholder="https://api.deepseek.com"
                        value={dsBaseUrl}
                        disabled={!loaded || saving}
                        onChange={(e) => setDsBaseUrl(e.target.value)}
                      />
                      <p className="text-muted-foreground text-xs">
                        {tfNow("settings.i401", "실제 요청:")}<code className="font-mono">{dsEndpointPreview}</code>
                      </p>
                    </div>
                    <div className="flex flex-col gap-1">
                      <Label htmlFor="ds-api-key" className="font-normal text-muted-foreground text-sm">
                        Search API Key
                        {dsKeySet && (
                          <span className="ml-2 text-success text-xs">{tfNow("dashboard.configured", "설정됨")}</span>
                        )}
                      </Label>
                      <div className="flex items-center gap-2">
                        <Input
                          id="ds-api-key"
                          type="password"
                          autoComplete="off"
                          placeholder={
                            dsKeySet
                              ? tfNow("settings.i311", "구성됨(비우면 변경 없음)")
                              : tfNow("settings.i312", "DeepSeek Search API 키 입력")
                          }
                          value={dsKeyInput}
                          disabled={!loaded || saving}
                          onChange={(e) => setDsKeyInput(e.target.value)}
                        />
                        <Button type="button" onClick={saveDsCreds} disabled={!loaded || saving}>
                          {tfNow("common.save", "저장")}
                        </Button>
                      </div>
                      <p className="text-muted-foreground text-xs">
                        {tfNow("settings.i402", "키가 구성되지 않고 활성화된 LLM 구성이 DeepSeek 공식 https 엔드포인트가 아닌 경우 web_search 도구가 삽입되지 않습니다.")}
                      </p>
                    </div>
                  </div>
                )}

                {webSearch && backend === "brave-free" && (
                  <div className="flex flex-col gap-2">
                    <Label htmlFor="brave-key" className="font-normal text-muted-foreground text-sm">
                      Brave Search API Key
                      {braveKeySet && (
                        <span className="ml-2 text-success text-xs">{tfNow("dashboard.configured", "설정됨")}</span>
                      )}
                    </Label>
                    <div className="flex items-center gap-2">
                      <Input
                        id="brave-key"
                        type="password"
                        autoComplete="off"
                        placeholder={
                          braveKeySet
                            ? tfNow("settings.i311", "구성됨(비우면 변경 없음)")
                            : tfNow("settings.i313", "Brave API 키 입력")
                        }
                        value={braveKeyInput}
                        disabled={!loaded || savingKey}
                        onChange={(e) => setBraveKeyInput(e.target.value)}
                      />
                      <Button
                        type="button"
                        onClick={saveBraveKey}
                        disabled={!loaded || savingKey || braveKeyInput.trim() === ""}
                      >
                        {tfNow("common.save", "저장")}
                      </Button>
                    </div>
                    {braveNeedsKey && (
                      <p className="text-warning text-xs">
                        {tfNow("settings.i403", "Brave를 선택했지만 키가 구성되지 않았습니다. 키가 저장될 때까지 검색 도구가 활성화되지 않습니다.")}
                      </p>
                    )}
                    <p className="text-muted-foreground text-xs">
                      {tfNow("settings.i404", "무료 버전은 월 2,000회 정도로 제한되어 있습니다. 키를 받으려면 https://brave.com/search/api/로 이동하세요.")}
                    </p>
                  </div>
                )}

                {webSearch && backend === "tavily" && (
                  <div className="flex flex-col gap-2">
                    <Label htmlFor="tavily-key" className="font-normal text-muted-foreground text-sm">
                      Tavily Search API Key
                      {tavilyKeySet && (
                        <span className="ml-2 text-success text-xs">{tfNow("dashboard.configured", "설정됨")}</span>
                      )}
                    </Label>
                    <div className="flex items-center gap-2">
                      <Input
                        id="tavily-key"
                        type="password"
                        autoComplete="off"
                        placeholder={
                          tavilyKeySet
                            ? tfNow("settings.i311", "구성됨(비우면 변경 없음)")
                            : tfNow("settings.i314", "Tavily API 키 입력(tvly-…)")
                        }
                        value={tavilyKeyInput}
                        disabled={!loaded || savingTavilyKey}
                        onChange={(e) => setTavilyKeyInput(e.target.value)}
                      />
                      <Button
                        type="button"
                        onClick={saveTavilyKey}
                        disabled={!loaded || savingTavilyKey || tavilyKeyInput.trim() === ""}
                      >
                        {tfNow("common.save", "저장")}
                      </Button>
                    </div>
                    {webSearch && backend === "tavily" && !tavilyKeySet && (
                      <p className="text-amber-500 text-xs">
                        {tfNow("settings.i405", "Tavily가 선택되었지만 키가 구성되지 않았습니다. 키가 저장될 때까지 검색 도구가 활성화되지 않습니다.")}
                      </p>
                    )}
                    <p className="text-muted-foreground text-xs">{tfNow("settings.i406", "https://tavily.com으로 이동하여 등록하고 API 키를 받으세요.")}</p>
                  </div>
                )}

                {webSearch && (
                  <div className="flex flex-col gap-2">
                    <Label htmlFor="ws-proxy" className="font-normal text-muted-foreground text-sm">
                      {tfNow("settings.i407", "수출 대행(선택)")}
                    </Label>
                    <div className="flex items-center gap-2">
                      <Input
                        id="ws-proxy"
                        autoComplete="off"
                        placeholder={tfNow("settings.i315", "http://host:port 또는 socks5://host:port(비우면 직접)")}
                        value={proxyInput}
                        disabled={!loaded || savingProxy}
                        onChange={(e) => setProxyInput(e.target.value)}
                      />
                      <Button type="button" onClick={saveProxy} disabled={!loaded || savingProxy}>
                        {tfNow("common.save", "저장")}
                      </Button>
                    </div>
                    <p className="text-muted-foreground text-xs">
                      {tfNow("settings.i408", "검색 엔드포인트(VPN/SOCKS 등)에만 액세스하기 위한 독립형 송신 프록시입니다. 트래픽을 기록하는 MITM 프록시와는 아무런 관련이 없습니다. 네트워크를 사용할 수 없을 때 이 프록시를 통해 액세스됩니다.")}
                    </p>
                  </div>
                )}

                {webSearch && (
                  <div className="flex items-center justify-between gap-4 border-t pt-4">
                    <p className="text-muted-foreground text-xs">
                      {tfNow("settings.i409", "현재 구성(소스 + 에이전트 + 키)을 사용하여 실제로 \"테스트\"를 검색하여 사용 가능한지 확인합니다.")}
                    </p>
                    <Button
                      type="button"
                      variant="outline"
                      onClick={runTest}
                      disabled={!loaded || testing}
                      className="shrink-0"
                    >
                      {testing ? tfNow("mcp.i026", "테스트 중…") : tfNow("settings.i316", "검색 테스트")}
                    </Button>
                  </div>
                )}
              </CardContent>
            </Card>
            <Card className="order-43">
              <CardHeader>
                <CardTitle className="flex items-center gap-2 text-base">
                  <KeyboardIcon className="size-4" />
                  {tfNow("settings.i410", "세션 입력 상자가 키 입력을 보냅니다.")}
                </CardTitle>
                <CardDescription>
                  {tfNow("settings.i411", "대화 페이지는 작업 세부정보의 기본 에이전트 세션 입력 상자와 이 설정을 공유합니다. 선택 후 즉시 적용되며 저장할 필요가 없습니다.")}
                  <br />
                  {tfNow("settings.i412", "선호도")}<b>{tfNow("settings.i317", "이 브라우저에만 저장")}</b>
                  {tfNow("settings.i413", ", 계정과 동기화되지 않으며 브라우저를 변경하거나 사이트 데이터를 삭제한 후 재설정해야 합니다.")}
                </CardDescription>
              </CardHeader>
              <CardContent className="flex items-center justify-between gap-4">
                <Label htmlFor="chat-send-mode" className="font-normal text-muted-foreground text-sm">
                  {tfNow("settings.i414", "전송 방법")}
                </Label>
                <Select value={sendMode} onValueChange={(v) => setChatSendMode(v as ChatSendMode)}>
                  <SelectTrigger id="chat-send-mode" className="w-72">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {CHAT_SEND_MODE_OPTIONS.map((option) => (
                      <SelectItem key={option.value} value={option.value}>
                        {option.label}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </CardContent>
            </Card>
            <Card className="order-15">
              <CardHeader>
                <CardTitle className="flex items-center gap-2 text-base">
                  <DatabaseIcon className="size-4" />
                  {tfNow("settings.i415", "증거 첨부 제한")}
                </CardTitle>
                <CardDescription>
                  {tfNow("settings.i416", "각 작업에 대한 증거 첨부의 수와 ​​총량에는 제한이 있습니다(#45/#50). 비워두기/0 = 기본값 복원(300개 항목/500MB) 긴 작업이 정점에 도달한 후")}
                  <code>save_evidence</code> {tfNow("settings.i417", "실패하면 작업 페이지에서 이전 첨부 파일 릴리스 할당량을 삭제하거나 여기에서 늘릴 수 있습니다.")}
                </CardDescription>
              </CardHeader>
              <CardContent className="flex flex-col gap-2">
                <div className="flex items-center gap-2">
                  <Input
                    className="w-40"
                    inputMode="numeric"
                    placeholder={tfNow("settings.i318", "건수(기본 300)")}
                    value={artMaxCount}
                    disabled={!loaded || savingArtifactQuota}
                    onChange={(e) => setArtMaxCount(e.target.value.replace(/[^0-9]/g, ""))}
                  />
                  <Input
                    className="w-44"
                    inputMode="numeric"
                    placeholder={tfNow("settings.i319", "총량 MB(기본 500)")}
                    value={artMaxBytes}
                    disabled={!loaded || savingArtifactQuota}
                    onChange={(e) => setArtMaxBytes(e.target.value.replace(/[^0-9]/g, ""))}
                  />
                  <Button type="button" onClick={saveArtifactQuota} disabled={!loaded || savingArtifactQuota}>
                    {tfNow("common.save", "저장")}
                  </Button>
                </div>
              </CardContent>
            </Card>
            {showAdvanced && (
              <Card className="order-42">
                <CardHeader>
                  <CardTitle className="flex items-center gap-2 text-base">
                    <RadioTowerIcon className="size-4" />
                    {tfNow("settings.i418", "사용자 정의 스크립트 · Python 인터프리터")}
                  </CardTitle>
                  <CardDescription>
                    {tfNow("ag.custom", "커스텀")} <b>script</b> {tfNow("settings.i419", "유형 도구는 이를 사용하여 Python을 실행합니다. 부팅할 때 자동으로 감지됩니다(python3이 선호됨). 여기에 venv/특정 버전의 절대 경로를 수동으로 입력하고 공백으로 남겨두면 런타임 시 자동으로 감지할 수 있습니다.")}
                  </CardDescription>
                </CardHeader>
                <CardContent className="flex flex-col gap-3">
                  <div className="flex items-center gap-2">
                    <Input
                      className="font-mono text-sm"
                      placeholder={tfNow("settings.i320", "/usr/bin/python3(비우면 자동 감지)")}
                      value={pyInterp}
                      disabled={!loaded || saving}
                      onChange={(e) => setPyInterp(e.target.value)}
                    />
                    <Button variant="outline" onClick={detectPython} disabled={!loaded || saving}>
                      {tfNow("settings.i420", "재테스트")}
                    </Button>
                    <Button onClick={savePython} disabled={!loaded || saving}>
                      {tfNow("common.save", "저장")}
                    </Button>
                  </div>
                </CardContent>
              </Card>
            )}
          </div>
        </section>
        <section id="maintenance" className="scroll-mt-24 space-y-4">
          <h2 className="text-xs font-semibold uppercase tracking-wider text-muted-foreground">
            {t("settings.section.maintenance")}
          </h2>
          <div className="grid grid-cols-1 items-stretch gap-4 md:gap-6 lg:grid-cols-2 [&_[data-slot=card]]:h-full [&_[data-slot=card-content]]:flex-1">
            <Card className="order-51">
              <CardHeader>
                <CardTitle className="flex items-center gap-2 text-base">
                  <SearchIcon className="size-4" />
                  {tfNow("settings.i421", "진단 및 문제 해결")}
                </CardTitle>
                <CardDescription>
                  {tfNow("settings.i422", "진단 패키지 내보내기: 설정, 실행 지표, 작업/목표/인텐트, 실행 추적, 취약점/사실, 이벤트 타임라인, 계층적 로그(패닉 집계), 트래픽/에이전트/LLM 통계 및 데이터 무결성 자체 검사가 zip으로 패키지됩니다. 문제가 발생하면 서버에 로그인하지 않고 이 파일을 개발 팀으로 보내서 찾을 수 있습니다(LLM/에이전트 자격 증명, 트래픽 및 증거 텍스트 제외).")}
                </CardDescription>
              </CardHeader>
              <CardContent className="flex flex-1 flex-col justify-center gap-4">
                <div className="flex items-center justify-between gap-3 rounded-md border px-3 py-2">
                  <div className="min-w-0">
                    <div className="text-sm">{tfNow("settings.i321", "상세 실행 추적 포함")}</div>
                    <div className="text-muted-foreground text-xs">
                      {tfNow("settings.i423", "워커 단계별 도구 추적(매개변수는 명령/트래픽 텍스트를 제외하고 모양 요약만 유지) 및 더 큰 로그 창을 사용하면 크기가 50MB에 도달할 수 있습니다.")}
                    </div>
                  </div>
                  <Switch checked={diagDetail} onCheckedChange={setDiagDetail} disabled={exportingDiag} />
                </div>
                <Button size="sm" variant="outline" onClick={exportDiagnostics} disabled={!loaded || exportingDiag}>
                  {exportingDiag ? tfNow("fd.exporting", "내보내는 중…") : tfNow("settings.i322", "진단 번들 내보내기(zip)")}
                </Button>
              </CardContent>
            </Card>
          </div>
        </section>
      </div>
    </div>
  );
}
