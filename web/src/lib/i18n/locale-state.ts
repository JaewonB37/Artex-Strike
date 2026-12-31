"use client";

// UI 언어의 클라이언트 상태(v0.4.138): preferences 파이프라인과 독립된 최소 구현.
// 영속화 = artex_strike_locale cookie(7일, 방문할 때마다 연장). 서버의 진실 공급원 = settings 테이블
// ui_locale(로그인 후 설정 페이지에서 저장). boot 스크립트가 pre-paint에 적용해 깜빡임을 막는다.

import * as React from "react";

import { LOCALE_DEFAULT, type LocaleKey, normalizeLocale } from "@/lib/i18n/core";
import { setLocaleCookie } from "@/scripts/locale-boot";

const EVENT = "artex-strike-locale-change";

function readCookie(): LocaleKey {
  if (typeof document === "undefined") return LOCALE_DEFAULT;
  const m = document.cookie.match(/(?:^|; )artex_strike_locale=([^;]*)/);
  if (!m) return LOCALE_DEFAULT;
  return normalizeLocale(decodeURIComponent(m[1]));
}

function applyDom(locale: LocaleKey) {
  document.documentElement.lang = locale;
  document.documentElement.setAttribute("data-locale", locale);
}

export function useLocaleState() {
  const [locale, setLocaleState] = React.useState<LocaleKey>(LOCALE_DEFAULT);

  React.useEffect(() => {
    setLocaleState(readCookie());
    const onExternal = () => setLocaleState(readCookie());
    window.addEventListener(EVENT, onExternal);
    return () => window.removeEventListener(EVENT, onExternal);
  }, []);

  const setLocale = React.useCallback((next: LocaleKey) => {
    setLocaleCookie(next);
    applyDom(next);
    setLocaleState(next);
    window.dispatchEvent(new Event(EVENT));
    // 전체 i18n 이후 많은 표시 문구가 비컴포넌트 모듈(lib/*, 모듈 수준 상수, tfNow)에서 현재
    // cookie에 따라 평가된다. 페이지 전체를 다시 로드하면 새 언어로 다시 평가되어 중국어와 영어가 섞이지 않는다.
    window.location.reload();
  }, []);

  return { locale, setLocale };
}

// setLocaleCookie / applyDom은 boot와 로그인 페이지 같은 비 hook 상황에서도 쓰인다.
export { applyDom, readCookie as readLocaleCookie };
