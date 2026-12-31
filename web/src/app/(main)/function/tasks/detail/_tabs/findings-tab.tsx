"use client";

import * as React from "react";

import Link from "next/link";

import { ArrowDownIcon, ArrowUpIcon, ArrowUpRightIcon, ChevronRightIcon } from "lucide-react";
import { toast } from "sonner";

import { EvidenceView } from "@/components/evidence-view";
import { FindingTrafficPanel } from "@/components/finding-traffic-panel";
import { StatusBadge } from "@/components/status-badge";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent } from "@/components/ui/card";
import { Select, SelectContent, SelectGroup, SelectItem, SelectTrigger } from "@/components/ui/select";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { api } from "@/lib/api";
import { findingDetailHref } from "@/lib/finding-navigation";
import { tfNow } from "@/lib/i18n/now";
import { useStoredSortPreference } from "@/lib/sort-preference";
import { statusMeta } from "@/lib/status";
import type { Finding, FindingStatus, Severity } from "@/lib/types";
import { cn } from "@/lib/utils";
import { displayBuiltinZh } from "@/lib/i18n/builtin-labels";

type FindingSortField = "time";

const FINDING_SORT_FIELDS: readonly FindingSortField[] = ["time"];
const FINDING_SORT_PREFERENCE_KEY = "artex-strike_task_findings_sort";

function findingLabel(finding: Finding): string {
  if (finding.name?.trim()) return finding.name;
  if (finding.vulnclass?.trim()) return displayBuiltinZh(finding.vulnclass);
  return tfNow("tasks.uncategorized", "미분류");
}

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

