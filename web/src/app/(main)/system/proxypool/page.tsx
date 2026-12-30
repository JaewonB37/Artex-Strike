"use client";

import * as React from "react";

import Link from "next/link";

import {
  AlertTriangleIcon,
  CheckCircle2Icon,
  ClipboardPasteIcon,
  DownloadIcon,
  FlaskConicalIcon,
  PlayIcon,
  PlusIcon,
  RefreshCwIcon,
  SaveIcon,
  SquareIcon,
  Trash2Icon,
  WifiIcon,
  XCircleIcon,
} from "lucide-react";
import { toast } from "sonner";

import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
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
  DialogTrigger,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { api } from "@/lib/api";
import { tfNow } from "@/lib/i18n/now";
import { setLocalStorageValue } from "@/lib/local-storage.client";
import { CLASH_SUB_URL_KEY } from "@/lib/proxypool-subscription";
import type {
  LocalProxyCandidate,
  SingboxStatus,
  ProxyPoolEntry,
  ProxyPoolRunning,
  ProxyPoolSubscription,
} from "@/lib/types";

const STRATEGY_LABEL: Record<string, string> = {
  round_robin: tfNow("tasks.i146", "로테이션(가중치)"),
  sticky_host: tfNow("tasks.i147", "대상 고정(같은 대상은 같은 egress)"),
  sticky_host_random: tfNow("tasks.i148", "대상 고정(첫 회는 랜덤)"),
  random: tfNow("tasks.i149", "랜덤"),
};

type CheckRow = {
  index: number;
  url: string;
  ok: boolean;
  latency_ms: number;
  exit_ip?: string;
  error?: string;
  checked_at: string;
};

