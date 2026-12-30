"use client";

import * as React from "react";

import { AlertCircleIcon, CheckCircle2Icon, DownloadIcon, PlugZapIcon, RefreshCwIcon, SearchIcon } from "lucide-react";
import { toast } from "sonner";

import { PageHeader } from "@/components/page-header";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { api } from "@/lib/api";
import { tfNow } from "@/lib/i18n/now";
import type { RengineProject, RengineScan } from "@/lib/types";

type RengineStatus = {
  exists: boolean;
  configured: boolean;
  enabled: boolean;
  reachable: boolean;
  url?: string;
  insecure?: boolean;
};

type Dimension = "project" | "scan";

const ASSET_TYPES: { key: string; label: string }[] = [
  { key: "subdomain", label: tfNow("dashboard.asset.subdomain", "서브도메인") },
  { key: "service", label: tfNow("dashboard.asset.service", "서비스") },
  { key: "ip", label: "IP" },
];

export default function AssetSyncPage() {
  return (
    <div className="flex flex-col gap-4">
      <PageHeader
        eyebrow="TARGETS / SYNC"
        title={tfNow("sync.i001", "reNgine-ng 동기화")}
        description={tfNow("sync.i002", "reNgine-ng 프로젝트/스캔 이력에서 자산을 인벤토리로 가져오기")}
      />
      <Tabs defaultValue="rengine">
        <TabsList>
          <TabsTrigger value="rengine">reNgine-ng</TabsTrigger>
        </TabsList>
        <TabsContent value="rengine" className="mt-4">
          <RenginePanel />
        </TabsContent>
      </Tabs>
    </div>
  );
}

function RenginePanel() {
  const [status, setStatus] = React.useState<RengineStatus | null>(null);
  const [loadingStatus, setLoadingStatus] = React.useState(true);

  const loadStatus = React.useCallback(() => {
    setLoadingStatus(true);
    api
      .rengineStatus()
      .then(setStatus)
      .catch((e) => toast.error(tfNow("sync.i003", "데이터 소스 상태 읽기 실패: {message}", { message: e.message })))
      .finally(() => setLoadingStatus(false));
  }, []);

  React.useEffect(() => {
    loadStatus();
  }, [loadStatus]);

  const ready = !!status && status.exists && status.configured && status.enabled;

  return (
    <div className="space-y-4">
      <DataSourceCard status={status} loading={loadingStatus} onChanged={loadStatus} />
      {ready ? (
        <SyncWorkbench />
      ) : (
        <Card>
          <CardContent className="py-8 text-center text-muted-foreground text-sm">
            {tfNow("sync.i032", "데이터 소스가 준비되면 동기화할 프로젝트/스캔 이력을 선택할 수 있습니다.")}
          </CardContent>
        </Card>
      )}
    </div>
  );
}

// ── 데이터 소스 상태 카드 ─────────────────────────────────────────────────────────

