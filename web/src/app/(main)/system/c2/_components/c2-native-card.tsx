"use client";

import * as React from "react";

import {
  CheckIcon,
  CopyIcon,
  DownloadIcon,
  KeyRoundIcon,
  MonitorIcon,
  PlayIcon,
  PlusIcon,
  RefreshCwIcon,
  SendIcon,
  SquareIcon,
  TerminalIcon,
  Trash2Icon,
  XIcon,
} from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Textarea } from "@/components/ui/textarea";
import { api } from "@/lib/api";
import { useT } from "@/lib/i18n/i18n-provider";
import { tfNow } from "@/lib/i18n/now";
import type { C2NativeEvent, C2NativeListener, C2NativeSession, C2NativeTask } from "@/lib/types";

// 네이티브 C2(스크립트 임플란트): HTTP Beacon 리스너 + HMAC 등록 + AES-GCM 세션.
// 공개판 승인 경계: 임플란트가 등록되면 pending이 되고 반드시 사람이 승인해야 online이 된다. 거부는 종료 상태다.

// 목록에서는 번역된 상태 문구로 통일하고, 모르는 값은 원래대로 노출한다(백엔드에 상태가 추가돼도 빈칸이 되지 않는다).
const C2_STATUS_LABEL: Record<string, string> = {
  running: tfNow("tasks.running", "실행 중"),
  stopped: tfNow("status.intent.stopped", "중지됨"),
  error: tfNow("c2n.i001", "이상"),
  pending: tfNow("c2n.i002", "승인 대기"),
  online: tfNow("c2n.i003", "온라인"),
  offline: tfNow("c2n.i004", "오프라인"),
  rejected: tfNow("assets.scopeRejected", "거부됨"),
  delivered: tfNow("c2n.i005", "하달됨"),
  done: tfNow("c2n.i006", "완료"),
  failed: tfNow("tasks.failed", "실패"),
  cancelled: tfNow("c2n.i007", "취소됨"),
  approved: tfNow("tasks.i098", "승인됨"),
  required: tfNow("c2n.i002", "승인 대기"),
};
const c2Label = (s: string) => C2_STATUS_LABEL[s] ?? s;

const sessionBadgeVariant = (s: string) =>
  s === "online" ? "default" : s === "pending" ? "outline" : s === "rejected" ? "destructive" : "secondary";

