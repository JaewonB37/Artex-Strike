"use client";

import * as React from "react";

import {
  CheckIcon,
  ChevronLeftIcon,
  ChevronRightIcon,
  CopyIcon,
  Loader2Icon,
  RadioIcon,
  SearchIcon,
  Trash2Icon,
  XIcon,
} from "lucide-react";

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
import { Card } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { api } from "@/lib/api";
import { tfNow } from "@/lib/i18n/now";
import { toast } from "sonner";
import type { LLMRecordDetail, LLMRecordItem, LLMTask } from "@/lib/types";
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

function fmtLatency(ms: number) {
  if (ms < 1000) return `${ms}ms`;
  return `${(ms / 1000).toFixed(1)}s`;
}

function fmtTokens(n: number) {
  if (n >= 1000) return `${(n / 1000).toFixed(1)}k`;
  return String(n);
}

function tryFormatJSON(s: string): string {
  try {
    return JSON.stringify(JSON.parse(s), null, 2);
  } catch {
    return s;
  }
}

// 현재 상자의 텍스트를 복사하는 작은 버튼. 복사에 성공하면 잠시 체크 표시를 보여 준다. text가 비어 있거나 자리표시자뿐이면 비활성화한다.
function CopyButton({ text }: { text: string }) {
  const [copied, setCopied] = React.useState(false);
  const timer = React.useRef<ReturnType<typeof setTimeout> | null>(null);
  React.useEffect(
    () => () => {
      if (timer.current) clearTimeout(timer.current);
    },
    [],
  );

  const disabled = !text;
  const copy = async () => {
    if (disabled) return;
    try {
      await navigator.clipboard.writeText(text);
    } catch {
      // navigator.clipboard는 비보안 컨텍스트(예: http LAN)에서 사용할 수 없으므로 execCommand로 폴백한다.
      const ta = document.createElement("textarea");
      ta.value = text;
      ta.style.position = "fixed";
      ta.style.opacity = "0";
      document.body.appendChild(ta);
      ta.select();
      try {
        document.execCommand("copy");
      } catch {
        /* 무시: 지원하지 않으면 조용히 넘어감 */
      }
      document.body.removeChild(ta);
    }
    setCopied(true);
    if (timer.current) clearTimeout(timer.current);
    timer.current = setTimeout(() => setCopied(false), 1500);
  };

  return (
    <Button
      variant="ghost"
      size="icon"
      className="size-5 shrink-0"
      disabled={disabled}
      title={copied ? tfNow("common.copied", "복사됨") : tfNow("llm.i001", "내용 복사")}
      onClick={copy}
    >
      {copied ? <CheckIcon className="size-3 text-success" /> : <CopyIcon className="size-3" />}
    </Button>
  );
}

const PAGE_SIZES = [25, 50, 100];

