"use client";

import type { ReactNode } from "react";
import * as React from "react";

import { ConsoleShell } from "@/components/console/console-shell";
import { EgressBanner } from "@/components/egress-banner";
import { StatusBar } from "@/components/status-bar";
import { auth } from "@/lib/auth";
import { withBase } from "@/lib/base-path";
import { tfNow } from "@/lib/i18n/now";

import { MainContent } from "./_components/main-content";

export default function Layout({ children }: Readonly<{ children: ReactNode }>) {
  // Client-side auth gate — replaces the Next proxy/middleware that static export
  // disables. No token → bounce to /login; render nothing until confirmed so no
  // protected UI (or its API calls) flashes for a logged-out visitor.
  const [authed, setAuthed] = React.useState(false);
  React.useEffect(() => {
    if (auth.getToken()) {
      setAuthed(true);
    } else {
      // 클라이언트 가드가 로그인되지 않았다고 판단하면 cookie도 반드시 함께 지워야 한다. 그러지 않으면 남은 cookie와
      // 이 가드가 서로 튕기며 무한 리디렉션 → 흰 화면이 된다(cookie와 localStorage가 어긋날 때 발생).
      auth.clearToken();
      window.location.href = withBase("/login");
    }
  }, []);

  // 정적 내보내기의 첫 프레임은 authed=false다. 바로 return null 하면 흰 화면이 되므로, JS 로드/검증 중에는
  // 가운데 정렬된 전환 상태를 보여 준다(v0.7.6).
  if (!authed) {
    return (
      <div className="flex min-h-svh items-center justify-center gap-2 text-muted-foreground">
        <div aria-hidden className="size-4 animate-spin rounded-full border-2 border-current border-t-transparent" />
        <span className="text-sm">{tfNow("auth.login.loadingConsole", "콘솔을 불러오는 중…")}</span>
      </div>
    );
  }

  return (
    <ConsoleShell>
      <StatusBar />
      <EgressBanner />
      <MainContent>{children}</MainContent>
    </ConsoleShell>
  );
}
