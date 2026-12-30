"use client";

import { toast } from "sonner";
import { tfNow } from "@/lib/i18n/now";

import { Monitor, Moon, Sun } from "lucide-react";

import { Button } from "@/components/ui/button";
import { persistPreference } from "@/lib/preferences/preferences-storage";
import { usePreferencesStore } from "@/stores/preferences/preferences-provider";

const THEME_CYCLE = ["light", "dark", "system"] as const;

export function ThemeSwitcher() {
  const themeMode = usePreferencesStore((s) => s.themeMode);
  const setThemeMode = usePreferencesStore((s) => s.setThemeMode);

  const cycleTheme = () => {
    const currentIndex = THEME_CYCLE.indexOf(themeMode);
    const nextTheme = THEME_CYCLE[(currentIndex + 1) % THEME_CYCLE.length];

    // 엔지니어링 리뷰 P2(내부 버전 차용): DB 저장 성공 후 로컬 상태를 갱신하고, 실패 시 토스트를 띄워
    // 기존 선호도를 유지함 — 기존 낙관적 업데이트 + fire-and-forget은 저장 실패 시 선호도가 조용히 사라졌음.
    void persistPreference("theme_mode", nextTheme)
      .then(() => setThemeMode(nextTheme))
      .catch(() => toast.error(tfNow("common.saveFailed", "저장 실패")));
  };

  return (
    <Button size="icon" onClick={cycleTheme} aria-label={`Current theme: ${themeMode}. Click to cycle themes`}>
      {/* SYSTEM */}
      <Monitor className="hidden [html[data-theme-mode=system]_&]:block" />

      {/* DARK (resolved) */}
      <Sun className="hidden dark:block [html[data-theme-mode=system]_&]:hidden" />

      {/* LIGHT (resolved) */}
      <Moon className="block dark:hidden [html[data-theme-mode=system]_&]:hidden" />
    </Button>
  );
}
