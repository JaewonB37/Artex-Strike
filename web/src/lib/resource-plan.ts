import { tfNow } from "./i18n/now.ts";

import type { ResourceManual, ResourcePlan } from "./types";

/** 바이트 수를 읽기 쉬운 크기로 바꾼다. 0/음수/누락은 "—"로 표시한다(탐지 실패 시 0GB로 오해하게 하지 않음). */
export function formatResourceBytes(v?: number | null): string {
  if (!v || v <= 0) return "—";
  const g = 1024 ** 3;
  if (v >= g) {
    const n = v / g;
    return `${n >= 10 ? Math.round(n) : Math.round(n * 10) / 10}G`;
  }
  const m = v / 1024 ** 2;
  return `${Math.max(1, Math.round(m))}M`;
}

/** 계획이 실제로 적용 중인지 여부. 옛 백엔드/미초기화는 false로 처리한다. */
export function isResourcePlanActive(plan?: ResourcePlan | null): boolean {
  return !!plan?.enabled;
}

/** 두 임계값을 검증한다. 오류 문구를 반환하며 올바르면 null을 반환한다. */
export function validateResourceThresholds(high: number, critical: number): string | null {
  if (!Number.isInteger(high) || high < 50 || high > 95) return tfNow("lib.i016", "스로틀 임계값은 50–95여야 합니다");
  if (!Number.isInteger(critical) || critical < 60 || critical > 99)
    return tfNow("lib.i017", "일시 중지 임계값은 60–99여야 합니다");
  if (critical <= high) return tfNow("lib.i018", "일시 중지 임계값이 스로틀 임계값보다 커야 합니다(critical > high)");
  return null;
}

type ManualField = keyof ResourceManual;
type ManualInput = Record<string, string>;

const MANUAL_INT_FIELDS: Record<string, { key: ManualField; lo: number; hi: number; label: string }> = {
  workers: { key: "workers", lo: 1, hi: 64, label: tfNow("settings.i061", "worker 재정의") },
  max_jobs: { key: "max_jobs", lo: 1, hi: 128, label: tfNow("settings.i062", "잡 상한 재정의") },
  job_max_per_task: { key: "job_max_per_task", lo: 1, hi: 32, label: tfNow("lib.i019", "작업당 잡 상한 재정의") },
  job_memory_mb: { key: "job_memory_mb", lo: 128, hi: 131072, label: tfNow("lib.i020", "잡별 메모리 재정의") },
  job_cpu_percent: { key: "job_cpu_percent", lo: 10, hi: 6400, label: tfNow("lib.i021", "잡별 CPU 재정의") },
  gomemlimit_mb: { key: "gomemlimit_mb", lo: 256, hi: 262144, label: tfNow("lib.i022", "GOMEMLIMIT 재정의") },
  gomaxprocs: { key: "gomaxprocs", lo: 1, hi: 256, label: tfNow("lib.i023", "GOMAXPROCS 재정의") },
  cracker_workload: { key: "cracker_workload", lo: 1, hi: 3, label: tfNow("lib.i024", "크래킹 부하 재정의") },
  cracker_runtime_s: { key: "cracker_runtime_s", lo: 60, hi: 86400, label: tfNow("lib.i025", "크래킹 시간 재정의") },
};

/**
 * 폼의 문자열 재정의 항목을 ResourceManual로 정규화한다.
 * 비움 = 재정의하지 않음. 숫자가 아니거나 범위를 벗어나면 error를 반환하고 잘못된 값을 백엔드에 보내지 않는다.
 */
export function normalizeResourceManual(input: ManualInput): { manual: ResourceManual; error?: string } {
  const manual: ResourceManual = {};
  for (const [name, raw] of Object.entries(input)) {
    if (name === "scanner_scale") {
      if (!raw.trim()) continue;
      const n = Number(raw);
      if (!Number.isFinite(n) || n < 0.1 || n > 1) {
        return { manual: {}, error: tfNow("lib.i026", "스캔 스케일 재정의는 0.1–1이어야 합니다(비우면 자동 계획 따름)") };
      }
      manual.scanner_scale = n;
      continue;
    }
    const field = MANUAL_INT_FIELDS[name];
    if (!field) continue;
    if (!raw.trim()) continue;
    const n = Number(raw);
    if (!Number.isInteger(n) || n < field.lo || n > field.hi) {
      return {
        manual: {},
        error: tfNow("lib.i027", "{label}은(는) {lo}–{hi}의 정수여야 합니다(비우면 자동 계획 따름)", {
          label: field.label,
          lo: field.lo,
          hi: field.hi,
        }),
      };
    }
    (manual as Record<string, number>)[field.key] = n;
  }
  return { manual };
}

/** 계획에서 실제로 적용될 worker 수: 명시적 설정 우선, 그다음 계획, 마지막으로 기본값 3. */
export function effectiveWorkersLabel(plan?: ResourcePlan | null, effectiveWorkers?: number): string {
  if (effectiveWorkers && effectiveWorkers > 0) return String(effectiveWorkers);
  if (plan?.workers && plan.workers > 0) return String(plan.workers);
  return "3";
}
