"use client";

import * as React from "react";

import Link from "next/link";

import { ShieldAlertIcon, ShieldXIcon } from "lucide-react";

import { api } from "@/lib/api";
import type { EgressStatus } from "@/lib/types";
import { useT } from "@/lib/i18n/i18n-provider";

const POLL_MS = 15_000;

/**
 * 상시 출구 배너: 「엄격한 출구에 의해 차단됨(빨간색)」 또는 「직접 연결로 유출될 상황(호박색)」일 때만 나타난다.
 * 15s마다 읽기 전용 상태 엔드포인트를 폴링한다(Peek, 순환을 진행시키지 않고 임대도 차지하지 않음). 닫기 버튼은 두지 않는다.
 * 출구 이상은 보안 상태이므로 수동으로 숨기는 것을 허용하지 않는다.
 */
export function EgressBanner() {
  const { t } = useT();
  const [status, setStatus] = React.useState<EgressStatus | null>(null);
  const [failed, setFailed] = React.useState(false);

  React.useEffect(() => {
    let alive = true;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const tick = () => {
      api
        .egressStatus()
        .then((s) => {
          if (!alive) return;
          setStatus(s);
          setFailed(false);
        })
        .catch(() => {
          if (!alive) return;
          setFailed(true);
        })
        .finally(() => {
          if (alive) timer = setTimeout(tick, POLL_MS);
        });
    };
    tick();
    return () => {
      alive = false;
      if (timer) clearTimeout(timer);
    };
  }, []);

  if (!status || failed) return null;
  const blocked = status.blocked;
  const leaking = !blocked && !!status.leaking;
  if (!blocked && !leaking) return null;

  const sourceLabel = t(`shell.egress.source.${status.source}`);
  return (
    <div
      role="alert"
      className={
        blocked
          ? "flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-destructive/30 bg-destructive/10 px-4 py-2 text-destructive text-xs lg:px-6"
          : "flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-warning/30 bg-warning/10 px-4 py-2 text-warning text-xs lg:px-6"
      }
    >
      {blocked ? <ShieldXIcon className="size-4 shrink-0" /> : <ShieldAlertIcon className="size-4 shrink-0" />}
      <span className="font-medium">{blocked ? t("shell.egress.blockedTitle") : t("shell.egress.leakingTitle")}</span>
      <span className="min-w-0 break-words">
        {status.reason ||
          (blocked
            ? t("shell.egress.noProxy")
            : `${t("shell.egress.directResolved")}（${t("shell.egress.sourcePrefix")}：${sourceLabel}）`)}
      </span>
      <span className="ml-auto flex shrink-0 items-center gap-3">
        <Link className="underline underline-offset-2 hover:no-underline" href="/system/proxypool">
          {t("shell.egress.pool")}
        </Link>
        <Link className="underline underline-offset-2 hover:no-underline" href="/system/settings">
          {t("shell.egress.settings")}
        </Link>
      </span>
    </div>
  );
}
