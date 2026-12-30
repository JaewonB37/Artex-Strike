"use client";

import type * as React from "react";

import { tfNow } from "@/lib/i18n/now";
import { cn } from "@/lib/utils";

/** 잔여량 구간: >30% 정상, 10–30% 빠듯함, <10% 위험. */
export function quotaTone(remaining: number): "ok" | "warn" | "danger" {
  if (remaining < 10) return "danger";
  if (remaining < 30) return "warn";
  return "ok";
}

const TONE_BAR: Record<"ok" | "warn" | "danger", string> = {
  ok: "bg-emerald-500",
  warn: "bg-amber-500",
  danger: "bg-rose-500",
};

const TONE_TEXT: Record<"ok" | "warn" | "danger", string> = {
  ok: "text-foreground",
  warn: "text-amber-600 dark:text-amber-400",
  danger: "text-rose-600 dark:text-rose-400",
};

export interface QuotaMeterProps {
  /** 창 이름: 5시간 / 이번 주 / 이번 달. */
  label: string;
  /** 남은 비율 0–100. */
  remaining: number;
  /** 진행률 바 아래 설명: 재설정 카운트다운, 할당량 기준 등. */
  detail?: React.ReactNode;
  /** 오른쪽 주 수치 옆의 보조 텍스트(예: '소진됨'). */
  suffix?: React.ReactNode;
  /** 압축 모드: 카드 안에 여러 창을 나란히 둘 때 쓰며 백분율의 소수 설명을 숨긴다. */
  compact?: boolean;
  className?: string;
}

/**
 * 할당량 진행률 바: 백분율 하나만 읽는 대신 '얼마나 남았는지'를 한눈에 보게 한다.
 *
 * 구조는 라벨 + 수치 + 가는 진행률 바 + 설명으로 고정하고 폭은 컨테이너를 채운다. 진행률 바는 잔여량에 따라 색을 입히고
 * 잔여량이 낮으면 수치도 굵게 해, 색 외에 글자 굵기로도 알린다(색만으로 상태를 전달하지 않음).
 */
export function QuotaMeter({ label, remaining, detail, suffix, compact, className }: QuotaMeterProps) {
  const pct = Math.max(0, Math.min(100, Math.round(remaining)));
  const tone = quotaTone(pct);
  return (
    <div className={cn("grid min-w-0 gap-1.5", className)}>
      <div className="flex items-baseline justify-between gap-2">
        <span className="truncate text-muted-foreground text-xs">{label}</span>
        <span className={cn("shrink-0 font-semibold text-sm tabular-nums", TONE_TEXT[tone])}>
          {pct}%{suffix ? <span className="ml-1 font-normal text-muted-foreground text-xs">{suffix}</span> : null}
        </span>
      </div>
      <div
        role="progressbar"
        aria-label={tfNow("shell.i096", "{label} 남음", { label: label })}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={pct}
        className={cn("relative h-1.5 w-full overflow-hidden rounded-full bg-muted", compact ? "h-1" : "h-1.5")}
      >
        <div
          className={cn("h-full rounded-full transition-[width] duration-500", TONE_BAR[tone])}
          style={{ width: `${pct}%` }}
        />
      </div>
      {detail ? <div className="min-w-0 truncate text-[11px] text-muted-foreground">{detail}</div> : null}
    </div>
  );
}

/**
 * 잔액 바: 계정 잔액형 템플릿에는 '창 백분율'이 없으므로 잔액/상한으로 같은 모양의 진행률 바를 그린다.
 * 상한이 없으면(잔액만 앎) 금액만 표시하고 비율을 억지로 만들지 않는다.
 */
export function BalanceMeter({
  label,
  remaining,
  total,
  formatted,
  detail,
  className,
}: {
  label: string;
  remaining: number;
  total?: number;
  formatted: string;
  detail?: React.ReactNode;
  className?: string;
}) {
  const hasTotal = typeof total === "number" && total > 0;
  const pct = hasTotal ? Math.max(0, Math.min(100, Math.round((remaining / total) * 100))) : null;
  const tone = pct === null ? "ok" : quotaTone(pct);
  return (
    <div className={cn("grid min-w-0 gap-1.5", className)}>
      <div className="flex items-baseline justify-between gap-2">
        <span className="truncate text-muted-foreground text-xs">{label}</span>
        <span className="shrink-0 font-semibold text-sm tabular-nums">{formatted}</span>
      </div>
      {pct !== null ? (
        <div
          role="progressbar"
          aria-label={tfNow("shell.i097", "{label} 잔액", { label: label })}
          aria-valuemin={0}
          aria-valuemax={100}
          aria-valuenow={pct}
          className="relative h-1.5 w-full overflow-hidden rounded-full bg-muted"
        >
          <div className={cn("h-full rounded-full", TONE_BAR[tone])} style={{ width: `${pct}%` }} />
        </div>
      ) : null}
      {detail ? <div className="min-w-0 truncate text-[11px] text-muted-foreground">{detail}</div> : null}
    </div>
  );
}
