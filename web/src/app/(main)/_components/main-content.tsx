"use client";

import type { ReactNode } from "react";

import { usePathname } from "next/navigation";

import { ConsoleTopbar } from "@/components/console/console-topbar";

// 작업 상세 / 취약점 상세는 자체 페이지 헤더와 안쪽 여백이 있으므로 전역 명령 바를 겹치지 않는다.
// 나머지 페이지는 모두 ConsoleTopbar가 브레드크럼, 영역 내 하위 내비게이션, 전역 동작을 제공한다.
function isFullBleed(pathname: string) {
  const p = (() => {
    try {
      return decodeURIComponent(pathname);
    } catch {
      return pathname;
    }
  })();
  // 정적 내보내기에 trailingSlash가 켜져 있어 목록 페이지 자체의 pathname은 "/function/tasks/"이다.
  // 끝의 슬래시를 먼저 떼고 접두사를 판정하지 않으면 목록 페이지가 상세 페이지로 오인되어 전역 헤더가 사라진다.
  const normalized = p.replace(/\/+$/, "");
  return (
    normalized.startsWith("/function/tasks/") ||
    // 취약점 상세는 자체 헤더(뒤로/내보내기/상태)가 있어 전역 헤더를 또 겹치면 헤더와 햄버거가 둘씩 생기고,
    // 스크롤할 때 안쪽 sticky 헤더가 전역 헤더에 절반 가려진다(v0.7.6).
    normalized.startsWith("/function/findings/detail")
  );
}

export function MainContent({ children }: { children: ReactNode }) {
  const pathname = usePathname();

  if (isFullBleed(pathname)) {
    return <>{children}</>;
  }

  return (
    <>
      <ConsoleTopbar />
      <div className="min-h-0 min-w-0 flex-1 overflow-x-hidden p-4 has-data-[content-padding=false]:p-0 md:p-5 md:has-data-[content-padding=false]:p-0">
        {children}
      </div>
    </>
  );
}
