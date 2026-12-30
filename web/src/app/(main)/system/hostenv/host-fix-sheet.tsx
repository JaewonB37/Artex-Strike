"use client";

import * as React from "react";

import { Loader2Icon, SendIcon, WrenchIcon } from "lucide-react";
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
import type { Activity, HostFixState } from "@/lib/types";

// HostFixSheet는 'AI 진단 및 수정' 드로어다(issue #104). 전역 hostfix 세션 +
// 호스트 환경 도구 세 가지(점검 / 일괄 설치 / 진행 상황 조회). 처음 열면 서버가 조립해 둔
// 수정 요청을 자동으로 보내며, 세션은 여러 번 열어도 같은 스레드를 재사용한다.
export function HostFixSheet({
  open,
  onOpenChange,
  missingCount,
}: {
  open: boolean;
  onOpenChange: (v: boolean) => void;
  missingCount: number;
}) {
  const [state, setState] = React.useState<HostFixState | null>(null);
  const [items, setItems] = React.useState<Activity[]>([]);
  const [cursor, setCursor] = React.useState(0);
  const [running, setRunning] = React.useState(false);
  const [loading, setLoading] = React.useState(false);
  const [text, setText] = React.useState("");
  const [sending, setSending] = React.useState(false);
  // first_message는 한 번만 자동 전송한다(다시 열거나 컴포넌트가 다시 마운트돼도 중복 전송하지 않음).
  const autoSentRef = React.useRef(false);
  const sendMode = useChatSendMode();
  const convId = state?.conversation?.id ?? 0;

  const load = React.useCallback(async () => {
    setLoading(true);
    try {
      const st = await api.hostFixStart();
      setState(st);
      if (st.conversation) {
        const r = await api.conversationMessages(st.conversation.id, 0);
        setItems(r.items);
        setCursor(r.cursor);
        setRunning(r.running);
      }
    } catch (e) {
      toast.error(e instanceof Error ? e.message : tfNow("he.i001", "환경 복구 세션 로드 실패"));
    } finally {
      setLoading(false);
    }
  }, []);

  React.useEffect(() => {
    if (!open) return;
    void load();
  }, [open, load]);

  // 새 세션 + 이력 없음: 첫 수정 요청을 자동 전송한다(서버가 점검 결과로 이미 조립해 둠).
  React.useEffect(() => {
    if (!open || !convId || autoSentRef.current || !state?.first_message) return;
    if (items.length > 0) {
      autoSentRef.current = true; // 기존 세션은 이력이 있으므로 다시 보내지 않음
      return;
    }
    autoSentRef.current = true;
    void api
      .sendConversationMessage(convId, state.first_message)
      .then(() => api.conversationMessages(convId, cursor))
      .then((r) => {
        if (r.items.length) setItems((prev) => [...prev, ...r.items]);
        setCursor(r.cursor);
        setRunning(true);
      })
      .catch((e) => toast.error(e instanceof Error ? e.message : tfNow("he.i002", "복구 요청 전송 실패")));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, convId, state?.first_message, items.length]);

  // 턴이 진행되는 동안 tail을 폴링한다. 같은 엔드포인트라 비용이 적고 새 단계만 돌려준다.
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

  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent side="right" className="flex w-full flex-col gap-0 p-0 sm:max-w-xl">
        <SheetHeader className="border-b px-4 py-3">
          <SheetTitle className="flex items-center gap-2">
            <WrenchIcon className="size-4" /> {tfNow("he.i056", "AI 환경 복구")}
          </SheetTitle>
          <SheetDescription>
            {tfNow("he.i057", "수리 보조원은 신체검사 결과를 읽고, 누락된 도구를 일괄 설치하고 결과를 확인합니다. 수동 도구는 수동 명령을 제공합니다. Host Assistant(루트)를 설치하고 신체검사 목록에 있는 도구만 설치합니다.")}
          </SheetDescription>
        </SheetHeader>

        <div className="flex flex-wrap items-center gap-2 border-b px-4 py-2 text-xs">
          <Badge variant="outline">{tfNow("he.i058", "누락 · 자동 설치 가능")} {missingCount} {tfNow("common.items", "건")}</Badge>
          {state?.busy && <Badge variant="secondary">{tfNow("he.i003", "이전 항목 처리 중…")}</Badge>}
        </div>

        <ScrollArea className="min-h-0 flex-1">
          <div className="flex flex-col gap-2 px-4 py-3">
            {loading && (
              <div className="flex items-center gap-2 text-muted-foreground text-xs">
                <Spinner /> {tfNow("he.i059", "복구 세션 여는 중…")}
              </div>
            )}
            {items.map((it) => (
              <div
                key={it.seq}
                className={
                  it.kind === "user"
                    ? "ml-8 rounded-lg bg-primary/10 px-3 py-2 text-sm"
                    : "rounded-md bg-muted/60 px-3 py-2 text-sm"
                }
              >
                <div className="mb-0.5 flex items-center gap-2 text-muted-foreground text-[11px]">
                  <span>{it.worker || it.kind}</span>
                  {it.tool && <span className="font-mono">{it.tool}</span>}
                </div>
                <div className="whitespace-pre-wrap break-words">{it.summary}</div>
              </div>
            ))}
            {running && (
              <div className="flex items-center gap-2 text-muted-foreground text-xs">
                <Loader2Icon className="size-3 animate-spin" /> {tfNow("he.i060", "복구 도우미 처리 중…")}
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
            placeholder={tfNow("he.i004", "예: 먼저 정찰·웹 공격 도구를 설치하고, 방금 실패한 xx 도구를 재시도")}
            rows={3}
            className="resize-none"
          />
          <div className="mt-2 flex items-center justify-between">
            <span className="text-muted-foreground text-xs">
              {tfNow("he.i005", "복구 어시스턴트는 호스트 환경 3개 도구만 사용할 수 있으며 다른 작업은 불가합니다.")}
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