// 시스템 → 프록시 풀: 여러 업스트림 출구 설정(순환/고정/무작위), 항목 활성화/중지와 가중치.
// 저장 즉시 핫 적용된다(upstream 훅이 요청마다 프록시를 선택). 5회 연속 실패하면 자동으로 10분간 회로를 차단하고,
// 별도의 능동 헬스 체크가 정기적으로 검증하여 연결되지 않으면 바로 회로를 차단한다.
export default function ProxyPoolPage() {
  const confirm = useConfirm();
  const [entries, setEntries] = React.useState<ProxyPoolEntry[]>([]);
  const [strategy, setStrategy] = React.useState("round_robin");
  // 엄격한 출구(기본 꺼짐, 공개 버전은 이전 동작 유지, UI에서 켤 수 있음): 풀이 설정됐지만 모두 사용할 수 없으면,
  // 직접 연결로 폴백하지 않고 대상 요청을 실패시킨다.
  const [strict, setStrict] = React.useState(false);
  const [running, setRunning] = React.useState<ProxyPoolRunning[]>([]);
  const [capturing, setCapturing] = React.useState(false);
  const [checkTarget, setCheckTarget] = React.useState("");
  const [healthMinutes, setHealthMinutes] = React.useState(10);
  const [lastCheck, setLastCheck] = React.useState<{
    at: string;
    target: string;
    count: number;
    ok_count: number;
    auto?: boolean;
  } | null>(null);
  const [loading, setLoading] = React.useState(true);
  const [saving, setSaving] = React.useState(false);
  const [checking, setChecking] = React.useState(false);
  const [checkRows, setCheckRows] = React.useState<CheckRow[]>([]);
  // 일괄 동작 선택: 인덱스로 저장하며, 로드/저장/삭제 후 비운다(인덱스가 바뀜).
  const [selected, setSelected] = React.useState<Set<number>>(new Set());
  const [bulkOpen, setBulkOpen] = React.useState(false);
  const [subOpen, setSubOpen] = React.useState(false);
  const [subURL, setSubURL] = React.useState("");
  const [subLoading, setSubLoading] = React.useState(false);
  const [subResult, setSubResult] = React.useState<ProxyPoolSubscription | null>(null);
  // 출구 그룹: Clash MATCH가 향할 proxy-group(빈 값 = 기본적으로 첫 번째 그룹).
  const [outbound, setOutbound] = React.useState("");
  const [singbox, setSingbox] = React.useState<SingboxStatus | null>(null);
  const [singboxBusy, setSingboxBusy] = React.useState(false);
  // 설치 소스: 공식 GitHub 파일은 제한된 네트워크에서 자주 연결되지 않으므로 「미러 URL / 서버 로컬 파일」 두 경로를 제공한다.
  const [installSrcOpen, setInstallSrcOpen] = React.useState(false);
  const [installURL, setInstallURL] = React.useState("");
  const [installSHA, setInstallSHA] = React.useState("");
  const [installPath, setInstallPath] = React.useState("");
  const [localBusy, setLocalBusy] = React.useState(false);
  const [localCandidates, setLocalCandidates] = React.useState<LocalProxyCandidate[]>([]);
  const [bulkText, setBulkText] = React.useState("");
  const [bulkMode, setBulkMode] = React.useState<"append" | "replace">("append");
  // 가져오기 전 자동 상태 확인(기본 켜짐): 연결되지 않는 행은 가져오지 않고 행마다 이유를 알려 준다.
  const [bulkVerify, setBulkVerify] = React.useState(true);
  const [bulkRejected, setBulkRejected] = React.useState<{ line: number; raw: string; reason: string }[]>([]);
  // 전체 스위치와 사용 가능 수(사용 가능 수가 0이면 작업은 직접 연결/전역 프록시로 폴백).
  const [enabled, setEnabled] = React.useState(true);
  const [usable, setUsable] = React.useState(0);

  const load = React.useCallback(() => {
    setLoading(true);
    api
      .proxyPoolGet()
      .then((r) => {
        setEntries(r.entries ?? []);
        setStrategy(r.strategy || "round_robin");
        setStrict(!!r.strict);
        setEnabled(r.enabled !== false);
        setRunning(r.running ?? []);
        setUsable(r.usable ?? (r.running ?? []).filter((x) => (x.break_remaining ?? 0) === 0).length);
        setCapturing(r.capturing);
        setCheckTarget(r.check_target ?? "");
        setHealthMinutes(r.health_minutes ?? 10);
        setLastCheck(r.last_check ?? null);
        setSelected(new Set());
      })
      .catch((e) => toast.error(tfNow("prox.i081", "로드 실패: ") + e))
      .finally(() => setLoading(false));
    api
      .proxyPoolSingboxStatus()
      .then((r) => setSingbox(r.status))
      .catch(() => {
        /* 이전 버전 백엔드에 sing-box 인터페이스가 없으면 조용히 기능을 낮춘다 */
      });
  }, []);

  React.useEffect(load, [load]);

  // 텍스트 한 덩어리(구독 URI 목록 / 직접 연결 노드)를 일괄로 가져오고 결과를 한꺼번에 알려 준다.
  const bulkImportText = async (text: string, note?: string) => {
    const res = await api.proxyPoolBulk({ text, mode: "append", verify: true });
    toast.success(
      tfNow("prox.i082", "구독 가져오기: 신규 {added}, 갱신 {updated}{note}", {
        added: res.added,
        updated: res.updated,
        note: note ? `；${note}` : "",
      }),
      { duration: 6000 },
    );
    if (res.verify_skipped) toast.warning(res.verify_skipped);
  };

  // 구독 가져오기: URI 목록은 바로 가져오고, Clash YAML은 「sing-box 시작 / 로컬 Clash / 직접 연결 노드」 세 경로를 보여 준다.
  const importSubscription = async () => {
    const url = subURL.trim();
    if (!url) {
      toast.error(tfNow("prox.i015", "구독 주소를 입력하세요"));
      return;
    }
    setSubLoading(true);
    try {
      const r = await api.proxyPoolSubscriptionFetch(url);
      setSubResult(r);
      setOutbound(r.group_names?.[0] ?? "");
      if (r.format === "clash") {
        // 「Clash 노드 관리」와 주소를 공유한다. 그쪽에서 새로 고치면 자동으로 다시 가져오므로, 사용자가
        // 두 페이지에 같은 값을 반복 입력하거나 구독이 없어 노드 페이지의 버튼이 조용히 비활성화되는 일을 막는다.
        setLocalStorageValue(CLASH_SUB_URL_KEY, url);
        toast.info(
          tfNow(
            "prox.i083",
            "Clash YAML 감지: 노드 {proxies}개, {directNodes}개 직접 사용 가능; sing-box 시작 또는 로컬 Clash 감지를 선택하세요",
            { proxies: r.proxies ?? 0, directNodes: r.direct_nodes ?? 0 },
          ),
          { duration: 8000 },
        );
        return;
      }
      if (!(r.supported?.length ?? 0)) {
        toast.error(r.note || tfNow("prox.i084", "구독에 직접 사용 가능한 http/https/socks5 노드 없음"));
        return;
      }
      await bulkImportText(r.text, r.note);
      setSubOpen(false);
      setSubURL("");
      setSubResult(null);
      load();
    } catch (e) {
      toast.error(tfNow("prox.i085", "구독 가져오기 실패: ") + String(e));
    } finally {
      setSubLoading(false);
    }
  };

  // Clash YAML에서 type=http/socks5인 노드만 가져온다(코어는 시작하지 않음).
  const importDirectNodes = async () => {
    if (!subResult?.text) {
      toast.error(tfNow("prox.i086", "이 Clash 구성에 직접 가져올 수 있는 http/socks5 노드 없음"));
      return;
    }
    try {
      await bulkImportText(subResult.text, subResult.note);
      load();
    } catch (e) {
      toast.error(tfNow("prox.i087", "직접 노드 가져오기 실패: ") + String(e));
    }
  };

  const installSingbox = async () => {
    setSingboxBusy(true);
    try {
      const r = await api.proxyPoolSingboxInstall();
      toast.success(tfNow("prox.i088", "sing-box {version} 설치됨", { version: r.install.version }), { duration: 6000 });
      const st = await api.proxyPoolSingboxStatus();
      setSingbox(st.status);
    } catch (e) {
      toast.error(tfNow("prox.i089", "sing-box 설치 실패: ") + String(e), { duration: 10000 });
    } finally {
      setSingboxBusy(false);
    }
  };

  // 미러 URL / 서버 로컬 파일에서 설치한다. 공식 GitHub 파일은 제한된 네트워크에서 60s 후 시간 초과된다.
  const installSingboxFrom = async (mode: "url" | "path") => {
    if (mode === "url" && !installSHA.trim()) {
      // 감사 B8: 원격 URL 설치에는 반드시 sha256 강제 검증이 있어야 한다(백엔드도 똑같이 강제).
      toast.error(
        tfNow(
          "prox.i090",
          "원격 URL 설치는 sha256 필수(먼저 신뢰 환경에서 패키지 해시 확보); 오프라인은 「서버 파일에서 설치」 사용",
        ),
        { duration: 10000 },
      );
      return;
    }
    setSingboxBusy(true);
    try {
      const r = await api.proxyPoolSingboxInstall(
        mode === "url" ? { url: installURL.trim(), sha256: installSHA.trim() } : { path: installPath.trim() },
      );
      toast.success(
        tfNow("prox.i034", "sing-box {version}", { version: r.install.version || tfNow("prox.i035", "설치됨") }),
        { duration: 6000 },
      );
      const st = await api.proxyPoolSingboxStatus();
      setSingbox(st.status);
    } catch (e) {
      toast.error(tfNow("prox.i089", "sing-box 설치 실패: ") + String(e), { duration: 10000 });
    } finally {
      setSingboxBusy(false);
    }
  };

  const startSingbox = async () => {
    const yaml = subResult?.clash_yaml;
    if (!yaml) {
      toast.error(tfNow("prox.i020", "먼저 Clash 구독을 가져오세요"));
      return;
    }
    setSingboxBusy(true);
    try {
      const r = await api.proxyPoolSingboxStart({
        yaml,
        use: true,
        outbound: outbound || undefined,
      });
      setSingbox(r.status);
      toast.success(
        tfNow("prox.i091", "sing-box 시작됨, mixed-port {port}{lastError}", {
          port: r.status.port,
          lastError: r.status.last_error ? `；${r.status.last_error}` : "",
        }),
        { duration: 8000 },
      );
      load();
    } catch (e) {
      toast.error(tfNow("prox.i092", "sing-box 시작 실패: ") + String(e), { duration: 10000 });
    } finally {
      setSingboxBusy(false);
    }
  };

  const stopSingbox = async () => {
    setSingboxBusy(true);
    try {
      await api.proxyPoolSingboxStop();
      toast.success(tfNow("prox.i093", "sing-box 중지됨, 해당 풀 항목 제거됨"));
      const st = await api.proxyPoolSingboxStatus();
      setSingbox(st.status);
      load();
    } catch (e) {
      toast.error(tfNow("prox.i094", "sing-box 중지 실패: ") + String(e));
    } finally {
      setSingboxBusy(false);
    }
  };

  const detectLocal = async (use = true, ports?: number[]) => {
    setLocalBusy(true);
    try {
      const r = await api.proxyPoolDetectLocal({ ports, use });
      const cands = r.candidates ?? [];
      setLocalCandidates(cands);
      const ok = cands.filter((c) => c.ok).length;
      const listening = cands.filter((c) => c.listening).length;
      if (ok === 0) {
        if (listening > 0) {
          toast.warning(
            tfNow("prox.i095", "{listening}개 포트가 리스닝 중이지만 이를 통한 외부 통신 실패; egress 노드/규칙 문제일 수 있음 — 감지 결과 참조", {
              listening: listening,
            }),
            { duration: 10000 },
          );
        } else {
          toast.warning(
            tfNow(
              "prox.i096",
              "리스닝 중인 로컬 Clash 포트 없음({length}개 탐색); Clash가 커스텀 포트면 플랫폼 sing-box를 시작하거나 포트 설정을 입력하세요",
              { length: cands.length },
            ),
            { duration: 10000 },
          );
        }
      } else {
        toast.success(
          tfNow("prox.i097", "사용 가능한 로컬 포트 {ok}개 발견{added}", {
            ok: ok,
            added: use ? tfNow("prox.i098", ", {added}개 추가됨", { added: r.added }) : "",
          }),
        );
      }
      if (use) load();
    } catch (e) {
      toast.error(tfNow("prox.i099", "로컬 프록시 감지 실패: ") + String(e));
    } finally {
      setLocalBusy(false);
    }
  };

  const save = async () => {
    // 빈 목록 저장 = 풀 전체 비우기. 반드시 사람이 확인해야 한다(페이지 상태가 오래됐을 때도 조용히 지워서는 안 됨).
    let confirmClear = false;
    if (entries.length === 0) {
      const ok = await confirm({
        title: tfNow("prox.i100", "프록시 풀을 비울까요?"),
        description: tfNow(
          "prox.i101",
          "목록이 비어 있습니다. 저장하면 풀의 모든 항목이 삭제됩니다. 기존 항목이 안 보이는 거라면 먼저 새로고침하세요.",
        ),
        confirmText: tfNow("prox.i102", "비우고 저장"),
        destructive: true,
      });
      if (!ok) return;
      confirmClear = true;
    }
    setSaving(true);
    try {
      await api.proxyPoolPut({ entries, strategy, enabled, strict, confirm_clear: confirmClear });
      toast.success(tfNow("prox.i103", "프록시 풀 저장 및 핫 적용됨"));
      load();
    } catch (e) {
      toast.error(tfNow("prox.i104", "저장 실패: ") + e);
    } finally {
      setSaving(false);
    }
  };

  // 엄격한 출구: 즉시 핫 적용. 켠 뒤에는 풀이 모두 회로 차단되면 직접 연결 대신 요청이 실패한다.
  const toggleStrict = async (v: boolean) => {
    setStrict(v);
    try {
      await api.proxyPoolPut({ entries, strategy, enabled, strict: v });
      toast.success(
        v
          ? tfNow("prox.i105", "엄격한 egress 켜짐: 프록시 불가 시 요청 실패, 직접 연결로 폴백 안 함")
          : tfNow("prox.i106", "엄격한 egress 꺼짐: 프록시 불가 시 전역 프록시/직접 연결로 폴백"),
      );
      load();
    } catch (e) {
      setStrict(!v);
      toast.error(tfNow("prox.i107", "전환 실패: ") + e);
    }
  };

  // 전체 스위치: 즉시 핫 적용(저장을 누를 필요 없음).
  const toggleEnabled = async (v: boolean) => {
    setEnabled(v);
    try {
      await api.proxyPoolPut({ entries, strategy, enabled: v, strict });
      toast.success(
        v
          ? tfNow("prox.i108", "프록시 풀 활성화됨 · 새 요청은 풀 경유")
          : tfNow("prox.i109", "프록시 풀 비활성화됨 · 전역 프록시/직접 연결로 폴백"),
      );
      load();
    } catch (e) {
      setEnabled(!v);
      toast.error(tfNow("prox.i107", "전환 실패: ") + e);
    }
  };

  const update = (i: number, patch: Partial<ProxyPoolEntry>) => {
    setEntries((prev) => prev.map((e, j) => (j === i ? { ...e, ...patch } : e)));
  };

  const failuresByURL = React.useMemo(() => {
    const m: Record<string, ProxyPoolRunning> = {};
    for (const r of running) m[r.url] = r;
    return m;
  }, [running]);

  // 무효 = 회로 차단 중(수동적 연속 실패 또는 능동 헬스 체크에서 연결 불가 판정).
  const deadURLs = React.useMemo(
    () => new Set(running.filter((r) => (r.break_remaining ?? 0) > 0).map((r) => r.url)),
    [running],
  );

  const runCheck = async (urls?: string[]) => {
    setChecking(true);
    try {
      const res = await api.proxyPoolCheck({
        urls,
        target: checkTarget || undefined,
        break_on_fail: true,
      });
      setCheckRows(res.results ?? []);
      const ok = (res.results ?? []).filter((r) => r.ok).length;
      const total = (res.results ?? []).length;
      if (total === 0) {
        toast.warning(tfNow("prox.i110", "검증할 항목 없음(풀 비어 있거나 전부 비활성)"));
      } else {
        toast.success(tfNow("prox.i111", "검증 완료: {ok}/{total} 사용 가능, 불통은 차단됨", { ok: ok, total: total }));
      }
      load();
    } catch (e) {
      toast.error(tfNow("prox.i112", "검증 실패: ") + e);
    } finally {
      setChecking(false);
    }
  };

  const doBulk = async () => {
    try {
      const res = await api.proxyPoolBulk({
        text: bulkText,
        mode: bulkMode,
        verify: bulkVerify,
      });
      const bad = res.invalid?.length ?? 0;
      const rejected = res.rejected ?? [];
      setBulkRejected(rejected);
      const parts = [
        tfNow("prox.i113", "추가 {added}", { added: res.added }),
        tfNow("prox.i114", "갱신 {updated}", { updated: res.updated }),
      ];
      if (bad) parts.push(tfNow("prox.i115", "{bad}행 무효", { bad: bad }));
      if (rejected.length)
        parts.push(tfNow("prox.i116", "{length}개 연결 불가(신규는 폐기/기존은 비활성)", { length: rejected.length }));
      if (res.verify_skipped) parts.push(tfNow("prox.i117", "생존 검사 건너뜀"));
      toast.success(tfNow("prox.i118", "가져오기 완료: {join}", { join: parts.join("、") }));
      if (res.verify_skipped) toast.warning(res.verify_skipped);
      setBulkOpen(rejected.length > 0 || bad > 0);
      if (rejected.length === 0 && bad === 0) {
        setBulkText("");
        setBulkOpen(false);
      }
      load();
    } catch (e) {
      toast.error(tfNow("prox.i119", "가져오기 실패: ") + e);
    }
  };

  // 가장 최근 검증에서 실패로 판정된 항목(백엔드가 반환한 전체 인덱스로 entries에 다시 대응).
  const failedIndexes = React.useMemo(() => {
    const s = new Set<number>();
    for (const r of checkRows) {
      if (!r.ok && r.index >= 0 && r.index < entries.length) s.add(r.index);
    }
    return s;
  }, [checkRows, entries.length]);

  const deadIndexes = React.useMemo(() => {
    const s = new Set<number>();
    entries.forEach((e, i) => {
      if (deadURLs.has(e.url)) s.add(i);
    });
    return s;
  }, [entries, deadURLs]);

  const toggleSelect = (i: number) => {
    setSelected((prev) => {
      const next = new Set(prev);
      if (next.has(i)) next.delete(i);
      else next.add(i);
      return next;
    });
  };

  const selectedURLs = React.useMemo(
    () => [...selected].map((i) => entries[i]?.url).filter((u): u is string => Boolean(u)),
    [selected, entries],
  );

  const removeSelected = () => {
    if (selected.size === 0) {
      toast.info(tfNow("prox.i120", "먼저 삭제할 항목을 선택하세요"));
      return;
    }
    setEntries((prev) => prev.filter((_, i) => !selected.has(i)));
    toast.success(tfNow("prox.i121", "{size}개 항목 제거됨, 「저장 및 핫 적용」으로 반영", { size: selected.size }));
    setSelected(new Set());
    setCheckRows([]);
  };

  const removeDead = () => {
    const doomed = new Set<number>([...deadIndexes, ...failedIndexes]);
    if (doomed.size === 0) {
      toast.info(tfNow("prox.i122", "실효 항목 없음(먼저 「일괄 검사」 실행하거나 차단 상태 대기)"));
      return;
    }
    setEntries((prev) => prev.filter((_, i) => !doomed.has(i)));
    toast.success(tfNow("prox.i123", "실효 항목 {size}개 제거됨, 「저장 및 핫 적용」으로 반영", { size: doomed.size }));
    setSelected(new Set());
    setCheckRows([]);
  };

  const localOK = localCandidates.filter((c) => c.ok).length;
  const localListening = localCandidates.filter((c) => c.listening).length;

  return (
    <div className="flex flex-1 flex-col gap-4 md:gap-6">
      <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl bg-card px-5 py-4 ring-1 ring-foreground/10 shadow-xs">
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          <h1 className="text-lg font-semibold">{tfNow("shell.egress.source.pool", "프록시 풀")}</h1>
          <div className="flex items-center gap-1.5">
            <Switch
              checked={enabled}
              onCheckedChange={toggleEnabled}
              disabled={loading}
              aria-label={tfNow("prox.i124", "프록시 풀 활성화")}
            />
            <span className="text-xs text-muted-foreground">
              {enabled ? tfNow("icept.i057", "활성") : tfNow("traffic.disabled", "중지됨")}
            </span>
          </div>
          <Badge variant={enabled && entries.length > 0 ? "default" : "secondary"}>
            {!enabled
              ? tfNow("prox.i125", "비활성 · {length}개 저장됨", { length: entries.length })
              : entries.length === 0
                ? tfNow("prox.i126", "빈 풀(직접/전역 프록시)")
                : tfNow("prox.i127", "{usable}/{length} 사용 가능", { usable: usable, length: entries.length })}
          </Badge>
          {deadURLs.size > 0 && <Badge variant="destructive">{deadURLs.size} {tfNow("prox.i196", "개 사용 불가")}</Badge>}
          {singbox && (
            <Badge
              variant={singbox.running ? "default" : "secondary"}
              title={singbox.last_error || singbox.binary || tfNow("prox.i128", "sing-box 미설치")}
            >
              sing-box{" "}
              {singbox.running
                ? `:${singbox.port}`
                : singbox.installed
                  ? tfNow("prox.i035", "설치됨")
                  : tfNow("prox.i040", "미설치")}
            </Badge>
          )}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Button variant="outline" size="sm" onClick={() => void detectLocal(true)} disabled={localBusy}>
            <WifiIcon className="mr-1 size-4" />
            {localBusy ? tfNow("sync.i013", "확인 중…") : tfNow("prox.i129", "로컬 프록시 감지")}
          </Button>
          {singbox?.running && (
            <Button variant="outline" size="sm" onClick={() => void stopSingbox()} disabled={singboxBusy}>
              <SquareIcon className="mr-1 size-4" />
              {tfNow("prox.i197", "sing-box 중지")}
            </Button>
          )}
          <Dialog open={subOpen} onOpenChange={setSubOpen}>
            <DialogTrigger asChild>
              <Button variant="outline" size="sm">
                <RefreshCwIcon className="mr-1 size-4" />
                {tfNow("prox.i198", "구독 가져오기")}
              </Button>
            </DialogTrigger>
            <DialogContent className="max-h-[85vh] overflow-y-auto sm:max-w-xl">
              <DialogHeader>
                <DialogTitle>{tfNow("prox.i130", "구독에서 가져오기")}</DialogTitle>
                <DialogDescription>
                  {tfNow("prox.i199", "URI 목록 및 Clash/sing-box YAML을 지원합니다. YAML에서는 http/socks5 노드를 풀에 직접 추가할 수 있습니다. vmess/ss/trojan/vless는 \"sing-box 시작 및 연결\"을 쓰거나 로컬 Clash 포트를 재사용하세요. 구독 주소는 사설망/루프백 여부를 검증합니다(SSRF 방지).")}
                </DialogDescription>
              </DialogHeader>
              <div className="space-y-2">
                <Label>{tfNow("prox.i131", "구독 주소")}</Label>
                <Input
                  value={subURL}
                  onChange={(e) => setSubURL(e.target.value)}
                  placeholder="https://example.com/api/v1/client/subscribe?token=..."
                  className="font-mono text-xs"
                />
              </div>
              {subResult && (
                <div className="space-y-2 rounded-md border p-3 text-xs">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <Badge variant={subResult.format === "clash" ? "default" : "secondary"}>
                      {subResult.format === "clash" ? "Clash YAML" : tfNow("prox.i132", "URI 목록")}
                    </Badge>
                    {typeof subResult.proxies === "number" && (
                      <Badge variant="secondary">{tfNow("prox.i070", "노드")} {subResult.proxies}</Badge>
                    )}
                    <Badge variant="secondary">
                      {tfNow("prox.i200", "바로 사용 가능")} {subResult.direct_nodes ?? subResult.supported?.length ?? 0}
                    </Badge>
                    {subResult.unsupported > 0 && <Badge variant="secondary">{tfNow("prox.i201", "커널 필요")} {subResult.unsupported}</Badge>}
                    {subResult.invalid > 0 && <Badge variant="destructive">{tfNow("prox.i202", "무효")} {subResult.invalid}</Badge>}
                    {(subResult.ignored ?? 0) > 0 && <Badge variant="outline">{tfNow("prox.i179", "무시됨")} {subResult.ignored}</Badge>}
                  </div>
                  {subResult.note && <p className="break-words text-muted-foreground">{subResult.note}</p>}
                  {!!subResult.local_ports?.length && (
                    <p>
                      {tfNow("prox.i203", "YAML 포트:")}
                      <span className="ml-1 font-mono">{subResult.local_ports.join(", ")}</span>
                    </p>
                  )}
                  {subResult.format === "clash" && !!subResult.group_names?.length && (
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="text-muted-foreground">{tfNow("prox.i133", "egress 그룹")}</span>
                      <Select value={outbound || subResult.group_names[0]} onValueChange={setOutbound}>
                        <SelectTrigger className="h-7 w-48 text-xs">
                          <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                          {subResult.group_names.map((g) => (
                            <SelectItem key={g} value={g}>
                              {g}
                            </SelectItem>
                          ))}
                        </SelectContent>
                      </Select>
                      <span className="text-[11px] text-muted-foreground">
                        {tfNow("prox.i172", "시작 후 규칙은 MATCH,<egress 그룹>")}
                      </span>
                    </div>
                  )}
                  {subResult.format === "clash" && (
                    <div className="flex flex-wrap gap-2 pt-1">
                      <Button size="sm" onClick={() => void startSingbox()} disabled={singboxBusy}>
                        <PlayIcon className="mr-1 size-4" />
                        {tfNow("prox.i204", "sing-box 시작 및 연결")}
                      </Button>
                      <Button size="sm" variant="outline" onClick={() => void installSingbox()} disabled={singboxBusy}>
                        <DownloadIcon className="mr-1 size-4" />
                        {tfNow("prox.i176", "sing-box 설치")}
                      </Button>
                      <Button
                        size="sm"
                        variant="outline"
                        onClick={() => void detectLocal(true, subResult.local_ports)}
                        disabled={localBusy}
                      >
                        <WifiIcon className="mr-1 size-4" />
                        {tfNow("prox.i205", "기본 Clash 포트 사용")}
                      </Button>
                      {(subResult.direct_nodes ?? 0) > 0 && (
                        <Button size="sm" variant="outline" onClick={() => void importDirectNodes()}>
                          <PlusIcon className="mr-1 size-4" />
                          {tfNow("prox.i206", "직접 연결된 노드만 가져오기")}
                        </Button>
                      )}
                    </div>
                  )}
                  {subResult.format === "clash" && (
                    <div className="space-y-2 pt-1">
                      <p className="text-[11px] text-muted-foreground">
                        {tfNow("prox.i207", "\"sing-box 설치\"는 가속화된 이미지에 우선순위를 부여하고(GitHub 공식 SHA-256 확인) 실패할 경우 자동으로 공식 소스로 돌아갑니다. 아래 설치 소스를 사용할 수도 있습니다.")}
                      </p>
                      <Button
                        size="sm"
                        variant="ghost"
                        className="h-7 px-2 text-xs"
                        onClick={() => setInstallSrcOpen((v) => !v)}
                      >
                        {installSrcOpen
                          ? tfNow("prox.i134", "설치 소스 접기")
                          : tfNow("prox.i135", "GitHub 접속 불가? 설치 소스 전환(미러 / 오프라인)")}
                      </Button>
                      {installSrcOpen && (
                        <div className="space-y-2 rounded border p-2">
                          <p className="break-words text-muted-foreground">
                            {tfNow("prox.i208", "공식 GitHub 자산은 제한된 네트워크에서 시간 초과됩니다. 인트라넷 이미지 주소(.gz/.zip/bare 바이너리)를 입력하거나, 설치 패키지를 먼저 서버에 복사한 후 로컬 파일에 따라 설치할 수 있습니다.")}
                          </p>
                          <Input
                            value={installURL}
                            onChange={(e) => setInstallURL(e.target.value)}
                            placeholder={tfNow("prox.i136", "https://내부망미러/sing-box-linux-amd64-vX.Y.Z.gz")}
                            className="h-8 font-mono text-[11px]"
                          />
                          <Input
                            value={installSHA}
                            onChange={(e) => setInstallSHA(e.target.value)}
                            placeholder={tfNow("prox.i137", "sha256(URL 설치 필수, 64자리 16진수)")}
                            className="h-8 font-mono text-[11px]"
                          />
                          <Button
                            size="sm"
                            variant="outline"
                            onClick={() => void installSingboxFrom("url")}
                            disabled={singboxBusy || !installURL.trim()}
                          >
                            {tfNow("prox.i209", "URL에서 설치")}
                          </Button>
                          <div className="border-t pt-2">
                            <Input
                              value={installPath}
                              onChange={(e) => setInstallPath(e.target.value)}
                              placeholder={tfNow("prox.i138", "서버 로컬 경로, 예: /tmp/sing-box-linux-amd64-vX.Y.Z.gz")}
                              className="h-8 font-mono text-[11px]"
                            />
                            <Button
                              size="sm"
                              variant="outline"
                              className="mt-2"
                              onClick={() => void installSingboxFrom("path")}
                              disabled={singboxBusy || !installPath.trim()}
                            >
                              {tfNow("prox.i210", "서버 파일에서 설치")}
                            </Button>
                          </div>
                        </div>
                      )}
                    </div>
                  )}
                  {localCandidates.length > 0 && (
                    <div className="max-h-32 overflow-y-auto rounded border p-2 font-mono text-[11px]">
                      {localCandidates.map((c) => (
                        <div key={c.url} className={c.ok ? "text-emerald-600" : "text-muted-foreground"}>
                          {c.ok ? "✓" : "×"} {c.url}
                          {c.ok
                            ? ` · ${c.latency_ms}ms${c.exit_ip ? ` · ${c.exit_ip}` : ""}`
                            : tfNow("prox.i139", " · {error}", { error: c.error ?? tfNow("he.i048", "사용 불가") })}
                        </div>
                      ))}
                    </div>
                  )}
                </div>
              )}
              <DialogFooter>
                <Button variant="outline" onClick={() => setSubOpen(false)}>
                  {tfNow("common.cancel", "취소")}
                </Button>
                <Button onClick={() => void importSubscription()} disabled={subLoading}>
                  {subLoading ? tfNow("prox.i045", "가져오는 중…") : tfNow("prox.i047", "구독 가져오기")}
                </Button>
              </DialogFooter>
            </DialogContent>
          </Dialog>
          <Dialog open={bulkOpen} onOpenChange={setBulkOpen}>
            <DialogTrigger asChild>
              <Button variant="outline" size="sm">
                <ClipboardPasteIcon className="mr-1 size-4" />
                {tfNow("prox.i211", "일괄 가져오기")}
              </Button>
            </DialogTrigger>
            <DialogContent className="sm:max-w-2xl">
              <DialogHeader>
                <DialogTitle>{tfNow("prox.i140", "프록시 일괄 가져오기")}</DialogTitle>
                <DialogDescription>
                  {tfNow("prox.i212", "한 줄에 하나씩. 자동인식")} <code>1.2.3.4:8080</code>、<code>http://…</code>、<code>socks5://user:pass@…</code>
                  、<code>1.2.3.4:8080:user:pass</code>；<code>#</code> {tfNow("prox.i213", "그것은 메모로 시작됩니다.")}
                  <code>{tfNow("prox.i141", "이름 | 주소")}</code> {tfNow("prox.i214", "이름을 지정할 수 있습니다. 프로토콜을 생략하고 http로 처리합니다.")}
                </DialogDescription>
              </DialogHeader>
              <Textarea
                value={bulkText}
                onChange={(e) => setBulkText(e.target.value)}
                rows={12}
                className="font-mono text-xs"
                placeholder={tfNow(
                  "prox.i142",
                  "# 이름 | 주소\nHK-01 | 1.2.3.4:8080\nsocks5://user:pass@5.6.7.8:1080\n10.0.0.1:3128:user:pass",
                )}
              />
              <div className="flex flex-wrap items-center gap-4">
                <div className="flex items-center gap-3">
                  <Label className="text-xs">{tfNow("prox.i143", "가져오기 방식")}</Label>
                  <Select value={bulkMode} onValueChange={(v) => setBulkMode(v as "append" | "replace")}>
                    <SelectTrigger className="w-40">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="append">{tfNow("prox.i144", "기존 목록에 추가")}</SelectItem>
                      <SelectItem value="replace">{tfNow("prox.i145", "전체 목록 교체")}</SelectItem>
                    </SelectContent>
                  </Select>
                </div>
                <div className="flex items-center gap-2">
                  <Switch id="bulk-verify" checked={bulkVerify} onCheckedChange={setBulkVerify} />
                  <Label htmlFor="bulk-verify" className="text-xs font-normal">
                    {tfNow("prox.i215", "가져오기 전에 연결을 확인하세요(연결되지 않은 경우 가져오지 마세요).")}
                  </Label>
                </div>
              </div>
              {bulkRejected.length > 0 && (
                <div className="max-h-40 overflow-y-auto rounded-md border p-2 text-xs">
                  <p className="mb-1 font-medium text-destructive">{tfNow("prox.i216", "다음")} {bulkRejected.length} {tfNow("prox.i217", "연결에 연결할 수 없어 삭제되었습니다.")}</p>
                  <ul className="space-y-0.5 font-mono">
                    {bulkRejected.slice(0, 50).map((r) => (
                      <li key={`${r.line}-${r.raw}`} className="truncate text-muted-foreground">
                        {tfNow("shell.i287", "{n}번째 줄", { n: r.line })} {r.raw} — {r.reason}
                      </li>
                    ))}
                  </ul>
                </div>
              )}
              <DialogFooter>
                <Button variant="outline" size="sm" onClick={() => setBulkOpen(false)}>
                  {tfNow("common.cancel", "취소")}
                </Button>
                <Button size="sm" onClick={doBulk} disabled={!bulkText.trim()}>
                  {tfNow("settings.i071", "가져오기")}
                </Button>
              </DialogFooter>
            </DialogContent>
          </Dialog>

          <Button variant="outline" size="sm" onClick={load} disabled={loading}>
            <RefreshCwIcon className={"mr-1 size-4" + (loading ? " animate-spin" : "")} />
            {tfNow("common.refresh", "새로 고침")}
          </Button>
          <Button size="sm" onClick={save} disabled={saving}>
            <SaveIcon className="mr-1 size-4" />
            {tfNow("prox.i219", "저장 및 핫 적용")}
          </Button>
        </div>
      </div>

      {localCandidates.length > 0 && (
        <Alert variant={localOK > 0 ? "default" : "destructive"}>
          <AlertTitle>{tfNow("prox.i146", "로컬 프록시 감지 결과")}</AlertTitle>
          <AlertDescription>
            <p>
              {localOK > 0
                ? tfNow("prox.i147", "사용 가능한 포트 {localok}개 발견{localok2}.", {
                    localok: localOK,
                    localok2:
                      localListening > localOK
                        ? tfNow("prox.i148", "; {localok}개 포트는 리스닝 중이나 외부 통신 실패", {
                            localok: localListening - localOK,
                          })
                        : "",
                  })
                : localListening > 0
                  ? tfNow(
                      "prox.i149",
                      "{locallistening}개 포트가 리스닝 중이지만 외부 통신 실패: Clash 재시작 대신 egress 노드/규칙을 확인하세요.",
                      { locallistening: localListening },
                    )
                  : tfNow(
                      "prox.i150",
                      "리스닝 포트 없음(총 {length}개 탐색). Clash가 커스텀 포트면 플랫폼 sing-box를 시작하거나 설정에 포트를 적으세요.",
                      { length: localCandidates.length },
                    )}
            </p>
            <div className="mt-2 max-h-32 overflow-y-auto rounded border p-2 font-mono text-[11px]">
              {localCandidates.map((c) => (
                <div key={c.url} className={c.ok ? "text-emerald-600" : "text-muted-foreground"}>
                  {c.ok ? "✓" : c.listening ? "!" : "×"} {c.url}
                  {c.source === "sing-box-managed" ? tfNow("prox.i151", " · 플랫폼 커널") : ""}
                  {c.ok
                    ? ` · ${c.latency_ms}ms${c.exit_ip ? ` · ${c.exit_ip}` : ""}`
                    : tfNow("prox.i152", " · {listening}", {
                        listening:
                          c.error ?? (c.listening ? tfNow("prox.i153", "외부 통신 실패") : tfNow("he.i048", "사용 불가")),
                      })}
                </div>
              ))}
            </div>
            <Button variant="ghost" size="sm" className="mt-1" onClick={() => setLocalCandidates([])}>
              {tfNow("common.collapse", "접기")}
            </Button>
          </AlertDescription>
        </Alert>
      )}

      <p className="text-xs text-muted-foreground">
        {!enabled
          ? tfNow("prox.i154", "프록시 풀 비활성: Agent 트래픽은 전역 egress 프록시 또는 직접 연결로 폴백.")
          : capturing
            ? tfNow("prox.i155", "프록시 풀 활성: Agent 트래픽이 기록된 프록시를 정책에 따라 로테이션하며 전량 기록.")
            : tfNow(
                "prox.i156",
                "프록시 풀 활성: 캡처 꺼짐 시 Bash/WebFetch에 HTTP_PROXY를 직접 주입; 각 worker는 시작 시 egress를 고정(트래픽 기록 없음).",
              )}
      </p>
      {enabled && entries.length > 0 && usable === 0 && (
        <p className="text-sm text-destructive">
          {strict
            ? tfNow(
                "prox.i157",
                "현재 사용 가능 egress 0개: 엄격한 egress가 켜져 대상 요청이 바로 실패합니다(직접 연결 폴백 없음). 재검증 또는 프록시 교체하세요.",
              )
            : tfNow(
                "prox.i158",
                "현재 사용 가능 egress 0개: 작업이 직접/전역 프록시로 폴백합니다(실제 IP 노출). 재검증 또는 교체 후 활성화하세요.",
              )}
        </p>
      )}

      <Card>
        <CardHeader className="pb-2">
          <CardTitle className="text-sm font-medium">{tfNow("prox.i159", "로테이션 정책")}</CardTitle>
        </CardHeader>
        <CardContent className="flex flex-wrap items-center gap-3">
          <Select value={strategy} onValueChange={setStrategy}>
            <SelectTrigger className="w-72">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="round_robin">{tfNow("tasks.i146", "로테이션(가중치)")}</SelectItem>
              <SelectItem value="sticky_host">{tfNow("tasks.i147", "대상 고정(같은 대상은 같은 egress)")}</SelectItem>
              <SelectItem value="sticky_host_random">{tfNow("prox.i160", "대상별 고정(첫 회는 랜덤)")}</SelectItem>
              <SelectItem value="random">{tfNow("tasks.i149", "랜덤")}</SelectItem>
            </SelectContent>
          </Select>
          <p className="text-xs text-muted-foreground">
            {tfNow("prox.i220", "5회 연속 손실 시 10분간 자동 차단됩니다. 풀이 비어 있지 않으면 \"전역 종료 프록시\"보다 우선순위를 갖습니다. \"처음 무작위\" = 동일한 대상이 처음으로 출구를 무작위로 선택하고 수정합니다. 종료는 실패 후 자동으로 변경됩니다.")}
          </p>
          <label className="flex w-full items-center gap-2 text-xs">
            <input
              type="checkbox"
              className="size-4"
              checked={strict}
              onChange={(e) => void toggleStrict(e.target.checked)}
            />
            {tfNow("prox.i221", "엄격한 송신: 프록시가 구성되었지만 사용할 수 없는 경우 직접 연결로 폴백하는 대신 대상 요청이 실패합니다(실제 IP 노출 방지).")}
          </label>
        </CardContent>
      </Card>

      <Card>
        <CardHeader className="pb-2">
          <CardTitle className="text-sm font-medium">{tfNow("prox.i161", "상태 확인 및 검증")}</CardTitle>
        </CardHeader>
        <CardContent className="space-y-3">
          <div className="flex flex-wrap items-end gap-3">
            <div className="grid gap-1.5">
              <Label htmlFor="check-target" className="text-xs">
                {tfNow("prox.i222", "감지 주소")}
              </Label>
              <Input
                id="check-target"
                className="w-72"
                value={checkTarget}
                onChange={(e) => setCheckTarget(e.target.value)}
                placeholder="https://api.ipify.org?format=json"
              />
            </div>
            <div className="grid gap-1.5">
              <Label htmlFor="health-min" className="text-xs">
                {tfNow("prox.i223", "자동 확인 간격(분, 0=해제)")}
              </Label>
              <Input
                id="health-min"
                type="number"
                min={0}
                className="w-32"
                value={healthMinutes}
                onChange={(e) => setHealthMinutes(Math.max(0, Number(e.target.value) || 0))}
              />
            </div>
            <Button variant="outline" size="sm" onClick={() => runCheck()} disabled={checking}>
              <FlaskConicalIcon className={"mr-1 size-4" + (checking ? " animate-pulse" : "")} />
              {tfNow("prox.i224", "모두 확인")}
            </Button>
            {deadURLs.size > 0 && (
              <Button variant="outline" size="sm" onClick={removeDead}>
                <Trash2Icon className="mr-1 size-4" />
                {tfNow("prox.i225", "잘못된 항목 제거")}
              </Button>
            )}
          </div>
          {lastCheck && (
            <p className="text-xs text-muted-foreground">
              {tfNow("prox.i226", "마지막 확인:")}{new Date(lastCheck.at).toLocaleString()} · {lastCheck.ok_count}/{lastCheck.count} {tfNow("he.available", "사용 가능")}
              {lastCheck.auto ? tfNow("prox.i162", "(자동 순찰)") : ""} {tfNow("prox.i227", "· 탐지")} {lastCheck.target}
            </p>
          )}
          {checkRows.length > 0 && (
            <div className="overflow-x-hidden rounded-md border">
              <table className="w-full table-fixed text-sm">
                <thead>
                  <tr className="border-b text-left text-muted-foreground">
                    <th className="py-2 pr-4 font-medium">{tfNow("tasks.i192", "egress")}</th>
                    <th className="py-2 pr-4 font-medium">{tfNow("prox.i163", "결과")}</th>
                    <th className="py-2 pr-4 font-medium">{tfNow("prox.i164", "소요 시간")}</th>
                    <th className="py-2 pr-4 font-medium">{tfNow("prox.i165", "egress IP")}</th>
                    <th className="py-2 pr-4 font-medium">{tfNow("ntf.i052", "오류")}</th>
                  </tr>
                </thead>
                <tbody>
                  {checkRows.map((r) => (
                    <tr key={r.index} className="border-b last:border-0">
                      <td className="py-2 pr-4 font-mono text-xs">{r.url}</td>
                      <td className="py-2 pr-4">
                        {r.ok ? (
                          <span className="inline-flex items-center gap-1 text-emerald-600 dark:text-emerald-400">
                            <CheckCircle2Icon className="size-4" /> {tfNow("he.available", "사용 가능")}
                          </span>
                        ) : (
                          <span className="inline-flex items-center gap-1 text-destructive">
                            <XCircleIcon className="size-4" /> {tfNow("he.i048", "사용 불가")}
                          </span>
                        )}
                      </td>
                      <td className="py-2 pr-4 tabular-nums">{r.latency_ms} ms</td>
                      <td className="py-2 pr-4 font-mono text-xs">{r.exit_ip ?? "—"}</td>
                      <td className="py-2 pr-4 text-destructive text-xs">{r.error ?? "—"}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </CardContent>
      </Card>

      <Card>
        <CardHeader className="pb-2 flex-row flex items-center justify-between space-y-0">
          <CardTitle className="text-sm font-medium">{tfNow("prox.i166", "업스트림 프록시")}</CardTitle>
          <div className="flex flex-wrap items-center gap-2">
            <Link href="/system/proxypool/singbox">
              <Button variant="secondary" size="sm">
                <WifiIcon className="mr-1 size-4" />
                {tfNow("prox.i037", "프록시 노드 관리")}
              </Button>
            </Link>
            <Button
              variant="outline"
              size="sm"
              onClick={() => setEntries((p) => [...p, { url: "", name: "", enabled: true, weight: 1 }])}
            >
              <PlusIcon className="mr-1 size-4" />
              {tfNow("ntf.i102", "추가")}
            </Button>
          </div>
        </CardHeader>
        <CardContent className="space-y-2">
          {entries.length > 0 && (
            <div className="flex flex-wrap items-center gap-2 rounded-md border bg-muted/30 px-2 py-1.5 text-xs">
              <span className="text-muted-foreground">{tfNow("prox.i167", "일괄:")}</span>
              <Button
                variant="ghost"
                size="sm"
                className="h-7 px-2"
                onClick={() => setSelected(new Set(entries.map((_, i) => i)))}
              >
                {tfNow("common.selectAll", "전체 선택")}
              </Button>
              <Button
                variant="ghost"
                size="sm"
                className="h-7 px-2"
                onClick={() =>
                  setSelected((prev) => {
                    const next = new Set<number>();
                    entries.forEach((_, i) => {
                      if (!prev.has(i)) next.add(i);
                    });
                    return next;
                  })
                }
              >
                {tfNow("prox.i180", "선택 반전")}
              </Button>
              <Button
                variant="ghost"
                size="sm"
                className="h-7 px-2"
                disabled={selected.size === 0}
                onClick={() => setSelected(new Set())}
              >
                {tfNow("traffic.i001", "비우기")}
              </Button>
              <span className="tabular-nums text-muted-foreground">{tfNow("findings.i108", "선택됨")} {selected.size}</span>
              <span className="mx-1 h-4 w-px bg-border" />
              <Button
                variant="outline"
                size="sm"
                className="h-7"
                disabled={selected.size === 0 || checking}
                onClick={() => void runCheck(selectedURLs)}
              >
                <FlaskConicalIcon className={"mr-1 size-3.5" + (checking ? " animate-pulse" : "")} />
                {tfNow("prox.i228", "선택됨 확인")}
              </Button>
              <Button
                variant="outline"
                size="sm"
                className="h-7"
                disabled={selected.size === 0}
                onClick={removeSelected}
              >
                <Trash2Icon className="mr-1 size-3.5" />
                {tfNow("prox.i229", "선택 항목 제거")}
              </Button>
              <Button
                variant="outline"
                size="sm"
                className="h-7"
                disabled={deadIndexes.size + failedIndexes.size === 0}
                onClick={removeDead}
              >
                <AlertTriangleIcon className="mr-1 size-3.5" />
                {tfNow("prox.i230", "잘못된 삭제(")}{new Set([...deadIndexes, ...failedIndexes]).size}）
              </Button>
            </div>
          )}
          {entries.length === 0 && (
            <p className="py-3 text-sm text-muted-foreground">
              {tfNow("prox.i231", "아직 항목이 없습니다. 전체 프록시 목록을 한 번에 붙여넣으려면 \"일괄 가져오기\"를 사용하고, 하나씩 입력하려면 \"추가\"를 클릭하세요(http/https/socks5, user:pass 지원).")}
            </p>
          )}
          {entries.map((e, i) => {
            const live = failuresByURL[e.url];
            const dead = deadURLs.has(e.url);
            return (
              <div
                key={i}
                className={
                  "flex flex-wrap items-center gap-2 rounded-md px-1 py-0.5" +
                  (selected.has(i) ? " bg-primary/5 ring-1 ring-primary/20" : "")
                }
              >
                <input
                  type="checkbox"
                  aria-label={tfNow("prox.i168", "{i}번째 항목 선택", { i: i + 1 })}
                  className="size-4 shrink-0 accent-primary"
                  checked={selected.has(i)}
                  onChange={() => toggleSelect(i)}
                />
                <Input
                  className="flex-1 font-mono text-xs"
                  placeholder="socks5://user:pass@1.2.3.4:1080"
                  value={e.url}
                  onChange={(ev) => update(i, { url: ev.target.value })}
                />
                <Input
                  className="w-36"
                  placeholder={tfNow("prox.i169", "이름(선택)")}
                  value={e.name}
                  onChange={(ev) => update(i, { name: ev.target.value })}
                />
                <div className="flex items-center gap-1">
                  <span className="text-xs text-muted-foreground">{tfNow("prox.i170", "가중치")}</span>
                  <Input
                    className="w-16"
                    type="number"
                    min={1}
                    value={e.weight}
                    onChange={(ev) => update(i, { weight: Math.max(1, Number(ev.target.value) || 1) })}
                  />
                </div>
                <Switch checked={e.enabled} onCheckedChange={(v) => update(i, { enabled: v })} />
                {dead && (
                  <Badge variant="destructive" title={live?.last_fail}>
                    <AlertTriangleIcon className="mr-1 size-3" />
                    {tfNow("ag.i153", "차단")} {live?.break_remaining}s
                  </Badge>
                )}
                {!dead && live && live.failures > 0 && <Badge variant="destructive">{tfNow("prox.i232", "연패")} {live.failures}</Badge>}
                {!dead && live?.last_ok && (
                  <Badge variant="secondary" title={tfNow("prox.i171", "최근 성공 {lastOk}", { lastOk: live.last_ok })}>
                    {tfNow("he.available", "사용 가능")}
                  </Badge>
                )}
                <Button
                  variant="ghost"
                  size="icon"
                  onClick={() => {
                    setEntries((p) => p.filter((_, j) => j !== i));
                    setSelected(new Set());
                    setCheckRows([]);
                  }}
                >
                  <Trash2Icon className="size-4" />
                </Button>
              </div>
            );
          })}
        </CardContent>
      </Card>
    </div>
  );
}
