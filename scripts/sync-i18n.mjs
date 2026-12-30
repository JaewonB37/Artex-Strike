// 루트 i18n/locales/*.json → web/src/lib/i18n/dictionaries/*.json 동기화
// 단일 진실 공급원은 루트 i18n/locales/ (Go go:embed와 동일 소스)이며, 이 스크립트는 프론트엔드 빌드 산출물의 일치를 유지합니다.
// CI에서는 scripts/i18n-check.mjs로 양쪽의 일치를 검증합니다.
import { readdirSync, readFileSync, writeFileSync, mkdirSync } from "node:fs";
import { join, dirname } from "node:path";
import { fileURLToPath } from "node:url";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
const src = join(root, "i18n", "locales");
const dst = join(root, "web", "src", "lib", "i18n", "dictionaries");

mkdirSync(dst, { recursive: true });
for (const f of readdirSync(src)) {
  if (!f.endsWith(".json")) continue;
  const raw = readFileSync(join(src, f), "utf8");
  const flat = JSON.parse(raw); // 형식 검증
  // i18n-check.mjs가 바이트 단위 일치를 요구하므로 정렬하지 않고 그대로 복사한다.
  writeFileSync(join(dst, f), raw);
  console.log("synced", f, Object.keys(flat).length, "keys");
}
