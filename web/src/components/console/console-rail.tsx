"use client";

import * as React from "react";

import Link from "next/link";
import { usePathname } from "next/navigation";

import logo from "@/assets/logo.png";
import { api } from "@/lib/api";
import { withBase } from "@/lib/base-path";
import { useT } from "@/lib/i18n/i18n-provider";

import { CONSOLE_DOMAINS, domainForPath } from "./console-nav";
import { useNavLabels } from "./use-nav-labels";

export function ConsoleRail() {
  const pathname = usePathname();
  const { domainLabel } = useNavLabels();
  const { tf } = useT();
  const activeId = domainForPath(pathname).domain.id;
  const [workers, setWorkers] = React.useState<number | null>(null);

  React.useEffect(() => {
    let alive = true;
    const tick = () => {
      void api
        .sidebarStatus()
        .then((r) => {
          if (alive) setWorkers(r.tasks_running);
        })
        .catch(() => undefined);
    };
    tick();
    const timer = window.setInterval(tick, 15000);
    return () => {
      alive = false;
      window.clearInterval(timer);
    };
  }, []);

  return (
    <aside className="c-rail" aria-label={tf("shell.railDomain", "도메인")}>
      <Link prefetch={false} href="/dashboard" className="c-brand" aria-label="Artex Strike">
        {/* 기존 브랜드 마크(별 가르기)를 그대로 쓰고 새 기호를 만들지 않는다 */}
        {/* eslint-disable-next-line @next/next/no-img-element */}
        {/* 브랜드 이미지는 모듈로 import한다(public/에 두지 않아 인증 없이 열거할 수 있는 고정 URL을 피함) */}
        <img src={logo.src} alt="" aria-hidden width={34} height={34} className="shrink-0 rounded-lg" />
      </Link>

      <nav className="c-nav">
        {CONSOLE_DOMAINS.map((domain) => {
          const Icon = domain.icon;
          const label = domainLabel(domain);
          return (
            <Link
              prefetch={false}
              key={domain.id}
              href={domain.home}
              className="c-nav-item"
              data-active={domain.id === activeId}
              title={label}
            >
              <Icon aria-hidden />
              <span>{label}</span>
            </Link>
          );
        })}
      </nav>

      <div className="c-rail-foot" title={tf("shell.runningWorkers", "실행 중 워커")}>
        <b className="tabular-nums">{workers ?? "—"}</b>
        <span>WORKERS</span>
      </div>
    </aside>
  );
}
