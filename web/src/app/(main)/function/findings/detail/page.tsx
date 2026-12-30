"use client";

import * as React from "react";

import Link from "next/link";
import { useSearchParams } from "next/navigation";

import {
  ArrowLeftIcon,
  ArrowUpRightIcon,
  ChevronLeftIcon,
  ChevronRightIcon,
  FileDownIcon,
  ShieldAlertIcon,
} from "lucide-react";
import { toast } from "sonner";

import { ArtifactDataViewerDialog } from "@/components/artifact-data-viewer";
import { CopyButton } from "@/components/copy-button";
import { EvidenceView } from "@/components/evidence-view";
import { FindingRetestPanel } from "@/components/finding-retest-panel";
import { FindingTrafficPanel } from "@/components/finding-traffic-panel";
import { Markdown } from "@/components/markdown";
import { StatusBadge } from "@/components/status-badge";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Select, SelectContent, SelectGroup, SelectItem, SelectTrigger } from "@/components/ui/select";
import { Separator } from "@/components/ui/separator";
import { Spinner } from "@/components/ui/spinner";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { ZoomableImageDialog } from "@/components/zoomable-image-dialog";
import { api } from "@/lib/api";
import { findingBackTarget } from "@/lib/finding-navigation";
import { useT } from "@/lib/i18n/i18n-provider";
import { displayBuiltinZh } from "@/lib/i18n/builtin-labels";
import { tfNow } from "@/lib/i18n/now";
import { statusMeta } from "@/lib/status";
import type { Finding, FindingRegressionResponse, FindingStatus, Severity, TaskArtifact } from "@/lib/types";

import { FindingLineageView } from "./lineage";

// 결정적 회귀 검사(v0.4.119): finding에 연결된 proof 트래픽만 재생한다. POST 등
// 상태를 변경하는 요청은 allow_write를 명시적으로 선택해야 하며, 버튼 한 번으로 부작용이 다시 제출되는 일을 막는다.
function FindingRegressionCard({ findingId, readOnly }: { findingId: string; readOnly?: boolean }) {
  const { t, tf } = useT();
  const [data, setData] = React.useState<FindingRegressionResponse | null>(null);
  const [loading, setLoading] = React.useState(true);
  const [checking, setChecking] = React.useState(false);
  const [allowWrite, setAllowWrite] = React.useState(false);
  const [result, setResult] = React.useState<{ verdict: string; note: string; status: number } | null>(null);

  React.useEffect(() => {
    let alive = true;
    setLoading(true);
    api
      .findingRegression(findingId)
      .then((r) => {
        if (alive) setData(r);
      })
      .catch(() => {
        if (alive) setData(null);
      })
      .finally(() => {
        if (alive) setLoading(false);
      });
    return () => {
      alive = false;
    };
  }, [findingId]);

  const reg = data?.regression ?? null;
  const safe = !reg || ["", "GET", "HEAD", "OPTIONS"].includes((reg.method || "").toUpperCase());

  async function runCheck() {
    setChecking(true);
    try {
      const r = await api.checkFindingRegression(findingId, allowWrite);
      setResult({ verdict: r.verdict, note: r.note, status: r.status });
      toast.success(tfNow("findings.i021", "회귀 검사: {verdict}", { verdict: r.verdict }));
    } catch (e) {
      toast.error(tfNow("findings.i022", "회귀 검사 실패: {message}", { message: (e as Error).message }));
    } finally {
      setChecking(false);
    }
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle className="text-sm">{tfNow("findings.i023", "결정론적 회귀 검사")}</CardTitle>
      </CardHeader>
      <CardContent className="flex flex-col gap-3 text-sm">
        {loading ? <p className="text-muted-foreground text-sm">{tfNow("common.loading", "불러오는 중…")}</p> : null}
        {!loading && !reg ? (
          <p className="text-muted-foreground text-sm">
            {tfNow("findings.i102", "이 취약점에는 재생 가능한 증명 트래픽(또는 확인 실패)이 없으며 회귀 사양이 생성되지 않습니다. 반납하셔야 할 경우에는 먼저 증명 트래픽을 묶어서 다시 신고해 주시기 바랍니다.")}
          </p>
        ) : null}
        {reg ? (
          <>
            <div className="flex flex-wrap items-center gap-2 text-xs">
              <Badge variant="outline">{reg.assertion}</Badge>
              <code className="truncate font-mono">
                {reg.method} {reg.url}
              </code>
              {reg.last_verdict ? (
                <Badge variant={reg.last_verdict === "pass" ? "secondary" : "destructive"}>{reg.last_verdict}</Badge>
              ) : null}
            </div>
            {reg.last_note ? <p className="text-muted-foreground text-xs">{reg.last_note}</p> : null}
            <div className="flex flex-wrap items-center gap-3">
              {!safe ? (
                <label className="flex items-center gap-2 text-xs">
                  <input type="checkbox" checked={allowWrite} onChange={(e) => setAllowWrite(e.target.checked)} />
                  {tfNow("findings.i103", "상태 변경 요청 재생 허용(")}{reg.method}）
                </label>
              ) : null}
              <Button
                size="sm"
                variant="outline"
                disabled={checking || readOnly || (!safe && !allowWrite)}
                onClick={() => void runCheck()}
              >
                {checking ? tfNow("findings.i024", "검사 중…") : tfNow("findings.i025", "회귀 검사 실행")}
              </Button>
              {readOnly ? (
                <span className="text-muted-foreground text-xs">{tfNow("findings.i026", "상속된 취약점은 읽기 전용")}</span>
              ) : null}
            </div>
            {result ? (
              <p className={result.verdict === "pass" ? "text-xs text-emerald-600" : "text-xs text-destructive"}>
                {result.verdict} · HTTP {result.status} · {result.note}
              </p>
            ) : null}
          </>
        ) : null}
      </CardContent>
    </Card>
  );
}

