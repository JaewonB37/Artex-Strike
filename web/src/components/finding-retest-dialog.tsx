"use client";

import * as React from "react";

import { RotateCcwIcon } from "lucide-react";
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
import { Field, FieldDescription, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Spinner } from "@/components/ui/spinner";
import { Textarea } from "@/components/ui/textarea";
import { api } from "@/lib/api";
import { tfNow } from "@/lib/i18n/now";
import type { FindingRetest } from "@/lib/types";

interface FindingRetestDialogProps {
  findingId: string;
  findingName?: string;
  onClose: () => void;
  onStarted?: (retest: FindingRetest) => void;
}

// 열려 있을 때만 마운트하고 닫으면 설명을 비운다. 목록과 상세가 제출 잠금과 오류 처리를 공유하며, 시작한 뒤에는 현재 페이지에 머문다.
export function FindingRetestDialog({ findingId, findingName, onClose, onStarted }: FindingRetestDialogProps) {
  const notesId = React.useId();
  const [notes, setNotes] = React.useState("");
  const [submitting, setSubmitting] = React.useState(false);
  const submitLock = React.useRef(false);

  async function start() {
    if (submitLock.current) return;
    submitLock.current = true;
    setSubmitting(true);
    try {
      const result = await api.startFindingRetest(findingId, notes.trim());
      onStarted?.(result.retest);
      onClose();
      toast.success(
        result.created
          ? tfNow("findings.i069", "재테스트 시작됨 — 「재테스트 중」을 클릭해 세션 보기")
          : tfNow("findings.i070", "이 취약점은 재테스트 중 — 기존 세션 보기"),
      );
    } catch (e) {
      toast.error(tfNow("findings.i071", "재테스트 시작 실패: {message}", { message: (e as Error).message }));
    } finally {
      submitLock.current = false;
      setSubmitting(false);
    }
  }

  return (
    <Dialog open onOpenChange={(open) => !open && !submitLock.current && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{tfNow("shell.i256", "취약점 # 재테스트")}{findingId}</DialogTitle>
          <DialogDescription className="break-words">
            {findingName ? <span className="mb-2 block">{findingName}</span> : null}
            {tfNow("shell.i257", "재테스트 에이전트는 원래의 증거와 테스트 제약 조건을 읽고 독립적인 세션에서 대상 검증을 수행합니다. 재테스트가 성공적으로 완료되고 수정 사항이 확인되면 취약점 상태가 자동으로 \"Fixed\"로 변경되고 다른 결론은 원래 상태로 유지됩니다.")}
          </DialogDescription>
        </DialogHeader>
        <FieldGroup>
          <Field data-disabled={submitting}>
            <FieldLabel htmlFor={notesId}>{tfNow("findings.i072", "추가 설명(선택)")}</FieldLabel>
            <Textarea
              id={notesId}
              value={notes}
              maxLength={4000}
              rows={4}
              disabled={submitting}
              onChange={(e) => setNotes(e.target.value)}
              placeholder={tfNow("findings.i073", "예: 원래 테스트 계정으로 원래 인터페이스 검증, 수정 버전은 v2.")}
            />
            <FieldDescription>{tfNow("findings.i074", "수정 버전, 테스트 조건 또는 이번 제한을 추가할 수 있습니다.")}</FieldDescription>
          </Field>
        </FieldGroup>
        <DialogFooter>
          <Button variant="outline" disabled={submitting} onClick={onClose}>
            {tfNow("common.cancel", "취소")}
          </Button>
          <Button disabled={submitting} onClick={() => void start()}>
            {submitting ? <Spinner data-icon="inline-start" /> : <RotateCcwIcon data-icon="inline-start" />}
            {submitting ? tfNow("findings.i075", "생성 중…") : tfNow("findings.i076", "재테스트 시작")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
