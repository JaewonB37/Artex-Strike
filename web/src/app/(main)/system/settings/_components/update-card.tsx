"use client";

import * as React from "react";

import Link from "next/link";

import {
  CheckCircle2Icon,
  DownloadIcon,
  ExternalLinkIcon,
  Loader2Icon,
  PlugZapIcon,
  RefreshCwIcon,
  RotateCcwIcon,
  TriangleAlertIcon,
} from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { useConfirm } from "@/components/ui/confirm-dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Progress } from "@/components/ui/progress";
import { api, sseUrl } from "@/lib/api";
import { withBase } from "@/lib/base-path";
import { tfNow } from "@/lib/i18n/now";
import type { UpdateCheck, UpdateProgress, UpdateProxyTestResult } from "@/lib/types";

/** 새 버전이 올라오기를 기다리는 최대 시간. 업그레이드 한 번에 프로세스가 세 번 시작된다(스테이징 → 교체 → 새 버전).
 *  매번 초 단위이므로 3분이면 느린 디스크와 Docker 컨테이너 재생성까지 충분히 감당한다. */
const RESTART_TIMEOUT_MS = 180_000;

const PROXY_SOURCE_LABEL: Record<string, string> = {
  update: tfNow("settings.i128", "업데이트 전용 프록시"),
  env: tfNow("settings.i129", "환경 변수 ARTEX_UPDATE_PROXY"),
  install: tfNow("he.proxy", "설치 프록시"),
  global: tfNow("shell.egress.source.global", "전역 프록시"),
  direct: tfNow("shell.egress.source.direct", "직접 연결"),
};

function humanSize(n?: number): string {
  if (!n || n <= 0) return "";
  const units = ["B", "KB", "MB", "GB"];
  let v = n;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return `${v.toFixed(i === 0 ? 0 : 1)} ${units[i]}`;
}

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));

/** 지난 업데이트 결과를 알기 쉽게 설명한 것. 재시작 후에도 남는 기록 덕분에 페이지에 바뀐 버전 번호만 보이지는 않는다. */
function describeLastUpdate(info: UpdateCheck): string | null {
  const last = info.last_update;
  if (!last) return null;
  const when = last.at ? new Date(last.at).toLocaleString() : "";
  const suffix = when ? `（${when}）` : "";
  if (last.status === "failed") {
    return tfNow("settings.i130", "지난 업데이트 {from} → {to} 실패: {error}{suffix}", {
      from: last.from,
      to: last.to,
      error: last.error || tfNow("he.i041", "알 수 없는 원인"),
      suffix: suffix,
    });
  }
  if (last.status === "staged" && last.to === info.current) {
    return tfNow("settings.i131", "{to}로 업데이트됨{suffix}", { to: last.to, suffix: suffix });
  }
  if (last.status === "running" || last.status === "staged") {
    return tfNow("settings.i132", "지난 {to} 업데이트 미완료(현재 {current}){suffix}", {
      to: last.to,
      current: info.current,
      suffix: suffix,
    });
  }
  return tfNow("settings.i133", "지난 업데이트: {from} → {to}{suffix}", { from: last.from, to: last.to, suffix: suffix });
}

/** /api/version(인증 필요): 서버 버전 + 내장 프런트엔드 세대. */
type ServerVersion = { version?: string; web_build?: string };
async function fetchServerVersion(): Promise<ServerVersion> {
  const r = await fetch(withBase("/api/version"), { cache: "no-store" });
  if (!r.ok) throw new Error(`HTTP ${r.status}`);
  return (await r.json()) as ServerVersion;
}

