"use client";

import * as React from "react";

import { AlertTriangleIcon, Loader2Icon, ShieldCheckIcon, TimerResetIcon } from "lucide-react";
import { toast } from "sonner";

import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { api } from "@/lib/api";
import { tfNow } from "@/lib/i18n/now";
import type { TrafficRetentionResult, TrafficRetentionStatus } from "@/lib/types";

function fmt(n: number) {
  return n.toLocaleString("zh-CN");
}

function cutoffText(ts: number) {
  if (!ts) return tfNow("traffic.i047", "비활성");
  const d = new Date(ts * 1000);
  return Number.isNaN(d.getTime()) ? "—" : d.toLocaleString("zh-CN");
}

export function TrafficRetentionDialog({
  open,
  onOpenChange,
  onChanged,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onChanged: () => void;
}) {
  const [status, setStatus] = React.useState<TrafficRetentionStatus | null>(null);
  const [days, setDays] = React.useState("0");
  const [loading, setLoading] = React.useState(false);
  const [saving, setSaving] = React.useState(false);
  const [previewing, setPreviewing] = React.useState(false);
  const [running, setRunning] = React.useState(false);
  const [result, setResult] = React.useState<TrafficRetentionResult | null>(null);
  const [confirmOpen, setConfirmOpen] = React.useState(false);

  const load = React.useCallback(async () => {
    setLoading(true);
    try {
      const s = await api.trafficRetention();
      setStatus(s);
      setDays(String(s.days ?? 0));
    } catch (e) {
      toast.error(tfNow("traffic.i048", "보존 정책 읽기 실패: {message}", { message: (e as Error).message }));
    } finally {
      setLoading(false);
    }
  }, []);

  React.useEffect(() => {
    if (!open) return;
    setResult(null);
    void load();
  }, [open, load]);

  async function saveDays(): Promise<boolean> {
    const n = Number(days);
    if (!Number.isInteger(n) || n < 0 || n > 3650) {
      toast.error(tfNow("traffic.i049", "보존 일수는 0-3650의 정수(0=끄기)"));
      return false;
    }
    setSaving(true);
    try {
      await api.setSettings({ traffic_retention_days: n });
      const s = await api.trafficRetention();
      setStatus(s);
      toast.success(
        n > 0
          ? tfNow("traffic.i050", "활성화됨: 참조되지 않은 트래픽을 {n}일 보존", { n: n })
          : tfNow("traffic.i051", "자동 정리 비활성화됨"),
      );
      return true;
    } catch (e) {
      toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message }));
      return false;
    } finally {
      setSaving(false);
    }
  }

  async function preview() {
    if (!(await saveDays())) return;
    setPreviewing(true);
    try {
      const r = await api.trafficRetentionRun(true);
      setResult(r);
      toast.success(tfNow("traffic.i052", "미리보기: 약 {deletable}개 정리 예정", { deletable: fmt(r.deletable ?? 0) }));
    } catch (e) {
      toast.error(tfNow("ag.i032", "미리보기 실패: {message}", { message: (e as Error).message }));
    } finally {
      setPreviewing(false);
    }
  }

  async function execute() {
    if (!(await saveDays())) return;
    setConfirmOpen(false);
    setRunning(true);
    try {
      const r = await api.trafficRetentionRun(false);
      setResult(r);
      toast.success(tfNow("traffic.i053", "{deleted}개 미참조 트래픽 정리됨", { deleted: fmt(r.deleted ?? 0) }));
      onChanged();
      await load();
    } catch (e) {
      toast.error(tfNow("traffic.i054", "정리 실패: {message}", { message: (e as Error).message }));
    } finally {
      setRunning(false);
    }
  }

  const enabled = status?.enabled ?? false;
  const deletable = result?.deletable ?? status?.deletable ?? 0;
  const protectedCount = result?.protected ?? status?.protected ?? 0;

  return (
    <>
      <Dialog open={open} onOpenChange={onOpenChange}>
        <DialogContent className="sm:max-w-[560px]">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <TimerResetIcon className="size-4 text-primary" /> {tfNow("traffic.i089", "트래픽 보존 정책")}
              <Badge variant={enabled ? "secondary" : "outline"}>
                {enabled ? tfNow("llm.poolOn", "켜짐") : tfNow("common.off", "꺼짐")}
              </Badge>
            </DialogTitle>
            <DialogDescription>
              {tfNow("traffic.i090", "보존 기간을 초과하고 취약점 증거/회귀 사양/탐색 그래프에서 참조되지 않는 트래픽만 정리됩니다. 보호된 트래픽은 절대 삭제되지 않습니다.")}
            </DialogDescription>
          </DialogHeader>

          <div className="flex flex-col gap-4 text-sm">
            <div className="rounded-lg border bg-muted/30 p-3 text-xs text-muted-foreground">
              <div className="flex items-center gap-2 font-medium text-foreground">
                <ShieldCheckIcon className="size-3.5 text-emerald-500" /> {tfNow("traffic.i091", "보호 세트 페일클로즈")}
              </div>
              <p className="mt-1.5">
                {tfNow("traffic.i092", "정리하기 전에 증거 스냅샷을 읽고, 회귀를 찾고, PostgreSQL에서 타임라인 및 탐색 그래프 참조를 찾습니다. 판독에 실패하면 현재 라운드가 직접 중단되고 보호 세트가 비어 있을 때 실수로 삭제되지 않습니다.")}
              </p>
            </div>

            <div className="grid gap-3 sm:grid-cols-[1fr_auto] sm:items-end">
              <label className="flex flex-col gap-1.5">
                <span className="text-muted-foreground text-xs">
                  {tfNow("traffic.i055", "보존 일수(0=끄기, 최대 3650)")}
                </span>
                <Input
                  type="number"
                  min={0}
                  max={3650}
                  value={days}
                  onChange={(e) => setDays(e.target.value)}
                  placeholder="30"
                  disabled={loading || saving}
                />
              </label>
              <Button variant="outline" onClick={() => void saveDays()} disabled={loading || saving}>
                {saving ? <Loader2Icon className="animate-spin" /> : null} {tfNow("traffic.i093", "정책 저장")}
              </Button>
            </div>

            <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
              {[
                [tfNow("traffic.i056", "총 트래픽"), status?.total ?? 0],
                [tfNow("traffic.i057", "후보"), status?.candidates ?? 0],
                [tfNow("traffic.i058", "보호됨"), protectedCount],
                [tfNow("traffic.i059", "정리 가능"), deletable],
              ].map(([label, value]) => (
                <div key={String(label)} className="rounded-md border p-2.5">
                  <div className="text-muted-foreground text-[11px]">{label}</div>
                  <div className="mt-0.5 font-semibold tabular-nums">{fmt(Number(value))}</div>
                </div>
              ))}
            </div>

            <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-muted-foreground text-xs">
              <span>{tfNow("traffic.i094", "기준 시각:")}{cutoffText(result?.cutoff || status?.cutoff || 0)}</span>
              {result?.dry_run ? <Badge variant="outline">{tfNow("traffic.i060", "dry-run 미리보기")}</Badge> : null}
              {result?.deleted != null ? <span>{tfNow("traffic.i095", "이번 삭제")} {fmt(result.deleted)} {tfNow("traffic.totalUnit", "건")}</span> : null}
              {result?.legacy_dirs ? <span>{tfNow("traffic.i096", "구 디렉터리 정리")} {fmt(result.legacy_dirs)} {tfNow("tasks.i716", "개")}</span> : null}
            </div>

            {enabled && deletable > 0 ? (
              <div className="flex items-start gap-2 rounded-md border border-amber-500/40 bg-amber-500/10 p-3 text-xs">
                <AlertTriangleIcon className="mt-0.5 size-3.5 shrink-0 text-amber-600" />
                <span>
                  {tfNow("traffic.i097", "실행 후 SQLite 인덱스 행, 본문, FTS 및 재활용 가능한 blob이 삭제되고 디스크가 해제됩니다. 이 작업은 취소할 수 없습니다. 후보자 수와 보호 수를 확인하려면 먼저 \"미리보기\"를 클릭하는 것이 좋습니다.")}
                </span>
              </div>
            ) : null}
          </div>

          <DialogFooter className="gap-2">
            <Button variant="outline" onClick={() => void preview()} disabled={loading || previewing || saving}>
              {previewing ? <Loader2Icon className="animate-spin" /> : null} {tfNow("traffic.i087", "미리보기")}
            </Button>
            <Button
              variant="destructive"
              onClick={() => setConfirmOpen(true)}
              disabled={loading || running || saving || !enabled || deletable <= 0}
            >
              {running ? <Loader2Icon className="animate-spin" /> : null} {tfNow("traffic.i098", "정리 실행")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <AlertDialog open={confirmOpen} onOpenChange={setConfirmOpen}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{tfNow("traffic.i061", "되돌릴 수 없는 트래픽 정리를 실행할까요?")}</AlertDialogTitle>
            <AlertDialogDescription>
              {tfNow("traffic.i099", "삭제:")} {fmt(deletable)} {tfNow("traffic.i100", "건(")} {days} {tfNow("traffic.i101", "일 및 인용되지 않은 트래픽. 보호됨")} {fmt(protectedCount)} {tfNow("traffic.i102", "바는 삭제되지 않습니다. 삭제한 내용은 복원할 수 없지만 취약점에 바인딩된 증거의 스냅샷은 유지됩니다.")}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{tfNow("common.cancel", "취소")}</AlertDialogCancel>
            <AlertDialogAction onClick={() => void execute()}>{tfNow("traffic.i062", "정리 확인")}</AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  );
}
