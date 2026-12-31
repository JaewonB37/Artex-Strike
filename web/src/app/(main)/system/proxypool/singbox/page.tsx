"use client";

import * as React from "react";

import Link from "next/link";

import {
  ArrowLeftIcon,
  DownloadIcon,
  GaugeIcon,
  PlayIcon,
  RefreshCwIcon,
  SearchIcon,
  SquareIcon,
  ZapIcon,
} from "lucide-react";
import { toast } from "sonner";

import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { api } from "@/lib/api";
import { tfNow } from "@/lib/i18n/now";
import { getLocalStorageValue, setLocalStorageValue } from "@/lib/local-storage.client";
import { CLASH_SUB_URL_KEY as SUB_URL_KEY } from "@/lib/proxypool-subscription";
import { useStoredSortPreference } from "@/lib/sort-preference";
import type { SingboxStatus, ProxyPoolSubscription } from "@/lib/types";

type PlanMode = "group" | "node" | "load-balance" | "url-test" | "fallback";

type DelayInfo = { ms: number; err?: string; at: number };

// sing-box에는 요청별 라운드로빈도, 선택 순서를 지키는 페일오버도 없다. url-test가 불통 노드를 자동으로 건너뛴다.
const MODES: { value: PlanMode; label: string; hint: string }[] = [
  {
    value: "group",
    label: tfNow("prox.i001", "구독 그룹(기본)"),
    hint: tfNow("prox.i002", "구독에 포함된 정책 그룹(예: 「자동 선택」「홍콩」)으로 egress 결정; 그룹 내 규칙은 구독 작성자가 정의."),
  },
  {
    value: "node",
    label: tfNow("prox.i003", "지정 노드(고정 egress)"),
    hint: tfNow("prox.i004", "모든 요청이 특정 노드를 고정 사용 — 안정적인 egress IP가 필요할 때 적합."),
  },
  {
    value: "url-test",
    label: tfNow("prox.i007", "자동 속도 테스트(가장 빠른 것 선택)"),
    hint: tfNow("prox.i008", "선택한 노드로 url-test 그룹 생성 — 300초 주기로 측정해 지연 최저 노드 자동 선택."),
  },
];

type AppliedPlan = {
  mode: PlanMode;
  outbound: string;
  nodes: string[];
  at: string;
};

const SELECT_KEY = "artex-strike_clash_selection_v1";
const DELAY_KEY = "artex-strike_clash_delays_v1";
const PLAN_KEY = "artex-strike_clash_plan_v1";
const SORT_KEY = "artex-strike_clash_sort_v1";
const SORT_FIELDS = ["name", "delay"] as const;

function readJSON<T>(key: string, fallback: T): T {
  const raw = getLocalStorageValue(key);
  if (!raw) return fallback;
  try {
    return JSON.parse(raw) as T;
  } catch {
    return fallback;
  }
}

function writeJSON(key: string, value: unknown) {
  setLocalStorageValue(key, JSON.stringify(value));
}

const okDelay = (d?: DelayInfo): boolean => !!d && d.ms > 0 && !d.err;

// 지연 정렬에 쓸 값: 실패/미측정은 모두 맨 뒤로 보낸다(ms=0은 실패이며 가장 빠른 것이 아님).
function delayRank(delays: Record<string, DelayInfo>, name: string): number {
  const d = delays[name];
  return okDelay(d) ? d!.ms : Number.MAX_SAFE_INTEGER;
}

function delayBadge(info?: DelayInfo) {
  if (!info) return <span className="text-xs text-muted-foreground">—</span>;
  if (info.err || info.ms <= 0) {
    return (
      <Badge variant="destructive" title={info.err || tfNow("tasks.timeout", "시간 초과")}>
        {tfNow("tasks.timeout", "시간 초과")}
      </Badge>
    );
  }
  const cls = info.ms < 150 ? "bg-success" : info.ms < 400 ? "bg-warning" : "bg-primary";
  return <Badge className={cls + " tabular-nums"}>{info.ms} ms</Badge>;
}

