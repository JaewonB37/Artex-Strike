"use client";

import * as React from "react";

import { ArrowDownIcon, ArrowUpIcon, PlusIcon } from "lucide-react";
import { toast } from "sonner";

import { TrafficEvidenceViewer } from "@/components/traffic-evidence-viewer";
import { TrafficPickerDialog } from "@/components/traffic-picker-dialog";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Empty, EmptyDescription, EmptyHeader, EmptyTitle } from "@/components/ui/empty";
import { Field, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Select, SelectContent, SelectGroup, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { Textarea } from "@/components/ui/textarea";
import { api } from "@/lib/api";
import { tfNow } from "@/lib/i18n/now";
import type { FindingTraffic, FindingTrafficBinding, TrafficEvidenceRole } from "@/lib/types";

const ROLES: Record<TrafficEvidenceRole, string> = {
  baseline: tfNow("findings.i086", "정상 대조"),
  proof: tfNow("findings.i087", "취약점 증명"),
  verification: tfNow("findings.i088", "보충 검증"),
  supporting: tfNow("findings.i089", "보조 증거"),
};

export function FindingTrafficPanel({
  findingId,
  contextTask,
  readOnly,
  onChanged,
}: {
  findingId: string;
  contextTask?: string;
  readOnly?: boolean;
  onChanged: () => void;
}) {
  const [data, setData] = React.useState<FindingTraffic | null>(null);
  const [error, setError] = React.useState("");
  const [adding, setAdding] = React.useState(false);
  const [preview, setPreview] = React.useState<string | null>(null);
  const [editing, setEditing] = React.useState<FindingTrafficBinding | null>(null);
  const [role, setRole] = React.useState<TrafficEvidenceRole>("supporting");
  const [note, setNote] = React.useState("");
  const [busy, setBusy] = React.useState(false);
  const [reload, setReload] = React.useState(0);
  // 기본으로 접어 둔다. 페이지를 읽는 순서가 「결론 → 보고서 → 패킷 세부」이므로 필요할 때 펼친다(v0.4.11).
  const [open, setOpen] = React.useState(false);
  // biome-ignore lint/correctness/useExhaustiveDependencies: retry token intentionally refreshes this request.
  React.useEffect(() => {
    let active = true;
    setData(null);
    setError("");
    api
      .findingTraffic(findingId, contextTask)
      .then((value) => {
        if (active) setData(value);
      })
      .catch((e: Error) => {
        if (active) setError(e.message);
      });
    return () => {
      active = false;
    };
  }, [findingId, contextTask, reload]);

  async function mutate(action: () => Promise<FindingTraffic>) {
    setBusy(true);
    try {
      setData(await action());
      setEditing(null);
      onChanged();
      toast.success(tfNow("findings.i090", "트래픽 증거 업데이트됨"));
    } catch (e) {
      toast.error((e as Error).message);
      setReload((n) => n + 1);
    } finally {
      setBusy(false);
    }
  }

  function move(index: number, delta: number) {
    if (!data) return;
    const ids = data.bindings.map((b) => b.id);
    [ids[index], ids[index + delta]] = [ids[index + delta], ids[index]];
    void mutate(() => api.orderFindingTraffic(findingId, ids, data.version, contextTask));
  }

  return (
    <>
      <Card>
        <CardHeader>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <CardTitle>{tfNow("tasks.i465", "관련 트래픽")} {data ? `(${data.bindings.length})` : ""}</CardTitle>
            <div className="flex items-center gap-2">
              <Button variant="outline" size="sm" disabled={!data} onClick={() => setOpen((o) => !o)}>
                {open ? tfNow("common.collapse", "접기") : tfNow("findings.i091", "상세 트래픽 보기")}
              </Button>
              {!readOnly ? (
                <Button variant="outline" size="sm" disabled={!data || busy} onClick={() => setAdding(true)}>
                  <PlusIcon data-icon="inline-start" />
                  {tfNow("traffic.i039", "트래픽 바인딩")}
                </Button>
              ) : (
                <Badge variant="outline">{tfNow("findings.i092", "상속 증거 · 읽기 전용")}</Badge>
              )}
            </div>
          </div>
          <CardDescription>
            {tfNow("findings.i093", "요청과 응답을 재현 순서로 정리합니다. 원본 트래픽을 정리해도 바인딩된 증거는 유지됩니다.")}
          </CardDescription>
        </CardHeader>
        {open && (
          <CardContent className="flex flex-col gap-3">
            {error ? (
              <Alert variant="destructive">
                <AlertDescription>
                  {error}
                  <Button variant="link" onClick={() => setReload((n) => n + 1)}>
                    {tfNow("common.retry", "재시도")}
                  </Button>
                </AlertDescription>
              </Alert>
            ) : null}
            {!data ? (
              <Skeleton className="h-28 w-full" />
            ) : data.bindings.length === 0 ? (
              <Empty>
                <EmptyHeader>
                  <EmptyTitle>{tfNow("findings.i094", "연결된 트래픽 없음")}</EmptyTitle>
                  <EmptyDescription>
                    {tfNow("findings.i095", "정상 대조, 취약점 증명, 보충 검증 요청을 바인딩할 수 있습니다.")}
                  </EmptyDescription>
                </EmptyHeader>
              </Empty>
            ) : (
              data.bindings.map((b, index) => (
                <div key={b.id} className="flex min-w-0 flex-col gap-2 rounded-md border p-3">
                  <div className="flex flex-wrap items-center gap-2">
                    <Badge variant="outline">
                      {index + 1}. {ROLES[b.role]}
                    </Badge>
                    <Badge variant="secondary">
                      {b.snapshot.method} · {b.snapshot.status}
                    </Badge>
                    <span className="text-muted-foreground text-xs">{tfNow("traffic.i072", "증거 #")}{b.id}</span>
                  </div>
                  <Button
                    variant="link"
                    className="h-auto justify-start whitespace-normal p-0 text-left"
                    onClick={() => setPreview(b.id)}
                  >
                    <span className="break-all font-mono text-xs">{b.snapshot.url}</span>
                  </Button>
                  {b.note ? <p className="whitespace-pre-wrap text-sm">{b.note}</p> : null}
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <span className="text-muted-foreground text-xs">
                      {new Date(b.snapshot.captured_at * 1000).toLocaleString("zh-CN")}
                    </span>
                    <div className="flex flex-wrap gap-1">
                      <Button variant="outline" size="sm" onClick={() => setPreview(b.id)}>
                        {tfNow("traffic.i073", "패킷 보기")}
                      </Button>
                      {!readOnly ? (
                        <>
                          <Button
                            variant="ghost"
                            size="sm"
                            disabled={busy}
                            onClick={() => {
                              setEditing(b);
                              setRole(b.role);
                              setNote(b.note);
                            }}
                          >
                            {tfNow("traffic.i074", "설명 편집")}
                          </Button>
                          <Button
                            variant="ghost"
                            size="icon-sm"
                            aria-label={tfNow("findings.i096", "증거 {id} 위로", { id: b.id })}
                            disabled={busy || index === 0}
                            onClick={() => move(index, -1)}
                          >
                            <ArrowUpIcon />
                          </Button>
                          <Button
                            variant="ghost"
                            size="icon-sm"
                            aria-label={tfNow("findings.i097", "증거 {id} 아래로", { id: b.id })}
                            disabled={busy || index === data.bindings.length - 1}
                            onClick={() => move(index, 1)}
                          >
                            <ArrowDownIcon />
                          </Button>
                          <Button
                            variant="ghost"
                            size="sm"
                            disabled={busy}
                            onClick={() =>
                              void mutate(() => api.removeFindingTraffic(findingId, b.id, data.version, contextTask))
                            }
                          >
                            {tfNow("traffic.i075", "바인딩 해제")}
                          </Button>
                        </>
                      ) : null}
                    </div>
                  </div>
                </div>
              ))
            )}
          </CardContent>
        )}
      </Card>
      {adding && data ? (
        <TrafficPickerDialog
          findingId={findingId}
          contextTask={contextTask}
          bound={data.bindings}
          onClose={() => setAdding(false)}
          onBound={() => {
            setReload((n) => n + 1);
            onChanged();
          }}
        />
      ) : null}
      <TrafficEvidenceViewer
        findingId={findingId}
        bindingId={preview}
        contextTask={contextTask}
        onClose={() => setPreview(null)}
      />
      <Dialog
        open={editing !== null}
        onOpenChange={(open) => {
          if (!open && !busy) setEditing(null);
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{tfNow("findings.i098", "트래픽 증거 편집")}</DialogTitle>
            <DialogDescription>{tfNow("findings.i099", "이 요청/응답 세트가 취약점 결론을 어떻게 뒷받침하는지 설명하세요.")}</DialogDescription>
          </DialogHeader>
          <FieldGroup>
            <Field>
              <FieldLabel htmlFor="evidence-role">{tfNow("he.colUsage", "용도")}</FieldLabel>
              <Select value={role} onValueChange={(v) => setRole(v as TrafficEvidenceRole)}>
                <SelectTrigger id="evidence-role">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectGroup>
                    {Object.entries(ROLES).map(([value, label]) => (
                      <SelectItem key={value} value={value}>
                        {label}
                      </SelectItem>
                    ))}
                  </SelectGroup>
                </SelectContent>
              </Select>
            </Field>
            <Field>
              <FieldLabel htmlFor="evidence-note">{tfNow("findings.i100", "증거 설명")}</FieldLabel>
              <Textarea id="evidence-note" value={note} onChange={(e) => setNote(e.target.value)} />
            </Field>
          </FieldGroup>
          <DialogFooter>
            <Button variant="outline" disabled={busy} onClick={() => setEditing(null)}>
              {tfNow("common.cancel", "취소")}
            </Button>
            <Button
              disabled={busy || !editing || !data}
              onClick={() => {
                if (editing && data)
                  void mutate(() =>
                    api.editFindingTraffic(findingId, editing.id, data.version, { role, note }, contextTask),
                  );
              }}
            >
              {tfNow("traffic.i076", "설명 저장")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}
