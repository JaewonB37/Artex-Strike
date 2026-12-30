// i18n 게이트 (v0.4.138): 5개 언어 키 집합 일치 + web 사전과 루트 사전 일치 + 루트 사전에 빈 값 없음.
import { readdirSync, readFileSync, statSync } from "node:fs";
import { join, dirname } from "node:path";
import { fileURLToPath } from "node:url";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
const srcDir = join(root, "i18n", "locales");
const webDir = join(root, "web", "src", "lib", "i18n", "dictionaries");

let status = 0;
const fail = (msg) => { console.error(msg); status = 1; };

const read = (dir) => Object.fromEntries(
  readdirSync(dir).filter((f) => f.endsWith(".json")).map((f) => [f, JSON.parse(readFileSync(join(dir, f), "utf8"))])
);
const keysOf = (m) => new Set(Object.keys(m).sort());

const srcLocales = read(srcDir);
if (!srcLocales["zh-CN.json"]) fail("루트 사전에 zh-CN.json이 누락되었습니다");

const baseKeys = keysOf(srcLocales["zh-CN.json"]);
if (baseKeys.size === 0) fail("zh-CN.json이 비어 있습니다");
for (const [f, m] of Object.entries(srcLocales)) {
  for (const [k, v] of Object.entries(m)) {
    if (typeof v !== "string" || v.trim() === "") fail(`${f}: 키 ${k}의 값이 비어 있습니다`);
  }
  const diff = [...keysOf(m)].filter((k) => !baseKeys.has(k));
  if (diff.length) fail(`${f}에 불필요한 키가 포함되어 있습니다: ${diff.join(", ")}`);
  const missing = [...baseKeys].filter((k) => !keysOf(m).has(k));
  if (missing.length) fail(`${f}에 ${missing.length}개의 키가 누락되었습니다: ${missing.slice(0, 8).join(", ")}…`);
}
// 루트 사전 = web 사전 (바이트 단위 일치, sync-i18n.mjs로 보장)
for (const f of Object.keys(srcLocales)) {
  const a = readFileSync(join(srcDir, f), "utf8");
  const bPath = join(webDir, f);
  try {
    const b = readFileSync(bPath, "utf8");
    if (a !== b) fail(`web/src/lib/i18n/dictionaries/${f}가 루트 사전과 일치하지 않습니다 — node scripts/sync-i18n.mjs를 실행하세요`);
  } catch {
    fail(`web/src/lib/i18n/dictionaries/${f} 파일이 누락되었습니다`);
  }
}
// ---- 금지 번역 게이트 (내부판 v0.12.55 동일 QA; 용어집은 docs/i18n-glossary.md 참조) ----
// 아래 표현은 기계 직역의 징후이며, 발견 시 용어집 제약 없이 번역되었음을 의미합니다.
const BANNED = {
  "ru.json": [
    ["работник", "Worker는 воркер로 번역해야 합니다"],
    ["двигатель", "소프트웨어 엔진은 движок으로 번역해야 합니다"],
    ["комиссия", "비용은 комиссия로 번역할 수 없습니다"],
    ["позвонить", "도구/API 호출은 позвонить로 번역할 수 없습니다"],
  ],
  "ja.json": [
    ["作業者", "Worker는 ワーカー로 번역해야 합니다"],
    ["意図", "제품 엔티티 '의도(Intent)'는 インテント로 번역해야 합니다"],
  ],
  "ko.json": [
    ["작업자", "Worker는 워커로 번역해야 합니다"],
    ["도면", "작업 그래프는 작업 그래프로 번역해야 합니다"],
  ],
  "en.json": [
    ["employee", "Worker는 employee로 번역할 수 없습니다"],
    ["intention", "제품 엔티티 '의도(Intent)'는 intention으로 번역할 수 없습니다"],
  ],
};
for (const [f, rules] of Object.entries(BANNED)) {
  const d = srcLocales[f];
  for (const [k, v] of Object.entries(d)) {
    if (typeof v !== "string") continue;
    for (const [word, why] of rules) {
      if (v.includes(word)) fail(`${f} 키 ${k}에 금지된 번역 표현「${word}」이 포함되어 있습니다 — ${why} (용어집 docs/i18n-glossary.md)`);
    }
  }
}
if (status === 0) console.log("i18n gate: ok");
process.exit(status);
