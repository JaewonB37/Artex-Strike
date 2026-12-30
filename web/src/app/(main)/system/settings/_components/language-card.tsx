"use client";

import * as React from "react";

import { CheckIcon, LanguagesIcon } from "lucide-react";

import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Label } from "@/components/ui/label";
import { RadioGroup, RadioGroupItem } from "@/components/ui/radio-group";
import { LOCALE_OPTIONS, type LocaleKey } from "@/lib/i18n/core";
import { useLocaleState } from "@/lib/i18n/locale-state";

// 인터페이스 언어 카드(v0.4.138): P0은 클라이언트 cookie로 즉시 적용한다.
// ui_locale 서버 측 영속화는 2단계의 로그인 대조와 함께 보완한다.
export function LanguageCard() {
  const { locale, setLocale } = useLocaleState();
  const t = (zh: string, en: string, ko: string) => (locale === "ko" ? ko : locale === "zh-CN" ? zh : en);

  return (
    <Card data-content-padding={false}>
      <CardHeader>
        <CardTitle className="flex items-center gap-2 text-base">
          <LanguagesIcon className="size-4" />
          {t("界面语言", "Interface language", "인터페이스 언어")}
        </CardTitle>
        <CardDescription>
          {t(
            "控制台界面显示语言；保存后立即生效，浏览器会记住选择。",
            "Console display language; applies immediately and the browser remembers your choice.",
            "콘솔 표시 언어입니다. 저장하면 바로 적용되며 브라우저가 선택을 기억합니다.",
          )}
        </CardDescription>
      </CardHeader>
      <CardContent>
        <RadioGroup
          value={locale}
          onValueChange={(v) => setLocale(v as LocaleKey)}
          className="grid gap-2 sm:grid-cols-2"
        >
          {LOCALE_OPTIONS.map((o) => (
            <Label
              key={o.value}
              htmlFor={"locale-" + o.value}
              className="flex cursor-pointer items-center gap-2 rounded-md border p-2.5 text-sm hover:bg-muted/40 has-[[data-state=checked]]:border-primary"
            >
              <RadioGroupItem id={"locale-" + o.value} value={o.value} />
              <span>{o.label}</span>
              {o.value === locale ? <CheckIcon className="ml-auto size-4 text-primary" /> : null}
            </Label>
          ))}
        </RadioGroup>
      </CardContent>
    </Card>
  );
}
