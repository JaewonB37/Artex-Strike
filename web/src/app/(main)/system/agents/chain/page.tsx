"use client";

import * as React from "react";

import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";

import {
  ArrowLeftIcon,
  MoreHorizontalIcon,
  RefreshCwIcon,
  SlidersHorizontalIcon,
  TriangleAlertIcon,
  XIcon,
} from "lucide-react";
import { toast } from "sonner";

import { AgentLLMRoutePanel } from "@/components/agent-llm-route";
import { AgentPromptChain } from "@/components/agent-prompt-chain";
import { usePromptChain } from "@/components/chain/use-prompt-chain";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { api } from "@/lib/api";
import { tfNow } from "@/lib/i18n/now";
import type { Agent, LLMProfile } from "@/lib/types";
import { cn } from "@/lib/utils";

// 전체 체인 페이지: 페이지 머리글 + 스테이지 + 인스펙터, 단일 세로 스크롤.
// URL 계약: /system/agents/chain?key=<agentKey>&profile=<profileId>&view=list|map|route&sel=<객체 id>.
// profile은 해석 미리보기만 바꾸고 바인딩은 바꾸지 않는다. 미리보기에서 독립 프롬프트를 저장하면 (이 Agent × 이 구성)의 재정의가 기록된다.

const DEFAULT_AGENT = "worker";
type View = "list" | "map" | "route";

/**
 * 뷰포트 높이 외피: height = innerHeight − 위쪽 경계 − 메인 영역 아래 안쪽 여백.
 * 이전 버전은 16으로 계산했지만 메인 영역의 아래 안쪽 여백은 24라서 페이지 전체에 8px 스크롤이 더 생겼다(N6).
 * 여기서는 메인 영역의 실제 아래 안쪽 여백을 읽으므로 두 브레이크포인트(16 / 24) 모두 맞다.
 */
function useShellSize(ref: React.RefObject<HTMLElement | null>) {
  const [size, setSize] = React.useState({ h: 520, w: 0 });
  React.useEffect(() => {
    const el = ref.current;
    if (!el) return;
    let raf = 0;
    const read = () => {
      const rect = el.getBoundingClientRect();
      const parent = el.parentElement;
      const padBottom = parent ? Number.parseFloat(getComputedStyle(parent).paddingBottom) || 0 : 0;
      const h = Math.max(520, Math.round(window.innerHeight - rect.top - padBottom));
      const w = Math.round(rect.width);
      setSize((prev) => (prev.h === h && prev.w === w ? prev : { h, w }));
    };
    const schedule = () => {
      cancelAnimationFrame(raf);
      raf = requestAnimationFrame(read);
    };
    read();
    // 뷰포트와 메인 영역 크기만 따른다. scroll은 감시하지 않는다. rect.top이 스크롤에 따라 변해 외피 높이가 계속 커지기 때문이다.
    window.addEventListener("resize", schedule);
    const ro = new ResizeObserver(schedule);
    if (el.parentElement) ro.observe(el.parentElement);
    return () => {
      cancelAnimationFrame(raf);
      window.removeEventListener("resize", schedule);
      ro.disconnect();
    };
  }, [ref]);
  return size;
}

const focusRing = "focus-visible:ring-2 focus-visible:ring-foreground";

