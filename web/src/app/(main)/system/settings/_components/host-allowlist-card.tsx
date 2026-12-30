"use client";

import * as React from "react";

import { Loader2Icon, SaveIcon, ShieldCheckIcon } from "lucide-react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { api } from "@/lib/api";
import { tfNow } from "@/lib/i18n/now";
import type { AdminHardening } from "@/lib/types";

// 관리면 강화: Host 허용 목록(issue #34).
// 저장은 보안 경계 변경이므로 현재 관리자 비밀번호를 반드시 다시 입력해야 한다. 활성화할 때 현재 접속 Host가
// 새 목록에 없으면 백엔드가 저장을 거부하며, “현재 Host 제외 확인”을 명시적으로 선택해야 한다.
export function HostAllowlistCard() {
  const [info, setInfo] = React.useState<AdminHardening | null>(null);
  const [loading, setLoading] = React.useState(true);
  const [loadError, setLoadError] = React.useState<string | null>(null);
  const [enabled, setEnabled] = React.useState(false);
  const [allowlist, setAllowlist] = React.useState("");
  const [password, setPassword] = React.useState("");
  const [confirmExclude, setConfirmExclude] = React.useState(false);
  const [saving, setSaving] = React.useState(false);

  const apply = React.useCallback((v: AdminHardening) => {
    setInfo(v);
    setEnabled(v.host_allow_enabled);
    setAllowlist(v.host_allowlist || "");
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

  const save = async () => {
    if (!password.trim()) {
      toast.error(tfNow("settings.i002", "현재 관리자 비밀번호를 입력하세요"));
      return;
    }
    setSaving(true);
    try {
      const r = await api.saveAdminHardening({
        current_password: password,
        host_allow_enabled: enabled,
        host_allowlist: allowlist,
        confirm_exclude_current: confirmExclude,
      });
      apply({ ...r.settings, current_host: r.current_host });
      setPassword("");
      setConfirmExclude(false);
      toast.success(tfNow("settings.i003", "Host 화이트리스트 저장됨, 즉시 적용"));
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
          <ShieldCheckIcon className="size-4" />
          {tfNow("settings.i424", "Host 화이트리스트")}
        </CardTitle>
        <CardDescription>
          {tfNow("settings.i425", "허용되는 도메인 이름/IP/CIDR만 나열되며 DNS 리바인딩 및 직접 IP 액세스는 거부됩니다. 기본적으로 꺼져 있습니다. 믿을 수 있는 역세대는 통과할 수 있다")}{" "}
          <code className="text-xs">X-Forwarded-Host</code> {tfNow("settings.i426", "원본 호스트를 전달합니다(소스가 히트하는 경우에만 해당).")}{" "}
          <code className="text-xs">trusted_proxies</code>）。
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
                <div className="text-sm font-medium">{tfNow("settings.i004", "Host 화이트리스트 활성화")}</div>
                <div className="text-xs text-muted-foreground">
                  {tfNow("settings.i323", "끄면 임의의 Host 허용(업그레이드 전과 동일).")}
                </div>
              </div>
              <Switch
                aria-label={tfNow("settings.i004", "Host 화이트리스트 활성화")}
                checked={enabled}
                onCheckedChange={setEnabled}
                disabled={saving}
              />
            </div>

            <div className="space-y-1.5">
              <Label htmlFor="host-allowlist">{tfNow("settings.i005", "허용 Host(한 줄에 하나)")}</Label>
              <Textarea
                id="host-allowlist"
                value={allowlist}
                onChange={(e) => setAllowlist(e.target.value)}
                rows={5}
                disabled={saving}
                placeholder={"panel.example.com\n*.apps.example.com\n127.0.0.1\n10.0.0.0/8\n::1\nfd00::/8"}
                className="font-mono text-xs"
              />
              <p className="text-xs text-muted-foreground">
                {tfNow("settings.i324", "정확한 도메인, ")}
                <code>*.example.com</code>
                {tfNow("settings.i325", "(서브도메인만, 루트 제외), IP 및 CIDR; 불허: ")}
                <code>*</code>
                {tfNow("settings.i326", ", 포트, 중국어 도메인(punycode 사용).")}
              </p>
            </div>

            <div className="rounded-md border border-border/60 bg-muted/30 p-3 text-xs">
              {tfNow("settings.i428", "현재 접속 Host:")}
              <code className="font-mono">{info?.current_host || tfNow("settings.i006", "파싱 불가")}</code>
              {tfNow("settings.i429", ". 저장할 때 새 목록에 없으면 백엔드는 자신이 잠기는 것을 방지하기 위해 이를 거부합니다.")}
            </div>

            <div className="flex items-start gap-2">
              <Checkbox
                id="confirm-exclude-host"
                checked={confirmExclude}
                onCheckedChange={(v) => setConfirmExclude(v === true)}
                disabled={saving}
                className="mt-0.5"
              />
              <Label htmlFor="confirm-exclude-host" className="font-normal text-xs leading-relaxed">
                {tfNow("settings.i430", "현재 호스트가 목록에 없음을 확인하고 계속 저장합니다(\"다른 입구만 허용\" 마이그레이션 시나리오에서만 사용되며 저장 후에는 현재 주소에 액세스할 수 없습니다).")}
              </Label>
            </div>

            <div className="flex flex-col gap-2 border-t pt-3 sm:flex-row sm:items-end">
              <div className="flex-1 space-y-1.5">
                <Label htmlFor="host-allowlist-password">{tfNow("settings.i007", "현재 관리자 비밀번호")}</Label>
                <Input
                  id="host-allowlist-password"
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
