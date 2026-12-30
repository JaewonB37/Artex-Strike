"use client";

import * as React from "react";

import { BarChart3Icon, ChevronLeftIcon, ChevronRightIcon, Loader2Icon, SearchIcon, TerminalIcon } from "lucide-react";

import { PageHeader } from "@/components/page-header";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { api } from "@/lib/api";
import { tfNow } from "@/lib/i18n/now";
import type { CommandRecord, ToolStat } from "@/lib/types";
import { cn } from "@/lib/utils";

function fmtTime(ts: string) {
  return new Date(ts).toLocaleString("zh-CN", {
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
  });
}

// toolInput renders a tool's raw input for display. Bash's {"command":"..."} is
// unwrapped to the bare command; other tools show their pretty-printed JSON args.
function toolInput(raw: string): string {
  try {
    const obj = JSON.parse(raw);
    if (obj && typeof obj.command === "string") return obj.command;
    return JSON.stringify(obj, null, 2);
  } catch {
    /* not JSON */
  }
  return raw;
}

// truncate clips a string to maxLen characters.
function truncate(s: string, maxLen: number): string {
  const first = s.split("\n")[0]; // single-line preview
  if (first.length <= maxLen) return first;
  return `${first.slice(0, maxLen)}…`;
}

const PAGE_SIZES = [25, 50, 100];
const CMD_MAX_LEN = 80;

