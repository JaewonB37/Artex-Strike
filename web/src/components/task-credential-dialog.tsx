"use client";

import * as React from "react";

import { Loader2Icon, SaveIcon } from "lucide-react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { api } from "@/lib/api";
import { tfNow } from "@/lib/i18n/now";
import type { TaskCredential, TaskCredentialInput } from "@/lib/types";

type Form = {
  role: string;
  enabled: boolean;
  authMode: "form" | "json" | "basic" | "bearer" | "cookie";
  loginURL: string;
  method: "POST" | "GET";
  contentType: "json" | "form";
  username: string;
  password: string;
  token: string;
  totpSecret: string;
  usernameField: string;
  passwordField: string;
  successStatus: string;
  successContains: string;
  extraFields: string;
  headers: string;
};

const EMPTY: Form = {
  role: "",
  enabled: true,
  authMode: "form",
  loginURL: "",
  method: "POST",
  contentType: "json",
  username: "",
  password: "",
  token: "",
  totpSecret: "",
  usernameField: "username",
  passwordField: "password",
  successStatus: "",
  successContains: "",
  extraFields: "",
  headers: "",
};

function fromCredential(c: TaskCredential | null): Form {
  if (!c) return EMPTY;
  return {
    role: c.role,
    enabled: c.enabled,
    authMode: (c.auth_mode || "form") as Form["authMode"],
    loginURL: c.login_url || "",
    method: (c.method === "GET" ? "GET" : "POST") as Form["method"],
    contentType: (c.content_type === "form" ? "form" : "json") as Form["contentType"],
    username: c.username || "",
    password: "",
    token: "",
    totpSecret: "",
    usernameField: c.username_field || "username",
    passwordField: c.password_field || "password",
    successStatus: c.success_status ? String(c.success_status) : "",
    successContains: c.success_contains || "",
    extraFields: Object.entries(c.extra_fields ?? {})
      .map(([k, v]) => `${k}=${v}`)
      .join("\n"),
    headers: Object.entries(c.headers ?? {})
      .map(([k, v]) => `${k}: ${v}`)
      .join("\n"),
  };
}

function parsePairs(text: string): Record<string, string> {
  const out: Record<string, string> = {};
  for (const line of text.split(/\r?\n/)) {
    const trimmed = line.trim();
    if (!trimmed) continue;
    const i = trimmed.indexOf("=");
    if (i <= 0) continue;
    out[trimmed.slice(0, i).trim()] = trimmed.slice(i + 1);
  }
  return out;
}

function parseHeaders(text: string): Record<string, string> {
  const out: Record<string, string> = {};
  for (const line of text.split(/\r?\n/)) {
    const i = line.indexOf(":");
    if (i <= 0) continue;
    out[line.slice(0, i).trim()] = line.slice(i + 1).trim();
  }
  return out;
}

