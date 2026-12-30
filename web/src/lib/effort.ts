import { tfNow } from "./i18n/now.ts";
// 사고 강도(reasoning_effort)의 공용 상수와 센티널 변환.
// 저장된 빈 문자열 = 보내지 않음. Radix Select는 빈 value를 받지 않으므로 UI는 "none" 센티널로
// 보내지 않음/상속을 나타내고, 읽고 쓸 때 ""와 서로 변환한다. LLM 설정 페이지와 Agent 재정의 구역이 이것을 공유해
// 두 곳의 단계나 센티널 기준이 어긋나지 않게 한다.

export const NONE = "none";

export const fromStore = (v?: string) => (v ? v : NONE);
export const toStore = (v: string) => (v === NONE ? "" : v);

export const EFFORT_VALUES = ["low", "medium", "high", "xhigh", "max"] as const;

export const EFFORT_LEVELS: { value: string; label: string }[] = [
  { value: NONE, label: tfNow("lib.i012", "구성 상속(기본값)") },
  ...EFFORT_VALUES.map((v) => ({ value: v, label: v })),
];

export function effortLabel(v?: string): string {
  if (!v) return tfNow("llm.i101", "미설정");
  return EFFORT_LEVELS.find((e) => e.value === v)?.label ?? v;
}

export type EffortSource = "override" | "profile" | "unset";
