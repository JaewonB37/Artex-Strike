/**
 * 빌드 신원과 리소스 실패의 순수 판정 로직.
 *
 * `readEmbeddedBuildId()` 외에는 DOM / fetch를 건드리지 않아
 * `node --experimental-strip-types --test`로 바로 테스트하기 쉽다. 컴포넌트는 브라우저 이벤트를 넘겨주기만 한다.
 */

/** 서버가 주입하는 `<meta name="artex-strike-build">`와 `/_artex-strike_build.txt`가 모두 이 형태다. */
export const BUILD_ID_RE = /^[0-9a-f]{16}$/;
/** 열려 있는 페이지의 자체 점검 간격(페이지가 보일 때만 시간을 잰다). */
export const BUILD_POLL_INTERVAL_MS = 60_000;

/** 방금 연 페이지만 자동으로 새로 고친다. 사용자가 아직 조작을 시작하지 않은 구간이다. */
export const AUTO_RELOAD_MAX_AGE_MS = 15_000;

export const CHAIN_PATH = "/system/agents/chain";

export function isValidBuildId(value: unknown): value is string {
  return typeof value === "string" && BUILD_ID_RE.test(value);
}

/**
 * 서버가 준 원본 텍스트/속성을 올바른 신원으로 좁힌다.
 *
 * 엄격히 검증해야 한다. 옛 서버는 없는 경로(`/_artex-strike_build.txt` 포함)에 모두 HTML을 돌려주므로
 * trim만 하면 "새 세대"로 취급되어 모든 탭에 만료 배너가 영구히 붙는다.
 */
export function normalizeBuildId(raw: string | null | undefined): string | null {
  if (typeof raw !== "string") return null;
  const value = raw.trim();
  return isValidBuildId(value) ? value : null;
}

const CHUNK_FAILURE_RE =
  /ChunkLoadError|Loading chunk|error loading dynamically imported module|Failed to fetch dynamically imported module|Importing a module script failed|Unable to preload CSS/i;

/** Webpack의 ChunkLoadError와 Vite/ESM의 동적 import 실패는 모두 "리소스 세대 불일치" 계열로 본다. */
export function isChunkLoadFailure(message: string | null | undefined, name?: string | null): boolean {
  if (name === "ChunkLoadError") return true;
  return typeof message === "string" && message !== "" && CHUNK_FAILURE_RE.test(message);
}

/** Next 자체 산출물만 본다. 이미지나 사용자 업로드 등의 실패로 새로 고침을 일으키면 안 된다. */
export function isNextAssetUrl(url: string | null | undefined): boolean {
  return typeof url === "string" && url.includes("/_next/");
}

export function isChainPath(pathname: string | null | undefined): boolean {
  if (typeof pathname !== "string") return false;
  const normalized = pathname.replace(/\/+$/, "");
  return normalized === CHAIN_PATH || normalized.startsWith(`${CHAIN_PATH}/`);
}

/**
 * 이 페이지가 직접 로드한 프런트엔드 세대의 신원. 서버가 페이지에 meta를 주입한다. `next dev`나 옛 버전
 * 서버에는 없으며, null을 반환해 "판정 불가"를 나타낸다(세대에 기반한 자동 동작은 모두 꺼야 한다).
 * 이 모듈의 유일한 DOM 접근이며 나머지 함수는 모두 순수 함수다.
 */
export function readEmbeddedBuildId(): string | null {
  if (typeof document === "undefined") return null;
  const meta = document.querySelector<HTMLMetaElement>('meta[name="artex-strike-build"]');
  return normalizeBuildId(meta?.content);
}

/**
 * (안내만 하는 대신) 자동 새로 고침을 허용할지 여부.
 *
 * 제약은 "자동 새로 고침이 사용자 입력을 잃어서는 안 된다"에서 온다. 체인 페이지에서 저장하지 않은 초안이 없고 방금 연
 * (사용자가 아직 손대지 않은) 경우에만 자동으로 새로 고친다. 그 외에는 모두 배너만 띄우고 사용자가 누르게 한다.
 */
export function shouldAutoReload({
  pathname,
  dirty,
  pageAgeMs,
}: {
  pathname: string | null | undefined;
  dirty: boolean;
  pageAgeMs: number;
}): boolean {
  if (dirty) return false;
  if (!isChainPath(pathname)) return false;
  return Number.isFinite(pageAgeMs) && pageAgeMs >= 0 && pageAgeMs < AUTO_RELOAD_MAX_AGE_MS;
}