function Row({
  f,
  contextTaskId,
  onStatus,
}: {
  f: Finding;
  contextTaskId: string;
  onStatus: (f: Finding, next: FindingStatus) => void;
}) {
  const [open, setOpen] = React.useState(false);
  return (
    <div className="border-b last:border-b-0">
      <div className="flex w-full flex-col gap-2 px-4 py-3 text-sm hover:bg-accent/40 sm:flex-row sm:items-center sm:gap-3">
        <button
          type="button"
          onClick={() => setOpen((o) => !o)}
          className="flex min-w-0 flex-1 items-center gap-3 text-left"
        >
          <ChevronRightIcon
            className={cn("size-4 shrink-0 text-muted-foreground transition-transform", open && "rotate-90")}
          />
          <StatusBadge domain="severity" value={f.severity} dot />
          <div className="flex min-w-0 flex-1 flex-col gap-1">
            <div className="flex min-w-0 items-center gap-2">
              {/* #139: 잘린 취약점 이름에 마우스를 올리면 전체 제목과 심각도를 표시한다 */}
              <span className="truncate font-medium" title={`${findingLabel(f)} · ${f.severity}`}>
                {findingLabel(f)}
              </span>
              {f.inherited && f.source_task_id && (
                <Badge variant="outline" className="shrink-0">
                  {tfNow("tasks.i622", "원본 #")}{f.source_task_id} {tfNow("findings.i105", "· 읽기 전용")}
                </Badge>
              )}
            </div>
            <span className="truncate text-muted-foreground text-xs">{f.summary}</span>
          </div>
        </button>
        <div className="flex flex-wrap items-center gap-2 pl-7 sm:pl-0">
          <Badge variant="outline">{tfNow("findings.trafficEvidence", "트래픽 증거")} {f.traffic_count ?? 0} {tfNow("traffic.totalUnit", "건")}</Badge>
          {f.assets && f.assets.length > 0 && (
            <div className="hidden shrink-0 flex-wrap justify-end gap-1 sm:flex">
              {f.assets.slice(0, 2).map((a) => (
                <code
                  key={a.id}
                  className="max-w-[10rem] truncate rounded bg-muted px-1.5 py-0.5 font-mono text-xs"
                  title={`${a.type} · ${a.label}`}
                >
                  {a.label}
                </code>
              ))}
              {f.assets.length > 2 && <span className="text-muted-foreground text-xs">+{f.assets.length - 2}</span>}
            </div>
          )}
          {f.finding_id && !f.inherited ? (
            <Select value={f.status} onValueChange={(v) => onStatus(f, v as FindingStatus)}>
              <SelectTrigger size="sm" className="h-7 w-28 shrink-0 border-none px-1 shadow-none focus-visible:ring-0">
                <StatusBadge domain="finding" value={f.status} dot />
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
          ) : (
            <StatusBadge domain="finding" value={f.status} dot />
          )}
          <span className="hidden shrink-0 text-muted-foreground text-xs md:block">
            {new Date(f.ts).toLocaleString("zh-CN")}
          </span>
          {f.finding_id && (
            <Link
              href={findingDetailHref(f.finding_id, contextTaskId, "findings")}
              className="inline-flex shrink-0 items-center gap-0.5 text-muted-foreground text-xs hover:text-primary"
              title={tfNow("tasks.i083", "취약점 상세 보기")}
            >
              {tfNow("tasks.i625", "상세")}
              <ArrowUpRightIcon className="size-3" />
            </Link>
          )}
        </div>
      </div>
      {open && (
        <div className="bg-muted/30 px-4 pb-4 pl-11">
          {/* 제목과 요약은 행 머리에서 잘린다. 펼치면 먼저 전체 내용을 보여 준 뒤
              패킷과 원본 증거로 넘어가, 한 문장을 다 읽으려고 상세 페이지까지 가지 않게 한다. */}
          <div className="mb-3 flex min-w-0 flex-col gap-1">
            <div className="break-words font-medium">{findingLabel(f)}</div>
            {f.summary && <p className="whitespace-pre-wrap break-words text-muted-foreground text-xs">{f.summary}</p>}
          </div>
          {f.finding_id ? (
            <>
              {/* 패킷 뷰어를 인라인 펼침에 바로 넣는다(사용자 피드백: 예전에는 발견 항목 상세 페이지로 가야 볼 수 있었고
                  여기에는 evidence JSON 덩어리만 있었다. 이제 펼치면 바로 요청/응답 패킷이 보인다). */}
              <div className="mb-3">
                <FindingTrafficPanel
                  findingId={String(f.finding_id)}
                  contextTask={contextTaskId}
                  readOnly={f.inherited}
                  onChanged={() => {
                    /* 행 내 펼침은 바깥 목록을 새로 고칠 필요가 없다 */
                  }}
                />
              </div>
              <details className="group">
                <summary className="cursor-pointer font-medium text-muted-foreground text-xs select-none group-open:mb-1">
                  {tfNow("tasks.i626", "원본 증거 / PoC")}
                  <span className="ml-1 font-normal text-muted-foreground/70 group-open:hidden">
                    {tfNow("tasks.i084", "(펼치기)")}
                  </span>
                  <span className="ml-1 hidden font-normal text-muted-foreground/70 group-open:inline">
                    {tfNow("tasks.i085", "(접기)")}
                  </span>
                </summary>
                <div className="mt-1 min-w-0">
                  <EvidenceView text={f.evidence} />
                </div>
              </details>
            </>
          ) : (
            <>
              <div className="mb-1 font-medium text-muted-foreground text-xs">
                {tfNow("fd.evidencePoc", "증거 / PoC")}
              </div>
              <div className="min-w-0">
                <EvidenceView text={f.evidence} />
              </div>
            </>
          )}
        </div>
      )}
    </div>
  );
}

