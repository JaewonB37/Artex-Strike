"use client";

import * as React from "react";

import { PlayIcon, RadioTower, RefreshCwIcon, SquareIcon } from "lucide-react";
import { toast } from "sonner";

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
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { api } from "@/lib/api";
import { useT } from "@/lib/i18n/i18n-provider";
import { tfNow } from "@/lib/i18n/now";
import type { C2Config, ListenerSession, ListenerView } from "@/lib/types";

import { C2NativeCard } from "./_components/c2-native-card";

const MODE_LABEL: Record<string, string> = {
  direct: tfNow("c2n.i042", "직접 연결(본기에서 도달 가능)"),
  ssh: tfNow("c2n.i043", "SSH 중계 호스팅"),
  manual: tfNow("c2n.i044", "수동 포워딩"),
};

function fmtBytes(n: number): string {
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  return `${(n / 1024 / 1024).toFixed(1)} MB`;
}

function fmtTime(iso: string): string {
  const d = new Date(iso);
  return isNaN(d.getTime()) ? iso : d.toLocaleString();
}

export default function C2Page() {
  const { t, tf } = useT();
  // ── C2 출구 설정 ──
  const [cfg, setCfg] = React.useState<C2Config | null>(null);
  const [mode, setMode] = React.useState<string>("direct");
  const [host, setHost] = React.useState("");
  const [ssh, setSsh] = React.useState("");
  const [pass, setPass] = React.useState("");
  const [key, setKey] = React.useState("");
  const [iface, setIface] = React.useState("");
  const [hasPass, setHasPass] = React.useState(false);
  const [savingCfg, setSavingCfg] = React.useState(false);

  // ── 리스너 ──
  const [listeners, setListeners] = React.useState<ListenerView[]>([]);
  const [name, setName] = React.useState("");
  const [port, setPort] = React.useState("");
  const [starting, setStarting] = React.useState(false);
  const [pendingStop, setPendingStop] = React.useState<ListenerView | null>(null);
  const [stopping, setStopping] = React.useState(false);
  const [expanded, setExpanded] = React.useState<string | null>(null);
  const [refreshing, setRefreshing] = React.useState(false);

  const loadCfg = React.useCallback(async () => {
    try {
      const c = await api.c2Config();
      setCfg(c);
      setMode(c.mode || "direct");
      setHost(c.host || "");
      setSsh(c.ssh || "");
      setKey(c.key || "");
      setIface(c.iface || "");
      setHasPass(c.has_pass);
      setPass("");
    } catch (e) {
      toast.error(tfNow("c2n.i045", "C2 구성 로드 실패: {message}", { message: (e as Error).message }));
    }
  }, []);

  const loadListeners = React.useCallback(async () => {
    setRefreshing(true);
    try {
      const r = await api.listeners();
      setListeners(r.listeners ?? []);
    } catch (e) {
      toast.error(tfNow("c2n.i046", "리스너 로드 실패: {message}", { message: (e as Error).message }));
    } finally {
      setRefreshing(false);
    }
  }, []);

  React.useEffect(() => {
    void loadCfg();
    void loadListeners();
    // 리스너 상태와 세션은 계속 바뀐다(대상 콜백이 언제든 들어옴). 작업 목록과 같은 주기로 10초마다 폴링한다.
    const t = setInterval(() => void loadListeners(), 10_000);
    return () => clearInterval(t);
  }, [loadCfg, loadListeners]);

  async function saveCfg() {
    setSavingCfg(true);
    try {
      const patch: Record<string, string> = { mode };
      if (mode === "manual" || mode === "ssh") patch.host = host;
      if (mode === "ssh") {
        patch.ssh = ssh;
        patch.key = key;
        // 비밀번호를 비워 두면 변경하지 않음. 비우려면 공백 하나를 입력해 trim하게 하는 모호함은 감수할 가치가 없다. 여기서는
        // 비워 두면 그대로 두는 것으로 정하고, 현재 설정 여부는 백엔드의 has_pass로 알린다.
        if (pass !== "") patch.password = pass;
      }
      if (mode === "direct") patch.iface = iface;
      const saved = await api.saveC2Config(patch);
      setCfg(saved);
      setHasPass(saved.has_pass);
      setPass("");
      toast.success(tfNow("c2n.i047", "C2 egress 구성 저장됨"));
    } catch (e) {
      toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message }));
    } finally {
      setSavingCfg(false);
    }
  }

  async function startListener() {
    const p = Number(port);
    const nm = name.trim();
    if (!nm) {
      toast.error(tfNow("c2n.i048", "리스너 이름을 입력하세요"));
      return;
    }
    if (!Number.isInteger(p) || p < 1024 || p > 65535) {
      toast.error(tfNow("c2n.i049", "포트는 1024-65535의 정수여야 합니다(낮은 포트는 특권 작업 — 외부 포워딩 사용)"));
      return;
    }
    setStarting(true);
    try {
      const r = await api.startListener(nm, p);
      toast.success(
        tfNow("c2n.i050", "리스너 {name} 시작, 콜백 주소 {lhost}:{lport}", {
          name: r.name,
          lhost: r.connect_back.lhost,
          lport: r.connect_back.lport,
        }),
      );
      setName("");
      setPort("");
      await loadListeners();
      setExpanded(r.name);
    } catch (e) {
      toast.error(tfNow("c2n.i051", "시작 실패: {message}", { message: (e as Error).message }));
    } finally {
      setStarting(false);
    }
  }

  async function stopListener(l: ListenerView) {
    setStopping(true);
    try {
      const r = await api.stopListener(l.name);
      toast.success(
        tfNow("c2n.i052", "{stopped} 중지됨({length}개 세션 보관됨)", {
          stopped: r.stopped,
          length: r.sessions.length,
        }),
      );
      setPendingStop(null);
      await loadListeners();
    } catch (e) {
      toast.error(tfNow("chat.i011", "중지 실패: {message}", { message: (e as Error).message }));
    } finally {
      setStopping(false);
    }
  }

  return (
    <div className="flex h-full flex-col gap-4 overflow-y-auto p-4">
      {/* ── 네이티브 C2(스크립트 임플란트) ── */}
      <C2NativeCard />

      {/* ── C2 출구 설정 ── */}
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-base">
            <RadioTower className="size-4" /> {tfNow("c2n.i070", "C2 출구")}
          </CardTitle>
        </CardHeader>
        <CardContent className="grid gap-4">
          <p className="text-muted-foreground text-sm">
            {tfNow("c2n.i071", "리바운드 셸/OOB를 연결할 위치를 결정합니다.")}<b>direct</b>{tfNow("c2n.i072", "=로컬 연결 가능성(제로 구성);")}
            <b>ssh</b>{tfNow("c2n.i073", "=이 기계에는 공용 네트워크 + 공용 네트워크 전송 기계가 없으며 플랫폼은 자동으로 SSH 역방향 터널을 구축합니다(연결 해제 및 재연결, 모니터 시작 및 중지).")}
            <b>manual</b>
            {tfNow("c2n.i053", "=수동 포워딩 존재, 중계 주소만 표시. agent 호출")} <code>listener_start</code> {tfNow("c2n.i074", "이 구성을 사용하면 루프백 주소가 해결되므로 네트워크 상태를 직접 판단할 필요가 없습니다.")}
          </p>
          <div className="grid gap-2 sm:max-w-sm">
            <Label>{t("c2.mode")}</Label>
            <Select value={mode} onValueChange={setMode}>
              <SelectTrigger>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="direct">{tfNow("c2n.i054", "direct · 본기 도달 가능")}</SelectItem>
                <SelectItem value="ssh">{tfNow("c2n.i055", "ssh · 공인 중계 호스트")}</SelectItem>
                <SelectItem value="manual">{tfNow("c2n.i056", "manual · 기존 수동 포워딩")}</SelectItem>
              </SelectContent>
            </Select>
          </div>
          {(mode === "ssh" || mode === "manual") && (
            <div className="grid gap-2 sm:max-w-sm">
              <Label>{tfNow("c2n.i057", "중계기 공인 주소(대상에 반환되는 LHOST)")}</Label>
              <Input
                value={host}
                onChange={(e) => setHost(e.target.value)}
                placeholder={tfNow("c2n.i058", "예: 1.2.3.4")}
              />
            </div>
          )}
          {mode === "ssh" && (
            <>
              <div className="grid gap-2 sm:max-w-sm">
                <Label>{tfNow("c2n.i059", "중계기 SSH(user@host[:port])")}</Label>
                <Input value={ssh} onChange={(e) => setSsh(e.target.value)} placeholder="root@1.2.3.4:22" />
              </div>
              <div className="grid gap-2 sm:max-w-sm">
                <Label>{tfNow("c2n.i075", "SSH 비밀번호")}{hasPass ? tfNow("c2n.i060", "(설정됨, 비우면 유지)") : ""}</Label>
                <Input
                  type="password"
                  value={pass}
                  onChange={(e) => setPass(e.target.value)}
                  placeholder={hasPass ? "••••••••" : tfNow("c2n.i061", "중계기 SSH 비밀번호")}
                />
              </div>
              <div className="grid gap-2 sm:max-w-sm">
                <Label>{tfNow("c2n.i062", "SSH 개인 키 경로(선택, 비밀번호와 택일)")}</Label>
                <Input value={key} onChange={(e) => setKey(e.target.value)} placeholder="/root/.ssh/id_rsa" />
              </div>
            </>
          )}
          {mode === "direct" && (
            <div className="grid gap-2 sm:max-w-sm">
              <Label>{tfNow("c2n.i063", "egress NIC(선택, 비우면 기본 라우트 소스 주소)")}</Label>
              <Input
                value={iface}
                onChange={(e) => setIface(e.target.value)}
                placeholder={tfNow("c2n.i064", "예: eth0")}
              />
            </div>
          )}
          <div>
            <Button onClick={saveCfg} disabled={savingCfg}>
              {savingCfg ? tf("common.saving", "저장 중…") : t("c2.saveConfig")}
            </Button>
            {cfg && (
              <span className="text-muted-foreground ml-3 text-sm">
                {t("c2.current")}
                <b>{MODE_LABEL[cfg.mode] ?? cfg.mode}</b>
                {cfg.ssh ? ` · ${cfg.ssh}` : ""}
              </span>
            )}
          </div>
        </CardContent>
      </Card>

      {/* ── 리스너 ── */}
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center justify-between text-base">
            <span className="flex items-center gap-2">
              <RadioTower className="size-4" /> {tf("c2.receiversN", "콜백 수신기({n})", { n: listeners.length })}
            </span>
            <Button size="sm" variant="outline" onClick={() => void loadListeners()} disabled={refreshing}>
              <RefreshCwIcon className={refreshing ? "animate-spin" : ""} /> {t("common.refresh")}
            </Button>
          </CardTitle>
        </CardHeader>
        <CardContent className="grid gap-4">
          <div className="grid items-end gap-2 sm:grid-cols-[1fr_140px_auto]">
            <div className="grid gap-1">
              <Label>{t("c2.listenerName")}</Label>
              <Input
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder={tfNow("c2n.i065", "예: shell-main")}
              />
            </div>
            <div className="grid gap-1">
              <Label>{t("c2.port")}</Label>
              <Input value={port} onChange={(e) => setPort(e.target.value)} placeholder="4444" inputMode="numeric" />
            </div>
            <Button onClick={() => void startListener()} disabled={starting}>
              <PlayIcon /> {starting ? tf("c2.starting", "시작 중…") : t("c2.startListener")}
            </Button>
          </div>

          {listeners.length === 0 && <p className="text-muted-foreground text-sm">{t("c2.emptyListeners")}</p>}

          {listeners.map((l) => (
            <div key={l.name} className="rounded-lg border">
              <div className="flex flex-wrap items-center gap-2 p-3">
                <Badge variant="secondary">{l.name}</Badge>
                <span className="font-mono text-sm">:{l.port}</span>
                <span className="text-muted-foreground text-sm">{tfNow("c2n.i076", "시작")} {fmtTime(l.started_at)}</span>
                <Badge variant={l.sessions.some((s) => s.open) ? "default" : "outline"}>
                  {tf("c2.sessionsN", "{n} 세션", { n: l.sessions.length })}
                </Badge>
                <div className="grow" />
                <Button size="sm" variant="ghost" onClick={() => setExpanded(expanded === l.name ? null : l.name)}>
                  {expanded === l.name ? t("c2.hideSessions") : t("c2.viewSessions")}
                </Button>
                <Button size="sm" variant="outline" className="text-destructive" onClick={() => setPendingStop(l)}>
                  <SquareIcon /> {t("c2.stop")}
                </Button>
              </div>
              {expanded === l.name && (
                <div className="border-t">
                  {l.sessions.length === 0 ? (
                    <p className="text-muted-foreground p-3 text-sm">{t("c2.noSessions")}</p>
                  ) : (
                    l.sessions.map((s) => <SessionRow key={s.id} s={s} />)
                  )}
                </div>
              )}
            </div>
          ))}
        </CardContent>
      </Card>

      {/* ── 중지 확인 ── */}
      <AlertDialog
        open={!!pendingStop}
        onOpenChange={(o) => {
          if (!o) setPendingStop(null);
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{tfNow("c2n.i077", "리스너 중지 \"")}{pendingStop?.name}」？</AlertDialogTitle>
            <AlertDialogDescription>
              {tfNow("c2n.i078", "포트는 즉시 닫히고,")}{pendingStop?.sessions.length ?? 0} {tfNow("c2n.i079", "세션은 종료 시 보관됩니다(데이터는 유지되며 종료 응답 시 내보낼 수 있음). SSH 릴레이 모드의 관리형 터널은 함께 해체됩니다.")}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={stopping}>{tfNow("common.cancel", "취소")}</AlertDialogCancel>
            <AlertDialogAction
              disabled={stopping}
              onClick={(e) => {
                e.preventDefault();
                if (pendingStop) void stopListener(pendingStop);
              }}
            >
              {stopping ? tfNow("c2n.i066", "중지 중…") : tfNow("c2.stop", "중지")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}

function SessionRow({ s }: { s: ListenerSession }) {
  const [openView, setOpenView] = React.useState(false);
  return (
    <div className="border-b px-3 py-2 last:border-b-0">
      <button
        className="flex w-full flex-wrap items-center gap-2 text-left text-sm"
        onClick={() => setOpenView(!openView)}
      >
        <Badge variant={s.open ? "default" : "secondary"}>
          {s.open ? tfNow("c2n.i003", "온라인") : tfNow("c2n.i067", "연결 끊김")}
        </Badge>
        <span className="font-mono">{s.remote}</span>
        <span className="text-muted-foreground">{tfNow("c2n.i080", "연결됨")} {fmtTime(s.connected_at)}</span>
        <span className="text-muted-foreground">{fmtBytes(Number(s.bytes_in))}</span>
        <span className="text-muted-foreground grow text-right text-xs">
          {openView ? tfNow("common.collapse", "접기") : tfNow("c2n.i068", "캡처 내용 보기")}
        </span>
      </button>
      {openView && (
        <pre className="bg-muted mt-2 max-h-64 overflow-auto rounded p-2 text-xs whitespace-pre-wrap">
          {s.preview || tfNow("c2n.i069", "(캡처 내용 없음)")}
        </pre>
      )}
    </div>
  );
}
