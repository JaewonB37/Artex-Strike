"use client";

import type * as React from "react";

import { cn } from "@/lib/utils";

interface PageHeaderProps {
  /** 자간을 넓힌 소문자 눈썹 표제(영역 / 페이지 유형). 디자인 규격 A안에서 왔다. */
  eyebrow?: string;
  title: string;
  description?: React.ReactNode;
  /** 페이지 수준 주 동작/보조 동작. 오른쪽 정렬이며 좁은 화면에서는 자동 줄바꿈한다. */
  actions?: React.ReactNode;
  /** 제목 아래의 보기 전환(Tabs 등). */
  tabs?: React.ReactNode;
  className?: string;
}

/**
 * 통합 페이지 헤더: 눈썹 표제 + 제목/설명은 왼쪽, 주 동작은 오른쪽, Tabs는 다음 줄 전체를 쓴다.
 * 자주 쓰는 페이지부터 적용한다. 새 페이지는 반드시 써서 페이지마다 제목 계층과 동작 위치가 어긋나지 않게 한다.
 */
export function PageHeader({ eyebrow, title, description, actions, tabs, className }: PageHeaderProps) {
  return (
    <div className={cn("shrink-0 space-y-3 rounded-xl bg-card px-5 py-4 ring-1 ring-foreground/10 shadow-xs", className)}>
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          {eyebrow ? (
            <div className="mb-1 font-mono text-[10px] text-muted-foreground uppercase tracking-[0.14em]">
              {eyebrow}
            </div>
          ) : null}
          <h1 className="font-semibold text-[20px] tracking-tight">{title}</h1>
          {description ? <p className="mt-1 max-w-3xl text-muted-foreground text-xs leading-6">{description}</p> : null}
        </div>
        {actions ? <div className="flex shrink-0 flex-wrap items-center gap-2">{actions}</div> : null}
      </div>
      {tabs ? <div className="min-w-0">{tabs}</div> : null}
    </div>
  );
}

interface FilterBarProps {
  /** 첫째 줄: 필터 조건. */
  children: React.ReactNode;
  /** 둘째 줄: 정렬/내보내기/일괄 동작. 비어 있으면 둘째 줄을 렌더링하지 않는다. */
  actions?: React.ReactNode;
  className?: string;
}

/**
 * 통합 필터 영역: 조건 줄과 동작 줄을 나눠, 필터 컨트롤이 정렬/내보내기를 외딴 줄로 밀어내지 않게 한다.
 * 컨테이너는 레이아웃만 맡고 필터 상태는 관리하지 않는다.
 */
export function FilterBar({ children, actions, className }: FilterBarProps) {
  return (
    <div className={cn("flex flex-col gap-2", className)}>
      <div className="flex flex-wrap items-center gap-2">{children}</div>
      {actions ? <div className="flex flex-wrap items-center justify-between gap-2">{actions}</div> : null}
    </div>
  );
}
