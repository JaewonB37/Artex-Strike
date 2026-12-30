"use client";

import * as React from "react";

import { LOCALE_DEFAULT, type LocaleKey, translate, translateFallback } from "./core";

// LocaleContext: 전역에서 유일한 locale 읽기 지점. 값의 출처 체인 = locale-state hook
// (cookie) + 로그인 후 GET /api/settings ui_locale 대조(서버가 진실 공급원).
const LocaleContext = React.createContext<LocaleKey>(LOCALE_DEFAULT);

export function LocaleProvider({
  locale,
  children,
}: {
  locale: LocaleKey;
  children: React.ReactNode;
}) {
  return <LocaleContext.Provider value={locale}>{children}</LocaleContext.Provider>;
}

// useT는 현재 locale과 번역 함수를 반환한다. t(key, params)는 키가 없으면 en → zh-CN → 키 이름으로 폴백한다.
export function useLocale(): LocaleKey {
  return React.useContext(LocaleContext);
}

export function useT() {
  const locale = React.useContext(LocaleContext);
  const t = React.useCallback(
    (key: string, params?: Record<string, unknown>) => translate(locale, key, params),
    [locale],
  );
  // tf(key, fallback): 사전에 없으면 호출자의 문구로 폴백하며, 키 이름을 절대 그대로 드러내지 않는다.
  const tf = React.useCallback(
    (key: string, fallback: string, params?: Record<string, unknown>) =>
      translateFallback(locale, key, fallback, params),
    [locale],
  );
  return { locale, t, tf };
}
