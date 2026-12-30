"use client";

import { useEffect, useState } from "react";

import { useRouter } from "next/navigation";

import { Button } from "@/components/ui/button";
import { LanguageSwitcher } from "@/components/console/language-switcher";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { api } from "@/lib/api";
import { auth } from "@/lib/auth";
import { useT } from "@/lib/i18n/i18n-provider";

export default function SetupPage() {
  const router = useRouter();
  const { t, tf } = useT();
  // 감사 B2: 최초 초기화에는 서버가 생성한 setup token(data/setup-token, 0600)이 필요하다
  const [setupToken, setSetupToken] = useState("");
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [checking, setChecking] = useState(true);
  // 초기화 상태를 조회하지 못했을 때 기본값을 "미초기화"로 두면 안 된다. 그러면 실제로는 이미 비밀번호가
  // 설정된 인스턴스에 초기화 폼이 표시되고, 사용자가 그대로 입력하면 기존 비밀번호를 덮어쓴다. 이때는 입구를 닫는다.
  const [unavailable, setUnavailable] = useState(false);

  useEffect(() => {
    api
      .authStatus()
      .then(({ initialized }) => {
        if (initialized) router.replace("/login");
      })
      .catch((err) => {
        setError(err instanceof Error ? err.message : tf("setup.errConn", "백엔드 서비스에 연결할 수 없습니다"));
        setUnavailable(true);
      })
      .finally(() => setChecking(false));
  }, [router, tf]);

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (password !== confirm) {
      setError(t("setup.errMismatch"));
      return;
    }
    if (password.length < 8) {
      setError(t("setup.errShort"));
      return;
    }
    setLoading(true);
    setError("");
    try {
      const { token } = await api.initPassword(password, setupToken.trim());
      auth.setToken(token);
      router.replace("/function/tasks");
    } catch (err) {
      setError(err instanceof Error ? err.message : t("setup.errInit"));
    } finally {
      setLoading(false);
    }
  }

  if (checking) return null;

  return (
    <div className="relative flex min-h-dvh items-center justify-center bg-muted/40 p-6">
      {/* 최초 설치 첫 화면에서 바로 UI 언어를 선택할 수 있다(로그인 페이지와 같은 형태, issue: 최초 설치 언어 선택) */}
      <div className="absolute right-4 top-4 z-10">
        <LanguageSwitcher />
      </div>
      {/* 로그인 페이지와 같은 형태: 가운데 정렬된 단일 카드이며, 해시할 수 있는 이미지 리소스를 두지 않는다 */}
      <div className="w-full max-w-sm">
        <div className="space-y-10 rounded-2xl border bg-card p-8 shadow-lg lg:p-10">
          <div className="space-y-4 text-center">
            <h2 className="font-medium text-2xl tracking-tight">
              {unavailable ? t("setup.titleUnavailable") : t("setup.titleInit")}
            </h2>
            <p className="mx-auto max-w-xl text-muted-foreground">
              {unavailable ? t("setup.unavailableBody") : t("setup.subtitle")}
            </p>
          </div>
          {unavailable ? (
            <div className="flex flex-col gap-4">
              {error && <p className="text-center text-destructive text-sm">{error}</p>}
              <Button type="button" className="w-full" onClick={() => window.location.reload()}>
                {t("setup.retry")}
              </Button>
            </div>
          ) : (
            <form onSubmit={handleSubmit} className="flex flex-col gap-4">
              <div className="space-y-1.5">
                <Label htmlFor="setup-token">{t("setup.tokenLabel")}</Label>
                <Input
                  id="setup-token"
                  value={setupToken}
                  onChange={(e) => setSetupToken(e.target.value)}
                  placeholder={t("setup.tokenPlaceholder")}
                  autoComplete="off"
                />
                <p className="text-muted-foreground text-xs">{t("setup.tokenHint")}</p>
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="password">{t("setup.passwordLabel")}</Label>
                <Input
                  id="password"
                  type="password"
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                  placeholder={t("setup.passwordPlaceholder")}
                  autoFocus
                  autoComplete="new-password"
                />
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="confirm">{t("setup.confirmLabel")}</Label>
                <Input
                  id="confirm"
                  type="password"
                  value={confirm}
                  onChange={(e) => setConfirm(e.target.value)}
                  placeholder={t("setup.confirmPlaceholder")}
                  autoComplete="new-password"
                />
              </div>
              {error && <p className="text-destructive text-sm">{error}</p>}
              <Button type="submit" className="w-full" disabled={loading || !password || !confirm}>
                {loading ? t("setup.saving") : t("setup.submit")}
              </Button>
            </form>
          )}
        </div>
      </div>
    </div>
  );
}
