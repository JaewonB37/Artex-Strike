"use client";

import { useEffect } from "react";
import { useRouter } from "next/navigation";
import { tfNow } from "@/lib/i18n/now";

// 루트 라우트는 메인 워크벤치로 이동한다. 주의: 서버 측 redirect()는 쓸 수 없다. `next build` 정적 내보내기
// (NEXT_EXPORT=1)가 이를 지원하지 않아 redirect가 버려지고 루트 라우트가 not-found 페이지로 내보내진다
// (v0.3.87 이하의 실제 동작: http://host:8787/ 을 열면 바로 404). 클라이언트 이동은
// SSG에서 정상적으로 내보내지며, hydrate 직후 replace하므로 방문 기록이 남지 않는다.
export default function Home() {
  const router = useRouter();
  useEffect(() => {
    router.replace("/function/tasks");
  }, [router]);
  return (
    <div className="flex h-dvh items-center justify-center text-muted-foreground">
      {tfNow("shell.i154", "워크벤치 진입 중…")}
    </div>
  );
}
