"use client";

import * as React from "react";

import { AlertTriangleIcon, RefreshCwIcon } from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { api } from "@/lib/api";
import { tfNow } from "@/lib/i18n/now";
import type { AgentLLMRoute, LLMRouteLayer, LLMRouteProfile } from "@/lib/types";
import { cn } from "@/lib/utils";

// Read-only LLM routing panel: the static precedence chain + provider pool and
// the task-scoped runtime transition history. It never writes anything and never
// shows credentials. Absent records are stated explicitly, never rendered blank.

// 화면에는 번역된 라벨만 쓴다. 모르는 값은 원래 값으로 되돌리고, 내부 열거값을 사용자에게 그대로 던지지 않게 한다.
const LAYER_LABEL: Record<string, string> = {
  pin: tfNow("ag.i140", "작업/압축기 pin"),
  agent_binding: tfNow("ag.i141", "Agent 바인딩"),
  task_chain: tfNow("ag.i142", "작업 구성 체인"),
  global_profile: tfNow("ag.i143", "전역 활성 구성"),
  environment: tfNow("ag.i144", "환경 변수/내장"),
};
const SOURCE_LABEL: Record<string, string> = {
  agent_binding: tfNow("ag.i141", "Agent 바인딩"),
  task_chain: tfNow("ag.i142", "작업 구성 체인"),
  global_profile: tfNow("ag.i053", "전역 활성"),
  environment: tfNow("ag.i145", "환경 변수"),
  preview_override: tfNow("ag.i146", "미리보기 재정의"),
  none: tfNow("ag.i147", "미해결"),
};
const CHAIN_STATUS_LABEL: Record<string, string> = {
  ready: tfNow("ag.i148", "준비됨"),
  quota_exhausted: tfNow("ag.i149", "쿼터 소진"),
  exhausted: tfNow("ag.i150", "소진"),
  skipped: tfNow("status.delivery.skipped", "건너뜀"),
  invalid: tfNow("ag.i151", "구성 무효"),
};
const POOL_STATE_LABEL: Record<string, string> = {
  ok: tfNow("vi.ok", "정상"),
  degraded: tfNow("ag.i152", "저하"),
  tripped: tfNow("ag.i153", "차단"),
};
const MODE_LABEL: Record<string, string> = {
  automatic: tfNow("ag.i149", "쿼터 소진"),
  manual: tfNow("ag.i154", "수동 전환"),
  exhausted: tfNow("ag.i155", "체인 소진"),
};
const WORKER_LABEL: Record<string, string> = {
  planner: tfNow("ag.i156", "플래너"),
  worker: tfNow("wsh.i023", "실행"),
  mainagent: tfNow("ag.i157", "메인 어시스턴트"),
  goals: tfNow("ag.i158", "목표 분해"),
  chat: tfNow("nav.chat", "채팅"),
};
const FAILOVER_LABEL: Record<string, string> = {
  default: tfNow("ag.i159", "미트리거"),
  ready: tfNow("ag.i160", "체인 준비됨"),
  chain_exhausted: tfNow("ag.i155", "체인 소진"),
};
const label = (m: Record<string, string>, v?: string) => (v ? (m[v] ?? v) : "");

function availabilityBadge(p?: LLMRouteProfile) {
  if (!p) return null;
  if (p.availability === "ok") return null;
  return (
    <Badge variant="outline" className="border-destructive/40 px-1.5 py-0 text-[10px] text-destructive">
      {p.availability === "missing_key" ? tfNow("ag.i054", "키 없음") : tfNow("ag.i151", "구성 무효")}
    </Badge>
  );
}

function effortBadge(p?: LLMRouteProfile) {
  if (!p || !p.effort) return null;
  return (
    <Badge variant={p.effort_source === "override" ? "default" : "secondary"} className="px-1.5 py-0 text-[10px]">
      {p.effort}
      {p.effort_source === "override" ? tfNow("ag.i161", " · 재정의") : ""}
    </Badge>
  );
}