export function C2NativeCard() {
  const { t, tf } = useT();
  const [listeners, setListeners] = React.useState<C2NativeListener[]>([]);
  const [sessions, setSessions] = React.useState<C2NativeSession[]>([]);
  const [selectedListener, setSelectedListener] = React.useState<number | null>(null);
  const [selectedSession, setSelectedSession] = React.useState<C2NativeSession | null>(null);
  const [tasks, setTasks] = React.useState<C2NativeTask[]>([]);
  const [events, setEvents] = React.useState<C2NativeEvent[]>([]);
  const [loading, setLoading] = React.useState(true);
  const [createOpen, setCreateOpen] = React.useState(false);
  const [creating, setCreating] = React.useState(false);
  const [form, setForm] = React.useState({ task_id: "", name: "", bind_host: "127.0.0.1", port: "", base_url: "" });
  const [payloadFor, setPayloadFor] = React.useState<C2NativeListener | null>(null);
  const [payloadForm, setPayloadForm] = React.useState({ os: "linux", format: "python", ttl: "1440" });
  const [payloadBusy, setPayloadBusy] = React.useState(false);
  const [script, setScript] = React.useState("");
  const [command, setCommand] = React.useState("");
  const [requireApproval, setRequireApproval] = React.useState(false);
  const [running, setRunning] = React.useState(false);
  const [approving, setApproving] = React.useState<number | null>(null);

  const load = React.useCallback(async () => {
    setLoading(true);
    try {
      const r = await api.c2NativeListeners();
      setListeners(r.listeners);
      const s = await api.c2NativeSessions({ listener_id: selectedListener ?? undefined });
      setSessions(s.sessions);
      if (selectedListener) {
        const e = await api.c2NativeEvents(selectedListener);
        setEvents(e.events);
      } else {
        setEvents([]);
      }
    } catch (e) {
      toast.error(tfNow("c2n.i008", "네이티브 C2 로드 실패: {e}", { e: String(e) }));
    } finally {
      setLoading(false);
    }
  }, [selectedListener]);

  React.useEffect(() => {
    void load();
  }, [load]);

  // 리스너 상태/세션/이벤트는 계속 바뀐다(대상 콜백이 언제든 들어옴). 페이지와 같은 주기로 8초마다 폴링한다.
  React.useEffect(() => {
    const t = window.setInterval(() => void load(), 8000);
    return () => window.clearInterval(t);
  }, [load]);

  const loadTasks = React.useCallback(async (sessionId: number) => {
    try {
      const r = await api.c2NativeTasks(sessionId);
      setTasks(r.tasks);
    } catch (e) {
      toast.error(tfNow("c2n.i009", "작업 읽기 실패: {e}", { e: String(e) }));
    }
  }, []);

  React.useEffect(() => {
    if (!selectedSession) return;
    void loadTasks(selectedSession.id);
    const t = window.setInterval(() => void loadTasks(selectedSession.id), 5000);
    return () => window.clearInterval(t);
  }, [selectedSession, loadTasks]);

  const create = async () => {
    const taskId = Number(form.task_id);
    const port = Number(form.port);
    if (!taskId || !port || !form.base_url.trim()) {
      toast.error(tfNow("c2n.i010", "작업 ID, 포트, 콜백 기본 주소는 필수입니다"));
      return;
    }
    setCreating(true);
    try {
      await api.c2NativeCreateListener({
        task_id: taskId,
        name: form.name || undefined,
        kind: "http",
        bind_host: form.bind_host,
        port,
        base_url: form.base_url.trim(),
      });
      toast.success(tfNow("c2n.i011", "리스너가 생성되어 시작되었습니다"));
      setCreateOpen(false);
      setForm({ task_id: "", name: "", bind_host: "127.0.0.1", port: "", base_url: "" });
      void load();
    } catch (e) {
      toast.error(tfNow("c2n.i012", "생성 실패: {e}", { e: String(e) }));
    } finally {
      setCreating(false);
    }
  };

  const toggle = async (l: C2NativeListener) => {
    try {
      if (l.status === "running") await api.c2NativeStop(l.id);
      else await api.c2NativeStart(l.id);
      void load();
    } catch (e) {
      toast.error(tfNow("c2n.i013", "작업 실패: {e}", { e: String(e) }));
    }
  };

  const remove = async (l: C2NativeListener) => {
    if (!window.confirm(tfNow("c2n.i014", "리스너「{name}」을(를) 삭제할까요? 온라인 세션과 작업 기록도 함께 삭제됩니다.", { name: l.name })))
      return;
    try {
      await api.c2NativeDelete(l.id);
      if (selectedListener === l.id) setSelectedListener(null);
      void load();
    } catch (e) {
      toast.error(tfNow("assets.i003", "삭제 실패: {e}", { e: String(e) }));
    }
  };

  const generate = async () => {
    if (!payloadFor) return;
    setPayloadBusy(true);
    try {
      const r = await api.c2NativePayload(payloadFor.id, {
        os: payloadForm.os,
        format: payloadForm.format,
        ttl_minutes: Number(payloadForm.ttl) || 1440,
      });
      setScript(r.script);
      toast.success(tfNow("c2n.i015", "페이로드 생성됨(스크립트는 이 한 번만 표시)"));
    } catch (e) {
      toast.error(tfNow("c2n.i016", "생성 실패: {e}", { e: String(e) }));
    } finally {
      setPayloadBusy(false);
    }
  };

  // 세션 승인: 승인=온라인 허용(그래야 작업을 내려보낼 수 있음), 거부=종료 상태(키 폐기).
  const decideSession = async (s: C2NativeSession, approve: boolean) => {
    setApproving(s.id);
    try {
      await api.c2NativeApproveSession(s.id, approve);
      toast.success(
        approve
          ? tfNow("c2n.i017", "세션 #{id} 승인됨", { id: s.id })
          : tfNow("c2n.i018", "세션 #{id} 거부됨(종료 상태)", { id: s.id }),
      );
      if (selectedSession?.id === s.id && !approve) setSelectedSession(null);
      void load();
    } catch (e) {
      toast.error(tfNow("c2n.i019", "승인 실패: {e}", { e: String(e) }));
    } finally {
      setApproving(null);
    }
  };

  const run = async () => {
    if (!selectedSession || !command.trim()) return;
    setRunning(true);
    try {
      await api.c2NativeRun(selectedSession.id, command.trim(), requireApproval);
      setCommand("");
      toast.success(requireApproval ? tfNow("c2n.i020", "작업이 큐에 들어감, 승인 대기") : tfNow("c2n.i021", "작업 하달됨"));
      void loadTasks(selectedSession.id);
    } catch (e) {
      toast.error(tfNow("c2n.i022", "하달 실패: {e}", { e: String(e) }));
    } finally {
      setRunning(false);
    }
  };

  const statusBadge = (s: string) => (
    <Badge
      variant={
        s === "running" || s === "online"
          ? "default"
          : s === "error" || s === "rejected"
            ? "destructive"
            : s === "pending"
              ? "outline"
              : "secondary"
      }
    >
      {c2Label(s)}
    </Badge>
  );

  const visibleSessions = selectedListener ? sessions.filter((s) => s.listener_id === selectedListener) : sessions;
  const pendingCount = visibleSessions.filter((s) => s.status === "pending").length;

  return (
    <Card>
      <CardHeader className="flex flex-row flex-wrap items-center justify-between gap-2">
        <div>
          <CardTitle className="flex items-center gap-2 text-base">
            <TerminalIcon className="size-4" /> {t("c2n.title")}
          </CardTitle>
          <p className="text-muted-foreground mt-1 text-xs">
            {tfNow("c2n.i081", "HTTP 비콘 리스너 + 스크립트 이식(PowerShell 7/Python). 임플란트 등록 후")}
            <b>{tfNow("c2n.i023", "수동 승인 필요")}</b>{tfNow("c2n.i082", "온라인으로 갈 것이다; 거절은 최종 상태입니다. base_url에 연결할 수 있어야 하며 공용 네트워크 포트는 자동으로 해제됩니다.")}
          </p>
        </div>
        <div className="flex gap-2">
          <Button variant="outline" size="icon" onClick={() => void load()} disabled={loading}>
            <RefreshCwIcon className={loading ? "size-4 animate-spin" : "size-4"} />
          </Button>
          <Button onClick={() => setCreateOpen(true)}>
            <PlusIcon className="size-4" /> {t("c2n.new")}
          </Button>
        </div>
      </CardHeader>
      <CardContent className="space-y-4">
        <Table className="table-fixed w-full">
          <TableHeader>
            <TableRow>
              <TableHead className="w-28">{t("tasks.table.name")}</TableHead>
              <TableHead className="w-40">{t("c2n.addr")}</TableHead>
              <TableHead className="w-24">{t("common.status")}</TableHead>
              <TableHead className="w-28">{t("c2n.onlineSessions")}</TableHead>
              <TableHead className="w-auto">{t("c2n.baseUrl")}</TableHead>
              <TableHead className="w-40 text-right">{t("common.actions")}</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {listeners.length === 0 && (
              <TableRow>
                <TableCell colSpan={6} className="text-muted-foreground py-8 text-center text-sm">
                  {loading ? t("common.loading") : t("c2n.empty")}
                </TableCell>
              </TableRow>
            )}
            {listeners.map((l) => {
              const online = sessions.filter((s) => s.listener_id === l.id && s.status === "online").length;
              const waiting = sessions.filter((s) => s.listener_id === l.id && s.status === "pending").length;
              return (
                <TableRow key={l.id} className={selectedListener === l.id ? "bg-muted/50" : ""}>
                  <TableCell className="text-xs">
                    <button
                      className="truncate font-medium hover:underline"
                      onClick={() => {
                        setSelectedListener(l.id);
                        setSelectedSession(null);
                      }}
                    >
                      {l.name}
                    </button>
                    <div className="text-[10px] text-muted-foreground">
                      #{l.id} {tfNow("c2n.i083", "· 작업")} {l.task_id}
                    </div>
                  </TableCell>
                  <TableCell className="font-mono text-xs">
                    {l.bind_host}:{l.port}
                  </TableCell>
                  <TableCell>{statusBadge(l.status)}</TableCell>
                  <TableCell className="text-xs">
                    {online}
                    {waiting > 0 && (
                      <span className="text-muted-foreground">（{t("c2n.pendingN", { n: waiting })}）</span>
                    )}
                  </TableCell>
                  <TableCell className="truncate font-mono text-xs" title={l.base_url}>
                    {l.base_url || "—"}
                  </TableCell>
                  <TableCell className="text-right">
                    <div className="flex justify-end gap-1">
                      <Button
                        variant="ghost"
                        size="icon"
                        title={l.status === "running" ? tfNow("c2.stop", "중지") : tfNow("c2n.i024", "시작")}
                        onClick={() => void toggle(l)}
                      >
                        {l.status === "running" ? <SquareIcon className="size-4" /> : <PlayIcon className="size-4" />}
                      </Button>
                      <Button
                        variant="ghost"
                        size="icon"
                        title={tfNow("c2n.i025", "페이로드 생성")}
                        onClick={() => {
                          setPayloadFor(l);
                          setScript("");
                        }}
                      >
                        <KeyRoundIcon className="size-4" />
                      </Button>
                      <Button
                        variant="ghost"
                        size="icon"
                        title={tfNow("common.delete", "삭제")}
                        onClick={() => void remove(l)}
                      >
                        <Trash2Icon className="text-destructive size-4" />
                      </Button>
                    </div>
                  </TableCell>
                </TableRow>
              );
            })}
          </TableBody>
        </Table>

        <div className="grid gap-3 lg:grid-cols-2">
          <div className="rounded-lg border">
            <div className="flex items-center justify-between border-b px-3 py-2 text-xs font-medium">
              <span className="flex items-center gap-1">
                <MonitorIcon className="size-3.5" /> {t("c2n.sessions")}（{visibleSessions.length}
                {pendingCount > 0 && <>，{t("c2n.pendingN", { n: pendingCount })}</>}）
              </span>
              <span className="text-muted-foreground">
                {selectedListener ? t("c2n.pickedListener") : t("c2n.allListeners")}
              </span>
            </div>
            <div className="max-h-72 overflow-auto">
              {visibleSessions.length === 0 && (
                <p className="text-muted-foreground p-3 text-xs">{t("c2n.noSessions")}</p>
              )}
              {visibleSessions.map((s) => (
                <div
                  key={s.id}
                  className={`flex items-center gap-2 border-b px-3 py-2 text-xs last:border-0 ${
                    selectedSession?.id === s.id ? "bg-muted/60" : ""
                  }`}
                >
                  <button
                    className="flex min-w-0 flex-1 items-center gap-2 text-left"
                    onClick={() => setSelectedSession(s)}
                  >
                    <Badge variant={sessionBadgeVariant(s.status)} className="shrink-0">
                      {c2Label(s.status)}
                    </Badge>
                    <span className="min-w-0 flex-1 truncate" title={`${s.username}@${s.host}`}>
                      {s.username}@{s.host}
                    </span>
                    <span className="shrink-0 text-[10px] text-muted-foreground">
                      {s.os}/{s.arch}
                    </span>
                    <span className="shrink-0 font-mono text-[10px] text-muted-foreground" title={s.remote_addr}>
                      {s.remote_addr}
                    </span>
                  </button>
                  {s.status === "pending" && (
                    <span className="flex shrink-0 gap-1">
                      <Button
                        size="sm"
                        className="h-6 px-2"
                        disabled={approving === s.id}
                        title={tfNow("c2n.i026", "접속 승인(이후 작업 하달 가능)")}
                        onClick={() => void decideSession(s, true)}
                      >
                        <CheckIcon className="size-3" /> {t("assets.approve")}
                      </Button>
                      <Button
                        size="sm"
                        variant="outline"
                        className="text-destructive h-6 px-2"
                        disabled={approving === s.id}
                        title={tfNow("c2n.i027", "거부(종료 상태, 키 폐기)")}
                        onClick={() => void decideSession(s, false)}
                      >
                        <XIcon className="size-3" /> {t("assets.reject")}
                      </Button>
                    </span>
                  )}
                </div>
              ))}
            </div>
          </div>

          <div className="rounded-lg border">
            <div className="flex items-center justify-between border-b px-3 py-2 text-xs font-medium">
              <span>{t("c2n.taskConsole")}</span>
              <span className="text-muted-foreground">
                {selectedSession
                  ? `${selectedSession.username}@${selectedSession.host}（${c2Label(selectedSession.status)}）`
                  : tfNow("c2n.i028", "세션이 선택되지 않음")}
              </span>
            </div>
            <div className="max-h-56 space-y-2 overflow-auto p-3">
              {tasks.length === 0 && (
                <p className="text-muted-foreground text-xs">
                  {selectedSession
                    ? selectedSession.status === "online"
                      ? tf("c2n.noTasks", "작업 없음")
                      : tf("c2n.sessionNotOnline", "세션: 「온라인」 세션에만 작업을 보낼 수 있습니다")
                    : t("c2n.pickSession")}
                </p>
              )}
              {[...tasks].reverse().map((t) => (
                <div key={t.id} className="rounded border bg-muted/20 p-2 text-xs">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <Badge variant="outline" className="font-mono">
                      #{t.id}
                    </Badge>
                    <Badge
                      variant={t.status === "done" ? "default" : t.status === "failed" ? "destructive" : "secondary"}
                    >
                      {c2Label(t.status)}
                    </Badge>
                    {t.approval_status !== "approved" && (
                      <Badge variant={t.approval_status === "rejected" ? "destructive" : "outline"}>
                        {tfNow("c2n.i084", "승인:")}{c2Label(t.approval_status)}
                      </Badge>
                    )}
                    <code className="min-w-0 flex-1 truncate font-mono">{t.command}</code>
                    {t.approval_status === "required" && t.status === "pending" && (
                      <>
                        <Button
                          size="sm"
                          className="h-6 px-2"
                          onClick={() =>
                            void api.c2NativeApprove(t.id, true).then(() => loadTasks(selectedSession!.id))
                          }
                        >
                          {tfNow("assets.approve", "승인")}
                        </Button>
                        <Button
                          size="sm"
                          variant="outline"
                          className="h-6 px-2"
                          onClick={() =>
                            void api.c2NativeApprove(t.id, false).then(() => loadTasks(selectedSession!.id))
                          }
                        >
                          {tfNow("assets.reject", "거부")}
                        </Button>
                      </>
                    )}
                  </div>
                  {t.output && (
                    <pre className="mt-1 max-h-32 overflow-auto break-words whitespace-pre-wrap">{t.output}</pre>
                  )}
                  {t.error && <p className="mt-1 text-destructive">{t.error}</p>}
                </div>
              ))}
            </div>
            <div className="border-t p-3">
              <div className="flex gap-2">
                <Input
                  value={command}
                  onChange={(e) => setCommand(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === "Enter" && !e.shiftKey) {
                      e.preventDefault();
                      void run();
                    }
                  }}
                  placeholder={
                    selectedSession && selectedSession.status === "online"
                      ? "id / whoami"
                      : tfNow("c2n.i029", "먼저 온라인 세션을 선택하세요")
                  }
                  disabled={!selectedSession || selectedSession.status !== "online"}
                  className="font-mono text-xs"
                />
                <Button
                  onClick={() => void run()}
                  disabled={!selectedSession || selectedSession.status !== "online" || !command.trim() || running}
                >
                  <SendIcon className="size-4" /> {t("c2n.dispatch")}
                </Button>
              </div>
              <label className="text-muted-foreground mt-1 flex items-center gap-2 text-xs">
                <input
                  type="checkbox"
                  checked={requireApproval}
                  onChange={(e) => setRequireApproval(e.target.checked)}
                />
                {t("c2n.approveFirst")}
              </label>
            </div>
          </div>
        </div>

        {selectedListener && events.length > 0 && (
          <div className="rounded-lg border">
            <div className="border-b px-3 py-2 text-xs font-medium">{t("c2n.events")}</div>
            <div className="max-h-40 overflow-auto p-3 text-xs">
              {events.map((e) => (
                <div key={e.id} className="flex gap-2 border-b py-1 last:border-0">
                  <span className="shrink-0 text-muted-foreground">
                    {new Date(e.created_at).toLocaleTimeString("zh-CN")}
                  </span>
                  <Badge variant={e.level === "error" ? "destructive" : "outline"} className="h-5 shrink-0">
                    {e.category || e.level}
                  </Badge>
                  <span className="min-w-0 break-words">{e.message}</span>
                </div>
              ))}
            </div>
          </div>
        )}
      </CardContent>

      <Dialog open={createOpen} onOpenChange={setCreateOpen}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>{tfNow("c2n.i030", "새 네이티브 C2 리스너")}</DialogTitle>
            <DialogDescription>
              {tfNow("c2n.i085", "리스너는 로컬 포트에서 시작됩니다. base_url은 임플란트가 실제로 다시 연결되는 주소입니다(역방향 생성/TLS 종료 후 주소). 임플란트는 온라인으로 전환된 후 수동 승인이 필요합니다.")}
            </DialogDescription>
          </DialogHeader>
          <div className="grid gap-3">
            <div className="grid grid-cols-2 gap-3">
              <div className="space-y-1.5">
                <Label>{tfNow("shell.i022", "작업 ID")}</Label>
                <Input
                  value={form.task_id}
                  onChange={(e) => setForm({ ...form, task_id: e.target.value })}
                  placeholder={tfNow("c2n.i031", "필수")}
                />
              </div>
              <div className="space-y-1.5">
                <Label>{tfNow("tasks.table.name", "이름")}</Label>
                <Input
                  value={form.name}
                  onChange={(e) => setForm({ ...form, name: e.target.value })}
                  placeholder={tfNow("c2n.i032", "선택")}
                />
              </div>
            </div>
            <div className="grid grid-cols-2 gap-3">
              <div className="space-y-1.5">
                <Label>{tfNow("c2n.i033", "바인드 주소")}</Label>
                <Input value={form.bind_host} onChange={(e) => setForm({ ...form, bind_host: e.target.value })} />
              </div>
              <div className="space-y-1.5">
                <Label>{tfNow("assets.i020", "포트")}</Label>
                <Input
                  value={form.port}
                  onChange={(e) => setForm({ ...form, port: e.target.value })}
                  placeholder="1024-65535"
                />
              </div>
            </div>
            <div className="space-y-1.5">
              <Label>{tfNow("c2n.i034", "콜백 기본 주소(base_url)")}</Label>
              <Input
                value={form.base_url}
                onChange={(e) => setForm({ ...form, base_url: e.target.value })}
                placeholder="https://c2.example.com:8443"
                className="font-mono text-xs"
              />
            </div>
          </div>
          <DialogFooter>
            <Button variant="outline" onClick={() => setCreateOpen(false)}>
              {tfNow("common.cancel", "취소")}
            </Button>
            <Button onClick={() => void create()} disabled={creating}>
              {creating ? tfNow("tasks.i010", "생성 중…") : tfNow("c2n.i035", "생성 및 시작")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog open={!!payloadFor} onOpenChange={(o) => !o && setPayloadFor(null)}>
        <DialogContent className="sm:max-w-2xl">
          <DialogHeader>
            <DialogTitle>{tfNow("c2n.i086", "페이로드 생성 · ")} {payloadFor?.name}</DialogTitle>
            <DialogDescription>
              {tfNow("c2n.i036", "스크립트에는 bootstrap secret이 포함되어 있으며 이 한 번만 표시됩니다. 즉시 전달하거나 저장하고 로그/채팅에 붙여넣지 마세요.")}
            </DialogDescription>
          </DialogHeader>
          <div className="flex flex-wrap items-end gap-2">
            <div className="space-y-1.5">
              <Label>{tfNow("c2n.i037", "대상 시스템")}</Label>
              <Select
                value={payloadForm.os}
                onValueChange={(v) =>
                  setPayloadForm({ ...payloadForm, os: v, format: v === "windows" ? "powershell" : "python" })
                }
              >
                <SelectTrigger className="w-32">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="linux">Linux</SelectItem>
                  <SelectItem value="windows">Windows</SelectItem>
                </SelectContent>
              </Select>
            </div>
            <div className="space-y-1.5">
              <Label>{tfNow("c2n.i038", "형식")}</Label>
              <Select value={payloadForm.format} onValueChange={(v) => setPayloadForm({ ...payloadForm, format: v })}>
                <SelectTrigger className="w-36">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="python">Python</SelectItem>
                  <SelectItem value="powershell">PowerShell 7</SelectItem>
                </SelectContent>
              </Select>
            </div>
            <div className="space-y-1.5">
              <Label>{tfNow("c2n.i039", "유효 기간(분)")}</Label>
              <Input
                className="w-28"
                value={payloadForm.ttl}
                onChange={(e) => setPayloadForm({ ...payloadForm, ttl: e.target.value })}
              />
            </div>
            <Button onClick={() => void generate()} disabled={payloadBusy}>
              {payloadBusy ? tfNow("c2n.i040", "생성 중…") : tfNow("c2n.i041", "생성")}
            </Button>
          </div>
          {script && (
            <>
              <Textarea readOnly value={script} rows={14} className="font-mono text-[11px]" />
              <div className="flex justify-end gap-2">
                <Button
                  variant="outline"
                  onClick={() =>
                    void navigator.clipboard
                      .writeText(script)
                      .then(() => toast.success(tfNow("common.copied", "복사됨")))
                  }
                >
                  <CopyIcon className="size-4" /> {tfNow("shell.i069", "복사")}
                </Button>
                <Button
                  variant="outline"
                  onClick={() => {
                    const blob = new Blob([script], { type: "text/plain" });
                    const a = document.createElement("a");
                    a.href = URL.createObjectURL(blob);
                    a.download = payloadForm.os === "windows" ? "update.ps1" : "update.py";
                    a.click();
                    URL.revokeObjectURL(a.href);
                  }}
                >
                  <DownloadIcon className="size-4" /> {tfNow("findings.i040", "다운로드")}
                </Button>
              </div>
            </>
          )}
        </DialogContent>
      </Dialog>
    </Card>
  );
}