export default function CommandsPage() {
  const [page, setPage] = React.useState(0);
  const [size, setSize] = React.useState(50);
  const [query, setQuery] = React.useState("");
  const [queryQ, setQueryQ] = React.useState("");
  const [taskFilter, setTaskFilter] = React.useState("");

  const [commands, setCommands] = React.useState<CommandRecord[]>([]);
  const [total, setTotal] = React.useState(0);
  const [loading, setLoading] = React.useState(false);

  // 도구별 호출 횟수. 대화상자를 열 때만 가져온다(집계 쿼리가 한 번 더 들므로 페이지를 넘길 때마다 비용을 치를 필요가 없음).
  const [statsOpen, setStatsOpen] = React.useState(false);
  const [stats, setStats] = React.useState<ToolStat[]>([]);
  const [statsLoading, setStatsLoading] = React.useState(false);

  // Selected execution is rendered in a right-side detail sheet.
  const [selected, setSelected] = React.useState<CommandRecord | null>(null);

  // Debounce search input.
  React.useEffect(() => {
    const t = setTimeout(() => setQueryQ(query.trim()), 300);
    return () => clearTimeout(t);
  }, [query]);

  // Reset page on filter change.
  // biome-ignore lint/correctness/useExhaustiveDependencies: every filter change intentionally resets pagination.
  React.useEffect(() => {
    setPage(0);
  }, [queryQ, taskFilter, size]);

  // Load data.
  React.useEffect(() => {
    let alive = true;
    setLoading(true);
    api
      .commands({ task: taskFilter || undefined, q: queryQ || undefined, page, size })
      .then((r) => {
        if (!alive) return;
        setCommands(r.commands ?? []);
        setTotal(r.total ?? 0);
      })
      .catch(() => {
        if (!alive) return;
        setCommands([]);
        setTotal(0);
      })
      .finally(() => alive && setLoading(false));
    return () => {
      alive = false;
    };
  }, [page, size, queryQ, taskFilter]);

  // 통계는 필터 조건을 따르므로 표와 같은 기록 묶음을 나타낸다(단, 페이지로 나누지 않음).
  React.useEffect(() => {
    if (!statsOpen) return;
    let alive = true;
    setStatsLoading(true);
    api
      .commandStats({ task: taskFilter || undefined, q: queryQ || undefined })
      .then((r) => alive && setStats(r.stats ?? []))
      .catch(() => alive && setStats([]))
      .finally(() => alive && setStatsLoading(false));
    return () => {
      alive = false;
    };
  }, [statsOpen, queryQ, taskFilter]);

  const statsTotal = stats.reduce((n, s) => n + s.total, 0);
  const statsErrors = stats.reduce((n, s) => n + s.errors, 0);
  const statsMax = stats.reduce((n, s) => Math.max(n, s.total), 0);
  const totalPages = Math.max(1, Math.ceil(total / size));
  const rangeStart = total === 0 ? 0 : page * size + 1;
  const rangeEnd = page * size + commands.length;

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-4 lg:h-[calc(100svh-7.5rem)] lg:flex-none">
      {/* Header */}
      <PageHeader
        eyebrow="ACTIONS / TERMINAL"
        title={tfNow("nav.commands", "도구 실행")}
        description={tfNow(
          "shell.i020",
          "Agent 및 수동으로 트리거된 모든 도구 호출: 입력, 출력, 소요 시간 및 소속 작업. 실행 실패 분석이나 공격 체인 복기는 여기서 시작하세요.",
        )}
        actions={
          <>
            <Badge variant="secondary">{total} {tfNow("shell.i155", "회 호출")}</Badge>
            <Button variant="outline" size="sm" className="h-8" onClick={() => setStatsOpen(true)}>
              <BarChart3Icon className="size-4" />
              {tfNow("shell.i156", "통계")}
            </Button>
          </>
        }
      />

      {/* Toolbar */}
      <div className="flex flex-wrap items-center gap-2">
        <div className="relative max-w-sm flex-1">
          <SearchIcon className="absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
          <Input
            placeholder={tfNow("shell.i021", "도구 / 매개변수 검색…")}
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            className="h-8 pl-8"
          />
        </div>
        <Input
          placeholder={tfNow("shell.i022", "작업 ID")}
          className="h-8 w-28"
          value={taskFilter}
          onChange={(e) => setTaskFilter(e.target.value.replace(/\D/g, ""))}
        />
        <Select value={String(size)} onValueChange={(v) => setSize(Number(v))}>
          <SelectTrigger size="sm" className="w-28">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {PAGE_SIZES.map((n) => (
              <SelectItem key={n} value={String(n)}>
                {n} {tfNow("traffic.perPage", "/ 페이지")}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>

        <Button variant="outline" size="sm" className="h-8" onClick={() => setStatsOpen(true)}>
          <BarChart3Icon className="size-4" />
          {tfNow("shell.i156", "통계")}
        </Button>

        <div className="ml-auto flex items-center gap-2 text-muted-foreground text-xs">
          <span className="tabular-nums">
            {rangeStart}–{rangeEnd} / {total}
          </span>
          <Button
            variant="outline"
            size="icon"
            className="size-8"
            aria-label={tfNow("shell.i023", "이전 페이지")}
            disabled={page <= 0}
            onClick={() => setPage((p) => Math.max(0, p - 1))}
          >
            <ChevronLeftIcon aria-hidden />
          </Button>
          <span className="tabular-nums">
            {page + 1} / {totalPages}
          </span>
          <Button
            variant="outline"
            size="icon"
            className="size-8"
            aria-label={tfNow("shell.i024", "다음 페이지")}
            disabled={page + 1 >= totalPages}
            onClick={() => setPage((p) => Math.min(totalPages - 1, p + 1))}
          >
            <ChevronRightIcon aria-hidden />
          </Button>
        </div>
      </div>

      {/* History table */}
      <div className="flex min-h-0 flex-col lg:flex-1">
        <Card className="flex min-h-0 flex-1 flex-col overflow-hidden py-0">
          <div className="min-h-0 flex-1 overflow-y-auto overflow-x-hidden [&_[data-slot=table-container]]:overflow-x-visible">
            <Table>
              <TableHeader className="sticky top-0 z-10 bg-card max-lg:static">
                <TableRow>
                  <TableHead className="w-[110px] md:w-[130px]">{tfNow("findings.col.time", "시간")}</TableHead>
                  <TableHead className="hidden w-[60px] md:table-cell">{tfNow("tasks.title", "작업")}</TableHead>
                  <TableHead className="hidden w-[90px] md:table-cell">Worker</TableHead>
                  <TableHead className="hidden w-[110px] md:table-cell">{tfNow("nav.tools", "도구")}</TableHead>
                  <TableHead>{tfNow("sessions.in", "입력")}</TableHead>
                  <TableHead className="w-[60px]">{tfNow("tasks.table.status", "상태")}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {loading && commands.length === 0 ? (
                  <TableRow>
                    <TableCell colSpan={6} className="py-12 text-center">
                      <Loader2Icon className="mx-auto h-5 w-5 animate-spin text-muted-foreground" />
                    </TableCell>
                  </TableRow>
                ) : commands.length === 0 ? (
                  <TableRow>
                    <TableCell colSpan={6} className="py-12 text-center text-muted-foreground text-sm">
                      {tfNow("shell.i157", "도구 실행 기록 없음")}
                    </TableCell>
                  </TableRow>
                ) : (
                  commands.map((cmd) => (
                    <TableRow
                      key={cmd.id}
                      className={cn("cursor-pointer", selected?.id === cmd.id && "bg-accent hover:bg-accent")}
                      onClick={() => setSelected(cmd)}
                    >
                      <TableCell className="text-muted-foreground text-xs tabular-nums">
                        {fmtTime(cmd.created_at)}
                      </TableCell>
                      <TableCell className="hidden font-mono text-muted-foreground text-xs md:table-cell">
                        #{cmd.exploration_id}
                      </TableCell>
                      <TableCell className="hidden md:table-cell">
                        <Badge variant="outline" className="font-mono text-xs">
                          {cmd.worker || "-"}
                        </Badge>
                      </TableCell>
                      <TableCell className="hidden md:table-cell">
                        <Badge variant="secondary" className="font-mono text-xs">
                          {cmd.tool || "-"}
                        </Badge>
                      </TableCell>
                      <TableCell className="max-w-0">
                        <code className="block truncate font-mono text-xs">
                          {truncate(toolInput(cmd.command), CMD_MAX_LEN)}
                        </code>
                        <span className="mt-0.5 block truncate text-muted-foreground text-[10px] md:hidden">
                          {cmd.tool || "-"} · {cmd.worker || "-"}
                        </span>
                      </TableCell>
                      <TableCell>
                        {cmd.is_error ? (
                          <Badge variant="destructive" className="text-xs">
                            {tfNow("status.delivery.failed", "실패")}
                          </Badge>
                        ) : (
                          <Badge variant="secondary" className="text-success text-xs">
                            {tfNow("icept.i166", "성공")}
                          </Badge>
                        )}
                      </TableCell>
                    </TableRow>
                  ))
                )}
              </TableBody>
            </Table>
          </div>
        </Card>
      </div>

      {/* 도구 호출 통계: 표와 같은 기록 묶음(같은 필터, 페이지 구분 없음) */}
      <Dialog open={statsOpen} onOpenChange={setStatsOpen}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>{tfNow("shell.i025", "도구 호출 통계")}</DialogTitle>
            <DialogDescription>
              {taskFilter || queryQ
                ? tfNow("shell.i026", "현재 필터 조건의 모든 레코드")
                : tfNow("shell.i027", "모든 도구 실행 레코드")}
              {stats.length > 0 && (
                <>
                  {" · "}
                  <span className="tabular-nums">{stats.length}</span> {tfNow("shell.i158", "개 도구 ·")}{" "}
                  <span className="tabular-nums">{statsTotal}</span> {tfNow("shell.i155", "회 호출")}
                  {statsErrors > 0 && (
                    <>
                      {tfNow("shell.i028", " · 실패 ")}
                      <span className="text-destructive tabular-nums">{statsErrors}</span>
                    </>
                  )}
                </>
              )}
            </DialogDescription>
          </DialogHeader>

          {statsLoading && stats.length === 0 ? (
            <div className="py-10 text-center">
              <Loader2Icon className="mx-auto h-5 w-5 animate-spin text-muted-foreground" />
            </div>
          ) : stats.length === 0 ? (
            <div className="py-10 text-center text-muted-foreground text-sm">{tfNow("shell.i029", "통계 데이터가 아직 없습니다")}</div>
          ) : (
            <div className="-mr-2 max-h-[55vh] space-y-1 overflow-auto pr-2">
              {stats.map((s) => (
                <div key={s.tool} className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-3 rounded-md p-2">
                  <div className="min-w-0">
                    <div className="flex items-center gap-2">
                      <span className="truncate font-medium font-mono text-xs">{s.tool}</span>
                      {s.errors > 0 && (
                        <span className="text-[11px] text-destructive tabular-nums">{tfNow("status.delivery.failed", "실패")} {s.errors}</span>
                      )}
                    </div>
                    <div className="mt-1.5 h-1.5 overflow-hidden rounded-full bg-muted">
                      <div
                        className="h-full rounded-full bg-primary"
                        style={{ width: `${statsMax > 0 ? (s.total / statsMax) * 100 : 0}%` }}
                      />
                    </div>
                  </div>
                  <div className="text-right">
                    <div className="font-semibold text-xs tabular-nums">{s.total}</div>
                    <div className="text-[11px] text-muted-foreground tabular-nums">
                      {statsTotal > 0 ? ((s.total / statsTotal) * 100).toFixed(1) : "0.0"}%
                    </div>
                  </div>
                </div>
              ))}
            </div>
          )}
        </DialogContent>
      </Dialog>

      <Sheet open={selected !== null} onOpenChange={(open) => !open && setSelected(null)}>
        <SheetContent className="w-full! max-w-none! gap-0 p-0 sm:w-[46rem]! sm:max-w-[46rem]!">
          {selected && (
            <>
              <SheetHeader className="border-b px-5 py-4">
                <SheetTitle className="pr-8">{tfNow("shell.i030", "도구 실행 상세")}</SheetTitle>
                <SheetDescription>{fmtTime(selected.created_at)}</SheetDescription>
                <div className="flex flex-wrap items-center gap-2 pt-2">
                  <Badge variant="outline" className="font-mono text-xs">
                    #{selected.exploration_id}
                  </Badge>
                  <Badge variant="outline" className="font-mono text-xs">
                    {selected.worker || "-"}
                  </Badge>
                  <Badge variant="secondary" className="font-mono text-xs">
                    {selected.tool || "-"}
                  </Badge>
                  {selected.is_error ? (
                    <Badge variant="destructive" className="text-xs">
                      {tfNow("status.delivery.failed", "실패")}
                    </Badge>
                  ) : (
                    <Badge variant="secondary" className="text-success text-xs">
                      {tfNow("icept.i166", "성공")}
                    </Badge>
                  )}
                </div>
              </SheetHeader>
              <div className="grid min-h-0 flex-1 grid-rows-2 divide-y">
                <div className="flex min-h-0 min-w-0 flex-col">
                  <div className="border-b px-5 py-2 font-medium text-muted-foreground text-xs">
                    {tfNow("shell.i031", "입력")}
                  </div>
                  <div className="min-h-0 flex-1 overflow-y-auto overflow-x-hidden [&_[data-slot=table-container]]:overflow-x-visible">
                    <pre className="whitespace-pre-wrap break-all p-5 font-mono text-xs">
                      {toolInput(selected.command)}
                    </pre>
                  </div>
                </div>
                <div className="flex min-h-0 min-w-0 flex-col">
                  <div className="border-b px-5 py-2 font-medium text-muted-foreground text-xs">
                    {tfNow("shell.i032", "출력")}
                  </div>
                  <div className="min-h-0 flex-1 overflow-y-auto overflow-x-hidden [&_[data-slot=table-container]]:overflow-x-visible">
                    <pre
                      className={cn(
                        "whitespace-pre-wrap break-all p-5 font-mono text-xs",
                        selected.is_error && "text-destructive",
                      )}
                    >
                      {selected.output || tfNow("shell.i033", "(비어 있음)")}
                    </pre>
                  </div>
                </div>
              </div>
            </>
          )}
        </SheetContent>
      </Sheet>
    </div>
  );
}
