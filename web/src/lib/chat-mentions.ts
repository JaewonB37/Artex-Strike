import { tfNow } from "./i18n/now.ts";
// token은 메시지에 저장되고 서버(server/chat_mentions.go)가 해석하므로 화면 언어와 무관하게 고정한다.
export const mentionKinds = [
  { kind: "finding", token: "탐지", label: tfNow("tasks.table.findings", "탐지"), alias: "finding" },
  { kind: "asset", token: "자산", label: tfNow("nav.assets", "자산"), alias: "asset" },
  { kind: "company", token: "기업", label: tfNow("assets.kind.company", "기업"), alias: "company" },
  { kind: "endpoint", token: "인터페이스", label: tfNow("assets.i001", "인터페이스"), alias: "api" },
  { kind: "ip", token: "IP", label: "IP", alias: "ip" },
  { kind: "app", token: "앱", label: tfNow("dashboard.asset.app", "앱"), alias: "app" },
  { kind: "root_domain", token: "도메인", label: tfNow("assets.i008", "도메인"), alias: "domain" },
  { kind: "subdomain", token: "서브도메인", label: tfNow("dashboard.asset.subdomain", "서브도메인"), alias: "subdomain" },
  { kind: "service", token: "서비스", label: tfNow("dashboard.asset.service", "서비스"), alias: "service" },
] as const;

export type MentionKind = (typeof mentionKinds)[number]["kind"];
export interface ChatMention {
  kind: MentionKind;
  id: number;
  label: string;
  description: string;
}

export function activeMention(value: string, caret: number) {
  const before = value.slice(0, caret);
  const start = before.lastIndexOf("@");
  if (start < 0 || (start > 0 && /[\w.+/-]/.test(before[start - 1]))) return null;
  const query = before.slice(start + 1);
  if (/[[\]\r\n@]/.test(query) || query.length > 220) return null;
  return { start, end: caret, query };
}

export function mentionSearch(query: string) {
  const text = query.trimStart().toLowerCase();
  for (const item of mentionKinds) {
    for (const alias of [item.label.toLowerCase(), item.alias]) {
      if (text === alias || text.startsWith(`${alias} `) || (/[^a-z]/.test(alias) && text.startsWith(alias))) {
        return { kind: item.kind, query: query.trimStart().slice(alias.length).trim(), categories: [] };
      }
    }
  }
  const categories = mentionKinds.filter(
    (item) => item.label.toLowerCase().startsWith(text) || item.alias.startsWith(text),
  );
  return { kind: "" as const, query: query.trim(), categories };
}

export function mentionToken(item: ChatMention) {
  const kind = mentionKinds.find((entry) => entry.kind === item.kind)?.token ?? "자산";
  const label = item.label
    .replace(/[[\]]/g, (char) => (char === "[" ? "（" : "）"))
    .replace(/\s+/g, " ")
    .slice(0, 100);
  return `@[${kind}#${item.id} ${label}]`;
}

export function selectedMentions(value: string) {
  return [...value.matchAll(/@\[(탐지|자산|기업|인터페이스|IP|앱|도메인|서브도메인|서비스)#([0-9]+)(?: ([^\]\r\n]*))?\]/g)].map(
    (match) => ({
      token: match[0],
      label: `${mentionKinds.find((entry) => entry.token === match[1])?.label ?? match[1]} #${match[2]}${match[3] ? ` · ${match[3]}` : ""}`,
      start: match.index,
    }),
  );
}
