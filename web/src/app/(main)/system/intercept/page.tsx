"use client";

import * as React from "react";

import { BotIcon, ListFilterIcon, PencilIcon, PlusIcon, ShieldAlertIcon, Trash2Icon } from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Separator } from "@/components/ui/separator";
import { Sheet, SheetContent, SheetDescription, SheetFooter, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Switch } from "@/components/ui/switch";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Textarea } from "@/components/ui/textarea";
import { api } from "@/lib/api";
import { displayBuiltinZh } from "@/lib/i18n/builtin-labels";
import { tfNow } from "@/lib/i18n/now";
import type {
  InterceptAction,
  InterceptRule,
  JudgeConfig,
  JudgeDayUsage,
  JudgeUsage,
  LLMProfile,
  Tool,
} from "@/lib/types";

// fmtTokens는 token 수를 짧은 표기(1.2k / 3.4M)로 줄인다. 승인 사용량 통계에 쓴다.
function fmtTokens(n: number): string {
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(1)}M`;
  if (n >= 1000) return `${(n / 1000).toFixed(1)}k`;
  return String(n);
}

// JudgeStat은 통계 숫자 한 칸(라벨 + 값)이다.
function JudgeStat({ label, value }: { label: string; value: string }) {
  return (
    <div className="rounded-lg border bg-muted/20 px-3 py-2">
      <div className="text-[10px] text-muted-foreground">{label}</div>
      <div className="mt-0.5 font-semibold text-lg tabular-nums">{value}</div>
    </div>
  );
}

// JudgeSparkbars는 최근 N일의 일별 소모(입력+출력)를 순수 div로 그린 미니 막대그래프로, 차트 라이브러리 의존을 피한다.
function JudgeSparkbars({ daily }: { daily: JudgeDayUsage[] }) {
  const max = Math.max(1, ...daily.map((d) => d.input_tokens + d.output_tokens));
  return (
    <div className="flex h-16 items-end gap-0.5">
      {daily.map((d) => {
        const total = d.input_tokens + d.output_tokens;
        const h = Math.max(2, Math.round((total / max) * 100));
        return (
          <div
            key={d.date}
            title={tfNow("icept.i030", "{date} · {calls}회 · {total} tokens", {
              date: d.date,
              calls: d.calls,
              total: fmtTokens(total),
            })}
            className="min-w-[2px] flex-1 rounded-sm bg-violet-500/60 hover:bg-violet-500"
            style={{ height: `${h}%` }}
          />
        );
      })}
    </div>
  );
}

// ---- tool scope ----

// SDK tools are intentionally not seeded into the DB (they apply to every agent
// and have no per-agent binding). We hardcode them here so they still appear in
// the scope dialog.
function sdkTool(key: string, description: string): Tool {
  return { key, system: true, description, schema: {}, agents: [], enabled: true, kind: "builtin" };
}

const SDK_EXEC: Tool[] = [
  sdkTool("Bash", tfNow("icept.i031", "셸에서 명령 실행")),
  sdkTool("WebFetch", tfNow("icept.i032", "HTTP/HTTPS 요청(프록시 지원)")),
  sdkTool("web_search", tfNow("icept.i033", "웹 검색")),
  sdkTool("shell_open", tfNow("icept.i034", "지속 PTY 세션 열기")),
  sdkTool("shell_send", tfNow("icept.i035", "대화형 세션에 입력 전송")),
  sdkTool("shell_read", tfNow("icept.i036", "대화형 세션 출력 읽기")),
  sdkTool("shell_close", tfNow("icept.i037", "대화형 세션 닫기")),
  sdkTool("shell_list", tfNow("icept.i038", "모든 대화형 세션 나열")),
];

const SDK_WRITE: Tool[] = [
  sdkTool("Write", tfNow("icept.i039", "파일 쓰기")),
  sdkTool("Edit", tfNow("icept.i040", "파일 편집(정확한 치환)")),
  sdkTool("MultiEdit", tfNow("icept.i041", "파일 일괄 편집")),
];

const SDK_KEYS = new Set([...SDK_EXEC, ...SDK_WRITE].map((t) => t.key));

function groupTools(dbTools: Tool[]) {
  const sys: Tool[] = [],
    custom: Tool[] = [];
  for (const t of dbTools) {
    if (SDK_KEYS.has(t.key)) continue; // already covered by hardcoded groups
    if (t.system) sys.push(t);
    else custom.push(t);
  }
  return [
    { label: tfNow("icept.i042", "실행류"), tools: SDK_EXEC },
    { label: tfNow("icept.i043", "쓰기/편집류"), tools: SDK_WRITE },
    { label: tfNow("icept.i044", "시스템 도구"), tools: sys },
    { label: tfNow("icept.i045", "커스텀 도구"), tools: custom },
  ].filter((g) => g.tools.length > 0);
}

// ---- form state ----

type RuleForm = {
  name: string;
  enabled: boolean;
  priority: number;
  match_target: "tool_name" | "tool_input";
  match_type: "string" | "regex";
  // 적용 도구. 빈 배열 = 도구 제한 없음(기본값, 기존 동작과 같음). tool_input 대상에서만 쓴다.
  tool_scope: string[];
  pattern: string;
  action: InterceptAction;
  message: string;
  timeout_enabled: boolean;
  timeout_seconds: number;
  timeout_action: "deny" | "allow";
};

const defaultForm = (): RuleForm => ({
  name: "",
  enabled: true,
  priority: 0,
  match_target: "tool_name",
  match_type: "string",
  tool_scope: [],
  pattern: "",
  action: "deny",
  message: "",
  timeout_enabled: true,
  timeout_seconds: 180,
  timeout_action: "allow",
});

// ---- small components ----

function ActionBadge({ action }: { action: InterceptAction }) {
  if (action === "allow") return <Badge variant="secondary">{tfNow("tasks.i106", "허용")}</Badge>;
  if (action === "deny") return <Badge variant="destructive">{tfNow("tasks.i105", "금지")}</Badge>;
  if (action === "judge") return <Badge variant="default">{tfNow("icept.i046", "Agent 판단")}</Badge>;
  return (
    <Badge variant="outline" className="border-amber-400 text-amber-600">
      {tfNow("icept.i047", "요청")}
    </Badge>
  );
}

function Field({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="space-y-1.5">
      <Label className="font-medium text-muted-foreground text-xs uppercase tracking-wide">{label}</Label>
      {children}
    </div>
  );
}

// ---- LLM fallback judge card ----

const FOLLOW_ACTIVE = "0"; // profile_id 0 = 활성/기본 설정을 따름

const defaultJudge = (): JudgeConfig => ({
  enabled: false,
  profile_id: 0,
  prompt: "",
  timeout_seconds: 180,
  fail_action: "ask",
  ask_timeout_seconds: 180,
  ask_timeout_action: "allow",
});

function JudgeCard() {
  const [cfg, setCfg] = React.useState<JudgeConfig>(defaultJudge());
  const [profiles, setProfiles] = React.useState<LLMProfile[]>([]);
  const [loading, setLoading] = React.useState(true);
  const [saving, setSaving] = React.useState(false);
  const [usage, setUsage] = React.useState<JudgeUsage | null>(null);

  // 승인 사용량 통계: 실패해도 설정 페이지를 막지 않으며 켜져 있을 때만 가져온다.
  const loadUsage = React.useCallback(async () => {
    try {
      setUsage(await api.interceptJudgeUsage(30));
    } catch {
      // 무시: 통계를 쓸 수 없어도 설정 편집에 영향이 없어야 한다
    }
  }, []);

  const load = React.useCallback(async () => {
    setLoading(true);
    try {
      const [j, ps] = await Promise.all([api.interceptGetJudgeConfig(), api.llmProfiles()]);
      setCfg(j);
      setProfiles(ps);
    } catch (e) {
      toast.error(tfNow("icept.i048", "모델 폴백 구성 로드 실패: {message}", { message: (e as Error).message }));
    } finally {
      setLoading(false);
    }
  }, []);

  React.useEffect(() => {
    load();
  }, [load]);

  // 켜진 뒤(첫 로드에서 스위치가 true로 읽힌 경우 포함) 승인 사용량 통계를 가져온다.
  React.useEffect(() => {
    if (cfg.enabled) loadUsage();
  }, [cfg.enabled, loadUsage]);

  function patch(p: Partial<JudgeConfig>) {
    setCfg((c) => ({ ...c, ...p }));
  }

  async function save() {
    setSaving(true);
    try {
      await api.interceptSetJudgeConfig(cfg);
      toast.success(tfNow("icept.i049", "모델 폴백 구성 저장됨"));
      await load(); // 다시 읽기: 프롬프트를 비웠다면 내장 템플릿으로 채운다
    } catch (e) {
      toast.error(tfNow("icept.i050", "저장 실패: {message}", { message: (e as Error).message }));
    } finally {
      setSaving(false);
    }
  }

  async function restorePrompt() {
    // 프롬프트를 비우고 저장 → 서버가 다음에 내장 템플릿 전문을 돌려주면 입력란에 다시 채운다.
    setSaving(true);
    try {
      await api.interceptSetJudgeConfig({ ...cfg, prompt: "" });
      const j = await api.interceptGetJudgeConfig();
      setCfg(j);
      toast.success(tfNow("icept.i051", "내장 기본 템플릿 복원됨"));
    } catch (e) {
      toast.error(tfNow("icept.i052", "복원 실패: {message}", { message: (e as Error).message }));
    } finally {
      setSaving(false);
    }
  }

  return (
    <div className="space-y-4">
      {/* 활성화 스위치 — 별도 강조 바 */}
      <div
        className={`flex items-center justify-between gap-3 rounded-lg border px-4 py-3 ${
          cfg.enabled ? "border-violet-400/50 bg-violet-50/40 dark:bg-violet-950/20" : "bg-muted/40"
        }`}
      >
        <div className="flex items-center gap-2.5">
          <BotIcon className={`h-5 w-5 shrink-0 ${cfg.enabled ? "text-violet-600" : "text-muted-foreground"}`} />
          <div>
            <p className="font-semibold text-sm leading-tight">{tfNow("icept.i053", "모델 폴백 승인")}</p>
            <p className="mt-0.5 text-muted-foreground text-xs">
              {tfNow("icept.i235", "에서")}<span className="font-medium text-foreground">{tfNow("icept.i054", "차단 범위")}</span>
              {tfNow("icept.i055", "내부, 그리고")}
              <span className="font-medium text-foreground">{tfNow("icept.i056", "일치한 차단 규칙 없음")}</span>
              {tfNow("icept.i236", "모델은 명령이 내려진 후에만 의미론적 판단(해제/수동으로 전환/차단)을 내립니다.")}
            </p>
          </div>
        </div>
        <div className="flex shrink-0 items-center gap-2">
          <span className="text-muted-foreground text-xs">
            {cfg.enabled ? tfNow("icept.i057", "활성") : tfNow("sync.i015", "비활성")}
          </span>
          <Switch checked={cfg.enabled} disabled={loading} onCheckedChange={(v) => patch({ enabled: v })} />
        </div>
      </div>

      {/* 승인 Token 사용량 통계(전역 누적, 모델 설정과 별개) */}
      {cfg.enabled && usage && (
        <Card>
          <CardContent className="p-4">
            <div className="mb-3 flex items-center justify-between">
              <div>
                <p className="font-medium text-sm">{tfNow("icept.i058", "승인 Token 사용량")}</p>
                <p className="text-muted-foreground text-xs">
                  {tfNow("icept.i237", "모델 승인의 누적 사용량은 개별적으로(근로자=판사) 측정되며, 각 모델 구성의 통계와 혼합되지 않습니다.")}
                </p>
              </div>
              <Button variant="ghost" size="sm" className="h-7 text-xs" onClick={loadUsage}>
                {tfNow("common.refresh", "새로 고침")}
              </Button>
            </div>
            <div className="grid grid-cols-2 gap-3 sm:grid-cols-5">
              <JudgeStat label={tfNow("icept.i059", "승인 호출")} value={usage.calls.toLocaleString()} />
              <JudgeStat label={tfNow("icept.i060", "입력 Token")} value={fmtTokens(usage.input_tokens)} />
              <JudgeStat label={tfNow("icept.i061", "출력 Token")} value={fmtTokens(usage.output_tokens)} />
              <JudgeStat label={tfNow("dashboard.cacheRead", "캐시 읽기")} value={fmtTokens(usage.cache_read_tokens)} />
              <JudgeStat label={tfNow("icept.i062", "캐시 쓰기")} value={fmtTokens(usage.cache_write_tokens)} />
            </div>
            {usage.daily.length > 0 && (
              <div className="mt-4">
                <p className="mb-2 text-[10px] text-muted-foreground uppercase tracking-wider">
                  {tfNow("icept.i238", "지난 30일 동안의 일일 소비(입력 + 출력)")}
                </p>
                <JudgeSparkbars daily={usage.daily} />
              </div>
            )}
          </CardContent>
        </Card>
      )}

      {cfg.enabled && (
        <div className="grid gap-4 lg:grid-cols-5">
          {/* 왼쪽: 프롬프트 편집기(바로 펼침, 주 영역) */}
          <Card className="lg:col-span-3">
            <CardContent className="flex h-full flex-col gap-2 p-4">
              <div className="flex items-center justify-between">
                <div>
                  <p className="font-medium text-sm">{tfNow("icept.i063", "승인 프롬프트")}</p>
                  <p className="text-muted-foreground text-xs">
                    {tfNow("icept.i064", "모델이 이를 바탕으로 ALLOW / ASK / DENY 판정 — 직접 편집 가능")}
                  </p>
                </div>
                <Button variant="ghost" size="sm" className="h-7 text-xs" onClick={restorePrompt} disabled={saving}>
                  {tfNow("icept.i239", "기본 템플릿 복원")}
                </Button>
              </div>
              <Textarea
                className="min-h-[22rem] flex-1 resize-none font-mono text-xs leading-relaxed"
                value={cfg.prompt}
                onChange={(e) => patch({ prompt: e.target.value })}
                placeholder={tfNow("icept.i065", "비우면 내장 템플릿 사용")}
                spellCheck={false}
              />
              <p className="text-right text-[11px] text-muted-foreground">{cfg.prompt.length} {tfNow("icept.i240", "자")}</p>
            </CardContent>
          </Card>

          {/* 오른쪽: 판정 매개변수(설정 열) */}
          <Card className="lg:col-span-2">
            <CardContent className="space-y-5 p-4">
              <div className="space-y-4">
                <p className="font-semibold text-[10px] text-muted-foreground uppercase tracking-wider">
                  {tfNow("icept.i066", "판정 모델과 정책")}
                </p>
                <Field label={tfNow("icept.i067", "승인 모델")}>
                  <Select value={String(cfg.profile_id || 0)} onValueChange={(v) => patch({ profile_id: Number(v) })}>
                    <SelectTrigger>
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value={FOLLOW_ACTIVE}>{tfNow("icept.i068", "활성 구성 따름")}</SelectItem>
                      {profiles.map((p) => (
                        <SelectItem key={p.id} value={p.id}>
                          {p.name}（{p.model}）
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </Field>
                <Field label={tfNow("icept.i069", "모델 판정 타임아웃(초)")}>
                  <Input
                    type="number"
                    min={1}
                    value={cfg.timeout_seconds}
                    onChange={(e) => {
                      const n = parseInt(e.target.value, 10);
                      if (n > 0) patch({ timeout_seconds: n });
                    }}
                  />
                  <p className="text-muted-foreground mt-1 text-xs">
                    {tfNow("icept.i241", "사고 모델(적응적 사고를 강요하는 모델)의 판단 시간은 명령의 길이에 따라 다릅니다. 짧은 명령의 경우 몇 초이고 긴 명령(수백 또는 수천 개의 문자로 구성된 쉘 스크립트)의 경우 훨씬 더 깁니다. 텍스트가 비어 있으면 재시도를 위해 예산이 늘어납니다. 너무 짧으면 \"모델이 실제로 결정할 수 있음\"이 시간 초과 실패로 잘못 판단됩니다. 기본값은 180초입니다.")}
                  </p>
                </Field>
                <Field label={tfNow("icept.i070", "모델 실패 시(오류/타임아웃/파싱 불가)")}>
                  <Select
                    value={cfg.fail_action}
                    onValueChange={(v) => patch({ fail_action: v as JudgeConfig["fail_action"] })}
                  >
                    <SelectTrigger>
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="ask">{tfNow("icept.i071", "사람에게 승인 요청(권장)")}</SelectItem>
                      <SelectItem value="allow">{tfNow("status.audit.allow", "허용")}</SelectItem>
                      <SelectItem value="deny">{tfNow("status.audit.block", "차단")}</SelectItem>
                    </SelectContent>
                  </Select>
                  <span className="text-muted-foreground text-xs">
                    {tfNow("icept.i242", "모델이 실패하면 \"릴리스\"는 레벨이 자동으로 열리는 것을 의미합니다(주로 구성 문제로 인해: 호환성 문제, 할당량 소진, 업스트림 5xx 등의 문제로 인해). 수동으로 전환하는 것이 좋습니다. 최소한 하나의 할 일 기록이 남습니다.")}
                  </span>
                </Field>
              </div>

              <Separator />

              <div className="space-y-4">
                <p className="font-semibold text-[10px] text-muted-foreground uppercase tracking-wider">
                  {tfNow("icept.i072", "수동 승인(모델이 「사람에게」 판정 시)")}
                </p>
                <Field label={tfNow("icept.i073", "승인 대기 타임아웃(초)")}>
                  <Input
                    type="number"
                    min={5}
                    value={cfg.ask_timeout_seconds}
                    onChange={(e) => {
                      const n = parseInt(e.target.value, 10);
                      if (n > 0) patch({ ask_timeout_seconds: n });
                    }}
                  />
                </Field>
                <Field label={tfNow("icept.i074", "타임아웃 후 기본 동작")}>
                  <Select
                    value={cfg.ask_timeout_action}
                    onValueChange={(v) => patch({ ask_timeout_action: v as JudgeConfig["ask_timeout_action"] })}
                  >
                    <SelectTrigger>
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="allow">{tfNow("icept.i075", "허용(권장 · 자리 비움 시 중단 안 됨)")}</SelectItem>
                      <SelectItem value="deny">{tfNow("status.audit.block", "차단")}</SelectItem>
                    </SelectContent>
                  </Select>
                  <span className="text-muted-foreground text-xs">
                    {tfNow("icept.i243", "수동 승인은 이를 실행하는 워커를 [동기적으로 차단]합니다. \"인터셉트\"를 선택하면 컴퓨터 앞에 있지 않을 때 전체 침투 체인이 이 명령에서 중지됩니다. \"Release\"를 선택하면 계속 실행됩니다. 이후에도 \"차단 승인\" 페이지에서 기록을 확인하고 승인할 수 있습니다.")}
                  </span>
                </Field>
              </div>
            </CardContent>
          </Card>
        </div>
      )}

      <div className="flex justify-end">
        <Button size="sm" onClick={save} disabled={saving || loading}>
          {saving ? tfNow("common.saving", "저장 중…") : tfNow("vi.saveConfig", "설정 저장")}
        </Button>
      </div>
    </div>
  );
}

// ---- page ----

export default function InterceptPage() {
  const [rules, setRules] = React.useState<InterceptRule[]>([]);
  const [loading, setLoading] = React.useState(true);
  const [open, setOpen] = React.useState(false);
  const [editing, setEditing] = React.useState<InterceptRule | null>(null);
  const [form, setForm] = React.useState<RuleForm>(defaultForm());
  const [saving, setSaving] = React.useState(false);
  const [regexErr, setRegexErr] = React.useState("");
  const [regexWarn, setRegexWarn] = React.useState(false); // true = JS로는 해석할 수 없지만 올바른 Go 문법일 수 있음

  // ---- tool scope dialog ----
  const [scopeOpen, setScopeOpen] = React.useState(false);
  const [allTools, setAllTools] = React.useState<Tool[]>([]);
  const [enabledTools, setEnabledTools] = React.useState<Set<string>>(new Set());
  const [scopeLoading, setScopeLoading] = React.useState(false);
  const [scopeSaving, setScopeSaving] = React.useState(false);
  const [scopeTools, setScopeTools] = React.useState<string[]>([]); // 페이지 머리 정보 바: 현재 차단 검사를 받는 도구

  // ---- data ----

  const loadScope = React.useCallback(async () => {
    try {
      const cfg = await api.interceptGetToolConfig();
      setScopeTools(cfg.enabled_tools);
    } catch {
      // 정보 바는 핵심이 아니므로 실패해도 조용히 넘어간다
    }
  }, []);

  const load = React.useCallback(async () => {
    try {
      const r = await api.interceptRules();
      setRules(r);
    } catch {
      toast.error(tfNow("icept.i076", "차단 규칙 로드 실패"));
    } finally {
      setLoading(false);
    }
  }, []);

  React.useEffect(() => {
    load();
    loadScope();
  }, [load, loadScope]);

  React.useEffect(() => {
    if (form.match_type !== "regex" || !form.pattern) {
      setRegexErr("");
      setRegexWarn(false);
      return;
    }
    try {
      new RegExp(form.pattern);
      setRegexErr("");
      setRegexWarn(false);
    } catch {
      // JS RegExp는 Go RE2 확장 문법(예: (?i) 인라인 flag)을 지원하지 않는다.
      // 미리보기 검증 실패일 뿐 Go 쪽에서 무효라는 뜻은 아니다. 최종 검증은 서버에 맡긴다.
      setRegexErr("");
      setRegexWarn(true);
    }
  }, [form.pattern, form.match_type]);

  // ---- rule handlers ----

  function set(patch: Partial<RuleForm>) {
    setForm((f) => ({ ...f, ...patch }));
  }

  function openNew() {
    setEditing(null);
    setForm(defaultForm());
    setRegexErr("");
    setOpen(true);
  }

  function openEdit(rule: InterceptRule) {
    setEditing(rule);
    setForm({
      name: rule.name,
      enabled: rule.enabled,
      priority: rule.priority,
      match_target: rule.match_target,
      match_type: rule.match_type,
      tool_scope: rule.tool_scope ?? [],
      pattern: rule.pattern,
      action: rule.action,
      message: rule.message,
      timeout_enabled: rule.timeout_enabled,
      timeout_seconds: rule.timeout_seconds,
      timeout_action: rule.timeout_action,
    });
    setRegexErr("");
    setOpen(true);
  }

  async function handleSave() {
    if (!form.name.trim()) {
      toast.error(tfNow("icept.i077", "이름 필수"));
      return;
    }
    if (!form.pattern.trim()) {
      toast.error(tfNow("icept.i078", "패턴 필수"));
      return;
    }
    if (regexErr) {
      toast.error(tfNow("icept.i079", "정규식 구문 오류"));
      return;
    }
    setSaving(true);
    try {
      if (editing) {
        await api.updateInterceptRule(editing.id, form);
        toast.success(tfNow("icept.i012", "규칙 업데이트됨"));
      } else {
        await api.createInterceptRule(form);
        toast.success(tfNow("icept.i013", "규칙 생성됨"));
      }
      setOpen(false);
      await load();
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setSaving(false);
    }
  }

  async function handleDelete(id: number) {
    try {
      await api.deleteInterceptRule(id);
      toast.success(tfNow("icept.i016", "규칙 삭제됨"));
      await load();
    } catch (e) {
      toast.error((e as Error).message);
    }
  }

  async function handleToggle(rule: InterceptRule) {
    try {
      await api.toggleInterceptRule(rule.id, !rule.enabled);
      await load();
    } catch (e) {
      toast.error((e as Error).message);
    }
  }

  // ---- scope handlers ----

  async function openScope() {
    setScopeOpen(true);
    setScopeLoading(true);
    try {
      const [tools, cfg] = await Promise.all([api.tools(), api.interceptGetToolConfig()]);
      setAllTools(tools);
      setEnabledTools(new Set(cfg.enabled_tools));
    } catch (e) {
      toast.error(tfNow("icept.i080", "로드 실패: {message}", { message: (e as Error).message }));
    } finally {
      setScopeLoading(false);
    }
  }

  function toggleTool(key: string, val: boolean) {
    setEnabledTools((prev) => {
      const next = new Set(prev);
      if (val) next.add(key);
      else next.delete(key);
      return next;
    });
  }

  async function saveScope() {
    setScopeSaving(true);
    try {
      await api.interceptSetToolConfig([...enabledTools]);
      toast.success(tfNow("icept.i081", "차단 범위 저장됨"));
      setScopeTools([...enabledTools]);
      setScopeOpen(false);
    } catch (e) {
      toast.error(tfNow("icept.i050", "저장 실패: {message}", { message: (e as Error).message }));
    } finally {
      setScopeSaving(false);
    }
  }

  const toolGroups = React.useMemo(() => groupTools(allTools), [allTools]);

  // ---- render ----

  return (
    <div className="flex flex-1 flex-col gap-4 md:gap-6">
      {/* ---- header ---- */}
      <div className="flex items-center gap-2.5 rounded-xl bg-card px-5 py-4 ring-1 ring-foreground/10 shadow-xs">
        <ShieldAlertIcon className="h-5 w-5 shrink-0" />
        <div>
          <h1 className="font-semibold text-lg leading-tight">{tfNow("icept.i082", "명령 차단")}</h1>
          <p className="mt-0.5 text-muted-foreground text-sm">
            {tfNow("icept.i244", "도구가 실행되기 전에 차단 규칙에 따라 일치됩니다. unhit 명령은 최종 판단을 위해 모델에 넘겨질 수 있습니다.")}
          </p>
        </div>
      </div>

      {/* ---- 차단 범위 정보 바(규칙 일치와 모델 폴백이 공유: 범위 밖 도구에는 둘 다 개입하지 않음) ---- */}
      <div
        className={`flex items-center justify-between gap-3 rounded-lg border px-4 py-2.5 ${
          scopeTools.length === 0 ? "border-amber-400/60 bg-amber-50/50 dark:bg-amber-950/20" : "bg-muted/40"
        }`}
      >
        <div className="flex min-w-0 items-center gap-2 text-sm">
          <ListFilterIcon className="h-4 w-4 shrink-0 text-muted-foreground" />
          <span className="shrink-0 font-medium">{tfNow("icept.i054", "차단 범위")}</span>
          {scopeTools.length === 0 ? (
            <span className="text-amber-700 dark:text-amber-500">
              {tfNow("icept.i229", "활성화된 도구 없음 — 인터셉트 규칙과 모델 폴백 모두 적용되지 않습니다")}
            </span>
          ) : (
            <>
              <Badge variant="secondary" className="shrink-0">
                {scopeTools.length} {tfNow("sync.i038", "개 도구")}
              </Badge>
              <span className="truncate text-muted-foreground" title={scopeTools.join("、")}>
                {scopeTools.join("、")}
              </span>
            </>
          )}
        </div>
        <Button
          variant={scopeTools.length === 0 ? "default" : "outline"}
          size="sm"
          className="shrink-0"
          onClick={openScope}
        >
          <ListFilterIcon className="h-4 w-4" />
          {tfNow("icept.i245", "범위 조정")}
        </Button>
      </div>

      <Tabs defaultValue="rules" className="flex-1">
        <TabsList>
          <TabsTrigger value="rules">{tfNow("nav.intercept", "차단 규칙")}</TabsTrigger>
          <TabsTrigger value="judge">{tfNow("llm.tabProfiles", "모델 설정")}</TabsTrigger>
        </TabsList>

        {/* ---- tab: 차단 규칙 ---- */}
        <TabsContent value="rules" className="mt-4 flex flex-col gap-4">
          <div className="flex items-center justify-between gap-3">
            <p className="text-muted-foreground text-xs">
              {tfNow("icept.i230", "우선순위(숫자가 클수록 먼저)대로 건별 매칭, 첫 번째 매칭 규칙 적용")}
            </p>
            <Button onClick={openNew} size="sm" className="shrink-0">
              <PlusIcon className="h-4 w-4" />
              {tfNow("icept.i094", "새 규칙")}
            </Button>
          </div>

          <Card>
            <CardContent className="p-0">
              {loading ? (
                <p className="p-6 text-muted-foreground text-sm">{tfNow("common.loading", "불러오는 중…")}</p>
              ) : rules.length === 0 ? (
                <div className="flex flex-col items-center justify-center gap-2 py-16 text-center">
                  <ShieldAlertIcon className="h-8 w-8 text-muted-foreground/40" />
                  <p className="text-muted-foreground text-sm">{tfNow("icept.i083", "규칙 없음")}</p>
                  <Button size="sm" variant="outline" onClick={openNew}>
                    <PlusIcon className="h-4 w-4" />
                    {tfNow("icept.i234", "첫 번째 규칙 만들기")}
                  </Button>
                </div>
              ) : (
                <Table>
                  <TableHeader>
                    <TableRow className="hover:bg-transparent">
                      <TableHead className="w-[72px]">{tfNow("icept.i084", "우선순위")}</TableHead>
                      <TableHead>{tfNow("tasks.table.name", "이름")}</TableHead>
                      <TableHead className="w-[90px]">{tfNow("tasks.table.goal", "목표")}</TableHead>
                      <TableHead className="w-[80px]">{tfNow("tasks.i071", "유형")}</TableHead>
                      <TableHead>{tfNow("icept.i085", "패턴")}</TableHead>
                      <TableHead className="w-[72px]">{tfNow("icept.i086", "정책")}</TableHead>
                      <TableHead className="w-[64px] text-center">{tfNow("icept.i020", "활성")}</TableHead>
                      <TableHead className="w-[80px]" />
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {rules.map((rule) => (
                      <TableRow key={rule.id} className={!rule.enabled ? "opacity-40" : ""}>
                        <TableCell>
                          <span className="font-mono text-xs tabular-nums">{rule.priority}</span>
                        </TableCell>
                        <TableCell className="font-medium text-sm">{displayBuiltinZh(rule.name)}</TableCell>
                        <TableCell>
                          <span className="text-muted-foreground text-xs">
                            {rule.match_target === "tool_name"
                              ? tfNow("icept.i087", "도구명")
                              : tfNow("icept.i088", "입력 내용")}
                          </span>
                        </TableCell>
                        <TableCell>
                          <span className="text-muted-foreground text-xs">
                            {rule.match_type === "regex" ? tfNow("icept.i089", "정규식") : tfNow("icept.i090", "문자열")}
                          </span>
                        </TableCell>
                        <TableCell className="max-w-[220px]">
                          <code className="block truncate rounded bg-muted px-1.5 py-0.5 font-mono text-xs">
                            {rule.pattern}
                          </code>
                        </TableCell>
                        <TableCell>
                          <ActionBadge action={rule.action} />
                          {/*
                        시간 초과 정책은 이제 **실제로 적용**되므로 명시적으로 보여야 한다.

                        2026-10-22 이전에는 규칙의 timeout_enabled/seconds/action이
                        죽은 필드였다. 화면에는 '60초 시간 초과 / 시간 초과 후 deny'로 보였지만 실제로 적용된
                        것은 전역의 '180초 / 실패 시 사람에게 넘김'이라 사용자가 보는 것과 실제 동작이
                        달랐다. 지금은 규칙 자체의 선언이 전역보다 우선하므로 사용자가
                        '이 규칙이 스스로 어떻게 처리하는지' 볼 수 있어야 한다.
                      */}
                          <div className="mt-1 whitespace-nowrap text-[10px] text-muted-foreground">
                            {rule.timeout_enabled
                              ? tfNow("icept.i091", "타임아웃 {timeoutSeconds}s → {allow}", {
                                  timeoutSeconds: rule.timeout_seconds,
                                  allow:
                                    rule.timeout_action === "allow"
                                      ? tfNow("status.audit.allow", "허용")
                                      : tfNow("assets.reject", "거부"),
                                })
                              : tfNow("icept.i092", "타임아웃은 전역 구성 사용")}
                          </div>
                        </TableCell>
                        <TableCell className="text-center">
                          <Switch checked={rule.enabled} onCheckedChange={() => handleToggle(rule)} />
                        </TableCell>
                        <TableCell>
                          <div className="flex items-center justify-end gap-0.5">
                            <Button size="icon" variant="ghost" className="h-7 w-7" onClick={() => openEdit(rule)}>
                              <PencilIcon className="h-3.5 w-3.5" />
                            </Button>
                            <Button
                              size="icon"
                              variant="ghost"
                              className="h-7 w-7 text-destructive hover:text-destructive"
                              onClick={() => handleDelete(rule.id)}
                            >
                              <Trash2Icon className="h-3.5 w-3.5" />
                            </Button>
                          </div>
                        </TableCell>
                      </TableRow>
                    ))}
                  </TableBody>
                </Table>
              )}
            </CardContent>
          </Card>
        </TabsContent>

        {/* ---- tab: 모델 설정 ---- */}
        <TabsContent value="judge" className="mt-4">
          <JudgeCard />
        </TabsContent>
      </Tabs>

      {/* ---- editor sheet ---- */}
      <Sheet open={open} onOpenChange={setOpen}>
        <SheetContent side="right" className="flex flex-col gap-0 p-0 sm:max-w-md">
          <SheetHeader className="border-b px-6 py-4">
            <SheetTitle>{editing ? tfNow("icept.i093", "규칙 편집") : tfNow("icept.i094", "새 규칙")}</SheetTitle>
            <SheetDescription className="text-xs">
              {tfNow("icept.i231", "우선순위가 클수록 먼저 매칭; 첫 매칭 규칙 적용, 이후는 건너뜀")}
            </SheetDescription>
          </SheetHeader>

          <div className="min-h-0 flex-1 space-y-5 overflow-y-auto px-6 py-5">
            <Field label={tfNow("tasks.table.name", "이름")}>
              <Input
                placeholder={tfNow("icept.i095", "규칙 이름 지정")}
                value={form.name}
                onChange={(e) => set({ name: e.target.value })}
              />
            </Field>

            <Field label={tfNow("icept.i096", "우선순위(숫자가 클수록 먼저 매칭)")}>
              <Input
                type="number"
                value={form.priority}
                onChange={(e) => set({ priority: parseInt(e.target.value, 10) || 0 })}
              />
            </Field>

            <Separator />

            <Field label={tfNow("icept.i097", "일치 대상")}>
              <Select
                value={form.match_target}
                onValueChange={(v) => set({ match_target: v as RuleForm["match_target"] })}
              >
                <SelectTrigger>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="tool_name">{tfNow("icept.i098", "도구명(tool_name)")}</SelectItem>
                  <SelectItem value="tool_input">{tfNow("icept.i099", "입력 내용(tool_input JSON)")}</SelectItem>
                </SelectContent>
              </Select>
            </Field>

            {form.match_target === "tool_input" && (
              <Field label={tfNow("icept.i100", "적용 도구(비우면 전체 도구)")}>
                <Input
                  value={form.tool_scope.join(", ")}
                  onChange={(e) =>
                    set({
                      tool_scope: e.target.value
                        .split(",")
                        .map((s) => s.trim())
                        .filter(Boolean),
                    })
                  }
                  placeholder={tfNow("icept.i101", "비우면 모든 도구에 적용; 셸류는 예: Bash, shell_open")}
                />
                <p className="text-muted-foreground text-xs">
                  {tfNow("icept.i246", "파일 작성 도구의 텍스트에 나타나는 것과 동일한 텍스트가 데이터이고, 명령 필드에 나타나는 텍스트가 명령입니다. 보고서 본문에 의해 실수로 트리거되는 것을 방지하려면 명령 규칙에 대한 도구 목록을 채우십시오.")}
                </p>
              </Field>
            )}

            <Field label={tfNow("icept.i024", "일치 유형")}>
              <Select value={form.match_type} onValueChange={(v) => set({ match_type: v as RuleForm["match_type"] })}>
                <SelectTrigger>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="string">{tfNow("icept.i102", "문자열 포함")}</SelectItem>
                  <SelectItem value="regex">{tfNow("icept.i103", "정규식")}</SelectItem>
                </SelectContent>
              </Select>
            </Field>

            <Field label={tfNow("icept.i085", "패턴")}>
              <Input
                placeholder={form.match_type === "regex" ? "^Bash$" : "rm -rf"}
                value={form.pattern}
                onChange={(e) => set({ pattern: e.target.value })}
                className={regexErr ? "border-destructive focus-visible:ring-destructive" : ""}
              />
              {regexErr && <p className="mt-1 text-destructive text-xs">{regexErr}</p>}
              {regexWarn && (
                <p className="mt-1 text-amber-600 text-xs">
                  {tfNow("icept.i104", "Go RE2 확장 구문 포함(예:")} <code className="font-mono">(?i)</code>
                  {tfNow("icept.i105", ") — 브라우저 미리보기 불가, 제출 후 서버에서 검증")}
                </p>
              )}
            </Field>

            <Separator />

            <Field label={tfNow("icept.i106", "차단 정책")}>
              <Select value={form.action} onValueChange={(v) => set({ action: v as InterceptAction })}>
                <SelectTrigger>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="allow">{tfNow("icept.i107", "허용 — 통과, 이후 규칙 건너뜀")}</SelectItem>
                  <SelectItem value="deny">{tfNow("icept.i108", "금지 — 차단하고 거부 메시지를 모델에 반환")}</SelectItem>
                  <SelectItem value="ask">{tfNow("icept.i109", "사용자에게 요청 — 승인 대기")}</SelectItem>
                  <SelectItem value="judge">
                    {tfNow("icept.i110", "Agent 판단 — 히트 후 모델이 위험을 평가해 결정")}
                  </SelectItem>
                </SelectContent>
              </Select>
            </Field>

            {form.action === "judge" && (
              <div className="rounded-md border border-blue-500/30 bg-blue-500/5 p-3 text-xs">
                <p className="mb-1 font-medium text-blue-600 dark:text-blue-400">{tfNow("icept.i046", "Agent 판단")}</p>
                <p className="text-muted-foreground">
                  {tfNow("icept.i247", "적중 후 \"모델 구성\"에서 판단 모델을 호출합니다. 읽기 전용/정상 침투 동작이 해제되고, 실제 자산을 직접 파괴하는 동작 차단이 수행되며, 결정이 정확하지 않은 경우 수동 동작만 수행됩니다. LLM 호출이 한 번 더 발생합니다(시간 초과, 실패 정책 및 사용 통계는 모두 \"모델 구성\"으로 이동함). 전체 승인 스위치가 꺼진 경우에도 이 규칙은 계속 적용됩니다.")}
                </p>
              </div>
            )}

            {form.action !== "allow" && form.action !== "judge" && (
              <Field
                label={
                  form.action === "deny"
                    ? tfNow("icept.i111", "거부 메시지(모델에 반환)")
                    : tfNow("icept.i112", "승인 설명(선택)")
                }
              >
                <Textarea
                  placeholder={form.action === "deny" ? tfNow("icept.i113", "보안 정책에 의해 차단됨") : ""}
                  value={form.message}
                  onChange={(e) => set({ message: e.target.value })}
                  rows={2}
                  className="resize-none"
                />
              </Field>
            )}

            {form.action === "ask" && (
              <>
                <Separator />
                <div className="flex items-center justify-between">
                  <div>
                    <p className="font-medium text-sm">{tfNow("icept.i114", "승인 타임아웃 활성화")}</p>
                    <p className="text-muted-foreground text-xs">{tfNow("icept.i115", "타임아웃 시 자동 처리, 대기 안 함")}</p>
                  </div>
                  <Switch checked={form.timeout_enabled} onCheckedChange={(v) => set({ timeout_enabled: v })} />
                </div>
                {form.timeout_enabled && (
                  <div className="flex items-end gap-3">
                    <Field label={tfNow("icept.i116", "타임아웃(초)")}>
                      <Input
                        type="number"
                        min={5}
                        className="w-28"
                        value={form.timeout_seconds}
                        onChange={(e) => {
                          const n = parseInt(e.target.value, 10);
                          if (n > 0) set({ timeout_seconds: n });
                        }}
                      />
                    </Field>
                    <Field label={tfNow("icept.i117", "타임아웃 동작")}>
                      <Select
                        value={form.timeout_action}
                        onValueChange={(v) => set({ timeout_action: v as "deny" | "allow" })}
                      >
                        <SelectTrigger className="w-32">
                          <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                          <SelectItem value="deny">{tfNow("icept.i118", "자동 거부")}</SelectItem>
                          <SelectItem value="allow">{tfNow("icept.i119", "자동 허용")}</SelectItem>
                        </SelectContent>
                      </Select>
                    </Field>
                  </div>
                )}
              </>
            )}

            <Separator />

            <div className="flex items-center gap-3">
              <Switch id="rule-enabled" checked={form.enabled} onCheckedChange={(v) => set({ enabled: v })} />
              <Label htmlFor="rule-enabled" className="cursor-pointer">
                {tfNow("icept.i120", "이 규칙 활성화")}
              </Label>
            </div>
          </div>

          <SheetFooter className="flex-row justify-end gap-2 border-t px-6 py-4">
            <Button variant="outline" onClick={() => setOpen(false)}>
              {tfNow("common.cancel", "취소")}
            </Button>
            <Button onClick={handleSave} disabled={saving || !!regexErr}>
              {saving ? tfNow("common.saving", "저장 중…") : tfNow("common.save", "저장")}
            </Button>
          </SheetFooter>
        </SheetContent>
      </Sheet>

      {/* ---- scope dialog ---- */}
      <Dialog open={scopeOpen} onOpenChange={setScopeOpen}>
        <DialogContent
          className="flex flex-col gap-0 overflow-hidden p-0 sm:max-w-lg"
          style={{ maxHeight: "min(80vh, 560px)" }}
        >
          <DialogHeader className="shrink-0 border-b px-6 py-4">
            <DialogTitle className="flex items-center gap-2">
              <ListFilterIcon className="h-4 w-4" />
              {tfNow("icept.i054", "차단 범위")}
            </DialogTitle>
            <DialogDescription className="text-xs">
              {tfNow("icept.i248", "차단이 활성화된 도구만 ​​규칙 일치에 들어갑니다. 다른 도구는 직접 허용됩니다.")}
            </DialogDescription>
          </DialogHeader>

          <div className="min-h-0 flex-1 space-y-5 overflow-y-auto px-6 py-4">
            {scopeLoading ? (
              <p className="py-4 text-muted-foreground text-sm">{tfNow("common.loading", "불러오는 중…")}</p>
            ) : (
              toolGroups.map((group, gi) => (
                <div key={group.label}>
                  {gi > 0 && <Separator className="mb-5" />}
                  <p className="mb-2 font-semibold text-[10px] text-muted-foreground uppercase tracking-wider">
                    {group.label}
                  </p>
                  <div className="space-y-0.5">
                    {group.tools.map((t) => (
                      <div key={t.key} className="flex items-center gap-3 rounded-md px-2 py-1.5 hover:bg-muted/50">
                        <Switch
                          id={`scope-${t.key}`}
                          checked={enabledTools.has(t.key)}
                          onCheckedChange={(v) => toggleTool(t.key, v)}
                        />
                        <label htmlFor={`scope-${t.key}`} className="min-w-0 flex-1 cursor-pointer">
                          <div className="flex items-center gap-1.5">
                            <span className="font-mono text-sm">{t.key}</span>
                            {t.kind && t.kind !== "builtin" && (
                              <Badge variant="outline" className="px-1 py-0 text-[10px]">
                                {t.kind}
                              </Badge>
                            )}
                          </div>
                          {t.description && (
                            <p className="line-clamp-1 text-[11px] text-muted-foreground">{t.description}</p>
                          )}
                        </label>
                      </div>
                    ))}
                  </div>
                </div>
              ))
            )}
          </div>

          <div className="flex shrink-0 justify-end gap-2 border-t px-6 py-3">
            <Button variant="outline" size="sm" onClick={() => setScopeOpen(false)}>
              {tfNow("common.cancel", "취소")}
            </Button>
            <Button size="sm" onClick={saveScope} disabled={scopeSaving || scopeLoading}>
              {scopeSaving ? tfNow("common.saving", "저장 중…") : tfNow("common.save", "저장")}
            </Button>
          </div>
        </DialogContent>
      </Dialog>
    </div>
  );
}