function DataSourceCard({
  status,
  loading,
  onChanged,
}: {
  status: RengineStatus | null;
  loading: boolean;
  onChanged: () => void;
}) {
  const [url, setUrl] = React.useState("");
  const [apiKey, setApiKey] = React.useState("");
  const [insecure, setInsecure] = React.useState(false);
  const [busy, setBusy] = React.useState(false);

  React.useEffect(() => {
    if (status?.url) setUrl(status.url);
    if (status?.insecure != null) setInsecure(status.insecure);
  }, [status?.url, status?.insecure]);

  const create = async () => {
    setBusy(true);
    try {
      await api.rengineDatasource({});
      toast.success(tfNow("sync.i004", "reNgine-ng 데이터 소스가 생성되었습니다. 주소와 인증 정보를 입력하세요"));
      onChanged();
    } catch (e) {
      toast.error(tfNow("sync.i005", "생성 실패: {message}", { message: (e as Error).message }));
    } finally {
      setBusy(false);
    }
  };

  const save = async () => {
    if (!url.trim()) return toast.error(tfNow("sync.i006", "reNgine-ng 서버 주소를 입력하세요"));
    setBusy(true);
    try {
      const r = await api.rengineDatasource({ url: url.trim(), api_key: apiKey.trim(), insecure });
      toast.success(
        r.enabled ? tfNow("sync.i007", "데이터 소스가 저장 및 활성화되었습니다") : tfNow("sync.i008", "저장됨(활성화 조건 미충족)"),
      );
      setApiKey("");
      onChanged();
    } catch (e) {
      toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message }));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Card>
      <CardHeader className="flex flex-row items-center justify-between">
        <CardTitle className="flex items-center gap-2 text-base">
          <PlugZapIcon className="size-4" /> {tfNow("sync.i033", "데이터 소스 상태")}
          <StatusBadge status={status} loading={loading} />
        </CardTitle>
        <Button variant="ghost" size="sm" onClick={onChanged} disabled={loading}>
          <RefreshCwIcon className={loading ? "size-4 animate-spin" : "size-4"} /> {tfNow("common.refresh", "새로 고침")}
        </Button>
      </CardHeader>
      <CardContent className="space-y-3">
        {!status?.exists ? (
          <div className="flex items-center justify-between gap-4">
            <p className="text-muted-foreground text-sm">
              {tfNow("sync.i034", "reNgine-ng 데이터 소스가 아직 생성되지 않았습니다. 생성 후 자리 표시자 설정이 추가됩니다.")}
            </p>
            <Button onClick={create} disabled={busy}>
              {tfNow("sync.i035", "데이터 소스 생성")}
            </Button>
          </div>
        ) : (
          <>
            {!status.configured && (
              <p className="text-warning text-sm">
                {tfNow("sync.i031", "데이터 소스가 생성됐지만 미구성 — 서버 주소와 API 토큰(또는 세션 쿠키)을 입력 후 활성화하세요.")}
              </p>
            )}
            {status.configured && !status.enabled && (
              <p className="text-warning text-sm">{tfNow("sync.i009", "데이터 소스가 구성되었지만 비활성 상태입니다. 저장하면 자동으로 활성화됩니다.")}</p>
            )}
            <div className="grid gap-3 md:grid-cols-2">
              <div className="space-y-1.5">
                <Label>{tfNow("sync.i010", "reNgine-ng 서버 주소")}</Label>
                <Input
                  placeholder={tfNow("sync.i011", "https://<호스트>")}
                  value={url}
                  onChange={(e) => setUrl(e.target.value)}
                />
              </div>
              <div className="space-y-1.5">
                <Label>{tfNow("sync.i012", "API Token 또는 Session Cookie (비우면 기존 값 유지)")}</Label>
                <Input
                  type="password"
                  placeholder="Token ... / sessionid=..."
                  value={apiKey}
                  onChange={(e) => setApiKey(e.target.value)}
                />
              </div>
            </div>
            <label className="flex items-center gap-2 text-muted-foreground text-xs">
              <Checkbox checked={insecure} onCheckedChange={(v) => setInsecure(v === true)} />
              {tfNow("sync.rengine.insecure", "TLS 인증서 확인 건너뛰기 (자체 서명 인증서)")}
            </label>
            <div className="flex items-center gap-2">
              <Button onClick={save} disabled={busy}>
                {tfNow("sync.i036", "저장 후 활성화")}
              </Button>
            </div>
          </>
        )}
      </CardContent>
    </Card>
  );
}

function StatusBadge({ status, loading }: { status: RengineStatus | null; loading: boolean }) {
  if (loading || !status) return <Badge variant="secondary">{tfNow("sync.i013", "확인 중…")}</Badge>;
  if (!status.exists) return <Badge variant="destructive">{tfNow("sync.i014", "생성 안 됨")}</Badge>;
  if (!status.configured) return <Badge variant="outline">{tfNow("dashboard.notConfigured", "미설정")}</Badge>;
  if (!status.enabled) return <Badge variant="outline">{tfNow("sync.i015", "비활성")}</Badge>;
  if (status.reachable)
    return (
      <Badge className="bg-success hover:bg-success">
        <CheckCircle2Icon className="mr-1 size-3" /> {tfNow("sync.i039", "연결됨")}
      </Badge>
    );
  return (
    <Badge variant="destructive">
      <AlertCircleIcon className="mr-1 size-3" /> {tfNow("sync.i040", "연결 불가")}
    </Badge>
  );
}

// ── 동기화 작업 영역(프로젝트 / 스캔 이력 기준)────────────────────────────────────

