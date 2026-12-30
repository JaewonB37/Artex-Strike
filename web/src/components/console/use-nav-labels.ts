"use client";

// 내비게이션 라벨의 통일된 번역 출구: sidebar item id(kebab-case) → nav.<camelCase> 키,
// 그룹(도메인)은 group id(1–5) → nav.domain.* 키. 사전에 없으면 원래 라벨로 폴백하여,
// zh-CN에는 항상 원문이 보이고 다른 언어도 키가 없을 때 키 이름이 그대로 드러나지 않게 한다.

import { navDomainKey, navItemKey } from "@/lib/i18n/core";
import { useT } from "@/lib/i18n/i18n-provider";

import type { ConsoleDomain, ConsoleEntry } from "./console-nav";

export function useNavLabels() {
  const { tf } = useT();
  return {
    domainLabel: (domain: ConsoleDomain) => tf(navDomainKey(domain.id), domain.label),
    entryTitle: (entry: ConsoleEntry) => tf(navItemKey(entry.id), entry.title),
  };
}
