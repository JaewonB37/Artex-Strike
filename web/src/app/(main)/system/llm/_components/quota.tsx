"use client";

import * as React from "react";

import { Loader2Icon, RefreshCwIcon } from "lucide-react";
import { toast } from "sonner";

import { BalanceMeter, QuotaMeter } from "@/components/quota-meter";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { api } from "@/lib/api";
import { tfNow } from "@/lib/i18n/now";
import type { LLMProfile, LLMQuotaTemplateMeta, LLMQuotaView } from "@/lib/types";
import { cn } from "@/lib/utils";

// ── 서식 ────────────────────────────────────────────────────

export function formatTokens(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return "0";
  if (n >= 1e9) return `${(n / 1e9).toFixed(1)}B`;
  if (n >= 1e6) return `${(n / 1e6).toFixed(1)}M`;
  if (n >= 1e3) return `${(n / 1e3).toFixed(1)}K`;
  return String(Math.round(n));
}

export function formatMoney(v: number, unit?: string): string {
  const u = (unit || "USD").toUpperCase();
  if (u === "USD") return `$${v.toFixed(2)}`;
  if (u === "CNY") return `¥${v.toFixed(2)}`;
  return `${v.toFixed(2)} ${u}`;
}

/** 재설정 카운트다운: 미래 시각이 있을 때만 표시한다. 0%일 때는 백엔드가 자리 표시 값을 이미 버렸다. */
export function resetCountdown(iso: string | undefined, now: number): string {
  if (!iso) return "";
  const t = Date.parse(iso);
  if (!Number.isFinite(t)) return "";
  const diff = t - now;
  if (diff <= 0) return tfNow("llm.i159", "곧 리셋");
  const mins = Math.floor(diff / 60000);
  if (mins < 60) return tfNow("llm.i160", "{mins}분 후 리셋", { mins: Math.max(1, mins) });
  const hours = Math.floor(mins / 60);
  if (hours < 48) return tfNow("llm.i161", "{hours}시간 {mins}분 후 리셋", { hours: hours, mins: mins % 60 });
  return tfNow("llm.i162", "{hours}일 후 리셋", { hours: Math.floor(hours / 24) });
}

/** 남은 비율: 백엔드는 사용한 비율을 저장한다. */
export function remainingPercent(utilization: number): number {
  if (!Number.isFinite(utilization)) return 100;
  return Math.max(0, Math.min(100, 100 - utilization));
}

// ── 카드의 할당량 행 ────────────────────────────────────────

