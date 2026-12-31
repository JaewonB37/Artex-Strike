"use client";

// LocaleGate: locale 상태를 갖고 LocaleProvider를 루트 레이아웃에 붙인다.
// 값의 출처 = artex_strike_locale cookie(useLocaleState). 서버의 사실 출처(settings 테이블
// ui_locale)는 설정 페이지가 저장한 뒤 cookie에 되쓰며, 여기서는 cookie만 보아 정적 내보내기에서의
// 요청 폭포를 피한다. 첫 프레임은 LOCALE_DEFAULT로 렌더링하고 마운트 후 cookie에 따라 다시 렌더링한다(테마 파이프라인과
// 같은 구조의 post-hydration 갱신이라 hydration mismatch가 생기지 않는다).

import * as React from "react";

import { LocaleProvider } from "./i18n-provider";
import { useLocaleState } from "./locale-state";

export function LocaleGate({ children }: { children: React.ReactNode }) {
  const { locale } = useLocaleState();
  return <LocaleProvider locale={locale}>{children}</LocaleProvider>;
}
