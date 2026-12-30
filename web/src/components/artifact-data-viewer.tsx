"use client";

// ArtifactDataViewer(v0.4.41): 데이터류 증거(JSON/JSONL/CSV/TSV/텍스트)의 온라인 뷰어.
// 이전에는 이런 파일을 다운로드만 할 수 있고 페이지에서는 아무것도 보이지 않았다. 「데이터를 가져와 보여 주기」의 핵심 공백이었다.
// 구조화된 데이터는 표로(열=필드, 행=레코드, 상한 100행), 텍스트는 고정폭 pre로 렌더링하며,
// 초과분은 「원본 다운로드」로 전체를 받도록 안내한다.

import * as React from "react";

import { DownloadIcon, Loader2Icon } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { api } from "@/lib/api";
import { tfNow } from "@/lib/i18n/now";
import type { TaskArtifact } from "@/lib/types";

interface DataPreview {
  type: "json" | "jsonl" | "csv" | "text";
  name: string;
  kind: string;
  bound_finding: number;
  total_rows: number;
  truncated: boolean;
  columns?: string[];
  rows?: unknown[][];
  text?: string;
  total_size: number;
}

export function useArtifactDataPreview(taskId: string, artifact: TaskArtifact | null, open: boolean) {
  const [data, setData] = React.useState<DataPreview | null>(null);
  const [loading, setLoading] = React.useState(false);
  const [error, setError] = React.useState("");

  React.useEffect(() => {
    if (!open || !artifact) {
      setData(null);
      setError("");
      return;
    }
    let disposed = false;
    setLoading(true);
    api
      .artifactDataPreview(taskId, artifact.id)
      .then((d) => {
        if (!disposed) setData(d);
      })
      .catch((e) => {
        if (!disposed) setError((e as Error).message);
      })
      .finally(() => {
        if (!disposed) setLoading(false);
      });
    return () => {
      disposed = true;
    };
  }, [artifact, open, taskId]);

  return { data, loading, error };
}

export function ArtifactDataCells({
  data,
  loading,
  error,
}: {
  data: DataPreview | null;
  loading: boolean;
  error: string;
}) {
  if (loading) {
    return (
      <div className="flex items-center justify-center gap-2 py-10 text-muted-foreground text-sm">
        <Loader2Icon className="size-4 animate-spin" /> {tfNow("common.loading", "불러오는 중…")}
      </div>
    );
  }
  if (error) {
    return <p className="py-6 text-center text-destructive text-sm">{error}</p>;
  }
  if (!data) return null;

  if (data.type === "json" || data.type === "csv" || data.type === "jsonl") {
    const columns = data.columns ?? [];
    return (
      <div className="flex flex-col gap-2">
        <div className="flex flex-wrap items-center gap-2 text-muted-foreground text-xs">
          <span>
            {tfNow("common.total", "총")} {data.total_rows} {tfNow("prox.i218", "좋아요")}{data.truncated ? tfNow("shell.i065", "(처음 100줄 미리보기)") : ""}
          </span>
          <span>· {columns.length} {tfNow("shell.i251", "열")}</span>
        </div>
        <div className="max-h-[58vh] overflow-auto rounded-md border">
          <table className="w-full border-collapse text-xs">
            <thead className="sticky top-0 bg-muted">
              <tr>
                <th className="border-b px-2 py-1.5 text-left font-medium text-muted-foreground">#</th>
                {columns.map((c) => (
                  <th key={c} className="border-b px-2 py-1.5 text-left font-medium whitespace-nowrap">
                    {c}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {(data.rows ?? []).map((row, i) => (
                <tr key={i} className="hover:bg-muted/40">
                  <td className="border-b px-2 py-1 text-muted-foreground tabular-nums">{i + 1}</td>
                  {columns.map((c, ci) => (
                    <td
                      key={c}
                      className="max-w-[20rem] truncate border-b px-2 py-1 font-mono"
                      title={String(row[ci] ?? "")}
                    >
                      {row[ci] === null || row[ci] === undefined ? "—" : String(row[ci])}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </div>
    );
  }

  return (
    <div className="flex flex-col gap-2">
      <div className="text-muted-foreground text-xs">
        {tfNow("common.total", "총")} {data.total_rows} {tfNow("prox.i218", "좋아요")}{data.truncated ? tfNow("shell.i066", "(처음 200줄 미리보기)") : ""}
      </div>
      <pre className="max-h-[58vh] overflow-auto rounded-md border bg-muted/30 p-3 font-mono text-xs whitespace-pre-wrap">
        {data.text}
      </pre>
    </div>
  );
}

export function ArtifactDataViewerDialog({
  taskId,
  artifact,
  open,
  onClose,
}: {
  taskId: string;
  artifact: TaskArtifact | null;
  open: boolean;
  onClose: () => void;
}) {
  const { data, loading, error } = useArtifactDataPreview(taskId, artifact, open);
  return (
    <Dialog open={open} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="flex max-h-[85vh] flex-col sm:max-w-4xl">
        <DialogHeader>
          <DialogTitle className="break-all pr-6 text-base">{artifact?.note || artifact?.name}</DialogTitle>
          <DialogDescription className="break-all">
            {artifact?.name}
            {data ? ` · ${data.type.toUpperCase()} · ${(data.total_size / 1024).toFixed(0)}KB` : ""}
          </DialogDescription>
        </DialogHeader>
        <ArtifactDataCells data={data} loading={loading} error={error} />
        {artifact ? (
          <div className="flex justify-end">
            <Button size="sm" variant="outline" asChild>
              <a href={`${api.artifactUrl(taskId, artifact.id)}?download=1`}>
                <DownloadIcon data-icon="inline-start" /> {tfNow("shell.i148", "원본 다운로드")}
              </a>
            </Button>
          </div>
        ) : null}
      </DialogContent>
    </Dialog>
  );
}