export function TaskCredentialDialog({
  open,
  taskId,
  credential,
  onOpenChange,
  onSaved,
}: {
  open: boolean;
  taskId: string;
  credential: TaskCredential | null;
  onOpenChange: (open: boolean) => void;
  onSaved: (c: TaskCredential) => void;
}) {
  const [form, setForm] = React.useState<Form>(EMPTY);
  const [saving, setSaving] = React.useState(false);

  React.useEffect(() => {
    if (open) setForm(fromCredential(credential));
  }, [open, credential]);

  const set = <K extends keyof Form>(key: K, value: Form[K]) => setForm((f) => ({ ...f, [key]: value }));

  async function save() {
    if (!form.role.trim()) {
      toast.error(tfNow("tasks.i556", "역할명 필수"));
      return;
    }
    if (!form.loginURL.trim()) {
      toast.error(tfNow("tasks.i557", "로그인 주소 필수"));
      return;
    }
    const status = form.successStatus.trim() ? Number(form.successStatus) : 0;
    if (!Number.isFinite(status) || status < 0 || status > 599) {
      toast.error(tfNow("tasks.i558", "성공 상태 코드는 0–599"));
      return;
    }
    const config: TaskCredentialInput["config"] = {
      enabled: form.enabled,
      login_url: form.loginURL.trim(),
      method: form.method,
      content_type: form.contentType,
      auth_mode: form.authMode,
      username: form.username.trim(),
      password: form.password || undefined,
      token: form.token || undefined,
      totp_secret: form.totpSecret || undefined,
      username_field: form.usernameField.trim() || "username",
      password_field: form.passwordField.trim() || "password",
      success_status: status || undefined,
      success_contains: form.successContains.trim() || undefined,
      extra_fields: parsePairs(form.extraFields),
      headers: parseHeaders(form.headers),
    };
    setSaving(true);
    try {
      const input: TaskCredentialInput = { role: form.role.trim(), config };
      const saved = credential
        ? await api.updateTaskCredential(taskId, credential.id, input)
        : await api.createTaskCredential(taskId, input);
      toast.success(credential ? tfNow("tasks.i559", "자격 증명 업데이트됨") : tfNow("tasks.i560", "자격 증명 추가됨"));
      onSaved(saved);
      onOpenChange(false);
    } catch (e) {
      toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message }));
    } finally {
      setSaving(false);
    }
  }

  const showUserPass = form.authMode === "form" || form.authMode === "json" || form.authMode === "basic";
  const showToken = form.authMode === "basic" || form.authMode === "bearer" || form.authMode === "cookie";

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[90vh] overflow-y-auto sm:max-w-[640px]">
        <DialogHeader>
          <DialogTitle>
            {credential
              ? tfNow("tasks.i561", "자격 증명 편집 · {role}", { role: credential.role })
              : tfNow("tasks.i562", "다중 역할 자격 추가")}
          </DialogTitle>
          <DialogDescription>
            {tfNow("shell.i273", "비밀번호, 토큰 및 TOTP는 데이터베이스에만 기록되며 API에서는 반영되지 않습니다. 워커는 자격 증명 ID, 역할 및 상태만 볼 수 있습니다.")}
          </DialogDescription>
        </DialogHeader>

        <div className="grid gap-3 sm:grid-cols-2">
          <label className="flex flex-col gap-1.5 text-sm">
            <span className="text-muted-foreground text-xs">{tfNow("tasks.i563", "역할명(예: admin / user_a)")}</span>
            <Input value={form.role} onChange={(e) => set("role", e.target.value)} placeholder="user_a" />
          </label>
          <label className="flex flex-col gap-1.5 text-sm">
            <span className="text-muted-foreground text-xs">{tfNow("tasks.i564", "인증 모드")}</span>
            <NativeSelect value={form.authMode} onChange={(e) => set("authMode", e.target.value as Form["authMode"])}>
              <NativeSelectOption value="form">{tfNow("tasks.i565", "폼(form)")}</NativeSelectOption>
              <NativeSelectOption value="json">JSON</NativeSelectOption>
              <NativeSelectOption value="basic">Basic</NativeSelectOption>
              <NativeSelectOption value="bearer">Bearer Token</NativeSelectOption>
              <NativeSelectOption value="cookie">Cookie</NativeSelectOption>
            </NativeSelect>
          </label>
          <label className="flex flex-col gap-1.5 text-sm sm:col-span-2">
            <span className="text-muted-foreground text-xs">{tfNow("tasks.i566", "로그인 주소")}</span>
            <Input
              value={form.loginURL}
              onChange={(e) => set("loginURL", e.target.value)}
              placeholder="https://target.example.com/api/login"
            />
          </label>
          <label className="flex flex-col gap-1.5 text-sm">
            <span className="text-muted-foreground text-xs">{tfNow("ntf.i012", "요청 메서드")}</span>
            <NativeSelect value={form.method} onChange={(e) => set("method", e.target.value as Form["method"])}>
              <NativeSelectOption value="POST">POST</NativeSelectOption>
              <NativeSelectOption value="GET">GET</NativeSelectOption>
            </NativeSelect>
          </label>
          <label className="flex flex-col gap-1.5 text-sm">
            <span className="text-muted-foreground text-xs">{tfNow("tasks.i567", "요청 본문 형식")}</span>
            <NativeSelect
              value={form.contentType}
              onChange={(e) => set("contentType", e.target.value as Form["contentType"])}
            >
              <NativeSelectOption value="json">JSON</NativeSelectOption>
              <NativeSelectOption value="form">form-urlencoded</NativeSelectOption>
            </NativeSelect>
          </label>

          {showUserPass ? (
            <>
              <label className="flex flex-col gap-1.5 text-sm">
                <span className="text-muted-foreground text-xs">{tfNow("auth.login.username", "사용자 이름")}</span>
                <Input value={form.username} onChange={(e) => set("username", e.target.value)} autoComplete="off" />
              </label>
              <label className="flex flex-col gap-1.5 text-sm">
                <span className="text-muted-foreground text-xs">
                  {tfNow("auth.login.password", "비밀번호")}{credential ? tfNow("tasks.i568", "(비우면 유지)") : ""}
                </span>
                <Input
                  type="password"
                  value={form.password}
                  onChange={(e) => set("password", e.target.value)}
                  autoComplete="new-password"
                />
              </label>
              <label className="flex flex-col gap-1.5 text-sm">
                <span className="text-muted-foreground text-xs">{tfNow("tasks.i569", "사용자명 필드")}</span>
                <Input value={form.usernameField} onChange={(e) => set("usernameField", e.target.value)} />
              </label>
              <label className="flex flex-col gap-1.5 text-sm">
                <span className="text-muted-foreground text-xs">{tfNow("tasks.i570", "비밀번호 필드")}</span>
                <Input value={form.passwordField} onChange={(e) => set("passwordField", e.target.value)} />
              </label>
            </>
          ) : null}

          {showToken ? (
            <label className="flex flex-col gap-1.5 text-sm sm:col-span-2">
              <span className="text-muted-foreground text-xs">
                Token{credential ? tfNow("tasks.i568", "(비우면 유지)") : ""}
              </span>
              <Input
                type="password"
                value={form.token}
                onChange={(e) => set("token", e.target.value)}
                autoComplete="new-password"
              />
            </label>
          ) : null}

          <label className="flex flex-col gap-1.5 text-sm">
            <span className="text-muted-foreground text-xs">
              {tfNow("shell.i274", "TOTP 키(선택 사항)")}{credential ? tfNow("tasks.i571", ", 비우면 유지") : ""}
            </span>
            <Input
              type="password"
              value={form.totpSecret}
              onChange={(e) => set("totpSecret", e.target.value)}
              autoComplete="off"
            />
          </label>
          <label className="flex flex-col gap-1.5 text-sm">
            <span className="text-muted-foreground text-xs">{tfNow("tasks.i572", "성공 상태 코드(0 = 2xx/3xx)")}</span>
            <Input
              type="number"
              min={0}
              max={599}
              value={form.successStatus}
              onChange={(e) => set("successStatus", e.target.value)}
            />
          </label>
          <label className="flex flex-col gap-1.5 text-sm sm:col-span-2">
            <span className="text-muted-foreground text-xs">{tfNow("tasks.i573", "응답 포함(선택)")}</span>
            <Input
              value={form.successContains}
              onChange={(e) => set("successContains", e.target.value)}
              placeholder={tfNow("tasks.i574", "예: token / dashboard")}
            />
          </label>
          <label className="flex flex-col gap-1.5 text-sm">
            <span className="text-muted-foreground text-xs">{tfNow("tasks.i575", "추가 필드(한 줄에 k=v)")}</span>
            <Textarea
              rows={3}
              value={form.extraFields}
              onChange={(e) => set("extraFields", e.target.value)}
              placeholder="remember=true"
            />
          </label>
          <label className="flex flex-col gap-1.5 text-sm">
            <span className="text-muted-foreground text-xs">
              {tfNow("tasks.i576", "추가 헤더(한 줄에 Key: Value)")}
            </span>
            <Textarea
              rows={3}
              value={form.headers}
              onChange={(e) => set("headers", e.target.value)}
              placeholder="X-Requested-With: XMLHttpRequest"
            />
          </label>
          <label className="flex items-center gap-2 text-sm sm:col-span-2">
            <Switch checked={form.enabled} onCheckedChange={(v) => set("enabled", !!v)} />
            {tfNow("shell.i275", "이 자격 증명을 활성화합니다(해제되면 워커에게 표시되지 않음).")}
          </label>
        </div>

        <DialogFooter>
          <Button variant="outline" onClick={() => onOpenChange(false)} disabled={saving}>
            {tfNow("common.cancel", "취소")}
          </Button>
          <Button onClick={() => void save()} disabled={saving}>
            {saving ? <Loader2Icon className="animate-spin" /> : <SaveIcon />} {tfNow("common.save", "저장")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
