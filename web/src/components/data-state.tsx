"use client";

import type * as React from "react";

import { AlertTriangleIcon, InboxIcon, Loader2Icon, RefreshCwIcon } from "lucide-react";

import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { tfNow } from "@/lib/i18n/now";
import { cn } from "@/lib/utils";

// 여섯 상태 통합 컴포넌트: loading / empty / error / partial / stale / running.
// 목적: 각 페이지가 '빈 목록'으로 '로드 실패'를 가장하지 못하게 하고, 첫 화면에 '없음'을 먼저 보였다가 바뀌는 것도 막는다.

export function LoadingState({
  label = tfNow("common.loading", "불러오는 중…"),
  className,
}: {
  label?: string;
  className?: string;
}) {
  return (
    <div className={cn("flex items-center justify-center gap-2 py-10 text-muted-foreground text-sm", className)}>
      <Loader2Icon className="size-4 animate-spin" />
      {label}
    </div>
  );
}

export function EmptyState({
  title = tfNow("dashboard.noData", "데이터 없음"),
  description,
  action,
  className,
}: {
  title?: string;
  description?: React.ReactNode;
  action?: React.ReactNode;
  className?: string;
}) {
  return (
    <div className={cn("flex flex-col items-center justify-center gap-2 py-10 text-center", className)}>
      <InboxIcon className="size-6 text-muted-foreground/60" />
      <p className="font-medium text-sm">{title}</p>
      {description ? <p className="max-w-md text-muted-foreground text-xs leading-relaxed">{description}</p> : null}
      {action}
    </div>
  );
}

export function ErrorState({
  title = tfNow("common.loadFailed", "불러오기 실패"),
  description,
  onRetry,
  className,
}: {
  title?: string;
  description?: React.ReactNode;
  onRetry?: () => void;
  className?: string;
}) {
  return (
    <div className={cn("flex flex-col items-center justify-center gap-3 py-10 text-center", className)}>
      <AlertTriangleIcon className="size-6 text-destructive" />
      <p className="font-medium text-sm">{title}</p>
      {description ? <p className="max-w-lg break-words text-muted-foreground text-xs">{description}</p> : null}
      {onRetry ? (
        <Button size="sm" variant="outline" onClick={onRetry}>
          <RefreshCwIcon /> {tfNow("common.retry", "재시도")}
        </Button>
      ) : null}
    </div>
  );
}

export function PartialState({ message, className }: { message: React.ReactNode; className?: string }) {
  return (
    <Alert variant="destructive" className={className}>
      <AlertTitle>{tfNow("dashboard.partialErrorTitle", "일부 데이터 로드 실패")}</AlertTitle>
      <AlertDescription>{message}</AlertDescription>
    </Alert>
  );
}

export function StaleBadge({ label = tfNow("shell.i070", "데이터가 오래되었을 수 있습니다") }: { label?: string }) {
  return (
    <span className="inline-flex items-center rounded border border-warning/30 bg-warning/10 px-1.5 py-0.5 text-[10px] text-warning">
      {label}
    </span>
  );
}

export function RunningDot({ label = tfNow("tasks.running", "실행 중") }: { label?: string }) {
  return (
    <span className="inline-flex items-center gap-1.5 text-[11px] text-info">
      <span className="relative flex size-2">
        <span className="absolute inline-flex size-full animate-ping rounded-full bg-info opacity-60" />
        <span className="relative inline-flex size-2 rounded-full bg-info" />
      </span>
      {label}
    </span>
  );
}

// DataState는 '데이터가 있으면 렌더링, 없으면 상태별 폴백'을 하는 얇은 래퍼로, 페이지마다 같은 코드를 세 번 쓰지 않게 한다.
export function DataState({
  loading,
  error,
  empty,
  emptyTitle,
  emptyDescription,
  onRetry,
  children,
  className,
}: {
  loading?: boolean;
  error?: string | null;
  empty?: boolean;
  emptyTitle?: string;
  emptyDescription?: React.ReactNode;
  onRetry?: () => void;
  children: React.ReactNode;
  className?: string;
}) {
  if (loading) return <LoadingState className={className} />;
  if (error) return <ErrorState description={error} onRetry={onRetry} className={className} />;
  if (empty) return <EmptyState title={emptyTitle} description={emptyDescription} className={className} />;
  return <>{children}</>;
}
