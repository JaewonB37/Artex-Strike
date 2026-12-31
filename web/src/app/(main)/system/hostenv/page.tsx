"use client";

import * as React from "react";

import {
  ChevronRightIcon,
  DownloadIcon,
  Loader2Icon,
  MonitorCog,
  PlugIcon,
  RefreshCwIcon,
  TerminalIcon,
  WrenchIcon,
  XIcon,
} from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Skeleton } from "@/components/ui/skeleton";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { api } from "@/lib/api";
import { useT } from "@/lib/i18n/i18n-provider";
import { tfNow } from "@/lib/i18n/now";
import type { HostenvStatus, HostTool, InstallJob, ProxyCheckResult } from "@/lib/types";

import { HostFixSheet } from "./host-fix-sheet";
import { InstallSources } from "./install-sources";

const TERMINAL_STATES = new Set(["done", "failed", "cancelled"]);

const KIND_LABEL: Record<HostTool["kind"], string> = {
  apt: tfNow("he.i020", "시스템 소스"),
  github: "GitHub Release",
  pip: "pip",
  script: tfNow("he.i021", "설치 스크립트"),
  manual: tfNow("he.i022", "수동 설치"),
};

// 공격 표면 분류. 순서는 공격 흐름을 따른다: 먼저 표면 파악(네트워크/DNS) → 공격(Web/자격 증명)
// → 심화(코드/익스플로잇/미들웨어) → 보조(터널/대역 외 전송/자료/범용).
const CATEGORY_ORDER: HostTool["category"][] = [
  "network",
  "dns",
  "web",
  "cred",
  "code",
  "exploit",
  "middleware",
  "mobile",
  "pivot",
  "oob",
  "material",
  "runtime",
  "",
];

const CATEGORY_LABEL: Record<HostTool["category"], string> = {
  network: tfNow("he.i023", "네트워크와 호스트"),
  dns: tfNow("he.i024", "서브도메인과 DNS"),
  web: tfNow("he.i025", "웹 앱"),
  cred: tfNow("he.i026", "자격 증명과 비밀번호"),
  code: tfNow("he.i027", "코드와 시크릿"),
  exploit: tfNow("he.i028", "취약점 익스플로잇"),
  middleware: tfNow("he.i029", "미들웨어 프로토콜"),
  mobile: tfNow("he.i030", "모바일 리버싱"),
  pivot: tfNow("he.i031", "내부망과 터널"),
  oob: tfNow("he.i032", "유출과 콜백"),
  material: tfNow("he.i033", "자료와 사전"),
  runtime: tfNow("he.i034", "범용과 런타임"),
  "": tfNow("tasks.i158", "기타"),
};

