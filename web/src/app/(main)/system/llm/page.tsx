"use client";

import * as React from "react";

import { Loader2Icon, PlugZapIcon, PlusIcon, RotateCcwIcon, StarIcon, Trash2Icon, ZapIcon } from "lucide-react";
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
import { Card, CardContent } from "@/components/ui/card";
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectLabel,
  SelectSeparator,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Separator } from "@/components/ui/separator";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Switch } from "@/components/ui/switch";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { api } from "@/lib/api";
import { useT } from "@/lib/i18n/i18n-provider";
import { tfNow } from "@/lib/i18n/now";
import type { LLMPoolMember, LLMPoolStatus, LLMProfile, LLMRetryOverride } from "@/lib/types";
import { cn } from "@/lib/utils";

import { ProfileSheet } from "./_components/profile-sheet";
import { LLMQuotaPanel } from "./_components/quota";
import { RetryPolicyPanel } from "./_components/retry";
import { humanizeTestError } from "./_components/shared";

// 카드의 프로토콜 배지 색상: anthropic 주황 / openai 초록 / responses 파랑. 프로토콜 계열을 한눈에 구분한다.
const FORMAT_BADGE_CLS: Record<string, string> = {
  anthropic: "border-orange-500/40 text-orange-600 dark:text-orange-400",
  openai: "border-emerald-500/40 text-emerald-600 dark:text-emerald-400",
  "openai-responses": "border-sky-500/40 text-sky-600 dark:text-sky-400",
};

// 「비전」 배지의 hover 설명: 결론이 어떻게 나왔는지(실측 / 사용자 지정 / 프리셋 / 이름 추론).
const VISION_SOURCE_LABELS: Record<string, string> = {
  profile: tfNow("llm.i025", "사용자 지정"),
  probe: tfNow("llm.i264", "감지됨(비전 테스트)"),
  preset: tfNow("llm.i027", "벤더 프리셋"),
  name: tfNow("llm.i028", "모델명에서 추론"),
  default: tfNow("dashboard.defaultBadge", "기본"),
};

function cooldownText(secs: number) {
  if (secs <= 0) return "";
  if (secs < 60) return `${secs}s`;
  return `${Math.ceil(secs / 60)}min`;
}

// 설정 하나가 카드에 표시하는 「정상 여부」. Key를 넣지 않은 설정은 아예 요청을 보낼 수 없으므로 회로 차단보다 먼저 알려야 한다.
// 나머지 상태는 폴링의 회로 차단 기록에서 온다(폴링이 꺼져 있으면 새 기록이 생기지 않으며, 이때 「정상」 = 알려진 장애 없음).
type Health = { label: string; cls: string; hint?: string };
function healthOf(p: LLMProfile, m?: LLMPoolMember): Health {
  if (!p.api_key_hint) {
    return {
      label: tfNow("llm.i265", "키 미구성"),
      cls: "border-muted-foreground/40 text-muted-foreground",
      hint: tfNow("llm.i266", "API 키 미입력, 호출 불가"),
    };
  }
  if (m?.state === "tripped") {
    return {
      label:
        m.cooldown_secs > 0
          ? tfNow("llm.i267", "차단됨 · {cooldownSecs}", { cooldownSecs: cooldownText(m.cooldown_secs) })
          : tfNow("tasks.i208", "차단됨"),
      cls: "border-destructive/50 text-destructive",
      hint: m.last_error,
    };
  }
  if (m?.state === "degraded") {
    return {
      label: tfNow("llm.i268", "오류 · 실패 {fails}회", { fails: m.fails }),
      cls: "border-amber-500/50 text-amber-600 dark:text-amber-400",
      hint: m.last_error,
    };
  }
  return { label: tfNow("vi.ok", "정상"), cls: "border-emerald-500/50 text-emerald-600 dark:text-emerald-400" };
}

// ─────────────────────────────────────────────────────────────────────────────
// 폴링 설정 드로어
// ─────────────────────────────────────────────────────────────────────────────

