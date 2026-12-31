import {
  AUTO_RELOAD_MAX_AGE_MS,
  BUILD_POLL_INTERVAL_MS,
  isChainPath,
  isChunkLoadFailure,
  isNextAssetUrl,
  isValidBuildId,
  normalizeBuildId,
  shouldAutoReload,
} from "./build-policy.ts";
import { RELOAD_COOLDOWN_MS, reloadOnce, resetReloadGuardForTest } from "./reload-guard.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("build ids are exactly 16 lowercase hex chars", () => {
  assert.equal(isValidBuildId("0123456789abcdef"), true);
  assert.equal(isValidBuildId("0123456789ABCDEF"), false);
  assert.equal(isValidBuildId("0123456789abcde"), false);
  assert.equal(isValidBuildId("0123456789abcdef0"), false);
  assert.equal(isValidBuildId(""), false);
  assert.equal(isValidBuildId(null), false);
});

test("a stale server answering HTML is not mistaken for a build id", () => {
  // 옛 handler는 /_artex-strike_build.txt에 index.html 전체를 돌려준다. 새 세대로 취급하면 안 된다.
  assert.equal(normalizeBuildId("<!DOCTYPE html><html></html>"), null);
  assert.equal(normalizeBuildId("  0123456789abcdef\n"), "0123456789abcdef");
  assert.equal(normalizeBuildId(undefined), null);
});

test("chunk failures are recognised across bundlers", () => {
  assert.equal(isChunkLoadFailure("ChunkLoadError: Loading chunk 812 failed."), true);
  assert.equal(isChunkLoadFailure("", "ChunkLoadError"), true);
  assert.equal(isChunkLoadFailure("Failed to fetch dynamically imported module: /_next/x.js"), true);
  assert.equal(isChunkLoadFailure("error loading dynamically imported module"), true);
  assert.equal(isChunkLoadFailure("Importing a module script failed."), true);
  assert.equal(isChunkLoadFailure("Unable to preload CSS for /_next/a.css"), true);
  assert.equal(isChunkLoadFailure("TypeError: x is not a function"), false);
  assert.equal(isChunkLoadFailure(""), false);
  assert.equal(isChunkLoadFailure(null), false);
});

test("only Next's own assets count as asset failures", () => {
  assert.equal(isNextAssetUrl("http://h/_next/static/chunks/a.js"), true);
  assert.equal(isNextAssetUrl("/_next/static/css/a.css"), true);
  assert.equal(isNextAssetUrl("/uploads/shot.png"), false);
  assert.equal(isNextAssetUrl(""), false);
  assert.equal(isNextAssetUrl(null), false);
});

test("chain path matching tolerates the trailing slash of static export", () => {
  assert.equal(isChainPath("/system/agents/chain"), true);
  assert.equal(isChainPath("/system/agents/chain/"), true);
  assert.equal(isChainPath("/system/agents"), false);
  assert.equal(isChainPath("/system/agents/chainx"), false);
  assert.equal(isChainPath(""), false);
  assert.equal(isChainPath(null), false);
});

test("auto reload is limited to fresh, clean chain pages", () => {
  const base = { pathname: "/system/agents/chain/", dirty: false, pageAgeMs: 1_000 };
  assert.equal(shouldAutoReload(base), true);
  assert.equal(shouldAutoReload({ ...base, dirty: true }), false);
  assert.equal(shouldAutoReload({ ...base, pathname: "/function/tasks/" }), false);
  assert.equal(shouldAutoReload({ ...base, pageAgeMs: AUTO_RELOAD_MAX_AGE_MS }), false);
  assert.equal(shouldAutoReload({ ...base, pageAgeMs: Number.NaN }), false);
});

test("poll interval is a minute and cooldown is longer than the auto window", () => {
  assert.equal(BUILD_POLL_INTERVAL_MS, 60_000);
  assert.equal(RELOAD_COOLDOWN_MS, 30_000);
  assert.ok(RELOAD_COOLDOWN_MS > AUTO_RELOAD_MAX_AGE_MS);
});

function fakeWindow({ storageFails = false } = {}) {
  const store = new Map();
  const timers = [];
  const state = { reloads: 0 };
  const sessionStorage = {
    getItem(key) {
      if (storageFails) throw new Error("blocked");
      return store.has(key) ? store.get(key) : null;
    },
    setItem(key, value) {
      if (storageFails) throw new Error("blocked");
      store.set(key, String(value));
    },
  };
  globalThis.window = {
    sessionStorage,
    setTimeout(fn) {
      timers.push(fn);
      return timers.length;
    },
    location: {
      reload() {
        state.reloads += 1;
      },
    },
  };
  const runTimers = () => {
    for (const fn of timers.splice(0)) fn();
  };
  return { state, timers, runTimers };
}

test("reloadOnce reloads at most once per cooldown window", () => {
  resetReloadGuardForTest();
  const { state, runTimers } = fakeWindow();
  assert.equal(reloadOnce(), true);
  // 쿨다운 중 두 번째 호출은 거부된다. 교체 배포 후 한꺼번에 새로 고치는 thundering herd를 막는다.
  assert.equal(reloadOnce(), false);
  runTimers();
  assert.equal(state.reloads, 1);
  assert.equal(reloadOnce(), false);
});

test("reloadOnce degrades to no auto-reload when sessionStorage is blocked", () => {
  resetReloadGuardForTest();
  const { state, runTimers } = fakeWindow({ storageFails: true });
  // 저장소를 쓸 수 없으면 로드 간 쿨다운도 없다. 자동 새로 고침은 "로드할 때마다 실패"를 무한 새로 고침으로 바꾸므로
  // 여기서는 반드시 false를 반환해 호출자가 배너만 띄우도록 물러나게 해야 한다.
  assert.equal(reloadOnce(), false);
  runTimers();
  assert.equal(state.reloads, 0);
});
