"use client";

import * as React from "react";

import { DownloadIcon, KeyRoundIcon, Loader2Icon, RefreshCwIcon, ShieldCheckIcon, ShieldOffIcon } from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { api } from "@/lib/api";
import { auth } from "@/lib/auth";
import { tfNow } from "@/lib/i18n/now";
import type { MFAStatus } from "@/lib/types";

type SetupResult = { secret: string; otpauth_uri: string; qr_png_data_url: string };

// 2단계 인증(TOTP, issue #34). 시드/복구 코드는 서버의 data/mfa에만 있고 인터페이스 응답은
// Cache-Control: no-store다. 복구 코드 평문은 활성화/재생성할 때 그 한 번만 표시한다.
export function MFACard() {
  const [status, setStatus] = React.useState<MFAStatus | null>(null);
  const [loading, setLoading] = React.useState(true);
  const [loadError, setLoadError] = React.useState<string | null>(null);
  const [busy, setBusy] = React.useState<string | null>(null);
  const [password, setPassword] = React.useState("");
  const [code, setCode] = React.useState("");
  const [recoveryCode, setRecoveryCode] = React.useState("");
  const [useRecovery, setUseRecovery] = React.useState(false);
  const [setup, setSetup] = React.useState<SetupResult | null>(null);
  const [recoveryCodes, setRecoveryCodes] = React.useState<string[] | null>(null);

  const apply = React.useCallback((v: MFAStatus) => {
    setStatus(v);
    setLoadError(null);
  }, []);

  const load = React.useCallback(async () => {
    setLoading(true);
    try {
      apply(await api.mfaStatus());
    } catch (e) {
      setLoadError(e instanceof Error ? e.message : tfNow("settings.i009", "2단계 인증 상태 읽기 실패"));
    } finally {
      setLoading(false);
    }
  }, [apply]);

  React.useEffect(() => {
    void load();
  }, [load]);

  const factorPayload = () => {
    if (!status?.enabled) return {};
    return useRecovery ? { recovery_code: recoveryCode.trim() } : { code: code.trim() };
  };

  const haveFactor = () => {
    if (!status?.enabled) return true;
    return useRecovery ? recoveryCode.trim().length > 0 : /^\d{6}$/.test(code.trim());
  };

  const run = async (key: string, fn: () => Promise<void>) => {
    if (!password.trim()) {
      toast.error(tfNow("settings.i002", "현재 관리자 비밀번호를 입력하세요"));
      return;
    }
    if (!haveFactor()) {
      toast.error(
        useRecovery
          ? tfNow("auth.login.needRecovery", "복구 코드를 입력하세요")
          : tfNow("auth.login.needTotp", "6자리 코드를 입력하세요"),
      );
      return;
    }
    setBusy(key);
    try {
      await fn();
    } catch (e) {
      toast.error(e instanceof Error ? e.message : tfNow("settings.i010", "작업 실패"));
    } finally {
      setBusy(null);
    }
  };

  const startSetup = () =>
    run("setup", async () => {
      const r = await api.mfaSetup({ current_password: password, ...factorPayload() });
      setSetup(r);
      setRecoveryCodes(null);
      setCode("");
      setRecoveryCode("");
      toast.success(tfNow("settings.i011", "바인딩 QR 생성됨 — 인증 앱으로 스캔하세요"));
    });

  const enable = () =>
    run("enable", async () => {
      if (!setup) return;
      if (!/^\d{6}$/.test(code.trim())) {
        toast.error(tfNow("settings.i012", "인증 앱의 6자리 코드를 입력하세요"));
        return;
      }
      const r = await api.mfaEnable({ current_password: password, code: code.trim() });
      auth.setToken(r.token);
      setRecoveryCodes(r.recovery_codes);
      setSetup(null);
      setPassword("");
      setCode("");
      toast.success(tfNow("settings.i013", "2단계 인증 활성화됨 — 복구 코드를 지금 저장하세요"));
      await load();
    });

  const disable = () =>
    run("disable", async () => {
      const r = await api.mfaDisable({ current_password: password, ...factorPayload() });
      auth.setToken(r.token);
      setRecoveryCodes(null);
      setSetup(null);
      setPassword("");
      setCode("");
      setRecoveryCode("");
      toast.success(tfNow("settings.i014", "2단계 인증 비활성화됨"));
      await load();
    });

  const regenerate = () =>
    run("regenerate", async () => {
      const r = await api.mfaRegenerateRecovery({ current_password: password, ...factorPayload() });
      setRecoveryCodes(r.recovery_codes);
      setPassword("");
      setCode("");
      setRecoveryCode("");
      toast.success(tfNow("settings.i015", "새 복구 코드 생성됨 — 기존 코드는 전부 무효"));
      await load();
    });

  const downloadCodes = () => {
    if (!recoveryCodes) return;
    const blob = new Blob([recoveryCodes.join("\n") + "\n"], { type: "text/plain;charset=utf-8" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = "artex-strike-recovery-codes.txt";
    a.click();
    URL.revokeObjectURL(url);
  };

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2 text-base">
          <KeyRoundIcon className="size-4" />
          {tfNow("settings.i431", "2단계 인증(TOTP)")}
          {status ? (
            <Badge variant={status.enabled ? "default" : "secondary"}>
              {status.enabled ? tfNow("icept.i057", "활성") : tfNow("sync.i015", "비활성")}
            </Badge>
          ) : null}
        </CardTitle>
        <CardDescription>
          {tfNow("settings.i432", "활성화되면 비밀번호만으로는 로그인할 수 없습니다. 또한 인증기에서 받은 6자리 인증 코드 또는 일회성 복구 코드를 입력해야 합니다. 시드 및 복구 코드 해시는 서버 측 data/mfa(0600)에 저장되며 설정 에코 또는 진단 패키지에 들어 가지 않습니다.")}
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-4">
        {loading ? (
          <div className="flex items-center gap-2 text-muted-foreground text-sm">
            <Loader2Icon className="size-4 animate-spin" />
            {tfNow("settings.i433", "상태 읽는 중…")}
          </div>
        ) : loadError ? (
          <div className="space-y-2">
            <p className="text-destructive text-sm">{loadError}</p>
            <Button variant="outline" size="sm" onClick={() => void load()}>
              {tfNow("common.retry", "재시도")}
            </Button>
          </div>
        ) : (
          <>
            {status?.enabled ? (
              <div className="rounded-md border border-border/60 bg-muted/30 p-3 text-xs text-muted-foreground">
                {tfNow("icept.i057", "활성")}
                {status.bound_at
                  ? tfNow("settings.i016", "({tolocalestring}에 바인딩)", {
                      tolocalestring: new Date(status.bound_at).toLocaleString(),
                    })
                  : ""}
                {tfNow("settings.i434", "; 남은 복구 코드")} <span className="font-medium text-foreground">{status.recovery_codes_remaining}</span>{" "}
                {tfNow("settings.i435", "개.")}
                {status.recovery_codes_remaining <= 3 ? tfNow("settings.i017", " 빨리 재생성 권장.") : ""}
              </div>
            ) : (
              <div className="rounded-md border border-border/60 bg-muted/30 p-3 text-xs text-muted-foreground">
                {tfNow("settings.i436", "활성화되지 않았습니다. 바인딩에는 현재 비밀번호 + 일회용 인증자 확인 코드가 필요합니다. 활성화되면 현재 세션이 갱신되고 로그인된 다른 세션이 즉시 만료됩니다.")}
              </div>
            )}

            {recoveryCodes ? (
              <div className="space-y-2 rounded-md border border-amber-500/40 bg-amber-500/5 p-3">
                <div className="text-sm font-medium">{tfNow("settings.i018", "복구 코드(이 한 번만 표시)")}</div>
                <p className="text-xs text-muted-foreground">
                  {tfNow("settings.i437", "각 복구 코드는 한 번만 사용할 수 있습니다. 오프라인으로 저장하세요. 장치가 분실되고 복구 코드가 소진되면 이 컴퓨터에서만 실행할 수 있습니다.")}
                  <code className="mx-1">artex-strike-maint reset-admin-mfa</code>{tfNow("settings.i438", ".")}
                </p>
                <pre className="max-h-48 overflow-auto rounded bg-background/80 p-2 font-mono text-xs">
                  {recoveryCodes.join("\n")}
                </pre>
                <Button variant="outline" size="sm" onClick={downloadCodes}>
                  <DownloadIcon className="mr-1 size-4" />
                  {tfNow("settings.i439", ".txt 다운로드")}
                </Button>
              </div>
            ) : null}

            {setup ? (
              <div className="space-y-3 rounded-md border border-border/60 p-3">
                <div className="text-sm font-medium">
                  {tfNow("settings.i019", "QR 스캔 후 현재 코드를 입력해 바인딩 완료")}
                </div>
                <div className="flex flex-col gap-3 sm:flex-row sm:items-start">
                  {/* eslint-disable-next-line @next/next/no-img-element */}
                  <img
                    src={setup.qr_png_data_url}
                    alt={tfNow("settings.i020", "TOTP 바인딩 QR")}
                    width={192}
                    height={192}
                    className="size-48 shrink-0 rounded border bg-white p-1"
                  />
                  <div className="min-w-0 flex-1 space-y-2">
                    <div className="text-xs text-muted-foreground">
                      {tfNow("settings.i021", "스캔 불가 시 수동으로 키 입력:")}
                    </div>
                    <code className="block break-all rounded bg-muted/50 p-2 font-mono text-xs">{setup.secret}</code>
                    <div className="space-y-1.5">
                      <Label htmlFor="mfa-enable-code">{tfNow("settings.i022", "인증 앱의 현재 6자리 코드")}</Label>
                      <Input
                        id="mfa-enable-code"
                        value={code}
                        onChange={(e) => setCode(e.target.value.replace(/\D/g, "").slice(0, 6))}
                        placeholder="000000"
                        inputMode="numeric"
                        autoComplete="one-time-code"
                        maxLength={6}
                        className="max-w-40 text-center font-mono tracking-[0.3em]"
                      />
                    </div>
                    <div className="flex gap-2">
                      <Button onClick={() => void enable()} disabled={busy !== null || !/^\d{6}$/.test(code.trim())}>
                        {busy === "enable" ? <Loader2Icon className="mr-1 size-4 animate-spin" /> : null}
                        {tfNow("settings.i440", "바인딩 완료")}
                      </Button>
                      <Button variant="ghost" onClick={() => setSetup(null)} disabled={busy !== null}>
                        {tfNow("common.cancel", "취소")}
                      </Button>
                    </div>
                  </div>
                </div>
              </div>
            ) : (
              <div className="space-y-3">
                {status?.enabled ? (
                  <>
                    <div className="flex items-center gap-2">
                      <Checkbox
                        id="mfa-use-recovery"
                        checked={useRecovery}
                        onCheckedChange={(v) => {
                          setUseRecovery(v === true);
                          setCode("");
                          setRecoveryCode("");
                        }}
                        disabled={busy !== null}
                      />
                      <Label htmlFor="mfa-use-recovery" className="font-normal text-xs">
                        {tfNow("settings.i441", "인증자 확인 코드 대신 복구 코드 사용")}
                      </Label>
                    </div>
                    <div className="space-y-1.5">
                      <Label htmlFor="mfa-factor">
                        {useRecovery
                          ? tfNow("auth.login.recoveryCode", "복구 코드")
                          : tfNow("settings.i023", "현재 6자리 코드")}
                      </Label>
                      {useRecovery ? (
                        <Input
                          id="mfa-factor"
                          value={recoveryCode}
                          onChange={(e) => setRecoveryCode(e.target.value)}
                          placeholder="XXXX-XXXX-XXXX-XXXX-…"
                          autoComplete="one-time-code"
                          disabled={busy !== null}
                          className="font-mono"
                        />
                      ) : (
                        <Input
                          id="mfa-factor"
                          value={code}
                          onChange={(e) => setCode(e.target.value.replace(/\D/g, "").slice(0, 6))}
                          placeholder="000000"
                          inputMode="numeric"
                          autoComplete="one-time-code"
                          maxLength={6}
                          disabled={busy !== null}
                          className="max-w-40 text-center font-mono tracking-[0.3em]"
                        />
                      )}
                    </div>
                  </>
                ) : null}

                <div className="space-y-1.5">
                  <Label htmlFor="mfa-password">{tfNow("settings.i007", "현재 관리자 비밀번호")}</Label>
                  <Input
                    id="mfa-password"
                    type="password"
                    value={password}
                    onChange={(e) => setPassword(e.target.value)}
                    placeholder={tfNow("settings.i024", "두 번째 요소 변경에는 비밀번호 재인증이 필요합니다")}
                    autoComplete="current-password"
                    disabled={busy !== null}
                  />
                </div>

                <div className="flex flex-wrap gap-2 border-t pt-3">
                  {status?.enabled ? (
                    <>
                      <Button variant="outline" onClick={() => void startSetup()} disabled={busy !== null}>
                        {busy === "setup" ? (
                          <Loader2Icon className="mr-1 size-4 animate-spin" />
                        ) : (
                          <RefreshCwIcon className="mr-1 size-4" />
                        )}
                        {tfNow("settings.i442", "다시 바인딩")}
                      </Button>
                      <Button variant="outline" onClick={() => void regenerate()} disabled={busy !== null}>
                        {busy === "regenerate" ? (
                          <Loader2Icon className="mr-1 size-4 animate-spin" />
                        ) : (
                          <DownloadIcon className="mr-1 size-4" />
                        )}
                        {tfNow("settings.i443", "복구 코드 재생성")}
                      </Button>
                      <Button variant="outline" onClick={() => void disable()} disabled={busy !== null}>
                        {busy === "disable" ? (
                          <Loader2Icon className="mr-1 size-4 animate-spin" />
                        ) : (
                          <ShieldOffIcon className="mr-1 size-4" />
                        )}
                        {tfNow("settings.i444", "2단계 인증 해제")}
                      </Button>
                    </>
                  ) : (
                    <Button onClick={() => void startSetup()} disabled={busy !== null || !password.trim()}>
                      {busy === "setup" ? (
                        <Loader2Icon className="mr-1 size-4 animate-spin" />
                      ) : (
                        <ShieldCheckIcon className="mr-1 size-4" />
                      )}
                      {tfNow("settings.i445", "바인딩 QR 코드 생성")}
                    </Button>
                  )}
                </div>
              </div>
            )}
          </>
        )}
      </CardContent>
    </Card>
  );
}
