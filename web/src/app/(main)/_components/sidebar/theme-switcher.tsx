"use client";

import { toast } from "sonner";
import { tfNow } from "@/lib/i18n/now";

import { Moon, Sun } from "lucide-react";

import { Button } from "@/components/ui/button";
import { persistPreference } from "@/lib/preferences/preferences-storage";
import { usePreferencesStore } from "@/stores/preferences/preferences-provider";

export function ThemeSwitcher() {
  const themeMode = usePreferencesStore((s) => s.themeMode);
  const setThemeMode = usePreferencesStore((s) => s.setThemeMode);

  const cycleTheme = () => {
    const isDark =
      themeMode === "dark" ||
      (themeMode === "system" && typeof document !== "undefined" && document.documentElement.classList.contains("dark"));
    const nextTheme = isDark ? "light" : "dark";

    // 엔지니어링 리뷰 P2(내부 버전 차용): DB 저장 성공 후 로컬 상태를 갱신하고, 실패 시 토스트를 띄워
    // 기존 선호도를 유지함 — 기존 낙관적 업데이트 + fire-and-forget은 저장 실패 시 선호도가 조용히 사라졌음.
    void persistPreference("theme_mode", nextTheme)
      .then(() => setThemeMode(nextTheme))
      .catch(() => toast.error(tfNow("common.saveFailed", "저장 실패")));
  };

  return (
    <Button size="icon" onClick={cycleTheme} aria-label={`Current theme: ${themeMode}. Click to toggle light or dark`}>
      {/* DARK */}
      <Sun className="hidden dark:block" />

      {/* LIGHT */}
      <Moon className="block dark:hidden" />
    </Button>
  );
}
