"use client";

import * as React from "react";

import { RefreshCwIcon } from "lucide-react";

import { ChainInspector } from "@/components/chain/chain-inspector";
import { ChainList } from "@/components/chain/chain-list";
import { ChainMap } from "@/components/chain/chain-map";
import type { PromptChainController } from "@/components/chain/use-prompt-chain";
import { Button } from "@/components/ui/button";
import { Sheet, SheetContent, SheetTitle } from "@/components/ui/sheet";
import { tfNow } from "@/lib/i18n/now";
import { cn } from "@/lib/utils";

// 조립 체인 외피: 스테이지(목록 또는 관계도) + 인스펙터. 둘은 같은 모델과 같은 선택을 읽는다.
// 콘텐츠 컨테이너 너비가 ≥ 900이면 나란히 항상 표시하고, 더 좁으면 인스펙터를 오른쪽에서 밀려 나오는 모달 패널로 바꾼다.
// 측정 컨테이너는 항상 DOM에 있어야 한다. ResizeObserver를 조건부로 렌더링되는 노드에 걸면 첫 렌더링에서
// null을 받아 다시는 관찰하지 않으므로, 브레이크포인트와 스테이지 너비가 영원히 초깃값에 머문다.

export function AgentPromptChain({
  pc,
  view,
  panelOpen,
  onPanelOpenChange,
  onStageWidth,
}: {
  pc: PromptChainController;
  view: "list" | "map";
  panelOpen: boolean;
  onPanelOpenChange: (open: boolean) => void;
  onStageWidth: (width: number) => void;
}) {
  const wrapRef = React.useRef<HTMLDivElement>(null);
  const [wide, setWide] = React.useState(true);
  const widthCb = React.useRef(onStageWidth);
  widthCb.current = onStageWidth;

  React.useEffect(() => {
    const el = wrapRef.current;
    if (!el) return;
    const ro = new ResizeObserver((entries) => {
      const w = Math.round(entries[0]?.contentRect.width ?? 0);
      setWide(w >= 900);
      widthCb.current(w);
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  // 좁은 컨테이너에서는 객체를 선택하면 패널을 연다. 「개요」와 닫기는 사용자가 조작한다.
  React.useEffect(() => {
    if (!wide && pc.sel) onPanelOpenChange(true);
  }, [wide, pc.sel, onPanelOpenChange]);

  // Esc는 선택을 해제한다. 포커스가 입력 컨트롤에 있으면 컨트롤이 처리한다. 저장하지 않은 초안이 있으면 먼저 확인한다.
  React.useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape" || !pc.sel) return;
      // 다른 리스너(팝업, 입력기)가 이미 이 Esc를 소비했다면 다시 끼어들지 않는다.
      if (e.defaultPrevented) return;
      const t = e.target as HTMLElement | null;
      if (t && (/^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName) || t.isContentEditable)) return;
      // 팝업(좁은 컨테이너의 인스펙터, 확인 상자, 드롭다운, 메뉴)은 Esc를 직접 처리한다. 팝업만 닫고 선택은 해제하지 않는다.
      // alertdialog는 반드시 따로 적어야 한다. 확인 상자는 AlertDialog를 쓰며 role이 dialog가 아니라
      // alertdialog이므로, 빠뜨리면 Esc가 팝업을 닫으면서 선택까지 해제하고 심지어 돌아와 한 번 더 띄운다.
      if (
        t?.closest(
          '[role="dialog"],[role="alertdialog"],[role="menu"],[role="listbox"],[data-radix-popper-content-wrapper]',
        )
      )
        return;
      e.preventDefault();
      const id = pc.sel;
      void (async () => {
        if (!(await pc.confirmDiscard())) return;
        void pc.select(null);
        requestAnimationFrame(() => {
          pc.stageRef.current?.querySelector<HTMLElement>(`[data-id="${CSS.escape(id)}"]`)?.focus();
        });
      })();
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [pc]);

  const onStageClick = (e: React.MouseEvent) => {
    if (!pc.sel) return;
    const t = e.target as HTMLElement;
    if (t.closest("[data-chain-item]")) return;
    void (async () => {
      if (!(await pc.confirmDiscard())) return;
      void pc.select(null);
    })();
  };

  const body =
    pc.loading && !pc.chain ? (
      <div className="grid gap-2">
        {Array.from({ length: 3 }).map((_, i) => (
          <div key={i} className="grid gap-2">
            <div className="h-6 w-40 animate-pulse rounded bg-muted/60" />
            {Array.from({ length: 4 }).map((__, j) => (
              <div key={j} className="h-9 animate-pulse rounded-md border bg-muted/40" />
            ))}
          </div>
        ))}
      </div>
    ) : pc.error ? (
      <div className="rounded-lg border border-red-700/40 bg-red-700/5 p-4 dark:border-red-400/40 dark:bg-red-400/5">
        <p className="font-medium text-red-700 text-sm dark:text-red-400">{tfNow("chain.i001", "어셈블리 체인 읽기 실패")}</p>
        <p className="mt-1 text-muted-foreground text-xs">{pc.error}</p>
        <Button
          className="mt-3 text-xs focus-visible:ring-2 focus-visible:ring-foreground"
          size="sm"
          variant="outline"
          onClick={pc.reload}
        >
          <RefreshCwIcon className="size-3.5" /> {tfNow("common.retry", "재시도")}
        </Button>
      </div>
    ) : !pc.chain ? (
      <p className="p-4 text-center text-muted-foreground text-sm">{tfNow("chain.i002", "(어셈블리 데이터 없음)")}</p>
    ) : (
      <div
        className={cn(
          "grid min-h-0 flex-1 gap-0",
          wide ? "grid-cols-[clamp(560px,62%,880px)_minmax(0,1fr)]" : "grid-cols-1",
        )}
      >
        <div
          ref={pc.stageRef}
          role="group"
          aria-label={tfNow("chain.i003", "어셈블리 스테이지")}
          className="relative min-w-0 overflow-auto"
          onClick={onStageClick}
        >
          {view === "map" ? <ChainMap pc={pc} /> : <ChainList pc={pc} />}
        </div>
        {wide && (
          <aside
            aria-label={tfNow("chain.i004", "인스펙터")}
            className="min-h-0 min-w-0 overflow-auto border-l pb-4 pl-5"
          >
            <div className="max-w-[720px]">
              <ChainInspector pc={pc} />
            </div>
          </aside>
        )}
      </div>
    );

  return (
    <div ref={wrapRef} className="flex min-h-0 flex-1 flex-col">
      {body}
      {!wide && !!pc.chain && (
        <Sheet open={panelOpen} onOpenChange={onPanelOpenChange}>
          <SheetContent side="right" className="w-full overflow-y-auto p-4 sm:max-w-[480px]">
            {/* Radix는 대화상자에 접근 가능한 이름을 요구한다. 없으면 화면 낭독기가 이름 없는 dialog를 받게 된다. */}
            <SheetTitle className="sr-only">{tfNow("chain.i005", "어셈블리 체인 인스펙터")}</SheetTitle>
            <ChainInspector pc={pc} />
          </SheetContent>
        </Sheet>
      )}
    </div>
  );
}