export default function ClashNodesPage() {
  const [status, setStatus] = React.useState<SingboxStatus | null>(null);
  const [poolEnabled, setPoolEnabled] = React.useState(false);
  const [poolEntries, setPoolEntries] = React.useState(0);
  const [busy, setBusy] = React.useState(false);
  const [subURL, setSubURL] = React.useState("");
  const [subLoading, setSubLoading] = React.useState(false);
  const [sub, setSub] = React.useState<ProxyPoolSubscription | null>(null);
  // 구독 가져오기 실패 원인은 페이지에 남겨야 한다. toast는 몇 초면 사라져, 사용자가 돌아오면 비활성화된 버튼만 보인다.
  const [subError, setSubError] = React.useState("");
  // 구독 소스에 연결할 수 없으면 현재 실행 설정으로 폴백하여 「코어는 실행 중인데 페이지에 쓸 구독이 없음」을 막는다.
  const [subFallback, setSubFallback] = React.useState(false);
  const [mode, setMode] = React.useState<PlanMode>("group");
  const [groupPick, setGroupPick] = React.useState("");
  const [nodePick, setNodePick] = React.useState("");
  const [selected, setSelected] = React.useState<Set<string>>(new Set());
  const [delays, setDelays] = React.useState<Record<string, DelayInfo>>({});
  const [search, setSearch] = React.useState("");
  const [sortPref, setSortPref] = useStoredSortPreference<"name" | "delay">(SORT_KEY, SORT_FIELDS, "name", "asc");
  const [testing, setTesting] = React.useState(false);
  const [testingOne, setTestingOne] = React.useState("");
  const [usePool, setUsePool] = React.useState(true);
  const [applied, setApplied] = React.useState<AppliedPlan | null>(null);

  const nodes = sub?.nodes ?? [];
  const groups = sub?.groups ?? [];
  const groupNames = sub?.group_names ?? [];

  const load = React.useCallback(() => {
    api
      .proxyPoolSingboxStatus()
      .then((r) => setStatus(r.status))
      .catch((e) => toast.error(tfNow("prox.i011", "sing-box 상태 읽기 실패: ") + String(e)));
    api
      .proxyPoolGet()
      .then((r) => {
        setPoolEnabled(r.enabled !== false);
        setPoolEntries((r.entries ?? []).length);
      })
      .catch(() => {
        /* 풀 상태는 중요하지 않음 */
      });
  }, []);

  React.useEffect(load, [load]);

  React.useEffect(() => {
    const restored = readJSON<AppliedPlan | null>(PLAN_KEY, null);
    setApplied(restored);
    // 마지막으로 적용한 전략을 폼에 다시 채워야 한다. 그러지 않으면 새로 고친 뒤 「마지막 적용 전략」 카드는 장애 조치를 보여 주는데
    // 폼은 기본값인 「그룹」이라, 다시 시작을 누르면 운영 중인 출구가 조용히 다른 전략으로 바뀐다.
    if (restored) {
      const restoredMode = MODES.find((m) => m.value === restored.mode)?.value;
      if (restoredMode) setMode(restoredMode);
      if (restored.mode === "node") setNodePick(restored.outbound);
      if (restored.mode === "group") setGroupPick(restored.outbound);
    }
    setDelays(readJSON<Record<string, DelayInfo>>(DELAY_KEY, {}));
    const savedURL = getLocalStorageValue(SUB_URL_KEY) || "";
    if (savedURL) {
      setSubURL(savedURL);
      // 새로 고친 뒤 구독을 자동으로 다시 가져와 노드 정보가 더는 사라지지 않는다. 실패하면 실행 설정으로 폴백하고 안내를 계속 표시한다.
      void fetchSub(savedURL, true);
    } else {
      // 방금 프록시 풀 페이지에서 구독을 가져왔을 수 있다. 주소가 없으면 먼저 현재 실행 설정을 시도하여
      // 노드 페이지가 빈 채로 버튼이 설명 없이 비활성화되는 일을 막는다.
      void loadRunningConfig(true);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // 구독 로드가 끝나기 전에는 저장하면 안 된다. 이 두 effect는 마운트될 때 한 번 실행되는데, 그때 selected는 아직
  // 빈 집합이고 delays도 빈 객체라, 먼저 쓰면 지난번에 저장한 선택/지연을 덮어쓴다(fetchSub는
  // await 이후에야 SELECT_KEY를 읽으므로 이번 회차를 막지 못함). sub가 준비된 뒤에 쓰는 것은 모두 복원된 값이다.
  React.useEffect(() => {
    if (!sub) return;
    writeJSON(SELECT_KEY, [...selected]);
  }, [selected, sub]);

  React.useEffect(() => {
    if (!sub) return;
    writeJSON(DELAY_KEY, delays);
  }, [delays, sub]);

  const applySubscription = (r: ProxyPoolSubscription, url: string) => {
    setSub(r);
    const names = (r.nodes ?? []).map((n) => n.name);
    // 구독을 바꾸면 이전 지연과 노드가 더는 대응하지 않으므로(이름이 같은 노드가 다른 서버일 수 있음) 전부 폐기한다.
    const sameSub = url === "" || (getLocalStorageValue(SUB_URL_KEY) || "") === url;
    // 지난번에 저장한 선택과 교집합을 구한다. 저장한 적이 있으면 그대로 쓰고(「일부러 비움」 포함), 저장한 적이 없거나 노드
    // 이름이 모두 바뀌었을 때만 기본으로 전체 선택한다.
    const saved = readJSON<string[] | null>(SELECT_KEY, null);
    const kept = Array.isArray(saved) ? saved.filter((n) => names.includes(n)) : [];
    const keepSaved = Array.isArray(saved) && (saved.length === 0 || kept.length > 0);
    setSelected(new Set(keepSaved ? kept : names));
    setGroupPick((prev) => (prev && (r.group_names ?? []).includes(prev) ? prev : (r.group_names?.[0] ?? "")));
    setNodePick((prev) => (prev && names.includes(prev) ? prev : (names[0] ?? "")));
    // 지연 결과는 아직 존재하는 노드만 남긴다(localStorage 기록은 delays 영속화 effect가 일괄 처리).
    setDelays((prev) => {
      if (!sameSub) return {};
      const next: Record<string, DelayInfo> = {};
      for (const n of names) if (prev[n]) next[n] = prev[n];
      return next;
    });
    if (url) setLocalStorageValue(SUB_URL_KEY, url);
  };

  // 구독 소스를 쓸 수 없을 때의 폴백: 마지막으로 시작에 성공한 설정을 읽어 최소한 출구 전략은 조정할 수 있게 한다.
  const loadRunningConfig = async (silent = false) => {
    try {
      const r = await api.proxyPoolSingboxConfig();
      if ((r.format !== "clash" && r.format !== "singbox") || !r.clash_yaml) {
        throw new Error(tfNow("prox.i012", "백엔드에 사용 가능한 실행 구성 없음"));
      }
      applySubscription(r, "");
      setSubFallback(true);
      if (!silent) toast.info(tfNow("prox.i013", "지난번 시작한 sing-box 구성을 로드했습니다"), { duration: 6000 });
      return true;
    } catch (e) {
      if (!silent) toast.error(tfNow("prox.i014", "지난번 시작 구성 읽기 실패: ") + String(e), { duration: 8000 });
      return false;
    }
  };

  const fetchSub = async (rawURL: string, silent = false) => {
    const u = rawURL.trim();
    if (!u) {
      if (!silent) toast.error(tfNow("prox.i015", "구독 주소를 입력하세요"));
      return;
    }
    setSubLoading(true);
    setSubError("");
    try {
      const r = await api.proxyPoolSubscriptionFetch(u);
      if (r.format !== "clash") {
        const msg = r.note || tfNow("prox.i016", "Clash 구독이 아닙니다(노드 관리에는 Clash/sing-box YAML 필요)");
        setSubError(msg);
        if (!silent) toast.error(msg);
        return;
      }
      applySubscription(r, u);
      setSubFallback(false);
      if (!silent) {
        toast.success(
          tfNow("prox.i017", "구독 파싱됨: 노드 {proxies}개, 그룹 {length}개", {
            proxies: r.nodes?.length ?? r.proxies ?? 0,
            length: r.group_names?.length ?? 0,
          }),
          { duration: 6000 },
        );
      }
    } catch (e) {
      const msg = String(e);
      setSubError(msg);
      // 구독 소스의 502/시간 초과가 페이지를 막다른 길로 만들어서는 안 된다. 코어가 아직 실행 중이면 현재 설정으로 폴백한다.
      const ok = await loadRunningConfig(true);
      if (ok) {
        if (!silent) toast.warning(tfNow("prox.i018", "구독 소스 사용 불가, 현재 실행 중인 구성으로 폴백"), { duration: 8000 });
      } else if (!silent) {
        toast.error(tfNow("prox.i019", "구독 가져오기 실패: ") + msg);
      }
    } finally {
      setSubLoading(false);
    }
  };

  const ensureCore = async (): Promise<SingboxStatus> => {
    const yaml = sub?.clash_yaml;
    if (!yaml) {
      throw new Error(tfNow("prox.i020", "먼저 Clash 구독을 가져오세요"));
    }
    // 서버의 최신 상태로 판단하며, 오래됐을 수 있는 이 페이지의 status를 믿지 않는다. 다른 탭이 이미 코어를 시작했거나
    // 이번 상태 요청이 실패했을 때 「실행 중 아님」으로 오판하면 코어를 다시 시작하게 된다. mixed-port가 바뀌는 순간 프록시 풀의
    // singbox-local 항목은 죽은 포트를 가리키고, 적용된 출구 전략도 이 재시작으로 덮어써진다.
    // 상태를 읽지 못하면 바로 오류를 내고 사용자가 재시도하게 한다. 옛 상태로 추측해 실행 중인 코어를 죽이느니 측정하지 못하는 편이 낫다.
    const fresh = await api.proxyPoolSingboxStatus().then((r) => r.status);
    if (fresh.running && fresh.controller_port) {
      setStatus(fresh);
      return fresh;
    }
    const r = await api.proxyPoolSingboxStart({
      yaml,
      use: false,
      mode: "group",
      outbound: groupPick || undefined,
    });
    setStatus(r.status);
    toast.info(tfNow("prox.i021", "속도 테스트용 커널 시작(프록시 풀 미연결)"), { duration: 6000 });
    return r.status;
  };

  const runDelays = async (names: string[]) => {
    if (!names.length) {
      toast.info(tfNow("prox.i022", "측정할 노드 없음"));
      return;
    }
    setTesting(true);
    try {
      await ensureCore();
      const r = await api.proxyPoolSingboxDelays({ names });
      setDelays((prev) => {
        const next = { ...prev };
        for (const res of r.results ?? []) {
          next[res.name] = { ms: res.delay_ms, err: res.error, at: Date.now() };
        }
        return next;
      });
      const ok = (r.results ?? []).filter((x) => x.delay_ms > 0).length;
      toast.success(tfNow("prox.i023", "측정 완료: {ok}/{length}개 노드 사용 가능", { ok: ok, length: names.length }));
    } catch (e) {
      toast.error(tfNow("prox.i024", "측정 실패: ") + String(e), { duration: 10000 });
    } finally {
      setTesting(false);
    }
  };

  const testOne = async (name: string) => {
    setTestingOne(name);
    try {
      await runDelays([name]);
    } finally {
      setTestingOne("");
    }
  };

  const toggleSelected = (name: string) =>
    setSelected((prev) => {
      const next = new Set(prev);
      if (next.has(name)) next.delete(name);
      else next.add(name);
      return next;
    });

  const applyAndStart = async () => {
    const yaml = sub?.clash_yaml;
    if (!yaml) {
      toast.error(tfNow("prox.i025", "먼저 오른쪽에서 Clash 구독을 가져오세요"));
      return;
    }
    if (mode === "group" && !groupPick) {
      toast.error(tfNow("prox.i026", "구독에 사용 가능한 그룹 없음"));
      return;
    }
    if (mode === "node" && !nodePick) {
      toast.error(tfNow("prox.i027", "구독에 사용 가능한 노드 없음"));
      return;
    }
    if ((mode === "load-balance" || mode === "url-test" || mode === "fallback") && selected.size === 0) {
      toast.error(tfNow("prox.i028", "이 모드는 노드를 하나 이상 선택해야 합니다"));
      return;
    }
    setBusy(true);
    try {
      const nodesArr = mode === "load-balance" || mode === "url-test" || mode === "fallback" ? [...selected] : [];
      const outbound = mode === "group" ? groupPick : mode === "node" ? nodePick : "";
      const r = await api.proxyPoolSingboxStart({
        yaml,
        use: usePool,
        mode,
        outbound: outbound || undefined,
        nodes: nodesArr.length ? nodesArr : undefined,
      });
      setStatus(r.status);
      const plan: AppliedPlan = {
        mode,
        outbound:
          r.status.outbound ||
          outbound ||
          (mode === "load-balance" || mode === "url-test" || mode === "fallback" ? "ARTEX-AUTO" : ""),
        nodes: r.status.nodes?.length ? r.status.nodes : nodesArr,
        at: new Date().toISOString(),
      };
      setApplied(plan);
      writeJSON(PLAN_KEY, plan);
      toast.success(
        tfNow("prox.i029", "sing-box 시작됨(포트 {port}){usepool}{lastError}", {
          port: r.status.port,
          usepool: usePool ? tfNow("prox.i030", ", 프록시 풀에 연결됨") : "",
          lastError: r.status.last_error ? `；${r.status.last_error}` : "",
        }),
        { duration: 8000 },
      );
      load();
    } catch (e) {
      toast.error(tfNow("prox.i031", "시작 실패: ") + String(e), { duration: 10000 });
    } finally {
      setBusy(false);
    }
  };

  const stopSingbox = async () => {
    setBusy(true);
    try {
      await api.proxyPoolSingboxStop();
      toast.success(tfNow("prox.i032", "sing-box 중지됨, 풀의 singbox-local 항목 제거됨"));
      load();
    } catch (e) {
      toast.error(tfNow("prox.i033", "중지 실패: ") + String(e));
    } finally {
      setBusy(false);
    }
  };

  const installSingbox = async () => {
    setBusy(true);
    try {
      const r = await api.proxyPoolSingboxInstall({});
      toast.success(
        tfNow("prox.i034", "sing-box {version}", { version: r.install?.version || tfNow("prox.i035", "설치됨") }),
        { duration: 6000 },
      );
      load();
    } catch (e) {
      toast.error(tfNow("prox.i036", "설치 실패: ") + String(e), { duration: 10000 });
    } finally {
      setBusy(false);
    }
  };

  const visible = React.useMemo(() => {
    const kw = search.trim().toLowerCase();
    const list = nodes.filter((n) => !kw || n.name.toLowerCase().includes(kw));
    if (sortPref.field === "delay") {
      return [...list].sort((a, b) => delayRank(delays, a.name) - delayRank(delays, b.name));
    }
    return [...list].sort((a, b) => a.name.localeCompare(b.name, "zh-CN"));
  }, [nodes, search, sortPref.field, delays]);

  const selectedGroup = groups.find((g) => g.name === groupPick);
  const livePlan = React.useMemo(() => {
    if (!status?.outbound) return null;
    return { outbound: status.outbound, mode: status.mode ?? "", nodes: status.nodes ?? [] };
  }, [status]);
  const testedOK = Object.values(delays).filter(okDelay).length;
  // 「노드 직접 지정」 모드에서만 status.nodes가 유일한 현재 출구다. 그룹 모드에서는 그룹의 전체 구성원이므로
  // 행마다 「현재」를 표시하면 한꺼번에 줄줄이 켜진다.
  const activeNodes = React.useMemo(
    () => new Set(status?.running && status.mode === "node" ? (status.nodes ?? []) : []),
    [status],
  );
  // 검색 필터가 있으면 보이는 노드만 측정하고(버튼 문구도 함께 바뀜), 없으면 전부 측정한다. 매우 큰 구독은 필터로 나눠 측정할 수 있다.
  const delayTargets = search.trim() ? visible : nodes;

  return (
    <div className="flex h-full flex-col gap-4 overflow-y-auto p-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <Link href="/system/proxypool">
            <Button variant="ghost" size="sm">
              <ArrowLeftIcon className="mr-1 size-4" />
              {tfNow("prox.i173", "프록시 풀로 돌아가기")}
            </Button>
          </Link>
          <h1 className="text-lg font-semibold">{tfNow("prox.i037", "프록시 노드 관리")}</h1>
          {status?.running ? (
            <Badge>
              {tfNow("prox.i174", "실행 중 · 포트")} {status.port}
              {status.version ? ` · ${status.version.split(" ").slice(0, 3).join(" ")}` : ""}
              {status.controller_port
                ? tfNow("prox.i038", " · 제어 포트 {controllerPort}", { controllerPort: status.controller_port })
                : ""}
            </Badge>
          ) : (
            <Badge variant="secondary">{tfNow("prox.i039", "실행 안 함")}</Badge>
          )}
          {status?.installed ? (
            <Badge variant="outline">{tfNow("prox.i035", "설치됨")}</Badge>
          ) : (
            <Badge variant="destructive">{tfNow("prox.i040", "미설치")}</Badge>
          )}
          <Badge variant={poolEnabled ? "default" : "secondary"}>
            {tfNow("nav.proxypool", "프록시 풀")} {poolEnabled ? tfNow("icept.i020", "활성") : tfNow("prox.i041", "비활성")} · {poolEntries} {tfNow("traffic.totalUnit", "건")}
          </Badge>
          {testedOK > 0 && <Badge variant="outline">{tfNow("prox.i175", "속도 측정됨")} {testedOK}</Badge>}
        </div>
        <div className="flex flex-wrap gap-2">
          {!status?.installed && (
            <Button variant="outline" size="sm" onClick={() => void installSingbox()} disabled={busy}>
              <DownloadIcon className="mr-1 size-4" />
              {tfNow("prox.i176", "sing-box 설치")}
            </Button>
          )}
          {status?.running && (
            <Button variant="outline" size="sm" onClick={() => void stopSingbox()} disabled={busy || testing}>
              <SquareIcon className="mr-1 size-4" />
              {tfNow("c2.stop", "중지")}
            </Button>
          )}
          <Button variant="outline" size="sm" onClick={load} disabled={busy}>
            <RefreshCwIcon className="mr-1 size-4" />
            {tfNow("common.refresh", "새로 고침")}
          </Button>
        </div>
      </div>

      <Card>
        <CardContent className="grid gap-2 pt-4 text-xs text-muted-foreground sm:grid-cols-2">
          <div className="truncate">{tfNow("prox.i177", "설정:")}{status?.config_path || "—"}</div>
          <div className="truncate">{tfNow("prox.i178", "로그:")}{status?.log_path || "—"}</div>
          {livePlan && (
            <div className="sm:col-span-2 flex flex-wrap items-center gap-2 text-foreground">
              <span className="text-muted-foreground">{tfNow("prox.i042", "현재 적용:")}</span>
              <Badge variant="secondary">{tfNow("tasks.i192", "egress")} {livePlan.outbound}</Badge>
              {livePlan.mode && <Badge variant="outline">{tfNow("icept.i086", "정책")} {livePlan.mode}</Badge>}
              {livePlan.nodes.length > 0 && (
                <span className="truncate">
                  {tfNow("prox.i070", "노드")} {livePlan.nodes.slice(0, 6).join("、")}
                  {livePlan.nodes.length > 6
                    ? tfNow("prox.i043", " 외 {length}개", { length: livePlan.nodes.length })
                    : ""}
                </span>
              )}
            </div>
          )}
          {status?.last_error && <div className="sm:col-span-2 text-destructive">{tfNow("llm.i365", "최근 오류:")}{status.last_error}</div>}
        </CardContent>
      </Card>

      <div className="grid gap-4 lg:grid-cols-[minmax(0,1fr)_400px]">
        <Card className="min-w-0">
          <CardHeader className="pb-2">
            <CardTitle className="text-sm font-medium">{tfNow("prox.i044", "구독과 노드")}</CardTitle>
          </CardHeader>
          <CardContent className="space-y-3">
            <div className="flex flex-wrap gap-2">
              <Input
                className="min-w-0 flex-1 font-mono text-xs"
                value={subURL}
                onChange={(e) => setSubURL(e.target.value)}
                placeholder="https://example.com/api/v1/client/subscribe?token=..."
              />
              <Button size="sm" onClick={() => void fetchSub(subURL)} disabled={subLoading}>
                {subLoading
                  ? tfNow("prox.i045", "가져오는 중…")
                  : sub
                    ? tfNow("prox.i046", "다시 가져오기")
                    : tfNow("prox.i047", "구독 가져오기")}
              </Button>
            </div>
            {sub ? (
              <>
                <div className="flex flex-wrap items-center gap-1.5 text-xs">
                  <Badge variant="default">Clash YAML</Badge>
                  <Badge variant="secondary">{tfNow("prox.i070", "노드")} {nodes.length}</Badge>
                  <Badge variant="secondary">{tfNow("prox.i068", "그룹")} {groupNames.length}</Badge>
                  {sub.ignored ? <Badge variant="outline">{tfNow("prox.i179", "무시됨")} {sub.ignored}</Badge> : null}
                  <span className="text-muted-foreground">
                    {subFallback
                      ? tfNow("prox.i048", "지난번 시작 구성 사용 중; 구독 주소 입력 시 자동 재가져오기 복원")
                      : tfNow("prox.i049", "구독 주소가 이 브라우저에 저장됨, 새로고침 시 자동 재가져오기")}
                  </span>
                </div>
                {sub.note && <p className="break-words text-xs text-muted-foreground">{sub.note}</p>}
                <div className="flex flex-wrap items-center gap-2">
                  <div className="relative min-w-0 flex-1">
                    <SearchIcon className="pointer-events-none absolute left-2 top-2.5 size-4 text-muted-foreground" />
                    <Input
                      className="pl-8"
                      value={search}
                      onChange={(e) => setSearch(e.target.value)}
                      placeholder={tfNow("prox.i050", "노드 이름 검색")}
                    />
                  </div>
                  <Select
                    value={sortPref.field}
                    onValueChange={(v) => setSortPref({ field: v as "name" | "delay", direction: "asc" })}
                  >
                    <SelectTrigger className="h-9 w-28">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="name">{tfNow("prox.i051", "이름순")}</SelectItem>
                      <SelectItem value="delay">{tfNow("prox.i052", "지연순")}</SelectItem>
                    </SelectContent>
                  </Select>
                  <Button
                    size="sm"
                    variant="secondary"
                    disabled={testing || busy || delayTargets.length === 0}
                    onClick={() => void runDelays(delayTargets.map((n) => n.name))}
                  >
                    <GaugeIcon className={"mr-1 size-4" + (testing ? " animate-pulse" : "")} />
                    {testing
                      ? tfNow("prox.i053", "측정 중…")
                      : search.trim()
                        ? tfNow("prox.i054", "현재 {length}개 측정", { length: delayTargets.length })
                        : tfNow("prox.i055", "전체 측정")}
                  </Button>
                </div>
                <div className="flex flex-wrap items-center gap-2">
                  <Button
                    variant="ghost"
                    size="sm"
                    className="h-8 px-2"
                    onClick={() => setSelected(new Set(nodes.map((n) => n.name)))}
                  >
                    {tfNow("common.selectAll", "전체 선택")}
                  </Button>
                  <Button
                    variant="ghost"
                    size="sm"
                    className="h-8 px-2"
                    onClick={() =>
                      setSelected((prev) => {
                        const next = new Set<string>();
                        nodes.forEach((n) => {
                          if (!prev.has(n.name)) next.add(n.name);
                        });
                        return next;
                      })
                    }
                  >
                    {tfNow("prox.i180", "선택 반전")}
                  </Button>
                  <Button variant="ghost" size="sm" className="h-8 px-2" onClick={() => setSelected(new Set())}>
                    {tfNow("traffic.i001", "비우기")}
                  </Button>
                  <span className="text-xs tabular-nums text-muted-foreground">{tfNow("findings.i108", "선택됨")} {selected.size}</span>
                  {!status?.running && (
                    <span className="text-xs text-muted-foreground">
                      {tfNow("prox.i181", "(\"속도 테스트\"를 클릭하면 자동으로 커널이 시작되지만 프록시 풀에는 연결되지 않습니다)")}
                    </span>
                  )}
                </div>
                <div className="max-h-[460px] overflow-y-auto rounded-md border">
                  {visible.length === 0 ? (
                    <p className="p-3 text-sm text-muted-foreground">{tfNow("prox.i056", "일치하는 노드 없음")}</p>
                  ) : (
                    visible.map((n) => {
                      const d = delays[n.name];
                      const active = activeNodes.has(n.name);
                      return (
                        <label
                          key={n.name}
                          className={
                            "flex cursor-pointer items-center gap-2 border-b px-3 py-2 text-sm last:border-0 hover:bg-muted/40 " +
                            (selected.has(n.name) ? "bg-primary/5" : "")
                          }
                        >
                          <input
                            type="checkbox"
                            className="size-4 shrink-0 accent-primary"
                            checked={selected.has(n.name)}
                            onChange={() => toggleSelected(n.name)}
                          />
                          <span className="min-w-0 flex-1 truncate" title={n.name}>
                            {n.name}
                          </span>
                          {active && <Badge variant="outline">{tfNow("prox.i057", "현재")}</Badge>}
                          <Badge variant="outline" className="uppercase">
                            {n.type}
                          </Badge>
                          <span className="w-16 text-right">{delayBadge(d)}</span>
                          <Button
                            variant="ghost"
                            size="icon"
                            className="size-7"
                            title={tfNow("prox.i058", "이 노드 지연 측정")}
                            disabled={testing || busy || testingOne === n.name}
                            onClick={(e) => {
                              // 행은 <label>이다. 막지 않으면 속도 측정을 누를 때 선택도 함께 전환된다.
                              e.preventDefault();
                              e.stopPropagation();
                              void testOne(n.name);
                            }}
                          >
                            <ZapIcon className={"size-3.5" + (testingOne === n.name ? " animate-pulse" : "")} />
                          </Button>
                        </label>
                      );
                    })
                  )}
                </div>
                <p className="text-xs text-muted-foreground">
                  {tfNow("prox.i182", "지연 시간은 sing-box 실제 프로브에서 발생합니다(각 노드는 개별적으로 gstatic/204를 요청함). 속도 테스트를 위해서는 커널 실행이 필요합니다. 확인 순서는 \"장애 조치\" 우선순위에 영향을 미칩니다. 폴링/속도 테스트 모드는 확인된 노드만 사용합니다.")}
                </p>
              </>
            ) : (
              <p className="py-6 text-sm text-muted-foreground">
                {subLoading
                  ? tfNow("prox.i059", "저장된 구독 주소로 다시 가져오는 중…")
                  : tfNow("prox.i060", "Clash 구독 주소를 입력하고 가져오세요. 주소는 이 브라우저에 저장되어 새로고침 후 노드 목록이 복원됩니다.")}
              </p>
            )}
          </CardContent>
        </Card>

        <Card className="min-w-0">
          <CardHeader className="pb-2">
            <CardTitle className="text-sm font-medium">{tfNow("prox.i061", "egress 정책")}</CardTitle>
          </CardHeader>
          <CardContent className="space-y-3">
            {!sub && (
              <Alert variant={subError ? "destructive" : "default"}>
                <AlertTitle>
                  {subLoading
                    ? tfNow("prox.i062", "구독 로딩 중…")
                    : subError
                      ? tfNow("prox.i063", "구독이 아직 로드되지 않음")
                      : tfNow("prox.i064", "구독 없음")}
                </AlertTitle>
                <AlertDescription>
                  {subError ? tfNow("prox.i065", "가져오기 실패: {suberror}.", { suberror: subError }) : ""}
                  {tfNow("prox.i183", "정책을 적용하려면 전체 구독 YAML이 필요합니다. 먼저 위의 구독을 가져오거나 마지막으로 시작된 구성을 사용하세요.")}
                  <div className="mt-2 flex flex-wrap gap-2">
                    <Button
                      size="sm"
                      variant="outline"
                      onClick={() => void fetchSub(subURL, false)}
                      disabled={subLoading || !subURL.trim()}
                    >
                      {tfNow("prox.i046", "다시 가져오기")}
                    </Button>
                    <Button
                      size="sm"
                      variant="ghost"
                      onClick={() => void loadRunningConfig(false)}
                      disabled={subLoading}
                    >
                      {tfNow("prox.i184", "마지막 실행 설정 사용")}
                    </Button>
                  </div>
                </AlertDescription>
              </Alert>
            )}
            {sub && subFallback && (
              <Alert>
                <AlertTitle>{tfNow("prox.i066", "지난번 시작 구성 사용 중")}</AlertTitle>
                <AlertDescription>
                  {subError ? tfNow("prox.i067", "구독 소스 일시 사용 불가({suberror}).", { suberror: subError }) : ""}
                  {tfNow("prox.i185", "노드와 그룹은 마지막으로 성공적으로 시작된 sing-box 구성에서 가져옵니다. 구독이 복원된 후 다시 가져올 수 있습니다.")}
                  <div className="mt-2">
                    <Button
                      size="sm"
                      variant="outline"
                      onClick={() => void fetchSub(subURL, false)}
                      disabled={subLoading || !subURL.trim()}
                    >
                      {tfNow("prox.i186", "구독 다시 가져오기")}
                    </Button>
                  </div>
                </AlertDescription>
              </Alert>
            )}
            <div className="grid gap-1.5">
              <Label className="text-xs">{tfNow("icept.i086", "정책")}</Label>
              <Select value={mode} onValueChange={(v) => setMode(v as PlanMode)}>
                <SelectTrigger>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {MODES.map((m) => (
                    <SelectItem key={m.value} value={m.value}>
                      {m.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <p className="text-xs text-muted-foreground">{MODES.find((m) => m.value === mode)?.hint}</p>
            </div>

            {mode === "group" && (
              <div className="grid gap-1.5">
                <Label className="text-xs">{tfNow("prox.i068", "그룹")}</Label>
                <Select value={groupPick} onValueChange={setGroupPick}>
                  <SelectTrigger>
                    <SelectValue placeholder={tfNow("prox.i069", "구독 그룹 선택")} />
                  </SelectTrigger>
                  <SelectContent>
                    {groupNames.map((g) => (
                      <SelectItem key={g} value={g}>
                        {g}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
                {selectedGroup?.members?.length ? (
                  <p className="break-words text-xs text-muted-foreground">
                    {tfNow("prox.i187", "그룹 내")} {selectedGroup.members.length} {tfNow("prox.i188", "개 노드:")}{selectedGroup.members.slice(0, 8).join("、")}
                    {selectedGroup.members.length > 8 ? " …" : ""}
                  </p>
                ) : null}
              </div>
            )}

            {mode === "node" && (
              <div className="grid gap-1.5">
                <Label className="text-xs">{tfNow("prox.i070", "노드")}</Label>
                <Select value={nodePick} onValueChange={setNodePick}>
                  <SelectTrigger>
                    <SelectValue placeholder={tfNow("prox.i071", "노드 선택")} />
                  </SelectTrigger>
                  <SelectContent>
                    {[...nodes]
                      .sort((a, b) => delayRank(delays, a.name) - delayRank(delays, b.name))
                      .map((n) => (
                        <SelectItem key={n.name} value={n.name}>
                          {n.name}
                          {delays[n.name]?.ms ? ` · ${delays[n.name].ms}ms` : ""}
                        </SelectItem>
                      ))}
                  </SelectContent>
                </Select>
              </div>
            )}

            {(mode === "load-balance" || mode === "url-test" || mode === "fallback") && (
              <p className="text-xs text-muted-foreground">
                {tfNow("prox.i189", "왼쪽에서 선택한")} <span className="font-medium text-foreground">{selected.size}</span> {tfNow("prox.i190", "개 노드 사용")}
                {selected.size === 0 ? tfNow("prox.i072", "(하나 이상 선택)") : ""}
                {selected.size > 0
                  ? tfNow("prox.i073", ", 그중 측정됨 {length}개", {
                      length: [...selected].filter((n) => okDelay(delays[n])).length,
                    })
                  : ""}
                。
              </p>
            )}

            <div className="flex items-center justify-between rounded-md border px-3 py-2">
              <div>
                <p className="text-sm">{tfNow("prox.i074", "시작 후 프록시 풀에 연결")}</p>
                <p className="text-xs text-muted-foreground">
                  {tfNow("prox.i075", "마스터 스위치 활성화 및 sing-box mixed-port를 업스트림에 추가")}
                </p>
              </div>
              <Switch checked={usePool} onCheckedChange={setUsePool} />
            </div>

            <Button className="w-full" onClick={() => void applyAndStart()} disabled={busy || !sub || testing}>
              <PlayIcon className="mr-1 size-4" />
              {status?.running ? tfNow("prox.i076", "재시작 및 정책 적용") : tfNow("prox.i077", "시작 및 정책 적용")}
            </Button>

            {!sub && (
              <p className="text-xs text-muted-foreground">
                {subLoading
                  ? tfNow("prox.i078", "구독 로딩 중, 완료 후 정책 적용 가능.")
                  : subError
                    ? tfNow("prox.i079", "구독 가져오기 실패; 소스를 고치거나 지난번 시작 구성을 사용해야 적용 가능.")
                    : tfNow("prox.i080", "먼저 위에서 Clash 구독을 가져와야 버튼이 활성화됩니다.")}
              </p>
            )}

            {applied && (
              <div className="rounded-md border bg-muted/30 p-2 text-xs">
                <p className="text-muted-foreground">
                  {tfNow("prox.i191", "마지막 적용:")}{new Date(applied.at).toLocaleString()} {tfNow("prox.i192", "· 정책")} {applied.mode} {tfNow("prox.i193", "· 출구")}{" "}
                  {applied.outbound || "—"}
                </p>
                {applied.nodes.length > 0 && <p className="mt-1 break-words">{tfNow("prox.i194", "노드:")}{applied.nodes.join("、")}</p>}
              </div>
            )}
            <p className="text-xs text-muted-foreground">
              {tfNow("prox.i195", "제한된 네트워크에서 MMDB 다운로드가 시작되지 않는 것을 방지하기 위해 시작될 때마다 구성이 다시 작성됩니다(규칙은 MATCH, <exit>로 수렴되고 GEO/규칙 공급자는 제거됨).")}
            </p>
          </CardContent>
        </Card>
      </div>
    </div>
  );
}
