"use client";

import Link from "next/link";

import { Button } from "@/components/ui/button";
import { tfNow } from "@/lib/i18n/now";

export default function NotFound() {
  return (
    <div className="flex h-dvh flex-col items-center justify-center space-y-2 text-center">
      <h1 className="font-semibold text-2xl">{tfNow("shell.i062", "페이지가 없습니다")}</h1>
      <p className="text-muted-foreground">{tfNow("shell.i063", "찾으시는 페이지가 없거나 이동되었습니다.")}</p>
      <Link prefetch={false} replace href="/function/tasks">
        <Button variant="outline">{tfNow("shell.i064", "콘솔로 돌아가기")}</Button>
      </Link>
    </div>
  );
}
