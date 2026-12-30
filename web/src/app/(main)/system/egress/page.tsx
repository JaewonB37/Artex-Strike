"use client";

import * as React from "react";

import { CableIcon, PlayIcon, PlusIcon, RefreshCwIcon, SquareIcon, Trash2Icon, UploadCloudIcon } from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { useConfirm } from "@/components/ui/confirm-dialog";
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
import type { SSHProvider } from "@/lib/types";

// 실행 → SSH 점프 호스트(v0.7.1): 승인된 호스트를 SOCKS5 출구로 쓴다.
// 비밀번호/개인 키는 자격 증명 보관소에만 들어간다. 시작한 뒤 로컬 socks5://127.0.0.1:port를 프록시 풀에 추가하면 된다.
export default function EgressPage() {
  const confirm = useConfirm();
  const [rows, setRows] = React.useState<SSHProvider[]>([]);
  const [loading, setLoading] = React.useState(true);
  const [addOpen, setAddOpen] = React.useState(false);
  const [saving, setSaving] = React.useState(false);
  const [busyId, setBusyId] = React.useState<number | null>(null);
  const [form, setForm] = React.useState({
    name: "",
    host: "",
    port: "22",
    user: "root",
    auth_kind: "key",
    secret: "",
  });

  const load = React.useCallback(async () => {
    setLoading(true);
    try {
      const r = await api.sshProviders();
      setRows(r.providers ?? []);
    } catch (e) {
      toast.error(tfNow("egress.i001", "로드 실패: {e}", { e: String(e) }));
    } finally {
      setLoading(false);
    }
  }, []);

  React.useEffect(() => {
    void load();
  }, [load]);

  const add = async () => {
    if (!form.host.trim() || !form.user.trim() || !form.secret.trim()) {
      toast.error(tfNow("egress.i002", "host / user / 개인 키 또는 비밀번호는 필수입니다"));
      return;
    }
    setSaving(true);
    try {
      await api.createSSHProvider({
        name: form.name.trim() || undefined,
        host: form.host.trim(),
        port: Number(form.port) || 22,
        user: form.user.trim(),
        auth_kind: form.auth_kind as "key" | "password",
        secret: form.secret,
      });
      toast.success(tfNow("egress.i003", "점프 호스트가 등록되었습니다(키는 암호화 저장)"));
      setAddOpen(false);
      setForm({ name: "", host: "", port: "22", user: "root", auth_kind: "key", secret: "" });
      void load();
    } catch (e) {
      toast.error(tfNow("egress.i004", "등록 실패: {e}", { e: String(e) }));
    } finally {
      setSaving(false);
    }
  };

  const start = async (row: SSHProvider) => {
    if (busyId !== null) return;
    setBusyId(row.id);
    try {
      const r = await api.startSSHProvider(row.id);
      toast.success(tfNow("egress.i005", "시작됨: {socksAddr}", { socksAddr: r.socks_addr }));
      void load();
    } catch (e) {
      toast.error(tfNow("egress.i006", "시작 실패: {e}", { e: String(e) }));
    } finally {
      setBusyId(null);
    }
  };
  const stop = async (row: SSHProvider) => {
    if (busyId !== null) return;
    setBusyId(row.id);
    try {
      await api.stopSSHProvider(row.id);
      toast.success(tfNow("status.intent.stopped", "중지됨"));
      void load();
    } catch (e) {
      toast.error(tfNow("egress.i007", "중지 실패: {e}", { e: String(e) }));
    } finally {
      setBusyId(null);
    }
  };
  const use = async (row: SSHProvider) => {
    if (busyId !== null) return;
    setBusyId(row.id);
    try {
      const r = await api.useSSHProvider(row.id);
      toast.success(
        tfNow("egress.i008", "프록시 풀에 추가됨: {socksAddr}(socks5 업스트림 허용)", { socksAddr: r.socks_addr }),
      );
    } catch (e) {
      toast.error(tfNow("egress.i009", "프록시 풀 추가 실패: {e}", { e: String(e) }));
    } finally {
      setBusyId(null);
    }
  };
  const del = async (row: SSHProvider) => {
    const ok = await confirm({
      title: tfNow("egress.i010", "점프 호스트를 삭제할까요?"),
      description: tfNow("egress.i011", "점프 호스트「{name}」을 삭제하면, 이에 의존하는 egress와 프록시 풀 항목을 다시 설정해야 합니다.", {
        name: row.name,
      }),
      confirmText: tfNow("common.delete", "삭제"),
      destructive: true,
    });
    if (!ok) return;
    try {
      await api.deleteSSHProvider(row.id);
      toast.success(tfNow("status.intent.deleted", "삭제됨"));
      void load();
    } catch (e) {
      toast.error(tfNow("assets.i003", "삭제 실패: {e}", { e: String(e) }));
    }
  };

  return (
    <div className="space-y-4 p-4 md:p-6">
      <Card>
        <CardHeader className="flex flex-row items-center justify-between gap-3">
          <div>
            <CardTitle className="flex items-center gap-2">
              <CableIcon className="size-5" /> {tfNow("nav.egress", "SSH 피벗")}
            </CardTitle>
            <p className="mt-1 text-sm text-muted-foreground">
              {tfNow("egress.i022", "SOCKS5 내보내기에 승인된 호스트 사용: 시작 후")} <code>socks5://127.0.0.1:port</code> {tfNow("egress.i023", "에이전트 풀에 가입하기만 하면 됩니다. 개인 키/비밀번호는 암호화되어 저장소에 저장되며 인터페이스는 credential_id만 반환합니다.")}
            </p>
          </div>
          <div className="flex gap-2">
            <Button variant="outline" size="icon" onClick={() => void load()} disabled={loading}>
              <RefreshCwIcon className={loading ? "size-4 animate-spin" : "size-4"} />
            </Button>
            <Button onClick={() => setAddOpen(true)}>
              <PlusIcon className="size-4" /> {tfNow("egress.i024", "점프 호스트 등록")}
            </Button>
          </div>
        </CardHeader>
        <CardContent>
          <Table className="w-full table-fixed">
            <TableHeader>
              <TableRow>
                <TableHead className="hidden w-12 sm:table-cell">ID</TableHead>
                <TableHead className="w-auto sm:w-28">{tfNow("tasks.table.name", "이름")}</TableHead>
                <TableHead className="w-auto sm:w-32">{tfNow("tasks.i024", "주소")}</TableHead>
                <TableHead className="hidden w-24 lg:table-cell">{tfNow("egress.i012", "사용자")}</TableHead>
                <TableHead className="hidden w-20 lg:table-cell">{tfNow("tasks.table.status", "상태")}</TableHead>
                <TableHead className="hidden w-28 xl:table-cell">{tfNow("egress.i013", "로컬 egress")}</TableHead>
                <TableHead className="w-28 text-right">{tfNow("common.actions", "작업")}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {rows.length === 0 && (
                <TableRow>
                  <TableCell colSpan={7} className="py-10 text-center text-sm text-muted-foreground">
                    {loading
                      ? tfNow("common.loading", "불러오는 중…")
                      : tfNow("egress.i014", "아직 점프 호스트가 없습니다. 우측 상단 「점프 호스트 등록」에서 host/port/user와 개인 키 또는 비밀번호를 입력하세요.")}
                  </TableCell>
                </TableRow>
              )}
              {rows.map((r) => (
                <TableRow key={r.id}>
                  <TableCell className="hidden font-mono text-xs sm:table-cell">#{r.id}</TableCell>
                  <TableCell className="truncate" title={r.name}>
                    {r.name}
                  </TableCell>
                  <TableCell className="truncate font-mono text-xs" title={`${r.host}:${r.port}`}>
                    {r.host}:{r.port}
                  </TableCell>
                  <TableCell className="hidden font-mono text-xs lg:table-cell">{r.user}</TableCell>
                  <TableCell className="hidden lg:table-cell">
                    {r.status === "running" ? (
                      <Badge>{tfNow("tasks.running", "실행 중")}</Badge>
                    ) : (
                      <Badge variant="secondary">{tfNow("status.intent.stopped", "중지됨")}</Badge>
                    )}
                  </TableCell>
                  <TableCell className="hidden font-mono text-xs xl:table-cell">{r.socks_addr || "—"}</TableCell>
                  <TableCell className="text-right">
                    <div className="flex justify-end gap-1">
                      {r.status === "running" ? (
                        <>
                          <Button
                            variant="ghost"
                            size="icon"
                            title={tfNow("c2.stop", "중지")}
                            disabled={busyId === r.id}
                            onClick={() => void stop(r)}
                          >
                            <SquareIcon className="size-4" />
                          </Button>
                          <Button
                            variant="ghost"
                            size="icon"
                            title={tfNow("egress.i015", "프록시 풀에 추가")}
                            disabled={busyId === r.id}
                            onClick={() => void use(r)}
                          >
                            <UploadCloudIcon className="size-4" />
                          </Button>
                        </>
                      ) : (
                        <Button
                          variant="ghost"
                          size="icon"
                          title={tfNow("c2n.i024", "시작")}
                          disabled={busyId === r.id}
                          onClick={() => void start(r)}
                        >
                          <PlayIcon className="size-4" />
                        </Button>
                      )}
                      <Button
                        variant="ghost"
                        size="icon"
                        title={tfNow("common.delete", "삭제")}
                        disabled={busyId === r.id}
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
            <DialogTitle>{tfNow("egress.i016", "SSH 점프 호스트 등록")}</DialogTitle>
            <DialogDescription>
              {tfNow("egress.i017", "권한을 획득한 호스트만 등록하세요. 개인 키/비밀번호는 자격 증명 볼트에 암호화되어 저장됩니다.")}
            </DialogDescription>
          </DialogHeader>
          <div className="grid gap-3">
            <div className="grid grid-cols-2 gap-3">
              <div className="space-y-1.5">
                <Label>{tfNow("tasks.i531", "이름(선택)")}</Label>
                <Input
                  value={form.name}
                  onChange={(e) => setForm({ ...form, name: e.target.value })}
                  placeholder={tfNow("egress.i018", "홍콩 점프 호스트")}
                />
              </div>
              <div className="space-y-1.5">
                <Label>{tfNow("egress.i019", "인증 방식")}</Label>
                <Select value={form.auth_kind} onValueChange={(v) => setForm({ ...form, auth_kind: v })}>
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="key">{tfNow("egress.i020", "개인 키")}</SelectItem>
                    <SelectItem value="password">{tfNow("auth.login.password", "비밀번호")}</SelectItem>
                  </SelectContent>
                </Select>
              </div>
            </div>
            <div className="grid grid-cols-3 gap-3">
              <div className="col-span-2 space-y-1.5">
                <Label>Host</Label>
                <Input
                  value={form.host}
                  onChange={(e) => setForm({ ...form, host: e.target.value })}
                  placeholder="1.2.3.4"
                />
              </div>
              <div className="space-y-1.5">
                <Label>{tfNow("assets.i020", "포트")}</Label>
                <Input value={form.port} onChange={(e) => setForm({ ...form, port: e.target.value })} />
              </div>
            </div>
            <div className="space-y-1.5">
              <Label>{tfNow("egress.i012", "사용자")}</Label>
              <Input value={form.user} onChange={(e) => setForm({ ...form, user: e.target.value })} />
            </div>
            <div className="space-y-1.5">
              <Label>
                {form.auth_kind === "key" ? tfNow("egress.i021", "개인 키(PEM)") : tfNow("auth.login.password", "비밀번호")}
              </Label>
              <Textarea
                rows={form.auth_kind === "key" ? 6 : 2}
                className="font-mono text-xs"
                value={form.secret}
                onChange={(e) => setForm({ ...form, secret: e.target.value })}
                placeholder={form.auth_kind === "key" ? "-----BEGIN OPENSSH PRIVATE KEY-----" : ""}
              />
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
    </div>
  );
}
