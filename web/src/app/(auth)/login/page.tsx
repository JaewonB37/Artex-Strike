"use client";

import { useEffect, useRef, useState } from "react";

import { useRouter } from "next/navigation";

import { AlertTriangle, ShieldHalf } from "lucide-react";

import { LanguageSwitcher } from "@/components/console/language-switcher";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogClose, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { api } from "@/lib/api";
import { auth } from "@/lib/auth";
import { withBase } from "@/lib/base-path";
import { useT } from "@/lib/i18n/i18n-provider";
import { tfNow } from "@/lib/i18n/now";

// 인증 페이지 핑거프린트 방지 규약(공용망 배포 시나리오):
//   1. 문구와 구조에 제품명을 노출하지 않고 /logo.png를 참조하지 않는다(이미지 해시는 자산 스캔에 가장 쉽게 잡힌다).
//      상단의 기하 표식은 인라인 SVG이며, 테마에 따라 변하고 독립 리소스가 없다.
//   2. v0.4.43 시각 개선: 이중 애니메이션 광원 배경 + 글래스모피즘 카드 + 진입 애니메이션 +
//      마이크로 인터랙션(입력 포커스 광원, 버튼 그라데이션). 모두 순수 CSS이며 외부 리소스를 쓰지 않는다.
export default function LoginPage() {
  const { t, tf } = useT();
  const router = useRouter();
  const [password, setPassword] = useState("");
  // 두 번째 인증 요소 단계: 비밀번호는 React state에만 있으며, 단계를 바꾸면 즉시 비운다.
  const [stage, setStage] = useState<"password" | "totp">("password");
  const [code, setCode] = useState("");
  const [recoveryCode, setRecoveryCode] = useState("");
  const [recoveryMode, setRecoveryMode] = useState(false);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [checking, setChecking] = useState(true);
  const [agreed, setAgreed] = useState(false);
  const [termsOpen, setTermsOpen] = useState(false);
  const [readToEnd, setReadToEnd] = useState(false);
  const [focused, setFocused] = useState(false);
  const termsBodyRef = useRef<HTMLDivElement>(null);

  function handleTermsScroll() {
    const el = termsBodyRef.current;
    if (!el) return;
    if (el.scrollTop + el.clientHeight >= el.scrollHeight - 8) setReadToEnd(true);
  }

  useEffect(() => {
    if (!termsOpen) return;
    setReadToEnd(false);
    const el = termsBodyRef.current;
    if (el && el.scrollHeight <= el.clientHeight + 8) setReadToEnd(true);
  }, [termsOpen]);

  useEffect(() => {
    const token = auth.getToken();
    if (token) {
      auth.setToken(token);
      window.location.replace(withBase("/function/tasks"));
      return;
    }
    api
      .authStatus()
      .then(({ initialized }) => {
        if (!initialized) router.replace("/setup");
      })
      .catch(() => setError(t("auth.login.connFailed")))
      .finally(() => setChecking(false));
  }, [router]);

  function finishLogin(token: string, mustChange?: boolean) {
    auth.setToken(token);
    if (mustChange) {
      // 최초 실행 비밀번호: 새 비밀번호를 먼저 설정한 뒤 메인 화면으로 들어간다.
      router.replace("/setup?force=1");
    } else {
      window.location.replace(withBase("/function/tasks"));
    }
  }

  function describeLoginError(e: unknown, mfaStage: boolean): string {
    // 엔지니어링 리뷰 P2(내부 버전 v0.12.9x 차용): 서버 err.message를 그대로 노출하지 않음 —
    // 계정 상태 정보("계정 잠김", "존재하지 않는 사용자" 등)가 포함되어 계정 열거에 악용될 수 있음.
    // 상태 코드와 고정 로컬라이즈 문구를 1:1 매핑함.
    const err = e as { status?: number; message?: unknown } | null;
    if (!err?.status) return t("auth.login.connFailed");
    const message = typeof err.message === "string" ? err.message : "";
    if (err.status === 429) return t("auth.login.rateLimited");
    if (err.status === 503) return t("auth.login.mfaUnavailable");
    if (mfaStage) {
      return err.status === 401
        ? message || t("auth.login.wrongCode")
        : message || tf("auth.login.verifyFailed", "인증 실패. 나중에 다시 시도하세요");
    }
    if (err.status === 403 && /초기화되지 않|未初始化/.test(message))
      return t("auth.login.notInitialized");
    if (err.status === 403) return tf("auth.login.serviceNotReady", "서비스를 일시적으로 사용할 수 없습니다. 나중에 다시 시도하세요");
    if (err.status === 401) return t("auth.login.wrongCredentials");
    return message || tf("auth.login.failed", "로그인 실패. 나중에 다시 시도하세요");
  }

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (stage === "password") {
      if (!agreed) {
        setError(tf("auth.login.mustAgree", "먼저 '보안·컴플라이언스 성명'에 동의하세요"));
        return;
      }
      setLoading(true);
      setError("");
      try {
        const r = await api.login("POJUN", password);
        if (r.mfa_required) {
          setPassword("");
          setStage("totp");
          return;
        }
        if (!r.token) {
          setError(tf("auth.login.badResponse", "로그인 응답 이상. 나중에 다시 시도하세요"));
          return;
        }
        finishLogin(r.token, r.must_change_password);
      } catch (e) {
        setError(describeLoginError(e, false));
      } finally {
        setLoading(false);
      }
      return;
    }

    const payload = recoveryMode ? { recovery_code: recoveryCode.trim() } : { code: code.trim() };
    if (recoveryMode ? !payload.recovery_code : !/^\d{6}$/.test(payload.code ?? "")) {
      setError(
        recoveryMode ? tf("auth.login.needRecovery", "복구 코드를 입력하세요") : tf("auth.login.needTotp", "6자리 코드를 입력하세요"),
      );
      return;
    }
    setLoading(true);
    setError("");
    try {
      const r = await api.mfaVerify(payload);
      finishLogin(r.token, r.must_change_password);
    } catch (e) {
      setError(describeLoginError(e, true));
    } finally {
      setLoading(false);
      setCode("");
      setRecoveryCode("");
    }
  }

  if (checking) {
    return (
      <div role="status" className="flex min-h-dvh items-center justify-center text-muted-foreground">
        <div className="flex items-center gap-3">
          <ShieldHalf className="size-5 animate-pulse text-primary" />
          {t("auth.login.checking")}
        </div>
      </div>
    );
  }

  return (
    <div className="relative flex min-h-dvh flex-col items-center justify-center overflow-hidden p-6">
      <div className="absolute right-4 top-4 z-10">
        <LanguageSwitcher />
      </div>
      {/* 배경: 이중 애니메이션 광원 + 가는 격자 + 하단 페이드아웃 */}
      <div aria-hidden className="pointer-events-none absolute inset-0">
        <div className="absolute inset-0 bg-background" />
        <div
          className="absolute inset-0 opacity-[0.18]"
          style={{
            backgroundImage:
              "linear-gradient(to right, hsl(var(--border)) 1px, transparent 1px), linear-gradient(to bottom, hsl(var(--border)) 1px, transparent 1px)",
            backgroundSize: "48px 48px",
            maskImage: "radial-gradient(ellipse 75% 65% at 50% 40%, black 20%, transparent 78%)",
            WebkitMaskImage: "radial-gradient(ellipse 75% 65% at 50% 40%, black 20%, transparent 78%)",
          }}
        />
        <div
          className="absolute -top-[30%] left-1/2 h-[60vh] w-[80vw] -translate-x-1/2 rounded-full opacity-[0.07]"
          style={{ background: "radial-gradient(ellipse, hsl(35 90% 55%) 0%, transparent 70%)" }}
        />
        <div
          className="absolute -bottom-[20%] left-1/2 h-[50vh] w-[70vw] -translate-x-1/2 rounded-full opacity-[0.05]"
          style={{ background: "radial-gradient(ellipse, hsl(210 80% 50%) 0%, transparent 70%)" }}
        />
        <div
          className="absolute left-1/2 top-1/2 h-[80vh] w-[60vw] -translate-x-1/2 -translate-y-1/2 rounded-full opacity-[0.04]"
          style={{ background: "radial-gradient(ellipse, hsl(var(--primary)) 0%, transparent 70%)" }}
        />
      </div>

      <div className="relative w-full max-w-sm animate-in fade-in slide-in-from-bottom-6 duration-500">
        <div className="rounded-2xl border bg-card/80 p-8 shadow-xl backdrop-blur-md">
          <div className="mb-8 flex flex-col items-center gap-4 text-center">
            <div className="relative">
              <div
                aria-hidden
                className="absolute -inset-2 rounded-2xl bg-primary/5 blur-md"
                style={{ animation: "pulse 4s cubic-bezier(0.4,0,0.6,1) infinite" }}
              />
              <svg
                aria-hidden
                viewBox="0 0 48 48"
                className="relative size-14 text-primary"
                fill="none"
                stroke="currentColor"
                strokeWidth="2.5"
                strokeLinecap="round"
                strokeLinejoin="round"
              >
                <rect x="9" y="20" width="30" height="22" rx="4" />
                <path d="M17 20v-6a7 7 0 0 1 14 0v6" />
                <circle cx="24" cy="31" r="2.5" fill="currentColor" stroke="none" />
              </svg>
            </div>
            <div>
              <h1 className="font-semibold text-2xl tracking-tight">{t("auth.login.consoleTitle")}</h1>
              <p className="mt-1.5 text-muted-foreground text-sm">
                {stage === "totp" ? t("auth.login.title") : t("auth.login.subtitle")}
              </p>
            </div>
          </div>

          <form onSubmit={handleSubmit} className="flex flex-col gap-5">
            {stage === "password" ? (
              <>
                <div className="space-y-1.5">
                  <Label htmlFor="username" className="text-muted-foreground text-xs">
                    {t("auth.login.username")}
                  </Label>
                  <Input
                    id="username"
                    value="POJUN"
                    readOnly
                    className="border-border/60 bg-muted/50 font-mono text-muted-foreground"
                  />
                </div>
                <div className="space-y-1.5">
                  <Label htmlFor="password" className="text-muted-foreground text-xs">
                    {t("auth.login.password")}
                  </Label>
                  <div className="relative">
                    <Input
                      id="password"
                      type="password"
                      value={password}
                      onChange={(e) => setPassword(e.target.value)}
                      placeholder="••••••••"
                      autoFocus
                      autoComplete="current-password"
                      onFocus={() => setFocused(true)}
                      onBlur={() => setFocused(false)}
                      className="border-border/60 pr-10 transition-shadow duration-200"
                    />
                    <div
                      aria-hidden
                      className={`absolute -bottom-px left-1/2 h-px -translate-x-1/2 bg-primary transition-all duration-300 ${
                        focused ? "w-full opacity-100" : "w-0 opacity-0"
                      }`}
                    />
                  </div>
                </div>
                <div className="flex items-start gap-2">
                  <Checkbox
                    id="agree-terms"
                    checked={agreed}
                    onCheckedChange={(v) => setAgreed(v === true)}
                    className="mt-0.5"
                  />
                  <Label htmlFor="agree-terms" className="font-normal text-muted-foreground text-sm leading-relaxed">
                    {t("auth.login.agree")}
                    <button
                      type="button"
                      onClick={() => setTermsOpen(true)}
                      className="mx-0.5 font-medium text-primary underline-offset-4 hover:underline"
                    >
                      {t("auth.login.termsLink")}
                    </button>
                  </Label>
                </div>
              </>
            ) : (
              <>
                <div className="space-y-1.5">
                  <Label htmlFor="totp-code" className="text-muted-foreground text-xs">
                    {recoveryMode ? t("auth.login.recoveryCode") : t("auth.login.totp")}
                  </Label>
                  {recoveryMode ? (
                    <Input
                      id="totp-code"
                      value={recoveryCode}
                      onChange={(e) => setRecoveryCode(e.target.value)}
                      placeholder="XXXX-XXXX-XXXX-XXXX-…"
                      autoFocus
                      autoComplete="one-time-code"
                      className="border-border/60 font-mono"
                    />
                  ) : (
                    <Input
                      id="totp-code"
                      value={code}
                      onChange={(e) => setCode(e.target.value.replace(/\D/g, "").slice(0, 6))}
                      placeholder="000000"
                      inputMode="numeric"
                      autoComplete="one-time-code"
                      maxLength={6}
                      autoFocus
                      className="border-border/60 text-center font-mono text-lg tracking-[0.5em]"
                    />
                  )}
                  <p className="text-muted-foreground text-xs">
                    {recoveryMode ? t("auth.login.recoveryHint") : t("auth.login.totpHint")}
                  </p>
                </div>
                <div className="flex items-center justify-between text-xs">
                  <button
                    type="button"
                    onClick={() => {
                      setRecoveryMode(!recoveryMode);
                      setError("");
                    }}
                    className="font-medium text-primary underline-offset-4 hover:underline"
                  >
                    {recoveryMode ? t("auth.login.useAuthenticator") : t("auth.login.useRecovery")}
                  </button>
                  <button
                    type="button"
                    onClick={() => {
                      setStage("password");
                      setCode("");
                      setRecoveryCode("");
                      setError("");
                    }}
                    className="text-muted-foreground underline-offset-4 hover:underline"
                  >
                    {t("auth.login.backToPassword")}
                  </button>
                </div>
              </>
            )}
            {error && <p className="animate-in fade-in slide-in-from-top-1 text-destructive text-sm">{error}</p>}
            <Button
              type="submit"
              className="h-10 w-full font-medium tracking-wide transition-all duration-200 hover:shadow-md"
              disabled={
                loading ||
                (stage === "password"
                  ? !password || !agreed
                  : recoveryMode
                    ? !recoveryCode.trim()
                    : !/^\d{6}$/.test(code))
              }
            >
              {loading ? (
                <span className="flex items-center gap-2">
                  <span className="inline-block size-3 animate-spin rounded-full border-2 border-current border-t-transparent" />
                  {stage === "totp" ? t("auth.login.verifying") : t("auth.login.signingIn")}
                </span>
              ) : stage === "totp" ? (
                t("auth.login.verifyBtn")
              ) : (
                t("auth.login.submit")
              )}
            </Button>
          </form>
        </div>

        <p className="mt-6 text-center text-muted-foreground/60 text-xs">{t("auth.login.restricted")}</p>
      </div>

      <Dialog open={termsOpen} onOpenChange={setTermsOpen}>
        <DialogContent className="gap-0 p-0 sm:max-w-xl">
          <DialogHeader className="flex-row items-center gap-3 border-b px-6 py-4">
            <div className="flex size-10 shrink-0 items-center justify-center rounded-lg bg-destructive/10 text-destructive">
              <AlertTriangle className="size-5" />
            </div>
            <DialogTitle className="text-base">{t("auth.login.terms")}</DialogTitle>
          </DialogHeader>
          <div
            ref={termsBodyRef}
            onScroll={handleTermsScroll}
            className="max-h-[55vh] space-y-4 overflow-y-auto px-6 py-5 text-muted-foreground text-sm leading-relaxed"
          >
            <p>
              {tfNow(
                "shell.i150",
                "이 시스템은 인가된 인원이 합법적 승인 범위 내에서 보안 평가를 수행하기 위한 것입니다. 로그인 시 다음 제약을 이해하고 수락한 것으로 간주합니다:",
              )}
            </p>
            <ul className="ml-5 list-disc space-y-2">
              <li>
                {tfNow(
                  "shell.i151",
                  "**명시적 서면 승인**을 받은 대상만 테스트 가능; 무인가 시스템에 대한 스캔·탐색·익스플로잇은 위반이며 불법일 수 있습니다;",
                )}
              </li>
              <li>
                {tfNow(
                  "shell.i152",
                  "이 시스템은 서버에서 명령을 실행할 수 있습니다 — 접근 자격 증명을 잘 보관하세요. 유출은 서버 제어권 유출과 같습니다;",
                )}
              </li>
              <li>
                {tfNow(
                  "shell.i153",
                  "내장 인터셉트·승인 메커니즘은 오용 위험을 줄이지만 사용의 적법성을 보장하지 않습니다. 모든 법적 책임은 사용자에게 있습니다;",
                )}
              </li>
              <li>{tfNow("shell.i002", "본 시스템을 거주 국가 또는 지역의 법규를 위반하는 활동에 이용하는 것은 엄격히 금지됩니다.")}</li>
            </ul>
          </div>
          <DialogFooter className="mx-0 mb-0 flex-col items-stretch gap-2 rounded-b-xl px-6 sm:flex-row sm:items-center sm:justify-between">
            <p className="text-muted-foreground text-xs">
              {readToEnd ? tfNow("shell.i003", "모든 약관을 확인했습니다") : tfNow("shell.i004", "약관을 끝까지 스크롤한 후 확인해 주세요")}
            </p>
            <DialogClose asChild>
              <Button
                type="button"
                disabled={!readToEnd}
                onClick={() => {
                  setAgreed(true);
                  setError("");
                }}
              >
                {t("auth.login.agree")}
              </Button>
            </DialogClose>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
