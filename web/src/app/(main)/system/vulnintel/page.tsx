"use client";

import * as React from "react";

import {
  ActivityIcon,
  DatabaseIcon,
  FolderGitIcon,
  Loader2Icon,
  PlugZapIcon,
  RefreshCwIcon,
  SaveIcon,
  ShieldAlertIcon,
  SquareIcon,
  TriangleAlertIcon,
} from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { api } from "@/lib/api";
import { useT } from "@/lib/i18n/i18n-provider";
import { tfNow } from "@/lib/i18n/now";
import type { VulnIntelStatus } from "@/lib/types";

const SOURCE_LABEL: Record<string, string> = {
  nvd: tfNow("vi.i001", "NVD(CVE 전체/증분)"),
  kev: tfNow("vi.i002", "CISA KEV(실제 악용 사례)"),
  poc: tfNow("vi.i003", "GitHub PoC 집계"),
  epss: tfNow("vi.i004", "FIRST EPSS(악용 확률 점수)"),
  ghsa: tfNow("vi.i005", "GitHub Advisory(버전 범위 보충)"),
  knvd: tfNow("vi.knvd", "KISA KNVD (KVE·국내 취약점)"),
};

type ProbeRow = {
  source: string;
  target: string;
  ok: boolean;
  status: number;
  latency_ms: number;
  error?: string;
  hint?: string;
};

function fmtTime(v?: string): string {
  if (!v) return "—";
  const d = new Date(v);
  if (Number.isNaN(d.getTime())) return v;
  return d.toLocaleString();
}

