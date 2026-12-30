"use client";

import type * as React from "react";

import { cn } from "@/lib/utils";

/** 통계 블록 하나: 라벨 + 수치 + 아이콘. */
export interface StatHeroStat {
  label: string;
  value: React.ReactNode;
  icon?: React.ReactNode;
  hint?: string;
}

interface StatHeroProps {
  /** 자간을 넓힌 대문자 눈썹 표제. 예: "TASK OPS". */
  eyebrow: string;
  title: string;
  description?: React.ReactNode;
  /** 주/보조 동작. 제목 아래에 둔다(좁은 화면에서는 줄바꿈). */
  actions?: React.ReactNode;
  stats?: StatHeroStat[];
  className?: string;
}

/**
 * 페이지 수준 Hero(v0.13 · 상황 지휘대): 평평한 패널 + 눈썹 표제/제목/설명 + 오른쪽 지표 바.
 * 더는 그라데이션 광원 카드가 아니다. 작업 콘솔에 필요한 것은 안정된 계층과 훑어볼 수 있는 숫자다.
 */
export function StatHero({ eyebrow, title, description, actions, stats, className }: StatHeroProps) {
  return (
    <section className={cn("overflow-hidden rounded-lg border bg-card", className)}>
      <div className="flex flex-col gap-4 p-4 md:p-5 lg:flex-row lg:items-center lg:justify-between lg:gap-8">
        <div className="min-w-0 max-w-3xl">
          <div className="flex items-center gap-2 font-mono text-[10px] text-muted-foreground uppercase tracking-[0.14em]">
            <span className="size-1.5 rounded-full bg-primary" />
            {eyebrow}
          </div>
          <h1 className="mt-1.5 font-semibold text-xl tracking-tight md:text-[22px]">{title}</h1>
          {description ? (
            <p className="mt-1.5 max-w-3xl text-muted-foreground text-xs leading-6">{description}</p>
          ) : null}
          {actions ? <div className="mt-3 flex flex-wrap gap-2">{actions}</div> : null}
        </div>
        {stats && stats.length > 0 ? (
          <div
            className={cn(
              "grid shrink-0 gap-px overflow-hidden rounded-md border bg-border",
              stats.length >= 4 ? "grid-cols-2 sm:grid-cols-4" : "grid-cols-3",
            )}
          >
            {stats.map((s) => (
              <StatTile key={s.label} label={s.label} value={s.value} icon={s.icon} hint={s.hint} />
            ))}
          </div>
        ) : null}
      </div>
    </section>
  );
}

/** 지표 바 단위: hero와 같은 색의 평평한 블록. 1px 구분선으로 묶는다. */
export function StatTile({
  label,
  value,
  icon,
  hint,
}: {
  label: string;
  value: React.ReactNode;
  icon?: React.ReactNode;
  hint?: string;
}) {
  return (
    <div className="min-w-[96px] bg-card px-4 py-2.5" title={hint}>
      <div className="flex items-center gap-1 text-[10px] text-muted-foreground tracking-wide">
        {icon}
        {label}
      </div>
      <div className="mt-1 font-mono font-semibold text-[22px] tabular-nums leading-none">{value}</div>
    </div>
  );
}