// 백엔드 precedence는 위에서 아래가 곧 우선순위다(server/llm_route.go: "Precedence, top to bottom").
// 런타임은 처음으로 쓸 수 있는 계층을 고르고 뒤의 계층은 폴백일 뿐이다: Agent 바인딩 → 작업 설정 체인 → 전역 활성 → 환경 변수/내장.
// 예외 두 가지:
//  - pin 계층은 컨텍스트 압축기만 고정한다(reason 스스로 "이 Agent의 주 호출에는 영향 없음"이라고 밝힘). 주 호출에 적용된 것으로 치지 않는다.
//  - 작업에 설정 체인이 있으면 런타임은 체인에 머문다(커서 소진/사용 불가면 곧 실패, server/task_resolution.go 참고).
//    이때 전역 활성은 쓸 수 있더라도 "실제 적용"으로 표시하면 안 된다.
function effectiveLayer(route: AgentLLMRoute): LLMRouteLayer | undefined {
  const pick = (layer: LLMRouteLayer["layer"]) => route.precedence.find((l) => l.layer === layer && l.hit);
  const binding = pick("agent_binding");
  if (binding) return binding;
  if (route.scope === "task" && route.chain.length > 0) return pick("task_chain");
  return pick("task_chain") ?? pick("global_profile") ?? pick("environment");
}

function LayerRow({ layer, effective = false }: { layer: LLMRouteLayer; effective?: boolean }) {
  const p = layer.profile;
  return (
    <div
      className={cn(
        "flex flex-wrap items-center gap-2 rounded border px-2 py-1.5",
        effective && "border-emerald-500/50 bg-emerald-500/5",
      )}
    >
      <span
        className={cn(
          "size-2 shrink-0 rounded-full",
          layer.hit ? "bg-emerald-500" : "border border-muted-foreground/50 bg-transparent",
        )}
        aria-hidden
      />
      <span className="w-28 shrink-0 text-[11px]">{label(LAYER_LABEL, layer.layer)}</span>
      {effective && <Badge className="px-1.5 py-0 text-[10px]">{tfNow("ag.i162", "실제 적용")}</Badge>}
      {layer.applies_to && (
        <Badge variant="outline" className="px-1 py-0 text-[10px]">
          {layer.applies_to}
        </Badge>
      )}
      {p ? (
        <>
          <span className="min-w-0 max-w-[200px] truncate text-xs" title={p.name}>
            {p.name}
          </span>
          <span className="text-muted-foreground font-mono text-[11px]">
            {p.format} · {p.model}
          </span>
          {availabilityBadge(p)}
          {effortBadge(p)}
        </>
      ) : (
        <span className="text-muted-foreground text-xs">{layer.reason || tfNow("ag.i163", "미적중")}</span>
      )}
      {p && layer.reason && <span className="text-muted-foreground text-[11px]">{layer.reason}</span>}
    </div>
  );
}

