"use client";

import { useEffect, useState } from "react";

import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { api } from "@/lib/api";
import { tfNow } from "@/lib/i18n/now";
import type { HostInstallSources, InstallSourcePreset } from "@/lib/types";

const sourceNames: { id: InstallSourcePreset; label: string }[] = [
  { id: "", label: tfNow("he.i006", "시스템 기본") },
  // 중국 미러 (원본):
  // { id: "tencent", label: tfNow("he.i007", "Tencent Cloud 미러") },
  // { id: "tuna", label: tfNow("he.i008", "칭화대 TUNA 미러") },
  { id: "kakao", label: tfNow("he.i007", "카카오 미러") },
];

const publicRepoPattern = /^https:\/\/github\.com\/[A-Za-z0-9-]+\/([A-Za-z0-9._-]+)$/;

const packageManagers = [
  ["apt", "APT（Debian / Ubuntu / Kali）"],
  ["pypi", "PyPI（pip / pipx）"],
] as const;

export function InstallSources({
  sources,
  supported,
  onSaved,
}: {
  sources: HostInstallSources;
  supported: boolean;
  onSaved: (sources: HostInstallSources) => void;
}) {
  const [draft, setDraft] = useState(sources);
  const [saving, setSaving] = useState(false);
  const [gitSource, setGitSource] = useState("github");
  const [repoInput, setRepoInput] = useState("");
  const { apt, pypi } = sources;
  useEffect(() => setDraft({ apt, pypi }), [apt, pypi]);

  const repo = repoInput.trim().replace(/\/$/, "");
  const repoName = publicRepoPattern.exec(repo)?.[1];
  // 중국 프록시 (원본): const gitPrefix = gitSource === "gh-proxy" ? "https://gh-proxy.cn/github/" : "";
  const gitPrefix = "";
  const cloneURL =
    repoName && repoName !== "." && repoName !== ".."
      ? `${gitPrefix}${repo}${repo.endsWith(".git") ? "" : ".git"}`
      : "";
  const dirty = draft.apt !== apt || draft.pypi !== pypi;
  // Allow recovering saved selections after a helper downgrade.
  const canSave = supported || (!draft.apt && !draft.pypi);

  async function save() {
    setSaving(true);
    try {
      onSaved(await api.hostenvSaveSources(draft));
      toast.success(tfNow("he.i009", "설치 소스 저장됨"));
    } catch (error) {
      toast.error(error instanceof Error ? error.message : tfNow("he.i010", "설치 소스 저장 실패"));
    } finally {
      setSaving(false);
    }
  }

  return (
    <section
      aria-labelledby="install-sources-heading"
      className="flex flex-col gap-3 rounded-lg border bg-muted/30 p-3"
    >
      <h2 id="install-sources-heading" className="font-medium text-sm">
        {tfNow("he.i011", "설치 소스")}
      </h2>
      <p className="text-muted-foreground text-xs">
        {tfNow("he.i061", "APT와 PyPI는 각각 미러를 선택할 수 있으며 저장 후 새 도구 설치 작업에 적용됩니다. 설치 에이전트는 개별적으로 설정할 수 있습니다.")}
      </p>
      <div className="flex flex-wrap items-end gap-3">
        {packageManagers.map(([key, label]) => (
          <div key={key} className="flex flex-col gap-1.5">
            <Label htmlFor={`install-source-${key}`} className="text-xs">
              {label}
            </Label>
            <NativeSelect
              id={`install-source-${key}`}
              value={draft[key]}
              disabled={saving || (!supported && !draft[key])}
              onChange={(event) => setDraft({ ...draft, [key]: event.target.value as InstallSourcePreset })}
            >
              {sourceNames.map(({ id, label }) => (
                <NativeSelectOption key={id} value={id} disabled={!supported && id !== ""}>
                  {label}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          </div>
        ))}
        <Button type="button" size="sm" onClick={save} disabled={!dirty || saving || !canSave}>
          {saving ? tfNow("common.saving", "저장 중…") : tfNow("he.i012", "설치 소스 저장")}
        </Button>
      </div>
      {!supported && (
        <p className="text-muted-foreground text-xs">
          {tfNow("he.i013", "APT 또는 PyPI 미러를 선택하려면 설치 소스 옵션을 지원하는 온라인 호스트 어시스턴트가 필요합니다.")}
        </p>
      )}
      <div className="flex flex-col gap-2 border-t pt-3">
        <div className="flex flex-wrap items-center gap-2">
          <Label htmlFor="install-source-git" className="text-xs">
            {tfNow("he.i014", "수동 Git 다운로드")}
          </Label>
          <NativeSelect
            id="install-source-git"
            value={gitSource}
            onChange={(event) => setGitSource(event.target.value)}
          >
            <NativeSelectOption value="github">{tfNow("he.i015", "GitHub 원본")}</NativeSelectOption>
            {/* 중국 프록시 (원본): <NativeSelectOption value="gh-proxy">gh-proxy.cn</NativeSelectOption> */}
          </NativeSelect>
        </div>
        <Input
          aria-label={tfNow("he.i016", "공개 GitHub 저장소 주소")}
          placeholder="https://github.com/owner/repo.git"
          value={repoInput}
          onChange={(event) => setRepoInput(event.target.value)}
          className="font-mono text-xs"
        />
        {repoInput.trim() &&
          (cloneURL ? (
            <Input
              aria-label={tfNow("he.i017", "Git 클론 주소")}
              value={cloneURL}
              readOnly
              onFocus={(event) => event.target.select()}
              className="font-mono text-xs"
            />
          ) : (
            <p className="text-muted-foreground text-xs">{tfNow("he.i018", "공개 저장소의 GitHub HTTPS 주소를 입력하세요.")}</p>
          ))}
        <p className="text-muted-foreground text-xs">
          {tfNow("he.i019", "생성된 주소로 수동 클론하세요. 서드파티 가속은 공개 저장소만 지원합니다.")}
        </p>
      </div>
    </section>
  );
}