function ChainPageInner() {
  const router = useRouter();
  const searchParams = useSearchParams();
  const key = searchParams.get("key")?.trim() || DEFAULT_AGENT;
  const profileParam = searchParams.get("profile")?.trim() || "";
  const rawView = searchParams.get("view");
  // 옛 링크의 view=chain은 목록과 같게 취급한다.
  const view: View = rawView === "route" ? "route" : rawView === "map" ? "map" : "list";
  const sel = searchParams.get("sel")?.trim() || null;

  const [agents, setAgents] = React.useState<Agent[]>([]);
  const [profiles, setProfiles] = React.useState<LLMProfile[]>([]);
  const [stageWidth, setStageWidth] = React.useState(0);
  const [panelOpen, setPanelOpen] = React.useState(false);

  React.useEffect(() => {
    api
      .agents()
      .then(setAgents)
      .catch(() => setAgents([]));
  }, []);
  React.useEffect(() => {
    api
      .llmProfiles()
      .then(setProfiles)
      .catch(() => setProfiles([]));
  }, []);

  const url = React.useCallback(
    (next: { key?: string; profile?: string; view?: View; sel?: string | null }) => {
      const q = new URLSearchParams();
      q.set("key", next.key ?? key);
      const profile = next.profile ?? profileParam;
      if (profile) q.set("profile", profile);
      const v = next.view ?? view;
      if (v !== "list") q.set("view", v);
      const s = next.sel !== undefined ? next.sel : sel;
      if (s) q.set("sel", s);
      return `/system/agents/chain?${q.toString()}`;
    },
    [key, profileParam, view, sel],
  );

  const pc = usePromptChain({
    agentKey: key,
    profileId: profileParam || undefined,
    active: view !== "route",
    sel,
    onSelect: (id) => router.replace(url({ sel: id })),
  });

  const shellRef = React.useRef<HTMLDivElement>(null);
  const { h: height, w: shellWidth } = useShellSize(shellRef);
  const compact = shellWidth > 0 && shellWidth < 1100;
  // 스테이지 너비 = 콘텐츠 너비 ≥ 900일 때 clamp(560, 62%, 880)(≥560이라 항상 충분). 더 좁으면 한 열을 단독으로 차지한다.
  // 콘텐츠 너비 자체가 520 미만일 때만 관계도를 정말로 넣을 수 없다.
  const mapUnavailable = stageWidth > 0 && stageWidth < 520;

  const guard = () => pc.confirmDiscard();

  async function switchAgent(next: string) {
    if (!(await guard())) return;
    setPanelOpen(false);
    router.replace(url({ key: next, profile: "", sel: null }));
  }

  async function setProfile(next: string) {
    if (!(await guard())) return;
    setPanelOpen(false);
    router.replace(url({ profile: next === "__none__" ? "" : next, sel: null }));
  }

  async function setView(next: View) {
    // 목록과 관계도를 오가도 초안이 사라지지 않으므로(인스펙터를 다시 마운트하지 않음) 확인이 필요 없다.
    // LLM 라우팅으로 전환하면 조립 체인과 저장하지 않은 편집 영역이 언마운트되므로 먼저 확인한다.
    if (next === "route" && view !== "route" && !(await guard())) return;
    router.replace(url({ view: next }));
  }

  // 관계도를 넣을 수 없을 때 disabled로 클릭을 조용히 막지 않는다. 버튼은 계속 누를 수 있고, 누르면 이유를 알려 준다.
  async function requestView(next: View) {
    if (next === "map" && mapUnavailable) {
      toast.warning(tfNow("ag.i001", "창이 너무 좁음: 그래프는 최소 520px 필요 — 창을 넓히거나 목록 사용"));
      return;
    }
    await setView(next);
  }

  // 옛 링크가 ?view=map을 직접 달고 와도 URL을 조용히 고치지 않고, 왜 목록으로 돌아갔는지 설명한다.
  const mapFallbackNotified = React.useRef(false);
  React.useEffect(() => {
    if (view !== "map") {
      mapFallbackNotified.current = false;
      return;
    }
    if (!mapUnavailable) return;
    if (!mapFallbackNotified.current) {
      mapFallbackNotified.current = true;
      toast.warning(tfNow("ag.i002", "창이 좁아 그래프 표시 불가, 목록으로 전환(최소 520px 필요)"));
    }
    router.replace(url({ view: "list" }));
  }, [view, mapUnavailable, router, url]);

  const builtin = agents.filter((a) => a.builtin);
  const custom = agents.filter((a) => !a.builtin);
  const attention = pc.model?.attention.length ?? 0;

  return (
    <div ref={shellRef} className="flex flex-col" style={{ height }}>
      <div className="flex min-h-12 shrink-0 flex-wrap items-center gap-3 border-b pb-2.5">
        <Button asChild variant="ghost" size="icon-sm" className={focusRing}>
          <Link href="/system/agents" aria-label={tfNow("ag.i003", "Agent 목록으로 돌아가기")}>
            <ArrowLeftIcon className="size-4" />
          </Link>
        </Button>
        <h1 className="whitespace-nowrap font-semibold text-xl tracking-tight">{tfNow("ag.i004", "전체 체인")}</h1>

        <Select value={key} onValueChange={switchAgent}>
          <SelectTrigger
            className={cn("h-8 w-full max-w-60 text-xs", focusRing)}
            aria-label={tfNow("ag.i005", "Agent 전환")}
          >
            <SelectValue placeholder={tfNow("ag.i006", "Agent 선택")} />
          </SelectTrigger>
          <SelectContent>
            {builtin.map((a) => (
              <SelectItem key={a.key} value={a.key}>
                <span className="truncate">{a.name}</span>
                {!compact && <span className="ml-2 font-mono text-muted-foreground text-xs">{a.key}</span>}
              </SelectItem>
            ))}
            {custom.map((a) => (
              <SelectItem key={a.key} value={a.key}>
                <span className="truncate">{a.name}</span>
                {!compact && <span className="ml-2 font-mono text-muted-foreground text-xs">{a.key}</span>}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>

        <Select value={profileParam || "__none__"} onValueChange={setProfile}>
          <SelectTrigger
            className={cn("h-8 w-full max-w-60 font-mono text-xs", focusRing)}
            aria-label={tfNow("ag.i007", "LLM 구성 미리보기(바인딩 변경 안 함)")}
            title={tfNow("ag.i008", "미리보기는 Agent 바인딩을 바꾸지 않습니다. 미리보기 중 개별 프롬프트를 저장하면 (이 Agent × 미리보기 구성)의 재정의가 기록됩니다")}
          >
            <span className="shrink-0 text-muted-foreground">
              {profileParam ? tfNow("ag.i009", "미리보기 중") : tfNow("ag.i010", "미리보기 구성")}
            </span>
            <SelectValue placeholder={tfNow("ag.i011", "미리보기 안 함")} />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="__none__">{tfNow("ag.i012", "미리보기 안 함(실제 해석대로)")}</SelectItem>
            {profiles.map((p) => (
              <SelectItem key={p.id} value={p.id}>
                <span className="truncate">{p.name}</span>
                <span className="ml-2 font-mono text-muted-foreground text-xs">#{p.id}</span>
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        {profileParam && (
          <Button
            size="icon-sm"
            variant="ghost"
            aria-label={tfNow("ag.i013", "미리보기 지우기")}
            className={focusRing}
            onClick={() => setProfile("__none__")}
          >
            <XIcon className="size-3.5" />
          </Button>
        )}

        <div
          className="inline-flex shrink-0 items-center gap-0.5 rounded-md border p-0.5"
          role="tablist"
          aria-label={tfNow("ag.i014", "보기")}
        >
          {(
            [
              ["list", tfNow("ag.i015", "목록")],
              ["map", tfNow("ag.i016", "그래프")],
              ["route", tfNow("ag.i017", "LLM 라우팅")],
            ] as const
          ).map(([v, label]) => (
            <Button
              key={v}
              size="sm"
              variant={view === v ? "secondary" : "ghost"}
              className={cn("h-6 px-2.5 text-xs", focusRing)}
              role="tab"
              aria-selected={view === v}
              aria-disabled={v === "map" && mapUnavailable ? true : undefined}
              title={
                v === "map" && mapUnavailable ? tfNow("ag.i018", "스테이지가 좁음(520px 미만) — 그래프 미제공") : undefined
              }
              onClick={() => requestView(v)}
            >
              {label}
            </Button>
          ))}
        </div>

        <span className="flex-1" />

        {view !== "route" && (
          <>
            <button
              type="button"
              className={cn(
                "inline-flex h-7 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-full border px-2.5 text-xs",
                focusRing,
                attention > 0 ? "text-amber-700 dark:text-amber-400" : "text-muted-foreground",
              )}
              title={tfNow("ag.i019", "개요로 돌아가기")}
              onClick={() => {
                void (async () => {
                  if (!(await guard())) return;
                  void pc.select(null);
                  if (stageWidth > 0 && stageWidth < 900) setPanelOpen(true);
                })();
              }}
            >
              {attention > 0 ? (
                <>
                  <TriangleAlertIcon className="size-3.5" aria-hidden="true" />
                  {tfNow("ag.i195", "주의 필요")} {attention}
                </>
              ) : (
                tfNow("vi.ok", "정상")
              )}
              {pc.stale && !compact && (
                <span className="text-muted-foreground">{tfNow("ag.i020", " · 데이터가 오래되었을 수 있음")}</span>
              )}
            </button>
            <Button
              size="icon-sm"
              variant="ghost"
              aria-label={tfNow("common.refresh", "새로 고침")}
              disabled={pc.loading}
              className={focusRing}
              onClick={() => {
                void (async () => {
                  if (!(await guard())) return;
                  pc.reload();
                })();
              }}
            >
              <RefreshCwIcon className={cn("size-4", pc.loading && "animate-spin")} />
            </Button>
          </>
        )}
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button size="icon-sm" variant="ghost" aria-label={tfNow("common.more", "더 보기")} className={focusRing}>
              <MoreHorizontalIcon className="size-4" />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end">
            <DropdownMenuItem asChild>
              <Link href={`/system/agents/detail?key=${encodeURIComponent(key)}`}>
                <SlidersHorizontalIcon /> {tfNow("ag.i196", "Agent 설정으로")}
              </Link>
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>

      <div className="mt-3 flex min-h-0 flex-1 flex-col">
        {view === "route" ? (
          <AgentLLMRoutePanel agentKey={key} active />
        ) : (
          <AgentPromptChain
            pc={pc}
            view={view}
            panelOpen={panelOpen}
            onPanelOpenChange={setPanelOpen}
            onStageWidth={setStageWidth}
          />
        )}
      </div>
    </div>
  );
}

// useSearchParams must sit under a Suspense boundary for static export.
// null이 아니라 스켈레톤: 뷰 전환/첫 화면 데이터 조회 중에 "지금 무슨 일이 일어나는지" 보여야 한다.
function ChainPageSkeleton() {
  return (
    <div className="flex flex-col gap-3" role="status" aria-busy="true" aria-label={tfNow("ag.i021", "로딩 중")}>
      <div className="h-8 w-40 animate-pulse rounded-md bg-muted" />
      <div className="h-20 animate-pulse rounded-lg bg-muted" />
      <div className="h-20 animate-pulse rounded-lg bg-muted" />
      <div className="h-20 animate-pulse rounded-lg bg-muted" />
    </div>
  );
}

export default function AgentChainPage() {
  return (
    <React.Suspense fallback={<ChainPageSkeleton />}>
      <ChainPageInner />
    </React.Suspense>
  );
}
