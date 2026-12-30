import * as React from "react";

import { listenMedia } from "@/lib/media-query";

const MOBILE_BREAKPOINT = 768;

export function useIsMobile() {
  // 초깃값은 undefined로 두고(false로 렌더링) effect가 실제 뷰포트로 바로잡는다. 정적 내보내기의
  // 첫 프레임 HTML은 window가 없는 환경에서 만들어지므로 여기서 innerWidth를 바로 읽으면
  // hydration 불일치가 생긴다.
  const [isMobile, setIsMobile] = React.useState<boolean | undefined>(undefined);

  React.useEffect(() => {
    if (typeof window === "undefined" || typeof window.matchMedia !== "function") return;
    const mql = window.matchMedia(`(max-width: ${MOBILE_BREAKPOINT - 1}px)`);
    const onChange = () => setIsMobile(window.innerWidth < MOBILE_BREAKPOINT);
    onChange();
    return listenMedia(mql, onChange);
  }, []);

  return !!isMobile;
}
