"use client";

import * as React from "react";

import {
  CheckCircle2Icon,
  DownloadIcon,
  KeyRoundIcon,
  Loader2Icon,
  LockIcon,
  RefreshCwIcon,
  ShieldCheckIcon,
  TriangleAlertIcon,
} from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { api } from "@/lib/api";
import { tfNow } from "@/lib/i18n/now";
import type { TLSACMEConfig, TLSMode, TLSStatusResp } from "@/lib/types";

const MODE_LABEL: Record<TLSMode, string> = {
  off: tfNow("settings.i066", "끄기(HTTP만)"),
  selfsigned: tfNow("settings.i067", "자체 서명 인증서(내부망/테스트)"),
  import: tfNow("settings.i068", "인증서 가져오기(기존 도메인 인증서)"),
  acme: tfNow("settings.i069", "ACME 자동 신청(Let's Encrypt, IP 인증서 지원)"),
};

const SOURCE_LABEL: Record<string, string> = {
  selfsigned: tfNow("settings.i070", "자체 서명"),
  import: tfNow("settings.i071", "가져오기"),
  acme: "ACME",
  file: tfNow("ws.i007", "파일"),
};

function fmtDate(s?: string): string {
  if (!s || s.startsWith("0001-")) return "—";
  const d = new Date(s);
  return Number.isNaN(d.getTime()) ? "—" : d.toLocaleString();
}

function daysLeft(s?: string): number | null {
  if (!s || s.startsWith("0001-")) return null;
  const d = new Date(s);
  if (Number.isNaN(d.getTime())) return null;
  return Math.ceil((d.getTime() - Date.now()) / 86_400_000);
}

function splitList(s: string): string[] {
  return Array.from(
    new Set(
      s
        .split(/[\s,;]+/)
        .map((v) => v.trim())
        .filter(Boolean),
    ),
  );
}

