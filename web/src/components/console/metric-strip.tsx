"use client";

import type * as React from "react";

import { cn } from "@/lib/utils";

export type StripTone = "neutral" | "ok" | "warn" | "danger" | "info" | "agent";

export interface StripMetric {
  label: string;
  value: React.ReactNode;
  icon?: React.ReactNode;
  tone?: StripTone;
}

const TONE_TEXT: Record<StripTone, string> = {
  neutral: "text-foreground",
  ok: "text-success",
  warn: "text-warning",
  danger: "text-destructive",
  info: "text-info",
  agent: "text-primary",
};

/**
 * 지표 줄: 1px 간격으로 나뉜 평면 블록이며, StatHero 오른쪽 지표와 같은 재질이다.
 * 통계 값 5–6개에 쓴다(페이지 머리글에 다 들어가지 않을 때의 독립된 한 줄).
 */
export function MetricStrip({ metrics, className }: { metrics: StripMetric[]; className?: string }) {
  const cols =
    metrics.length >= 5 ? "grid-cols-2 sm:grid-cols-3 lg:grid-cols-6" : "grid-cols-2 sm:grid-cols-4";

  return (
    <div className={cn("grid gap-px overflow-hidden rounded-lg border bg-border", cols, className)}>
      {metrics.map((metric) => (
        <div key={metric.label} className="min-w-0 bg-card px-4 py-2.5">
          <div className="flex items-center gap-1 text-[10px] text-muted-foreground tracking-wide">
            {metric.icon}
            <span className="truncate">{metric.label}</span>
          </div>
          <div
            className={cn(
              "mt-1 font-mono font-semibold text-[22px] leading-none tabular-nums",
              TONE_TEXT[metric.tone ?? "neutral"],
            )}
          >
            {metric.value}
          </div>
        </div>
      ))}
    </div>
  );
}
