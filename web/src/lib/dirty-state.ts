/**
 * 페이지 수준의 "저장하지 않은 초안" 표시.
 *
 * 별도 모듈로 둔 이유는 BuildGuard(루트 레이아웃에 걸림)가 체인 페이지에 초안이 있는지 알아야 하는데, 초안 상태는
 * usePromptChain의 ref 안에 숨어 있기 때문이다. 양쪽 모두 이 모듈 수준 표시에 쓰면 상태를
 * 전역 store로 올릴 필요가 없다.
 *
 * 기본값은 false이고 체인 페이지에서만 true가 된다. 다른 페이지는 초안을 기록하지 않는다. BuildGuard는 별도로
 * `isChainPath()`를 폴백으로 쓴다. 체인 페이지가 아니면 원래 자동으로 다시 로드하지 않는다.
 */
let dirty = false;

export function setAppDirty(value: boolean): void {
  dirty = value;
}

export function isAppDirty(): boolean {
  return dirty;
}
