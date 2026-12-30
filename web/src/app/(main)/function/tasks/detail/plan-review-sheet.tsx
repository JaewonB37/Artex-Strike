"use client";

import * as React from "react";

import { BrainIcon, Loader2Icon, PauseIcon, PlayIcon, SendIcon } from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { ScrollArea } from "@/components/ui/scroll-area";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Spinner } from "@/components/ui/spinner";
import { Textarea } from "@/components/ui/textarea";
import { api } from "@/lib/api";
import { shouldSubmitOnKey, useChatSendMode } from "@/lib/chat-send-mode";
import { tfNow } from "@/lib/i18n/now";
import type { Activity, PlanReviewState } from "@/lib/types";

// PlanReviewSheet is the task-level “계획 교정” drawer: it shows the current plan
// snapshot above a task-bound conversation with the planreview agent. The agent
// has no execution/frontier tools — it can only re-rank, pause/resume, steer,
// kill, and hand proposals to the planner.
export function PlanReviewSheet({
  taskId,
  open,
  onOpenChange,
}: {
  taskId: string;
  open: boolean;
  onOpenChange: (v: boolean) => void;
}) {
  const [state, setState] = React.useState<PlanReviewState | null>(null);
  const [items, setItems] = React.useState<Activity[]>([]);
  const [cursor, setCursor] = React.useState(0);
  const [running, setRunning] = React.useState(false);
  const [loading, setLoading] = React.useState(false);
  const [text, setText] = React.useState("");
  const [sending, setSending] = React.useState(false);
  const sendMode = useChatSendMode();
  const convId = state?.conversation?.id ?? 0;

  const load = React.useCallback(async () => {
    setLoading(true);
    try {
      const st = await api.startTaskPlanReview(taskId);
      setState(st);
      if (st.conversation) {
        const r = await api.conversationMessages(st.conversation.id, 0);
        setItems(r.items);
        setCursor(r.cursor);
        setRunning(r.running);
      }
    } catch (e) {
      toast.error(e instanceof Error ? e.message : tfNow("tasks.i337", "계획 교정 세션 로드 실패"));
    } finally {
      setLoading(false);
    }
  }, [taskId]);

  React.useEffect(() => {
    if (!open) return;
    void load();
  }, [open, load]);

  // Tail while a turn runs; the same endpoint is cheap and returns only new steps.
  React.useEffect(() => {
    if (!open || !convId || !running) return;
    const t = window.setInterval(() => {
      void api
        .conversationMessages(convId, cursor)
        .then((r) => {
          if (r.items.length) setItems((prev) => [...prev, ...r.items]);
          setCursor(r.cursor);
          setRunning(r.running);
        })
        .catch(() => undefined);
    }, 2000);
    return () => window.clearInterval(t);
  }, [open, convId, running, cursor]);

  const send = async () => {
    const msg = text.trim();
    if (!msg || !convId || sending) return;
    setSending(true);
    try {
      await api.sendConversationMessage(convId, msg);
      setText("");
      const r = await api.conversationMessages(convId, cursor);
      if (r.items.length) setItems((prev) => [...prev, ...r.items]);
      setCursor(r.cursor);
      setRunning(true);
    } catch (e) {
      toast.error(e instanceof Error ? e.message : tfNow("tasks.i338", "전송 실패"));
    } finally {
      setSending(false);
    }
  };

  const snap = state?.snapshot;

  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent side="right" className="flex w-full flex-col gap-0 p-0 sm:max-w-xl">
        <SheetHeader className="border-b px-4 py-3">
          <SheetTitle className="flex items-center gap-2">
            <BrainIcon className="size-4" /> {tfNow("tasks.planReview", "계획 수정")}
          </SheetTitle>
          <SheetDescription>
            {tfNow("tasks.i605", "기존 계획만 조정: 우선순위/복구 일시중단/수정 종료/새로운 방향 제안. 인텐트는 직접 생성되지 않으며 플래너가 유일한 디스패처로 남아 있습니다.")}
          </SheetDescription>
        </SheetHeader>

        {snap && (
          <div className="border-b px-4 py-3">
            {snap.goal && <p className="mb-2 line-clamp-2 text-muted-foreground text-xs">{tfNow("tasks.i606", "목표:")}{snap.goal}</p>}
            <div className="flex flex-wrap gap-1.5">
              {snap.goals.map((g) => (
                <Badge key={g.id} variant={g.state === "met" ? "default" : "secondary"} className="max-w-full truncate">
                  {g.text || tfNow("tasks.i339", "목표 #{id}", { id: g.id })} · {g.state}
                </Badge>
              ))}
              {snap.goals.length === 0 && (
                <span className="text-muted-foreground text-xs">{tfNow("tasks.i340", "목표 없음")}</span>
              )}
            </div>
            <div className="mt-2 flex flex-col gap-1">
              {snap.intents.slice(0, 8).map((it) => (
                <div key={it.id} className="flex min-w-0 items-center gap-2 text-xs">
                  <Badge variant="outline" className="shrink-0 font-mono">
                    #{it.id} · P{it.priority}
                  </Badge>
                  <Badge
                    variant={it.state === "running" ? "default" : it.state === "paused" ? "outline" : "secondary"}
                    className="shrink-0"
                  >
                    {it.state === "running" ? (
                      <PlayIcon className="size-3" />
                    ) : it.state === "paused" ? (
                      <PauseIcon className="size-3" />
                    ) : null}
                    {it.state}
                  </Badge>
                  <span className="min-w-0 truncate" title={it.summary}>
                    {it.summary}
                  </span>
                </div>
              ))}
              {snap.intents.length === 0 && (
                <span className="text-muted-foreground text-xs">
                  {tfNow("tasks.i341", "수령 대기/실행 중인 인텐트 없음")}
                </span>
              )}
            </div>
          </div>
        )}

        <ScrollArea className="min-h-0 flex-1">
          <div className="flex flex-col gap-2 px-4 py-3">
            {loading && (
              <div className="flex items-center gap-2 text-muted-foreground text-xs">
                <Spinner /> {tfNow("tasks.i607", "계획 현황 로딩 중…")}
              </div>
            )}
            {items.map((it) => (
              <div
                key={it.seq}
                className={
                  it.kind === "user"
                    ? "ml-8 rounded-lg bg-primary/10 px-3 py-2 text-sm"
                    : it.kind === "plan_change"
                      ? "rounded-md border border-dashed px-3 py-2 text-xs"
                      : "rounded-md bg-muted/60 px-3 py-2 text-sm"
                }
              >
                <div className="mb-0.5 flex items-center gap-2 text-muted-foreground text-[11px]">
                  <span>{it.worker || it.kind}</span>
                  {it.tool && <span className="font-mono">{it.tool}</span>}
                  {it.kind === "plan_change" && <Badge variant="outline">{tfNow("tasks.i342", "계획 변경")}</Badge>}
                </div>
                <div className="whitespace-pre-wrap break-words">{it.summary}</div>
              </div>
            ))}
            {running && (
              <div className="flex items-center gap-2 text-muted-foreground text-xs">
                <Loader2Icon className="size-3 animate-spin" /> {tfNow("tasks.i608", "플래너 분석 중…")}
              </div>
            )}
          </div>
        </ScrollArea>

        <div className="border-t px-4 py-3">
          <Textarea
            value={text}
            onChange={(e) => setText(e.target.value)}
            onKeyDown={(e) => {
              if (shouldSubmitOnKey(e, sendMode)) {
                e.preventDefault();
                void send();
              }
            }}
            placeholder={tfNow(
              "tasks.i343",
              "예: 저가치 방향 먼저 중지, 권한 상승 우선순위를 9로; /api/admin 무인증 접근 방향도 추가",
            )}
            rows={3}
            className="resize-none"
          />
          <div className="mt-2 flex items-center justify-between">
            <span className="text-muted-foreground text-xs">
              {tfNow("tasks.i344", "계획 어시스턴트는 이 작업의 계획을 읽고 쓸 수 있지만 대상 작업은 실행 안 함.")}
            </span>
            <Button size="sm" onClick={() => void send()} disabled={!text.trim() || sending || !convId}>
              {sending ? <Spinner data-icon="inline-start" /> : <SendIcon className="size-4" />}
              {tfNow("tasks.i609", "보내기")}
            </Button>
          </div>
        </div>
      </SheetContent>
    </Sheet>
  );
}
