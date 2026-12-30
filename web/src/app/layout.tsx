import type { ReactNode } from "react";

import type { Metadata } from "next";

import { AssetFailureGuard } from "@/components/runtime/asset-failure-guard";
import { BuildGuard } from "@/components/runtime/build-guard";
import { ConfirmProvider } from "@/components/ui/confirm-dialog";
import { Toaster } from "@/components/ui/sonner";
import { TooltipProvider } from "@/components/ui/tooltip";
import { APP_CONFIG } from "@/config/app-config";
import { fontVars } from "@/lib/fonts/registry";
import { PREFERENCE_DEFAULTS } from "@/lib/preferences/preferences-config";
import { AssetBootScript } from "@/scripts/asset-boot";
import { LocaleBootScript } from "@/scripts/locale-boot";
import { ThemeBootScript } from "@/scripts/theme-boot";
import { LocaleGate } from "@/lib/i18n/locale-gate";
import { PreferencesStoreProvider } from "@/stores/preferences/preferences-provider";

import "./globals.css";

export const metadata: Metadata = {
  title: APP_CONFIG.meta.title,
  description: APP_CONFIG.meta.description,
};

export default function RootLayout({ children }: Readonly<{ children: ReactNode }>) {
  const { theme_mode, theme_preset, content_layout, navbar_style, sidebar_variant, sidebar_collapsible, font } =
    PREFERENCE_DEFAULTS;
  return (
    <html
      lang="en"
      data-theme-mode={theme_mode}
      data-theme-preset={theme_preset}
      data-content-layout={content_layout}
      data-navbar-style={navbar_style}
      data-sidebar-variant={sidebar_variant}
      data-sidebar-collapsible={sidebar_collapsible}
      data-font={font}
      suppressHydrationWarning
    >
      <head>
        {/* Applies theme and layout preferences on load to avoid flicker and unnecessary server rerenders. */}
        <LocaleBootScript />
        <ThemeBootScript />
        {/* 어떤 chunk에도 의존하지 않는다. 진입 스크립트가 실패하면 React가 마운트되지 않아, 이 부분만 피드백을 줄 수 있다. */}
        <AssetBootScript />
      </head>
      <body className={`${fontVars} min-h-screen antialiased`}>
        <TooltipProvider>
          <PreferencesStoreProvider
            themeMode={theme_mode}
            themePreset={theme_preset}
            contentLayout={content_layout}
            navbarStyle={navbar_style}
            font={font}
          >
            <LocaleGate>
              <ConfirmProvider>
                {children}
                <BuildGuard />
                <AssetFailureGuard />
              </ConfirmProvider>
              <Toaster />
            </LocaleGate>
          </PreferencesStoreProvider>
        </TooltipProvider>
      </body>
    </html>
  );
}