const SEVERITIES: Severity[] = ["critical", "high", "medium", "low"];
const FINDING_STATUSES: FindingStatus[] = [
  "pending",
  "in_progress",
  "confirmed",
  "resolved",
  "fixed",
  "false_positive",
  "ignored",
  "duplicate",
  "risk_accepted",
];

function fmtTime(ts: string) {
  return new Date(ts).toLocaleString("zh-CN");
}

// FieldRow is one label/value line in the right-hand status panel.
function FieldRow({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="flex items-start justify-between gap-3 py-2.5">
      <span className="shrink-0 pt-0.5 text-muted-foreground text-xs">{label}</span>
      <div className="flex min-w-0 flex-col items-end gap-1 text-right text-sm">{children}</div>
    </div>
  );
}

function FindingDetailInner() {
  const { t, tf } = useT();
  const searchParams = useSearchParams();
  const id = searchParams.get("id") ?? "";
  const contextTaskId = searchParams.get("context_task") ?? "";
  const contextTab = searchParams.get("context_tab") ?? "";
  const backTarget = findingBackTarget(contextTaskId, contextTab);
  const [exporting, setExporting] = React.useState(false);
  const [finding, setFinding] = React.useState<Finding | null>(null);
  const [loaded, setLoaded] = React.useState(false);
  const [tab, setTab] = React.useState("overview");

  const load = React.useCallback(() => {
    if (!id) {
      setLoaded(true);
      return;
    }
    api
      .getFinding(id, contextTaskId || undefined)
      .then((f) => setFinding(f))
      .catch(() => setFinding(null))
      .finally(() => setLoaded(true));
  }, [contextTaskId, id]);
  React.useEffect(() => {
    load();
  }, [load]);

  const changeSeverity = React.useCallback(
    async (next: Severity) => {
      if (!finding || finding.inherited || next === finding.severity) return;
      const prev = finding.severity;
      setFinding({ ...finding, severity: next });
      try {
        const updated = await api.setFindingSeverity(id, next);
        setFinding(updated);
        toast.success(
          tfNow("findings.i027", "심각도를 「{label}」로 변경", { label: statusMeta("severity", next).label }),
        );
      } catch (e) {
        setFinding((cur) => (cur ? { ...cur, severity: prev } : cur));
        toast.error(tfNow("findings.i028", "업데이트 실패: {message}", { message: (e as Error).message }));
      }
    },
    [finding, id],
  );

  const changeStatus = React.useCallback(
    async (next: FindingStatus) => {
      if (!finding || finding.inherited || next === finding.status) return;
      const prev = finding.status;
      setFinding({ ...finding, status: next });
      try {
        const updated = await api.setFindingStatus(id, next);
        setFinding(updated);
        toast.success(
          tfNow("findings.i029", "처리 상태를 「{label}」로 변경", { label: statusMeta("finding", next).label }),
        );
      } catch (e) {
        setFinding((cur) => (cur ? { ...cur, status: prev } : cur));
        toast.error(tfNow("findings.i028", "업데이트 실패: {message}", { message: (e as Error).message }));
      }
    },
    [finding, id],
  );

  if (!finding) {
    return (
      <div className="flex flex-1 flex-col items-center justify-center gap-3 p-10 text-center">
        <p className="text-muted-foreground">
          {loaded ? tf("fd.notFound", "발견 {id}을(를) 찾을 수 없음", { id }) : t("common.loading")}
        </p>
        {loaded && (
          <Button asChild variant="outline">
            <Link href={backTarget.href}>
              <ArrowLeftIcon /> {backTarget.label}
            </Link>
          </Button>
        )}
      </div>
    );
  }

  const title = finding.name || displayBuiltinZh(finding.vulnclass) || t("findings.unclassified");

  return (
    <Tabs value={tab} onValueChange={setTab} className="flex flex-1 flex-col gap-0">
      {/* Sticky header */}
      <header className="sticky top-0 z-10 flex flex-col gap-2 border-b bg-background/95 px-4 py-2.5 backdrop-blur lg:px-6">
        <div className="flex flex-wrap items-center gap-2">
          <Button asChild variant="ghost" size="icon" className="size-7">
            <Link href={backTarget.href} title={backTarget.label} aria-label={backTarget.label}>
              <ArrowLeftIcon />
            </Link>
          </Button>
          <ShieldAlertIcon className="size-4 text-muted-foreground" />
          <h1 className="max-w-md truncate font-semibold text-sm" title={title}>
            {title}
          </h1>
          <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-muted-foreground text-xs">#{finding.id}</code>
          <Separator orientation="vertical" className="mx-1 h-4" />
          <Button
            size="sm"
            variant="outline"
            disabled={exporting}
            onClick={async () => {
              setExporting(true);
              try {
                await api.downloadFindingDocx(finding.id);
                toast.success(tfNow("findings.i030", "Word 다운로드 시작(증거 첨부 포함, 파일이 크니 잠시 기다리세요)"));
              } catch (e) {
                toast.error(tfNow("findings.i031", "내보내기 실패: {message}", { message: (e as Error).message }));
              } finally {
                setExporting(false);
              }
            }}
          >
            {exporting ? <Spinner data-icon="inline-start" /> : <FileDownIcon />}{" "}
            {exporting ? t("fd.exporting") : t("fd.exportWord")}
          </Button>
          <Button
            size="sm"
            variant="outline"
            disabled={exporting}
            onClick={async () => {
              setExporting(true);
              try {
                await api.downloadFindingDocx(finding.id, "hwpx");
                toast.success(tfNow("findings.hwpxStarted", "HWPX 다운로드 시작(증거 첨부 포함, 파일이 크니 잠시 기다리세요)"));
              } catch (e) {
                toast.error(tfNow("findings.i031", "내보내기 실패: {message}", { message: (e as Error).message }));
              } finally {
                setExporting(false);
              }
            }}
          >
            {exporting ? <Spinner data-icon="inline-start" /> : <FileDownIcon />}{" "}
            {exporting ? t("fd.exporting") : t("fd.exportHwpx")}
          </Button>
          <StatusBadge domain="severity" value={finding.severity} dot />
          <StatusBadge domain="finding" value={finding.status} dot />
          {finding.inherited && finding.source_task_id && (
            <Badge variant="outline">{tfNow("findings.i104", "원본 작업 #")}{finding.source_task_id} {tfNow("findings.i105", "· 읽기 전용")}</Badge>
          )}
        </div>
        <TabsList>
          <TabsTrigger value="overview">{t("fd.tabOverview")}</TabsTrigger>
          <TabsTrigger value="lineage">{t("fd.tabLineage")}</TabsTrigger>
        </TabsList>
      </header>

      {/* Tab content */}
      <div className="flex-1 p-4 lg:p-6">
        {/* 개요: 왼쪽(요약 + 증거) / 오른쪽(상태 영역) */}
        <TabsContent value="overview" className="mt-0">
          <div className="grid gap-4 lg:grid-cols-3">
            {/* 왼쪽 열 */}
            <div className="flex flex-col gap-4 lg:col-span-2">
              <Card>
                <CardHeader>
                  <CardTitle className="text-sm">{t("fd.summary")}</CardTitle>
                </CardHeader>
                <CardContent>
                  <p className="whitespace-pre-wrap text-sm leading-relaxed">{finding.summary || t("fd.noSummary")}</p>
                </CardContent>
              </Card>
              {/* 현장 스크린샷(v0.4.9): 핵심 사진을 상세 페이지에서 바로 볼 수 있어 Word를 뒤질 필요가 없다.
                  finding_id가 이 취약점에 속하는 이미지 첨부만 표시한다. */}
              <FindingShots taskId={finding.task_id ? String(finding.task_id) : contextTaskId} findingId={String(id)} />
              <Card>
                <CardHeader>
                  <CardTitle className="text-sm">{t("fd.evidencePoc")}</CardTitle>
                </CardHeader>
                <CardContent>
                  {finding.evidence ? (
                    <EvidenceView text={finding.evidence} className="max-h-[60vh] overflow-y-auto pr-1" />
                  ) : (
                    <p className="text-muted-foreground text-sm">{t("fd.noEvidence")}</p>
                  )}
                </CardContent>
              </Card>
              {/* 증거 아래: 상세 보고서(Markdown 렌더링) */}
              <Card>
                <CardHeader className="flex-row items-center justify-between">
                  <CardTitle className="text-sm">{t("fd.report")}</CardTitle>
                  {finding.report && (
                    <CopyButton text={finding.report} successMessage={tfNow("findings.i018", "상세 보고서 복사됨")} />
                  )}
                </CardHeader>
                <CardContent>
                  {finding.report_stale ? (
                    <Alert>
                      <AlertDescription>{t("fd.reportStale")}</AlertDescription>
                    </Alert>
                  ) : null}
                  {finding.report ? (
                    <Markdown text={finding.report} />
                  ) : (
                    <p className="text-muted-foreground text-sm">{t("fd.noReport")}</p>
                  )}
                </CardContent>
              </Card>
              {/* 관련 트래픽은 보고서 뒤에 둔다(v0.4.9): 결론과 서술을 먼저 보고 원본 패킷으로 내려간다.
                  v0.4.11부터 기본으로 접혀 있으며, 볼 때 「상세 트래픽 보기」를 눌러 열므로 읽는 공간을 차지하지 않는다. */}
              <FindingTrafficPanel
                key={id}
                findingId={id}
                contextTask={contextTaskId || undefined}
                readOnly={finding.inherited}
                onChanged={load}
              />
              {/* 재검증 기록은 맨 끝에 둔다. 검증 이후의 후속 동작이기 때문이다. */}
              <FindingRegressionCard key={`regression-${id}`} findingId={id} readOnly={finding.inherited} />
              <FindingRetestPanel key={`retest-${id}`} findingId={id} readOnly={finding.inherited} onCompleted={load} />
            </div>

            {/* 오른쪽 열: 상태 영역 */}
            <Card className="h-fit lg:sticky lg:top-24">
              <CardHeader>
                <CardTitle className="text-sm">{t("fd.status")}</CardTitle>
              </CardHeader>
              <CardContent className="divide-y">
                {/* 취약점 ID */}
                <FieldRow label={t("fd.fieldId")}>
                  <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-muted-foreground text-xs">
                    #{finding.id}
                  </code>
                </FieldRow>

                {/* 심각도 */}
                <FieldRow label={t("fd.fieldSeverity")}>
                  {finding.inherited ? (
                    <StatusBadge domain="severity" value={finding.severity} dot />
                  ) : (
                    <Select value={finding.severity} onValueChange={(v) => changeSeverity(v as Severity)}>
                      <SelectTrigger size="sm" className="h-7 w-auto border-none px-1 shadow-none focus-visible:ring-0">
                        <StatusBadge domain="severity" value={finding.severity} dot />
                      </SelectTrigger>
                      <SelectContent position="popper" align="end">
                        <SelectGroup>
                          {SEVERITIES.map((sv) => (
                            <SelectItem key={sv} value={sv}>
                              {statusMeta("severity", sv).label}
                            </SelectItem>
                          ))}
                        </SelectGroup>
                      </SelectContent>
                    </Select>
                  )}
                </FieldRow>

                {/* 처리 상태 */}
                <FieldRow label={t("fd.fieldStatus")}>
                  {finding.inherited ? (
                    <StatusBadge domain="finding" value={finding.status} dot />
                  ) : (
                    <Select value={finding.status} onValueChange={(v) => changeStatus(v as FindingStatus)}>
                      <SelectTrigger size="sm" className="h-7 w-auto border-none px-1 shadow-none focus-visible:ring-0">
                        <StatusBadge domain="finding" value={finding.status} dot />
                      </SelectTrigger>
                      <SelectContent position="popper" align="end">
                        <SelectGroup>
                          {FINDING_STATUSES.map((st) => (
                            <SelectItem key={st} value={st}>
                              {statusMeta("finding", st).label}
                            </SelectItem>
                          ))}
                        </SelectGroup>
                      </SelectContent>
                    </Select>
                  )}
                </FieldRow>

                {/* 취약점 유형 */}
                <FieldRow label={t("fd.fieldType")}>
                  {finding.vulnclass ? (
                    <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-xs">{displayBuiltinZh(finding.vulnclass)}</code>
                  ) : (
                    <span className="text-muted-foreground">—</span>
                  )}
                </FieldRow>

                {/* 관련 자산 */}
                <FieldRow label={t("fd.fieldAsset")}>
                  {finding.assets && finding.assets.length > 0 ? (
                    <div className="flex flex-wrap justify-end gap-1">
                      {finding.assets.map((a) => (
                        <code
                          key={a.id}
                          className="max-w-[16rem] truncate rounded bg-muted px-1.5 py-0.5 font-mono text-xs"
                          title={`${a.type} · ${a.label}`}
                        >
                          {a.label}
                        </code>
                      ))}
                    </div>
                  ) : (
                    <span className="text-muted-foreground">—</span>
                  )}
                </FieldRow>

                {/* 소속 작업 */}
                <FieldRow label={t("fd.fieldTask")}>
                  {finding.task_id ? (
                    <Link
                      href={`/function/tasks/detail?id=${finding.task_id}`}
                      className="inline-flex max-w-[16rem] items-center gap-1 text-primary hover:underline"
                      title={finding.task_description}
                    >
                      <span className="truncate">{finding.task_description || `#${finding.task_id}`}</span>
                      <ArrowUpRightIcon className="size-3 shrink-0" />
                    </Link>
                  ) : (
                    <span className="text-muted-foreground">{tfNow("findings.i032", "—(작업 삭제됨)")}</span>
                  )}
                </FieldRow>

                {/* 발견 시간 */}
                <FieldRow label={t("fd.fieldTime")}>
                  <span className="tabular-nums">{fmtTime(finding.ts)}</span>
                </FieldRow>
              </CardContent>
            </Card>
          </div>
        </TabsContent>

        {/* 체인 맵: 작업의 초기 노드에서 이 취약점 노드까지 이어지는 공격 체인 */}
        <TabsContent value="lineage" className="mt-0">
          <FindingLineageView findingId={finding.id} />
        </TabsContent>
      </div>
    </Tabs>
  );
}

