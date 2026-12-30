import {
  effectiveWorkersLabel,
  formatResourceBytes,
  isResourcePlanActive,
  normalizeResourceManual,
  validateResourceThresholds,
} from "./resource-plan.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("formatResourceBytes 알 수 없음과 실제 용량을 구분", () => {
  assert.equal(formatResourceBytes(0), "—");
  assert.equal(formatResourceBytes(undefined), "—");
  assert.equal(formatResourceBytes(512 * 1024 ** 2), "512M");
  assert.equal(formatResourceBytes(1.5 * 1024 ** 3), "1.5G");
  assert.equal(formatResourceBytes(32 * 1024 ** 3), "32G");
});

test("isResourcePlanActive enabled=true일 때만 적용", () => {
  assert.equal(isResourcePlanActive(null), false);
  assert.equal(isResourcePlanActive({ enabled: false }), false);
  assert.equal(isResourcePlanActive({ enabled: true }), true);
});

test("validateResourceThresholds 경계와 대소 관계를 포함해 검증", () => {
  assert.equal(validateResourceThresholds(85, 95), null);
  assert.match(validateResourceThresholds(49, 95) ?? "", /50–95/);
  assert.match(validateResourceThresholds(85, 100) ?? "", /60–99/);
  assert.match(validateResourceThresholds(90, 90) ?? "", /보다 커야/);
  assert.match(validateResourceThresholds(90, 88) ?? "", /보다 커야/);
});

test("normalizeResourceManual 비우면 자동 계획을 따름", () => {
  assert.deepEqual(normalizeResourceManual({}).manual, {});
  assert.deepEqual(normalizeResourceManual({ workers: "", max_jobs: "  " }).manual, {});
});

test("normalizeResourceManual 유효한 재정의 항목을 정규화", () => {
  const ok = normalizeResourceManual({
    workers: "4",
    max_jobs: "6",
    scanner_scale: "0.5",
    gomemlimit_mb: "2048",
  });
  assert.equal(ok.error, undefined);
  assert.deepEqual(ok.manual, { workers: 4, max_jobs: 6, scanner_scale: 0.5, gomemlimit_mb: 2048 });
});

test("normalizeResourceManual 잘못된 값/범위 밖 값을 거부하고 반쪽 결과를 반환하지 않음", () => {
  const cases = [
    { input: { workers: "abc" }, pattern: /worker 재정의/ },
    { input: { workers: "0" }, pattern: /worker 재정의/ },
    { input: { max_jobs: "129" }, pattern: /잡 상한 재정의/ },
    { input: { scanner_scale: "1.5" }, pattern: /스캔 스케일 재정의/ },
    { input: { scanner_scale: "0" }, pattern: /스캔 스케일 재정의/ },
    { input: { gomemlimit_mb: "128" }, pattern: /GOMEMLIMIT/ },
  ];
  for (const c of cases) {
    const out = normalizeResourceManual(c.input);
    assert.ok(out.error, `expected error for ${JSON.stringify(c.input)}`);
    assert.match(out.error, c.pattern);
    assert.deepEqual(out.manual, {});
  }
});

test("effectiveWorkersLabel 명시적으로 적용된 값이 계획 권장값보다 우선", () => {
  assert.equal(effectiveWorkersLabel({ workers: 4 }, 3), "3");
  assert.equal(effectiveWorkersLabel({ workers: 4 }, 0), "4");
  assert.equal(effectiveWorkersLabel({ workers: 0 }, 0), "3");
  assert.equal(effectiveWorkersLabel(null, undefined), "3");
});