export default function LLMRecordsPage() {
  const [page, setPage] = React.useState(0);
  const [size, setSize] = React.useState(50);
  const [session, setSession] = React.useState("");
  const [sessionQ, setSessionQ] = React.useState("");
  const [model, setModel] = React.useState("");

  const [records, setRecords] = React.useState<LLMRecordItem[]>([]);
  const [total, setTotal] = React.useState(0);
  const [loading, setLoading] = React.useState(false);

  // Recording on/off toggle (settings.llm_record; default off). When off the
  // backend records nothing.
  const [recEnabled, setRecEnabled] = React.useState(false);
  const [recBusy, setRecBusy] = React.useState(false);
  const [recBodyMode, setRecBodyMode] = React.useState<"off" | "errors" | "full">("errors");

  // Inline detail panel (Burp-style split, not a dialog)
  const [selected, setSelected] = React.useState<LLMRecordItem | null>(null);
  const [detailError, setDetailError] = React.useState("");
  const [detail, setDetail] = React.useState<LLMRecordDetail | null>(null);
  const [detailLoading, setDetailLoading] = React.useState(false);
  // 정규화 뷰 / HTTP 원문 뷰. 원문은 provider 측 문제를 진단하는 유일한 근거다. 정규화 뷰에는
  // 도구 schema가 없고, 응답에도 tool_use 블록이 없다.
  const [rawView, setRawView] = React.useState(false);

  const hasRaw = !!(detail?.raw_request || detail?.raw_response);
  // 스위치는 사용자의 선택을 유지하되, 원문이 없는 옛 기록으로 전환하면 빈 화면 대신 자동으로 파싱 뷰로 돌아간다.
  const showRaw = rawView && hasRaw;
  // 원문 요청 본문은 JSON이므로 pretty-print는 의미를 바꾸지 않고 서식만 바꿔 읽기 쉽게 한다. 원문 응답은 SSE
  // 프레임이라 tryFormatJSON이 파싱에 실패하면 그대로 반환하므로, 양쪽이 함수 하나를 함께 쓰면 된다.
  const reqText = showRaw
    ? detail?.raw_request && tryFormatJSON(detail.raw_request)
    : detail?.request_body && tryFormatJSON(detail.request_body);
  const respText = showRaw ? detail?.raw_response : detail?.response_body && tryFormatJSON(detail.response_body);

  // Per-task delete (task picker + confirm dialog)
  const [tasks, setTasks] = React.useState<LLMTask[]>([]);
  const [pickedTask, setPickedTask] = React.useState("");
  const [deleteOpen, setDeleteOpen] = React.useState(false);
  const [deleting, setDeleting] = React.useState(false);
  const [_reloadTick, setReloadTick] = React.useState(0); // manual refetch trigger

  // Load recording toggle state on mount.
  React.useEffect(() => {
    let alive = true;
    api
      .settings()
      .then((s) => {
        if (!alive) return;
        setRecEnabled(!!s.llm_record);
        if (s.llm_record_body_mode) setRecBodyMode(s.llm_record_body_mode);
      })
      .catch((e) => {
        toast.error(tfNow("llm.settingsLoadFailed", "기록 설정을 불러오지 못했습니다: {message}", { message: (e as Error).message }));
      });
    return () => {
      alive = false;
    };
  }, []);

  const toggleRecording = async (on: boolean) => {
    setRecBusy(true);
    setRecEnabled(on); // optimistic
    try {
      const s = await api.setSettings({ llm_record: on });
      setRecEnabled(!!s.llm_record);
    } catch {
      setRecEnabled(!on); // revert on failure
    } finally {
      setRecBusy(false);
    }
  };

  const changeBodyMode = async (mode: "off" | "errors" | "full") => {
    const prev = recBodyMode;
    setRecBodyMode(mode);
    try {
      await api.setSettings({ llm_record_body_mode: mode });
    } catch {
      setRecBodyMode(prev);
    }
  };

  // Debounce session filter.
  React.useEffect(() => {
    const t = setTimeout(() => setSessionQ(session.trim()), 300);
    return () => clearTimeout(t);
  }, [session]);

  // Reset page on filter change(의존성을 모두 나열해야 한다. 빠뜨리면 필터를 바꾼 뒤에도 옛 페이지 번호에 머물러
  // 목록이 비어 보인다. 과거에 빈 의존성 배열로 작성해 한 번만 실행된 적이 있음).
  React.useEffect(() => {
    setPage(0);
  }, [model, sessionQ, pickedTask]);

  // Load list.
  React.useEffect(() => {
    let alive = true;
    setLoading(true);
    api
      .llmRecords({
        model: model || undefined,
        session: sessionQ || undefined,
        task: pickedTask || undefined,
        page,
        size,
      })
      .then((r) => {
        if (!alive) return;
        setRecords(r.records ?? []);
        setTotal(r.total ?? 0);
      })
      // 엔지니어링 리뷰 N-FE-1: 기존에는 로드 실패를 조용히 삼켜 사용자가 설명 없는 빈 목록만 보게 되었음.
      .catch((e) => {
        if (alive) toast.error(tfNow("llm.loadFailed", "불러오기 실패: {message}", { message: (e as Error).message }));
      })
      .finally(() => alive && setLoading(false));
    api
      .llmTasks()
      .then((r) => {
        if (alive) setTasks(r.tasks ?? []);
      })
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, [page, size, sessionQ, model, pickedTask]);

  // Delete every LLM record for the picked task, then refetch.
  const confirmDelete = () => {
    setDeleting(true);
    api
      .llmRecordsDeleteTask(pickedTask)
      .then(() => {
        setDeleteOpen(false);
        setSelected(null);
        setDetail(null);
        setPickedTask("");
        setPage(0);
        setReloadTick((t) => t + 1);
      })
      // 엔지니어링 리뷰 N-FE-1: 전체 기록 삭제는 파괴적 작업이므로 실패를 반드시 표시해야 함.
      .catch((e) => {
        toast.error(tfNow("llm.deleteFailed", "삭제 실패: {message}", { message: (e as Error).message }));
      })
      .finally(() => setDeleting(false));
  };

  // Lazy-load full request/response when a row is selected.
  React.useEffect(() => {
    if (!selected) {
      setDetail(null);
      return;
    }
    let alive = true;
    setDetailLoading(true);
    setDetail(null);
    api
      .llmRecordDetail(selected.id)
      .then((d) => {
        if (alive) setDetail(d);
      })
      .catch(() => {})
      .finally(() => {
        if (alive) setDetailLoading(false);
      });
    return () => {
      alive = false;
    };
  }, [selected]);

  const totalPages = Math.max(1, Math.ceil(total / size));
  const rangeStart = total === 0 ? 0 : page * size + 1;
  const rangeEnd = page * size + records.length;

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-4 lg:h-[calc(100svh-7.5rem)] lg:flex-none">
      {/* Header */}
      <div className="mb-1 font-mono text-[10px] text-muted-foreground uppercase tracking-[0.14em]">
        SYSTEM / LLM RECORDS
      </div>
      <div className="flex items-center justify-between gap-4 rounded-xl bg-card px-5 py-4 ring-1 ring-foreground/10 shadow-xs">
        <div className="flex items-center gap-2">
          <RadioIcon className="h-5 w-5 text-muted-foreground" />
          <h1 className="font-semibold text-xl tracking-tight">{tfNow("nav.llmRecords", "LLM 기록")}</h1>
          <Badge variant="secondary">{total}</Badge>
        </div>
      </div>

      {/* Toolbar */}
      <div className="flex flex-wrap items-center gap-2">
        <div className="relative max-w-sm flex-1">
          <SearchIcon className="absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
          <Input
            placeholder={tfNow("llm.i002", "Session ID 검색…")}
            value={session}
            onChange={(e) => setSession(e.target.value)}
            className="h-8 pl-8"
          />
        </div>
        <Input placeholder="Model" className="h-8 w-48" value={model} onChange={(e) => setModel(e.target.value)} />
        <Select value={pickedTask} onValueChange={setPickedTask}>
          <SelectTrigger size="sm" className="w-56">
            <SelectValue placeholder={tfNow("llm.i003", "작업 선택…")} />
          </SelectTrigger>
          <SelectContent>
            {tasks.length === 0 ? (
              <SelectItem value="__none__" disabled>
                {tfNow("llm.i296", "작업 기록 없음")}
              </SelectItem>
            ) : (
              tasks.map((t) => (
                <SelectItem key={t.task_id} value={t.task_id}>
                  <span className="font-mono">#{t.task_id}</span>
                  <span className="ml-2 text-muted-foreground">（{t.count}）</span>
                </SelectItem>
              ))
            )}
          </SelectContent>
        </Select>
        <Button
          variant="destructive"
          size="sm"
          className="h-8"
          disabled={!pickedTask || deleting}
          title={pickedTask ? undefined : tfNow("llm.i004", "먼저 위에서 작업을 선택하세요")}
          onClick={() => setDeleteOpen(true)}
        >
          <Trash2Icon className="size-3.5" />
          {tfNow("llm.i297", "작업 대화 삭제")}
        </Button>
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

        {/* Recording on/off — off means no LLM calls are recorded */}
        <div className="flex items-center gap-2 rounded-md border px-2.5 py-1">
          <Switch
            id="llm-rec-toggle"
            size="sm"
            checked={recEnabled}
            onCheckedChange={toggleRecording}
            disabled={recBusy}
          />
          <label
            htmlFor="llm-rec-toggle"
            className={cn(
              "cursor-pointer select-none font-medium text-xs",
              recEnabled ? "text-foreground" : "text-muted-foreground",
            )}
          >
            {recEnabled ? tfNow("traffic.recording", "기록 중") : tfNow("llm.i005", "비활성")}
          </label>
        </div>

        <div className="flex items-center gap-2 rounded-md border px-2 py-1">
          <span className="text-muted-foreground text-xs">{tfNow("llm.i006", "본문")}</span>
          <Select value={recBodyMode} onValueChange={(v) => void changeBodyMode(v as "off" | "errors" | "full")}>
            <SelectTrigger className="h-6 w-28 text-xs">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="off">{tfNow("llm.i007", "본문 없음")}</SelectItem>
              <SelectItem value="errors">{tfNow("llm.i008", "실패만")}</SelectItem>
              <SelectItem value="full">{tfNow("llm.i009", "전체")}</SelectItem>
            </SelectContent>
          </Select>
        </div>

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

      {/* History table + inline detail (Burp-style split) */}
      <div className="flex min-h-0 flex-col gap-3 lg:flex-1">
        <Card className="flex min-h-0 flex-1 flex-col overflow-hidden py-0">
          <div className="min-h-0 flex-1 overflow-y-auto overflow-x-hidden [&_[data-slot=table-container]]:overflow-x-visible">
            <Table>
              <TableHeader className="sticky top-0 z-10 bg-card max-lg:static">
                <TableRow>
                  <TableHead className="w-[110px] md:w-[130px]">{tfNow("findings.col.time", "시간")}</TableHead>
                  <TableHead className="hidden w-[60px] md:table-cell">{tfNow("tasks.title", "작업")}</TableHead>
                  <TableHead className="hidden w-[90px] md:table-cell">Worker</TableHead>
                  <TableHead className="hidden w-[100px] md:table-cell">Profile</TableHead>
                  <TableHead className="w-[140px]">Model</TableHead>
                  <TableHead className="hidden w-[70px] md:table-cell">{tfNow("llm.i010", "지연")}</TableHead>
                  <TableHead className="w-[90px]">Tokens</TableHead>
                  <TableHead className="w-[60px]">{tfNow("tasks.table.status", "상태")}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {loading && records.length === 0 ? (
                  <TableRow>
                    <TableCell colSpan={8} className="py-12 text-center">
                      <Loader2Icon className="mx-auto h-5 w-5 animate-spin text-muted-foreground" />
                    </TableCell>
                  </TableRow>
                ) : records.length === 0 ? (
                  <TableRow>
                    <TableCell colSpan={8} className="py-12 text-center text-muted-foreground text-sm">
                      {tfNow("llm.i298", "아직 LLM 통화 기록이 없습니다.")}
                    </TableCell>
                  </TableRow>
                ) : (
                  records.map((rec) => (
                    <TableRow
                      key={rec.id}
                      className={cn("cursor-pointer", selected?.id === rec.id && "bg-accent hover:bg-accent")}
                      onClick={() => setSelected(rec)}
                    >
                      <TableCell className="text-muted-foreground text-xs tabular-nums">{fmtTime(rec.ts)}</TableCell>
                      <TableCell className="hidden font-mono text-muted-foreground text-xs md:table-cell">
                        {rec.task_id ? `#${rec.task_id}` : "-"}
                      </TableCell>
                      <TableCell className="hidden md:table-cell">
                        <Badge variant="outline" className="font-mono text-xs">
                          {rec.worker || "-"}
                        </Badge>
                      </TableCell>
                      <TableCell className="hidden md:table-cell">
                        <span className="text-xs">{rec.profile_name || "-"}</span>
                      </TableCell>
                      <TableCell>
                        <span className="block max-w-[9rem] truncate font-mono text-xs">{rec.model || "-"}</span>
                      </TableCell>
                      <TableCell className="hidden md:table-cell">
                        <span className={cn("text-xs", rec.latency_ms > 30000 && "text-warning")}>
                          {fmtLatency(rec.latency_ms)}
                        </span>
                      </TableCell>
                      <TableCell>
                        <span className="text-xs">
                          {fmtTokens(rec.input_tokens)} / {fmtTokens(rec.output_tokens)}
                        </span>
                      </TableCell>
                      <TableCell>
                        {rec.status === "ok" ? (
                          <Badge variant="secondary" className="text-success text-xs">
                            OK
                          </Badge>
                        ) : (
                          <Badge variant="destructive" className="text-xs">
                            Error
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

        {/* Inline detail panel */}
        {selected && (
          <Card className="flex h-[42%] min-h-0 flex-col overflow-hidden py-0">
            {/* Detail header */}
            <div className="flex items-center gap-2 border-b px-3 py-2">
              <Badge variant="outline" className="font-mono text-xs">
                #{selected.id}
              </Badge>
              <Badge variant="outline" className="font-mono text-xs">
                {selected.profile_name || "-"}
              </Badge>
              <Badge variant="outline" className="font-mono text-xs">
                {selected.model || "-"}
              </Badge>
              {selected.task_id && (
                <Badge variant="outline" className="font-mono text-xs">
                  {tfNow("llm.i299", "작업 #")}{selected.task_id}
                </Badge>
              )}
              <span className="text-muted-foreground text-xs">{fmtTime(selected.ts)}</span>
              <span className={cn("text-xs", selected.latency_ms > 30000 && "text-warning")}>
                {fmtLatency(selected.latency_ms)}
              </span>
              {selected.status === "ok" ? (
                <Badge variant="secondary" className="text-success text-xs">
                  OK
                </Badge>
              ) : (
                <Badge variant="destructive" className="text-xs">
                  Error
                </Badge>
              )}
              {/* 원문 뷰 스위치. 옛 기록에는 원문이 없으므로, 조용히 폴백하지 않고 비활성화하여
                  「원문과 파싱 결과가 같음」처럼 보이지 않게 한다. */}
              <Button
                variant={showRaw ? "secondary" : "ghost"}
                size="sm"
                className="ml-auto h-7 shrink-0 text-xs"
                disabled={!hasRaw}
                title={
                  hasRaw
                    ? tfNow("llm.i011", "provider와 실제 주고받은 HTTP 원문 보기")
                    : tfNow("llm.i012", "이 기능 출시 전 기록이라 원문 없음")
                }
                onClick={() => setRawView((v) => !v)}
              >
                {tfNow("llm.i300", "원문")}
              </Button>
              <Button variant="ghost" size="icon" className="size-7 shrink-0" onClick={() => setSelected(null)}>
                <XIcon />
              </Button>
            </div>
            {/* Request / Response split */}
            <div className="grid min-h-0 flex-1 grid-cols-2 divide-x">
              <div className="flex min-h-0 min-w-0 flex-col">
                <div className="flex items-center gap-2 border-b py-0.5 pr-1.5 pl-3 font-medium text-[11px] text-muted-foreground">
                  <span>Request{showRaw && tfNow("llm.i013", " · 원문")}</span>
                  <CopyButton text={reqText || ""} />
                </div>
                <div className="min-h-0 flex-1 overflow-y-auto overflow-x-hidden [&_[data-slot=table-container]]:overflow-x-visible">
                  {detailLoading ? (
                    <div className="flex items-center gap-2 p-3 text-muted-foreground text-xs">
                      <Loader2Icon className="size-3.5 animate-spin" />
                      {tfNow("llm.i301", "로딩 중…")}
                    </div>
                  ) : (
                    <pre className="whitespace-pre-wrap break-all p-3 font-mono text-xs">
                      {reqText || tfNow("shell.i033", "(비어 있음)")}
                    </pre>
                  )}
                </div>
              </div>
              <div className="flex min-h-0 min-w-0 flex-col">
                <div className="flex items-center gap-2 border-b py-0.5 pr-1.5 pl-3 font-medium text-[11px] text-muted-foreground">
                  <span>Response{showRaw && tfNow("llm.i014", " · 원문(SSE)")}</span>
                  <CopyButton text={respText || ""} />
                </div>
                <div className="min-h-0 flex-1 overflow-y-auto overflow-x-hidden [&_[data-slot=table-container]]:overflow-x-visible">
                  {detailLoading ? (
                    <div className="flex items-center gap-2 p-3 text-muted-foreground text-xs">
                      <Loader2Icon className="size-3.5 animate-spin" />
                      {tfNow("llm.i301", "로딩 중…")}
                    </div>
                  ) : (
                    <pre
                      className={cn(
                        "whitespace-pre-wrap break-all p-3 font-mono text-xs",
                        (detailError || selected.status !== "ok") && "text-destructive",
                      )}
                    >
                      {respText || tfNow("shell.i033", "(비어 있음)")}
                    </pre>
                  )}
                </div>
              </div>
            </div>
          </Card>
        )}
      </div>

      <AlertDialog open={deleteOpen} onOpenChange={setDeleteOpen}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{tfNow("llm.i302", "작업 \"")}{pickedTask}{tfNow("llm.i303", "” 모든 LLM 대화 중?")}</AlertDialogTitle>
            <AlertDialogDescription>
              {tfNow("llm.i304", "이 작업의 모든 LLM 통화 기록(원본 요청/응답 텍스트 포함)이 영구적으로 삭제되며 이 작업은 되돌릴 수 없습니다.")}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deleting}>{tfNow("common.cancel", "취소")}</AlertDialogCancel>
            <AlertDialogAction
              onClick={(e) => {
                e.preventDefault();
                confirmDelete();
              }}
              disabled={deleting}
              variant="destructive-solid"
            >
              {deleting ? tfNow("common.deleting", "삭제 중…") : tfNow("chat.i046", "삭제 확인")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