function PoolSheet({
  open,
  onOpenChange,
  pool,
  onReload,
}: {
  open: boolean;
  onOpenChange: (o: boolean) => void;
  pool: LLMPoolStatus | null;
  onReload: () => Promise<void>;
}) {
  const [busy, setBusy] = React.useState(false);

  // 냉각 카운트다운은 백엔드가 계산한 남은 초다. 드로어가 열려 있고 비정상 설정이 있을 때만 정기적으로 가져와 숫자가 줄어들게 한다.
  React.useEffect(() => {
    if (!open || !pool?.enabled || !pool.chain.some((m) => m.state !== "ok")) return;
    const t = setInterval(() => void onReload(), 10_000);
    return () => clearInterval(t);
  }, [open, pool, onReload]);

  async function toggle(patch: { llm_pool_enabled?: boolean; llm_pool_bind_fallback?: boolean }) {
    if (busy) return;
    setBusy(true);
    try {
      await api.setSettings(patch);
      await onReload();
      if (patch.llm_pool_enabled !== undefined) {
        toast.success(
          patch.llm_pool_enabled ? tfNow("llm.i269", "LLM 로테이션 활성화됨") : tfNow("llm.i270", "LLM 로테이션 비활성화됨"),
        );
      } else {
        toast.success(tfNow("llm.i271", "폴백 설정 업데이트됨"));
      }
    } catch (e) {
      toast.error(tfNow("llm.i272", "설정 실패: {message}", { message: (e as Error).message }));
    } finally {
      setBusy(false);
    }
  }

  async function recover(id?: string) {
    try {
      await api.resetLLMPool(id);
      await onReload();
      toast.success(id ? tfNow("llm.i273", "해당 구성 복원됨") : tfNow("llm.i274", "모든 구성 복원됨"));
    } catch (e) {
      toast.error(tfNow("llm.i275", "복원 실패: {message}", { message: (e as Error).message }));
    }
  }

  const enabled = pool?.enabled ?? false;
  const chain = pool?.chain ?? [];
  // 폴링에 참여하는 구성원(「폴링에 참여하지 않음」으로 표시된 것은 제외). 순서는 백엔드가 실제로 시도하는 순서다.
  const inChain = chain.filter((m) => m.active || !m.excluded);
  const tripped = chain.filter((m) => m.state === "tripped");

  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent side="right" className="flex flex-col gap-0 p-0 data-[side=right]:sm:max-w-lg">
        <SheetHeader className="px-4">
          <SheetTitle className="flex items-center gap-2">
            <ZapIcon className="size-4" /> {tfNow("llm.i305", "LLM 폴링 · 장애 조치")}
          </SheetTitle>
          <SheetDescription>
            {tfNow("llm.i306", "활성화하면,")}<b>{tfNow("llm.i276", "모델 미지정")}</b>{tfNow("llm.i307", "현재 구성을 사용할 수 없는 경우(잔액 부족/키 무효화/현재 제한/서비스 이상) 에이전트는 자동으로 다음 구성으로 전환합니다.")}
          </SheetDescription>
        </SheetHeader>

        <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-4 pb-6">
          <div className="flex items-center justify-between gap-4 rounded-lg border p-3">
            <div className="grid gap-0.5">
              <Label className="text-sm">{tfNow("llm.i277", "로테이션 활성화")}</Label>
              <p className="text-muted-foreground text-xs">
                {tfNow("llm.i278", "기본 꺼짐. 꺼지면 활성 구성만 사용하고 실패는 그대로 실패.")}
              </p>
            </div>
            <Switch
              checked={enabled}
              disabled={busy}
              onCheckedChange={(v) => void toggle({ llm_pool_enabled: v })}
              aria-label={tfNow("llm.i279", "LLM 로테이션 스위치")}
            />
          </div>

          {enabled && (
            <>
              <div className="flex items-center justify-between gap-4 rounded-lg border p-3">
                <div className="grid gap-0.5">
                  <Label className="text-sm">{tfNow("llm.i280", "지정 모델 실패 시에도 폴백")}</Label>
                  <p className="text-muted-foreground text-xs">
                    {tfNow("llm.i308", "기본적으로 꺼짐: 에이전트 또는 작업이 특정 구성을 지정하는 경우 해당 구성만 사용합니다. 실패하면 실패합니다(조용히 다른 모델로 전환되지 않습니다). 활성화된 후 지정된 구성이 실패하면 다음 폴링 체인으로 대체됩니다.")}
                  </p>
                </div>
                <Switch
                  checked={pool?.bind_fallback ?? false}
                  disabled={busy}
                  onCheckedChange={(v) => void toggle({ llm_pool_bind_fallback: v })}
                  aria-label={tfNow("llm.i281", "바인딩 구성 실패 폴백 스위치")}
                />
              </div>

              <Separator />

              <div className="grid gap-2">
                <div className="flex items-center justify-between">
                  <Label className="text-sm">{tfNow("llm.i282", "로테이션 순서")}</Label>
                  {tripped.length > 0 && (
                    <Button size="sm" variant="ghost" onClick={() => void recover()}>
                      <RotateCcwIcon /> {tfNow("llm.i309", "전체 복원")}
                    </Button>
                  )}
                </div>
                {inChain.length < 2 && (
                  <p className="text-muted-foreground text-xs">
                    {tfNow("llm.i310", "현재")} {inChain.length} {tfNow("llm.i311", "사용 가능한 구성이 있지만 폴링은 적용되지 않습니다. API 키가 채워지고 폴링에 참여하는 구성이 2개 이상 필요합니다.")}
                  </p>
                )}
                {chain.map((m) => {
                  const excluded = m.excluded && !m.active;
                  const order = excluded ? null : inChain.findIndex((x) => x.profile_id === m.profile_id) + 1;
                  return (
                    <div
                      key={m.profile_id}
                      className={cn(
                        "grid gap-1 rounded-lg border p-2.5 text-sm",
                        excluded && "opacity-55",
                        m.state === "tripped" && "border-destructive/40",
                      )}
                    >
                      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                        <span className="w-5 shrink-0 text-center font-mono text-muted-foreground text-xs">
                          {order ?? "—"}
                        </span>
                        <span className="font-medium">{m.name}</span>
                        {m.active && (
                          <Badge variant="outline" className="border-amber-400/50 text-amber-500">
                            {tfNow("ag.i178", "활성")}
                          </Badge>
                        )}
                        {excluded && <Badge variant="outline">{tfNow("llm.i141", "로테이션 미참여")}</Badge>}
                        <div className="ml-auto flex items-center gap-2">
                          {m.state === "tripped" && m.cooldown_secs > 0 && (
                            <span className="text-muted-foreground text-xs">{tfNow("llm.i312", "쿨다운")} {cooldownText(m.cooldown_secs)}</span>
                          )}
                          {m.state === "degraded" && (
                            <span className="text-muted-foreground text-xs">{tfNow("llm.i313", "연속 실패")} {m.fails} {tfNow("llm.i314", "회")}</span>
                          )}
                          {m.state !== "ok" && (
                            <Button
                              size="icon"
                              variant="ghost"
                              className="size-7"
                              aria-label={tfNow("llm.i283", "즉시 복구")}
                              title={tfNow("llm.i284", "즉시 복구: 차단 해제, 다음 호출에서 이 구성 재시도")}
                              onClick={() => void recover(m.profile_id)}
                            >
                              <RotateCcwIcon className="size-3.5" />
                            </Button>
                          )}
                        </div>
                      </div>
                      <div className="flex flex-wrap items-center gap-x-3 pl-7 text-muted-foreground text-xs">
                        <code className="truncate font-mono">{m.model}</code>
                        {!m.active && <span>{tfNow("icept.i084", "우선순위")} {m.priority}</span>}
                      </div>
                      {m.last_error && (
                        <p className="truncate pl-7 font-mono text-muted-foreground text-xs" title={m.last_error}>
                          {m.last_error}
                        </p>
                      )}
                    </div>
                  );
                })}
                {chain.length === 0 && (
                  <div className="rounded-lg border border-dashed p-4 text-center text-muted-foreground text-sm">
                    {tfNow("llm.i315", "프로파일 없음")}
                  </div>
                )}
              </div>

              <div className="rounded-lg border border-dashed p-3 text-muted-foreground text-xs leading-relaxed">
                {tfNow("llm.i316", "활성화된 구성은 항상 첫 번째 순위를 가지며, 나머지 구성은 높은 우선순위에서 낮은 우선순위로 정렬됩니다(각 구성에서 설정). 특정 구성에 실패하면 냉각 모드로 들어갑니다(60초 → 5분 → 30분). 냉각 기간 동안에는 건너뛰고 복구 후에 자동으로 다시 전환됩니다. 컨텍스트 창이 맞지 않으면 현재 요청된 구성을 건너뜁니다. 지정된 모델을 사용하는 에이전트 및 작업은 기본적으로 폴링에 참여하지 않습니다.")}
              </div>
            </>
          )}
        </div>
      </SheetContent>
    </Sheet>
  );
}

