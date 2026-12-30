"use client";

import * as React from "react";

import { ClockIcon, Loader2Icon, MoonIcon, RotateCcwIcon, SunIcon } from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { api } from "@/lib/api";
import { tfNow } from "@/lib/i18n/now";
import type { Settings } from "@/lib/types";
import { cn } from "@/lib/utils";

/** 피크/오프피크 요금 스케줄링 및 재시작 자동 복구 설정 카드. */
export function PeakValleyCard({ className }: { className?: string }) {
  const [enabled, setEnabled] = React.useState(false);
  const [peakStart, setPeakStart] = React.useState("22:00");
  const [peakEnd, setPeakEnd] = React.useState("06:00");
  const [peakTimezone, setPeakTimezone] = React.useState("");
  const [autoResume, setAutoResume] = React.useState(true);
  const [loading, setLoading] = React.useState(true);
  const [saving, setSaving] = React.useState(false);

  React.useEffect(() => {
    let alive = true;
    api
      .settings()
      .then((s) => {
        if (!alive) return;
        setEnabled(!!s.peak_valley_enabled);
        setPeakStart(s.peak_start ?? "22:00");
        setPeakEnd(s.peak_end ?? "06:00");
        setPeakTimezone(s.peak_timezone ?? "");
        setAutoResume(s.auto_resume_on_restart !== false);
      })
      .catch(() => {})
      .finally(() => {
        if (alive) setLoading(false);
      });
    return () => {
      alive = false;
    };
  }, []);

  async function save(patch: Partial<typeof api.setSettings extends (p: infer P) => any ? P : never>) {
    setSaving(true);
    try {
      const s = await api.setSettings(patch);
      setEnabled(!!s.peak_valley_enabled);
      setPeakStart(s.peak_start ?? "22:00");
      setPeakEnd(s.peak_end ?? "06:00");
      setPeakTimezone(s.peak_timezone ?? "");
      setAutoResume(s.auto_resume_on_restart !== false);
    } catch (e) {
      toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message }));
    } finally {
      setSaving(false);
    }
  }

  const summary = !enabled
    ? tfNow("sync.i015", "비활성")
    : tfNow("settings.i036", "피크 {peakstart}–{peakend}{peaktimezone}", {
        peakstart: peakStart,
        peakend: peakEnd,
        peaktimezone: peakTimezone ? ` (${peakTimezone})` : "",
      });

  return (
    <Card className={className}>
      <CardHeader>
        <CardTitle className="flex items-center gap-2 text-base">
          <ClockIcon className="size-4" /> {tfNow("settings.i456", "피크/오프피크 요금 및 자동 복구")}
          {!loading && (
            <Badge variant={enabled ? "secondary" : "outline"} className="ml-auto px-1.5 py-0 text-[10px]">
              {summary}
            </Badge>
          )}
        </CardTitle>
        <CardDescription className="text-xs">
          {tfNow("settings.i457", "실행 중인 모든 작업은 피크 기간 동안 자동으로 일시 중지되고(사용자의 일시 중지를 변경하지 않음) 최저 기간 동안 자동으로 재개됩니다. 다시 시작한 후 이전에 실행 중인 작업을 자동으로 재개합니다.")}
        </CardDescription>
      </CardHeader>
      <CardContent className="grid gap-4">
        {/* 피크/오프피크 스케줄링 스위치 */}
        <div className="flex items-center justify-between gap-3">
          <div className="grid gap-0.5">
            <Label htmlFor="pv-enabled" className="text-sm">
              {tfNow("settings.i037", "피크/비피크 가격 스케줄 활성화")}
            </Label>
            <p className="text-muted-foreground text-xs">
              {tfNow("settings.i458", "이 기능을 켜면 사용량이 많은 기간에는 작업이 자동으로 일시 중지되고 최저 기간에는 자동으로 재개됩니다. 수동 일시 중지에는 영향을 미치지 않습니다.")}
            </p>
          </div>
          <Switch
            id="pv-enabled"
            checked={enabled}
            onCheckedChange={(v) => void save({ peak_valley_enabled: v })}
            disabled={loading || saving}
          />
        </div>

        {/* 시간과 시간대 */}
        <div className={cn("grid gap-3 transition-opacity", !enabled && "pointer-events-none opacity-40")}>
          <div className="grid gap-3 sm:grid-cols-2">
            <div className="grid gap-1.5">
              <Label htmlFor="pv-start" className="flex items-center gap-1.5 text-xs">
                <SunIcon className="size-3 text-amber-500" /> {tfNow("settings.i459", "피크 시작")}
              </Label>
              <Input
                id="pv-start"
                type="time"
                value={peakStart}
                onChange={(e) => setPeakStart(e.target.value)}
                disabled={loading || !enabled}
                className="w-full font-mono text-sm"
              />
            </div>
            <div className="grid gap-1.5">
              <Label htmlFor="pv-end" className="flex items-center gap-1.5 text-xs">
                <MoonIcon className="size-3 text-sky-500" /> {tfNow("settings.i460", "피크 종료")}
              </Label>
              <Input
                id="pv-end"
                type="time"
                value={peakEnd}
                onChange={(e) => setPeakEnd(e.target.value)}
                disabled={loading || !enabled}
                className="w-full font-mono text-sm"
              />
            </div>
          </div>
          <div className="grid gap-1.5">
            <Label htmlFor="pv-tz" className="text-xs">
              {tfNow("settings.i038", "시간대(IANA 이름; 비우면 시스템)")}
            </Label>
            <Input
              id="pv-tz"
              value={peakTimezone}
              onChange={(e) => setPeakTimezone(e.target.value)}
              placeholder="Asia/Seoul"
              disabled={loading || !enabled}
              className="w-full font-mono text-sm"
            />
          </div>
          <Button
            size="sm"
            variant="outline"
            className="w-fit"
            disabled={loading || saving || !enabled}
            onClick={() => void save({ peak_start: peakStart, peak_end: peakEnd, peak_timezone: peakTimezone })}
          >
            {saving ? <Loader2Icon className="animate-spin" /> : null} {tfNow("settings.i461", "시간 설정 저장")}
          </Button>
        </div>

        {/* 재시작 자동 복구 */}
        <div className="flex items-center justify-between gap-3 border-t pt-3">
          <div className="grid gap-0.5">
            <Label htmlFor="pv-resume" className="flex items-center gap-1.5 text-sm">
              <RotateCcwIcon className="size-3.5" /> {tfNow("settings.i329", "재시작 후 작업 자동 재개")}
            </Label>
            <p className="text-muted-foreground text-xs">
              {tfNow("settings.i330", "서비스 재시작 후 이전에 실행 중이던(수동 일시 정지 아닌) 작업이 자동으로 계속됩니다.")}
            </p>
          </div>
          <Switch
            id="pv-resume"
            checked={autoResume}
            onCheckedChange={(v) => void save({ auto_resume_on_restart: v })}
            disabled={loading || saving}
          />
        </div>
      </CardContent>
    </Card>
  );
}
