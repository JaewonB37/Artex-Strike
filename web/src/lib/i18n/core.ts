// 프런트엔드 i18n(v0.4.138): 자체 개발한 locale context + JSON 사전.
//
// next-intl/react-i18next 대신 자체 개발을 택한 이유: 정적 내보내기(output: "export")에는
// Node 런타임과 middleware가 없어 next-intl의 [locale] 라우팅 방식이 동작하지 않고,
// react-i18next의 provider/캐시 계층은 기존 preferences 파이프라인과 중복된다.
// 이 모듈은 preferences 파이프라인과 같은 구조다: cookie 영속화 + boot 스크립트의 pre-paint 적용.
//
// 폴백 체인: 현재 locale → en → zh-CN → 키 이름 자체. 키가 없어도 절대 오류를 내지 않는다.
// 사전의 단일 진실 공급원 = 저장소 루트의 i18n/locales/*.json(Go go:embed와 같은 원본)이며,
// scripts/sync-i18n.mjs가 여기로 동기화하고 CI는 scripts/i18n-check.mjs로 점검한다.

import en from "./dictionaries/en.json" with { type: "json" };
import ja from "./dictionaries/ja.json" with { type: "json" };
import ko from "./dictionaries/ko.json" with { type: "json" };
import ru from "./dictionaries/ru.json" with { type: "json" };
import zhCN from "./dictionaries/zh-CN.json" with { type: "json" };

export const BASE_PATH_SENTINEL = "__PJ_BASE__";

export type LocaleKey = "zh-CN" | "en" | "ru" | "ja" | "ko";

export const LOCALE_OPTIONS: { label: string; value: LocaleKey }[] = [
  { label: "한국어", value: "ko" },
  { label: "English", value: "en" },
  { label: "日本語", value: "ja" },
  { label: "Русский", value: "ru" },
  { label: "中文", value: "zh-CN" },
];

const DICTS: Record<LocaleKey, Record<string, string>> = {
  "zh-CN": zhCN,
  en,
  ru,
  ja,
  ko,
};

export const LOCALE_DEFAULT: LocaleKey = "ko";

export function normalizeLocale(v: string | null | undefined): LocaleKey {
  const low = (v ?? "").trim().toLowerCase().replace(/_/g, "-");
  if (!low || low === "zh" || low.startsWith("zh-")) return "zh-CN";
  if (low.startsWith("en")) return "en";
  if (low.startsWith("ru")) return "ru";
  if (low.startsWith("ja")) return "ja";
  if (low.startsWith("ko")) return "ko";
  return LOCALE_DEFAULT;
}

// translate는 사전을 조회한다: locale → en → zh-CN → 키 이름 자체. {name} 보간을 지원한다.
export function translate(locale: LocaleKey, key: string, params?: Record<string, unknown>): string {
  const msg = DICTS[locale]?.[key] ?? DICTS.en?.[key] ?? DICTS["zh-CN"]?.[key] ?? key;
  if (!params) return msg;
  return msg.replace(/\{(\w+)\}/g, (m, name) => (params[name] === undefined ? m : String(params[name])));
}

// id → 사전 키: sidebar item id는 kebab-case(payload-lab), 키는 camelCase(payloadLab)다.
export function navItemKey(id: string): string {
  return `nav.${id.replace(/-([a-z])/g, (_, c: string) => c.toUpperCase())}`;
}

// 명시적 폴백이 있는 번역: 체인 전체에서 찾지 못하면(키 이름 자체를 반환) 호출자가 준 폴백 문구를 쓴다.
// 사전에 아직 없는 키에 쓴다. 중국어 사용자는 항상 원문을 보며, 키 이름이 그대로 보이는 일은 없다.
export function translateFallback(
  locale: LocaleKey,
  key: string,
  fallback: string,
  params?: Record<string, unknown>,
): string {
  const msg = translate(locale, key, params);
  return msg === key ? fallback : msg;
}

// 그룹(도메인) id(1–5, sidebar-items 순서 고정) → nav.domain.* 키.
const DOMAIN_KEYS: Record<string, string> = {
  "1": "nav.domain.situation",
  "2": "nav.domain.targets",
  "3": "nav.domain.results",
  "4": "nav.domain.actions",
  "5": "nav.domain.system",
};

export function navDomainKey(groupId: string | number): string {
  return DOMAIN_KEYS[String(groupId)] ?? "";
}