export function FindingsTab({ taskId }: { taskId: string }) {
  const [findings, setFindings] = React.useState<Finding[]>([]);
  // #139: 등급 필터(작업 상세·발견 항목 tab에는 이전까지 필터 컨트롤이 없었다).
  const [severityFilter, setSeverityFilter] = React.useState<"all" | Severity>("all");
  const [sortPreference, setSortPreference] = useStoredSortPreference(
    FINDING_SORT_PREFERENCE_KEY,
    FINDING_SORT_FIELDS,
    "time",
    "desc",
  );

  React.useEffect(() => {
    let active = true;
    const load = () => {
      api
        .findings(taskId)
        .then((fs) => {
          if (active) setFindings(fs);
        })
        .catch(() => {
          // Keep the last successful snapshot during transient refresh failures.
        });
    };
    load();
    const t = setInterval(load, 3000);
    return () => {
      active = false;
      clearInterval(t);
    };
  }, [taskId]);

  const onStatus = React.useCallback(async (f: Finding, next: FindingStatus) => {
    if (f.inherited || !f.finding_id || next === f.status) return;
    const prev = f.status;
    setFindings((cur) => cur.map((x) => (x.id === f.id ? { ...x, status: next } : x)));
    try {
      await api.setFindingStatus(f.finding_id, next);
      toast.success(tfNow("findings.i049", "「{label}」(으)로 표시됨", { label: statusMeta("finding", next).label }));
    } catch (e) {
      setFindings((cur) => cur.map((x) => (x.id === f.id ? { ...x, status: prev } : x)));
      toast.error(tfNow("findings.i028", "업데이트 실패: {message}", { message: (e as Error).message }));
    }
  }, []);

  // 이 작업의 발견 항목과 【상속받은】 발견 항목은 나눠야 한다.
  //
  // 이유: 파생 작업은 원본 작업의 **종료된 발견 항목 전부**를 상속한다. 실측 결과 작업 4의 API는
  // 273건을 반환했는데 그중 214건이 inherited(작업 3에서 옴)이고 작업 4가 직접 보고한 것은 59건뿐이었다.
  // 예전에는 둘이 같은 목록에 평평하게 나열되고, 상속 항목은 제목 아랫줄의 '출처 #3 · 읽기 전용'이라는 작은 글씨로만
  // 구분됐다. 두 작업의 이름은 같은 긴 접두사를 공유하다 잘려서 어느 것이 이 작업이 보고한 것이고
  // 어느 것이 원본 작업에서 상속한 것인지 눈으로 구분하기 어려웠다.
  //
  // 상속 자체는 유용하므로(중복 작업 감소, 결론 재사용) 백엔드 로직은 건드리지 않는다. 여기서는
  // **프런트엔드 보기를 작업별로 나누는 것**만 해결한다. 상속분은 별도 그룹으로 접고 기본은 닫힌 상태다.
  const sortedFindings = React.useMemo(
    () =>
      findings
        .filter((f) => f.task_id === taskId || f.inherited)
        .filter((f) => severityFilter === "all" || f.severity === severityFilter)
        .sort((a, b) => {
          const compared = Date.parse(a.ts) - Date.parse(b.ts);
          if (compared !== 0) return sortPreference.direction === "asc" ? compared : -compared;
          return b.id.localeCompare(a.id, undefined, { numeric: true });
        }),
    [findings, taskId, severityFilter, sortPreference.direction],
  );
  const ownItems = React.useMemo(() => sortedFindings.filter((f) => !f.inherited), [sortedFindings]);
  // 상속분은 출처 작업별로 묶는다.
  const inheritedGroups = React.useMemo(() => {
    const bySource = new Map<string, Finding[]>();
    for (const f of sortedFindings) {
      if (!f.inherited) continue;
      const src = String(f.source_task_id ?? "");
      const list = bySource.get(src);
      if (list) list.push(f);
      else bySource.set(src, [f]);
    }
    return [...bySource.entries()].map(([sourceTaskId, items]) => ({ sourceTaskId, items }));
  }, [sortedFindings]);
  const [expandedInherited, setExpandedInherited] = React.useState<Record<string, boolean>>({});

  return (
    <Card className="overflow-hidden py-0">
      <CardContent className="px-0">
        {/* #139: 등급 필터(상속 그룹을 포함해 이 tab의 모든 항목에 적용) */}
        <div className="flex flex-wrap items-center gap-2 border-b bg-muted/30 px-4 py-2 text-xs">
          <span className="text-muted-foreground">{tfNow("tasks.i086", "심각도")}</span>
          <ToggleGroup
            type="single"
            spacing={0}
            size="sm"
            variant="outline"
            value={severityFilter}
            onValueChange={(value) => value && setSeverityFilter(value as "all" | Severity)}
          >
            <ToggleGroupItem value="all" aria-label={tfNow("tasks.i087", "모든 심각도로 필터")}>
              {tfNow("common.all", "전체")}
            </ToggleGroupItem>
            {(
              [
                ["critical", tfNow("status.severity.critical", "치명")],
                ["high", tfNow("status.severity.high", "높음")],
                ["medium", tfNow("status.severity.medium", "중간")],
                ["low", tfNow("status.severity.low", "낮음")],
              ] as const
            ).map(([val, label]) => (
              <ToggleGroupItem
                key={val}
                value={val}
                aria-label={tfNow("tasks.i088", "{label} 심각도로 필터", { label: label })}
              >
                {label}
              </ToggleGroupItem>
            ))}
          </ToggleGroup>
          {severityFilter !== "all" && (
            <span className="text-muted-foreground">{tfNow("tasks.i627", "이 작업에서")} {ownItems.length} {tfNow("tasks.i628", "기사(상속된 그룹화도 적용됨)")}</span>
          )}
        </div>
        <div className="flex items-center border-b px-4 py-2 text-muted-foreground text-xs">
          <span className="min-w-0 flex-1">{tfNow("tasks.table.findings", "탐지")}</span>
          <button
            type="button"
            className="inline-flex items-center gap-1 outline-none focus-visible:underline"
            aria-label={tfNow("tasks.i089", "발견 시간 {asc}, 클릭 시 정렬 전환", {
              asc: sortPreference.direction === "asc" ? tfNow("tasks.i090", "오름차순") : tfNow("tasks.i091", "내림차순"),
            })}
            onClick={() =>
              setSortPreference((current) => ({
                field: "time",
                direction: current.direction === "asc" ? "desc" : "asc",
              }))
            }
          >
            <span>{tfNow("fd.fieldTime", "발견 시각")}</span>
            {sortPreference.direction === "asc" ? (
              <ArrowUpIcon className="size-3.5" />
            ) : (
              <ArrowDownIcon className="size-3.5" />
            )}
          </button>
        </div>
        {ownItems.map((f) => (
          <Row key={f.id} f={f} contextTaskId={taskId} onStatus={onStatus} />
        ))}
        {/* 상속받은 발견 항목(다른 작업에서 옴)은 별도 그룹으로 접으며 기본은 닫힌 상태다. */}
        {inheritedGroups.map((group) => {
          const expanded = expandedInherited[group.sourceTaskId] ?? false;
          return (
            <div key={`inh-${group.sourceTaskId}`}>
              <button
                type="button"
                onClick={() =>
                  setExpandedInherited((prev) => ({
                    ...prev,
                    [group.sourceTaskId]: !expanded,
                  }))
                }
                className="flex w-full items-center gap-2 border-b bg-muted/30 px-4 py-2 text-left text-xs text-muted-foreground hover:bg-accent/40"
                aria-expanded={expanded}
              >
                <ChevronRightIcon className={cn("size-3.5 shrink-0 transition-transform", expanded && "rotate-90")} />
                <span className="min-w-0 flex-1 truncate">
                  {tfNow("tasks.i629", "작업 #의")}{group.sourceTaskId} {tfNow("tasks.i630", "의 과거 발견(")}{group.items.length} {tfNow("tasks.i631", "건 · 읽기 전용)")}
                </span>
              </button>
              {expanded && group.items.map((f) => <Row key={f.id} f={f} contextTaskId={taskId} onStatus={onStatus} />)}
            </div>
          );
        })}
        {ownItems.length === 0 && inheritedGroups.length === 0 && (
          <p className="px-4 py-8 text-center text-muted-foreground text-sm">
            {tfNow("tasks.i092", "이 작업 및 직접 연결된 작업에 확정된 발견 없음.")}
          </p>
        )}
      </CardContent>
    </Card>
  );
}