function SyncWorkbench() {
  const [dimension, setDimension] = React.useState<Dimension>("project");
  const [assetTypes, setAssetTypes] = React.useState<Record<string, boolean>>({
    subdomain: true,
    service: true,
    ip: true,
  });
  const [createCompany, setCreateCompany] = React.useState(true);

  const [projects, setProjects] = React.useState<RengineProject[]>([]);
  const [scans, setScans] = React.useState<RengineScan[]>([]);
  const [loading, setLoading] = React.useState(false);
  const [search, setSearch] = React.useState("");
  const [page, setPage] = React.useState(1);
  const [selected, setSelected] = React.useState<Set<string>>(new Set());

  const [syncing, setSyncing] = React.useState(false);
  const [result, setResult] = React.useState<Awaited<ReturnType<typeof api.rengineSync>> | null>(null);

  const load = React.useCallback(() => {
    setLoading(true);
    setSelected(new Set());
    const fn =
      dimension === "project"
        ? api.rengineProjects(page, 50, search).then((r) => setProjects(r.projects))
        : api.rengineScans(page, 50, search).then((r) => setScans(r.scans));
    fn.catch((e) => toast.error(tfNow("sync.i016", "목록 로드 실패: {message}", { message: e.message }))).finally(() =>
      setLoading(false),
    );
  }, [dimension, page, search]);

  React.useEffect(() => {
    load();
  }, [load]);

  const rows = dimension === "project" ? projects : scans;
  const idOf = (row: RengineProject | RengineScan) =>
    dimension === "project" ? (row as RengineProject).slug : (row as RengineScan).id;

  const toggle = (id: string) => {
    setSelected((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };
  const toggleAll = () => {
    setSelected((prev) => (prev.size === rows.length ? new Set() : new Set(rows.map(idOf))));
  };

  const chosenTypes = ASSET_TYPES.filter((t) => assetTypes[t.key]).map((t) => t.key);

  const runSync = async () => {
    if (selected.size === 0)
      return toast.error(
        tfNow("sync.i017", "{project}을(를) 하나 이상 선택하세요", {
          project: dimension === "project" ? tfNow("sync.i018", "프로젝트") : tfNow("sync.rengine.scan", "스캔 이력"),
        }),
      );
    if (chosenTypes.length === 0) return toast.error(tfNow("sync.i019", "자산 유형을 하나 이상 선택하세요"));
    setSyncing(true);
    setResult(null);
    try {
      const r = await api.rengineSync({
        dimension,
        targets: [...selected],
        asset_types: chosenTypes,
        create_company: dimension === "project" ? createCompany : false,
      });
      setResult(r);
      const total = Object.values(r.synced ?? {}).reduce((a, b) => a + b, 0);
      toast.success(tfNow("sync.i020", "동기화 완료, 총 {total}개 자산을 가져왔습니다", { total }));
    } catch (e) {
      toast.error(tfNow("sync.i021", "동기화 실패: {message}", { message: (e as Error).message }));
    } finally {
      setSyncing(false);
    }
  };

  const renderRows = () => {
    if (loading) {
      return (
        <TableRow>
          <TableCell colSpan={4} className="py-8 text-center text-muted-foreground text-sm">
            {tfNow("common.loading", "불러오는 중…")}
          </TableCell>
        </TableRow>
      );
    }
    if (rows.length === 0) {
      return (
        <TableRow>
          <TableCell colSpan={4} className="py-8 text-center text-muted-foreground text-sm">
            {tfNow("sync.i041", "데이터 없음")}
          </TableCell>
        </TableRow>
      );
    }
    if (dimension === "project") {
      return projects.map((p) => (
        <TableRow key={p.id} className="cursor-pointer" onClick={() => toggle(p.slug)}>
          <TableCell onClick={(e) => e.stopPropagation()}>
            <Checkbox checked={selected.has(p.slug)} onCheckedChange={() => toggle(p.slug)} />
          </TableCell>
          <TableCell className="font-medium">{p.name}</TableCell>
          <TableCell className="font-mono text-muted-foreground text-xs">{p.slug}</TableCell>
          <TableCell className="text-muted-foreground text-xs">{p.insert_date || "—"}</TableCell>
        </TableRow>
      ));
    }
    return scans.map((s) => (
      <TableRow key={s.id} className="cursor-pointer" onClick={() => toggle(s.id)}>
        <TableCell onClick={(e) => e.stopPropagation()}>
          <Checkbox checked={selected.has(s.id)} onCheckedChange={() => toggle(s.id)} />
        </TableCell>
        <TableCell className="font-medium">{s.domain_name}</TableCell>
        <TableCell>{s.scan_type ? <Badge variant="secondary">{s.scan_type}</Badge> : "—"}</TableCell>
        <TableCell className="text-muted-foreground text-xs">{s.stop_scan_date || s.start_scan_date || "—"}</TableCell>
      </TableRow>
    ));
  };

  return (
    <Card>
      <CardHeader>
        <CardTitle className="text-base">{tfNow("sync.i022", "동기화할 데이터 선택")}</CardTitle>
      </CardHeader>
      <CardContent className="space-y-4">
        <Tabs
          value={dimension}
          onValueChange={(v) => {
            setDimension(v as Dimension);
            setPage(1);
          }}
        >
          <TabsList>
            <TabsTrigger value="project">{tfNow("sync.i023", "프로젝트 단위")}</TabsTrigger>
            <TabsTrigger value="scan">{tfNow("sync.rengine.scan_tab", "스캔 이력 단위")}</TabsTrigger>
          </TabsList>
        </Tabs>

        <div className="flex flex-wrap items-center gap-4">
          <span className="font-medium text-sm">{tfNow("sync.i025", "동기화할 자산:")}</span>
          {ASSET_TYPES.map((t) => (
            <label key={t.key} htmlFor={`at-${t.key}`} className="flex items-center gap-1.5 text-sm">
              <Checkbox
                id={`at-${t.key}`}
                checked={!!assetTypes[t.key]}
                onCheckedChange={(c) => setAssetTypes((prev) => ({ ...prev, [t.key]: !!c }))}
              />
              {t.label}
            </label>
          ))}
          {dimension === "project" && (
            <label htmlFor="create-company" className="flex items-center gap-1.5 text-sm">
              <Checkbox id="create-company" checked={createCompany} onCheckedChange={(c) => setCreateCompany(!!c)} />
              {tfNow("sync.i042", "프로젝트별 기업 설정 및 자산 범위 작성")}
            </label>
          )}
        </div>

        <div className="flex items-center gap-2">
          <div className="relative max-w-xs flex-1">
            <SearchIcon className="absolute top-1/2 left-2 size-4 -translate-y-1/2 text-muted-foreground" />
            <Input
              className="pl-8"
              placeholder={
                dimension === "project" ? tfNow("sync.i026", "프로젝트명 검색") : tfNow("sync.rengine.search_scan", "도메인/엔진 검색")
              }
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter") {
                  setPage(1);
                  load();
                }
              }}
            />
          </div>
          <Button variant="outline" size="sm" onClick={load} disabled={loading}>
            <RefreshCwIcon className={loading ? "size-4 animate-spin" : "size-4"} />
          </Button>
          <div className="flex-1" />
          <span className="text-muted-foreground text-xs">{tfNow("findings.i108", "선택됨")} {selected.size}</span>
          <Button onClick={runSync} disabled={syncing || selected.size === 0}>
            <DownloadIcon className={syncing ? "size-4 animate-pulse" : "size-4"} /> {tfNow("sync.i043", "선택 항목 동기화")}
          </Button>
        </div>

        <div className="rounded-md border">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead className="w-10">
                  <Checkbox checked={rows.length > 0 && selected.size === rows.length} onCheckedChange={toggleAll} />
                </TableHead>
                <TableHead>
                  {dimension === "project" ? tfNow("sync.i028", "프로젝트명") : tfNow("sync.rengine.domain", "대상 도메인")}
                </TableHead>
                {dimension === "project" ? (
                  <>
                    <TableHead>Slug</TableHead>
                    <TableHead>{tfNow("findings.col.time", "시간")}</TableHead>
                  </>
                ) : (
                  <>
                    <TableHead>{tfNow("sync.rengine.engine", "스캔 엔진")}</TableHead>
                    <TableHead>{tfNow("findings.col.time", "시간")}</TableHead>
                  </>
                )}
              </TableRow>
            </TableHeader>
            <TableBody>{renderRows()}</TableBody>
          </Table>
        </div>

        <div className="flex items-center justify-end gap-2">
          <Button variant="outline" size="sm" disabled={page <= 1 || loading} onClick={() => setPage((p) => p - 1)}>
            {tfNow("shell.i023", "이전 페이지")}
          </Button>
          <span className="text-muted-foreground text-xs">{tfNow("sync.i045", "{page}페이지", { page })}</span>
          <Button
            variant="outline"
            size="sm"
            disabled={rows.length < 50 || loading}
            onClick={() => setPage((p) => p + 1)}
          >
            {tfNow("shell.i024", "다음 페이지")}
          </Button>
        </div>

        {result && <SyncResult result={result} />}
      </CardContent>
    </Card>
  );
}

