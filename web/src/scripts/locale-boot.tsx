"use client";

// LocaleBootScript: pre-paint 단계에 cookie의 인터페이스 언어를 <html lang>과
// <html data-locale>에 써서, 언어 전환/새로 고침 때 언어가 섞여 깜빡이는 것을 막는다(theme-boot 방식을 따름).
// 언어의 서버 측 사실 출처는 settings 테이블의 ui_locale이며, 로그인 후 설정 페이지/프런트엔드 provider가 맞춘다.

import { LOCALE_DEFAULT, type LocaleKey, normalizeLocale } from "@/lib/i18n/core";

export function LocaleBootScript() {
  const code = `
(function(){
  try {
    var m = document.cookie.match(/(?:^|; )artex_strike_locale=([^;]*)/);
    var v = m ? decodeURIComponent(m[1]) : "${LOCALE_DEFAULT}";
    v = v.replace(/[^a-zA-Z-]/g, "").slice(0, 10) || "${LOCALE_DEFAULT}";
    var loc = (function(s){
      s = s.toLowerCase();
      if (!s || s === "zh" || s.indexOf("zh-") === 0) return "zh-CN";
      if (s.indexOf("en") === 0) return "en";
      if (s.indexOf("ru") === 0) return "ru";
      if (s.indexOf("ja") === 0) return "ja";
      if (s.indexOf("ko") === 0) return "ko";
      return "${LOCALE_DEFAULT}";
    })(v);
    document.documentElement.lang = loc;
    document.documentElement.setAttribute("data-locale", loc);
  } catch (e) {}
})();
`;
  return <script dangerouslySetInnerHTML={{ __html: code }} />;
}

// setLocaleCookie는 언어 전환/로그인 후 cookie를 쓴다(7일, 접속할 때마다 연장).
export function setLocaleCookie(locale: LocaleKey) {
  document.cookie = `artex_strike_locale=${encodeURIComponent(locale)}; path=/; max-age=604800; samesite=lax`;
}
