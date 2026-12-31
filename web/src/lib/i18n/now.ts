// 컴포넌트가 아닌 모듈의 즉시 번역(v0.4.138 보완): lib/*, status 매핑, API 오류 문구 등
// hook을 걸 수 없는 곳에서 artex_strike_locale cookie를 읽어 현재 인터페이스 언어를 얻는다.
// useT().tf와 같은 의미: locale → en → zh-CN → 호출자의 폴백 문구. 키 이름을 절대 그대로 노출하지 않는다.
// 언어 전환은 LocaleProvider가 상위 재렌더링을 일으키며, 그때 이 모듈이 새 cookie로 값을 다시 얻는다.
import { LOCALE_DEFAULT, type LocaleKey, normalizeLocale, translate, translateFallback } from "./core.ts";

export function nowLocale(): LocaleKey {
  if (typeof document === "undefined") return LOCALE_DEFAULT;
  const m = document.cookie.match(/(?:^|; )artex_strike_locale=([^;]*)/);
  return m ? normalizeLocale(decodeURIComponent(m[1])) : LOCALE_DEFAULT;
}

export function tNow(key: string, params?: Record<string, unknown>): string {
  return translate(nowLocale(), key, params);
}

export function tfNow(key: string, fallback: string, params?: Record<string, unknown>): string {
  return translateFallback(nowLocale(), key, fallback, params);
}