export function UpdateCard() {
  const confirm = useConfirm();
  const [info, setInfo] = React.useState<UpdateCheck | null>(null);
  const [checking, setChecking] = React.useState(true);
  const [progress, setProgress] = React.useState<UpdateProgress | null>(null);
  // progress와 분리: 스테이징이 끝나면 프로세스가 사라져 SSE가 끊기므로 이때 /api/health 폴링으로 전환해야 한다.
  const [restarting, setRestarting] = React.useState(false);
  const [busy, setBusy] = React.useState(false);
  // 업데이트 전용 프록시: 버전 조회/Release 다운로드에만 적용하며 대상 트래픽 출구와는 서로 영향이 없다.
  const [proxyInput, setProxyInput] = React.useState("");
  const [proxyCheck, setProxyCheck] = React.useState<UpdateProxyTestResult | null>(null);
  const [testingProxy, setTestingProxy] = React.useState(false);
  const [savingProxy, setSavingProxy] = React.useState(false);
  // 업데이트 미러 접두사 후보: zip 다운로드만 가속한다. SHA256SUMS는 항상 공식 출처를 쓴다(내용은 반드시 공식 검증을 통과해야 함).
  const [mirrorInput, setMirrorInput] = React.useState("");
  const [savingMirrors, setSavingMirrors] = React.useState(false);
  const proxyLoaded = React.useRef(false);
  // 새로 고친 뒤 진행 중인 업데이트에 자동으로 다시 붙는다. attached는 중복을 막고 streamRef는 SSE를 하나만 유지한다.
  const attachedRef = React.useRef(false);
  const streamRef = React.useRef<EventSource | null>(null);

  // quiet는 백엔드 캐시를 우회할지도 정한다. 페이지 진입 시 자동 확인은 캐시를 쓰고(상단 바가 방금 조회함),
  // 사용자가 '업데이트 확인'을 직접 누르면 강제로 원본을 조회한다. 아니면 방금 나온 버전이 캐시가 만료돼야 보인다.
  const check = React.useCallback((quiet = false) => {
    setChecking(true);
    api
      .checkUpdate(!quiet)
      .then((r) => {
        setInfo(r);
        // 첫 로드에서만 채워, 백그라운드 새로 고침이 사용자가 편집 중인 입력을 덮어쓰지 않게 한다.
        if (!proxyLoaded.current) {
          proxyLoaded.current = true;
          setProxyInput(r.update_proxy ?? "");
          setMirrorInput(r.update_mirrors ?? "");
        }
        if (!quiet) {
          if (r.error) toast.error(tfNow("settings.i134", "업데이트 확인 실패: {error}", { error: r.error }));
          else if (r.has_update) toast.success(tfNow("settings.i135", "새 버전 {latest} 발견", { latest: r.latest }));
          else if (r.comparable) toast.success(tfNow("settings.i136", "이미 최신 버전입니다"));
        }
      })
      .catch((e) => {
        if (!quiet) toast.error(tfNow("settings.i137", "업데이트 확인 실패: {message}", { message: (e as Error).message }));
      })
      .finally(() => setChecking(false));
  }, []);

  React.useEffect(() => {
    check(true);
  }, [check]);

  // 버전 번호가 바뀔 때까지 /api/version(인증 필요)을 폴링한다.
  //
  // 판단 기준은 "연결됐다"가 아니라 "버전이 바뀌었다"여야 한다. 교체 중에 옛 버전이 잠깐 다시 뜨는데
  // (그 실행은 artex-strike.new를 바꿔 넣고 바로 종료하는 역할만 함) 연결성만 보면 성공으로 오판한다.
  const waitForNewVersion = React.useCallback(async (baseline: { version: string; web_build: string }) => {
    setRestarting(true);
    // 두 기준선 모두 서버에서 가져와야 한다. 이 페이지 <meta>의 web_build를 기준선으로 쓰면 옛
    // 빌드에 머문 탭이 즉시 "바뀌었다"고 판정해, 실제 교체 전에 성공으로 잘못 알리고 reload한다.
    const fromVersion = baseline.version;
    const fromWebBuild = baseline.web_build;
    const deadline = Date.now() + RESTART_TIMEOUT_MS;
    while (Date.now() < deadline) {
      await sleep(2000);
      try {
        // /api/health는 신원 정보를 뺐다(공인망 핑거프린트 관리). 버전 조회는 인증이 필요한 /api/version을 쓴다.
        const r = await fetch(withBase("/api/version"), { cache: "no-store" });
        if (r.ok) {
          const j = (await r.json()) as { version?: string; web_build?: string };
          const versionChanged = !!j.version && j.version !== fromVersion;
          const webChanged = !!fromWebBuild && !!j.web_build && j.web_build !== fromWebBuild;
          if (versionChanged || webChanged) {
            toast.success(
              tfNow("settings.i138", "{version}으로 업데이트됨, 페이지 다시 로드 중", {
                version: j.version || tfNow("settings.i139", "새 빌드"),
              }),
            );
            await sleep(800);
            window.location.reload();
            return;
          }
        }
      } catch {
        // 재시작 구간에 연결되지 않는 것은 예상된 일이므로 계속 폴링한다.
      }
    }
    setRestarting(false);
    setBusy(false);
    toast.error(
      tfNow(
        "settings.i140",
        "재시작 대기 시간 초과. 이번 업데이트가 HTTPS를 켰다면 https:// 주소로 확인; 아니면 백엔드 로그 확인 또는 artex-strike이 start.sh / start.bat로 시작됐는지 확인.",
      ),
    );
  }, []);

  // 업데이트 진행 상황을 구독한다. SSE는 Next의 /api 재작성을 거치지 않는다(그 계층이 버퍼링해 이벤트가 나오지 않음).
  const openStream = React.useCallback(
    (baseline: { version: string; web_build: string }) => {
      streamRef.current?.close();
      const es = new EventSource(sseUrl("/api/update/stream"));
      streamRef.current = es;
      let settled = false;
      let watchdog = 0;
      const armWatchdog = () => {
        window.clearTimeout(watchdog);
        // 진행 상황을 받을 때마다 타이머를 다시 잰다. 큰 패키지 다운로드는 90초를 넘을 수 있지만 이벤트가 전혀 없는데
        // busy를 계속 걸어 둘 수는 없다(백엔드 크래시/SSE 400이면 버튼이 영구히 비활성화된다).
        watchdog = window.setTimeout(
          () => fail(tfNow("settings.i141", "업데이트 진행 중단: 90초 동안 진행 없음, 백엔드 로그 확인")),
          90_000,
        );
      };
      const finish = () => {
        settled = true;
        window.clearTimeout(watchdog);
        es.close();
        if (streamRef.current === es) streamRef.current = null;
      };
      const fail = (message: string) => {
        if (settled) return;
        finish();
        setBusy(false);
        setProgress(null);
        toast.error(message);
      };
      armWatchdog();
      es.onmessage = (ev) => {
        if (settled) return;
        armWatchdog();
        let p: UpdateProgress;
        try {
          p = JSON.parse(ev.data) as UpdateProgress;
        } catch {
          return;
        }
        setProgress(p);
        if (p.phase === "failed") {
          finish();
          setBusy(false);
          toast.error(tfNow("findings.i028", "업데이트 실패: {message}", { message: p.error || p.message }));
          return;
        }
        if (p.phase === "staged") {
          finish();
          void waitForNewVersion(baseline);
        }
      };
      es.onerror = () => {
        if (settled) return;
        // 프로세스가 종료되면 SSE는 반드시 끊긴다. 먼저 몇 초 기다려 서비스가 이미 새 버전으로 바뀌었는지 확인한다.
        // 바뀌었으면 성공으로 처리하고, 아니면 그때 busy를 되돌려 버튼이 영구히 비활성화되지 않게 한다.
        window.setTimeout(async () => {
          if (settled) return;
          try {
            const r = await fetch(withBase("/api/version"), { cache: "no-store" });
            if (r.ok) {
              const j = (await r.json()) as { version?: string };
              if (j.version && j.version !== baseline.version) {
                finish();
                setRestarting(true);
                toast.success(tfNow("settings.i138", "{version}으로 업데이트됨, 페이지 다시 로드 중", { version: j.version }));
                await sleep(800);
                window.location.reload();
                return;
              }
            }
          } catch {
            // 재시작 구간에 연결되지 않는 것은 예상된 일이므로 아래의 실패 복원에 맡긴다.
          }
          fail(
            tfNow("settings.i142", "업데이트 진행 연결 끊김. 서비스 재시작 중이면 나중에 새로고침해 버전 확인; 아니면 백엔드 로그 확인."),
          );
        }, 3000);
      };
      return es;
    },
    [waitForNewVersion],
  );

  // 새로 고침/탭 전환 후: check가 running을 반환하면 SSE에 자동으로 다시 붙고, staged인데 프로세스가 아직 종료되지 않았으면 바로 새 버전을 기다린다.
  React.useEffect(() => {
    const cur = info;
    if (!cur || attachedRef.current) return;
    const st = cur.update;
    if (!st) return;
    // 다른 탭/이전 세션이 시작한 업데이트에 다시 붙은 것이라 당시의 서버 기준선을 얻을 수 없다.
    // version만 비교하고 web_build는 비워 비교하지 않음을 나타내어 성공 오판을 막는다.
    const resumed = { version: cur.current, web_build: "" };
    if (st.running) {
      attachedRef.current = true;
      setBusy(true);
      setProgress(st);
      openStream(resumed);
    } else if (st.phase === "staged") {
      attachedRef.current = true;
      setBusy(true);
      setProgress(st);
      void waitForNewVersion(resumed);
    }
  }, [info, openStream, waitForNewVersion]);

  // 교체 전에 아직 온라인인 서버에서 기준선을 한 번 가져온다. version과 web_build 모두 서버 값을 쓴다.
  // 가져오지 못하면 version만 비교한다(web_build 비움 = 비교 안 함). 느려지더라도 성공으로 잘못 알리지는 않는다.
  const captureBaseline = React.useCallback(async (fallbackVersion: string) => {
    try {
      const j = await fetchServerVersion();
      return { version: j.version || fallbackVersion, web_build: j.web_build || "" };
    } catch {
      return { version: fallbackVersion, web_build: "" };
    }
  }, []);
  const doUpdate = async () => {
    if (!info) return;
    const from = info.current;
    const ok = await confirm({
      title: tfNow("settings.i143", "{latest}로 업데이트할까요?", { latest: info.latest }),
      description:
        tfNow("settings.i144", "업데이트는 프로그램을 재시작하며 실행 중인 작업이 중단됩니다.") +
        (info.mode === "docker"
          ? tfNow(
              "settings.i145",
              "\n\n컨테이너 내 업데이트는 프로그램만 교체하고 이미지 내 playwright / nmap 등 툴체인은 갱신되지 않습니다. 새 버전이 새 도구를 필요로 하면 docker compose pull을 사용하세요.",
            )
          : ""),
      confirmText: tfNow("settings.i146", "업데이트 및 재시작"),
      destructive: true,
      wide: true,
    });
    if (!ok) return;
    const baseline = await captureBaseline(from);

    setBusy(true);
    setProgress({ phase: "downloading", percent: 0, message: tfNow("settings.i147", "준비 중…") });
    const es = openStream(baseline);
    api.applyUpdate().catch((e) => {
      es.close();
      if (streamRef.current === es) streamRef.current = null;
      setBusy(false);
      setProgress(null);
      const message = (e as Error).message || "";
      // 새로 고치기 직전에 다른 업데이트가 막 시작된 경우: 409만 띄우지 않고 그 진행 상황에 다시 붙는다.
      if (message.includes(tfNow("settings.i148", "업데이트가 이미 있습니다"))) {
        toast.info(tfNow("settings.i149", "업데이트가 이미 진행 중 — 진행률에 연결 중…"));
        attachedRef.current = false; // effect가 다시 붙도록 허용한다(이전에 스트림이 끊겨 포기했을 수 있음)
        check(true); // check를 조용히 새로 고치면 위의 effect가 SSE를 자동으로 구독한다
        return;
      }
      toast.error(tfNow("settings.i150", "업데이트 시작 실패: {message}", { message: message }));
    });
  };

  const doRollback = async () => {
    if (!info) return;
    const ok = await confirm({
      title: tfNow("settings.i151", "이전 버전으로 롤백할까요?"),
      description: tfNow(
        "settings.i152",
        "프로그램이 재시작되며 실행 중인 작업이 중단됩니다.\nDB 스키마는 롤백되지 않아 구버전이 신버전이 쓴 데이터를 인식 못할 수 있습니다.",
      ),
      confirmText: tfNow("settings.i153", "롤백 및 재시작"),
      destructive: true,
    });
    if (!ok) return;
    const baseline = await captureBaseline(info.current);
    setBusy(true);
    api
      .rollbackUpdate()
      .then(() => {
        toast.success(tfNow("settings.i154", "이전 버전으로 전환됨, 재시작 중…"));
        void waitForNewVersion(baseline);
      })
      .catch((e) => {
        setBusy(false);
        toast.error(tfNow("settings.i155", "롤백 실패: {message}", { message: (e as Error).message }));
      });
  };

  const testUpdateProxy = () => {
    setTestingProxy(true);
    setProxyCheck(null);
    api
      .testUpdateProxy(proxyInput.trim())
      .then(setProxyCheck)
      .catch((e) => toast.error(tfNow("ntf.i063", "테스트 실패: {message}", { message: (e as Error).message })))
      .finally(() => setTestingProxy(false));
  };

  const saveUpdateProxy = () => {
    setSavingProxy(true);
    api
      .setSettings({ update_proxy: proxyInput.trim() })
      .then(() => {
        setProxyInput(proxyInput.trim());
        toast.success(tfNow("settings.i156", "업데이트 프록시 저장됨, 업데이트 경로 검증 중…"));
        // 원본 강제 조회: 새 프록시에서의 버전 정보도 바로 갱신한다(실패는 카드에 표시됨).
        check(false);
      })
      .catch((e) => toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message })))
      .finally(() => setSavingProxy(false));
  };

  const saveUpdateMirrors = () => {
    setSavingMirrors(true);
    api
      .setSettings({ update_mirrors: mirrorInput.trim() })
      .then(() => {
        toast.success(
          tfNow("settings.i157", "미러 후보 저장됨. 큰 파일은 정상 미러 우선, SHA256SUMS는 공식 소스로 검증."),
        );
        check(false);
      })
      .catch((e) => toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message })))
      .finally(() => setSavingMirrors(false));
  };

  const phase = progress?.phase;
  const showProgress = busy || restarting;
  // 실패는 이번 세션의 SSE(progress)에서 올 수도, 새로 고친 뒤의 check(info.update)에서 올 수도 있다.
  const failedProgress =
    !busy && !restarting
      ? progress?.phase === "failed"
        ? progress
        : info?.update?.phase === "failed"
          ? info.update
          : null
      : null;
  // 실제 백분율을 얻을 수 있는 것은 다운로드 단계뿐이다(Content-Length로 계산). 검증/압축 해제/재시작 대기는 모두
  // 걸리는 시간을 알 수 없는 단계라 진행률 바를 꽉 채우고 맥박 애니메이션으로 "작업 중이지만 얼마나 걸릴지 모름"을 나타낸다.
  const downloading = !restarting && phase === "downloading";
  const pct = downloading ? Math.max(progress?.percent ?? 0, 0) : 100;
  const lastLine = info ? describeLastUpdate(info) : null;

  return (
    // 설정 페이지는 다단 메이슨리 레이아웃이라 카드가 직접 행 간격을 맡고 단 사이에서 잘리지 않게 한다(page.tsx의 주석 참고).
    <Card className="mb-4 break-inside-avoid md:mb-6">
      <CardHeader>
        <CardTitle className="flex items-center gap-2 text-base">
          <DownloadIcon className="size-4" />
          {tfNow("settings.i512", "버전 및 업데이트")}
        </CardTitle>
        <CardDescription>
          {tfNow("settings.i158", "GitHub에서 새 버전 확인 및 설치. 업데이트는 프로그램을 재시작하며 실행 중인 작업이 중단됩니다.")}
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-4">
        {/* 업데이트 전용 프록시: 버전 조회/Release 다운로드에만 영향을 주며 대상 트래픽/도구 설치와는 서로 영향이 없다. */}
        <div className="flex flex-col gap-2 rounded-lg border bg-muted/30 p-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <Label htmlFor="update-proxy" className="text-sm">
              {tfNow("settings.i128", "업데이트 전용 프록시")}
            </Label>
            <div className="flex items-center gap-2">
              {proxyCheck && (
                <Badge variant={proxyCheck.ok ? "default" : "destructive"} title={proxyCheck.error || ""}>
                  {proxyCheck.ok
                    ? tfNow("he.i047", "사용 가능 {ms}", { ms: proxyCheck.latency_ms ? ` · ${proxyCheck.latency_ms}ms` : "" })
                    : tfNow("he.i048", "사용 불가")}
                </Badge>
              )}
              <span className="text-muted-foreground text-xs">
                {tfNow("settings.i331", "비우면 = 환경 변수 → 설치 프록시 → 전역 프록시 → 직접")}
              </span>
            </div>
          </div>
          <div className="flex items-center gap-2">
            <Input
              id="update-proxy"
              autoComplete="off"
              className="font-mono text-xs"
              placeholder={tfNow("settings.i159", "http://127.0.0.1:7890 또는 socks5://host:1080(비우면 폴백 체인 따름)")}
              value={proxyInput}
              disabled={!info || savingProxy}
              onChange={(e) => {
                setProxyInput(e.target.value);
                setProxyCheck(null);
              }}
            />
            <Button
              type="button"
              size="sm"
              variant="outline"
              onClick={testUpdateProxy}
              disabled={!info || testingProxy || savingProxy}
            >
              {testingProxy ? <Loader2Icon className="animate-spin" /> : <PlugZapIcon />}
              {tfNow("llm.test", "테스트")}
            </Button>
            <Button
              type="button"
              size="sm"
              variant="outline"
              onClick={saveUpdateProxy}
              disabled={!info || savingProxy || testingProxy}
            >
              {tfNow("common.save", "저장")}
            </Button>
          </div>
          {proxyCheck && !proxyCheck.ok && (
            <p className="text-destructive text-xs">{proxyCheck.error || tfNow("he.i052", "프록시 사용 불가")}</p>
          )}
          {proxyCheck?.ok && (
            <p className="text-muted-foreground text-xs">
              {tfNow("settings.i513", "GitHub 접근 가능")}
              {proxyCheck.latest ? tfNow("settings.i160", ", 최신 버전 {latest}", { latest: proxyCheck.latest }) : ""}
              {proxyCheck.latency_ms ? ` · ${proxyCheck.latency_ms}ms` : ""}
            </p>
          )}
          {info && (
            <p className="text-muted-foreground text-xs">
              {tfNow("prox.i042", "현재 적용:")}
              <span className="font-mono">
                {info.update_proxy_effective || tfNow("shell.egress.source.direct", "직접 연결")}
              </span>
              {tfNow("settings.i514", "(소스:")}
              {PROXY_SOURCE_LABEL[info.update_proxy_source || "direct"] || tfNow("shell.egress.source.direct", "직접 연결")}
              ）
            </p>
          )}
          <p className="text-muted-foreground text-xs">
            {tfNow("settings.i515", "버전 확인, 전체 패키지 다운로드 및 호스트 후속 업그레이드에만 사용됩니다. 작업의 대상 트래픽 콘센트는 변경되지 않습니다. 또한 사용 가능")}{" "}
            <code>ARTEX_UPDATE_PROXY</code> {tfNow("settings.i516", "환경 변수로 제공.")}
          </p>
        </div>

        {/* 업데이트 미러: zip 에셋 다운로드만 가속한다(약한 네트워크에서 이어받기 + 여러 후보 순환). 검증 목록은 항상 공식 출처를 쓴다. */}
        <div className="flex flex-col gap-2 rounded-lg border bg-muted/30 p-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <Label htmlFor="update-mirrors" className="text-sm">
              {tfNow("settings.i517", "미러 후보 다운로드")}
            </Label>
            <span className="text-muted-foreground text-xs">
              {tfNow("settings.i518", "비워두기 = 내장된 후보 자동 감지; 이미지 콘텐츠는 공식 SHA256 인증을 통과해야 합니다.")}
            </span>
          </div>
          <div className="flex items-center gap-2">
            <Input
              id="update-mirrors"
              autoComplete="off"
              className="font-mono text-xs"
              placeholder={tfNow("settings.i161", "https://mirror.example.com(쉼표 구분, 비워도 됨)")}
              value={mirrorInput}
              disabled={!info || savingMirrors}
              onChange={(e) => setMirrorInput(e.target.value)}
            />
            <Button
              type="button"
              size="sm"
              variant="outline"
              onClick={saveUpdateMirrors}
              disabled={!info || savingMirrors}
            >
              {tfNow("common.save", "저장")}
            </Button>
          </div>
          {info && !!info.update_mirrors_effective?.length && (
            <p className="text-muted-foreground text-xs">
              {tfNow("settings.i519", "적용 후보")} {info.update_mirrors_effective.length} {tfNow("settings.i520", "(다운로드 시 하나씩 감지되면 건강한 항목에 우선순위가 부여됩니다. 모두 실패하면 자동으로 공식 소스로 돌아갑니다.) 중단점 재개 및 재시도 기능이 내장되어 있습니다. 업그레이드가 중단된 후 \"지금 업데이트\"를 다시 클릭하면 다운로드된 바이트에서 다시 시작됩니다.")}
            </p>
          )}
          <p className="text-muted-foreground text-xs">
            {tfNow("settings.i521", "공공 복지 미러 스테이션은 수명이 짧으며 가용성을 보장할 수 없습니다. 어떤 소스를 사용하든 SHA256 확인에 실패하면 설치되지 않습니다. Docker 모드에서는 이 링크를 사용하지 않습니다(이미지 업그레이드는 작성으로 가져옵니다).")}
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2 text-sm">
          <span className="text-muted-foreground">{tfNow("settings.i162", "현재 버전")}</span>
          <Badge variant="secondary" className="font-mono">
            {info?.current ?? "…"}
          </Badge>
          {info && (
            <>
              <Badge variant="outline" className="font-mono">
                {info.os}/{info.arch}
              </Badge>
              <Badge variant="outline">{info.mode === "docker" ? "Docker" : tfNow("settings.i163", "독립 프로그램")}</Badge>
            </>
          )}
          {info?.latest && (
            <>
              <span className="text-muted-foreground">{tfNow("settings.i164", "최신 버전")}</span>
              <Badge variant={info.has_update ? "default" : "secondary"} className="font-mono">
                {info.latest}
              </Badge>
            </>
          )}
          {info?.html_url && (
            <a
              href={info.html_url}
              target="_blank"
              rel="noreferrer"
              className="inline-flex items-center gap-1 text-muted-foreground text-xs underline-offset-4 hover:underline"
            >
              {tfNow("settings.i522", "변경 로그")} <ExternalLinkIcon className="size-3" />
            </a>
          )}
        </div>

        {info?.boot_notice && (
          <p className="flex items-start gap-2 rounded-md border border-warning/40 bg-warning/10 p-2 text-warning text-xs">
            <TriangleAlertIcon className="mt-0.5 size-3.5 shrink-0" />
            {info.boot_notice}
          </p>
        )}

        {info?.error && (
          <p className="flex items-start gap-2 rounded-md border border-destructive/40 bg-destructive/10 p-2 text-destructive text-xs">
            <TriangleAlertIcon className="mt-0.5 size-3.5 shrink-0" />
            {tfNow("settings.i523", "업데이트 확인 실패:")}{info.error}
          </p>
        )}

        {/* 지난 업데이트 결과(재시작 후에도 유지): 성공/실패/미완료 모두 새로 고친 뒤 볼 수 있다. */}
        {lastLine && (
          <p
            className={
              info?.last_update?.status === "failed"
                ? "flex items-start gap-2 rounded-md border border-destructive/40 bg-destructive/10 p-2 text-destructive text-xs"
                : "flex items-start gap-2 text-muted-foreground text-xs"
            }
          >
            {info?.last_update?.status === "failed" ? (
              <TriangleAlertIcon className="mt-0.5 size-3.5 shrink-0" />
            ) : (
              <CheckCircle2Icon className="mt-0.5 size-3.5 shrink-0 text-emerald-600" />
            )}
            {lastLine}
          </p>
        )}

        <p className="text-muted-foreground text-xs">
          {tfNow("settings.i524", "업데이트 확인 및 다운로드는 \"")}
          <Link href="/system/hostenv#install-proxy-settings" className="underline underline-offset-4">
            {tfNow("settings.i525", "호스팅 환경 → 설치대행")}
          </Link>
          {tfNow("settings.i526", "\" (또는")} <code>ARTEX_INSTALL_PROXY</code> {tfNow("settings.i527", "공급). 글로벌 에이전트는 설치된 에이전트가 구성되지 않은 경우에 사용되며, 둘 다 구성되지 않은 경우에는 직접 연결됩니다.")}
          {info?.mode === "docker" &&
            tfNow(
              "settings.i165",
              "Docker 브리지 네트워크에서 127.0.0.1은 컨테이너 자신을 가리킵니다. 프록시가 호스트에 있으면 컨테이너가 접근 가능한 주소를 입력하세요.",
            )}
        </p>

        {info && !info.comparable && info.reason && <p className="text-muted-foreground text-xs">{info.reason}</p>}

        {info?.has_update && info.asset_available === false && (
          <p className="flex items-start gap-2 rounded-md border border-destructive/40 bg-destructive/10 p-2 text-destructive text-xs">
            <TriangleAlertIcon className="mt-0.5 size-3.5 shrink-0" />
            {info.latest} {tfNow("settings.i528", "은(는)")} {info.os}/{info.arch} {tfNow("settings.i529", "용 릴리스 패키지가 없습니다(")} {info.asset}{tfNow("settings.i530", "), 자동 업데이트 불가.")}
          </p>
        )}

        {info?.has_update && info.asset_available !== false && (
          <p className="text-muted-foreground text-xs">
            {tfNow("settings.i531", "다운로드:")} <span className="font-mono">{info.asset}</span>
            {info.size ? `（${humanSize(info.size)}）` : ""}{tfNow("settings.i532", ", 교체하기 전에 SHA256 및 연기 테스트를 확인하십시오. 실패하면 현재 버전이 자동으로 유지됩니다.")}
          </p>
        )}

        {info && !info.has_update && info.comparable && !info.error && (
          <p className="flex items-center gap-2 text-muted-foreground text-xs">
            <CheckCircle2Icon className="size-3.5 text-success" />
            {tfNow("settings.i533", "이미 최신 버전입니다.")}
          </p>
        )}

        {info?.mode === "docker" && info.has_update && (
          <p className="text-muted-foreground text-xs">
            {tfNow("settings.i534", "Docker 아래의 업데이트는 프로그램 자체만 교체하며, 극작가/nmap 및 이미지의 기타 도구 체인은 업데이트하지 않습니다.")}
            <span className="font-mono"> docker compose up -d </span>
            {tfNow("settings.i535", "컨테이너를 다시 빌드한 후에는 이미지와 함께 제공되는 버전이 반환됩니다. 이미지를 함께 업그레이드해야 한다면 그렇게 하세요.")}
            <span className="font-mono"> docker compose pull artex-strike &amp;&amp; docker compose up -d artex_strike</span>。
          </p>
        )}

        {showProgress && (
          <div className="space-y-1.5">
            <Progress value={pct} className={downloading ? undefined : "animate-pulse"} />
            <p className="text-muted-foreground text-xs">
              {restarting
                ? tfNow("settings.i166", "재시작하며 새 버전 적용 중(페이지 자동 새로고침)…")
                : progress?.message}
            </p>
          </div>
        )}

        {failedProgress && (
          <p className="flex items-start gap-2 rounded-md border border-destructive/40 bg-destructive/10 p-2 text-destructive text-xs">
            <TriangleAlertIcon className="mt-0.5 size-3.5 shrink-0" />
            {failedProgress.message || tfNow("settings.i167", "업데이트 실패")}
            {failedProgress.error ? `：${failedProgress.error}` : ""}
          </p>
        )}

        <div className="flex flex-wrap gap-2">
          <Button variant="outline" size="sm" onClick={() => check(false)} disabled={checking || busy || restarting}>
            <RefreshCwIcon className={checking ? "size-4 animate-spin" : "size-4"} />
            {tfNow("settings.i536", "업데이트 확인")}
          </Button>
          <Button
            size="sm"
            onClick={doUpdate}
            disabled={busy || restarting || !info?.has_update || info?.asset_available === false}
          >
            <DownloadIcon className="size-4" />
            {info?.has_update
              ? tfNow("settings.i168", "{latest}로 업데이트", { latest: info.latest })
              : tfNow("settings.i169", "지금 업데이트")}
          </Button>
          {info?.has_backup && (
            <Button variant="ghost" size="sm" onClick={doRollback} disabled={busy || restarting}>
              <RotateCcwIcon className="size-4" />
              {tfNow("settings.i537", "이전 버전으로 롤백")}
            </Button>
          )}
        </div>

        <p className="text-muted-foreground text-xs">
          {tfNow("settings.i538", "원클릭 업데이트는 데몬 스크립트에 따라 프로그램을 다시 시작합니다. 통과해주세요")} <span className="font-mono">start.sh</span>{tfNow("settings.i539", "(Windows에서는")}
          <span className="font-mono"> start.bat</span>{tfNow("settings.i540", ") ARTEX을 시작합니다. 포준본체를 직접 실행하면 프로그램 종료 후 자동으로 풀업되지 않습니다.")}
        </p>
      </CardContent>
    </Card>
  );
}