// 시스템 → 취약점 인텔리전스: 동기화 설정 + 워터마크 + 장애 진단 + 연결성 자체 점검 + 수동 동기화.
// 원래 이 페이지는 읽기 전용이었고, 실패 원인은 badge의 title에 숨어 있었으며 설정 입구도 전혀 없었다.
// 이제 설정, 진단, 복구 동작이 모두 한 페이지에 있다.
export default function VulnintelPage() {
  const { t, tf } = useT();
  const [status, setStatus] = React.useState<VulnIntelStatus | null>(null);
  const [loading, setLoading] = React.useState(true);
  const [error, setError] = React.useState("");
  const [saving, setSaving] = React.useState(false);
  const [syncing, setSyncing] = React.useState(false);
  const [cancelling, setCancelling] = React.useState(false);
  const [probing, setProbing] = React.useState(false);
  const [probeRows, setProbeRows] = React.useState<ProbeRow[]>([]);

  // 설정 초안: 자격 증명 필드를 비워 두면 = 그대로 유지(입력란을 비웠다고 key가 사라지는 일을 막음).
  const [nvdKey, setNvdKey] = React.useState("");
  const [ghToken, setGhToken] = React.useState("");
  const [proxy, setProxy] = React.useState("");
  const [pocEnabled, setPocEnabled] = React.useState(false);
  const [epssEnabled, setEpssEnabled] = React.useState(false);
  const [backfillDays, setBackfillDays] = React.useState(0);
  const [maxRuntimeMin, setMaxRuntimeMin] = React.useState(30);

  const load = React.useCallback(() => {
    setLoading(true);
    api
      .vulnintelStatus()
      .then((s) => {
        setStatus(s);
        setError("");
        const c = s.config;
        if (c) {
          setNvdKey("");
          setGhToken("");
          setProxy(c.proxy ?? "");
          setPocEnabled(!!c.poc_enabled);
          setEpssEnabled(!!c.epss_enabled);
          setBackfillDays(c.backfill_days ?? 0);
          setMaxRuntimeMin(c.max_runtime_minutes ?? 30);
        }
      })
      .catch((e) => setError(String(e)))
      .finally(() => setLoading(false));
  }, []);

  React.useEffect(load, [load]);

  const saveConfig = async () => {
    setSaving(true);
    try {
      await api.vulnintelSaveConfig({
        enabled: status?.enabled,
        nvd_api_key: nvdKey.trim() || undefined,
        github_token: ghToken.trim() || undefined,
        proxy: proxy.trim(),
        poc_enabled: pocEnabled,
        epss_enabled: epssEnabled,
        backfill_days: backfillDays,
        max_runtime_minutes: maxRuntimeMin,
      });
      toast.success(tfNow("vi.i006", "구성이 저장되었습니다. 다음 동기화부터 적용됩니다"));
      load();
    } catch (e) {
      toast.error(tfNow("prox.i104", "저장 실패: ") + e);
    } finally {
      setSaving(false);
    }
  };

  const syncNow = async () => {
    setSyncing(true);
    try {
      await api.vulnintelSyncNow();
      toast.success(tfNow("vi.i007", "동기화가 트리거되었습니다. 잠시 후 새로고침하여 수위를 확인하세요"));
    } catch (e) {
      toast.error(tfNow("vi.i008", "트리거 실패: ") + e);
    } finally {
      setSyncing(false);
    }
  };

  // 현재 동기화 회차를 중단한다. 취소는 협력적으로 이뤄지며, 누르면 백엔드가 NVD/git 하위 프로세스를 종료하고 상태는 폴링으로 갱신된다.
  const cancelSync = async () => {
    setCancelling(true);
    try {
      await api.vulnintelSyncCancel();
      toast.success(tfNow("vi.i009", "중단 요청을 보냈습니다. 마무리 중"));
    } catch (e) {
      toast.error(tfNow("vi.i010", "중단 실패: ") + e);
    } finally {
      setCancelling(false);
    }
  };

  const probe = async () => {
    setProbing(true);
    try {
      const res = await api.vulnintelProbe();
      setProbeRows(res.results ?? []);
      const bad = (res.results ?? []).filter((r) => !r.ok).length;
      if (bad === 0) toast.success(tfNow("vi.i011", "모든 데이터 소스 연결 정상"));
      else toast.warning(tfNow("vi.i012", "{bad}개 데이터 소스 사용 불가 — 펼쳐서 해결 방법 확인", { bad: bad }));
      void load();
    } catch (e) {
      toast.error(tfNow("vi.i013", "검사 실패: ") + e);
    } finally {
      setProbing(false);
    }
  };

  const toggleEnabled = async (on: boolean) => {
    try {
      await api.vulnintelSaveConfig({ enabled: on });
      toast.success(on ? tfNow("vi.i014", "동기화 활성화됨") : tfNow("vi.i015", "동기화 비활성화됨"));
      load();
    } catch (e) {
      toast.error(tfNow("vi.i016", "설정 실패: ") + e);
    }
  };

  const cfg = status?.config;

  return (
    <div className="flex flex-1 flex-col gap-4 md:gap-6">
      <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl bg-card px-5 py-4 ring-1 ring-foreground/10 shadow-xs">
        <div className="flex items-center gap-2">
          <ShieldAlertIcon className="size-5" />
          <h1 className="text-lg font-semibold">{t("vi.title")}</h1>
          {status && (
            <Badge variant={status.enabled ? "default" : "secondary"}>
              {status.enabled ? t("vi.syncOn") : t("vi.syncOff")}
            </Badge>
          )}
          {status?.sync_running && (
            <Badge variant="outline" className="max-w-md">
              <Loader2Icon className="mr-1 size-3 shrink-0 animate-spin" />
              <span className="truncate">{tfNow("vi.i023", "동기화 중")}{status.sync_phase ? ` · ${status.sync_phase}` : ""}</span>
            </Badge>
          )}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Button variant="outline" size="sm" onClick={probe} disabled={probing}>
            <PlugZapIcon className={"mr-1 size-4" + (probing ? " animate-pulse" : "")} />
            {t("vi.testConn")}
          </Button>
          {status?.sync_running && (
            <Button variant="outline" size="sm" className="text-destructive" onClick={cancelSync} disabled={cancelling}>
              <SquareIcon className="mr-1 size-4" />
              {cancelling ? t("vi.stopping") : t("vi.stopSync")}
            </Button>
          )}
          <Button variant="outline" size="sm" onClick={syncNow} disabled={syncing}>
            <RefreshCwIcon className={"mr-1 size-4" + (syncing ? " animate-spin" : "")} />
            {t("vi.syncNow")}
          </Button>
          <Button variant="outline" size="sm" onClick={load} disabled={loading}>
            <RefreshCwIcon className={"mr-1 size-4" + (loading ? " animate-spin" : "")} />
            {t("common.refresh")}
          </Button>
        </div>
      </div>

      {error && <p className="text-sm text-destructive">{error}</p>}

      {status && (
        <>
          <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-5">
            <Card>
              <CardHeader className="pb-2">
                <CardTitle className="flex items-center gap-2 text-sm font-medium text-muted-foreground">
                  <DatabaseIcon className="size-4" /> {t("vi.cveRecords")}
                </CardTitle>
              </CardHeader>
              <CardContent>
                <p className="text-2xl font-semibold tabular-nums">{status.counts.cves.toLocaleString()}</p>
              </CardContent>
            </Card>
            <Card>
              <CardHeader className="pb-2">
                <CardTitle className="text-sm font-medium text-muted-foreground">{tfNow("vi.kveRecords", "KVE 기록")}</CardTitle>
              </CardHeader>
              <CardContent>
                <p className="text-2xl font-semibold tabular-nums text-sky-600 dark:text-sky-400">
                  {(status.counts.kve ?? 0).toLocaleString()}
                </p>
                <p className="text-muted-foreground text-xs">{tfNow("vi.kveSub", "KISA KNVD · 국내 취약점")}</p>
              </CardContent>
            </Card>
            <Card>
              <CardHeader className="pb-2">
                <CardTitle className="text-sm font-medium text-muted-foreground">{t("vi.kev")}</CardTitle>
              </CardHeader>
              <CardContent>
                <p className="text-2xl font-semibold tabular-nums text-red-500">{status.counts.kev.toLocaleString()}</p>
              </CardContent>
            </Card>
            <Card>
              <CardHeader className="pb-2">
                <CardTitle className="text-sm font-medium text-muted-foreground">{t("vi.pocRepo")}</CardTitle>
              </CardHeader>
              <CardContent>
                <p className="text-2xl font-semibold tabular-nums">{status.counts.pocs.toLocaleString()}</p>
                <p className="text-muted-foreground text-xs">{tfNow("vi.pocSub", "CVE · KVE 통합")}</p>
              </CardContent>
            </Card>
            <Card>
              <CardHeader className="pb-2">
                <CardTitle className="text-sm font-medium text-muted-foreground">{t("vi.epssScored")}</CardTitle>
              </CardHeader>
              <CardContent>
                <p className="text-2xl font-semibold tabular-nums">
                  {(status.coverage?.epss?.scored ?? status.counts.epss ?? 0).toLocaleString()}
                </p>
                <p className="text-muted-foreground text-xs">
                  {tfNow("vi.i024", "커버리지")} {(status.coverage?.epss?.pct ?? 0).toFixed(1)}{tfNow("vi.i025", "% (분모")} {status.counts.cves.toLocaleString()}）
                </p>
              </CardContent>
            </Card>
          </div>

          <Card>
            <CardHeader className="pb-2">
              <CardTitle className="text-sm font-medium">{t("vi.syncConfig")}</CardTitle>
              <CardDescription className="text-xs">
                {tfNow("vi.i026", "자격 증명은 읽기 전용이 아닌 쓰기 전용입니다. 현재 값을 변경하지 않고 유지하려면 비워 두세요. 변경 완료 \"")}{t("vi.saveConfig")}{tfNow("vi.i027", "\"; 다음 동기화에 적용.")}
              </CardDescription>
            </CardHeader>
            <CardContent className="space-y-3">
              <div className="flex items-center gap-3">
                <Switch checked={!!status.enabled} onCheckedChange={toggleEnabled} id="vi-enabled" />
                <Label htmlFor="vi-enabled" className="text-sm">
                  {t("vi.enableSchedule")}
                </Label>
                <span className="text-muted-foreground text-xs">{status.next_tick_hint}</span>
              </div>

              <div className="grid gap-3 sm:grid-cols-2">
                <div className="grid gap-1.5">
                  <Label htmlFor="vi-nvd" className="text-xs">
                    NVD API Key{cfg?.nvd_key_set ? tfNow("vi.i017", "(구성됨)") : tfNow("vi.i018", "(미구성)")}
                  </Label>
                  <Input
                    id="vi-nvd"
                    type="password"
                    value={nvdKey}
                    onChange={(e) => setNvdKey(e.target.value)}
                    placeholder={cfg?.nvd_key_set ? "••••••••" : tfNow("vi.i019", "비우면 익명(30초당 5회)")}
                  />
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="vi-gh" className="text-xs">
                    GitHub Token
                    {cfg?.github_token_set ? tfNow("vi.i017", "(구성됨)") : tfNow("vi.i018", "(미구성)")}
                  </Label>
                  <Input
                    id="vi-gh"
                    type="password"
                    value={ghToken}
                    onChange={(e) => setGhToken(e.target.value)}
                    placeholder={cfg?.github_token_set ? "••••••••" : tfNow("vi.i020", "비우면 익명(PoC 집계는 속도 제한)")}
                  />
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="vi-proxy" className="text-xs">
                    {tfNow("vi.i028", "개인 에이전트 동기화(비워 두기 = 유지 관리 에이전트 따르기)")}
                  </Label>
                  <Input
                    id="vi-proxy"
                    value={proxy}
                    onChange={(e) => setProxy(e.target.value)}
                    placeholder={cfg?.maintenance_proxy || "http://proxy.example:3128"}
                  />
                  {cfg?.maintenance_proxy && (
                    <span className="text-muted-foreground text-xs">{tfNow("vi.i029", "현재 유지보수 프록시:")}{cfg.maintenance_proxy}</span>
                  )}
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="vi-backfill" className="text-xs">
                    {tfNow("vi.i030", "첫 번째 채우기까지의 일수(0 = 전체 볼륨)")}
                  </Label>
                  <Input
                    id="vi-backfill"
                    type="number"
                    min={0}
                    value={backfillDays}
                    onChange={(e) => setBackfillDays(Math.max(0, Number(e.target.value) || 0))}
                  />
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="vi-runtime" className="text-xs">
                    {tfNow("vi.i031", "라운드당 상한(분)")}
                  </Label>
                  <Input
                    id="vi-runtime"
                    type="number"
                    min={5}
                    value={maxRuntimeMin}
                    onChange={(e) => setMaxRuntimeMin(Math.max(5, Number(e.target.value) || 5))}
                  />
                </div>
                <div className="flex items-end gap-3">
                  <div className="flex items-center gap-2">
                    <Switch checked={pocEnabled} onCheckedChange={setPocEnabled} id="vi-poc" />
                    <Label htmlFor="vi-poc" className="text-sm">
                      {tfNow("vi.i032", "GitHub PoC 저장소 집계")}
                    </Label>
                  </div>
                </div>
                <div className="flex items-end gap-3">
                  <div className="flex items-center gap-2">
                    <Switch checked={epssEnabled} onCheckedChange={setEpssEnabled} id="vi-epss" />
                    <Label htmlFor="vi-epss" className="text-sm">
                      {tfNow("vi.i033", "EPSS 일일 평가 동기화")}
                    </Label>
                  </div>
                  <span className="text-muted-foreground text-xs">
                    {tfNow("vi.i034", "search_vulns 정렬을 위해 라이브러리의 기존 CVE만 업데이트합니다(KEV > EPSS > 버전 간격 > CVSS).")}
                  </span>
                </div>
              </div>

              <div className="flex justify-end">
                <Button size="sm" onClick={saveConfig} disabled={saving}>
                  <SaveIcon className="mr-1 size-4" />
                  {t("vi.saveConfig")}
                </Button>
              </div>
            </CardContent>
          </Card>

          <Card>
            <CardHeader className="pb-2">
              <CardTitle className="text-sm font-medium">{t("vi.syncStatus")}</CardTitle>
            </CardHeader>
            <CardContent>
              <div className="overflow-x-auto">
                <table className="w-full text-sm">
                  <thead>
                    <tr className="border-b text-left text-muted-foreground">
                      <th className="py-2 pr-4 font-medium">{t("vi.source")}</th>
                      <th className="py-2 pr-4 font-medium">{t("vi.lastSync")}</th>
                      <th className="py-2 pr-4 font-medium">{t("vi.processed")}</th>
                      <th className="py-2 pr-4 font-medium">{t("common.status")}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {status.sources.length === 0 && (
                      <tr>
                        <td colSpan={4} className="py-3 text-muted-foreground">
                          {tfNow("vi.i035", "동기화가 아직 시작되지 않았습니다(처음 시작 후 약 90초 후에 시작됩니다. 전체 채우기에는 여러 라운드가 소요됩니다).")}
                        </td>
                      </tr>
                    )}
                    {status.sources.map((s) => (
                      <tr key={s.source} className="border-b align-top last:border-0">
                        <td className="py-2 pr-4">{SOURCE_LABEL[s.source] ?? s.source}</td>
                        <td className="py-2 pr-4 tabular-nums">{fmtTime(s.last_sync_at)}</td>
                        <td className="py-2 pr-4 tabular-nums">{s.total_synced.toLocaleString()}</td>
                        <td className="py-2 pr-4">
                          {s.last_error ? (
                            <div className="space-y-1">
                              <Badge variant="destructive" className="gap-1">
                                <TriangleAlertIcon className="size-3" />
                                {tfNow("vi.i036", "오류 있음")}
                              </Badge>
                              <p className="max-w-xl text-muted-foreground text-xs">{s.last_error}</p>
                              {s.error_hint && (
                                <p className="max-w-xl text-xs text-amber-600 dark:text-amber-400">
                                  {tfNow("vi.i037", "제안:")}{s.error_hint}
                                </p>
                              )}
                            </div>
                          ) : (
                            <Badge variant="default">{t("vi.ok")}</Badge>
                          )}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </CardContent>
          </Card>

          <Card>
            <CardHeader className="pb-2">
              <CardTitle className="flex items-center gap-2 text-sm font-medium">
                <FolderGitIcon className="size-4" /> {t("vi.nucleiRepo")}
              </CardTitle>
            </CardHeader>
            <CardContent className="space-y-2">
              <p className="text-muted-foreground text-xs">
                {tfNow("vi.i038", "디렉터리:")}{status.nuclei?.dir || status.nuclei_templates_dir || tfNow("dashboard.notConfigured", "미설정")}
              </p>
              {status.nuclei && (
                <>
                  <div className="flex flex-wrap items-center gap-2">
                    <Badge variant="secondary">{status.nuclei.templates} {tfNow("vi.i039", "개 템플릿")}</Badge>
                    {status.nuclei.is_git && <Badge variant="outline">{tfNow("vi.i021", "git 저장소")}</Badge>}
                    {status.nuclei.updated_at && (
                      <span className="text-muted-foreground text-xs">
                        {tfNow("vi.i040", "최근 업데이트")} {fmtTime(status.nuclei.updated_at)}
                      </span>
                    )}
                  </div>
                  <p className="text-muted-foreground text-xs">{status.nuclei.hint}</p>
                </>
              )}
            </CardContent>
          </Card>

          {probeRows.length > 0 && (
            <Card>
              <CardHeader className="pb-2">
                <CardTitle className="flex items-center gap-2 text-sm font-medium">
                  <ActivityIcon className="size-4" /> {t("vi.connCheck")}
                </CardTitle>
              </CardHeader>
              <CardContent>
                <div className="overflow-x-auto">
                  <table className="w-full text-sm">
                    <thead>
                      <tr className="border-b text-left text-muted-foreground">
                        <th className="py-2 pr-4 font-medium">{t("vi.source")}</th>
                        <th className="py-2 pr-4 font-medium">{tfNow("prox.i163", "결과")}</th>
                        <th className="py-2 pr-4 font-medium">{tfNow("prox.i164", "소요 시간")}</th>
                        <th className="py-2 pr-4 font-medium">{tfNow("vi.i022", "설명")}</th>
                      </tr>
                    </thead>
                    <tbody>
                      {probeRows.map((r) => (
                        <tr key={r.source} className="border-b align-top last:border-0">
                          <td className="py-2 pr-4">{SOURCE_LABEL[r.source] ?? r.source}</td>
                          <td className="py-2 pr-4">
                            {r.ok ? (
                              <Badge variant="default">{tfNow("vi.i041", "정상")} {r.status}</Badge>
                            ) : (
                              <Badge variant="destructive">
                                {r.status ? `HTTP ${r.status}` : tfNow("tasks.failed", "실패")}
                              </Badge>
                            )}
                          </td>
                          <td className="py-2 pr-4 tabular-nums">{r.latency_ms} ms</td>
                          <td className="py-2 pr-4 text-xs">
                            {r.error && <p className="text-destructive">{r.error}</p>}
                            {r.hint && <p className="text-amber-600 dark:text-amber-400">{r.hint}</p>}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              </CardContent>
            </Card>
          )}
        </>
      )}
    </div>
  );
}
