"use client";

import * as React from "react";

import {
  HeartPulseIcon,
  Loader2Icon,
  PencilIcon,
  PlayIcon,
  PlusIcon,
  RefreshCwIcon,
  ScrollTextIcon,
  SearchIcon,
  Trash2Icon,
} from "lucide-react";
import { toast } from "sonner";

import { PageHeader } from "@/components/page-header";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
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
import { tfNow } from "@/lib/i18n/now";
import type { WebShellRow, WebShellStats } from "@/lib/types";

// WebShell 대장(S2): 관리자가 수동으로 등록/실행/상태 확인한다. 반드시 작업에 바인딩하고 승인됨을 체크해야 한다.
// 전량 감사. 상태 확인 기준: HTTP 2xx/3xx이고 응답에 무작위 확인 표식이 있어야 살아 있는 것으로 본다.
export default function WebShellsPage() {
  const [rows, setRows] = React.useState<WebShellRow[]>([]);
  const [loading, setLoading] = React.useState(true);
  const [addOpen, setAddOpen] = React.useState(false);
  const [saving, setSaving] = React.useState(false);
  const [exec, setExec] = React.useState<WebShellRow | null>(null);
  const [command, setCommand] = React.useState("");
  const [output, setOutput] = React.useState("");
  const [running, setRunning] = React.useState(false);
  const [audit, setAudit] = React.useState<{ id: number; command: string; status: number; at: string }[] | null>(null);
  const [q, setQ] = React.useState("");
  const [status, setStatus] = React.useState<"all" | "alive" | "dead" | "unchecked">("all");
  const [taskFilter, setTaskFilter] = React.useState("all");
  const [stats, setStats] = React.useState<WebShellStats | null>(null);
  const [probing, setProbing] = React.useState(false);
  const [edit, setEdit] = React.useState<WebShellRow | null>(null);
  const [editForm, setEditForm] = React.useState({
    name: "",
    url: "",
    method: "POST",
    encoding: "raw",
    kind: "",
    host: "",
    os: "",
    privilege: "",
    path: "",
    note: "",
    body_template: "",
  });
  const [editSaving, setEditSaving] = React.useState(false);
  const [form, setForm] = React.useState({
    task_id: "",
    asset_id: "",
    name: "",
    url: "",
    method: "POST",
    body_template: "cmd={cmd}",
    encoding: "raw",
    authorized: false,
  });

  const load = React.useCallback(async () => {
    setLoading(true);
    try {
      const r = await api.webshells({
        q: q.trim() || undefined,
        status: status === "all" ? undefined : status,
        task_id: taskFilter === "all" ? undefined : Number(taskFilter),
      });
      setRows(r.webshells ?? []);
      setStats(r.stats ?? null);
    } catch (e) {
      toast.error(tfNow("egress.i001", "로드 실패: {e}", { e: String(e) }));
    } finally {
      setLoading(false);
    }
  }, [q, status, taskFilter]);
  React.useEffect(() => {
    const t = window.setTimeout(() => void load(), 250);
    return () => window.clearTimeout(t);
  }, [load]);

  const probeOne = async (r: WebShellRow) => {
    try {
      const res = await api.probeWebshell(r.id);
      toast[res.alive ? "success" : "error"](
        res.alive
          ? tfNow("wsh.i001", "WebShell#{id} 생존", { id: r.id })
          : tfNow("wsh.i002", "WebShell#{id} 연결 끊김: {status}", { id: r.id, status: res.error || res.status }),
      );
      void load();
    } catch (e) {
      toast.error(tfNow("wsh.i003", "생존 확인 실패: {e}", { e: String(e) }));
    }
  };

  const probeAll = async () => {
    if (probing) return;
    setProbing(true);
    try {
      const res = await api.probeAllWebshells();
      const alive = res.items.filter((i) => i.alive).length;
      toast.success(tfNow("wsh.i004", "생존 확인 완료: {alive}/{length} 생존", { alive: alive, length: res.items.length }));
      void load();
    } catch (e) {
      toast.error(tfNow("wsh.i005", "일괄 생존 확인 실패: {e}", { e: String(e) }));
    } finally {
      setProbing(false);
    }
  };

  const openEdit = (r: WebShellRow) => {
    setEdit(r);
    setEditForm({
      name: r.name,
      url: r.url,
      method: r.method,
      encoding: r.encoding,
      kind: r.kind || "",
      host: r.host || "",
      os: r.os || "",
      privilege: r.privilege || "",
      path: r.path || "",
      note: r.note || "",
      body_template: "",
    });
  };

  const saveEdit = async () => {
    if (!edit) return;
    setEditSaving(true);
    try {
      await api.updateWebshell(edit.id, {
        name: editForm.name,
        url: editForm.url,
        method: editForm.method,
        encoding: editForm.encoding as "raw" | "base64",
        kind: editForm.kind,
        host: editForm.host,
        os: editForm.os,
        privilege: editForm.privilege,
        path: editForm.path,
        note: editForm.note,
        ...(editForm.body_template.trim() ? { body_template: editForm.body_template } : {}),
      });
      toast.success(tfNow("common.saved", "저장되었습니다"));
      setEdit(null);
      void load();
    } catch (e) {
      toast.error(tfNow("assets.i042", "저장 실패: {e}", { e: String(e) }));
    } finally {
      setEditSaving(false);
    }
  };

  const add = async () => {
    if (!form.authorized) {
      toast.error(tfNow("wsh.i006", "「권한 확보」에 체크해야 합니다"));
      return;
    }
    setSaving(true);
    try {
      await api.createWebshell({
        task_id: Number(form.task_id) || 0,
        asset_id: form.asset_id ? Number(form.asset_id) : undefined,
        name: form.name.trim() || form.url,
        url: form.url.trim(),
        method: form.method,
        body_template: form.body_template,
        encoding: form.encoding as "raw" | "base64",
        authorized: true,
      });
      toast.success(tfNow("wsh.i007", "등록됨(템플릿은 암호화 저장)"));
      setAddOpen(false);
      setForm({
        task_id: "",
        asset_id: "",
        name: "",
        url: "",
        method: "POST",
        body_template: "cmd={cmd}",
        encoding: "raw",
        authorized: false,
      });
      void load();
    } catch (e) {
      toast.error(tfNow("egress.i004", "등록 실패: {e}", { e: String(e) }));
    } finally {
      setSaving(false);
    }
  };

  const run = async () => {
    if (!exec || !command.trim() || running) return;
    setRunning(true);
    try {
      const r = await api.execWebshell(exec.id, command);
      setOutput(`status=${r.status}\n\n${r.body}`);
      toast.success(tfNow("wsh.i008", "실행됨(감사 기록)"));
    } catch (e) {
      toast.error(tfNow("wsh.i009", "실행 실패: {e}", { e: String(e) }));
    } finally {
      setRunning(false);
    }
  };

  const del = async (r: WebShellRow) => {
    if (!window.confirm(tfNow("wsh.i010", "WebShell#{id}을(를) 삭제할까요?", { id: r.id }))) return;
    try {
      await api.deleteWebshell(r.id);
      void load();
    } catch (e) {
      toast.error(tfNow("assets.i003", "삭제 실패: {e}", { e: String(e) }));
    }
  };

  const showAudit = async (r: WebShellRow) => {
    try {
      const a = await api.webshellAudit(r.id);
      setAudit(a.audit ?? []);
    } catch (e) {
      toast.error(tfNow("wsh.i011", "감사 읽기 실패: {e}", { e: String(e) }));
    }
  };

  return (
    <div className="space-y-4 p-4 md:p-6">
      <PageHeader
        title={tfNow("nav.webshells", "웹셸 대장")}
        description={tfNow(
          "wsh.i012",
          "WebShell 통합 장부: 관리자가 수동으로 등록·실행하며, 작업 바인딩과 권한 확인이 필수입니다. 요청 템플릿은 볼트에 암호화 저장되고 매 실행 시 감사를 기록합니다. 생존 여부는 「랜덤 마커 에코」 기준이며, 마커 없는 200은 연결 끊김으로 처리합니다.",
        )}
        actions={
          <>
            <span className="hidden items-center gap-2 text-xs text-muted-foreground sm:flex">
              <span className="inline-flex items-center gap-1">
                <HeartPulseIcon className="size-3.5 text-emerald-600" /> {tfNow("wsh.i014", "생존")} {stats?.alive ?? "—"}
              </span>
              <span>{tfNow("wsh.i015", "연결 끊김")} {stats?.dead ?? "—"}</span>
              <span>{tfNow("wsh.i016", "미확인")} {stats?.unchecked ?? "—"}</span>
            </span>
            <Button variant="outline" onClick={() => void probeAll()} disabled={probing}>
              {probing ? <Loader2Icon className="size-4 animate-spin" /> : <HeartPulseIcon className="size-4" />}
              {tfNow("wsh.i040", "전체 생존 확인")}
            </Button>
            <Button variant="outline" size="icon" onClick={() => void load()} disabled={loading}>
              <RefreshCwIcon className={loading ? "size-4 animate-spin" : "size-4"} />
            </Button>
            <Button onClick={() => setAddOpen(true)}>
              <PlusIcon className="size-4" /> {tfNow("wsh.i025", "WebShell 등록")}
            </Button>
          </>
        }
      />
      <Card>
        <CardContent className="pt-4">
          <div className="mb-3 flex flex-wrap items-center gap-2">
            <div className="relative min-w-[12rem] flex-1">
              <SearchIcon className="pointer-events-none absolute top-2.5 left-2 size-4 text-muted-foreground" />
              <Input
                value={q}
                onChange={(e) => setQ(e.target.value)}
                placeholder={tfNow("wsh.i013", "이름 / URL / 호스트 / 비고 검색")}
                className="pl-8"
              />
            </div>
            <Select value={status} onValueChange={(v) => setStatus(v as typeof status)}>
              <SelectTrigger className="w-32">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="all">{tfNow("tasks.filter.allStatuses", "전체 상태")}</SelectItem>
                <SelectItem value="alive">{tfNow("wsh.i014", "생존")}</SelectItem>
                <SelectItem value="dead">{tfNow("wsh.i015", "연결 끊김")}</SelectItem>
                <SelectItem value="unchecked">{tfNow("wsh.i016", "미확인")}</SelectItem>
              </SelectContent>
            </Select>
            {stats && Object.keys(stats.by_task).length > 1 && (
              <Select value={taskFilter} onValueChange={setTaskFilter}>
                <SelectTrigger className="w-32">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="all">{tfNow("findings.filter.allTasks", "전체 작업")}</SelectItem>
                  {Object.entries(stats.by_task).map(([tid, n]) => (
                    <SelectItem key={tid} value={tid}>
                      {tfNow("llm.i299", "작업 #")}{tid}（{n}）
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            )}
          </div>
          <Table className="w-full table-fixed">
            <TableHeader>
              <TableRow>
                <TableHead className="hidden w-10 lg:table-cell">ID</TableHead>
                <TableHead className="w-auto sm:w-28">{tfNow("wsh.i017", "이름 / 유형")}</TableHead>
                <TableHead className="hidden w-28 lg:table-cell">{tfNow("wsh.i018", "호스트 / 권한")}</TableHead>
                <TableHead className="w-auto sm:w-40">URL</TableHead>
                <TableHead className="hidden w-24 xl:table-cell">{tfNow("wsh.i019", "작업 / 출처")}</TableHead>
                <TableHead className="hidden w-24 lg:table-cell">{tfNow("wsh.i020", "생존 확인 상태")}</TableHead>
                <TableHead className="w-28 text-right">{tfNow("common.actions", "작업")}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {rows.length === 0 && (
                <TableRow>
                  <TableCell colSpan={7} className="py-10 text-center text-sm text-muted-foreground">
                    {loading ? tfNow("common.loading", "불러오는 중…") : tfNow("wsh.i021", "등록된 항목이 없습니다.")}
                  </TableCell>
                </TableRow>
              )}
              {rows.map((r) => (
                <TableRow key={r.id}>
                  <TableCell className="hidden font-mono text-xs lg:table-cell">#{r.id}</TableCell>
                  <TableCell className="max-w-0 text-xs">
                    <div className="truncate font-medium" title={r.note || r.name}>
                      {r.name}
                    </div>
                    <div className="truncate text-[10px] text-muted-foreground">
                      {[r.kind, r.path].filter(Boolean).join(" · ") || "—"}
                    </div>
                  </TableCell>
                  <TableCell className="hidden max-w-0 text-xs lg:table-cell">
                    <div className="truncate font-mono" title={r.host}>
                      {r.host || "—"}
                    </div>
                    <div className="truncate text-[10px] text-muted-foreground">
                      {[r.os, r.privilege].filter(Boolean).join(" · ") || "—"}
                    </div>
                  </TableCell>
                  <TableCell className="max-w-0 text-xs">
                    <div className="truncate font-mono" title={`${r.method} ${r.url}`}>
                      {r.url}
                    </div>
                  </TableCell>
                  <TableCell className="hidden text-xs xl:table-cell">
                    #{r.task_id}
                    <span className="ml-1 text-[10px] text-muted-foreground">{r.source || "manual"}</span>
                  </TableCell>
                  <TableCell className="hidden text-xs lg:table-cell">
                    {r.last_checked_at ? (
                      <span
                        className={
                          r.last_status && r.last_status >= 200 && r.last_status < 400 && !r.last_error
                            ? "text-success"
                            : "text-destructive"
                        }
                        title={r.last_error || ""}
                      >
                        {r.last_status && r.last_status >= 200 && r.last_status < 400 && !r.last_error
                          ? tfNow("wsh.i014", "생존")
                          : tfNow("wsh.i015", "연결 끊김")}
                        <span className="ml-1 font-mono text-[10px]">{r.last_status || ""}</span>
                      </span>
                    ) : (
                      <span className="text-muted-foreground">{tfNow("wsh.i016", "미확인")}</span>
                    )}
                  </TableCell>
                  <TableCell className="text-right">
                    <div className="flex justify-end gap-1">
                      <Button
                        variant="ghost"
                        size="icon"
                        title={tfNow("wsh.i022", "생존 확인")}
                        onClick={() => void probeOne(r)}
                      >
                        <HeartPulseIcon className="size-4" />
                      </Button>
                      <Button
                        variant="ghost"
                        size="icon"
                        title={tfNow("common.edit", "편집")}
                        onClick={() => openEdit(r)}
                      >
                        <PencilIcon className="size-4" />
                      </Button>
                      <Button
                        variant="ghost"
                        size="icon"
                        title={tfNow("wsh.i023", "실행")}
                        onClick={() => {
                          setExec(r);
                          setCommand("");
                          setOutput("");
                        }}
                      >
                        <PlayIcon className="size-4" />
                      </Button>
                      <Button
                        variant="ghost"
                        size="icon"
                        title={tfNow("wsh.i024", "감사")}
                        onClick={() => void showAudit(r)}
                      >
                        <ScrollTextIcon className="size-4" />
                      </Button>
                      <Button
                        variant="ghost"
                        size="icon"
                        title={tfNow("common.delete", "삭제")}
                        onClick={() => void del(r)}
                      >
                        <Trash2Icon className="size-4 text-destructive" />
                      </Button>
                    </div>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </CardContent>
      </Card>

      <Dialog open={addOpen} onOpenChange={setAddOpen}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>{tfNow("wsh.i025", "WebShell 등록")}</DialogTitle>
            <DialogDescription>
              {tfNow("wsh.i041", "서면으로 승인된 호스트에만 사용할 수 있습니다. 템플릿에 사용됨")} <code>{"{cmd}"}</code> {tfNow("wsh.i026", "또는")} <code>{"{b64}"}</code>{" "}
              {tfNow("wsh.i042", "자리 표시자; GET 유형 셸은 URL에만 자리 표시자를 쓰고 요청 본문을 비워 둘 수 있습니다.")}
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
                <Label>{tfNow("wsh.i027", "자산 ID(선택)")}</Label>
                <Input value={form.asset_id} onChange={(e) => setForm({ ...form, asset_id: e.target.value })} />
              </div>
            </div>
            <div className="space-y-1.5">
              <Label>{tfNow("tasks.table.name", "이름")}</Label>
              <Input
                value={form.name}
                onChange={(e) => setForm({ ...form, name: e.target.value })}
                placeholder={tfNow("wsh.i028", "예: shop-admin-upload")}
              />
            </div>
            <div className="space-y-1.5">
              <Label>URL</Label>
              <Input
                value={form.url}
                onChange={(e) => setForm({ ...form, url: e.target.value })}
                placeholder="https://target/uploads/x.php"
                className="font-mono text-xs"
              />
            </div>
            <div className="grid grid-cols-2 gap-3">
              <div className="space-y-1.5">
                <Label>{tfNow("traffic.method", "메서드")}</Label>
                <Select value={form.method} onValueChange={(v) => setForm({ ...form, method: v })}>
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="POST">POST</SelectItem>
                    <SelectItem value="GET">GET</SelectItem>
                  </SelectContent>
                </Select>
              </div>
              <div className="space-y-1.5">
                <Label>{tfNow("plab.i007", "인코딩")}</Label>
                <Select value={form.encoding} onValueChange={(v) => setForm({ ...form, encoding: v })}>
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="raw">raw</SelectItem>
                    <SelectItem value="base64">base64</SelectItem>
                  </SelectContent>
                </Select>
              </div>
            </div>
            <div className="space-y-1.5">
              <Label>{tfNow("wsh.i029", "요청 본문 템플릿(GET 형은 비울 수 있음, 플레이스홀더에 URL 작성)")}</Label>
              <Textarea
                rows={4}
                className="font-mono text-xs"
                value={form.body_template}
                onChange={(e) => setForm({ ...form, body_template: e.target.value })}
              />
            </div>
            <div className="flex items-center gap-2">
              <Checkbox
                checked={form.authorized}
                onCheckedChange={(v) => setForm({ ...form, authorized: !!v })}
                id="ws-auth"
              />
              <Label htmlFor="ws-auth">{tfNow("wsh.i030", "이 호스트가 서면 권한 범위 내에 있음을 확인합니다")}</Label>
            </div>
          </div>
          <DialogFooter>
            <Button variant="outline" onClick={() => setAddOpen(false)}>
              {tfNow("common.cancel", "취소")}
            </Button>
            <Button onClick={() => void add()} disabled={saving}>
              {saving ? tfNow("common.saving", "저장 중…") : tfNow("common.save", "저장")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog open={!!exec} onOpenChange={(o) => !o && setExec(null)}>
        <DialogContent className="sm:max-w-2xl">
          <DialogHeader>
            <DialogTitle>{tfNow("wsh.i043", "명령 실행 · WebShell#")}{exec?.id}</DialogTitle>
            <DialogDescription>
              <span className="font-mono text-xs break-all">{exec?.url}</span>
              <br />
              {tfNow("llm.i299", "작업 #")}{exec?.task_id} · {exec?.method} {tfNow("wsh.i044", "· 명령과 출력이 감사됩니다. 보고서에 붙여넣지 마세요.")}
            </DialogDescription>
          </DialogHeader>
          <div className="space-y-2">
            <Input
              value={command}
              onChange={(e) => setCommand(e.target.value)}
              placeholder="id / whoami"
              className="font-mono text-xs"
            />
            <div className="max-h-[40vh] overflow-auto rounded border bg-muted/30 p-2">
              <pre className="whitespace-pre-wrap text-xs">{output || tfNow("wsh.i031", "(출력 없음)")}</pre>
            </div>
          </div>
          <DialogFooter>
            <Button variant="outline" onClick={() => setExec(null)}>
              {tfNow("common.off", "꺼짐")}
            </Button>
            <Button onClick={() => void run()} disabled={!command.trim() || running}>
              {running ? tfNow("wsh.i032", "실행 중…") : tfNow("wsh.i023", "실행")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog open={!!edit} onOpenChange={(o) => !o && setEdit(null)}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>{tfNow("wsh.i045", "웹쉘 편집#")}{edit?.id}</DialogTitle>
            <DialogDescription>{tfNow("wsh.i033", "작업 바인딩은 변경할 수 없습니다. 템플릿을 비우면 기존 것을 사용합니다.")}</DialogDescription>
          </DialogHeader>
          <div className="grid max-h-[70vh] gap-3 overflow-auto pr-1">
            <div className="space-y-1.5">
              <Label>{tfNow("tasks.table.name", "이름")}</Label>
              <Input value={editForm.name} onChange={(e) => setEditForm({ ...editForm, name: e.target.value })} />
            </div>
            <div className="space-y-1.5">
              <Label>URL</Label>
              <Input
                value={editForm.url}
                onChange={(e) => setEditForm({ ...editForm, url: e.target.value })}
                className="font-mono text-xs"
              />
            </div>
            <div className="grid grid-cols-2 gap-3">
              <div className="space-y-1.5">
                <Label>{tfNow("traffic.method", "메서드")}</Label>
                <Select value={editForm.method} onValueChange={(v) => setEditForm({ ...editForm, method: v })}>
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="POST">POST</SelectItem>
                    <SelectItem value="GET">GET</SelectItem>
                  </SelectContent>
                </Select>
              </div>
              <div className="space-y-1.5">
                <Label>{tfNow("plab.i007", "인코딩")}</Label>
                <Select value={editForm.encoding} onValueChange={(v) => setEditForm({ ...editForm, encoding: v })}>
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="raw">raw</SelectItem>
                    <SelectItem value="base64">base64</SelectItem>
                  </SelectContent>
                </Select>
              </div>
            </div>
            <div className="grid grid-cols-2 gap-3">
              <div className="space-y-1.5">
                <Label>{tfNow("wsh.i034", "호스트")}</Label>
                <Input value={editForm.host} onChange={(e) => setEditForm({ ...editForm, host: e.target.value })} />
              </div>
              <div className="space-y-1.5">
                <Label>{tfNow("tasks.i071", "유형")}</Label>
                <Input
                  value={editForm.kind}
                  onChange={(e) => setEditForm({ ...editForm, kind: e.target.value })}
                  placeholder="php / jsp / aspx"
                />
              </div>
              <div className="space-y-1.5">
                <Label>OS</Label>
                <Input value={editForm.os} onChange={(e) => setEditForm({ ...editForm, os: e.target.value })} />
              </div>
              <div className="space-y-1.5">
                <Label>{tfNow("wsh.i035", "권한")}</Label>
                <Input
                  value={editForm.privilege}
                  onChange={(e) => setEditForm({ ...editForm, privilege: e.target.value })}
                />
              </div>
            </div>
            <div className="space-y-1.5">
              <Label>{tfNow("wsh.i036", "배포 경로")}</Label>
              <Input
                value={editForm.path}
                onChange={(e) => setEditForm({ ...editForm, path: e.target.value })}
                className="font-mono text-xs"
              />
            </div>
            <div className="space-y-1.5">
              <Label>{tfNow("icept.i019", "비고")}</Label>
              <Input value={editForm.note} onChange={(e) => setEditForm({ ...editForm, note: e.target.value })} />
            </div>
            <div className="space-y-1.5">
              <Label>{tfNow("wsh.i037", "요청 본문 템플릿(비우면 변경 안 함)")}</Label>
              <Textarea
                rows={3}
                className="font-mono text-xs"
                value={editForm.body_template}
                onChange={(e) => setEditForm({ ...editForm, body_template: e.target.value })}
                placeholder={editForm.encoding === "base64" ? "cmd={b64}" : "cmd={cmd}"}
              />
            </div>
          </div>
          <DialogFooter>
            <Button variant="outline" onClick={() => setEdit(null)}>
              {tfNow("common.cancel", "취소")}
            </Button>
            <Button onClick={() => void saveEdit()} disabled={editSaving}>
              {editSaving ? tfNow("common.saving", "저장 중…") : tfNow("common.save", "저장")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog open={!!audit} onOpenChange={(o) => !o && setAudit(null)}>
        <DialogContent className="sm:max-w-2xl">
          <DialogHeader>
            <DialogTitle>{tfNow("wsh.i038", "실행 감사")}</DialogTitle>
          </DialogHeader>
          <div className="max-h-[60vh] overflow-auto">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{tfNow("findings.col.time", "시간")}</TableHead>
                  <TableHead>{tfNow("mcp.i021", "명령")}</TableHead>
                  <TableHead>{tfNow("tasks.table.status", "상태")}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {(audit ?? []).map((a) => (
                  <TableRow key={a.id}>
                    <TableCell className="text-xs">{a.at ? new Date(a.at).toLocaleString("zh-CN") : "—"}</TableCell>
                    <TableCell className="font-mono text-xs">{a.command}</TableCell>
                    <TableCell className="text-xs">{a.status}</TableCell>
                  </TableRow>
                ))}
                {(audit ?? []).length === 0 && (
                  <TableRow>
                    <TableCell colSpan={3} className="py-8 text-center text-sm text-muted-foreground">
                      {tfNow("wsh.i039", "기록이 아직 없습니다")}
                    </TableCell>
                  </TableRow>
                )}
              </TableBody>
            </Table>
          </div>
          <DialogFooter>
            <Button onClick={() => setAudit(null)}>{tfNow("common.off", "꺼짐")}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
