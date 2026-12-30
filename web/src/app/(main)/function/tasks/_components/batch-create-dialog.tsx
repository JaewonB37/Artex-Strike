"use client";

import * as React from "react";

import { ListPlusIcon } from "lucide-react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { api } from "@/lib/api";
import { tfNow } from "@/lib/i18n/now";

// 작업 일괄 생성(S2, 내부 버전에서 이관): 한 줄에 대상 하나. 줄 안에서 "설명 | 목표"로 공유 목표를 덮어쓸 수 있다.
// 한 건씩 생성하며 하나가 실패해도 다른 항목에 영향을 주지 않는다. 생성 후에는 단일 작업과 같은 launchTask를 사용한다.
export function BatchCreateDialog({ onCreated }: { onCreated: () => void }) {
  const [open, setOpen] = React.useState(false);
  const [text, setText] = React.useState("");
  const [sharedGoal, setSharedGoal] = React.useState("");
  const [autopilot, setAutopilot] = React.useState(false);
  const [busy, setBusy] = React.useState(false);

  const lines = text
    .split("\n")
    .map((l) => l.trim())
    .filter(Boolean);

  const submit = async () => {
    if (lines.length === 0) {
      toast.error(tfNow("tasks.i001", "최소 한 줄의 대상을 입력하세요"));
      return;
    }
    const items = lines.map((line) => {
      const [description, goal] = line.split("|").map((x) => x.trim());
      return { description, goal: goal || undefined };
    });
    setBusy(true);
    try {
      const r = await api.createTasksBatch({ items, shared_goal: sharedGoal.trim() || undefined, autopilot });
      const failed = r.items.filter((i) => i.error);
      if (failed.length) {
        toast.warning(
          tfNow("tasks.i002", "{created}/{total}개 생성; 실패: {join}", {
            created: r.created,
            total: r.total,
            join: failed
              .slice(0, 3)
              .map((f) => `#${f.index + 1} ${f.error}`)
              .join("；"),
          }),
        );
      } else {
        toast.success(tfNow("tasks.i003", "{created}개 작업 생성됨", { created: r.created }));
      }
      setOpen(false);
      setText("");
      onCreated();
    } catch (e) {
      toast.error(tfNow("tasks.i004", "일괄 생성 실패: {e}", { e: String(e) }));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger asChild>
        <Button size="sm" variant="outline">
          <ListPlusIcon className="size-4" /> {tfNow("tasks.i005", "작업 일괄 생성")}
        </Button>
      </DialogTrigger>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{tfNow("tasks.i005", "작업 일괄 생성")}</DialogTitle>
          <DialogDescription>
            {tfNow("tasks.i748", "한 줄에 하나의 목표가 있으며 \"설명 | 목표\" 형식입니다. 설명만 작성할 때는 아래 공유 목표를 사용하세요. 항목을 하나씩 생성하면 실패한 행이 개별적으로 프롬프트됩니다.")}
          </DialogDescription>
        </DialogHeader>
        <div className="space-y-3">
          <div className="space-y-1.5">
            <Label>{tfNow("tasks.i006", "대상 목록")}</Label>
            <Textarea
              rows={8}
              value={text}
              onChange={(e) => setText(e.target.value)}
              placeholder={tfNow(
                "tasks.i007",
                "https://a.example.com | 이 사이트 관리자 권한 획득\nhttps://b.example.com | 무인증 접근 검증",
              )}
            />
          </div>
          <div className="space-y-1.5">
            <Label>{tfNow("tasks.i008", "공유 목표(선택)")}</Label>
            <Input
              value={sharedGoal}
              onChange={(e) => setSharedGoal(e.target.value)}
              placeholder={tfNow("tasks.i009", "예: 허가 범위 내 취약점 검증 완료")}
            />
          </div>
          <label className="flex items-center gap-2 text-xs text-muted-foreground">
            <input type="checkbox" checked={autopilot} onChange={(e) => setAutopilot(e.target.checked)} />
            {tfNow("tasks.i749", "새로운 과제를 생성하고 즉시 독자적인 발전을 시작하세요")}
          </label>
        </div>
        <DialogFooter>
          <Button variant="outline" onClick={() => setOpen(false)}>
            {tfNow("common.cancel", "취소")}
          </Button>
          <Button onClick={() => void submit()} disabled={busy}>
            {busy
              ? tfNow("tasks.i010", "생성 중…")
              : tfNow("tasks.i011", "{length}개 작업 생성", { length: lines.length })}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
