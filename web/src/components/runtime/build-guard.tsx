"use client";

import * as React from "react";

import { RefreshCwIcon } from "lucide-react";

import { withBase } from "@/lib/base-path";
import { BUILD_POLL_INTERVAL_MS, normalizeBuildId, readEmbeddedBuildId, shouldAutoReload } from "@/lib/build-policy";
import { isAppDirty } from "@/lib/dirty-state";
import { tfNow } from "@/lib/i18n/now";
import { reloadNow, reloadOnce } from "@/lib/reload-guard";

/**
 * 열려 있는 페이지의 자체 점검: 이 페이지의 프런트엔드 세대가 서버의 현재 세대와 같은가.
 *
 * 교체 배포 후 옛 탭의 chunk는 이미 없어서 사용자가 누를 때에야 실패하고, "눌러도 반응이 없음"으로 나타난다.
 * 여기서는 mount / bfcache 복원 / 포커스 재획득 / 보이는 동안 60초마다 한 번씩 비교해
 * "조용한 무효화"를 "눈에 보이고 한 번에 복구할 수 있음"으로 바꾼다.
 *
 * 서버가 실제로 올바른 세대를 내보낼 때만 동작한다. 옛 서버에는 meta도 /_artex-strike_build.txt도 없으므로
 * 이때는 전혀 건드리지 않아 오탐을 막는다.
 */
export function BuildGuard() {
  const [stale, setStale] = React.useState(false);
  const [autoReloadFailed, setAutoReloadFailed] = React.useState(false);
  const embeddedRef = React.useRef<string | null>(null);
  const mountedAtRef = React.useRef(0);
  const inFlightRef = React.useRef(false);

  const check = React.useCallback(async () => {
    const mine = embeddedRef.current;
    if (!mine || inFlightRef.current) return;
    if (typeof navigator !== "undefined" && !navigator.onLine) return;
    inFlightRef.current = true;
    try {
      const res = await fetch(withBase("/_artex-strike_build.txt"), { cache: "no-store" });
      if (!res.ok) return;
      const theirs = normalizeBuildId(await res.text());
      if (!theirs || theirs === mine) {
        setStale(false);
        return;
      }
      setStale(true);
      const shouldReload = shouldAutoReload({
        pathname: window.location.pathname,
        dirty: isAppDirty(),
        pageAgeMs: Date.now() - mountedAtRef.current,
      });
      if (shouldReload && !reloadOnce()) setAutoReloadFailed(true);
    } catch {
      // 오프라인이거나 교체 구간이라 연결되지 않음: 현 상태를 유지하고 다음 트리거 때 다시 판정한다.
    } finally {
      inFlightRef.current = false;
    }
  }, []);

  React.useEffect(() => {
    embeddedRef.current = readEmbeddedBuildId();
    mountedAtRef.current = Date.now();
    if (!embeddedRef.current) return;

    void check();

    const onFocus = () => void check();
    const onVisibility = () => {
      if (document.visibilityState === "visible") void check();
    };
    const onPageShow = (e: PageTransitionEvent) => {
      if (e.persisted) {
        // bfcache에서 복원된 페이지는 아주 오래전에 멈춘 것일 수 있다. 시간을 다시 재고 자동 복구를 한 번 허용한다.
        mountedAtRef.current = Date.now();
        void check();
      }
    };

    window.addEventListener("focus", onFocus);
    document.addEventListener("visibilitychange", onVisibility);
    window.addEventListener("pageshow", onPageShow as EventListener);

    const timer = window.setInterval(() => {
      if (document.visibilityState === "visible") void check();
    }, BUILD_POLL_INTERVAL_MS);

    return () => {
      window.removeEventListener("focus", onFocus);
      document.removeEventListener("visibilitychange", onVisibility);
      window.removeEventListener("pageshow", onPageShow as EventListener);
      window.clearInterval(timer);
    };
  }, [check]);

  if (!stale) return null;

  let notice = "";
  if (isAppDirty()) notice = tfNow("shell.i099", "저장되지 않은 변경이 감지되어 자동 새로고침을 건너뛰었습니다.");
  else if (autoReloadFailed) notice = tfNow("shell.i100", "자동 새로고침이 실행되지 않았습니다.");

  return (
    <div
      role="alert"
      aria-live="polite"
      className="fixed inset-x-4 bottom-4 z-[10000] mx-auto flex max-w-xl flex-wrap items-center gap-3 rounded-lg border bg-popover px-3.5 py-2.5 text-popover-foreground text-sm shadow-lg"
    >
      <span className="min-w-0 flex-1">{tfNow("shell.i264", "페이지가 만료되었습니다. 서버가 교체되었으며 이 탭은 여전히 ​​이전 프런트 엔드를 실행하고 있습니다.")}{notice}</span>
      <button
        type="button"
        onClick={reloadNow}
        className="inline-flex shrink-0 items-center gap-1.5 rounded-md bg-primary px-2.5 py-1.5 font-medium text-primary-foreground text-xs hover:opacity-90 focus-visible:ring-2 focus-visible:ring-ring"
      >
        <RefreshCwIcon className="size-3.5" aria-hidden="true" />
        {tfNow("shell.i265", "지금 다시 로드")}
      </button>
    </div>
  );
}
