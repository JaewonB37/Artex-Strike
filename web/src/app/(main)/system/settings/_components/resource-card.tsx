"use client";

import * as React from "react";

import { ActivityIcon, Loader2Icon, RefreshCwIcon, ServerIcon, TriangleAlertIcon } from "lucide-react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { api } from "@/lib/api";
import { tfNow } from "@/lib/i18n/now";
import {
  effectiveWorkersLabel,
  formatResourceBytes,
  normalizeResourceManual,
  validateResourceThresholds,
} from "@/lib/resource-plan";
import type { ResourceStatus } from "@/lib/types";

function planBadgeLabel(plan?: ResourceStatus["plan"] | null): string {
  if (!plan) return "";
  if (!plan.enabled) return tfNow("settings.i039", "표시 전용(미활성)");
  return plan.mode === "manual" ? tfNow("settings.i040", "수동 재정의 적용 중") : tfNow("settings.i041", "자동 계획 적용 중");
}

/** 리소스 자동 적응 설정 카드: 용량/계획/근거 + 자동/수동 + 임계값 + 수동 재정의. */
export function ResourceCard({ className }: { className?: string }) {
  const [status, setStatus] = React.useState<ResourceStatus | null>(null);
  const [loading, setLoading] = React.useState(true);
  const [loadError, setLoadError] = React.useState<string | null>(null);
  const [busy, setBusy] = React.useState<"save" | "retune" | "concurrency" | null>(null);

  const [autoTune, setAutoTune] = React.useState(false);
  const [mode, setMode] = React.useState<"auto" | "manual">("auto");
  const [high, setHigh] = React.useState("85");
  const [critical, setCritical] = React.useState("95");
  const [autoPause, setAutoPause] = React.useState(true);
  const [manualWorkers, setManualWorkers] = React.useState("");
  const [manualMaxJobs, setManualMaxJobs] = React.useState("");
  const [manualScale, setManualScale] = React.useState("");
  const [manualGoMem, setManualGoMem] = React.useState("");

  const applyStatus = React.useCallback((r: ResourceStatus) => {
    // 이전 백엔드/데모 모드는 {}를 반환할 수 있다. 필드가 없으면 「준비되지 않음」으로 표시하여 페이지 전체가 깨지지 않게 한다.
    if (!r?.settings || !r.plan || !r.capacity) {
      setStatus(null);
      return;
    }
    setStatus(r);
    setAutoTune(!!r.settings.auto_tune);
    setMode(r.settings.mode === "manual" ? "manual" : "auto");
    setHigh(String(r.settings.threshold_high ?? 85));
    setCritical(String(r.settings.threshold_critical ?? 95));
    setAutoPause(!!r.settings.auto_pause_scans);
    const m = r.settings.manual ?? {};
    setManualWorkers(m.workers ? String(m.workers) : "");
    setManualMaxJobs(m.max_jobs ? String(m.max_jobs) : "");
    setManualScale(m.scanner_scale ? String(m.scanner_scale) : "");
    setManualGoMem(m.gomemlimit_mb ? String(m.gomemlimit_mb) : "");
  }, []);

  const load = React.useCallback(() => {
    setLoading(true);
    setLoadError(null);
    api
      .resourceStatus()
      .then(applyStatus)
      .catch((e) => setLoadError((e as Error).message))
      .finally(() => setLoading(false));
  }, [applyStatus]);

  React.useEffect(() => {
    load();
  }, [load]);

  const save = () => {
    const highN = Number(high);
    const criticalN = Number(critical);
    const err = validateResourceThresholds(highN, criticalN);
    if (err) {
      toast.error(err);
      return;
    }
    const { manual, error } = normalizeResourceManual({
      workers: manualWorkers,
      max_jobs: manualMaxJobs,
      scanner_scale: manualScale,
      gomemlimit_mb: manualGoMem,
    });
    if (error) {
      toast.error(error);
      return;
    }
    setBusy("save");
    api
      .updateResource({
        auto_tune: autoTune,
        mode,
        threshold_high: highN,
        threshold_critical: criticalN,
        auto_pause_scans: autoPause,
        manual,
      })
      .then((r) => {
        applyStatus(r);
        toast.success(tfNow("settings.i042", "리소스 설정 저장 및 계획 재적용"));
      })
      .catch((e) => toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message })))
      .finally(() => setBusy(null));
  };

  const retune = () => {
    setBusy("retune");
    api
      .retuneResource()
      .then((r) => {
        applyStatus(r);
        toast.success(tfNow("settings.i043", "용량 재탐지 및 계획 적용됨"));
      })
      .catch((e) => toast.error(tfNow("settings.i044", "재탐지 실패: {message}", { message: (e as Error).message })))
      .finally(() => setBusy(null));
  };

  // 작업 동시 실행 상한에는 독립 스위치가 있다. 권장값만 제시하고 눌러야 기록한다(명시적 설정을 조용히 바꾸지 않음).
  const applyTaskConcurrency = () => {
    const limit = status?.plan?.task_concurrency ?? 0;
    if (limit <= 0) return;
    setBusy("concurrency");
    api
      .setSettings({ task_concurrency_enabled: true, task_concurrency_limit: limit })
      .then(() => {
        toast.success(tfNow("settings.i045", "작업 동시 상한 활성화: {limit}", { limit: limit }));
        load();
      })
      .catch((e) => toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message })))
      .finally(() => setBusy(null));
  };

  const plan = status?.plan;
  const capacity = status?.capacity;
  const effective = status?.effective;
  const disabled = loading || busy !== null;

  return (
    <Card className={className}>
      <CardHeader>
        <CardTitle className="flex items-center gap-2 text-base">
          <ServerIcon className="size-4" />
          {tfNow("settings.i462", "리소스 적응")}
          {plan ? (
            <span className="ml-1 inline-flex items-center gap-1 rounded-full border px-2 py-0.5 font-normal text-muted-foreground text-xs">
              <ActivityIcon className="size-3" />
              {planBadgeLabel(plan)}
            </span>
          ) : null}
        </CardTitle>
        <CardDescription>
          {tfNow("settings.i463", "시작 시 호스트 및 컨테이너 할당량(컨테이너 내의 cgroup 할당량이 우선함)을 감지하고 이를 기반으로 워커 수, 백그라운드 작업 동시성, 스캔 속도, 크래킹 로드 및 Go 힙 제한을 추론합니다.")}<b>{tfNow("tasks.i399", "기본 꺼짐")}</b>{tfNow("settings.i464", ": 활성화되지 않은 경우 워커는 작업에 대한 제한이나 스캔 크기 조정 없이 기존 설정/기본값 3으로 유지됩니다. 구성된 명시적 워커는 항상 일정보다 우선 적용됩니다.")}
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-1 flex-col gap-4">
        {loadError && !plan ? (
          <div className="flex items-center gap-2 text-destructive text-sm">
            <TriangleAlertIcon className="size-4" />
            {tfNow("settings.i465", "리소스 상태 읽기 실패:")}{loadError}
            <Button variant="outline" size="sm" onClick={load}>
              {tfNow("common.retry", "재시도")}
            </Button>
          </div>
        ) : null}

        {capacity && plan ? (
          <>
            <div className="rounded-lg border bg-muted/30 p-3 text-sm">
              <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
                <span className="font-medium">CPU {capacity.cpu_cores} {tfNow("settings.i466", "코어")}</span>
                <span className="text-muted-foreground">{tfNow("shell.status.mem", "메모리")} {formatResourceBytes(capacity.mem_total)}</span>
                <span className="text-muted-foreground">{tfNow("he.available", "사용 가능")} {formatResourceBytes(capacity.mem_available)}</span>
                <span className="text-muted-foreground">
                  {tfNow("settings.i467", "디스크 여유")} {formatResourceBytes(capacity.disk_free)} / {formatResourceBytes(capacity.disk_total)}
                </span>
                <span className="text-muted-foreground">{tfNow("settings.i468", "부하")} {capacity.load1.toFixed(2)}</span>
                <span className="text-muted-foreground">
                  {capacity.cgroup_v2 ? "cgroup v2" : tfNow("settings.i046", "cgroup v1/없음")}
                  {capacity.in_container ? tfNow("settings.i047", " · 컨테이너 내부") : ""}
                </span>
              </div>
              <p className="mt-1 text-muted-foreground text-xs">
                {tfNow("settings.i469", "근거:")}
                {capacity.mem_from_cgroup
                  ? tfNow("settings.i048", "메모리는 cgroup 상한")
                  : tfNow("settings.i049", "메모리는 호스트 /proc/meminfo")}
                {capacity.cpu_from_cgroup
                  ? tfNow("settings.i050", " · CPU는 cgroup 쿼터")
                  : tfNow("settings.i051", " · CPU는 호스트 코어 수")}
              </p>
              {capacity.warnings?.length ? (
                <p className="mt-2 text-amber-600 text-xs dark:text-amber-400">{capacity.warnings.join("；")}</p>
              ) : null}
            </div>

            <div className="grid gap-x-4 gap-y-1 text-sm sm:grid-cols-2 lg:grid-cols-3">
              <span>
                {tfNow("settings.i470", "워커 동시성 권장")} <b className="font-mono">{plan.workers}</b> {tfNow("settings.i471", "/ 적용")}{" "}
                <b className="font-mono">{effectiveWorkersLabel(plan, effective?.workers)}</b>
              </span>
              <span>
                {tfNow("settings.i472", "작업 동시 실행 권장")} <b className="font-mono">{plan.task_concurrency}</b>
              </span>
              <span>
                {tfNow("settings.i473", "백그라운드 작업 상한")}{" "}
                <b className="font-mono">
                  {plan.max_jobs > 0
                    ? tfNow("settings.i052", "{maxJobs}(작업당 {jobMaxPerTask})", {
                        maxJobs: plan.max_jobs,
                        jobMaxPerTask: plan.job_max_per_task,
                      })
                    : tfNow("settings.i053", "무제한")}
                </b>
              </span>
              <span>
                {tfNow("settings.i474", "작업당 메모리 권장")} <b className="font-mono">{plan.job_memory_mb}MB</b>
              </span>
              <span>
                {tfNow("settings.i475", "작업당 CPU 권장")} <b className="font-mono">{plan.job_cpu_percent}%</b>
              </span>
              <span>
                {tfNow("settings.i476", "작업 최장 실행")} <b className="font-mono">{Math.round(plan.job_runtime_s / 60)} {tfNow("settings.i477", "분")}</b>
              </span>
              <span>
                {tfNow("settings.i478", "스캔 속도 배율")} <b className="font-mono">{plan.scanner_scale.toFixed(2)}×</b>
              </span>
              <span>
                GOMEMLIMIT{" "}
                <b className="font-mono">
                  {plan.gomemlimit_mb > 0 ? `${plan.gomemlimit_mb}MB` : tfNow("settings.i054", "미설정")}
                </b>
              </span>
              <span>
                GOMAXPROCS{" "}
                <b className="font-mono">{plan.gomaxprocs > 0 ? plan.gomaxprocs : tfNow("tasks.i144", "런타임 기본값")}</b>
              </span>
              <span>
                {tfNow("settings.i479", "크랙 부하")}{" "}
                <b className="font-mono">
                  {plan.cracker_workload > 0
                    ? tfNow("settings.i055", "-w {crackerWorkload} / {crackerRuntimeS}분", {
                        crackerWorkload: plan.cracker_workload,
                        crackerRuntimeS: Math.round(plan.cracker_runtime_s / 60),
                      })
                    : "—"}
                </b>
              </span>
            </div>
            {plan.reasons?.length ? (
              <p className="text-muted-foreground text-xs">{tfNow("settings.i480", "산출 근거:")}{plan.reasons.join("；")}</p>
            ) : null}

            <div className="flex flex-wrap items-center gap-4">
              <div className="flex items-center gap-2">
                <Switch id="resource-auto" checked={autoTune} disabled={disabled} onCheckedChange={setAutoTune} />
                <Label htmlFor="resource-auto" className="text-sm">
                  {tfNow("settings.i481", "자동 튜닝 활성화")}
                </Label>
              </div>
              <Select
                value={mode}
                onValueChange={(v) => setMode(v === "manual" ? "manual" : "auto")}
                disabled={disabled || !autoTune}
              >
                <SelectTrigger className="w-48">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="auto">{tfNow("settings.i056", "자동(용량에서 도출)")}</SelectItem>
                  <SelectItem value="manual">{tfNow("settings.i057", "수동(수동 재정의만)")}</SelectItem>
                </SelectContent>
              </Select>
              <div className="flex items-center gap-2">
                <Switch
                  id="resource-autopause"
                  checked={autoPause}
                  disabled={disabled}
                  onCheckedChange={setAutoPause}
                />
                <Label htmlFor="resource-autopause" className="text-sm">
                  {tfNow("settings.i482", "중요한 경우 검사/크래킹 일시 중지(예약됨, 현재는 저장만 됨)")}
                </Label>
              </div>
            </div>

            <div className="space-y-3">
              <div className="grid gap-3 sm:grid-cols-2">
                <label htmlFor="resource-high" className="flex flex-col gap-1 text-sm">
                  <span>{tfNow("settings.i058", "스로틀 임계값(%)")}</span>
                  <Input
                    id="resource-high"
                    type="number"
                    min={50}
                    max={95}
                    className="w-full font-mono text-sm"
                    value={high}
                    disabled={disabled}
                    onChange={(e) => setHigh(e.target.value)}
                  />
                </label>
                <label htmlFor="resource-critical" className="flex flex-col gap-1 text-sm">
                  <span>{tfNow("settings.i059", "일시 중지 임계값(%)")}</span>
                  <Input
                    id="resource-critical"
                    type="number"
                    min={60}
                    max={99}
                    className="w-full font-mono text-sm"
                    value={critical}
                    disabled={disabled}
                    onChange={(e) => setCritical(e.target.value)}
                  />
                </label>
              </div>
              <div className="space-y-2 border-t pt-3">
                <p className="font-medium text-muted-foreground text-xs">
                  {tfNow("settings.i060", "수동 재정의(비우면 자동 계획 따름)")}
                </p>
                <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
                  <label htmlFor="resource-manual-workers" className="flex flex-col gap-1 text-sm">
                    <span>{tfNow("settings.i061", "worker 재정의")}</span>
                    <Input
                      id="resource-manual-workers"
                      type="number"
                      min={1}
                      className="w-full font-mono text-sm"
                      placeholder={String(plan.workers)}
                      value={manualWorkers}
                      disabled={disabled}
                      onChange={(e) => setManualWorkers(e.target.value)}
                    />
                  </label>
                  <label htmlFor="resource-manual-maxjobs" className="flex flex-col gap-1 text-sm">
                    <span>{tfNow("settings.i062", "잡 상한 재정의")}</span>
                    <Input
                      id="resource-manual-maxjobs"
                      type="number"
                      min={1}
                      className="w-full font-mono text-sm"
                      placeholder={String(plan.max_jobs || 1)}
                      value={manualMaxJobs}
                      disabled={disabled}
                      onChange={(e) => setManualMaxJobs(e.target.value)}
                    />
                  </label>
                  <label htmlFor="resource-manual-scale" className="flex flex-col gap-1 text-sm">
                    <span>{tfNow("settings.i063", "스캔 스케일 재정의")}</span>
                    <Input
                      id="resource-manual-scale"
                      type="number"
                      min={0.1}
                      max={1}
                      step={0.05}
                      className="w-full font-mono text-sm"
                      placeholder={plan.scanner_scale.toFixed(2)}
                      value={manualScale}
                      disabled={disabled}
                      onChange={(e) => setManualScale(e.target.value)}
                    />
                  </label>
                  <label htmlFor="resource-manual-gomem" className="flex flex-col gap-1 text-sm">
                    <span>GOMEMLIMIT（MB）</span>
                    <Input
                      id="resource-manual-gomem"
                      type="number"
                      min={256}
                      className="w-full font-mono text-sm"
                      placeholder={String(plan.gomemlimit_mb || 512)}
                      value={manualGoMem}
                      disabled={disabled}
                      onChange={(e) => setManualGoMem(e.target.value)}
                    />
                  </label>
                </div>
                <p className="text-muted-foreground text-xs">
                  {tfNow("settings.i483", "워커를 수동으로 채우면 \"작업 동시성\" 설정도 기록됩니다(명시적 구성이 예약보다 우선합니다). 다른 재정의는 일정에만 영향을 줍니다. 임계값과 \"중요한 일시 중지\"는 현재 저장만 되며 작업은 적극적으로 일시 중지되지 않습니다.")}
                </p>
              </div>
            </div>

            <div className="flex flex-wrap items-center gap-2">
              <Button onClick={save} disabled={disabled}>
                {busy === "save" ? <Loader2Icon className="size-4 animate-spin" /> : null}
                {tfNow("settings.i484", "저장 후 적용")}
              </Button>
              <Button variant="outline" onClick={retune} disabled={disabled}>
                {busy === "retune" ? (
                  <Loader2Icon className="size-4 animate-spin" />
                ) : (
                  <RefreshCwIcon className="size-4" />
                )}
                {tfNow("settings.i485", "재탐지")}
              </Button>
              <Button variant="outline" onClick={applyTaskConcurrency} disabled={disabled || !plan.task_concurrency}>
                {tfNow("settings.i486", "권장 작업 동시 실행 적용(")}{plan.task_concurrency}）
              </Button>
              <span className="text-muted-foreground text-xs">
                {tfNow("settings.i487", "워커/작업 동시성은 나중에 시작된 작업에 적용됩니다. 실행 중인 작업은 영향을 받지 않으며 일정은 매시간 자동으로 다시 계산됩니다.")}
              </span>
            </div>
          </>
        ) : (
          <p className="text-muted-foreground text-sm">
            {loading
              ? tfNow("settings.i064", "리소스 상태 읽는 중…")
              : tfNow("settings.i065", "리소스 상태를 아직 읽지 못함(서버 미준비 또는 시작 중).")}
          </p>
        )}
      </CardContent>
    </Card>
  );
}
