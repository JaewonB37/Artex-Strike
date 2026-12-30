"use client";

import { useT } from "@/lib/i18n/i18n-provider";
import { cn } from "@/lib/utils";
import {
  statusMeta,
  toneClasses,
  toneDot,
  type StatusDomain,
  type Tone,
} from "@/lib/status";

export function StatusBadge({
  domain,
  value,
  dot = false,
  className,
  title,
}: {
  domain: StatusDomain;
  value: string;
  dot?: boolean;
  className?: string;
  /** 마우스를 올렸을 때의 안내. 「왜 이 상태인지」를 상태 배지에 보여 주는 데 쓴다(예: 인텐트의 중단 이유). */
  title?: string;
}) {
  const { tf } = useT();
  const meta = statusMeta(domain, value);
  // 라벨은 status.<domain>.<key> 사전을 거친다. 키가 없으면 원래 라벨로 폴백한다(tf는 키 이름을 그대로 드러내지 않음).
  const label = tf(`status.${domain}.${value}`, meta.label);
  return (
    <span
      title={title}
      className={cn(
        "inline-flex items-center gap-1.5 whitespace-nowrap rounded-md border px-2 py-0.5 font-medium text-xs",
        toneClasses[meta.tone],
        className,
      )}
    >
      {dot && (
        <span className={cn("size-1.5 rounded-full", toneDot[meta.tone])} />
      )}
      {label}
    </span>
  );
}

export function ToneDot({ tone }: { tone: Tone }) {
  return <span className={cn("size-2 rounded-full", toneDot[tone])} />;
}
