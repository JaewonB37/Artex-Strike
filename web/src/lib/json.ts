// structuredClone은 Chrome 98 / Safari 15.4가 필요하다. 옛 WebView(일부 WeChat X5 커널,
// 구형 Android WebView)에는 없어서 바로 호출하면 ReferenceError가 나 페이지 전체가 무너진다.
// 이런 상황에서 깊은 복사하는 것은 모두 순수 JSON 구조이므로 JSON 왕복이 동등하고 안전한 대체 수단이다.
export function cloneJson<T>(value: T): T {
  if (typeof structuredClone === "function") return structuredClone(value);
  return JSON.parse(JSON.stringify(value)) as T;
}