export function LLMQuotaCardLine({
  quota,
  refreshing,
  onRefresh,
  onConfigure,
}: {
  quota: LLMQuotaView;
  refreshing: boolean;
  onRefresh: () => void;
  onConfigure: () => void;
}) {
  const [now, setNow] = React.useState(() => Date.now());
  React.useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), 60_000);
    return () => clearInterval(t);
  }, []);

  const snap = quota.snapshot;
  const windows = snap?.windows ?? [];
  const balance = snap?.balance;
  const hasLocal = quota.local_5h.tokens > 0 || quota.local_7d.tokens > 0;
  const hasTemplate = !!quota.template;
  if (!quota.enabled && !hasTemplate && !hasLocal) return null;

  const refresh = (e: React.MouseEvent) => {
    e.stopPropagation();
    if (!quota.enabled) {
      onConfigure();
      return;
    }
    onRefresh();
  };

  let body: React.ReactNode = null;
  if (!quota.enabled) {
    // 끈 뒤에는 옛 창을 렌더링하지 않는다(서버는 다시 켤 때 먼저 보여 주려고 지난 스냅샷을 보관하지만
    // '꺼짐' 카드에 옛 숫자가 보이면 사용자는 아직 조회 중이라고 여긴다).
    body = hasTemplate ? (
      <button
        type="button"
        onClick={refresh}
        className="cursor-pointer text-left text-muted-foreground text-xs outline-none hover:text-foreground"
      >
        {tfNow("llm.i359", "할당량 쿼리가 활성화되지 않았습니다. · 구성을 클릭하세요")}
      </button>
    ) : null;
  } else if (quota.status === "error") {
    body = (
      <button
        type="button"
        onClick={refresh}
        title={quota.error}
        className="cursor-pointer text-left text-destructive text-xs outline-none hover:underline"
      >
        {tfNow("llm.i360", "신용 한도를 찾을 수 없음 · 다시 시도하려면 클릭하세요")}
      </button>
    );
  } else if (windows.length === 0 && !balance) {
    body = <div className="text-muted-foreground text-xs">{tfNow("llm.i163", "쿼터 조회 중…")}</div>;
  } else if (windows.length > 0) {
    body = (
      <div className="grid min-w-0 gap-2.5">
        {windows.slice(0, 3).map((w) => {
          const remain = remainingPercent(w.utilization);
          const countdown = resetCountdown(w.resets_at, now);
          const amount =
            typeof w.limit_value_usd === "number" && w.limit_value_usd > 0
              ? `${formatMoney(w.used_value_usd ?? 0)} / ${formatMoney(w.limit_value_usd)}`
              : "";
          const detail = [countdown, amount].filter(Boolean).join(" · ");
          return (
            <QuotaMeter
              key={w.key}
              // 엔지니어링 리뷰 N-FE: 기존에는 할당량 창 이름을 로컬라이즈 없이 provider 원문 그대로 출력했음.
              label={tfNow("llm.quotaWindow", "{label} 할당량 창", { label: w.label })}
              remaining={remain}
              detail={detail || undefined}
              suffix={remain <= 0 ? tfNow("llm.i164", "소진") : undefined}
            />
          );
        })}
      </div>
    );
  } else if (balance) {
    const amount =
      typeof balance.remaining === "number"
        ? formatMoney(balance.remaining, balance.unit)
        : tfNow("llm.i165", "잔액 알 수 없음");
    body = (
      <BalanceMeter
        label={tfNow("llm.i166", "계정 잔액")}
        remaining={balance.remaining ?? 0}
        total={balance.total}
        formatted={amount}
        detail={
          typeof balance.total === "number" && balance.total > 0
            ? tfNow("llm.i167", "상한 {unit}", { unit: formatMoney(balance.total, balance.unit) })
            : tfNow("llm.i168", "잔액만 표시")
        }
      />
    );
  }

  const localParts: string[] = [];
  if (quota.local_5h.tokens > 0) {
    localParts.push(
      tfNow("llm.i169", "최근 5h {tokens} tok{costUsd}", {
        tokens: formatTokens(quota.local_5h.tokens),
        costUsd:
          quota.local_5h.cost_known && quota.local_5h.cost_usd > 0 ? ` ≈ ${formatMoney(quota.local_5h.cost_usd)}` : "",
      }),
    );
  }
  if (quota.local_7d.tokens > 0) {
    localParts.push(
      tfNow("llm.i170", "최근 7d {tokens} tok{costUsd}", {
        tokens: formatTokens(quota.local_7d.tokens),
        costUsd:
          quota.local_7d.cost_known && quota.local_7d.cost_usd > 0 ? ` ≈ ${formatMoney(quota.local_7d.cost_usd)}` : "",
      }),
    );
  }

  return (
    <div className="grid min-w-0 gap-2.5 overflow-hidden rounded-lg border bg-muted/30 p-2.5">
      <div className="flex items-center justify-between gap-2">
        <span className="font-medium text-[11px] text-muted-foreground uppercase tracking-wide">
          {tfNow("llm.tabQuota", "할당량")}
        </span>
        <button
          type="button"
          onClick={refresh}
          aria-label={tfNow("llm.i171", "쿼터 새로고침")}
          title={quota.enabled ? tfNow("llm.i172", "쿼터 재조회") : tfNow("llm.i173", "구성 열고 쿼터 조회 활성화")}
          className="cursor-pointer rounded p-0.5 text-muted-foreground outline-none hover:text-foreground disabled:opacity-50"
          disabled={refreshing}
        >
          {refreshing ? <Loader2Icon className="size-3.5 animate-spin" /> : <RefreshCwIcon className="size-3.5" />}
        </button>
      </div>
      {body}
      {localParts.length > 0 && (
        <div
          className="border-t pt-2 text-[11px] text-muted-foreground"
          title={tfNow("llm.i174", "로컬 원장: 구성명별 token 집계와 참고 가격")}
        >
          {localParts.join(" · ")}
        </div>
      )}
    </div>
  );
}

// ── 설정 드로어의 할당량 설정 ──────────────────────────────

