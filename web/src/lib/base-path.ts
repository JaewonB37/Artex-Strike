// 프런트엔드의 유일한 URL 기준 경로 출처(issue #34).
//
// 빌드 시 NEXT_PUBLIC_BASE_PATH는 센티널 /__PJ_BASE__로 인라인되고, Go가 서비스 시점에
// 현재 경로 접두사로 치환한다(꺼져 있으면 빈 문자열). 따라서 여기서 런타임에 location을 읽어 접두사를 추론하지 않는다.
// 접두사를 저장한 뒤 옛 페이지는 반드시 새로 고쳐, 서버가 새 접두사를 담은 HTML을 다시 내려주게 해야 한다.
export const BASE_PATH_SENTINEL = "__PJ_BASE__";

const RAW_BASE = process.env.NEXT_PUBLIC_BASE_PATH ?? "";

export function basePath(): string {
  return RAW_BASE;
}

export function withBase(p: string): string {
  if (!p) return p;
  // 절대 URL(https://…, mailto:…)과 프로토콜 상대 URL은 그대로 반환한다.
  if (/^[a-z][a-z0-9+.-]*:/i.test(p) || p.startsWith("//")) return p;
  if (!p.startsWith("/")) return p;
  if (!RAW_BASE) return p;
  // 멱등: 이미 접두사가 붙은(또는 Go가 실제 접두사로 치환한) 경로에는 다시 붙이지 않는다.
  if (p === RAW_BASE || p.startsWith(RAW_BASE + "/")) return p;
  return RAW_BASE + p;
}