// 호스트 환경: 도구 점검. 바이너리 배포에서는 시스템에 설치된 것을 agent가 Bash로
// 바로 호출할 수 있다. 이 페이지는 가진 도구를 드러내고, 없는 항목은 원클릭으로 설치한다(특권 도우미 artex-strike-hostd가 실행).
export default function HostEnvPage() {
  const { t, tf } = useT();
  const [inv, setInv] = React.useState<HostenvStatus | null>(null);
  const [loaded, setLoaded] = React.useState(false);
  const [proxyInput, setProxyInput] = React.useState("");
  const [savingProxy, setSavingProxy] = React.useState(false);
  const [testingProxy, setTestingProxy] = React.useState(false);
  const [proxyCheck, setProxyCheck] = React.useState<ProxyCheckResult | null>(null);
  // 도구 id별로 설치 작업을 추적한다. 일괄 '모두 설치'는 작업 N개를 한꺼번에 도우미 큐에 넣으므로
  // (도우미는 순차 실행) 더 이상 단일 슬롯 job이 아니다.
  const [jobsByTool, setJobsByTool] = React.useState<Record<string, InstallJob>>({});
  const [selectedJobTool, setSelectedJobTool] = React.useState<string | null>(null);
  const [batchBusy, setBatchBusy] = React.useState(false);
  const [fixOpen, setFixOpen] = React.useState(false);
  const logRef = React.useRef<HTMLPreElement | null>(null);

  const refresh = React.useCallback(() => {
    api
      .hostenvStatus()
      .then((s) => {
        setInv(s);
        setProxyInput(s.installer.proxy ?? "");
      })
      .catch(() => undefined)
      .finally(() => setLoaded(true));
  }, []);

  React.useEffect(() => {
    refresh();
  }, [refresh]);

  const activeJobs = React.useMemo(
    () => Object.values(jobsByTool).filter((j) => !TERMINAL_STATES.has(j.state)),
    [jobsByTool],
  );
  const installing = activeJobs.length > 0 || batchBusy;

  // 설치 작업 폴링: 진행 중인 모든 작업을 1.2초마다 병렬로 조회하고, 전부 종료 상태가 되면 점검을 새로 고친다.
  const refreshedAllRef = React.useRef(true);
  React.useEffect(() => {
    if (activeJobs.length === 0) {
      refreshedAllRef.current = true;
      return;
    }
    const timer = setInterval(async () => {
      const results = await Promise.allSettled(activeJobs.map((j) => api.hostenvJob(j.id)));
      let sawTerminal = false;
      setJobsByTool((prev) => {
        const next = { ...prev };
        for (const r of results) {
          if (r.status !== "fulfilled") continue; // 폴링 실패로 중단하지 않고 다음 회차에 재시도
          const j = r.value;
          const before = next[j.tool_id];
          if (!before || before.state === j.state) continue;
          next[j.tool_id] = j;
          if (TERMINAL_STATES.has(j.state)) {
            sawTerminal = true;
            if (j.state === "done") toast.success(tfNow("he.i035", "{toolName} 설치 완료", { toolName: j.tool_name }));
            else if (j.state === "failed")
              toast.error(tfNow("he.i036", "{toolName} 설치 실패", { toolName: j.tool_name }));
            else toast.info(tfNow("he.i037", "{toolName} 설치 취소됨", { toolName: j.tool_name }));
          }
        }
        return next;
      });
      // 종료 상태가 된 작업이 있으면 점검을 한 번 새로 고친다(이후 회차의 refresh가 멱등하게 다시 맞춘다).
      if (sawTerminal) refresh();
    }, 1200);
    return () => clearInterval(timer);
  }, [activeJobs, refresh]);

  React.useEffect(() => {
    if (logRef.current) logRef.current.scrollTop = logRef.current.scrollHeight;
  }, []);

  const saveProxy = async () => {
    setSavingProxy(true);
    try {
      await api.setSettings({ install_proxy: proxyInput.trim() });
      toast.success(tf("he.proxySaved", "설치 프록시를 저장했습니다"));
      refresh();
    } catch (e) {
      toast.error(e instanceof Error ? e.message : tfNow("common.saveFailed", "저장 실패"));
    } finally {
      setSavingProxy(false);
    }
  };

  // 프록시는 만료되므로 바꾼 직후 연결을 확인할 수 있어야 한다. 아니면 도구 설치가 실패해야 알게 된다.
  // 테스트 대상은 입력란의 값(아직 저장 전)이라 저장 여부와 상관없이 맞는지 먼저 확인할 수 있다.
  const testProxy = async () => {
    setTestingProxy(true);
    setProxyCheck(null);
    try {
      const r = await api.hostenvProxyCheck(proxyInput.trim());
      setProxyCheck(r);
      if (r.ok)
        toast.success(
          tfNow("he.i038", "프록시 사용 가능 {exitIp}", {
            exitIp: r.exit_ip ? tfNow("he.i039", "(egress {exitIp})", { exitIp: r.exit_ip }) : "",
          }),
        );
      else
        toast.error(
          tfNow("he.i040", "프록시 사용 불가: {hint}", { hint: r.error || r.hint || tfNow("he.i041", "알 수 없는 원인") }),
        );
    } catch (e) {
      toast.error(e instanceof Error ? e.message : tfNow("he.i042", "테스트 실패"));
    } finally {
      setTestingProxy(false);
    }
  };

  const install = async (tool: HostTool) => {
    try {
      const j = await api.hostenvInstall(tool.id);
      setJobsByTool((prev) => ({ ...prev, [tool.id]: j }));
      setSelectedJobTool(tool.id);
    } catch (e) {
      toast.error(e instanceof Error ? e.message : tfNow("he.i043", "설치 시작 실패"));
    }
  };

  // 모두 설치: 도구 묶음을 전부 도우미 큐에 넣는다(도우미가 순차 실행하므로 하나씩 끝나기를 기다릴 필요가 없음).
  const installMany = async (tools: HostTool[]) => {
    const ids = tools.map((t) => t.id);
    if (ids.length === 0) return;
    setBatchBusy(true);
    try {
      const r = await api.hostenvInstallBatch(ids);
      setJobsByTool((prev) => {
        const next = { ...prev };
        const byId = new Map(tools.map((t) => [t.id, t]));
        for (const j of startedList) {
          const t = byId.get(j.tool_id);
          if (!t) continue;
          next[j.tool_id] = {
            ...j,
            id: j.job_id,
            tool_id: t.id,
            tool_name: t.name,
            state: "queued",
            exit_code: 0,
            started_at: new Date().toISOString(),
            log: "",
          } as InstallJob;
        }
        return next;
      });
      // 방어: 백엔드의 과거 버전이 빈 집합에 []가 아니라 null을 돌려줄 수 있어 ?.로 toast 오류를 막는다.
      const startedList = r.started ?? [];
      const skippedList = r.skipped ?? [];
      if (startedList.length > 0) setSelectedJobTool(startedList[0].tool_id);
      if (skippedList.length > 0) {
        toast.warning(
          tfNow("he.i044", "{length}개 설치 큐에 추가; {length2}개 건너뜀({join}{length3})", {
            length: startedList.length,
            length2: skippedList.length,
            join: skippedList
              .slice(0, 3)
              .map((x) => x.tool_id)
              .join("、"),
            length3: skippedList.length > 3 ? tfNow("chat.i033", " 등") : "",
          }),
        );
      } else {
        toast.success(tfNow("he.i045", "{length}개 설치 큐에 추가, 순차 실행됩니다", { length: startedList.length }));
      }
    } catch (e) {
      toast.error(e instanceof Error ? e.message : tfNow("he.i046", "일괄 설치 시작 실패"));
    } finally {
      setBatchBusy(false);
    }
  };

  const cancel = async () => {
    const j = selectedJobTool ? jobsByTool[selectedJobTool] : null;
    if (!j) return;
    try {
      await api.hostenvCancel(j.id);
    } catch {
      // 무시: 작업이 마침 스스로 끝났을 수 있다
    }
  };

  const available = inv?.tools.filter((t) => t.available) ?? [];
  const missing = inv?.tools.filter((t) => !t.available) ?? [];
  const installerReady = inv?.installer.available ?? false;

  // 공격 표면별로 묶는다. 목록에 도구가 40개 가까이 있어 표 하나로 늘어놓으면 볼 수가 없다. 사용자가 답을 얻으려는 질문은
  // 'Web 쪽에 어떤 도구가 있고 무엇이 없는가'이지 '모두 39행이다'가 아니다. 그룹 순서는 공격 흐름으로 고정하고
  // 사용 가능 상태에 따라 바꾸지 않아 새로 고친 뒤 행 위치가 튀지 않게 한다.
  const grouped = React.useMemo(() => {
    const tools = inv?.tools ?? [];
    const byCat = new Map<HostTool["category"], HostTool[]>();
    for (const t of tools) {
      const c = t.category ?? "";
      const arr = byCat.get(c);
      if (arr) arr.push(t);
      else byCat.set(c, [t]);
    }
    const groups: { category: HostTool["category"]; tools: HostTool[] }[] = [];
    for (const c of CATEGORY_ORDER) {
      const ts = byCat.get(c);
      if (ts && ts.length > 0) groups.push({ category: c, tools: ts });
    }
    return groups;
  }, [inv?.tools]);

  // 원클릭으로 설치할 수 있는 누락 항목: '모두 설치'에 쓴다.
  const missingInstallable = React.useMemo(
    () => (inv?.tools ?? []).filter((t) => !t.available && t.installable),
    [inv?.tools],
  );
  const toolJobState = (id: string): InstallJob["state"] | null => jobsByTool[id]?.state ?? null;
  const selectedJob = selectedJobTool ? (jobsByTool[selectedJobTool] ?? null) : null;

  // 접힘 상태: 기본은 모두 펼침. 사용자는 보통 '무엇이 없는지' 보러 오므로 숨기면 오히려 번거롭다.
  const [collapsed, setCollapsed] = React.useState<Set<string>>(new Set());
  const toggleCat = React.useCallback((c: string) => {
    setCollapsed((prev) => {
      const next = new Set(prev);
      if (next.has(c)) next.delete(c);
      else next.add(c);
      return next;
    });
  }, []);

  return (
    <div className="flex flex-col gap-4 p-4 lg:p-6">
      <Card>
        <CardHeader className="flex-row items-center justify-between">
          <div>
            <CardTitle className="flex items-center gap-2 text-sm">
              <MonitorCog className="size-4" /> {t("he.title")}
            </CardTitle>
            <CardDescription className="mt-1">{t("he.subtitle")}</CardDescription>
          </div>
          <div className="flex items-center gap-2">
            {inv && (
              <Badge variant={inv.deploy_mode === "docker" ? "secondary" : "outline"}>
                {inv.deploy_mode === "docker" ? t("he.dockerMode") : t("he.hostMode")}
              </Badge>
            )}
            {/* AI 진단 및 수정(issue #104): hostfix agent가 점검 결과를 읽고 누락 항목을 자동으로 설치하게 한다.
                '모두 설치'와 나란히 둔다. 모두 설치는 전부 설치하고, AI 수정은 가치가 큰 것부터 골라 설치하며 실패를 설명한다. */}
            {inv && (
              <Button size="sm" variant="outline" onClick={() => setFixOpen(true)}>
                <WrenchIcon /> {t("he.aiFix")}
              </Button>
            )}
            {installerReady && missingInstallable.length > 0 && (
              <Button size="sm" variant="default" disabled={installing} onClick={() => installMany(missingInstallable)}>
                {installing ? <Loader2Icon className="animate-spin" /> : <DownloadIcon />}
                {tf("he.installMissingN", "누락 일괄 설치({n})", { n: missingInstallable.length })}
              </Button>
            )}
            <Button size="sm" variant="outline" onClick={refresh}>
              <RefreshCwIcon /> {t("common.refresh")}
            </Button>
          </div>
        </CardHeader>
        <CardContent id="install-proxy-settings" className="flex flex-col gap-4">
          {!loaded ? (
            <div className="space-y-2">
              {Array.from({ length: 6 }).map((_, i) => (
                <Skeleton key={i} className="h-8 w-full" />
              ))}
            </div>
          ) : (
            <>
              <div className="flex flex-col gap-2 rounded-lg border bg-muted/30 p-3">
                <div className="flex items-center justify-between gap-2">
                  <Label htmlFor="install-proxy" className="text-sm">
                    {tf("he.proxy", "설치 프록시")}
                  </Label>
                  <div className="flex items-center gap-2">
                    {proxyCheck && (
                      <Badge
                        variant={proxyCheck.ok ? "default" : "destructive"}
                        title={proxyCheck.hint || proxyCheck.error || ""}
                      >
                        {proxyCheck.ok
                          ? tfNow("he.i047", "사용 가능 {ms}", {
                              ms: proxyCheck.latency_ms ? ` · ${proxyCheck.latency_ms}ms` : "",
                            })
                          : tfNow("he.i048", "사용 불가")}
                      </Badge>
                    )}
                    <span className="text-muted-foreground text-xs">
                      {installerReady
                        ? tfNow("he.i049", "도구 설치 및 프로그램 업데이트에 사용")
                        : tfNow("he.i050", "도구 설치에는 호스트 도우미가 필요하지만 프로그램 업데이트는 이 프록시를 사용할 수 있습니다")}
                    </span>
                  </div>
                </div>
                <div className="flex items-center gap-2">
                  <Input
                    id="install-proxy"
                    autoComplete="off"
                    className="font-mono text-xs"
                    placeholder={tfNow("he.i051", "http://10.0.0.14:7897 또는 socks5://host:1080")}
                    value={proxyInput}
                    disabled={!loaded || savingProxy}
                    onChange={(e) => {
                      setProxyInput(e.target.value);
                      setProxyCheck(null);
                    }}
                  />
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    onClick={testProxy}
                    disabled={!loaded || testingProxy}
                  >
                    {testingProxy ? <Loader2Icon className="animate-spin" /> : <PlugIcon />}
                    {t("llm.test")}
                  </Button>
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    onClick={saveProxy}
                    disabled={!loaded || savingProxy}
                  >
                    {t("common.save")}
                  </Button>
                </div>
                {proxyCheck && !proxyCheck.ok && (
                  <p className="text-destructive text-xs">
                    {proxyCheck.error || tfNow("he.i052", "프록시 사용 불가")}
                    {proxyCheck.hint ? ` — ${proxyCheck.hint}` : ""}
                  </p>
                )}
                {proxyCheck?.ok && proxyCheck.exit_ip && (
                  <p className="text-muted-foreground text-xs">
                    {tfNow("he.i062", "출구 IP:")} <span className="font-mono">{proxyCheck.exit_ip}</span>
                  </p>
                )}
                <p className="text-muted-foreground text-xs">
                  {tfNow("he.i063", "비워두면 다음을 사용합니다.")} <code>ARTEX_INSTALL_PROXY</code>
                  {tfNow("he.i064", "(설정된 경우). 수정 후 \"테스트\"를 클릭하여 프록시 경로를 확인하고 저장한 후 \"버전 및 업데이트\"로 돌아가 GitHub 연결을 다시 시도할 수 있습니다.")}
                </p>
              </div>

              {inv && (
                <InstallSources
                  sources={inv.installer.sources ?? { apt: "", pypi: "" }}
                  supported={!!inv.installer.sources_supported}
                  onSaved={(sources) =>
                    setInv((prev) => prev && { ...prev, installer: { ...prev.installer, sources } })
                  }
                />
              )}

              {!installerReady && inv?.installer.reason && (
                <div className="rounded-lg border border-amber-500/40 bg-amber-500/10 p-3 text-sm">
                  {inv.installer.reason}
                  {inv.deploy_mode === "docker" && (
                    <span className="text-muted-foreground">
                      {" "}
                      {tfNow("he.i065", "컨테이너 이미지의 도구는 생성 중에 굳어집니다. 추가 도구가 필요한 경우 공식 이미지를 기반으로 직접 구축하세요.")}
                    </span>
                  )}
                </div>
              )}

              {installerReady && inv?.installer.upgrade_required && (
                <div className="rounded-lg border border-amber-500/40 bg-amber-500/10 p-3 text-sm">
                  {tfNow("he.i066", "어시스턴트 버전은 오래된 버전이고 자체 변경 기능이 없어 메인 프로그램으로 자동 업그레이드가 불가능합니다. 서버에서 다시 실행")}{" "}
                  <code className="font-mono">install.sh</code> {tfNow("he.i067", "지침을 완료한 후 어시스턴트는 각 후속 릴리스를 자동으로 따릅니다.")}
                </div>
              )}

              <p className="text-muted-foreground text-sm">
                {t("he.availablePrefix")} <span className="font-medium text-foreground">{available.length}</span> /{" "}
                {inv?.tools.length ?? 0}
                {missing.length > 0 && (
                  <span className="ml-3">
                    {tf("he.missingN", "{n}개 누락", { n: missing.length })}
                    {installerReady ? tf("he.canInstall", " - 원클릭 설치 가능") : ""}
                  </span>
                )}
              </p>

              <div className="flex flex-col gap-3">
                {grouped.map((g) => {
                  const isCollapsed = collapsed.has(g.category);
                  const okCount = g.tools.filter((t) => t.available).length;
                  return (
                    <div key={g.category} className="rounded-lg border">
                      <div className="flex w-full items-center gap-2 px-3 py-2">
                        <button
                          type="button"
                          onClick={() => toggleCat(g.category)}
                          className="flex flex-1 items-center gap-2 text-left hover:bg-muted/50"
                        >
                          <ChevronRightIcon
                            className={
                              "size-4 shrink-0 text-muted-foreground transition-transform" +
                              (isCollapsed ? "" : "rotate-90")
                            }
                          />
                          <span className="font-medium text-sm">{CATEGORY_LABEL[g.category]}</span>
                          <span className="text-muted-foreground text-xs">
                            {okCount}/{g.tools.length} {tfNow("he.available", "사용 가능")}
                            {g.tools.length - okCount > 0 && (
                              <span className="ml-1 text-amber-600 dark:text-amber-400">
                                {tfNow("he.i068", "누락")} {g.tools.length - okCount}
                              </span>
                            )}
                          </span>
                        </button>
                        {installerReady && g.tools.some((t) => !t.available && t.installable) && (
                          <Button
                            size="sm"
                            variant="ghost"
                            className="h-7 px-2 text-xs"
                            disabled={installing}
                            onClick={() => installMany(g.tools.filter((t) => !t.available && t.installable))}
                          >
                            {tf("he.installGroup", "그룹 설치")}
                          </Button>
                        )}
                      </div>
                      {!isCollapsed && (
                        <Table>
                          <TableHeader>
                            <TableRow>
                              <TableHead className="w-32">{t("he.colTool")}</TableHead>
                              <TableHead>{t("he.colUsage")}</TableHead>
                              <TableHead className="w-24">{t("common.status")}</TableHead>
                              <TableHead>{t("he.colMethod")}</TableHead>
                              <TableHead className="w-28 text-right">{t("common.actions")}</TableHead>
                            </TableRow>
                          </TableHeader>
                          <TableBody>
                            {g.tools.map((t) => (
                              <TableRow key={t.id}>
                                <TableCell className="font-mono text-sm">{t.bin}</TableCell>
                                <TableCell className="text-muted-foreground text-sm">{t.purpose}</TableCell>
                                <TableCell>
                                  {t.available ? (
                                    <Badge>{tf("he.available", "사용 가능")}</Badge>
                                  ) : (
                                    <Badge variant="outline">{tf("he.missing", "누락")}</Badge>
                                  )}
                                </TableCell>
                                <TableCell className="text-muted-foreground text-xs">
                                  {t.available ? (
                                    "—"
                                  ) : (
                                    // break-all: 누락 항목의 안내에 긴 URL(예: msfconsole 공식 문서)이 있을 수 있어
                                    // 줄바꿈하지 않으면 표가 가로로 넘쳐 좌우로 끌어야만 첫 열이 보인다.
                                    <span className="break-all">
                                      <span className="mr-1 text-foreground/70">{KIND_LABEL[t.kind]}</span>
                                      {t.install}
                                    </span>
                                  )}
                                </TableCell>
                                <TableCell className="text-right">
                                  {!t.available && t.installable && installerReady && (
                                    <Button
                                      size="sm"
                                      variant="outline"
                                      disabled={installing}
                                      onClick={() => install(t)}
                                    >
                                      {toolJobState(t.id) && !TERMINAL_STATES.has(toolJobState(t.id)!) ? (
                                        <Loader2Icon className="animate-spin" />
                                      ) : (
                                        <DownloadIcon />
                                      )}
                                      {toolJobState(t.id) === "queued"
                                        ? tfNow("status.task.queued", "대기 중")
                                        : toolJobState(t.id) === "running"
                                          ? tfNow("he.i053", "설치 중")
                                          : tfNow("he.i054", "설치")}
                                    </Button>
                                  )}
                                </TableCell>
                              </TableRow>
                            ))}
                          </TableBody>
                        </Table>
                      )}
                    </div>
                  );
                })}
              </div>
            </>
          )}
        </CardContent>
      </Card>

      {/* 설치 진행 상황: 일괄 설치 시 도구마다 탭이 하나씩 있고 선택한 탭의 로그를 표시한다 */}
      {selectedJob && (
        <Card>
          <CardHeader className="flex-row items-center justify-between">
            <div className="min-w-0 flex-1">
              <CardTitle className="flex items-center gap-2 text-sm">
                <TerminalIcon className="size-4" /> {t("he.progress")}
              </CardTitle>
              <CardDescription className="mt-2 flex flex-wrap items-center gap-1.5">
                {Object.values(jobsByTool)
                  .sort((a, b) => a.tool_name.localeCompare(b.tool_name))
                  .map((j) => (
                    <button
                      key={j.tool_id}
                      type="button"
                      onClick={() => setSelectedJobTool(j.tool_id)}
                      className="focus:outline-none"
                      title={`${j.tool_name} · ${j.state}`}
                    >
                      <Badge
                        variant={
                          j.tool_id === selectedJobTool ? "default" : j.state === "failed" ? "destructive" : "outline"
                        }
                      >
                        {j.state === "running" && <Loader2Icon className="mr-1 size-3 animate-spin" />}
                        {j.tool_name}
                      </Badge>
                    </button>
                  ))}
              </CardDescription>
            </div>
            <div className="flex items-center gap-2">
              {selectedJob && !TERMINAL_STATES.has(selectedJob.state) && (
                <Button size="sm" variant="outline" onClick={cancel}>
                  <XIcon /> {tfNow("common.cancel", "취소")}
                </Button>
              )}
              {selectedJob && TERMINAL_STATES.has(selectedJob.state) && (
                <Button
                  size="sm"
                  variant="ghost"
                  onClick={() => {
                    if (selectedJobTool) {
                      setJobsByTool((prev) => {
                        const next = { ...prev };
                        delete next[selectedJobTool];
                        return next;
                      });
                    }
                    setSelectedJobTool(null);
                  }}
                >
                  {tfNow("common.close", "닫기")}
                </Button>
              )}
            </div>
          </CardHeader>
          <CardContent>
            <CardDescription className="mb-2 flex items-center gap-2">
              <span className="font-medium text-foreground">{selectedJob.tool_name}</span>
              <Badge
                variant={
                  selectedJob.state === "done"
                    ? "default"
                    : selectedJob.state === "failed"
                      ? "destructive"
                      : "secondary"
                }
              >
                {selectedJob.state}
              </Badge>
              {selectedJob.error && <span className="text-destructive">{selectedJob.error}</span>}
            </CardDescription>
            <pre
              ref={logRef}
              className="max-h-80 overflow-auto rounded-md bg-muted p-3 font-mono text-xs leading-relaxed"
            >
              {selectedJob.log || tfNow("he.i055", "출력 대기 중…(대기 중인 작업은 차례가 되면 출력 시작)")}
            </pre>
          </CardContent>
        </Card>
      )}
      <HostFixSheet open={fixOpen} onOpenChange={setFixOpen} missingCount={missingInstallable.length} />
    </div>
  );
}
