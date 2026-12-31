"use client";

import * as React from "react";

import { GlobeIcon } from "lucide-react";

import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { LOCALE_OPTIONS, type LocaleKey } from "@/lib/i18n/core";
import { useLocaleState } from "@/lib/i18n/locale-state";

// 상단 바 언어 전환(v0.4.138): theme-switcher를 본뜬 간결한 아이콘 버튼 + 다섯 언어 드롭다운.
// 저장하면 바로 artex_strike_locale cookie를 쓰고 즉시 적용한다. 로그인 전에도 쓸 수 있다(로그인 페이지 모서리에도 같은 버튼).
export function LanguageSwitcher() {
  const { locale, setLocale } = useLocaleState();
  const current = LOCALE_OPTIONS.find((o) => o.value === locale);

  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <button
          type="button"
          className="c-iconbtn"
          aria-label={current?.label ?? "Language"}
          title={current?.label ?? "Language"}
        >
          <GlobeIcon className="size-4" />
          <span className="sr-only">{current?.label ?? "Language"}</span>
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" sideOffset={6}>
        <DropdownMenuLabel>{current?.label ?? "Language"}</DropdownMenuLabel>
        {LOCALE_OPTIONS.map((o) => (
          <DropdownMenuItem
            key={o.value}
            onSelect={() => setLocale(o.value as LocaleKey)}
            data-active={o.value === locale}
            className="flex items-center justify-between gap-2"
          >
            <span>{o.label}</span>
            {o.value === locale ? <span className="text-primary">●</span> : null}
          </DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
