"use client";

import * as React from "react";

import Link from "next/link";
import { usePathname } from "next/navigation";

import { Bell, ChevronDown, ChevronRight, Ellipsis } from "lucide-react";

import { SearchDialog } from "@/app/(main)/_components/sidebar/search-dialog";
import { ThemeSwitcher } from "@/app/(main)/_components/sidebar/theme-switcher";
import { UpdateBadge } from "@/app/(main)/_components/update-badge";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { api } from "@/lib/api";
import { withBase } from "@/lib/base-path";
import { normalizeBuildId, readEmbeddedBuildId } from "@/lib/build-policy";
import { useT } from "@/lib/i18n/i18n-provider";
import { tfNow } from "@/lib/i18n/now";
import { cn } from "@/lib/utils";

import { domainForPath } from "./console-nav";
import { ConsoleUserMenu } from "./console-user-menu";
import { LanguageSwitcher } from "./language-switcher";
import { useNavLabels } from "./use-nav-labels";

// 버전/세대 소형 배지(공개판 v0.4.136은 옛 전역 헤더의 정보량을 유지): 서버 버전 +
// '이 페이지의 프런트엔드 세대가 서버보다 뒤처짐'을 알리는 호박색 안내. 빌드 가드(build-guard)가 이미 전역
// 배너를 띄우며 여기는 상시 정적 표시다.
function VersionChip() {
  const { t, tf } = useT();
  const [version, setVersion] = React.useState("");
  const [stale, setStale] = React.useState(false);

  React.useEffect(() => {
    fetch(withBase("/api/version"), { cache: "no-store" })
      .then((r) => (r.ok ? r.json() : Promise.reject(new Error(String(r.status)))))
      .then((v: { version?: string; web_build?: string }) => {
        setVersion((v.version ?? "").replace(/^v(?=\d)/, ""));
        const server = normalizeBuildId(v.web_build) ?? "";
        const shell = readEmbeddedBuildId() ?? "";
        setStale(server !== "" && shell !== "" && server !== shell);
      })
      .catch(() => undefined);
  }, []);

  if (!version) return null;
  return (
    <span
      className={cn(
        "hidden font-medium text-[10px] tracking-wide tabular-nums sm:inline",
        stale ? "text-amber-600 dark:text-amber-400" : "text-muted-foreground",
      )}
      title={
        stale
          ? tf("shell.versionStaleTip", "이 페이지 빌드가 서버보다 오래되었습니다. 새로고침하세요(/api/version)")
          : tf("shell.versionTip", "서버 버전(/api/version)")
      }
    >
      {stale ? t("shell.chipStale") : t("shell.chipVersion")}
      {version}
    </span>
  );
}

