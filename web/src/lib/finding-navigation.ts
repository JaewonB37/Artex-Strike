import { tfNow } from "./i18n/now.ts";
// 취약점 상세 페이지의 진입 링크와 돌아갈 대상.
//
// 작업 안의 「발견 / 재검증」에서 상세로 들어갈 때 context_task(백엔드가 이를 근거로 상속된 취약점의
// 가시성을 검증)와 context_tab(출처 tab 기록)을 붙인다. 상세 페이지의 뒤로 버튼은 이 두 매개변수에 따라
// 무조건 전역 발견 목록으로 가지 않고 작업 상세의 해당 tab으로 돌아간다. 전역 발견 목록에서 들어올 때는
// 컨텍스트를 붙이지 않으므로 전역 목록으로 돌아간다.
export type FindingContextTab = "findings" | "retests";

export interface FindingBackTarget {
  href: string;
  label: string;
}

export function findingDetailHref(findingId: string, contextTaskId?: string, contextTab?: FindingContextTab): string {
  const params = new URLSearchParams({ id: findingId });
  if (contextTaskId) {
    params.set("context_task", contextTaskId);
    params.set("context_tab", contextTab ?? "findings");
  }
  return `/function/findings/detail?${params.toString()}`;
}

export function findingBackTarget(contextTaskId?: string, contextTab?: string): FindingBackTarget {
  if (!contextTaskId) {
    return { href: "/function/findings", label: tfNow("lib.i013", "발견 목록으로 돌아가기") };
  }
  const tab: FindingContextTab = contextTab === "retests" ? "retests" : "findings";
  const params = new URLSearchParams({ id: contextTaskId, tab });
  return {
    href: `/function/tasks/detail?${params.toString()}`,
    label: tab === "retests" ? tfNow("lib.i014", "작업 재테스트로 돌아가기") : tfNow("lib.i015", "작업 발견으로 돌아가기"),
  };
}
