"use client";

import * as React from "react";

import Link from "next/link";

import {
  ArrowUpRightIcon,
  ChevronRightIcon,
  FileTextIcon,
  FlaskConicalIcon,
  RotateCcwIcon,
  ShieldAlertIcon,
  Trash2Icon,
} from "lucide-react";

import { CopyButton } from "@/components/copy-button";
import { EvidenceView } from "@/components/evidence-view";
import { Markdown } from "@/components/markdown";
import { StatusBadge } from "@/components/status-badge";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "@/components/ui/alert-dialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Spinner } from "@/components/ui/spinner";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { useT } from "@/lib/i18n/i18n-provider";
import { displayBuiltinZh } from "@/lib/i18n/builtin-labels";
import { tfNow } from "@/lib/i18n/now";
import { statusMeta } from "@/lib/status";
import type { ActiveFindingRetest, Finding, FindingStatus, Severity } from "@/lib/types";
import { cn } from "@/lib/utils";

export const SEVERITIES: Severity[] = ["critical", "high", "medium", "low"];

export const FINDING_STATUSES: FindingStatus[] = [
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

export const UNASSIGNED_TASK = "__unassigned__";

// 인라인 편집 버퍼: 현재 펼친 행의 이름/유형/심각도.
export interface FindingEdit {
  name: string;
  vulnclass: string;
  severity: Severity;
}

export type FindingReport = { status: "loading" | "done" | "error"; text: string };

// Exploration node ids are only unique inside a task. Prefer the persisted
// finding id and otherwise namespace the node id by task so editing one group
// cannot update a similarly-named node in another expanded group.
export function findingRowKey(finding: Finding): string {
  if (finding.finding_id) return `finding:${finding.finding_id}`;
  return `node:${finding.task_id ?? UNASSIGNED_TASK}:${finding.id}`;
}

export function isSameFinding(left: Finding, right: Finding): boolean {
  return findingRowKey(left) === findingRowKey(right);
}

export function fmtTime(ts: string) {
  return new Date(ts).toLocaleString("zh-CN", {
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
  });
}

const COLUMN_COUNT = 9;

interface FindingsTableProps {
  items: Finding[];
  selectedIds: Set<string>;
  onToggleSelected: (id: string, checked: boolean) => void;
  onToggleSelectedPage: (ids: string[], checked: boolean) => void;
  /** 현재 펼친 행의 findingRowKey. null = 모두 접힘. */
  expandedKey: string | null;
  onToggleRow: (finding: Finding) => void;
  reports: Record<string, FindingReport>;
  edit: FindingEdit | null;
  onEditChange: React.Dispatch<React.SetStateAction<FindingEdit | null>>;
  saving: boolean;
  onSave: (finding: Finding) => void;
  onStatusChange: (finding: Finding, next: FindingStatus) => void;
  onRetest: (finding: Finding) => void;
  activeRetests: Record<string, ActiveFindingRetest>;
  onDeepen: (finding: Finding) => void;
  onDelete: (finding: Finding) => void;
  /** 전체 선택 체크박스의 접근성 라벨. 평면 뷰와 그룹 뷰의 문구가 다르다. */
  selectAllLabel?: string;
}

// FindingsTable은 발견 항목 목록의 표 본문이다. 평면 뷰와 작업별 그룹 뷰가 같은 행 렌더링을 공유하며
// (선택 / 인라인 펼침 / 인라인 이름·상태 변경 / 재검증 / 심화 / 삭제), 차이는 바깥 컨테이너와 페이지네이션뿐이다.
export function FindingsTable({
  items,
  selectedIds,
  onToggleSelected,
  onToggleSelectedPage,
  expandedKey,
  onToggleRow,
  reports,
  edit,
  onEditChange,
  saving,
  onSave,
  onStatusChange,
  onRetest,
  activeRetests,
  onDeepen,
  onDelete,
  selectAllLabel = tfNow("findings.selectAllPage", "현재 페이지 전체 선택"),
}: FindingsTableProps) {
  const { t } = useT();
  const selectableIds = items.map((finding) => finding.finding_id).filter((id): id is string => Boolean(id));
  const selectedCount = selectableIds.filter((id) => selectedIds.has(id)).length;
  let headerChecked: boolean | "indeterminate" = false;
  if (selectableIds.length > 0 && selectedCount === selectableIds.length) {
    headerChecked = true;
  } else if (selectedCount > 0) {
    headerChecked = "indeterminate";
  }

  return (
    /* 고정 열 너비로 펼친 내용이 표를 넓히지 않게 한다. 좁은 화면에서는 표 내부에서만 가로로 스크롤한다. */
    <Table className="min-w-0 table-fixed md:min-w-[60rem]">
      <TableHeader>
        <TableRow>
          <TableHead className="w-8">
            <Checkbox
              checked={headerChecked}
              onCheckedChange={(checked) => onToggleSelectedPage(selectableIds, checked === true)}
              aria-label={selectAllLabel}
            />
          </TableHead>
          <TableHead className="w-8" />
          <TableHead className="w-20">{t("findings.col.severity")}</TableHead>
          <TableHead>{t("findings.col.name")}</TableHead>
          <TableHead className="hidden w-44 md:table-cell">{t("findings.col.asset")}</TableHead>
          <TableHead className="w-28">{t("common.status")}</TableHead>
          <TableHead className="hidden w-48 md:table-cell">{t("findings.col.task")}</TableHead>
          <TableHead className="hidden w-24 md:table-cell">{t("findings.col.time")}</TableHead>
          <TableHead className="hidden w-48 md:table-cell">{t("common.actions")}</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {items.map((f) => {
          const rowKey = findingRowKey(f);
          const open = expandedKey === rowKey;
          const retest = f.finding_id ? activeRetests[f.finding_id] : undefined;
          return (
            <React.Fragment key={rowKey}>
              <TableRow
                className="cursor-pointer"
                role="button"
                tabIndex={0}
                aria-expanded={open}
                onClick={() => onToggleRow(f)}
                onKeyDown={(event) => {
                  if (event.target !== event.currentTarget || (event.key !== "Enter" && event.key !== " ")) return;
                  event.preventDefault();
                  onToggleRow(f);
                }}
              >
                <TableCell onClick={(e) => e.stopPropagation()}>
                  {f.finding_id && (
                    <Checkbox
                      checked={selectedIds.has(f.finding_id)}
                      onCheckedChange={(c) => onToggleSelected(f.finding_id as string, c === true)}
                      aria-label={tfNow("findings.i012", "이 취약점 선택")}
                    />
                  )}
                </TableCell>
                <TableCell>
                  <ChevronRightIcon
                    className={cn("size-4 text-muted-foreground transition-transform", open && "rotate-90")}
                  />
                </TableCell>
                <TableCell>
                  <StatusBadge domain="severity" value={f.severity} dot />
                </TableCell>
                <TableCell className="max-w-md">
                  <div className="flex min-w-0 flex-col gap-0.5">
                    {f.finding_id ? (
                      <Link
                        href={`/function/findings/detail?id=${f.finding_id}`}
                        onClick={(e) => e.stopPropagation()}
                        className="truncate font-medium hover:text-primary hover:underline"
                        title={tfNow("findings.i013", "발견 상세 보기")}
                      >
                        {f.name || displayBuiltinZh(f.vulnclass) || t("findings.unclassified")}
                      </Link>
                    ) : (
                      <span className="truncate font-medium">
                        {f.name || displayBuiltinZh(f.vulnclass) || t("findings.unclassified")}
                      </span>
                    )}
                    <span className="truncate text-muted-foreground text-xs">{f.summary}</span>
                    <Badge variant="outline">
                      {t("findings.trafficEvidence")} {f.traffic_count ?? 0}
                    </Badge>
                  </div>
                </TableCell>
                <TableCell className="hidden md:table-cell">
                  {f.assets && f.assets.length > 0 ? (
                    <div className="flex flex-wrap gap-1">
                      {f.assets.slice(0, 3).map((a) => (
                        <code
                          key={a.id}
                          className="max-w-full truncate rounded bg-muted px-1.5 py-0.5 font-mono text-xs"
                          title={`${a.type} · ${a.label}`}
                        >
                          {a.label}
                        </code>
                      ))}
                      {f.assets.length > 3 && (
                        <span className="text-muted-foreground text-xs">+{f.assets.length - 3}</span>
                      )}
                    </div>
                  ) : (
                    <span className="text-muted-foreground">—</span>
                  )}
                </TableCell>
                <TableCell onClick={(e) => e.stopPropagation()}>
                  {f.finding_id ? (
                    <Select value={f.status} onValueChange={(v) => onStatusChange(f, v as FindingStatus)}>
                      <SelectTrigger size="sm" className="h-7 w-full border-none px-1 shadow-none focus-visible:ring-0">
                        <StatusBadge domain="finding" value={f.status} dot />
                      </SelectTrigger>
                      <SelectContent position="popper" align="end">
                        {FINDING_STATUSES.map((st) => (
                          <SelectItem key={st} value={st}>
                            {t(`status.finding.${st}`)}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  ) : (
                    <StatusBadge domain="finding" value={f.status} dot />
                  )}
                </TableCell>
                <TableCell className="hidden md:table-cell">
                  {f.task_id ? (
                    <Link
                      href={`/function/tasks/detail?id=${f.task_id}`}
                      onClick={(e) => e.stopPropagation()}
                      className="inline-flex max-w-full items-center gap-1 text-primary hover:underline"
                      title={f.task_description}
                    >
                      {/* 작업 id는 반드시 표시해야 하며 잘려서도 안 된다. 두 작업의 이름은
                          접두부가 완전히 같을 수 있고(긴 작업 이름인 경우),
                          열 너비도 w-32뿐이라 설명만 표시하면 두 행이 똑같아 보여
                          이 발견 항목이 어느 작업에 속하는지 전혀 구분할 수 없다. */}
                      <span className="shrink-0 font-mono text-xs">#{f.task_id}</span>
                      <span className="truncate">{f.task_description}</span>
                      <ArrowUpRightIcon className="size-3 shrink-0" />
                    </Link>
                  ) : (
                    <span className="text-muted-foreground">—</span>
                  )}
                </TableCell>
                <TableCell className="hidden text-muted-foreground text-xs tabular-nums md:table-cell">
                  {fmtTime(f.ts)}
                </TableCell>
                <TableCell className="hidden md:table-cell" onClick={(e) => e.stopPropagation()}>
                  <div className="flex items-center gap-1">
                    {retest ? (
                      <Button asChild size="sm" variant="ghost">
                        <Link href={`/chat?c=${retest.conversation_id}`} title={t("findings.retestingTitle")}>
                          <Spinner data-icon="inline-start" />
                          {t("findings.retesting")}
                        </Link>
                      </Button>
                    ) : null}
                    {!retest && f.finding_id && !f.inherited ? (
                      <Button size="sm" variant="ghost" onClick={() => onRetest(f)} title={t("findings.retestTitle")}>
                        <RotateCcwIcon data-icon="inline-start" />
                        {t("findings.retest")}
                      </Button>
                    ) : null}
                    {f.finding_id && f.task_id && (
                      <Button size="sm" variant="ghost" onClick={() => onDeepen(f)}>
                        <FlaskConicalIcon data-icon="inline-start" />
                        {t("findings.deepen")}
                      </Button>
                    )}
                    {f.finding_id && (
                      <AlertDialog>
                        <AlertDialogTrigger asChild>
                          <Button
                            size="icon"
                            variant="ghost"
                            className="size-7 text-muted-foreground hover:text-destructive"
                            aria-label={t("findings.deleteFinding")}
                          >
                            <Trash2Icon className="size-4" />
                          </Button>
                        </AlertDialogTrigger>
                        <AlertDialogContent>
                          <AlertDialogHeader>
                            <AlertDialogTitle>{tfNow("findings.i014", "이 취약점을 삭제할까요?")}</AlertDialogTitle>
                            <AlertDialogDescription className="break-words">
                              「
                              <span className="break-all">
                                {f.name || displayBuiltinZh(f.vulnclass) || f.summary || `#${f.finding_id}`}
                              </span>
                              {tfNow("findings.i130", "\"가 영구적으로 삭제되어 검색 목록, 작업 검색 탭 및 탐색 지도에서 제거됩니다. 이 작업은 취소할 수 없습니다.")}
                            </AlertDialogDescription>
                          </AlertDialogHeader>
                          <AlertDialogFooter>
                            <AlertDialogCancel>{tfNow("common.cancel", "취소")}</AlertDialogCancel>
                            <AlertDialogAction onClick={() => onDelete(f)}>
                              {tfNow("common.delete", "삭제")}
                            </AlertDialogAction>
                          </AlertDialogFooter>
                        </AlertDialogContent>
                      </AlertDialog>
                    )}
                  </div>
                </TableCell>
              </TableRow>
              {open && (
                <TableRow className="hover:bg-transparent">
                  {/* whitespace-normal로 TableCell의 기본 nowrap을 덮어쓴다. 그러지 않으면 펼침 영역의 텍스트가
                      강제로 한 줄이 되어 셀 밖으로 넘친다. */}
                  <TableCell colSpan={COLUMN_COUNT} className="whitespace-normal bg-muted/30">
                    <div className="flex min-w-0 flex-col gap-2 px-2 py-1">
                      {/* 행 머리는 열 너비 때문에 제목과 요약을 자른다. 펼치면 전체를 보여 정보가 빠지지 않게 한다. */}
                      <div className="flex min-w-0 flex-col gap-1">
                        <div className="break-words font-medium">
                          {f.name || displayBuiltinZh(f.vulnclass) || tfNow("tasks.uncategorized", "미분류")}
                        </div>
                        {f.summary && (
                          <p className="whitespace-pre-wrap break-words text-muted-foreground text-xs">{f.summary}</p>
                        )}
                      </div>
                      {/* 인라인 편집: 이름/유형/심각도를 수정하고 저장할 수 있다(독립 finding 행만). */}
                      {f.finding_id && edit && (
                        <div className="flex flex-wrap items-end gap-3 rounded-md border bg-background px-3 py-2.5">
                          <div className="flex min-w-[12rem] flex-1 flex-col gap-1">
                            <Label className="text-muted-foreground text-xs">
                              {tfNow("findings.col.name", "취약점 이름")}
                            </Label>
                            <Input
                              value={edit.name}
                              onChange={(e) => onEditChange((s) => (s ? { ...s, name: e.target.value } : s))}
                              placeholder={tfNow("findings.i015", "읽기용 제목, 비우면 유형으로 대체")}
                            />
                          </div>
                          <div className="flex min-w-[10rem] flex-col gap-1">
                            <Label className="text-muted-foreground text-xs">{tfNow("findings.i016", "유형")}</Label>
                            <Input
                              value={edit.vulnclass}
                              onChange={(e) => onEditChange((s) => (s ? { ...s, vulnclass: e.target.value } : s))}
                              placeholder={tfNow("findings.i017", "예: SQL Injection")}
                            />
                          </div>
                          <div className="flex flex-col gap-1">
                            <Label className="text-muted-foreground text-xs">
                              {tfNow("fd.fieldSeverity", "심각도")}
                            </Label>
                            <Select
                              value={edit.severity}
                              onValueChange={(v) => onEditChange((s) => (s ? { ...s, severity: v as Severity } : s))}
                            >
                              <SelectTrigger size="sm" className="w-28">
                                <SelectValue />
                              </SelectTrigger>
                              <SelectContent>
                                {SEVERITIES.map((sv) => (
                                  <SelectItem key={sv} value={sv}>
                                    {statusMeta("severity", sv).label}
                                  </SelectItem>
                                ))}
                              </SelectContent>
                            </Select>
                          </div>
                          <Button size="sm" disabled={saving} onClick={() => onSave(f)}>
                            {saving ? tfNow("common.saving", "저장 중…") : tfNow("common.save", "저장")}
                          </Button>
                        </div>
                      )}
                      <div className="flex flex-wrap items-center gap-2 text-muted-foreground text-xs">
                        <ShieldAlertIcon className="size-3.5" />
                        {tfNow("kb.i005", "증거")}
                        {f.vulnclass && (
                          <span>
                            {tfNow("findings.i131", "· 유형:")}
                            <code className="rounded bg-muted px-1.5 py-0.5 font-mono">{displayBuiltinZh(f.vulnclass)}</code>
                          </span>
                        )}
                        {f.param_id && <code className="rounded bg-muted px-1.5 py-0.5 font-mono">{f.param_id}</code>}
                        {f.assets && f.assets.length > 0 && (
                          <span className="flex flex-wrap items-center gap-1">
                            {tfNow("findings.i132", "· 자산:")}
                            {f.assets.map((a) => (
                              <code key={a.id} className="rounded bg-muted px-1.5 py-0.5 font-mono" title={a.type}>
                                {a.label}
                              </code>
                            ))}
                          </span>
                        )}
                      </div>
                      <div className="min-w-0">
                        <EvidenceView text={f.evidence} />
                      </div>

                      {/* 상세 보고서(Markdown): 펼칠 때 finding_id로 지연 로드하여 상세 페이지에 들어가지 않고도 볼 수 있다. */}
                      {f.finding_id && (
                        <div className="flex flex-col gap-1.5">
                          <div className="flex items-center justify-between gap-2 text-muted-foreground text-xs">
                            <span className="flex items-center gap-2">
                              <FileTextIcon className="size-3.5" />
                              {tfNow("fd.report", "상세 보고서")}
                            </span>
                            {reports[rowKey]?.status === "done" && reports[rowKey]?.text.trim() && (
                              <CopyButton
                                text={reports[rowKey]?.text}
                                successMessage={tfNow("findings.i018", "상세 보고서 복사됨")}
                                variant="ghost"
                                className="h-6 px-2 text-xs"
                              />
                            )}
                          </div>
                          {(() => {
                            const rep = reports[rowKey];
                            if (!rep || rep.status === "loading")
                              return (
                                <p className="text-muted-foreground text-xs">{tfNow("common.loading", "불러오는 중…")}</p>
                              );
                            if (rep.status === "error")
                              return (
                                <p className="text-muted-foreground text-xs">
                                  {tfNow("findings.i019", "보고서 로드 실패.")}
                                </p>
                              );
                            if (!rep.text.trim())
                              return (
                                <p className="text-muted-foreground text-xs">
                                  {tfNow("fd.noReport", "아직 상세 보고서가 없습니다.")}
                                </p>
                              );
                            return (
                              // break-words는 단락/목록에 상속된다. pre에는 별도로
                              // whitespace-pre-wrap을 추가해 코드 블록도 줄바꿈한다. 그러지 않으면 긴 코드 줄/긴 URL이
                              // colSpan 셀을 넓혀 표 전체에 가로 스크롤바가 생긴다.
                              <div className="min-w-0 break-words rounded-md border bg-background px-3 py-2 [&_pre]:whitespace-pre-wrap">
                                <Markdown text={rep.text} />
                              </div>
                            );
                          })()}
                        </div>
                      )}
                    </div>
                  </TableCell>
                </TableRow>
              )}
            </React.Fragment>
          );
        })}
        {items.length === 0 && (
          <TableRow>
            <TableCell colSpan={COLUMN_COUNT} className="py-12 text-center text-muted-foreground text-sm">
              {tfNow("findings.i060", "일치하는 발견이 없습니다.")}
            </TableCell>
          </TableRow>
        )}
      </TableBody>
    </Table>
  );
}
