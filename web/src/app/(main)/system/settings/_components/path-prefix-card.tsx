"use client";

import * as React from "react";

import { Loader2Icon, RouteIcon, SaveIcon, ShuffleIcon } from "lucide-react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { api } from "@/lib/api";
import { tfNow } from "@/lib/i18n/now";
import type { AdminHardening } from "@/lib/types";

// 경로 접두사(issue #34). 저장하면 서버가 즉시 새 접두사로 서비스한다. 이 페이지 JS에 있는 접두사는
// 빌드 시점 센티널을 치환한 옛 값이므로 반드시 응답의 새 접두사로 이동해야 하며 withBase를 호출하면 안 된다.
export function PathPrefixCard() {
  const [info, setInfo] = React.useState<AdminHardening | null>(null);
  const [loading, setLoading] = React.useState(true);
  const [loadError, setLoadError] = React.useState<string | null>(null);
  const [enabled, setEnabled] = React.useState(false);
  const [prefix, setPrefix] = React.useState("");
  const [password, setPassword] = React.useState("");
  const [saving, setSaving] = React.useState(false);

  const apply = React.useCallback((v: AdminHardening) => {
    setInfo(v);
    setEnabled(v.path_prefix_enabled);
    setPrefix(v.path_prefix || "");
    setLoadError(null);
  }, []);

  const load = React.useCallback(async () => {
    setLoading(true);
    try {
      apply(await api.adminHardening());
    } catch (e) {
      setLoadError(e instanceof Error ? e.message : tfNow("settings.i001", "강화 구성 읽기 실패"));
    } finally {
      setLoading(false);
    }
  }, [apply]);

  React.useEffect(() => {
    void load();
  }, [load]);

  const randomize = () => {
    const buf = new Uint8Array(8);
    crypto.getRandomValues(buf);
    const hex = Array.from(buf, (b) => b.toString(16).padStart(2, "0")).join("");
    setPrefix(`/p-${hex}`);
  };

  const save = async () => {
    if (!password.trim()) {
      toast.error(tfNow("settings.i002", "현재 관리자 비밀번호를 입력하세요"));
      return;
    }
    const nextPrefix = prefix.trim();
    if (enabled && !/^\/[A-Za-z0-9_-]{3,64}$/.test(nextPrefix)) {
      toast.error(tfNow("settings.i025", "접두사는 /로 시작, 문자·숫자·_·-만 허용, 길이 3–64"));
      return;
    }
    setSaving(true);
    try {
      const r = await api.saveAdminHardening({
        current_password: password,
        path_prefix_enabled: enabled,
        path_prefix: nextPrefix,
      });
      apply(r.settings);
      setPassword("");
      const wasEnabled = info?.path_prefix_enabled;
      const next = r.settings.path_prefix;
      if (enabled && next) {
        toast.success(tfNow("settings.i026", "경로 접두사 활성화됨, 새 주소로 이동 중…"));
        // 서버가 돌려준 새 접두사를 쓴다. 옛 페이지의 withBase는 쓸 수 없다.
        window.location.href = next + "/";
        return;
      }
      if (wasEnabled && !enabled) {
        toast.success(tfNow("settings.i027", "경로 접두사 비활성화됨, 루트로 돌아가는 중…"));
        window.location.href = "/"; // base-path-allow: 접두사를 끈 뒤에는 옛 접두사를 벗어나 루트로 돌아가야 한다
        return;
      }
      toast.success(tfNow("settings.i028", "저장됨, 즉시 적용"));
    } catch (e) {
      toast.error(e instanceof Error ? e.message : tfNow("common.saveFailed", "저장 실패"));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2 text-base">
          <RouteIcon className="size-4" />
          {tfNow("settings.i446", "경로 접두사")}
        </CardTitle>
        <CardDescription>
          {tfNow("settings.i327", "활성화 후 관리면의 페이지, API, SSE, 정적 리소스는 이 접두사 아래에서만 접근 가능. 다른 경로는 모두 404. 이것은 ")}
          {tfNow("settings.i029", "발견 불가성")}
          {tfNow("settings.i328", "이며 인증 경계가 아닙니다; 실제 게이트는 여전히 Host 화이트리스트 + JWT + TOTP. 기본 꺼짐.")}
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-4">
        {loading ? (
          <div className="flex items-center gap-2 text-muted-foreground text-sm">
            <Loader2Icon className="size-4 animate-spin" />
            {tfNow("settings.i427", "설정 읽는 중…")}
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
            <div className="flex items-center justify-between gap-3 rounded-md border border-border/60 p-3">
              <div>
                <div className="text-sm font-medium">{tfNow("settings.i030", "경로 접두사 활성화")}</div>
                <div className="text-xs text-muted-foreground">
                  {tfNow("settings.i447", "닫히면 관리부는 루트 경로에 있습니다(업그레이드 전과 동일). 변경 사항은 저장 후 즉시 적용되며 페이지를 새로 고쳐야 합니다.")}
                </div>
              </div>
              <Switch
                aria-label={tfNow("settings.i030", "경로 접두사 활성화")}
                checked={enabled}
                onCheckedChange={setEnabled}
                disabled={saving}
              />
            </div>

            <div className="space-y-1.5">
              <Label htmlFor="path-prefix">{tfNow("settings.i031", "접두사")}</Label>
              <div className="flex gap-2">
                <Input
                  id="path-prefix"
                  value={prefix}
                  onChange={(e) => setPrefix(e.target.value)}
                  placeholder="/p-0123456789abcdef"
                  className="font-mono"
                  disabled={saving || !enabled}
                />
                <Button type="button" variant="outline" onClick={randomize} disabled={saving || !enabled}>
                  <ShuffleIcon className="mr-1 size-4" />
                  {tfNow("settings.i448", "무작위 생성")}
                </Button>
              </div>
              <p className="text-xs text-muted-foreground">
                {tfNow("settings.i449", "영문자, 숫자,")}<code>_</code> {tfNow("settings.i032", "와")} <code>-</code>
                {tfNow("settings.i033", ", 끝은")} <code>/</code> {tfNow("settings.i450", "로 시작하고")}
                <code>/</code> {tfNow("settings.i034", "로 끝남; 예약 세그먼트")} <code>/api</code>、<code>/_next</code>、
                <code>/login</code>、<code>/setup</code> {tfNow("settings.i451", "사용할 수 없습니다. 접두사를 끄면 다시 활성화할 수 있도록 구성이 유지됩니다.")}
              </p>
            </div>

            {enabled ? (
              <div className="rounded-md border border-amber-500/40 bg-amber-500/5 p-3 text-xs">
                {tfNow("settings.i452", "저장 후 현재 페이지로 이동합니다.")}{" "}
                <code className="font-mono">{prefix.trim() || tfNow("settings.i035", "(미입력)")}/</code>{tfNow("settings.i453", ". 설치 프로그램, Docker 상태 확인 및 모니터링이 여전히 루트를 감지합니다.")} <code>GET /api/health</code>{tfNow("settings.i454", "(단, 면제) 다른 루트 경로는 404를 반환합니다. 역방향 프록시는 URI 없이 사용해야 합니다.")} <code>proxy_pass http://127.0.0.1:8787;</code>
                {tfNow("settings.i455", "그렇지 않으면 접두사는 역생성에 의해 미리 제거됩니다.")}
              </div>
            ) : null}

            <div className="flex flex-col gap-2 border-t pt-3 sm:flex-row sm:items-end">
              <div className="flex-1 space-y-1.5">
                <Label htmlFor="path-prefix-password">{tfNow("settings.i007", "현재 관리자 비밀번호")}</Label>
                <Input
                  id="path-prefix-password"
                  type="password"
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                  placeholder={tfNow("settings.i008", "보안 경계 변경에는 비밀번호 재인증이 필요합니다")}
                  autoComplete="current-password"
                  disabled={saving}
                />
              </div>
              <Button onClick={() => void save()} disabled={saving || !password.trim()}>
                {saving ? <Loader2Icon className="mr-1 size-4 animate-spin" /> : <SaveIcon className="mr-1 size-4" />}
                {tfNow("common.save", "저장")}
              </Button>
            </div>
          </>
        )}
      </CardContent>
    </Card>
  );
}
