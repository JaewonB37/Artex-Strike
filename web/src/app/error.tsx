"use client";

import * as React from "react";

import Link from "next/link";

import { CircleAlertIcon, RotateCcwIcon } from "lucide-react";

import { Button } from "@/components/ui/button";
import { withBase } from "@/lib/base-path";
import { tfNow } from "@/lib/i18n/now";

// 라우트 수준 오류 경계.
//
// 이전에는 error.tsx가 없어 모든 클라이언트 예외(옛 WebView의 API 미지원, 백엔드의
// 예상 밖 구조 반환, 어딘가의 렌더링 예외)가 그저 Next 기본 화면
// "Application error: a client-side exception has occurred"로 바뀌었다. 사용자는 원인을 볼 수 없고
// 문제 추적은 추측에 의존했다. 여기서는 message / stack의 앞 몇 줄을 바로 보여 준다. 휴대폰에서도 바로 캡처할 수 있고
// 백지 화면보다 훨씬 쓸모 있다.
type ErrorProps = {
  error: Error & { digest?: string };
  reset: () => void;
};

function detailOf(error: Error & { digest?: string }): string {
  const parts = [error?.name, error?.message].filter(Boolean);
  const head = parts.join(": ") || String(error);
  const stack = (error?.stack ?? "")
    .split("\n")
    .filter((line) => line.trim() !== "")
    .slice(0, 6)
    .join("\n");
  const digest = error?.digest ? `\n\ndigest: ${error.digest}` : "";
  return stack ? `${head}\n\n${stack}${digest}` : `${head}${digest}`;
}

export default function AppError({ error, reset }: ErrorProps) {
  React.useEffect(() => {
    // console에도 함께 남겨, 휴대폰을 연결해 디버깅하거나 사용자가 피드백할 때 첨부하기 쉽게 한다.
    console.error("[artex-strike] 페이지 렌더링 오류:", error);
  }, [error]);

  return (
    <div className="flex flex-1 flex-col items-center justify-center gap-4 p-6 text-center">
      <CircleAlertIcon className="size-8 text-destructive" />
      <div className="grid gap-1">
        <h1 className="font-semibold text-lg">{tfNow("shell.i059", "이 페이지에서 오류가 발생했습니다")}</h1>
        <p className="max-w-md text-muted-foreground text-sm">
          {tfNow("shell.i172", "렌더링하는 동안 페이지에서 예외가 발생했습니다. 다음 정보는 원인을 찾는 데 도움이 될 수 있습니다. 피드백을 위해 스크린샷을 직접 찍을 수 있습니다.")}
        </p>
      </div>
      <pre className="max-h-64 w-full max-w-2xl overflow-auto whitespace-pre-wrap break-all rounded-md border bg-muted/40 p-3 text-start font-mono text-xs">
        {detailOf(error)}
      </pre>
      <div className="flex flex-wrap items-center justify-center gap-2">
        <Button size="sm" onClick={() => reset()}>
          <RotateCcwIcon data-icon="inline-start" /> {tfNow("common.retry", "재시도")}
        </Button>
        <Button
          size="sm"
          variant="outline"
          onClick={() => {
            // 정적 내보내기에는 서버 라우트가 없으므로 하드 이동이 router.push보다 안정적이다.
            window.location.href = withBase("/");
          }}
        >
          {tfNow("shell.i173", "홈으로 돌아가기")}
        </Button>
        <Button asChild size="sm" variant="ghost">
          <Link href="/function/tasks">{tfNow("shell.i060", "작업 목록")}</Link>
        </Button>
      </div>
    </div>
  );
}