function SyncResult({ result }: { result: Awaited<ReturnType<typeof api.rengineSync>> }) {
  const synced = result.synced ?? {};
  const labels: Record<string, string> = {
    subdomain: tfNow("dashboard.asset.subdomain", "서브도메인"),
    service: tfNow("dashboard.asset.service", "서비스"),
    ip: "IP",
  };
  return (
    <div className="space-y-2 rounded-md border bg-muted/40 p-3 text-sm">
      <div className="flex flex-wrap gap-3">
        {Object.entries(synced).map(([k, v]) => (
          <Badge key={k} variant="secondary">
            {labels[k] ?? k}: {v}
          </Badge>
        ))}
      </div>
      {result.companies && result.companies.length > 0 && (
        <p className="text-muted-foreground">{tfNow("sync.i046", "신규/업데이트 기업:")} {result.companies.join(", ")}</p>
      )}
      {result.warnings && result.warnings.length > 0 && (
        <ul className="list-inside list-disc text-warning">
          {result.warnings.map((wm) => (
            <li key={wm}>{wm}</li>
          ))}
        </ul>
      )}
      {result.errors && result.errors.length > 0 && (
        <ul className="list-inside list-disc text-destructive">
          {result.errors.slice(0, 20).map((em) => (
            <li key={em}>{em}</li>
          ))}
          {result.errors.length > 20 && <li>{tfNow("sync.i047", "…총")} {result.errors.length} {tfNow("sync.i048", "건 오류")}</li>}
        </ul>
      )}
    </div>
  );
}
