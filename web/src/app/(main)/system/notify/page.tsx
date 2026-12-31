"use client";

import * as React from "react";

import { BellIcon, PlusIcon, SendIcon, Trash2Icon } from "lucide-react";
import { toast } from "sonner";

import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Switch } from "@/components/ui/switch";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Textarea } from "@/components/ui/textarea";
import { api } from "@/lib/api";
import { tfNow } from "@/lib/i18n/now";
import type { NotificationChannel, NotificationFilter, NotificationMeta } from "@/lib/types";

import {
  CHANNEL_FIELDS,
  type ChannelForm,
  emptyForm,
  KIND_LABEL,
  parseIDs,
  parseKeywords,
  parseKV,
  SEVERITY_OPTIONS,
} from "./_components/channel-fields";
import { ConfigField, FilterSummary } from "./_components/channel-form";
import { DeliveryList } from "./_components/delivery-list";
import { formatBacklog, StatTile } from "./_components/stat-tile";

// 이 페이지는 데이터 로드, 폼 상태 관리, 인터페이스 호출 등 조율만 맡는다.
// 필드 정의와 파싱은 _components/channel-fields.ts, 컨트롤과 필터 요약은
// _components/channel-form.tsx, 전송 기록은 _components/delivery-list.tsx에 있다.
// 나눈 이유는 각각 따로 읽어도 이해되기 때문이며, 한 파일에 몰아넣었을 때 이 페이지는 1100줄에 가까웠다.
export default function NotifyPage() {
  const [meta, setMeta] = React.useState<NotificationMeta | null>(null);
  const [channels, setChannels] = React.useState<NotificationChannel[]>([]);
  const [tab, setTab] = React.useState<"channels" | "deliveries">("channels");

  const [open, setOpen] = React.useState(false);
  const [editing, setEditing] = React.useState<NotificationChannel | null>(null);
  const [form, setForm] = React.useState<ChannelForm>(emptyForm("slack"));
  const [saving, setSaving] = React.useState(false);
  const [testing, setTesting] = React.useState(false);
  // 삭제 재확인: 사용 중인 채널을 실수로 지우면 알림이 조용히 사라진다.
  const [pendingDelete, setPendingDelete] = React.useState<NotificationChannel | null>(null);
  const [deleting, setDeleting] = React.useState(false);

  const [globalSaving, setGlobalSaving] = React.useState(false);
  const [baseURL, setBaseURL] = React.useState("");
  const [digestMin, setDigestMin] = React.useState("");

  const load = React.useCallback(() => {
    api
      .notifyMeta()
      .then((m) => {
        setMeta(m);
        setBaseURL(m.public_base_url);
        setDigestMin(m.digest_interval_min);
      })
      .catch((e) => toast.error(tfNow("ntf.i058", "푸시 구성 읽기 실패: {message}", { message: (e as Error).message })));
    // 채널 목록 로드 실패는 반드시 알려야 한다. 조용히 실패하면 「채널이 하나도 없음」으로 보여
    // 사용자는 설정이 사라졌다고 여기게 되며, 오류를 바로 보여 주는 것보다 더 당황스럽다.
    api
      .notifyChannels()
      .then(setChannels)
      .catch((e) => toast.error(tfNow("ntf.i059", "채널 목록 읽기 실패: {message}", { message: (e as Error).message })));
  }, []);
  React.useEffect(() => {
    load();
  }, [load]);

  function setF(patch: Partial<ChannelForm>) {
    setForm((f) => ({ ...f, ...patch }));
  }
  function setCfg(key: string, value: unknown) {
    setForm((f) => ({ ...f, config: { ...f.config, [key]: value } }));
  }

  function openAdd() {
    setEditing(null);
    setForm(emptyForm(meta?.kinds[0]?.kind ?? "slack"));
    setOpen(true);
  }

  function openEdit(ch: NotificationChannel) {
    setEditing(ch);
    // filter는 백엔드에서 Go 구조체이므로 항상 객체로 직렬화되며(null이 되지 않음) 폴백이 필요 없다.
    const f = ch.filter;
    setForm({
      name: ch.name,
      kind: ch.kind,
      mode: ch.mode,
      enabled: ch.enabled,
      ratePerMin: String(ch.rate_per_min),
      // 백엔드가 돌려준 config에서 자격 증명은 마스킹 값이다. 폼에 그대로 넣고 제출할 때 그대로 돌려보내면
      // 백엔드가 이를 근거로 DB의 원래 값을 유지한다.
      config: { ...ch.config },
      minSeverity: f.min_severity ?? "",
      includeText: (f.vulnclass_include ?? []).join("\n"),
      excludeText: (f.vulnclass_exclude ?? []).join("\n"),
      taskIDsText: (f.task_ids ?? []).join(","),
      assetIDsText: (f.asset_ids ?? []).join(","),
      onStatusChange: f.on_status_change ?? false,
    });
    setOpen(true);
  }

  // buildConfig는 폼 상태를 채널 config로 바꾼다.
  //
  // 유일한 규칙은 두 종류의 값이다.
  //   - 마스킹 값("__masked__...")은 그대로 돌려보냄 → 백엔드는 「이 필드는 바뀌지 않았으니 DB의 원래 값 유지」로 해석한다
  //   - 나머지는 모두 사용자 입력대로 제출하며, 빈 문자열은 곧 「이 필드 비우기」다
  //
  // 자격 증명 필드를 특별 취급하지 않는 이유(예: 「자격 증명이 비어 있으면 건너뛰기」)는, 그러면 사용자가 잘못 설정한 키를
  // **지울 수 없기** 때문이다. 화면의 어떤 동작으로도 「이것을 삭제하겠다」를 표현할 수 없다. 지금 규칙에서는
  // 입력란을 비우는 것이 곧 해당 필드를 비우는 것이므로, 의미가 하나뿐이고 사용자가 제어할 수 있다.
  // 마스킹 값은 입력란에 나타나지 않으므로(ConfigField 참고) 「상자에 글자가 있음」은 언제나
  // 「사용자가 직접 입력함」과 같다.
  function buildConfig(): Record<string, unknown> {
    const defs = CHANNEL_FIELDS[form.kind] ?? [];
    const out: Record<string, unknown> = {};
    for (const d of defs) {
      const raw = form.config[d.key];
      if (d.kind === "switch") {
        out[d.key] = raw === true;
        continue;
      }
      if (typeof raw === "string" && raw.startsWith("__masked__")) {
        out[d.key] = raw;
        continue;
      }
      if (d.kind === "number") {
        const n = Number(raw);
        out[d.key] = Number.isFinite(n) && n > 0 ? n : 0;
        continue;
      }
      if (d.kind === "kv") {
        out[d.key] = parseKV(String(raw ?? ""));
        continue;
      }
      if (d.kind === "list") {
        out[d.key] = String(raw ?? "")
          .split(/[\s,，]+/)
          .map((s) => s.trim())
          .filter(Boolean);
        continue;
      }
      out[d.key] = String(raw ?? "").trim();
    }
    return out;
  }

  function buildFilter(): NotificationFilter {
    return {
      min_severity: form.minSeverity || undefined,
      vulnclass_include: parseKeywords(form.includeText),
      vulnclass_exclude: parseKeywords(form.excludeText),
      task_ids: parseIDs(form.taskIDsText),
      asset_ids: parseIDs(form.assetIDsText),
      on_status_change: form.onStatusChange,
    };
  }

  async function saveForm() {
    if (!form.name.trim()) {
      toast.error(tfNow("ntf.i060", "채널 이름을 입력하세요"));
      return;
    }
    setSaving(true);
    try {
      const payload = {
        name: form.name.trim(),
        kind: form.kind,
        mode: form.mode,
        enabled: form.enabled,
        config: buildConfig(),
        filter: buildFilter(),
        rate_per_min: form.ratePerMin.trim() === "" ? undefined : Number(form.ratePerMin),
      };
      if (editing) {
        await api.notifyUpdateChannel(editing.id, payload);
        toast.success(tfNow("common.saved", "저장되었습니다"));
        setOpen(false);
      } else {
        await api.notifyCreateChannel(payload);
        toast.success(tfNow("ntf.i061", "채널 추가됨"));
        setOpen(false);
      }
      load();
    } catch (e) {
      toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message }));
    } finally {
      setSaving(false);
    }
  }

  async function testChannel() {
    if (!editing) return;
    setTesting(true);
    try {
      const r = await api.notifyTestChannel(editing.id);
      toast.success(tfNow("ntf.i062", "테스트 메시지 전송됨({latencyMs} ms), 그룹에서 확인하세요", { latencyMs: r.latency_ms }));
    } catch (e) {
      // 백엔드는 채널이 반환한 원본 오류를 그대로 전달한다. 설정을 진단할 유일한 단서이므로 그대로 보여 준다.
      toast.error(tfNow("ntf.i063", "테스트 실패: {message}", { message: (e as Error).message }), { duration: 12000 });
    } finally {
      setTesting(false);
    }
  }

  async function removeChannel(ch: NotificationChannel) {
    setDeleting(true);
    try {
      await api.notifyDeleteChannel(ch.id);
      toast.success(tfNow("llm.i291", "삭제됨: {name}", { name: ch.name }));
      setOpen(false);
      load();
      setPendingDelete(null);
    } catch (e) {
      toast.error(tfNow("chat.i029", "삭제 실패: {message}", { message: (e as Error).message }));
    } finally {
      setDeleting(false);
    }
  }

  async function toggleEnabled(ch: NotificationChannel) {
    try {
      await api.notifyUpdateChannel(ch.id, { enabled: !ch.enabled });
      load();
    } catch (e) {
      toast.error(tfNow("tasks.i328", "작업 실패: {message}", { message: (e as Error).message }));
    }
  }

  async function toggleGlobal(on: boolean) {
    setGlobalSaving(true);
    try {
      await api.setSettings({ notify_enabled: on });
      setMeta((m) => (m ? { ...m, enabled: on } : m));
      toast.success(on ? tfNow("ntf.i064", "푸시 활성화됨") : tfNow("ntf.i065", "푸시 일시 중지됨"));
    } catch (e) {
      toast.error(tfNow("tasks.i328", "작업 실패: {message}", { message: (e as Error).message }));
    } finally {
      setGlobalSaving(false);
    }
  }

  async function saveGlobal() {
    setGlobalSaving(true);
    try {
      const patch: Record<string, unknown> = { notify_public_base_url: baseURL.trim() };
      const n = Number(digestMin);
      if (Number.isFinite(n) && n > 0) patch.notify_digest_interval_min = n;
      await api.setSettings(patch);
      toast.success(tfNow("common.saved", "저장되었습니다"));
      load();
    } catch (e) {
      toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message }));
    } finally {
      setGlobalSaving(false);
    }
  }

  const fields = CHANNEL_FIELDS[form.kind] ?? [];
  const secretKeys = new Set(meta?.kinds.find((k) => k.kind === form.kind)?.secret_keys ?? []);
  const defaultRate = meta?.kinds.find((k) => k.kind === form.kind)?.default_rate_per_min ?? 0;

  return (
    <div className="flex flex-1 flex-col gap-4 md:gap-6">
      <div className="flex items-start justify-between gap-4 rounded-xl bg-card px-5 py-4 ring-1 ring-foreground/10 shadow-xs">
        <div>
          <div className="mb-1 font-mono text-[10px] text-muted-foreground uppercase tracking-[0.14em]">
            SYSTEM / NOTIFY
          </div>
          <h1 className="font-semibold text-xl tracking-tight">{tfNow("shell.notifications", "알림")}</h1>
          <p className="text-muted-foreground text-sm">
            {tfNow("ntf.i105", "취약점 탐지 시 Slack/Discord/Teams/Telegram/이메일 등 알림 채널로 전송 · 채널별 전송 시점 및 필터링 규칙을 독립적으로 설정할 수 있습니다.")}
          </p>
        </div>
        {meta && (
          // label 대신 div를 쓴다. Switch에는 이미 aria-label이 있어서, 바깥에 label을 한 겹 더 두르면
          // 어떤 네이티브 컨트롤과도 연결되지 않으면서 텍스트를 누르면 전환될 것처럼 보인다.
          <div className="flex shrink-0 items-center gap-2 text-sm">
            <span className="text-muted-foreground">{tfNow("ntf.i066", "마스터 스위치")}</span>
            <Switch
              checked={meta.enabled}
              disabled={globalSaving}
              onCheckedChange={toggleGlobal}
              aria-label={tfNow("ntf.i067", "푸시 마스터 스위치")}
            />
          </div>
        )}
      </div>

      {meta && (
        <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-5">
          <StatTile
            label={tfNow("ntf.i050", "채널")}
            value={`${meta.stats.channels_on} / ${meta.stats.channels}`}
            hint={tfNow("ntf.i068", "활성 / 전체")}
          />
          <StatTile label={tfNow("ntf.i069", "오늘 전달")} value={String(meta.stats.sent_today)} />
          <StatTile label={tfNow("status.delivery.pending", "전송 대기")} value={String(meta.stats.pending)} />
          <StatTile
            label={tfNow("tasks.failed", "실패")}
            value={String(meta.stats.failed)}
            tone={meta.stats.failed > 0 ? "red" : undefined}
          />
          <StatTile
            label={tfNow("ntf.i070", "가장 오래된 적체")}
            value={formatBacklog(meta.stats.backlog_age_ms)}
            // 적체 시간은 적체 건수보다 훨씬 유용하다. 3건 적체는 3초일 수도 3시간일 수도 있다.
            hint={meta.stats.backlog_age_ms > 5 * 60_000 ? tfNow("ntf.i071", "푸시가 멈췄을 수 있음") : undefined}
            tone={meta.stats.backlog_age_ms > 5 * 60_000 ? "red" : undefined}
          />
        </div>
      )}

      <Card className="gap-3">
        <CardHeader>
          <CardTitle className="text-base">{tfNow("ntf.i072", "전역 설정")}</CardTitle>
        </CardHeader>
        <CardContent className="grid gap-4 sm:grid-cols-2">
          <div className="grid gap-2">
            <Label htmlFor="n-base">{tfNow("ntf.i073", "콜백 링크 주소")}</Label>
            <Input
              id="n-base"
              placeholder="https://artex_strike.example.com"
              value={baseURL}
              onChange={(e) => setBaseURL(e.target.value)}
            />
            <p className="text-muted-foreground text-xs">
              {tfNow("ntf.i074", "메시지의 「상세 보기」 버튼이 가리키는 주소. 비우면 버튼 없음.")}
            </p>
          </div>
          <div className="grid gap-2">
            <Label htmlFor="n-digest">{tfNow("ntf.i075", "요약 주기(분)")}</Label>
            <Input
              id="n-digest"
              type="number"
              min={1}
              max={1440}
              placeholder="30"
              value={digestMin}
              onChange={(e) => setDigestMin(e.target.value)}
            />
            <p className="text-muted-foreground text-xs">{tfNow("ntf.i076", "「요약」 모드 채널에만 적용됩니다.")}</p>
          </div>
          <div className="sm:col-span-2">
            <Button onClick={saveGlobal} disabled={globalSaving}>
              {tfNow("ntf.i106", "전역 설정 저장")}
            </Button>
          </div>
        </CardContent>
      </Card>

      <Tabs value={tab} onValueChange={(v) => setTab(v as "channels" | "deliveries")} className="flex flex-col gap-4">
        <TabsList>
          <TabsTrigger value="channels">{tfNow("ntf.i050", "채널")}</TabsTrigger>
          <TabsTrigger value="deliveries">{tfNow("ntf.i077", "전달 기록")}</TabsTrigger>
        </TabsList>

        <TabsContent value="channels">
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-3">
            <button
              type="button"
              onClick={openAdd}
              className="flex min-h-[130px] flex-col items-center justify-center gap-2 rounded-xl border border-foreground/70 border-dashed text-foreground/70 transition hover:bg-muted/60 hover:shadow-sm"
            >
              <PlusIcon className="size-6" />
              <span className="text-sm">{tfNow("ntf.i078", "채널 추가")}</span>
            </button>

            {channels.map((ch) => (
              <Card
                key={ch.id}
                onClick={() => openEdit(ch)}
                className="cursor-pointer gap-3 transition hover:border-primary/60 hover:shadow-sm"
              >
                <CardHeader>
                  <div className="flex items-center gap-2">
                    <BellIcon className="size-4 shrink-0 text-muted-foreground" />
                    <CardTitle className="truncate text-base">{ch.name}</CardTitle>
                    {/* 카드 전체를 누를 수 있으므로(편집 진입) 이 두 컨트롤은 각자 이벤트 버블링을 막아야 한다.
                        그러지 않으면 스위치/삭제가 편집까지 함께 실행한다. stopPropagation은 div로 한 겹 감싸지 않고
                        컨트롤 자체에 건다. div로 감싸면 「상호작용할 수 있어 보이지만 역할이
                        없는」 정적 요소가 생겨 a11y 경고가 나고 의미상으로도 맞지 않는다. */}
                    <div className="ml-auto flex items-center gap-2">
                      <Switch
                        checked={ch.enabled}
                        onCheckedChange={() => toggleEnabled(ch)}
                        onClick={(e) => e.stopPropagation()}
                        aria-label={tfNow("icept.i020", "활성")}
                      />
                      <Button
                        size="icon"
                        variant="outline"
                        aria-label={tfNow("common.delete", "삭제")}
                        onClick={(e) => {
                          e.stopPropagation();
                          setPendingDelete(ch);
                        }}
                      >
                        <Trash2Icon className="text-destructive" />
                      </Button>
                    </div>
                  </div>
                </CardHeader>
                <CardContent className="grid gap-3">
                  <div className="flex flex-wrap items-center gap-2">
                    <Badge variant="outline">{KIND_LABEL[ch.kind] ?? ch.kind}</Badge>
                    <Badge variant="outline">
                      {ch.mode === "digest" ? tfNow("ntf.i079", "요약") : tfNow("sessions.live", "라이브")}
                    </Badge>
                    {!ch.enabled && <Badge variant="outline">{tfNow("traffic.disabled", "중지됨")}</Badge>}
                  </div>
                  <FilterSummary filter={ch.filter} />
                </CardContent>
              </Card>
            ))}
          </div>
        </TabsContent>

        <TabsContent value="deliveries">
          <DeliveryList channels={channels} />
        </TabsContent>
      </Tabs>

      <Sheet open={open} onOpenChange={setOpen}>
        <SheetContent side="right" className="w-full data-[side=right]:sm:max-w-lg">
          <SheetHeader>
            <SheetTitle>{editing ? editing.name : tfNow("ntf.i080", "알림 채널 추가")}</SheetTitle>
            <SheetDescription>
              {KIND_LABEL[form.kind] ?? form.kind}
              {defaultRate > 0
                ? tfNow("ntf.i081", " · 기본 속도 제한 {defaultrate}건/분", { defaultrate: defaultRate })
                : tfNow("ntf.i082", " · 속도 제한 없음")}
            </SheetDescription>
          </SheetHeader>

          <div className="flex min-h-0 flex-1 flex-col overflow-y-auto px-4">
            <div className="grid gap-4 py-4">
              <div className="grid gap-2">
                <Label>{tfNow("ntf.i083", "채널 유형")}</Label>
                <Select
                  value={form.kind}
                  onValueChange={(v) => {
                    // 유형을 바꾸면 자격 증명 필드 묶음도 바뀌므로 이전 설정을 합칠 수 없다.
                    setF({ kind: v, config: {} });
                  }}
                  disabled={!!editing}
                >
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {(meta?.kinds ?? []).map((k) => (
                      <SelectItem key={k.kind} value={k.kind}>
                        {KIND_LABEL[k.kind] ?? k.kind}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
                {editing && (
                  <p className="text-muted-foreground text-xs">
                    {tfNow("ntf.i107", "채널 유형은 수정할 수 없습니다. 유형을 변경하는 것은 자격 증명 세트를 변경하는 것과 같습니다. 새 채널을 만들어 주세요.")}
                  </p>
                )}
              </div>

              <div className="grid gap-2">
                <Label htmlFor="n-name">{tfNow("ntf.i084", "채널 이름")}</Label>
                <Input
                  id="n-name"
                  placeholder={tfNow("ntf.i085", "긴급 대응 그룹 / 일상 보고 그룹")}
                  value={form.name}
                  onChange={(e) => setF({ name: e.target.value })}
                />
              </div>

              {fields.length === 0 ? (
                <p className="text-muted-foreground text-sm">
                  {tfNow("ntf.i108", "이 채널의 양식이 정의되지 않았습니다(프런트 엔드에 CHANNEL_FIELDS 항목이 누락됨). 양식을 작성하고 다시 시도하십시오.")}
                </p>
              ) : (
                fields.map((d) => (
                  <ConfigField
                    key={d.key}
                    def={d}
                    value={form.config[d.key]}
                    isSecret={secretKeys.has(d.key)}
                    onChange={(v) => setCfg(d.key, v)}
                  />
                ))
              )}

              <div className="grid gap-2">
                <Label>{tfNow("ntf.i086", "푸시 시점")}</Label>
                <Select value={form.mode} onValueChange={(v) => setF({ mode: v as "realtime" | "digest" })}>
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="realtime">{tfNow("ntf.i087", "실시간 · 취약점마다 한 건")}</SelectItem>
                    <SelectItem value="digest">{tfNow("ntf.i088", "요약 · 주기별로 한 건으로 병합")}</SelectItem>
                  </SelectContent>
                </Select>
                <p className="text-muted-foreground text-xs">
                  {tfNow("ntf.i109", "\"고위험 실시간 및 기타 요약\"을 수행하려는 경우 실시간 + 고위험 임계값 1개, 요약 + 무제한 수준 1개의 두 가지 채널을 만들 수 있습니다.")}
                </p>
              </div>

              <div className="grid gap-2">
                <Label htmlFor="n-rate">{tfNow("ntf.i089", "속도 제한(건/분)")}</Label>
                <Input
                  id="n-rate"
                  type="number"
                  min={0}
                  placeholder={defaultRate > 0 ? String(defaultRate) : tfNow("ntf.i090", "0 = 무제한")}
                  value={form.ratePerMin}
                  onChange={(e) => setF({ ratePerMin: e.target.value })}
                />
                <p className="text-muted-foreground text-xs">
                  {tfNow("ntf.i110", "공백으로 두고 채널 기본값을 사용합니다. 0은 흐름 제한이 없음을 의미합니다. 제한을 초과하면 메시지가 손실되지는 않지만 전송이 지연될 뿐입니다.")}
                </p>
              </div>

              <div className="border-t pt-4">
                <p className="mb-3 font-medium text-sm">{tfNow("ntf.i091", "필터 규칙(비우면 필터링 없음)")}</p>
                <div className="grid gap-4">
                  <div className="grid gap-2">
                    <Label>{tfNow("ntf.i092", "최소 등급")}</Label>
                    <Select
                      value={form.minSeverity || "all"}
                      onValueChange={(v) => setF({ minSeverity: v === "all" ? "" : v })}
                    >
                      <SelectTrigger>
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        {SEVERITY_OPTIONS.map((o) => (
                          <SelectItem key={o.value || "all"} value={o.value || "all"}>
                            {o.label}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  </div>
                  <div className="grid gap-2">
                    <Label htmlFor="n-inc">{tfNow("ntf.i093", "이 취약점 유형만 푸시")}</Label>
                    <Textarea
                      id="n-inc"
                      placeholder={tfNow("ntf.i094", "SQL 인젝션\n명령 실행")}
                      value={form.includeText}
                      onChange={(e) => setF({ includeText: e.target.value })}
                    />
                    <p className="text-muted-foreground text-xs">
                      {tfNow("ntf.i111", "한 줄에 하나의 키워드, 대소문자를 구분하지 않는 하위 문자열 일치. 비워두기 = 모든 유형.")}
                    </p>
                  </div>
                  <div className="grid gap-2">
                    <Label htmlFor="n-exc">{tfNow("ntf.i095", "이 취약점 유형 제외")}</Label>
                    <Textarea
                      id="n-exc"
                      placeholder={tfNow("ntf.i096", "정보 유출")}
                      value={form.excludeText}
                      onChange={(e) => setF({ excludeText: e.target.value })}
                    />
                    <p className="text-muted-foreground text-xs">
                      {tfNow("ntf.i097", "제외가 포함보다 우선 — 둘 다 일치하면 제외됩니다.")}
                    </p>
                  </div>
                  <div className="grid gap-2">
                    <Label htmlFor="n-tasks">{tfNow("ntf.i098", "작업 ID 한정")}</Label>
                    <Input
                      id="n-tasks"
                      placeholder="1, 2, 3"
                      value={form.taskIDsText}
                      onChange={(e) => setF({ taskIDsText: e.target.value })}
                    />
                  </div>
                  <div className="grid gap-2">
                    <Label htmlFor="n-assets">{tfNow("ntf.i099", "자산 ID 한정")}</Label>
                    <Input
                      id="n-assets"
                      placeholder="10, 11"
                      value={form.assetIDsText}
                      onChange={(e) => setF({ assetIDsText: e.target.value })}
                    />
                    <p className="text-muted-foreground text-xs">
                      {tfNow("ntf.i100", "작업/자산 비우면 무제한; 입력 시 취약점과 교집합이 있어야 합니다.")}
                    </p>
                  </div>
                  <div className="flex items-center gap-2 text-sm">
                    <Switch
                      checked={form.onStatusChange}
                      onCheckedChange={(v) => setF({ onStatusChange: v })}
                      aria-label={tfNow("ntf.i101", "상태 변경 수신")}
                    />
                    {tfNow("ntf.i112", "취약점 처리 상태가 변경되는 경우에도 푸시됩니다. (실시간 모드에서만 가능)")}
                  </div>
                </div>
              </div>

              <div className="flex items-center gap-2 text-sm">
                <Switch
                  checked={form.enabled}
                  onCheckedChange={(v) => setF({ enabled: v })}
                  aria-label={tfNow("icept.i020", "활성")}
                />
                {tfNow("ntf.i113", "이 채널 활성화")}
              </div>
            </div>

            <div className="flex gap-2 pt-2 pb-6">
              <Button onClick={saveForm} disabled={saving}>
                {editing ? tfNow("common.save", "저장") : tfNow("ntf.i102", "추가")}
              </Button>
              {editing && (
                <Button variant="outline" onClick={testChannel} disabled={testing}>
                  <SendIcon /> {tfNow("ntf.i114", "테스트 메시지 보내기")}
                </Button>
              )}
            </div>
          </div>
        </SheetContent>
      </Sheet>

      {/* ── 삭제 재확인 ── */}
      <AlertDialog
        open={!!pendingDelete}
        onOpenChange={(o) => {
          if (!o) setPendingDelete(null);
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {tfNow("ntf.i103", "알림 채널 「{name}」을(를) 삭제할까요?", { name: pendingDelete?.name ?? "" })}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {tfNow("ntf.i104", "삭제 후 이 채널의 필터 규칙에 맞는 알림은 더 이상 전달되지 않습니다. 되돌릴 수 없습니다.")}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deleting}>{tfNow("common.cancel", "취소")}</AlertDialogCancel>
            <AlertDialogAction
              disabled={deleting}
              onClick={(e) => {
                e.preventDefault();
                if (pendingDelete) void removeChannel(pendingDelete);
              }}
            >
              {deleting ? tfNow("common.deleting", "삭제 중…") : tfNow("common.delete", "삭제")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
