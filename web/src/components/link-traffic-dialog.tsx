"use client";

import * as React from "react";

import { toast } from "sonner";

import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Field, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { api } from "@/lib/api";
import { tfNow } from "@/lib/i18n/now";
import type { Finding, FindingsPage } from "@/lib/types";
import { displayBuiltinZh } from "@/lib/i18n/builtin-labels";

export function LinkTrafficDialog({
  trafficIds,
  onClose,
  onBound,
}: {
  trafficIds: string[];
  onClose: () => void;
  onBound: () => void;
}) {
  const [query, setQuery] = React.useState("");
  const [page, setPage] = React.useState(1);
  const [data, setData] = React.useState<FindingsPage | null>(null);
  const [selected, setSelected] = React.useState<Finding | null>(null);
  const [error, setError] = React.useState("");
  const [busy, setBusy] = React.useState(false);
  const [loading, setLoading] = React.useState(true);
  React.useEffect(() => {
    let active = true;
    setLoading(true);
    setError("");
    const timer = setTimeout(() => {
      api
        .findingsPage({ page, pageSize: 20, query })
        .then((d) => {
          if (active) setData(d);
        })
        .catch((e: Error) => {
          if (active) setError(e.message);
        })
        .finally(() => {
          if (active) setLoading(false);
        });
    }, 250);
    return () => {
      active = false;
      clearTimeout(timer);
    };
  }, [query, page]);
  async function save() {
    if (!selected?.finding_id) return;
    setBusy(true);
    setError("");
    try {
      await api.bindFindingTraffic(
        selected.finding_id,
        trafficIds.map((traffic_id) => ({ traffic_id })),
      );
      toast.success(
        tfNow("traffic.i026", "{length}개 트래픽을 취약점 #{findingId}에 연결했습니다", {
          length: trafficIds.length,
          findingId: selected.finding_id,
        }),
      );
      onBound();
      onClose();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  }
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !busy) onClose();
      }}
    >
      <DialogContent className="max-h-[90vh] overflow-y-auto sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>{tfNow("traffic.linkFinding", "취약점 연결")}</DialogTitle>
          <DialogDescription>{tfNow("traffic.i077", "선택한")} {trafficIds.length} {tfNow("traffic.i078", "트래픽은 기존 취약점의 증거로 저장됩니다.")}</DialogDescription>
        </DialogHeader>
        <FieldGroup>
          <Field>
            <FieldLabel htmlFor="link-finding-query">{tfNow("traffic.i027", "취약점 찾기")}</FieldLabel>
            <Input
              id="link-finding-query"
              placeholder={tfNow("traffic.i028", "이름 / 요약 / 취약점 유형")}
              value={query}
              onChange={(e) => {
                setQuery(e.target.value);
                setPage(1);
              }}
            />
          </Field>
        </FieldGroup>
        {error ? (
          <Alert variant="destructive">
            <AlertDescription>{error}</AlertDescription>
          </Alert>
        ) : null}
        <div className="flex max-h-[40vh] flex-col gap-2 overflow-auto" aria-busy={loading}>
          {(data?.items ?? []).map((f) => (
            <Button
              key={f.finding_id ?? f.id}
              variant={selected?.finding_id === f.finding_id ? "secondary" : "outline"}
              className="h-auto justify-start whitespace-normal p-3 text-left"
              aria-pressed={selected?.finding_id === f.finding_id}
              disabled={busy || !f.finding_id || f.inherited}
              onClick={() => setSelected(f)}
            >
              <span className="flex min-w-0 flex-col gap-1">
                <span>
                  #{f.finding_id ?? f.id} · {f.name || displayBuiltinZh(f.vulnclass)}
                </span>
                <span className="line-clamp-2 text-muted-foreground text-xs">{f.summary}</span>
              </span>
            </Button>
          ))}
          {!data?.items.length ? (
            <p className="py-6 text-center text-muted-foreground text-sm">
              {loading ? tfNow("common.loading", "불러오는 중…") : tfNow("traffic.i029", "일치하는 취약점 없음, 먼저 등록하세요")}
            </p>
          ) : null}
        </div>
        <div className="flex items-center justify-between gap-2">
          <Button variant="outline" size="sm" disabled={loading || page <= 1} onClick={() => setPage((p) => p - 1)}>
            {tfNow("shell.i023", "이전 페이지")}
          </Button>
          <span className="text-xs">
            {tfNow("sync.i044", "페이지")} {page} {tfNow("traffic.i079", "· 총")} {data?.total ?? 0} {tfNow("traffic.totalUnit", "건")}
          </span>
          <Button
            variant="outline"
            size="sm"
            disabled={loading || page * 20 >= (data?.total ?? 0)}
            onClick={() => setPage((p) => p + 1)}
          >
            {tfNow("shell.i024", "다음 페이지")}
          </Button>
        </div>
        <p className="text-sm">
          {selected
            ? tfNow("traffic.i030", "선택된 취약점: #{findingId} {vulnclass}", {
                findingId: selected.finding_id,
                vulnclass: selected.name || displayBuiltinZh(selected.vulnclass),
              })
            : tfNow("traffic.i031", "취약점을 하나 선택하세요")}
        </p>
        <DialogFooter>
          <Button variant="outline" disabled={busy} onClick={onClose}>
            {tfNow("common.cancel", "취소")}
          </Button>
          <Button disabled={busy || !selected} onClick={() => void save()}>
            {busy ? tfNow("common.saving", "저장 중…") : tfNow("traffic.i032", "연결 확인")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
