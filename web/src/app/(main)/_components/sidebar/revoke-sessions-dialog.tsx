"use client";

import * as React from "react";

import { toast } from "sonner";

import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { api } from "@/lib/api";
import { withBase } from "@/lib/base-path";
import { tfNow } from "@/lib/i18n/now";

// 감사 B1: 로그인된 모든 세션(현재 기기 포함)을 취소한다. 관리면의 위험 작업이므로 백엔드가
// confirm:true를 요구하고, 프런트엔드는 여기서 재확인 대화상자를 띄운다. 성공하면 로컬 token을 지우고 로그인 페이지로 이동한다.
export function RevokeSessionsDialog({
  open,
  onOpenChange,
}: {
  readonly open: boolean;
  readonly onOpenChange: (open: boolean) => void;
}) {
  const [busy, setBusy] = React.useState(false);

  function confirm() {
    setBusy(true);
    api
      .revokeAllSessions()
      .then(() => {
        toast.success(tfNow("shell.i013", "모든 세션이 해지되었습니다. 다시 로그인하세요"));
        // 하드 이동으로 완전히 새로운 로그인 상태를 얻는다(token은 이미 무효이며, 남겨 두면 401만 반복된다)
        window.location.href = withBase("/login");
      })
      .catch((err) => toast.error(tfNow("shell.i014", "해지 실패: {message}", { message: (err as Error).message })))
      .finally(() => {
        setBusy(false);
        onOpenChange(false);
      });
  }

  return (
    <AlertDialog open={open} onOpenChange={onOpenChange}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{tfNow("shell.i015", "모든 세션을 해지할까요?")}</AlertDialogTitle>
          <AlertDialogDescription>
            {tfNow("shell.i171", "로그인된 모든 장치(현재 장치 포함)가 로그아웃되며 로그인하려면 새 비밀번호가 필요합니다. 토큰이 유출된 것으로 의심되지만 비밀번호를 변경하고 싶지 않을 때 사용하세요. 비밀번호를 변경하면 이전 세션도 모두 즉시 무효화됩니다.")}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel disabled={busy}>{tfNow("common.cancel", "취소")}</AlertDialogCancel>
          <AlertDialogAction
            disabled={busy}
            variant="destructive-solid"
            onClick={(e) => {
              e.preventDefault();
              confirm();
            }}
          >
            {busy ? tfNow("shell.i016", "해지 중…") : tfNow("shell.i017", "전부 해지")}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