export function ConsoleTopbar() {
  const pathname = usePathname();
  const { domain, item } = domainForPath(pathname);
  const { domainLabel, entryTitle } = useNavLabels();
  const { tf } = useT();
  const [workers, setWorkers] = React.useState<number | null>(null);
  const activeRef = React.useRef<HTMLAnchorElement | null>(null);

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

  // 1024에서는 하위 내비게이션이 가로로 넘친다. 오른쪽에 더 있는지 사용자가 추측하게 하지 않고 현재 항목을 보이는 영역으로 스크롤한다.
  const navRef = React.useRef<HTMLElement | null>(null);
  const [navOverflow, setNavOverflow] = React.useState(false);
  React.useEffect(() => {
    activeRef.current?.scrollIntoView({ block: "nearest", inline: "center" });
  }, [pathname]);

  // 실제로 넘칠 때만 양끝을 흐리게 하고 세로 휠을 넘겨받는다. 아니면 마지막 페이지가 쓸데없이 잘린다.
  React.useEffect(() => {
    const el = navRef.current;
    if (!el) return;
    const update = () => setNavOverflow(el.scrollWidth > el.clientWidth + 1);
    const onWheel = (ev: WheelEvent) => {
      if (el.scrollWidth <= el.clientWidth + 1) return;
      if (Math.abs(ev.deltaY) <= Math.abs(ev.deltaX)) return;
      el.scrollLeft += ev.deltaY;
      ev.preventDefault();
    };
    update();
    const ro = new ResizeObserver(update);
    ro.observe(el);
    window.addEventListener("resize", update);
    el.addEventListener("wheel", onWheel, { passive: false });
    return () => {
      ro.disconnect();
      window.removeEventListener("resize", update);
      el.removeEventListener("wheel", onWheel);
    };
  }, [domain.id, pathname]);

  const dLabel = domainLabel(domain);
  return (
    <header className="c-topbar">
      <div className="c-crumbs">
        <span className="c-crumb-app">
          ARTEX STRIKE
          <ChevronRight className="c-sep size-3" aria-hidden />
        </span>
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <button
              type="button"
              className="c-crumb-trigger"
              aria-label={tf("shell.switchDomainPages", "도메인 내 페이지 전환")}
            >
              <span>{dLabel}</span>
              <ChevronRight className="c-sep c-crumb-current size-3" aria-hidden />
              {item ? <b className="c-crumb-current">{entryTitle(item)}</b> : null}
              <ChevronDown className="c-sep hidden size-3 max-[900px]:inline" aria-hidden />
            </button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="start" sideOffset={6} className="max-h-80 w-60 overflow-y-auto">
            <DropdownMenuLabel>{dLabel}</DropdownMenuLabel>
            {domain.items.map((entry) => (
              <DropdownMenuItem key={entry.id} asChild>
                <Link
                  prefetch={false}
                  href={entry.url}
                  data-active={entry.id === item?.id}
                  className="flex items-center justify-between gap-2"
                >
                  <span>{entryTitle(entry)}</span>
                  {entry.id === item?.id ? <span className="text-primary">●</span> : null}
                </Link>
              </DropdownMenuItem>
            ))}
          </DropdownMenuContent>
        </DropdownMenu>
      </div>

      <nav
        className="c-subnav"
        aria-label={tfNow("shell.i068", "{dlabel} {subnavfeatures}", {
          dlabel: dLabel,
          subnavfeatures: tf("shell.subnavFeatures", "페이지"),
        })}
        ref={navRef}
        data-overflow={navOverflow ? "true" : "false"}
      >
        {domain.items.map((entry) => (
          <Link
            prefetch={false}
            key={entry.id}
            href={entry.url}
            ref={entry.id === item?.id ? activeRef : undefined}
            data-active={entry.id === item?.id}
            target={entry.newTab ? "_blank" : undefined}
            rel={entry.newTab ? "noreferrer" : undefined}
          >
            {entryTitle(entry)}
          </Link>
        ))}
      </nav>

      {navOverflow ? (
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <button type="button" className="c-iconbtn" aria-label={tf("shell.expandPages", "모든 페이지 보기")}>
              <Ellipsis className="size-4" />
            </button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" sideOffset={6} className="max-h-80 w-60 overflow-y-auto">
            <DropdownMenuLabel>{dLabel}</DropdownMenuLabel>
            {domain.items.map((entry) => (
              <DropdownMenuItem key={entry.id} asChild>
                <Link
                  prefetch={false}
                  href={entry.url}
                  data-active={entry.id === item?.id}
                  className="flex items-center justify-between gap-2"
                >
                  <span>{entryTitle(entry)}</span>
                  {entry.id === item?.id ? <span className="text-primary">●</span> : null}
                </Link>
              </DropdownMenuItem>
            ))}
          </DropdownMenuContent>
        </DropdownMenu>
      ) : null}

      <span className="c-spacer" />

      <VersionChip />
      <span className="c-live" title={tf("shell.runningWorkers", "실행 중 워커")}>
        <i />
        {workers ?? "—"} WORKERS · LIVE
      </span>
      <SearchDialog />
      <LanguageSwitcher />
      <Link prefetch={false} href="/system/notify" className="c-iconbtn" aria-label={tf("nav.notify", "알림")}>
        <Bell className="size-4" />
      </Link>
      <ThemeSwitcher />
      <UpdateBadge />
      <ConsoleUserMenu />
    </header>
  );
}