export function LLMQuotaSettings({
  profileId,
  templates: presetTemplates,
  onChanged,
}: {
  profileId: number;
  templates?: LLMQuotaTemplateMeta[];
  onChanged?: () => void | Promise<void>;
}) {
  const [view, setView] = React.useState<LLMQuotaView | null>(null);
  const [templates, setTemplates] = React.useState<LLMQuotaTemplateMeta[]>(presetTemplates ?? []);
  const [loading, setLoading] = React.useState(true);
  const [saving, setSaving] = React.useState(false);
  const [refreshing, setRefreshing] = React.useState(false);
  const [template, setTemplate] = React.useState("");
  const [enabled, setEnabled] = React.useState(false);
  const [interval, setIntervalMinutes] = React.useState(30);
  const [accountID, setAccountID] = React.useState("");
  const [credential, setCredential] = React.useState("");
  const [clearCredential, setClearCredential] = React.useState(false);

  const load = React.useCallback(async () => {
    setLoading(true);
    try {
      const r = await api.llmQuotas();
      const tpls = r.templates ?? [];
      setTemplates(tpls);
      const v = (r.quotas ?? []).find((q) => q.profile_id === profileId) ?? null;
      setView(v);
      if (v) {
        setTemplate(v.template_explicit ? v.template : "");
        setEnabled(v.enabled);
        setIntervalMinutes(v.interval_minutes || 30);
        setAccountID(v.account_id ?? "");
      }
      setCredential("");
      setClearCredential(false);
    } catch (e) {
      toast.error(tfNow("llm.i175", "쿼터 구성 읽기 실패: {message}", { message: (e as Error).message }));
    } finally {
      setLoading(false);
    }
  }, [profileId]);

  React.useEffect(() => {
    void load();
  }, [load]);

  const effective = template || view?.detected_template || "";
  const meta = templates.find((t) => t.id === effective);
  const derivedLabel = templates.find((t) => t.id === view?.detected_template)?.label;

  async function save() {
    setSaving(true);
    try {
      await api.saveLLMQuota(profileId, {
        template,
        enabled,
        interval_minutes: interval,
        account_id: accountID,
        credential: credential.trim() ? credential.trim() : undefined,
        clear_credential: clearCredential,
      });
      toast.success(enabled ? tfNow("llm.i176", "쿼터 조회 저장됨, 백그라운드에서 갱신 중") : tfNow("llm.i177", "쿼터 조회 비활성화됨"));
      await load();
      await onChanged?.();
    } catch (e) {
      toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message }));
    } finally {
      setSaving(false);
    }
  }

  async function refreshNow() {
    setRefreshing(true);
    try {
      const r = await api.refreshLLMQuota(profileId);
      if (!r.ok) toast.error(r.error || tfNow("llm.i178", "쿼터 조회 실패"));
      await load();
      await onChanged?.();
    } catch (e) {
      toast.error(tfNow("llm.i179", "쿼터 조회 실패: {message}", { message: (e as Error).message }));
    } finally {
      setRefreshing(false);
    }
  }

  if (loading) {
    return (
      <div className="flex items-center gap-2 text-muted-foreground text-sm">
        <Loader2Icon className="size-4 animate-spin" /> {tfNow("llm.i361", "쿼터 설정 로딩 중…")}
      </div>
    );
  }

  return (
    <div className="grid gap-3 rounded-lg border p-3">
      <div className="flex items-start justify-between gap-3">
        <div>
          <div className="font-medium text-sm">{tfNow("llm.i180", "쿼터 조회")}</div>
          <div className="text-muted-foreground text-xs">
            {tfNow("llm.i362", "CC 스위치와 같은 카드의 남은 시간과 주당 5시간을 표시합니다. 실패는 모델 회상에 영향을 미치지 않습니다.")}
          </div>
        </div>
        <Switch checked={enabled} onCheckedChange={setEnabled} aria-label={tfNow("llm.i181", "쿼터 조회 활성화")} />
      </div>

      <div className="grid gap-2 sm:grid-cols-2">
        <div className="grid gap-1.5">
          <Label className="text-xs">{tfNow("llm.i182", "템플릿")}</Label>
          <Select value={template || "__auto__"} onValueChange={(v) => setTemplate(v === "__auto__" ? "" : v)}>
            <SelectTrigger className="h-8">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="__auto__">
                {tfNow("llm.i363", "자동 인식")}{derivedLabel ? `（${derivedLabel}）` : tfNow("llm.i183", "(인식 안 됨)")}
              </SelectItem>
              {templates.map((t) => (
                <SelectItem key={t.id} value={t.id}>
                  {t.label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>
        <div className="grid gap-1.5">
          <Label className="text-xs">{tfNow("llm.i184", "자동 갱신 간격(분, 0 = 수동만)")}</Label>
          <Input
            type="number"
            min={0}
            max={1440}
            className="h-8"
            value={interval}
            onChange={(e) => setIntervalMinutes(Math.max(0, Math.min(1440, Number(e.target.value) || 0)))}
          />
        </div>
      </div>

      {meta?.needs_account_id && (
        <div className="grid gap-1.5">
          <Label className="text-xs">{meta.account_id_label || tfNow("llm.i185", "계정 ID")}</Label>
          <Input
            className="h-8"
            value={accountID}
            onChange={(e) => setAccountID(e.target.value)}
            placeholder={tfNow("c2n.i031", "필수")}
          />
        </div>
      )}

      {meta?.needs_credential && (
        <div className="grid gap-1.5">
          <Label className="text-xs">{meta.credential_label || tfNow("llm.i186", "액세스 토큰")}</Label>
          <Input
            className="h-8"
            type="password"
            value={credential}
            onChange={(e) => setCredential(e.target.value)}
            placeholder={
              view?.credential_hint
                ? tfNow("llm.i187", "{credentialHint} 저장됨, 비우면 유지", { credentialHint: view.credential_hint })
                : tfNow("llm.i188", "토큰 붙여넣기(볼트에만 저장, 재표시 없음)")
            }
          />
          {view?.credential_hint && (
            <label className="flex items-center gap-2 text-muted-foreground text-xs">
              <input type="checkbox" checked={clearCredential} onChange={(e) => setClearCredential(e.target.checked)} />
              {tfNow("llm.i364", "저장된 토큰 삭제")}
            </label>
          )}
        </div>
      )}

      {view?.status === "error" && view.error && <div className="text-destructive text-xs">{tfNow("llm.i365", "최근 오류:")}{view.error}</div>}
      {view?.fetched_at && (
        <div className="text-muted-foreground text-xs">{tfNow("llm.i366", "최근 조회:")}{new Date(view.fetched_at).toLocaleString()}</div>
      )}

      <div className="flex items-center gap-2">
        <Button size="sm" variant="outline" onClick={() => void save()} disabled={saving}>
          {saving ? <Loader2Icon className="animate-spin" /> : null} {tfNow("llm.i367", "쿼터 설정 저장")}
        </Button>
        <Button size="sm" variant="outline" onClick={() => void refreshNow()} disabled={refreshing || !enabled}>
          {refreshing ? <Loader2Icon className="animate-spin" /> : <RefreshCwIcon />} {tfNow("llm.i368", "지금 조회")}
        </Button>
      </div>
    </div>
  );
}

// ── '할당량' 탭: 설정별 할당량 카드 + 접이식 설정 ────────────

export function LLMQuotaPanel({
  profiles,
}: {
  profiles: Pick<LLMProfile, "id" | "name" | "is_default" | "api_key_hint">[];
}) {
  const [quotas, setQuotas] = React.useState<Record<string, LLMQuotaView>>({});
  const [templates, setTemplates] = React.useState<LLMQuotaTemplateMeta[]>([]);
  const [refreshing, setRefreshing] = React.useState<Record<string, boolean>>({});
  const [refreshingAll, setRefreshingAll] = React.useState(false);
  const [expanded, setExpanded] = React.useState<Record<string, boolean>>({});

  const load = React.useCallback(async () => {
    try {
      const r = await api.llmQuotas();
      const m: Record<string, LLMQuotaView> = {};
      for (const q of r.quotas ?? []) m[String(q.profile_id)] = q;
      setQuotas(m);
      setTemplates(r.templates ?? []);
    } catch (e) {
      toast.error(tfNow("llm.i189", "쿼터 읽기 실패: {message}", { message: (e as Error).message }));
    }
  }, []);

  React.useEffect(() => {
    void load();
  }, [load]);

  const refreshOne = React.useCallback(
    async (id: string) => {
      const key = String(id);
      if (refreshing[key]) return;
      setRefreshing((s) => ({ ...s, [key]: true }));
      try {
        const r = await api.refreshLLMQuota(Number(id));
        // 실패하면 백엔드가 0값 quota를 돌려주므로(profile이 삭제됨/없음) 기존 카드를 덮어쓰면 안 된다.
        if (r.ok && r.quota) setQuotas((s) => ({ ...s, [key]: r.quota }));
        else if (r.error) toast.error(r.error);
      } catch (e) {
        toast.error(tfNow("llm.i179", "쿼터 조회 실패: {message}", { message: (e as Error).message }));
      } finally {
        setRefreshing((s) => ({ ...s, [key]: false }));
      }
    },
    [refreshing],
  );

  const refreshAll = React.useCallback(async () => {
    setRefreshingAll(true);
    try {
      const r = await api.refreshAllLLMQuotas();
      const m: Record<string, LLMQuotaView> = {};
      for (const q of r.quotas ?? []) m[String(q.profile_id)] = q;
      setQuotas((s) => ({ ...s, ...m }));
      if (r.failed > 0)
        toast.warning(
          tfNow("llm.i190", "{refreshed}개 갱신, {failed}개 실패", { refreshed: r.refreshed, failed: r.failed }),
        );
      else toast.success(tfNow("llm.i191", "{refreshed}개 구성의 쿼터 갱신됨", { refreshed: r.refreshed }));
    } catch (e) {
      toast.error(tfNow("llm.i192", "일괄 갱신 실패: {message}", { message: (e as Error).message }));
    } finally {
      setRefreshingAll(false);
    }
  }, []);

  if (profiles.length === 0) {
    return (
      <div className="text-muted-foreground text-sm">{tfNow("llm.i193", "먼저 「모델 구성」에서 LLM 구성 생성.")}</div>
    );
  }

  return (
    <div className="grid gap-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="text-muted-foreground text-sm">
          {tfNow("llm.i369", "읽기 전용은 각 공급업체의 패키지/잔액을 표시합니다(사전 설정 및 주소를 자동으로 식별하고 템플릿을 수동으로 선택할 수 있음). 쿼리 실패는 카드 복사에만 영향을 미치며 모델 라우팅에는 참여하지 않습니다.")}
        </p>
        <Button size="sm" variant="outline" onClick={() => void refreshAll()} disabled={refreshingAll}>
          {refreshingAll ? <Loader2Icon className="animate-spin" /> : <RefreshCwIcon />} {tfNow("llm.i370", "전체 새로고침")}
        </Button>
      </div>
      <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
        {profiles.map((p) => {
          const q = quotas[p.id];
          const enabled = q?.enabled ?? false;
          return (
            <Card key={p.id} className={cn("gap-0 py-4", p.is_default && "border-amber-400/50 bg-amber-400/5")}>
              <CardContent className="grid gap-2.5 px-4">
                <div className="flex items-center justify-between gap-2">
                  <span className="flex min-w-0 items-center gap-2">
                    <span className="truncate font-medium text-sm">{p.name}</span>
                    {!p.api_key_hint && !q?.template && (
                      <Badge variant="outline" className="px-1.5 py-0 text-[10px] text-muted-foreground">
                        {tfNow("llm.i371", "Key 미설정")}
                      </Badge>
                    )}
                  </span>
                  <Button
                    size="icon"
                    variant="ghost"
                    className="size-7"
                    aria-label={tfNow("llm.i194", "{name} 쿼터 새로고침", { name: p.name })}
                    disabled={refreshing[p.id] || !enabled}
                    onClick={() => void refreshOne(p.id)}
                  >
                    {refreshing[p.id] ? (
                      <Loader2Icon className="size-3.5 animate-spin" />
                    ) : (
                      <RefreshCwIcon className="size-3.5" />
                    )}
                  </Button>
                </div>
                {q ? (
                  <LLMQuotaCardLine
                    quota={q}
                    refreshing={!!refreshing[p.id]}
                    onRefresh={() => void refreshOne(p.id)}
                    onConfigure={() => setExpanded((s) => ({ ...s, [p.id]: true }))}
                  />
                ) : (
                  <div className="text-muted-foreground text-xs">{tfNow("llm.i195", "읽는 중…")}</div>
                )}
                <Collapsible open={!!expanded[p.id]} onOpenChange={(v) => setExpanded((s) => ({ ...s, [p.id]: v }))}>
                  <CollapsibleTrigger asChild>
                    <Button
                      size="sm"
                      variant="ghost"
                      className="h-7 w-full justify-center text-muted-foreground text-xs"
                    >
                      {expanded[p.id] ? tfNow("llm.i196", "설정 접기") : tfNow("llm.i197", "쿼터 설정")}
                    </Button>
                  </CollapsibleTrigger>
                  <CollapsibleContent className="pt-1">
                    <LLMQuotaSettings profileId={Number(p.id)} templates={templates} onChanged={load} />
                  </CollapsibleContent>
                </Collapsible>
              </CardContent>
            </Card>
          );
        })}
      </div>
    </div>
  );
}
