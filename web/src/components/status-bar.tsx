"use client";

// 상단 상태 표시줄(v0.12.14): CPU / 메모리 / 디스크 / 실행 시간. 순수 텍스트이며 항상 표시된다.
//
// 왜 항상 표시하는가: 여러 대에 배포했을 때 작업 상세 같은 전체 화면 페이지에서 가장 알아야 할 것은 「이 머신이 버틸 수 있는지」인데,
// 그런 페이지에서는 전역 머리글을 일부러 숨긴다(main-content.tsx의 isFullBleed 참고).
// 그래서 상태 표시줄은 MainContent와 독립적으로 (main)/layout.tsx의 SidebarInset 상단에 직접 두고
// sticky로 뷰포트 맨 위에 고정한다. 페이지별 sticky 머리글은 모두 상태 표시줄 높이만큼 내려간다.
//
// 10s마다 폴링하고 페이지가 숨겨지면 멈춘다. 표시등일 뿐이라 백그라운드에서 계속 인터페이스를 호출할 가치가 없다.

import * as React from "react";

import { api } from "@/lib/api";
import type { StatusBar as StatusBarData } from "@/lib/types";
import { useT } from "@/lib/i18n/i18n-provider";
import { cn } from "@/lib/utils";

function fmtBytesGB(n: number): string {
  const gb = n / 1024 / 1024 / 1024;
  // 정수 용량은 「8.0G」가 아니라 「8G」로 표시한다. 실제로 소수가 있을 때만(예: 1.5G) 한 자리를 남긴다.
  const rounded = Math.round(gb);
  if (Math.abs(gb - rounded) < 0.05 || gb >= 10) return `${rounded}G`;
  return `${gb.toFixed(1)}G`;
}

function fmtUptime(sec: number): string {
  if (!Number.isFinite(sec) || sec <= 0) return "—";
  const d = Math.floor(sec / 86400);
  const h = Math.floor((sec % 86400) / 3600);
  const m = Math.floor((sec % 3600) / 60);
  if (d > 0) return `${d}d ${h}h`;
  if (h > 0) return `${h}h${String(m).padStart(2, "0")}m`;
  return `${m}m`;
}

function pct(v: number): string {
  if (!Number.isFinite(v) || v < 0) return "—";
  return `${Math.round(v)}%`;
}

export function StatusBar() {
  const { t } = useT();
  const [data, setData] = React.useState<StatusBarData | null>(null);

  React.useEffect(() => {
    let alive = true;
    let timer: ReturnType<typeof setInterval> | null = null;

    const load = () => {
      api
        .statusBar()
        .then((d) => {
          if (alive) setData(d);
        })
        .catch(() => {
          // 상태 표시줄은 장식이다. 인터페이스가 실패하면 마지막 값을 유지하고, 오류를 띄우거나 페이지를 방해하지 않는다.
        });
    };
    const start = () => {
      if (timer) return;
      load();
      timer = setInterval(load, 10_000);
    };
    const stop = () => {
      if (timer) {
        clearInterval(timer);
        timer = null;
      }
    };
    const onVisibility = () => (document.hidden ? stop() : start());

    start();
    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      alive = false;
      stop();
      document.removeEventListener("visibilitychange", onVisibility);
    };
  }, []);

  const available = data?.available === true;
  const cpu = available ? (data?.cpu_percent ?? NaN) : NaN;
  const memPct =
    available && data && data.mem_total > 0 ? (data.mem_used / data.mem_total) * 100 : NaN;
  const disk = available ? (data?.disk_used_percent ?? NaN) : NaN;
  const uptime = available ? (data?.uptime_seconds ?? 0) : 0;

  const hot = (v: number) => Number.isFinite(v) && v >= 85;

  return (
    <div
      className={cn(
        "sticky top-0 z-30 flex h-(--statusbar-h) shrink-0 items-center gap-2 overflow-hidden whitespace-nowrap border-b bg-card/70 px-4 font-mono text-[10px] text-muted-foreground tracking-wide backdrop-blur sm:gap-3",
        "lg:px-5",
      )}
      role="status"
      aria-live="off"
    >
      <span className={cn("tabular-nums", hot(cpu) && "font-medium text-destructive")}>
        {t("shell.status.cpu")} {pct(cpu)}
      </span>
      <span aria-hidden className="h-3 w-px shrink-0 bg-border" />
      <span className="tabular-nums">
        {t("shell.status.mem")} {pct(memPct)}
        {available && data && data.mem_total > 0 && (
          <span className="hidden text-muted-foreground/70 sm:inline"> / {fmtBytesGB(data.mem_total)}</span>
        )}
      </span>
      <span aria-hidden className="h-3 w-px shrink-0 bg-border" />
      <span className={cn("tabular-nums", hot(disk) && "font-medium text-destructive")}>
        {t("shell.status.disk")} {pct(disk)}
      </span>
      <span aria-hidden className="h-3 w-px shrink-0 bg-border" />
      <span className="tabular-nums">
        <span className="hidden sm:inline">{t("shell.status.uptime")} </span>
        {available ? fmtUptime(uptime) : "—"}
      </span>
    </div>
  );
}