// ─────────────────────────────────────────────────────────────────────────────
// 모델 설정 드로어(생성 / 편집이 같은 폼을 공유)
export default function LLMPage() {
  const { t, tf } = useT();
  const [profiles, setProfiles] = React.useState<LLMProfile[]>([]);
  // 독립 프롬프트 상한은 백엔드가 내려 준다. 0 = 알 수 없음(사전 검증하지 않고 저장 시 백엔드 문구를 기준으로 함).
  const [promptMaxRunes, setPromptMaxRunes] = React.useState(0);
  const [pool, setPool] = React.useState<LLMPoolStatus | null>(null);
  const [poolOpen, setPoolOpen] = React.useState(false);
  // 드로어의 열림 상태와 내용은 따로 저장한다. 닫을 때 editing을 그대로 두지 않으면 닫힘 애니메이션 동안 제목이
  // 「X 편집」에서 「새로 만들기」로 깜빡인다. editing = null은 새로 만들기를 뜻한다.
  const [editOpen, setEditOpen] = React.useState(false);
  const [editing, setEditing] = React.useState<LLMProfile | null>(null);
  // 삭제 재확인: 작업이 참조 중인 LLM 설정을 실수로 지우면 진행 중인 작업이 곧바로 모델을 잃는다.
  const [pendingDelete, setPendingDelete] = React.useState<LLMProfile | null>(null);
  const [deleting, setDeleting] = React.useState(false);
  const openEditor = React.useCallback((p: LLMProfile | null) => {
    setEditing(p);
    setEditOpen(true);
  }, []);

  const loadPool = React.useCallback(async () => {
    try {
      setPool(await api.llmPool());
    } catch {
      /* ignore */
    }
  }, []);

  const load = React.useCallback(async () => {
    try {
      const meta = await api.llmProfilesMeta();
      setProfiles(meta.profiles);
      setPromptMaxRunes(meta.promptMaxRunes);
    } catch {
      /* ignore */
    }
    await loadPool();
  }, [loadPool]);

  React.useEffect(() => {
    void load();
  }, [load]);

  // 카드의 헬스 배지는 profile id로 폴링 상태를 가져온다.
  const health = React.useMemo(() => {
    const m = new Map<string, LLMPoolMember>();
    for (const c of pool?.chain ?? []) m.set(c.profile_id, c);
    return m;
  }, [pool]);

  async function activate(id: string, name: string) {
    try {
      await api.activateLLMProfile(id);
      toast.success(tfNow("llm.i285", "활성화됨: {name}", { name: name }));
      await load();
    } catch (e) {
      toast.error(tfNow("llm.i286", "활성화 실패: {message}", { message: (e as Error).message }));
    }
  }

  // 카드 빠른 테스트(v0.4.91): 편집 드로어에 들어가지 않고도 설정을 쓸 수 있는지 확인한다.
  // profile id만 전달하고 Key는 백엔드가 DB에서 가져온다. 실패하면 읽기 쉬운 말로 분류해 알려 준다.
  const [quickTesting, setQuickTesting] = React.useState<string>("");
  async function quickTest(p: LLMProfile) {
    if (quickTesting) return;
    setQuickTesting(p.id);
    try {
      const c = await api.llmCheck(p.format, p.base_url ?? "", "", p.proxy ?? "", Number(p.id), p.user_agent ?? "");
      if (c.ok) {
        const t = await api.testLLM(
          p.format,
          p.model,
          p.base_url ?? "",
          "",
          p.proxy ?? "",
          p.thinking_type ?? "",
          p.reasoning_effort ?? "",
          Number(p.id),
          p.streaming ?? true,
          p.session_header_key ?? "",
          p.user_agent ?? "",
        );
        if (t.ok)
          toast.success(
            tfNow("llm.i287", "「{name}」연결 정상 · {latencyMs}ms · {model}", {
              name: p.name,
              latencyMs: t.latency_ms ?? "?",
              model: t.model ?? p.model,
            }),
          );
        else
          toast.error(
            tfNow("llm.i288", "「{name}」실측 실패: {error}", { name: p.name, error: humanizeTestError(t.error ?? "") }),
            { duration: 10000 },
          );
      } else {
        toast.error(
          tfNow("llm.i289", "「{name}」연결 검사: {error}", {
            name: p.name,
            error: c.error_human ?? c.error ?? tfNow("tasks.i150", "알 수 없음"),
          }),
          { duration: 10000 },
        );
      }
    } catch (e) {
      toast.error(tfNow("llm.i045", "테스트 오류: {message}", { message: (e as Error).message }));
    } finally {
      setQuickTesting("");
    }
  }

  async function remove(p: LLMProfile) {
    if (p.is_default) {
      toast.error(tfNow("llm.i290", "현재 활성 구성은 삭제 불가"));
      return;
    }
    setDeleting(true);
    try {
      await api.deleteLLMProfile(p.id);
      toast.success(tfNow("llm.i291", "삭제됨: {name}", { name: p.name }));
      await load();
      setPendingDelete(null);
    } catch (e) {
      toast.error(tfNow("chat.i029", "삭제 실패: {message}", { message: (e as Error).message }));
    } finally {
      setDeleting(false);
    }
  }

  const poolOn = pool?.enabled ?? false;

  return (
    <div className="flex flex-1 flex-col gap-4 md:gap-6">
      <div className="flex flex-wrap items-start justify-between gap-3 rounded-xl bg-card px-5 py-4 ring-1 ring-foreground/10 shadow-xs">
        <div>
          <h1 className="font-semibold text-xl tracking-tight">LLM</h1>
          <p className="text-muted-foreground text-sm">{t("llm.pageDesc")}</p>
        </div>
        <div className="flex items-center gap-2">
          <Button size="sm" variant="outline" onClick={() => setPoolOpen(true)}>
            <ZapIcon /> {t("llm.poolConfig")}
            {poolOn && (
              <Badge variant="outline" className="ml-1 border-emerald-500/50 text-emerald-600 dark:text-emerald-400">
                {t("llm.poolOn")}
              </Badge>
            )}
          </Button>
          <Button size="sm" variant="outline" onClick={() => openEditor(null)}>
            <PlusIcon /> {t("llm.new")}
          </Button>
        </div>
      </div>

      <Tabs defaultValue="profiles" className="flex-1">
        <div className="max-w-full overflow-x-auto [scrollbar-width:none]">
          <TabsList>
            <TabsTrigger value="profiles">{t("llm.tabProfiles")}</TabsTrigger>
            <TabsTrigger value="retry">{t("llm.tabRetry")}</TabsTrigger>
            <TabsTrigger value="quota">{t("llm.tabQuota")}</TabsTrigger>
          </TabsList>
        </div>

        <TabsContent value="profiles" className="mt-4">
          <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
            {profiles.map((p) => {
              const h = healthOf(p, health.get(p.id));
              return (
                // biome-ignore lint/a11y/useSemanticElements: 카드 안에 자체 동작 버튼이 있어 네이티브 <button>을 쓰면 버튼이 중첩된다(잘못된 HTML)
                <Card
                  key={p.id}
                  role="button"
                  tabIndex={0}
                  onClick={() => openEditor(p)}
                  onKeyDown={(e) => {
                    if (e.key === "Enter" || e.key === " ") {
                      e.preventDefault();
                      openEditor(p);
                    }
                  }}
                  className={cn(
                    "cursor-pointer gap-0 py-4 outline-none transition-colors hover:border-foreground/30",
                    p.is_default && "border-amber-400/50 bg-amber-400/5",
                  )}
                >
                  <CardContent className="grid gap-2 px-4">
                    <div className="flex items-start gap-2">
                      <StarIcon
                        className={cn(
                          "mt-0.5 size-4 shrink-0",
                          p.is_default ? "fill-amber-400 text-amber-400" : "text-muted-foreground",
                        )}
                      />
                      <div className="min-w-0 flex-1">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="truncate font-medium text-sm">{p.name}</span>
                          <Badge variant="outline" className={cn("uppercase", FORMAT_BADGE_CLS[p.format])}>
                            {p.format}
                          </Badge>
                          {p.prompt?.trim() && (
                            <Badge variant="outline" className="px-1.5 py-0 text-[10px]">
                              {tfNow("llm.i292", "개별 프롬프트")}
                            </Badge>
                          )}
                          {p.vision && (
                            <Badge
                              variant="outline"
                              className="border-sky-500/40 px-1.5 py-0 text-[10px] text-sky-600 dark:text-sky-400"
                              title={tfNow("llm.i293", "비전: 이미지 입력 지원({visionSource})", {
                                visionSource: VISION_SOURCE_LABELS[p.vision_source ?? "default"] ?? p.vision_source,
                              })}
                            >
                              {tfNow("llm.i317", "비전")}
                            </Badge>
                          )}
                          <Badge variant="outline" className={cn("ml-auto", h.cls)} title={h.hint}>
                            {h.label}
                          </Badge>
                        </div>
                        <code className="mt-1 block truncate font-mono text-muted-foreground text-xs">{p.model}</code>
                      </div>
                    </div>

                    <div className="flex flex-wrap gap-x-3 gap-y-0.5 pl-6 text-muted-foreground text-xs">
                      {p.api_key_hint && <span>{p.api_key_hint}</span>}
                      <span>
                        {p.rate_per_second}/s · {p.rate_per_minute}/min
                      </span>
                      {p.proxy && <span className="truncate">{tfNow("llm.i318", "프록시")} {p.proxy}</span>}
                      {p.reasoning_effort && (
                        <span>{tfNow("llm.i319", "effort")} {p.reasoning_effort === "off" ? tfNow("llm.i294", "끔") : p.reasoning_effort}</span>
                      )}
                      {/* 폴링 관련 두 필드는 폴링이 켜져 있을 때만 의미가 있으므로, 꺼져 있으면 자리를 차지하지 않는다 */}
                      {poolOn &&
                        !p.is_default &&
                        (p.pool_exclude ? (
                          <span>{tfNow("llm.i141", "로테이션 미참여")}</span>
                        ) : (
                          <span>{tfNow("icept.i084", "우선순위")} {p.priority ?? 0}</span>
                        ))}
                    </div>

                    <div className="mt-1 flex gap-2">
                      <Button
                        size="sm"
                        variant="outline"
                        className="flex-1"
                        disabled={p.is_default}
                        onClick={(e) => {
                          e.stopPropagation();
                          void activate(p.id, p.name);
                        }}
                      >
                        {p.is_default ? t("llm.activated") : t("llm.setActive")}
                      </Button>
                      <Button
                        size="sm"
                        variant="outline"
                        disabled={quickTesting === p.id}
                        onClick={(e) => {
                          e.stopPropagation();
                          void quickTest(p);
                        }}
                      >
                        {quickTesting === p.id ? <Loader2Icon className="animate-spin" /> : <PlugZapIcon />}
                        {t("llm.test")}
                      </Button>
                      <Button
                        size="icon"
                        variant="outline"
                        aria-label={tfNow("llm.i295", "구성 삭제")}
                        onClick={(e) => {
                          e.stopPropagation();
                          setPendingDelete(p);
                        }}
                      >
                        <Trash2Icon className="text-destructive" />
                      </Button>
                    </div>
                  </CardContent>
                </Card>
              );
            })}
            {profiles.length === 0 && (
              <Empty className="col-span-full border border-dashed">
                <EmptyHeader>
                  <EmptyMedia variant="icon">
                    <PlugZapIcon />
                  </EmptyMedia>
                  <EmptyTitle>{t("llm.emptyTitle")}</EmptyTitle>
                  <EmptyDescription>{t("llm.emptyBody")}</EmptyDescription>
                </EmptyHeader>
              </Empty>
            )}
          </div>
        </TabsContent>

        <TabsContent value="retry" className="mt-4">
          <RetryPolicyPanel />
        </TabsContent>

        <TabsContent value="quota" className="mt-4">
          <LLMQuotaPanel profiles={profiles} />
        </TabsContent>
      </Tabs>

      <ProfileSheet
        profile={editing}
        open={editOpen}
        onOpenChange={setEditOpen}
        onSaved={() => void load()}
        promptMaxRunes={promptMaxRunes}
      />
      <PoolSheet open={poolOpen} onOpenChange={setPoolOpen} pool={pool} onReload={loadPool} />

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
              {tf("llm.deleteTitle", "LLM 설정 \"{name}\"을(를) 삭제할까요?", { name: pendingDelete?.name })}
            </AlertDialogTitle>
            <AlertDialogDescription>{t("llm.deleteBody")}</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deleting}>{tfNow("common.cancel", "취소")}</AlertDialogCancel>
            <AlertDialogAction
              disabled={deleting}
              onClick={(e) => {
                e.preventDefault();
                if (pendingDelete) void remove(pendingDelete);
              }}
            >
              {deleting ? tf("common.deleting", "삭제 중…") : t("common.delete")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
