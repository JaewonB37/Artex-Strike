// MediaQueryList의 호환 리스너.
//
// addEventListener는 Safari 14 / Chrome 84부터 지원된다. 중국산 휴대폰에서 흔한 WeChat/QQ
// 내장 브라우저(X5 엔진)와 비교적 오래된 Android WebView는 아직 Chrome 77 세대일 수 있으며, 거기에는
// addListener/removeListener만 있다. addEventListener를 직접 호출하면 TypeError가 발생하고,
// useEffect 안에서 발생하는 것만으로도 페이지 전체가 다음 오류로 바뀐다
// "Application error: a client-side exception has occurred"
// (증상: 휴대폰에서 페이지를 열면 오류가 나고 컴퓨터에서는 정상).
export function listenMedia(mql: MediaQueryList, fn: () => void): () => void {
  const modern = mql as unknown as { addEventListener?: unknown; removeEventListener?: unknown };
  if (typeof modern.addEventListener === "function") {
    mql.addEventListener("change", fn);
    return () => mql.removeEventListener("change", fn);
  }
  const legacy = mql as unknown as {
    addListener?: (cb: () => void) => void;
    removeListener?: (cb: () => void) => void;
  };
  legacy.addListener?.(fn);
  return () => legacy.removeListener?.(fn);
}

// matchesMedia는 matchMedia의 안전한 래퍼다. 환경에 matchMedia가 없으면 오류를 던지지 않고
// false를 반환한다.
export function matchesMedia(query: string): boolean {
  if (typeof window === "undefined" || typeof window.matchMedia !== "function") return false;
  return window.matchMedia(query).matches;
}