export function AgentLLMRoutePanel({ agentKey, active }: { agentKey: string; active: boolean }) {
  const [route, setRoute] = React.useState<AgentLLMRoute | null>(null);
  const [loading, setLoading] = React.useState(false);
  const [error, setError] = React.useState("");
  const [taskId, setTaskId] = React.useState("");
  const reqRef = React.useRef(0);

  // autoPick은 "페이지 진입/Agent 전환/오류 복구" 때만 true다. 사용자가 명시적으로
  // "정적 계층만 보기"를 골랐으면 정적 보기에 머물러야 하며 자동 작업 선택이 덮어쓰면 안 된다.
  const load = React.useCallback(
    async (tid: string, autoPick = false) => {
      const seq = ++reqRef.current;
      setLoading(true);
      setError("");
      try {
        const data = await api.agentLLMRoute(agentKey, tid ? { taskId: tid } : undefined);
        if (reqRef.current !== seq) return;
        setRoute(data);
        if (!tid && autoPick && data.tasks.length > 0) {
          const newest = data.tasks[0].id;
          setTaskId(newest);
          const withTask = await api.agentLLMRoute(agentKey, { taskId: newest });
          if (reqRef.current === seq) setRoute(withTask);
        }
      } catch (e) {
        if (reqRef.current === seq) {
          // 실패한 작업은 이미 보관됐을 수 있다. 선택을 지우고, 다시 시도하면 사용 가능한 정적/최신 작업 보기로 돌아간다.
          setTaskId("");
          setRoute(null);
          setError((e as Error).message);
        }
      } finally {
        if (reqRef.current === seq) setLoading(false);
      }
    },
    [agentKey],
  );

  React.useEffect(() => {
    if (!active) return;
    setTaskId("");
    setRoute(null);
    void load("", true);
    // Agent가 바뀌면 taskId는 이전 Agent의 것이므로 반드시 초기화한 뒤 로드한다.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [active, agentKey, load]);

  if (!active) return null;

  const effective = route ? effectiveLayer(route) : undefined;

  if (error) {
    return (
      <div className="flex flex-1 items-center justify-center rounded-lg border border-destructive/40 p-6">
        <div className="grid gap-2 text-center">
          <p className="text-destructive text-sm">{tfNow("ag.i164", "LLM 라우팅 로드 실패")}</p>
          <p className="text-muted-foreground text-xs">{error}</p>
          <Button size="sm" variant="outline" className="mx-auto w-fit" onClick={() => void load("", true)}>
            <RefreshCwIcon /> {tfNow("common.retry", "재시도")}
          </Button>
        </div>
      </div>
    );
  }

  return (
    <div className="min-h-0 flex-1 overflow-y-auto rounded-lg border p-3">
      <div className="mb-3 flex flex-wrap items-center gap-2">
        <span className="font-medium text-sm">{tfNow("ag.i165", "LLM 라우팅과 폴백")}</span>
        <Badge variant="outline" className="px-1.5 py-0 text-[10px]">
          {tfNow("tasks.i179", "읽기 전용")}
        </Badge>
        {route && (
          <>
            <Badge variant="secondary" className="px-1.5 py-0 text-[10px]">
              {route.scope === "task" ? tfNow("ag.i166", "작업 보기") : tfNow("ag.i167", "정적 보기")}
            </Badge>
            <span className="text-muted-foreground text-[11px]">
              {tfNow("shell.i214", "스냅샷")} {route.observed_at} {tfNow("shell.i215", "· 폴백 상태:")}
              {label(FAILOVER_LABEL, route.failover_state) || tfNow("ag.i159", "미트리거")}
            </span>
          </>
        )}
        <div className="ml-auto flex items-center gap-2">
          <Select
            value={taskId || "__none__"}
            onValueChange={(v) => {
              const next = v === "__none__" ? "" : v;
              setTaskId(next);
              void load(next);
            }}
          >
            <SelectTrigger className="h-7 w-64 text-xs">
              <SelectValue placeholder={tfNow("ag.i168", "작업 선택(런타임 이력)")} />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="__none__">{tfNow("ag.i169", "정적 레이어만 보기(작업 미선택)")}</SelectItem>
              {(route?.tasks ?? []).map((t) => (
                <SelectItem key={t.id} value={t.id}>
                  #{t.id} {t.name || tfNow("tasks.i414", "이름 없음")} {t.status ? `· ${t.status}` : ""}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <Button size="sm" variant="ghost" onClick={() => void load(taskId)} disabled={loading}>
            <RefreshCwIcon className={cn(loading && "animate-spin")} /> {tfNow("common.refresh", "새로 고침")}
          </Button>
        </div>
      </div>

      {!route ? (
        <p className="text-muted-foreground text-sm">
          {loading ? tfNow("common.loading", "불러오는 중…") : tfNow("ag.i170", "(데이터 없음)")}
        </p>
      ) : (
        <div className="grid gap-4">
          {route.warnings.length > 0 && (
            <div className="rounded border border-amber-500/40 bg-amber-500/5 p-2 text-[11px] text-amber-700 dark:text-amber-400">
              {route.warnings.map((w) => (
                <p key={w}>· {w}</p>
              ))}
            </div>
          )}

          <section className="grid gap-1.5">
            <h3 className="font-medium text-xs">{tfNow("ag.i171", "소스 우선순위(위 → 아래)")}</h3>
            {effective ? (
              <p className="text-[11px]">
                {tfNow("shell.i216", "실제 적용:")}
                <span className="font-medium">{label(LAYER_LABEL, effective.layer)}</span>
                {effective.profile?.name && (
                  <span className="text-muted-foreground">
                    {" · "}
                    {effective.profile.name}
                  </span>
                )}
              </p>
            ) : (
              <p className="text-destructive text-[11px]">{tfNow("ag.i172", "사용 가능한 구성 없음(실행 시 실패)")}</p>
            )}
            {route.precedence.map((l, i) => (
              <LayerRow key={`${l.layer}-${i}`} layer={l} effective={l === effective} />
            ))}
          </section>

          <section className="grid gap-1.5">
            <h3 className="font-medium text-xs">{tfNow("ag.i173", "역할별 현재 해석(정적)")}</h3>
            <div className="grid gap-1 sm:grid-cols-2">
              {Object.entries(route.roles).map(([role, r]) => (
                <div key={role} className="flex flex-wrap items-center gap-2 rounded border px-2 py-1.5">
                  <span className="w-20 shrink-0 font-mono text-[11px]">{role}</span>
                  <span className="text-xs">{r.name || "—"}</span>
                  <Badge variant="outline" className="px-1 py-0 text-[10px]">
                    {label(SOURCE_LABEL, r.source)}
                  </Badge>
                  {!r.available && (
                    <Badge
                      variant="outline"
                      className="border-destructive/40 px-1 py-0 text-[10px] text-destructive"
                      title={r.reason || undefined}
                    >
                      {r.availability === "missing_key" ? tfNow("ag.i054", "키 없음") : tfNow("he.i048", "사용 불가")}
                    </Badge>
                  )}
                  {(r.format || r.model) && (
                    <span
                      className="text-muted-foreground basis-full font-mono text-[10px]"
                      title={r.reason || undefined}
                    >
                      {[r.format, r.model].filter(Boolean).join(" · ")}
                    </span>
                  )}
                  {r.effort && (
                    <Badge
                      variant={r.effort_source === "override" ? "default" : "secondary"}
                      className="px-1 py-0 text-[10px]"
                    >
                      effort {r.effort}
                    </Badge>
                  )}
                </div>
              ))}
            </div>
          </section>

          <section className="grid gap-1.5">
            <h3 className="font-medium text-xs">{tfNow("ag.i174", "작업 구성 체인(사용자 순서; 쿼터 소진 시에만 진행)")}</h3>
            {route.chain.length === 0 ? (
              <p className="text-muted-foreground text-xs">
                {tfNow("ag.i175", "이 작업은 명시적 체인 없음 — 실행 시 바인딩/전역으로 해석.")}
              </p>
            ) : (
              route.chain.map((c) => (
                <div
                  key={`${c.profile_id}-${c.position}`}
                  className="flex flex-wrap items-center gap-2 rounded border px-2 py-1.5"
                >
                  <span className="font-mono text-[11px]">#{c.position}</span>
                  <span className="min-w-0 max-w-[200px] truncate text-xs">
                    {c.profile?.name || tfNow("ag.i176", "구성 #{profileId}", { profileId: c.profile_id })}
                  </span>
                  <span className="text-muted-foreground font-mono text-[11px]">
                    {c.profile?.format} · {c.profile?.model}
                  </span>
                  <Badge variant={c.status === "ready" ? "secondary" : "outline"} className="px-1 py-0 text-[10px]">
                    {label(CHAIN_STATUS_LABEL, c.status)}
                  </Badge>
                  {c.is_cursor && <Badge className="px-1 py-0 text-[10px]">{tfNow("ag.i177", "현재 커서")}</Badge>}
                  {availabilityBadge(c.profile)}
                  {effortBadge(c.profile)}
                  {c.last_error && (
                    <span className="text-destructive/80 text-[10px]" title={c.last_error}>
                      {c.last_error.slice(0, 60)}
                    </span>
                  )}
                </div>
              ))
            )}
          </section>

          <section className="grid gap-1.5">
            <h3 className="font-medium text-xs">
              {tfNow("shell.i217", "공급자 풀(")}{route.pool.enabled ? tfNow("icept.i057", "활성") : tfNow("sync.i015", "비활성")} {tfNow("shell.i218", "· 포함")}{" "}
              {route.pool.wraps}）
            </h3>
            <p className="text-muted-foreground text-[11px]">
              {route.pool.order}；{route.pool.note}
            </p>
            <div className="grid gap-1">
              {route.pool.members.map((m) => (
                <div key={m.profile_id} className="flex flex-wrap items-center gap-2 rounded border px-2 py-1">
                  <span className="min-w-0 max-w-[180px] truncate text-xs">{m.name}</span>
                  <span className="text-muted-foreground font-mono text-[11px]">
                    {m.format} · {m.model}
                  </span>
                  <span className="text-muted-foreground text-[11px]">priority {m.priority}</span>
                  {m.active && (
                    <Badge variant="secondary" className="px-1 py-0 text-[10px]">
                      {tfNow("ag.i178", "활성")}
                    </Badge>
                  )}
                  {m.excluded && (
                    <Badge variant="outline" className="px-1 py-0 text-[10px]">
                      {tfNow("ag.i179", "제외")}
                    </Badge>
                  )}
                  {m.has_key === false && (
                    <Badge variant="outline" className="border-destructive/40 px-1 py-0 text-[10px] text-destructive">
                      {tfNow("ag.i054", "키 없음")}
                    </Badge>
                  )}
                  {m.in_chain === false && (
                    <Badge variant="outline" className="px-1 py-0 text-[10px]">
                      {tfNow("ag.i180", "체인 밖")}
                    </Badge>
                  )}
                  <Badge
                    variant="outline"
                    className={cn(
                      "px-1 py-0 text-[10px]",
                      m.state === "tripped" && "border-destructive/50 text-destructive",
                      m.state === "degraded" && "border-amber-500/50 text-amber-600",
                    )}
                  >
                    {label(POOL_STATE_LABEL, m.state)}
                    {m.cooldown_secs > 0 ? ` ${m.cooldown_secs}s` : ""}
                  </Badge>
                </div>
              ))}
            </div>
          </section>

          <section className="grid gap-1">
            <h3 className="font-medium text-xs">{tfNow("ag.i181", "쿼터 이월 규칙")}</h3>
            <p className="text-muted-foreground text-[11px]">{tfNow("shell.i219", "트리거:")}{route.failover_policy.trigger}</p>
            <p className="text-muted-foreground text-[11px]">{tfNow("shell.i220", "트리거 안 함:")}{route.failover_policy.does_not_trigger}</p>
            <p className="text-muted-foreground text-[11px]">{tfNow("shell.i221", "진행:")}{route.failover_policy.advance_rule}</p>
            <p className="text-muted-foreground text-[11px]">{tfNow("shell.i222", "재시도/다운그레이드:")}{route.failover_policy.same_provider_retry}</p>
            <p className="text-muted-foreground text-[11px]">{tfNow("shell.i223", "풀 라우팅:")}{route.failover_policy.pool_selection}</p>
          </section>

          <section className="grid gap-1.5">
            <div className="flex flex-wrap items-center gap-2">
              <h3 className="font-medium text-xs">{tfNow("ag.i182", "최근 실제 사용")}</h3>
              <Badge variant="outline" className="px-1 py-0 text-[10px]">
                {tfNow("ag.i183", "원장에서")}
              </Badge>
              <span className="text-muted-foreground text-[11px]">{tfNow("ag.i184", "현재 커서가 아님")}</span>
            </div>
            {route.last_used ? (
              <div className="flex flex-wrap items-center gap-2 rounded border px-2 py-1.5">
                <span className="max-w-[220px] truncate text-xs" title={route.last_used.profile_name}>
                  {route.last_used.profile_name || tfNow("ag.i185", "이름 미기록")}
                </span>
                <span className="text-muted-foreground font-mono text-[11px]">{route.last_used.model || "—"}</span>
                <Badge variant="secondary" className="px-1 py-0 text-[10px]">
                  {label(WORKER_LABEL, route.last_used.worker)}
                </Badge>
                {route.last_used.status && (
                  <Badge variant="outline" className="px-1 py-0 text-[10px]">
                    {route.last_used.status}
                  </Badge>
                )}
                <span className="text-muted-foreground text-[10px]">{route.last_used.at}</span>
              </div>
            ) : (
              <p className="text-muted-foreground text-xs">
                {tfNow("shell.i224", "회계 기록이 없습니다(작업이 아직 모델 호출을 수행하지 않았거나 역할이 계획자/워커/주요 에이전트 회계 수영 레인에 없음).")}
              </p>
            )}
            <p className="text-muted-foreground text-[10px]">
              {route.history_note ||
                tfNow(
                  "ag.i186",
                  "원장에 effort 없음: 같은 구성의 다른 사고 강도는 같은 profile_name을 공유하므로 effort를 원장에서 복구 불가.",
                )}
            </p>
          </section>

          <section className="grid gap-1.5">
            <div className="flex flex-wrap items-center gap-2">
              <h3 className="font-medium text-xs">{tfNow("ag.i187", "런타임 이월 이력")}</h3>
              <Badge variant="outline" className="px-1 py-0 text-[10px]">
                {route.history.scope === "task" ? tfNow("tasks.i473", "이 작업") : tfNow("ag.i188", "작업 간 근사")}
              </Badge>
              <span className="text-muted-foreground text-[11px]">{route.history.retention_note}</span>
            </div>
            {route.history.state === "error" ? (
              <div className="rounded border border-destructive/40 p-2 text-xs text-destructive">
                {tfNow("shell.i225", "감사 로드 실패:")}{route.history.error || tfNow("llm.i263", "알 수 없는 오류")}
              </div>
            ) : route.history.state === "no_records" ? (
              <div className="rounded border p-2 text-muted-foreground text-xs">
                {tfNow("shell.i226", "할당량 점프 기록이 없습니다. 동일한 공급자가 재시도하고 다운그레이드 및 풀 내 전송이 감사에 기록되지 않는다고 생각합니다.")}
              </div>
            ) : (
              <div className="grid gap-1">
                {route.history.items.map((t) => (
                  <div
                    key={`${t.task_id}-${t.id}`}
                    className="flex flex-wrap items-center gap-2 rounded border px-2 py-1.5"
                  >
                    <span className="font-mono text-[10px] text-muted-foreground">{t.created_at}</span>
                    <Badge
                      variant="outline"
                      className={cn(
                        "px-1 py-0 text-[10px]",
                        t.mode === "exhausted" && "border-destructive/50 text-destructive",
                        t.mode === "manual" && "border-sky-500/50 text-sky-600",
                      )}
                    >
                      {label(MODE_LABEL, t.mode) || tfNow("ag.i189", "미기록")}
                    </Badge>
                    {t.previous || t.next || t.mode ? (
                      <span className="text-xs">
                        {t.previous?.name || tfNow("dashboard.defaultBadge", "기본")} →{" "}
                        {t.next?.name ||
                          (t.mode === "exhausted"
                            ? tfNow("ag.i190", "(체인 소진)")
                            : tfNow("ag.i191", "(대상 미기록)"))}
                      </span>
                    ) : (
                      <span className="text-muted-foreground text-[11px]">
                        {tfNow("shell.i227", "이 레코드에는 점프 메타데이터(이전 버전 또는 외부 쓰기)가 부족하며 이전 및 이후 구성을 복원할 수 없습니다.")}
                      </span>
                    )}
                    {t.previous?.effort && (
                      <span className="text-muted-foreground text-[10px]">
                        {tfNow("shell.i228", "이전 effort")} {t.previous.effort}
                        {t.previous.effort_source === "override" ? tfNow("ag.i192", "(재정의)") : ""}
                      </span>
                    )}
                    {t.next?.effort && (
                      <span className="text-muted-foreground text-[10px]">
                        {tfNow("shell.i229", "새 effort")} {t.next.effort}
                        {t.next.effort_source === "override" ? tfNow("ag.i192", "(재정의)") : ""}
                      </span>
                    )}
                    {!t.previous?.effort && !t.next?.effort && (
                      <span className="text-muted-foreground text-[10px]">{tfNow("ag.i193", "effort 미기록")}</span>
                    )}
                    {t.reason && (
                      <span className="min-w-0 max-w-full truncate text-[10px] text-muted-foreground" title={t.reason}>
                        {t.reason}
                      </span>
                    )}
                  </div>
                ))}
              </div>
            )}
            {route.history.has_more && (
              <Button
                size="sm"
                variant="ghost"
                className="w-fit text-xs"
                onClick={async () => {
                  try {
                    const more = await api.agentLLMRoute(agentKey, {
                      taskId: taskId || undefined,
                      before: route.history.earliest_cursor,
                    });
                    setRoute((cur) => {
                      // 그 사이 사용자가 Agent / 작업을 바꿨을 수 있다. 그러면 이번 페이지 결과를 버려
                      // 옛 Agent의 이력이 새 보기에 붙지 않게 한다(클로저 안의 route는 이미 낡았을 수 있음).
                      if (!cur || cur.agent.key !== agentKey) return cur;
                      if ((cur.task?.id ?? 0) !== (more.task?.id ?? 0)) return cur;
                      return {
                        ...cur,
                        history: { ...more.history, items: [...more.history.items, ...cur.history.items] },
                      };
                    });
                  } catch (e) {
                    toast.error(tfNow("ag.i194", "이전 기록 로드 실패: {message}", { message: (e as Error).message }));
                  }
                }}
              >
                {tfNow("shell.i230", "이전 항목 불러오기")}
              </Button>
            )}
          </section>

          <p className="text-muted-foreground text-[10px]">
            {tfNow("shell.i231", "관찰할 수 없는 항목: 동일한 공급자를 사용한 내부 풀 전송 및 재시도는 감사 이벤트를 생성하지 않습니다. 정적 가용성은 구성이 완료되었지만 연결이 확인되지 않았음을 나타냅니다. 최신 실제 사용은 회계에서 발생하며 현재 커서를 나타내지 않습니다.")}
          </p>
        </div>
      )}
    </div>
  );
}
