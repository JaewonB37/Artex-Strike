"use client";

import * as React from "react";

import { getLocalStorageValue, setLocalStorageValue } from "@/lib/local-storage.client";

export type SortDirection = "asc" | "desc";

export interface SortPreference<Field extends string> {
  field: Field;
  direction: SortDirection;
}

export function useStoredSortPreference<Field extends string>(
  key: string,
  fields: readonly Field[],
  defaultField: Field,
  defaultDirection: SortDirection,
) {
  const [preference, setPreference] = React.useState<SortPreference<Field>>({
    field: defaultField,
    direction: defaultDirection,
  });
  const [hydrated, setHydrated] = React.useState(false);

  React.useEffect(() => {
    const raw = getLocalStorageValue(key);
    if (raw) {
      try {
        const parsed = JSON.parse(raw) as Partial<SortPreference<string>>;
        const field = fields.find((candidate) => candidate === parsed.field);
        const direction = parsed.direction === "asc" || parsed.direction === "desc" ? parsed.direction : null;
        if (field && direction) setPreference({ field, direction });
      } catch {
        // Ignore malformed or legacy preferences and retain the current default.
      }
    }
    setHydrated(true);
  }, [fields, key]);

  React.useEffect(() => {
    if (!hydrated) return;
    setLocalStorageValue(key, JSON.stringify(preference));
  }, [hydrated, key, preference]);

  // 세 번째 항목은 hydration 상태를 내보낸다. 목록 페이지는 로컬 환경 설정을 다 읽은 뒤 첫 조회를 보내야 한다. 아니면 먼저
  // 기본 정렬/필터로 한 페이지를 가져왔다가 hydration 후의 조건으로 덮여, 뒤로 가기/새로 고침 때 잘못된 목록이 잠깐 보인다.
  return [preference, setPreference, hydrated] as const;
}
