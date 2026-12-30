"use client";

import * as React from "react";
import Link from "next/link";

import { useShallow } from "zustand/react/shallow";

import logo from "@/assets/logo.png";
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarHeader,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
} from "@/components/ui/sidebar";
import { APP_CONFIG } from "@/config/app-config";
import { useCurrentUser } from "@/hooks/use-current-user";
import { sidebarItems } from "@/navigation/sidebar/sidebar-items";
import { api } from "@/lib/api";
import { withBase } from "@/lib/base-path";
import { usePreferencesStore } from "@/stores/preferences/preferences-provider";

import { NavMain } from "./nav-main";
import { NavUser } from "./nav-user";


export function AppSidebar({ ...props }: React.ComponentProps<typeof Sidebar>) {
  // 사이드바 실시간 현황(S2): 실행 중인 작업 수와 사용 가능한 출구 수를 15s마다 폴링해 내비게이션 id별로 카운트를 주입한다.
  // 실패해도 조용히 넘어간다. 현황 카운트가 없어도 표시에만 영향을 줄 뿐 내비게이션을 막지 않는다.
  const [counts, setCounts] = React.useState<Record<string, number> | undefined>(undefined);
  React.useEffect(() => {
    let alive = true;
    const tick = () => {
      void api
        .sidebarStatus()
        .then((r) => {
          if (!alive) return;
          setCounts({ tasks: r.tasks_running, c2: r.c2_online, proxypool: r.proxy_usable });
        })
        .catch(() => undefined);
    };
    tick();
    const t = window.setInterval(tick, 15000);
    return () => {
      alive = false;
      window.clearInterval(t);
    };
  }, []);
  const currentUser = useCurrentUser();
  const { sidebarVariant, sidebarCollapsible, isSynced } = usePreferencesStore(
    useShallow((s) => ({
      sidebarVariant: s.sidebarVariant,
      sidebarCollapsible: s.sidebarCollapsible,
      isSynced: s.isSynced,
    })),
  );

  const variant = isSynced ? sidebarVariant : props.variant;
  const collapsible = isSynced ? sidebarCollapsible : props.collapsible;

  return (
    <Sidebar {...props} variant={variant} collapsible={collapsible}>
      <SidebarHeader>
        <SidebarMenu>
          <SidebarMenuItem>
            <SidebarMenuButton asChild>
              <Link prefetch={false} href="/function/tasks">
                {/* 브랜드 이미지는 모듈로 가져온다(public/에 두지 않아, 인증 없이 열거할 수 있는 고정 URL을 피함) */}
                <img src={logo.src} alt="" aria-hidden width={40} height={40} className="shrink-0" />
                <span className="font-semibold text-base">{APP_CONFIG.name}</span>
              </Link>
            </SidebarMenuButton>
          </SidebarMenuItem>
        </SidebarMenu>
      </SidebarHeader>
      <SidebarContent>
        <NavMain items={sidebarItems} counts={counts} />
        {/* <NavDocuments items={data.documents} /> */}
        {/* <NavSecondary items={data.navSecondary} className="mt-auto" /> */}
      </SidebarContent>
      <SidebarFooter>
        <NavUser user={currentUser} />
      </SidebarFooter>
    </Sidebar>
  );
}
