"use client";

import { CircleDashedIcon, CircleIcon, CircleXIcon, TriangleAlertIcon } from "lucide-react";

import { cn } from "@/lib/utils";

import type { ItemState } from "@/lib/chain-model";

// 다섯 가지 상태: 적용됨은 아이콘 없음, 미적용은 빈 원, 런타임은 점선 원, 주의 필요는 삼각형, 오류는 원 안의 X.
const ICON = {
  active: null,
  inactive: CircleIcon,
  runtime: CircleDashedIcon,
  attention: TriangleAlertIcon,
  error: CircleXIcon,
} as const;

export function StatusWord({
  state,
  word,
  highlightOnHover,
  className,
}: {
  state: ItemState;
  word: string;
  /** 마우스를 올리거나 선택하면 중립적인 보조 텍스트가 주 텍스트 색으로 바뀐다. 호박색과 빨간색은 그대로 둔다. */
  highlightOnHover?: boolean;
  className?: string;
}) {
  if (!word) return null;
  const Icon = ICON[state];
  const tone =
    state === "attention"
      ? "text-amber-700 dark:text-amber-400"
      : state === "error"
        ? "text-red-700 dark:text-red-400"
        : "text-muted-foreground";
  const neutral = state !== "attention" && state !== "error";
  return (
    <span
      className={cn(
        "inline-flex items-center gap-1 whitespace-nowrap text-xs",
        tone,
        neutral && highlightOnHover && "group-hover:text-foreground group-data-[selected=true]:text-foreground",
        className,
      )}
    >
      {Icon && <Icon className="size-3.5 shrink-0" aria-hidden="true" />}
      {word}
    </span>
  );
}