export function TLSCard() {
  const [info, setInfo] = React.useState<TLSStatusResp | null>(null);
  const [loading, setLoading] = React.useState(true);
  const [busy, setBusy] = React.useState<string | null>(null);
  const [loadError, setLoadError] = React.useState<string | null>(null);

  const [mode, setMode] = React.useState<TLSMode>("off");
  const [addr, setAddr] = React.useState(":8787");
  // 사용자가 수신 주소를 바꿨는지 여부. 바꾸지 않았으면 제출하지 않는다(백엔드가 원래 값 유지). 아니면 상태 페이지에 표시된
  // 실행 중 주소가 "새 주소"로 제출되어, 이미 수신 중인 포트에 시험 바인딩하다 반드시 실패한다.
  const [addrTouched, setAddrTouched] = React.useState(false);
  const [hsts, setHsts] = React.useState(false);
  const [firewallAuto, setFirewallAuto] = React.useState(true);
  const [sansText, setSansText] = React.useState("");
  const [certPEM, setCertPEM] = React.useState("");
  const [keyPEM, setKeyPEM] = React.useState("");
  const [identifiers, setIdentifiers] = React.useState("");
  const [email, setEmail] = React.useState("");
  const [staging, setStaging] = React.useState(false);
  const [challenge, setChallenge] = React.useState("http-01");
  // 챌린지 수신 주소: 기존 값을 반드시 채워야 한다. 아니면 "설정 저장"을 할 때마다 사용자 지정 포트가 80/443으로 되돌아간다.
  const [httpAddr, setHttpAddr] = React.useState(":80");
  const [tlsAddr, setTlsAddr] = React.useState(":443");
  // running과 독립된 폴링 스위치: POST가 성공하면 바로 폴링을 시작해 "running이 아직 설정되기 전에
  // false를 읽음 → 폴링 안 함 → 다시 누르면 409"라는 경합을 피한다.
  const [polling, setPolling] = React.useState(false);
  const pollFails = React.useRef(0);
  const pollStart = React.useRef(0);

  const applyInfo = React.useCallback((r: TLSStatusResp) => {
    if (!r?.settings) {
      setLoadError(tfNow("settings.i072", "인증서 상태 사용 불가"));
      return;
    }
    setInfo(r);
    setLoadError(null);
    setMode(r.settings.mode);
    // 입력란에는 '저장된 수신 주소'를 표시한다. 실행 중 주소를 바로 표시하면 새 포트를 저장한 뒤
    // 옛 값으로 덮이고 needsRestart도 무효가 된다(사용자가 '재시작 후 적용'을 볼 수 없음). 저장한 주소가 없으면
    // 실제 실행 주소(-addr에서 옴)를 기준으로 한다.
    if (r.addr_saved && r.settings.https_addr) {
      setAddr(r.settings.https_addr);
    } else {
      setAddr(r.listen_addr || r.settings.https_addr || ":8787");
    }
    setAddrTouched(false);
    setHsts(r.settings.hsts);
    setFirewallAuto(r.settings.firewall_auto);
    setSansText((r.settings.self_signed_sans || []).join("\n"));
    setIdentifiers((r.settings.acme?.identifiers || []).join("\n"));
    setEmail(r.settings.acme?.email || "");
    setStaging(!!r.settings.acme?.staging);
    setChallenge(r.settings.acme?.challenge || "http-01");
    setHttpAddr(r.settings.acme?.http_addr || ":80");
    setTlsAddr(r.settings.acme?.tls_addr || ":443");
  }, []);

  const load = React.useCallback(
    async (silent = false) => {
      if (!silent) setLoading(true);
      try {
        applyInfo(await api.tlsStatus());
      } catch (e) {
        const msg = e instanceof Error ? e.message : tfNow("settings.i073", "인증서 상태 읽기 실패");
        // 폴링 실패도 기록한다. 연속 실패하면 멈추고 사용자에게 원인을 보여야 하며 "신청 중…"에 계속 머물면 안 된다.
        setLoadError(msg);
        if (!silent) toast.error(msg);
      } finally {
        if (!silent) setLoading(false);
      }
    },
    [applyInfo],
  );

  React.useEffect(() => {
    void load();
  }, [load]);

  // 신청 중 폴링: running 스냅샷이 아니라 polling이 구동하며 연속 5회 실패하면 멈춘다.
  React.useEffect(() => {
    if (!polling) return;
    let stopped = false;
    const tick = async () => {
      // 폴백 상한: 상태가 오랫동안 running에 멈춰 있을 때(백엔드 이상/프로세스 중단) 무한 폴링하지 않는다.
      if (pollStart.current && Date.now() - pollStart.current > 15 * 60 * 1000) {
        setPolling(false);
        setLoadError(tfNow("settings.i074", "신청이 15분 넘게 미완료 — 폴링 중지; 서비스 로그 확인 또는 나중에 새로고침"));
        return;
      }
      try {
        const r = await api.tlsStatus();
        if (stopped) return;
        pollFails.current = 0;
        applyInfo(r);
        if (!r.status.acme.running) setPolling(false);
      } catch (e) {
        if (stopped) return;
        pollFails.current += 1;
        if (pollFails.current >= 5) {
          setPolling(false);
          setLoadError(e instanceof Error ? e.message : tfNow("settings.i075", "상태 갱신 실패"));
          toast.error(tfNow("settings.i076", "인증서 상태 갱신 연속 실패 — 폴링 중지"));
        }
      }
    };
    const t = setInterval(() => void tick(), 3000);
    void tick();
    return () => {
      stopped = true;
      clearInterval(t);
    };
  }, [polling, applyInfo]);

  const acmeConfig = (): TLSACMEConfig => ({
    identifiers: splitList(identifiers),
    email: email.trim(),
    staging,
    challenge,
    http_addr: httpAddr.trim() || ":80",
    tls_addr: tlsAddr.trim() || ":443",
  });

  const run = async (key: string, fn: () => Promise<void>) => {
    setBusy(key);
    try {
      await fn();
    } catch (e) {
      toast.error(e instanceof Error ? e.message : tfNow("settings.i010", "작업 실패"));
    } finally {
      setBusy(null);
    }
  };

  const save = () =>
    run("save", async () => {
      if (mode === "acme" && (!email.trim() || !identifiers.trim())) {
        toast.error(tfNow("settings.i077", "ACME 모드는 연락 이메일과 최소 1개 IP/도메인이 필요"));
        return;
      }
      const r = await api.saveTLSSettings({
        mode,
        // 편집하지 않았으면 주소를 제출하지 않는다. 백엔드가 원래 값을 유지하므로 "수신 중인 주소"를 새 주소로 시험 바인딩하지 않는다.
        https_addr: addrTouched ? addr.trim() : "",
        hsts,
        firewall_auto: firewallAuto,
        self_signed_sans: splitList(sansText),
        acme: acmeConfig(),
      });
      toast.success(
        r.needs_restart ? tfNow("settings.i078", "저장됨 — 서비스 재시작 후 적용") : tfNow("common.saved", "저장되었습니다"),
      );
      await load(true);
    });

  const resetAddr = () =>
    run("reset-addr", async () => {
      const r = await api.saveTLSSettings({ mode, reset_https_addr: true });
      toast.success(
        r.needs_restart
          ? tfNow("settings.i079", "저장된 리슨 주소 삭제됨, 재시작 후 -addr로 복귀")
          : tfNow("settings.i080", "저장된 리슨 주소 삭제됨"),
      );
      await load(true);
    });

  const regenerate = () =>
    run("self", async () => {
      const r = await api.tlsSelfSigned(splitList(sansText));
      toast.success(
        r.needs_restart
          ? tfNow("settings.i081", "자체 서명 인증서 생성됨, 재시작 후 적용")
          : tfNow("settings.i082", "새 자체 서명 인증서 생성됨"),
      );
      await load(true);
    });

  // 'HTTPS 활성화(자체 서명)' 마법사: 자체 서명 인증서를 명시적으로 만들고 tls_mode를 selfsigned로 쓴다.
  // 기본 배포는 순수 HTTP를 유지하며, 이 버튼(또는 아래 가져오기/ACME 흐름)을 눌렀을 때만 켜진다.
  const enableSelfSigned = () =>
    run("enable", async () => {
      const r = await api.tlsSelfSigned(splitList(sansText));
      toast.success(
        r.needs_restart
          ? tfNow("settings.i083", "HTTPS 활성화(자체 서명), 재시작 후 적용")
          : tfNow("settings.i084", "HTTPS 활성화됨(자체 서명)"),
      );
      await load(true);
    });

  const doImport = () =>
    run("import", async () => {
      if (!certPEM.trim() || !keyPEM.trim()) {
        toast.error(tfNow("settings.i085", "인증서와 개인 키 PEM을 붙여넣으세요"));
        return;
      }
      const r = await api.tlsImport(certPEM, keyPEM);
      setCertPEM("");
      setKeyPEM("");
      toast.success(
        r.needs_restart
          ? tfNow("settings.i086", "인증서 가져옴, 재시작 후 적용")
          : tfNow("settings.i087", "인증서 가져오기 및 적용됨"),
      );
      await load(true);
    });

  const issue = () =>
    run("acme", async () => {
      if (!email.trim() || !identifiers.trim()) {
        toast.error(tfNow("settings.i088", "이메일과 최소 1개 IP/도메인 입력 필요"));
        return;
      }
      const r = await api.tlsIssueACME(acmeConfig());
      pollFails.current = 0;
      pollStart.current = Date.now();
      setPolling(true);
      toast.success(
        r.needs_restart
          ? tfNow("settings.i089", "신청 시작 — 성공 후 재시작으로 HTTPS 활성화")
          : tfNow("settings.i090", "신청 시작, 진행률이 아래에 갱신됩니다"),
      );
      await load(true);
    });

  const cancelACME = () =>
    run("cancel", async () => {
      await api.tlsCancelACME();
      toast.success(tfNow("settings.i091", "이번 신청 취소됨"));
      await load(true);
    });

  // 재시작하면 프로세스가 새 주소/새 프로토콜로 수신한다. 옛 URL을 무턱대고 reload하면 반드시 열리지 않는다(포트 변경, HTTPS
  // 끄기에서 특히 두드러짐). 저장된 모드와 주소로 대상 URL을 계산해 재시작 후 그리로 이동한다.
  const nextURL = () => {
    if (typeof window === "undefined") return "";
    const scheme = mode === "off" ? "http" : "https";
    const raw = (addrTouched ? addr : info?.listen_addr || addr).trim();
    const m = /:(\d+)\s*$/.exec(raw);
    const port = m ? m[1] : "";
    const def = scheme === "https" ? "443" : "80";
    const portPart = port && port !== def ? `:${port}` : "";
    return `${scheme}://${window.location.hostname}${portPart}${window.location.pathname}${window.location.search}`;
  };

  const restart = () =>
    run("restart", async () => {
      const target = nextURL();
      await api.tlsRestart();
      toast.success(
        tfNow("settings.i092", "서비스 재시작 중, {target}으로 이동합니다…", {
          target: target || tfNow("settings.i093", "새 주소"),
        }),
      );
      setTimeout(() => {
        if (target && target !== window.location.href) window.location.replace(target);
        else window.location.reload();
      }, 8000);
    });

  const st = info?.status;
  const cert = st?.cert;
  const left = daysLeft(cert?.not_after);
  const active = !!info?.active;
  const activeAddr = info?.active_addr || "";
  // staging 인증서는 브라우저가 신뢰하지 않으므로 명시해야 한다. 아니면 사용자는 "신청은 성공했는데 열리지 않는다"고 여긴다.
  const stagingCert = !!cert && /STAGING/i.test(cert.issuer || "");
  // 재시작 여부는 로컬 초안이 아니라 "저장된 모드"로 판단한다. 마법사 버튼은 import/acme
  // 편집 상태로 바꿀 뿐이므로 아직 DB에 저장되지 않았으면 "재시작 대기"를 표시하면 안 된다.
  const savedMode = st?.mode ?? mode;
  const needsRestart =
    !!info &&
    ((!active && savedMode !== "off") ||
      (active && savedMode === "off") ||
      (active && !!info.addr_saved && !!activeAddr && addr.trim() !== activeAddr));

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex flex-wrap items-center gap-2 text-base">
          <LockIcon className="size-4" />
          {tfNow("settings.i488", "HTTPS 및 인증서")}
          {st && (
            <Badge variant={active ? "default" : "secondary"} className="ml-1">
              {active ? tfNow("settings.i094", "HTTPS 활성") : tfNow("settings.i095", "현재 HTTP")}
            </Badge>
          )}
          {needsRestart && (
            <Badge variant="outline" className="border-warning/60 text-warning">
              {tfNow("settings.i489", "재시작 후 적용")}
            </Badge>
          )}
        </CardTitle>
        <CardDescription>
          {tfNow("dashboard.defaultBadge", "기본")}<b>{tfNow("settings.i096", "HTTPS 비활성")}</b>{tfNow("settings.i490", "(순수 HTTP는 아래에서 명시적으로 켤 수 있습니다). 활성화한 후 HTTPS와 HTTP는 동일한 포트(기본값 8787)를 공유합니다. 원격 http:// 액세스는 301에서 https://로 이루어지며 로컬 루프백은 일반 텍스트이며 포트 80을 차지하지 않습니다. 공용 네트워크 IP는 Let's Encrypt 무료 IP 인증서를 신청할 수 있습니다. 인트라넷은 자체 서명을 사용할 수 있습니다. 도메인 이름은 기존 인증서를 가져오거나 ACME를 사용할 수 있습니다.")}
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        {loading && (
          <div className="flex items-center gap-2 text-sm text-muted-foreground">
            <Loader2Icon className="size-4 animate-spin" /> {tfNow("llm.i195", "읽는 중…")}
          </div>
        )}

        {!st && !loading && loadError && (
          <div className="flex flex-wrap items-center gap-2 rounded-md border border-destructive/40 bg-destructive/10 p-3 text-sm">
            <TriangleAlertIcon className="size-4 shrink-0 text-destructive" />
            <span className="min-w-0 flex-1 break-all">{loadError}</span>
            <Button variant="outline" size="sm" onClick={() => void load()}>
              {tfNow("common.retry", "재시도")}
            </Button>
          </div>
        )}

        {st && (
          <>
            {st.last_error && (
              <div className="flex items-start gap-2 rounded-md border border-warning/40 bg-warning/10 p-3 text-sm">
                <TriangleAlertIcon className="mt-0.5 size-4 shrink-0 text-warning" />
                <span className="break-all">{st.last_error}</span>
              </div>
            )}

            {/* 기본은 순수 HTTP: 명시적인 활성화 진입점(자체 서명 원클릭 / 가져오기 / ACME)을 제공한다.
                클릭했을 때만 tls_mode를 쓰고 재시작을 안내한다. */}
            {!active && mode === "off" && (
              <div className="flex flex-col gap-3 rounded-md border border-emerald-500/40 bg-emerald-500/5 p-3">
                <div className="flex items-start gap-2">
                  <ShieldCheckIcon className="mt-0.5 size-4 shrink-0 text-emerald-600" />
                  <div className="min-w-0 flex-1">
                    <div className="text-sm font-medium">{tfNow("settings.i097", "현재 평문 HTTP(기본)")}</div>
                    <div className="text-xs text-muted-foreground">
                      {tfNow("settings.i491", "HTTPS를 명시적으로 활성화해야 합니다. 자체 서명을 하면 즉시 인증서가 생성되고 설정이 기록됩니다. 설정은 서비스가 다시 시작된 후에 적용됩니다. 인트라넷/테스트를 위해 자체 서명되었습니다. 공용 네트워크 도메인 이름은 기존 인증서로 가져오거나 Let's Encrypt를 사용할 수 있습니다.")}
                    </div>
                  </div>
                </div>
                <div className="flex flex-wrap items-center gap-2">
                  <Button size="sm" onClick={enableSelfSigned} disabled={busy !== null || st.acme.running}>
                    {busy === "enable" ? (
                      <Loader2Icon className="mr-1 size-4 animate-spin" />
                    ) : (
                      <LockIcon className="mr-1 size-4" />
                    )}
                    {tfNow("settings.i492", "HTTPS 활성화(자체 서명)")}
                  </Button>
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={() => setMode("import")}
                    disabled={busy !== null || st.acme.running}
                  >
                    {tfNow("settings.i493", "기존 인증서 가져오기")}
                  </Button>
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={() => setMode("acme")}
                    disabled={busy !== null || st.acme.running}
                  >
                    Let&apos;s Encrypt
                  </Button>
                </div>
              </div>
            )}

            <div className="grid gap-3 text-sm sm:grid-cols-2">
              <div className="rounded-md border border-border/60 p-3">
                <div className="mb-1 font-medium">{tfNow("settings.i098", "현재 인증서")}</div>
                {cert ? (
                  <div className="space-y-1 text-muted-foreground">
                    <div className="flex items-center gap-2">
                      <ShieldCheckIcon className="size-4 text-success" />
                      <span>{SOURCE_LABEL[cert.source] || cert.source}</span>
                      {stagingCert && (
                        <Badge variant="destructive">{tfNow("settings.i099", "테스트 인증서(브라우저가 신뢰 안 함)")}</Badge>
                      )}
                      {left !== null && !stagingCert && (
                        <Badge variant={left < 7 ? "destructive" : "secondary"}>
                          {left < 0
                            ? tfNow("settings.i100", "{left}일 전 만료", { left: Math.abs(left) })
                            : tfNow("settings.i101", "{left}일 후 만료", { left: left })}
                        </Badge>
                      )}
                    </div>
                    <div className="break-all">{tfNow("settings.i494", "발급자:")}{cert.issuer}</div>
                    <div className="break-all">SAN：{cert.sans.join(", ") || "—"}</div>
                    <div>{tfNow("settings.i495", "만료:")}{fmtDate(cert.not_after)}</div>
                  </div>
                ) : (
                  <div className="text-muted-foreground">
                    {tfNow("settings.i102", "인증서 없음(끄기 모드 또는 미생성)")}
                  </div>
                )}
                {st.ca_available && (
                  <Button
                    variant="outline"
                    size="sm"
                    className="mt-2"
                    disabled={busy !== null}
                    onClick={() => void run("ca", () => api.downloadTLSCA())}
                  >
                    <DownloadIcon className="mr-1 size-4" /> {tfNow("settings.i496", "로컬 CA 다운로드(클라이언트가 신뢰할 수 있도록)")}
                  </Button>
                )}
              </div>

              <div className="rounded-md border border-border/60 p-3">
                <div className="mb-1 font-medium">{tfNow("settings.i103", "접속 주소")}</div>
                <div className="space-y-1 text-muted-foreground">
                  {(info?.urls || []).slice(0, 4).map((u) => (
                    <div key={u} className="break-all font-mono text-xs">
                      {u}
                    </div>
                  ))}
                  {(!info?.urls || info.urls.length === 0) && <div>—</div>}
                  {activeAddr && (
                    <div className="pt-1 text-xs">
                      {tfNow("settings.i497", "현재 리스닝:")}<span className="font-mono">{activeAddr}</span>
                    </div>
                  )}
                </div>
                <div className="mt-2 text-xs text-muted-foreground">
                  {tfNow("settings.i498", "방화벽:")}
                  {info?.firewall?.available
                    ? tfNow("settings.i104", "{backend}{active}", {
                        backend: info.firewall.backend,
                        active: info.firewall.active
                          ? tfNow("settings.i105", "(활성)")
                          : tfNow("settings.i106", "(비활성)"),
                      })
                    : info?.firewall?.error || tfNow("settings.i107", "호스트 어시스턴트 사용 불가")}
                  {info?.firewall?.hint ? ` · ${info.firewall.hint}` : ""}
                </div>
              </div>
            </div>

            <div className="grid gap-3 sm:grid-cols-2">
              <div className="space-y-1.5">
                <Label htmlFor="tls-mode">{tfNow("settings.i108", "인증서 모드")}</Label>
                <Select
                  value={mode}
                  onValueChange={(v) => setMode(v as TLSMode)}
                  disabled={busy !== null || st.acme.running}
                >
                  <SelectTrigger id="tls-mode" className="w-full min-w-0">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {(Object.keys(MODE_LABEL) as TLSMode[]).map((m) => (
                      <SelectItem key={m} value={m}>
                        {MODE_LABEL[m]}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="tls-addr">{tfNow("settings.i109", "리슨 주소(HTTP/HTTPS 공용)")}</Label>
                <div className="flex gap-2">
                  <Input
                    id="tls-addr"
                    value={addr}
                    onChange={(e) => {
                      setAddr(e.target.value);
                      setAddrTouched(true);
                    }}
                    placeholder=":8787"
                    disabled={busy !== null || st.acme.running}
                  />
                  {mode === "off" && info?.addr_saved ? (
                    <Button
                      type="button"
                      variant="outline"
                      onClick={resetAddr}
                      disabled={busy !== null || st.acme.running}
                    >
                      {busy === "reset-addr" ? <Loader2Icon className="mr-1 size-4 animate-spin" /> : null}
                      {tfNow("ag.i080", "기본값 복원")}
                    </Button>
                  ) : null}
                </div>
                <p className="text-xs text-muted-foreground">
                  {mode === "off" && info?.addr_saved === false
                    ? tfNow("settings.i110", "현재 시작 인자 -addr 사용 중(저장된 리슨 주소 없음).")
                    : tfNow("settings.i111", "비우면 시작 인자 -addr(기본 :8787) 유지; 변경 후 재시작 필요.")}
                </p>
                {info?.containerized ? (
                  <p className="text-xs text-amber-600 dark:text-amber-400">
                    {tfNow("settings.i499", "컨테이너 배포: 수신 포트를 수정한 후 Compose의 포트 매핑을 동기화해야 합니다. 그렇지 않으면 호스트가 액세스할 수 없습니다.")}
                  </p>
                ) : null}
              </div>
            </div>

            <div className="flex flex-col gap-3 rounded-md border border-border/60 p-3">
              <div className="flex items-center justify-between gap-3">
                <div>
                  <div className="text-sm font-medium">HSTS</div>
                  <div className="text-xs text-muted-foreground">
                    {tfNow("settings.i500", "앞으로는 브라우저가 HTTPS만 사용하도록 강제합니다. 자체 서명된 인증서를 끄는 것이 좋습니다. 그렇지 않으면 인증서 경고를 건너뛸 수 없습니다.")}
                  </div>
                </div>
                <Switch
                  id="tls-hsts"
                  aria-label={tfNow("settings.i112", "HSTS 활성화")}
                  checked={hsts}
                  onCheckedChange={setHsts}
                  disabled={busy !== null || st.acme.running}
                />
              </div>
              <div className="flex items-center justify-between gap-3">
                <div>
                  <div className="text-sm font-medium">{tfNow("settings.i113", "ACME 중 방화벽 자동 개방")}</div>
                  <div className="text-xs text-muted-foreground">
                    {tfNow("settings.i501", "80/443이 원래 공개되지 않은 경우에만 일시적으로 추가되며 신청이 완료된 후 즉시 취소됩니다. 원래 출시된 경우에는 남지 않습니다. 클라우드 보안팀에서 자체적으로 권한을 해제해야 합니다.")}
                  </div>
                </div>
                <Switch
                  id="tls-fw"
                  aria-label={tfNow("settings.i113", "ACME 중 방화벽 자동 개방")}
                  checked={firewallAuto}
                  onCheckedChange={setFirewallAuto}
                  disabled={busy !== null || st.acme.running}
                />
              </div>
            </div>

            {mode === "selfsigned" && (
              <div className="space-y-2 rounded-md border border-border/60 p-3">
                <div className="text-sm font-medium">{tfNow("settings.i114", "자체 서명 인증서 SAN")}</div>
                <Textarea
                  value={sansText}
                  onChange={(e) => setSansText(e.target.value)}
                  rows={3}
                  placeholder={tfNow(
                    "settings.i115",
                    "비우면 호스트명, 127.0.0.1, ::1 및 로컬 NIC IP 자동 포함; 한 줄에 추가 도메인/IP 하나",
                  )}
                  disabled={busy !== null}
                />
                <Button variant="outline" size="sm" onClick={regenerate} disabled={busy !== null}>
                  {busy === "self" ? (
                    <Loader2Icon className="mr-1 size-4 animate-spin" />
                  ) : (
                    <RefreshCwIcon className="mr-1 size-4" />
                  )}
                  {tfNow("settings.i502", "자체 서명 인증서 재생성")}
                </Button>
              </div>
            )}

            {mode === "import" && (
              <div className="space-y-2 rounded-md border border-border/60 p-3">
                <div className="text-sm font-medium">{tfNow("settings.i116", "인증서 가져오기(PEM, 비암호화 개인 키)")}</div>
                <Textarea
                  value={certPEM}
                  onChange={(e) => setCertPEM(e.target.value)}
                  rows={4}
                  placeholder={tfNow(
                    "settings.i117",
                    "-----BEGIN CERTIFICATE----- …(중간 인증서가 있으면 서버→중간 순서로 붙여넣기)",
                  )}
                  disabled={busy !== null}
                />
                <Textarea
                  value={keyPEM}
                  onChange={(e) => setKeyPEM(e.target.value)}
                  rows={4}
                  placeholder="-----BEGIN PRIVATE KEY----- …"
                  disabled={busy !== null}
                />
                <Button variant="outline" size="sm" onClick={doImport} disabled={busy !== null}>
                  {busy === "import" ? (
                    <Loader2Icon className="mr-1 size-4 animate-spin" />
                  ) : (
                    <KeyRoundIcon className="mr-1 size-4" />
                  )}
                  {tfNow("settings.i503", "검증 후 가져오기")}
                </Button>
              </div>
            )}

            {mode === "acme" && (
              <div className="space-y-3 rounded-md border border-border/60 p-3">
                <div className="text-sm font-medium">{tfNow("settings.i118", "Let's Encrypt 자동 신청")}</div>
                <div className="grid gap-3 sm:grid-cols-2">
                  <div className="space-y-1.5">
                    <Label htmlFor="tls-ids">{tfNow("settings.i119", "IP / 도메인(한 줄에 하나)")}</Label>
                    <Textarea
                      id="tls-ids"
                      value={identifiers}
                      onChange={(e) => setIdentifiers(e.target.value)}
                      rows={3}
                      placeholder={"203.0.113.10\npanel.example.com"}
                      disabled={busy !== null || st.acme.running}
                    />
                  </div>
                  <div className="space-y-1.5">
                    <Label htmlFor="tls-email">{tfNow("settings.i120", "연락 이메일")}</Label>
                    <Input
                      id="tls-email"
                      value={email}
                      onChange={(e) => setEmail(e.target.value)}
                      placeholder="ops@example.com"
                      disabled={busy !== null || st.acme.running}
                    />
                    <Label htmlFor="tls-challenge" className="pt-1">
                      {tfNow("settings.i504", "검증 방식")}
                    </Label>
                    <Select value={challenge} onValueChange={setChallenge} disabled={busy !== null || st.acme.running}>
                      <SelectTrigger id="tls-challenge" className="w-full min-w-0">
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        <SelectItem value="http-01">{tfNow("settings.i121", "HTTP-01(80 포트 필요)")}</SelectItem>
                        <SelectItem value="tls-alpn-01">
                          {tfNow("settings.i122", "TLS-ALPN-01(443 포트 필요)")}
                        </SelectItem>
                      </SelectContent>
                    </Select>
                  </div>
                </div>
                <div className="grid gap-3 sm:grid-cols-2">
                  <div className="space-y-1.5">
                    <Label htmlFor="tls-http-addr">{tfNow("settings.i123", "HTTP-01 리슨 주소")}</Label>
                    <Input
                      id="tls-http-addr"
                      value={httpAddr}
                      onChange={(e) => setHttpAddr(e.target.value)}
                      placeholder=":80"
                      disabled={busy !== null || st.acme.running}
                    />
                  </div>
                  <div className="space-y-1.5">
                    <Label htmlFor="tls-tls-addr">{tfNow("settings.i124", "TLS-ALPN-01 리슨 주소")}</Label>
                    <Input
                      id="tls-tls-addr"
                      value={tlsAddr}
                      onChange={(e) => setTlsAddr(e.target.value)}
                      placeholder=":443"
                      disabled={busy !== null || st.acme.running}
                    />
                  </div>
                </div>
                <p className="text-xs text-muted-foreground">
                  {tfNow("settings.i505", "nginx/Apache가 80/443을 점유하면 ACME는 필연적으로 실패합니다. 먼저 포트를 포기하거나 여기에서 청취 주소를 변경하고 전면 프록시를 통해 소스로 다시 전달하십시오.")}
                </p>
                <div className="flex items-center justify-between gap-3">
                  <div className="text-xs text-muted-foreground">
                    {tfNow("settings.i506", "IP 인증서는 약 6일 동안 유효하며 프로그램은 만료되기 전 절반의 시간을 자동으로 갱신합니다. 동일한 식별자 그룹은 7일 이내에 최대 5회까지 사용할 수 있습니다. 디버깅을 위해 스테이징을 사용하세요.")}
                  </div>
                  <div className="flex items-center gap-2">
                    <Label htmlFor="tls-staging" className="text-xs">
                      {tfNow("settings.i507", "staging 사용")}
                    </Label>
                    <Switch
                      id="tls-staging"
                      checked={staging}
                      onCheckedChange={setStaging}
                      disabled={busy !== null || st.acme.running}
                    />
                  </div>
                </div>
                <div className="flex flex-wrap items-center gap-2">
                  <Button size="sm" onClick={issue} disabled={busy !== null || st.acme.running}>
                    {st.acme.running || busy === "acme" ? (
                      <Loader2Icon className="mr-1 size-4 animate-spin" />
                    ) : (
                      <ShieldCheckIcon className="mr-1 size-4" />
                    )}
                    {st.acme.running ? tfNow("settings.i125", "신청 중…") : tfNow("settings.i126", "신청 / 즉시 갱신")}
                  </Button>
                  {st.acme.running && (
                    <Button variant="outline" size="sm" onClick={cancelACME} disabled={busy !== null}>
                      {tfNow("common.cancel", "취소")}
                    </Button>
                  )}
                  {st.acme.next_renew && !st.acme.next_renew.startsWith("0001-") && (
                    <span className="text-xs text-muted-foreground">{tfNow("settings.i508", "다음 갱신:")}{fmtDate(st.acme.next_renew)}</span>
                  )}
                </div>
                {st.acme.last_error && (
                  <div className="break-all text-xs text-destructive">{tfNow("settings.i509", "마지막 ACME 오류:")}{st.acme.last_error}</div>
                )}
              </div>
            )}

            <div className="flex flex-wrap items-center gap-2 border-t pt-3">
              <Button onClick={save} disabled={busy !== null || st.acme.running}>
                {busy === "save" ? (
                  <Loader2Icon className="mr-1 size-4 animate-spin" />
                ) : (
                  <CheckCircle2Icon className="mr-1 size-4" />
                )}
                {tfNow("settings.i510", "설정 저장")}
              </Button>
              {(needsRestart || (savedMode !== "off" && !active)) && (
                <Button variant="outline" onClick={restart} disabled={busy !== null || st.acme.running}>
                  {busy === "restart" ? (
                    <Loader2Icon className="mr-1 size-4 animate-spin" />
                  ) : (
                    <RefreshCwIcon className="mr-1 size-4" />
                  )}
                  {tfNow("settings.i511", "재시작하여 적용")}
                </Button>
              )}
              <span className="text-xs text-muted-foreground">
                {tfNow("settings.i127", "개인 키는 서버 data/tls에만 저장되며 API는 키 내용을 반환하지 않습니다.")}
              </span>
            </div>
          </>
        )}
      </CardContent>
    </Card>
  );
}
