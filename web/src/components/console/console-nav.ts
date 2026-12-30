import { tfNow } from "@/lib/i18n/now";
import type { NavGroup, NavMainItem } from "@/navigation/sidebar/sidebar-items";
import { sidebarItems } from "@/navigation/sidebar/sidebar-items";

export interface ConsoleEntry {
  id: string;
  title: string;
  url: string;
  icon?: NavMainItem["icon"];
  disabled?: boolean;
  newTab?: boolean;
}

export interface ConsoleDomain {
  id: string;
  label: string;
  icon: NonNullable<NavGroup["icon"]>;
  items: ConsoleEntry[];
  /** 영역을 누르면 들어가는 기본 페이지(영역 내 첫 항목). */
  home: string;
}

function flatten(group: NavGroup): ConsoleEntry[] {
  return group.items.flatMap((item) => {
    if ("subItems" in item && item.subItems?.length) {
      return item.subItems.map((sub) => ({
        id: sub.id,
        title: sub.title,
        url: sub.url,
        icon: item.icon,
        disabled: sub.disabled,
        newTab: sub.newTab,
      }));
    }
    if (!("url" in item)) return [];
    return [
      {
        id: item.id,
        title: item.title,
        url: item.url,
        icon: item.icon,
        disabled: item.disabled,
        newTab: item.newTab,
      },
    ];
  });
}

export const CONSOLE_DOMAINS: ConsoleDomain[] = sidebarItems
  .filter((group): group is NavGroup & { icon: NonNullable<NavGroup["icon"]> } => Boolean(group.icon))
  .map((group) => {
    const items = flatten(group);
    return {
      id: String(group.id),
      label: group.label ?? tfNow("shell.i067", "콘솔"),
      icon: group.icon,
      items,
      home: items[0]?.url ?? "/dashboard",
    };
  });

export function decodePath(pathname: string): string {
  try {
    return decodeURIComponent(pathname);
  } catch {
    return pathname;
  }
}

function normalize(pathname: string): string {
  const p = decodePath(pathname).replace(/\/+$/, "");
  return p || "/";
}

/** 최장 접두사 일치: /function/tasks/detail은 여전히 '작업'에 속하고, /system/proxypool/singbox는 Clash가 우선 일치한다. */
export function domainForPath(pathname: string): { domain: ConsoleDomain; item?: ConsoleEntry } {
  const path = normalize(pathname);
  let bestDomain: ConsoleDomain = CONSOLE_DOMAINS[0];
  let bestItem: ConsoleEntry | undefined;
  let bestLength = -1;

  for (const domain of CONSOLE_DOMAINS) {
    for (const item of domain.items) {
      const url = item.url.replace(/\/+$/, "");
      const hit = path === url || path.startsWith(`${url}/`);
      if (hit && url.length > bestLength) {
        bestDomain = domain;
        bestItem = item;
        bestLength = url.length;
      }
    }
  }

  return { domain: bestDomain, item: bestItem };
}