// useSearchParams must sit under a Suspense boundary for static export.
export default function FindingDetailPage() {
  return (
    <React.Suspense fallback={null}>
      <FindingDetailInner />
    </React.Suspense>
  );
}

// FindingShots 취약점 현장 스크린샷(v0.4.9부터, v0.4.15에서 상호작용 재작업): 기본으로 접혀 있고,
// 서버 측 썸네일을 사용하며(원본이 너무 커서 수십 장을 한 번에 로드하면 이미지가 깨짐), 마우스를 올리면 확대되고
// 클릭하면 팝업에서 세부를 볼 수 있다. 다운로드는 팝업에 별도 버튼으로 둔다.
function FindingShots({ taskId, findingId }: { taskId?: string; findingId: string }) {
  const { t, tf } = useT();
  const [all, setAll] = React.useState<TaskArtifact[]>([]);
  const [expanded, setExpanded] = React.useState(false);
  const [preview, setPreview] = React.useState<TaskArtifact | null>(null);
  const [docPreview, setDocPreview] = React.useState<{ artifact: TaskArtifact; page: number } | null>(null);
  const [broken, setBroken] = React.useState<Record<number, boolean>>({});
  const [pickerOpen, setPickerOpen] = React.useState(false);
  const [pickSelected, setPickSelected] = React.useState<number[]>([]);
  const [picking, setPicking] = React.useState(false);
  const load = React.useCallback(() => {
    if (!taskId) return;
    api
      .taskArtifacts(taskId)
      .then(setAll)
      .catch(() => {});
  }, [taskId]);
  React.useEffect(() => {
    load();
  }, [load]);
  // 이 취약점에 속하는 이미지와 문서(v0.4.24): 작업 수준 증거는 여전히 작업 개요에서만 본다.
  const isDoc = (a: TaskArtifact) =>
    ["document", "spreadsheet", "presentation", "pdf"].includes(a.kind) ||
    /\.(docx?|xlsx?|pptx?|pdf|odt|ods|odp|csv|rtf)$/i.test(a.name);
  const own = all.filter((a) => String(a.finding_id ?? "") === findingId && (a.kind === "image" || isDoc(a)));
  const [dataPreview, setDataPreview] = React.useState<TaskArtifact | null>(null);
  const dataOwn = own.filter((a) => a.kind === "data" || a.kind === "log");
  const images = own.filter((a) => a.kind === "image");
  const docs = own.filter((a) => a.kind !== "image" && isDoc(a));
  // 이 취약점에 귀속됐지만 시각 증거가 아닌 첨부(JSON/로그/HTML). 빈 상태에서 이를 분명히 알려
  // 사용자가 “이 취약점에는 아무것도 남지 않았다”고 오해하지 않게 한다.
  const otherOwn = all.filter((a) => String(a.finding_id ?? "") === findingId && a.kind !== "image" && !isDoc(a));
  // 선택할 수 있는 작업 수준 증거(귀속되지 않은 이미지/문서).
  const candidates = all.filter((a) => !a.finding_id && (a.kind === "image" || isDoc(a)));
  const thumbUrl = (id: number) => `${api.artifactUrl(taskId!, id)}?thumb=1`;
  const fullUrl = (id: number) => api.artifactUrl(taskId!, id);
  const downloadUrl = (id: number) => `${api.artifactUrl(taskId!, id)}?download=1`;
  const previewUrl = (id: number, page: number) => api.artifactPreviewUrl(taskId!, id, page);
  const docLabel = (a: TaskArtifact) => {
    const ext = (a.name.split(".").pop() || "").toLowerCase();
    if (["doc", "docx", "odt", "rtf"].includes(ext) || a.kind === "document") return "Word";
    if (["xls", "xlsx", "ods", "csv"].includes(ext) || a.kind === "spreadsheet") return "Excel/CSV";
    if (["ppt", "pptx", "odp"].includes(ext) || a.kind === "presentation") return "PPT";
    if (ext === "pdf" || a.kind === "pdf") return "PDF";
    return a.kind;
  };
  const regeneratePreview = async (a: TaskArtifact) => {
    if (!taskId) return;
    try {
      await api.regenerateArtifactPreview(taskId, a.id);
      window.setTimeout(load, 1500);
    } catch (e) {
      toast.error((e as Error).message);
    }
  };
  const applyPick = async () => {
    if (!taskId || pickSelected.length === 0) return;
    setPicking(true);
    try {
      for (const id of pickSelected) {
        await api.updateTaskArtifact(taskId, id, Number(findingId));
      }
      toast.success(tfNow("findings.i033", "{length}개 증거를 이 취약점에 귀속했습니다", { length: pickSelected.length }));
      setPickSelected([]);
      setPickerOpen(false);
      load();
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setPicking(false);
    }
  };
  React.useEffect(() => {
    if (!expanded || !own.some((a) => a.preview_state === "pending")) return;
    const t = window.setInterval(load, 4000);
    return () => window.clearInterval(t);
  }, [expanded, own, load]);
  const pickerDialog = (
    <Dialog open={pickerOpen} onOpenChange={setPickerOpen}>
      <DialogContent className="max-w-5xl">
        <DialogHeader>
          <DialogTitle className="text-base">{t("fd.pickFromTask")}{tfNow("findings.i106", "(이 취약점에 귀속)")}</DialogTitle>
        </DialogHeader>
        {candidates.length === 0 ? (
          <p className="text-muted-foreground text-sm">
            {tfNow("findings.i107", "작업에 저작자 표시가 없는 이미지나 문서가 없습니다. 작업 개요의 \"증거 첨부\"로 이동하여 다른 취약점의 이미지를 다시 작업 수준으로 변경하거나 워커가 증거 수집을 계속할 때까지 기다립니다.")}
          </p>
        ) : (
          <>
            <div className="grid max-h-[60vh] grid-cols-2 gap-2 overflow-y-auto pr-1 sm:grid-cols-3 lg:grid-cols-5">
              {candidates.map((a) => {
                const checked = pickSelected.includes(a.id);
                return (
                  <label
                    key={a.id}
                    className={`relative flex cursor-pointer flex-col overflow-hidden rounded-md border text-left ${
                      checked ? "ring-2 ring-primary" : ""
                    }`}
                  >
                    <input
                      type="checkbox"
                      className="absolute top-1.5 left-1.5 z-10 size-4 accent-primary"
                      checked={checked}
                      onChange={() =>
                        setPickSelected((cur) => (cur.includes(a.id) ? cur.filter((x) => x !== a.id) : [...cur, a.id]))
                      }
                    />
                    <span className="flex aspect-[4/3] items-center justify-center bg-muted/40">
                      {a.kind === "image" ? (
                        // eslint-disable-next-line @next/next/no-img-element
                        <img
                          src={thumbUrl(a.id)}
                          alt={a.note || a.name}
                          loading="lazy"
                          className="h-full w-full object-cover"
                        />
                      ) : a.preview_state === "ready" ? (
                        // eslint-disable-next-line @next/next/no-img-element
                        <img
                          src={previewUrl(a.id, 1)}
                          alt={a.note || a.name}
                          loading="lazy"
                          className="h-full w-full object-cover object-top"
                        />
                      ) : (
                        <span className="p-2 text-center text-[11px] text-muted-foreground">
                          {a.preview_state === "pending"
                            ? tfNow("findings.i034", "미리보기 생성 중…")
                            : tfNow("findings.i035", "미리보기 없음")}
                        </span>
                      )}
                    </span>
                    <span className="line-clamp-2 bg-background/90 px-1.5 py-1 text-[10px]">
                      {a.kind === "image" ? "" : `${docLabel(a)} · `}
                      {a.name}
                    </span>
                  </label>
                );
              })}
            </div>
            <div className="flex items-center justify-between gap-2">
              <span className="text-muted-foreground text-xs">{tfNow("findings.i108", "선택됨")} {pickSelected.length} {tfNow("common.items", "건")}</span>
              <div className="flex gap-2">
                <Button size="sm" variant="ghost" onClick={() => setPickSelected([])}>
                  {tfNow("traffic.i001", "비우기")}
                </Button>
                <Button size="sm" disabled={picking || pickSelected.length === 0} onClick={() => void applyPick()}>
                  {picking ? tfNow("common.saving", "저장 중…") : tfNow("findings.i036", "이 취약점에 귀속")}
                </Button>
              </div>
            </div>
          </>
        )}
      </DialogContent>
    </Dialog>
  );
  if (!taskId) return null;
  if (own.length === 0) {
    return (
      <>
        <Card>
          <CardContent className="flex flex-wrap items-center justify-between gap-3 py-4 text-sm text-muted-foreground">
            <span>
              {otherOwn.length > 0
                ? tfNow("findings.i037", "이 취약점에는 {length}개의 데이터/로그 첨부가 있지만 미리볼 이미지나 문서가 없습니다.", {
                    length: otherOwn.length,
                  })
                : tfNow("findings.i038", "이 취약점 전용 스크린샷이나 문서가 아직 없습니다.")}
              {tfNow("findings.i109", "업무별 증거자료(대상홈페이지, 배치사진 등)는 업무개요의 \"증거첨부\"를 참조하시기 바랍니다. 또한 작업 증거에서 직접 선택하여 이 취약점의 원인으로 지정할 수도 있습니다.")}
            </span>
            <div className="flex items-center gap-2">
              {dataOwn.length > 0 ? (
                <Button size="sm" variant="default" onClick={() => setDataPreview(dataOwn[0])}>
                  {tfNow("findings.i110", "데이터 보기(")}{dataOwn.length}）
                </Button>
              ) : (
                <Button
                  size="sm"
                  variant="default"
                  onClick={() => {
                    setPickSelected([]);
                    setPickerOpen(true);
                  }}
                >
                  {t("fd.pickFromTask")}
                </Button>
              )}
              <Button size="sm" variant="outline" asChild>
                <Link href={`/function/tasks/detail?id=${taskId}&tab=overview`}>
                  {t("fd.viewTaskOverview")} <ArrowUpRightIcon className="size-3.5" />
                </Link>
              </Button>
            </div>
          </CardContent>
        </Card>
        {pickerDialog}
      </>
    );
  }
  return (
    <>
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-sm">
            {tf("fd.sceneEvidenceN", "현장 증거({n})", { n: own.length })}
            <span className="font-normal text-muted-foreground text-xs">
              {" "}
              {tfNow("findings.i111", "· 이 취약점에 속하는 이미지와 문서만 표시합니다(이미지")} {images.length} {tfNow("findings.i112", "/ 문서")} {docs.length}）
            </span>
            <Button
              size="sm"
              variant="ghost"
              className="ml-auto"
              onClick={() => {
                setPickSelected([]);
                setPickerOpen(true);
              }}
            >
              {t("fd.addEvidence")}
            </Button>
            <Button size="sm" variant="outline" onClick={() => setExpanded((v) => !v)}>
              {expanded ? tf("common.collapse", "접기") : t("fd.expandView")}
            </Button>
          </CardTitle>
        </CardHeader>

        {dataOwn.length > 0 && (
          <CardContent className="flex flex-col gap-2 border-t pt-4">
            <div className="text-muted-foreground text-xs">
              {tfNow("findings.i113", "데이터 증거(")}{dataOwn.length}{tfNow("findings.i114", "): \"데이터 보기\"를 클릭하여 온라인으로 읽거나(JSON/CSV에서 표로) 원본을 다운로드하세요.")}
            </div>
            <div className="flex flex-col divide-y rounded border">
              {dataOwn.map((a) => (
                <div key={a.id} className="flex min-w-0 items-center gap-2 px-3 py-2 text-sm">
                  <span className="shrink-0 rounded bg-muted px-1.5 py-0.5 text-muted-foreground text-xs">
                    {tfNow("findings.i039", "데이터")}
                  </span>
                  <span className="min-w-0 flex-1 truncate" title={a.note || a.name}>
                    {a.name}
                  </span>
                  <span className="shrink-0 text-muted-foreground text-xs">{(a.size_bytes / 1024).toFixed(0)}KB</span>
                  <Button size="sm" variant="outline" onClick={() => setDataPreview(a)}>
                    {tfNow("findings.i115", "데이터 보기")}
                  </Button>
                  <Button size="sm" variant="ghost" asChild>
                    <a href={`${api.artifactUrl(taskId!, a.id)}?download=1`}>{tfNow("findings.i040", "다운로드")}</a>
                  </Button>
                </div>
              ))}
            </div>
          </CardContent>
        )}
        {expanded && (
          <CardContent className="flex flex-col gap-3">
            {images.length > 0 && (
              <div className="grid grid-cols-3 gap-2 sm:grid-cols-4 lg:grid-cols-6">
                {images.map((a) => (
                  <button
                    key={a.id}
                    type="button"
                    onClick={() => setPreview(a)}
                    className="group relative aspect-square overflow-hidden rounded-md border bg-muted/40 text-left"
                    title={a.note || a.name}
                  >
                    {broken[a.id] ? (
                      <span className="flex h-full w-full flex-col items-center justify-center gap-1 p-2 text-center text-[11px] text-muted-foreground">
                        {tfNow("findings.i116", "미리보기 불가")}
                        <span className="line-clamp-2 break-all">{a.name}</span>
                      </span>
                    ) : (
                      // eslint-disable-next-line @next/next/no-img-element
                      <img
                        src={thumbUrl(a.id)}
                        alt={a.note || a.name}
                        loading="lazy"
                        onError={() => setBroken((b) => ({ ...b, [a.id]: true }))}
                        className="h-full w-full object-cover transition-transform duration-200 group-hover:scale-105"
                      />
                    )}
                    <span className="pointer-events-none absolute inset-x-0 bottom-0 line-clamp-1 bg-black/55 px-1.5 py-0.5 text-[10px] text-white">
                      {a.note || a.name}
                    </span>
                  </button>
                ))}
              </div>
            )}
            {docs.length > 0 && (
              <div className="grid grid-cols-2 gap-2 sm:grid-cols-3 lg:grid-cols-4">
                {docs.map((a) => {
                  const ready = a.preview_state === "ready" && (a.preview_pages ?? 0) > 0;
                  const stateText =
                    a.preview_state === "pending"
                      ? tfNow("findings.i034", "미리보기 생성 중…")
                      : a.preview_state === "failed"
                        ? tfNow("findings.i041", "미리보기 실패")
                        : a.preview_state === "skipped"
                          ? tfNow("findings.i042", "미리보기 미생성")
                          : tfNow("findings.i043", "클릭하여 미리보기 생성");
                  return (
                    <button
                      key={a.id}
                      type="button"
                      onClick={() => (ready ? setDocPreview({ artifact: a, page: 1 }) : void regeneratePreview(a))}
                      className="group relative flex aspect-[4/3] w-full flex-col overflow-hidden rounded-md border bg-muted/40 text-left"
                      title={a.preview_error || a.note || a.name}
                    >
                      {ready ? (
                        // eslint-disable-next-line @next/next/no-img-element
                        <img
                          src={previewUrl(a.id, 1)}
                          alt={a.note || a.name}
                          loading="lazy"
                          className="h-full w-full object-cover object-top transition-transform duration-200 group-hover:scale-105"
                        />
                      ) : (
                        <span className="flex h-full w-full flex-col items-center justify-center gap-1 p-3 text-center text-[11px] text-muted-foreground">
                          <FileDownIcon className="size-5" />
                          {stateText}
                          {a.preview_error ? <span className="line-clamp-2 break-all">{a.preview_error}</span> : null}
                        </span>
                      )}
                      <span className="pointer-events-none absolute inset-x-0 bottom-0 bg-black/60 px-1.5 py-0.5 text-[10px] text-white">
                        {docLabel(a)}
                        {ready ? tfNow("findings.i044", " · {previewPages}페이지", { previewPages: a.preview_pages }) : ""}{" "}
                        · {a.name}
                      </span>
                    </button>
                  );
                })}
              </div>
            )}
          </CardContent>
        )}
      </Card>
      <ZoomableImageDialog
        open={!!preview}
        onClose={() => setPreview(null)}
        src={preview ? fullUrl(preview.id) : ""}
        title={preview?.note || preview?.name || ""}
        description={preview ? `${preview.name} · ${(preview.size_bytes / 1024).toFixed(0)}KB` : ""}
        downloadUrl={preview ? `${fullUrl(preview.id)}?download=1` : ""}
      />
      {/* v0.4.53: 문서 페이지별 미리보기에 확대/축소 컴포넌트를 연결했다(작업 개요와 동일). 페이지를 넘기면 확대/축소가 자동으로 초기화된다. */}
      <ZoomableImageDialog
        open={!!docPreview}
        onClose={() => setDocPreview(null)}
        src={docPreview ? previewUrl(docPreview.artifact.id, docPreview.page) : ""}
        title={docPreview?.artifact.note || docPreview?.artifact.name || ""}
        description={
          docPreview
            ? tfNow("findings.i045", "{name} · {page}/{previewPages}페이지", {
                name: docPreview.artifact.name,
                page: docPreview.page,
                previewPages: docPreview.artifact.preview_pages ?? 0,
              })
            : ""
        }
        downloadUrl={docPreview ? downloadUrl(docPreview.artifact.id) : ""}
        footer={
          docPreview ? (
            <div className="flex items-center justify-center gap-2">
              <Button
                size="sm"
                variant="outline"
                disabled={docPreview.page <= 1}
                onClick={() => setDocPreview((cur) => (cur ? { ...cur, page: cur.page - 1 } : cur))}
              >
                <ChevronLeftIcon className="size-3.5" /> {tfNow("shell.i023", "이전 페이지")}
              </Button>
              <Button
                size="sm"
                variant="outline"
                disabled={docPreview.page >= (docPreview.artifact.preview_pages ?? 1)}
                onClick={() => setDocPreview((cur) => (cur ? { ...cur, page: cur.page + 1 } : cur))}
              >
                {tfNow("shell.i024", "다음 페이지")} <ChevronRightIcon className="size-3.5" />
              </Button>
            </div>
          ) : null
        }
      />
      {pickerDialog}
      <ArtifactDataViewerDialog
        taskId={taskId!}
        artifact={dataPreview}
        open={!!dataPreview}
        onClose={() => setDataPreview(null)}
      />
    </>
  );
}
