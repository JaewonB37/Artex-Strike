"use client";

import * as React from "react";
import { tfNow } from "@/lib/i18n/now";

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

/**
 * 앱 내부 확인 상자(window.confirm 대체).
 *
 * window.confirm을 쓰지 않는 이유:
 *   - 네이티브 대화상자는 브라우저의 외관과 언어를 써서 제품 화면과 완전히 동떨어진다.
 *   - Chrome의 「이 페이지에서 추가 대화상자를 만들지 못하도록 차단」은 confirm()이 바로 false를 반환하게 만들어,
 *     호출자에게는 "눌러도 반응이 없는" 것처럼 보인다(관계도/LLM 라우팅 회귀 테스트에서 겪음).
 *   - 네이티브 대화상자는 모바일의 일부 브라우저가 고쳐 쓰므로 문구와 버튼 순서를 제어할 수 없다.
 *
 * 사용법:
 *   const confirm = useConfirm();
 *   if (!(await confirm({ title: "삭제할까요?", destructive: true }))) return;
 *
 * ConfirmProvider가 트리에 있어야 한다(루트 레이아웃에 이미 걸려 있음).
 */
export interface ConfirmOptions {
  title: string;
  /** \n 줄바꿈을 지원한다(pre-line으로 렌더링). 서식 있는 텍스트가 필요하면 ReactNode를 전달한다. */
  description?: React.ReactNode;
  confirmText?: string;
  cancelText?: string;
  /** 위험한 동작: 확인 버튼이 빨간색이 되고 기본 포커스가 "취소"에 놓인다. */
  destructive?: boolean;
  /** 설명이 길면(예: 영향받는 Agent를 줄줄이 나열) max-w-lg로 넓혀 좁은 띠처럼 눌리지 않게 한다. */
  wide?: boolean;
}

type ConfirmFn = (options: ConfirmOptions) => Promise<boolean>;

const ConfirmContext = React.createContext<ConfirmFn | null>(null);

export function ConfirmProvider({ children }: { children: React.ReactNode }) {
  const [options, setOptions] = React.useState<ConfirmOptions | null>(null);
  const resolverRef = React.useRef<((ok: boolean) => void) | null>(null);
  const cancelRef = React.useRef<HTMLButtonElement>(null);

  const confirm = React.useCallback<ConfirmFn>((next) => {
    // 이전 것이 결론 나기 전에 새 호출이 덮어쓰면, 먼저 이전 것을 "취소"로 끝내 호출자가 영원히 기다리지 않게 한다.
    resolverRef.current?.(false);
    setOptions(next);
    return new Promise<boolean>((resolve) => {
      resolverRef.current = resolve;
    });
  }, []);

  const settle = React.useCallback((ok: boolean) => {
    const resolve = resolverRef.current;
    resolverRef.current = null;
    setOptions(null);
    resolve?.(ok);
  }, []);

  // 언마운트할 때 아직 대기 중인 호출자를 "취소"로 끝낸다. 그러지 않으면 그 await는 영원히 반환되지 않는다.
  React.useEffect(
    () => () => {
      resolverRef.current?.(false);
      resolverRef.current = null;
    },
    [],
  );

  // 닫힘 애니메이션 동안 options는 이미 null이지만 내용은 수십 밀리초 더 렌더링해야 한다.
  // 마지막 옵션으로 렌더링하여 제목/설명이 사라질 때 빈 화면으로 깜빡이지 않게 한다.
  const lastRef = React.useRef<ConfirmOptions | null>(null);
  if (options) lastRef.current = options;
  const view = options ?? lastRef.current;

  const destructive = view?.destructive === true;
  const hasDescription = view?.description !== undefined && view?.description !== null && view?.description !== "";

  return (
    <ConfirmContext.Provider value={confirm}>
      {children}
      <AlertDialog
        open={options !== null}
        onOpenChange={(open) => {
          if (!open) settle(false);
        }}
      >
        <AlertDialogContent
          // 기본 크기의 max-w는 data-[size=default] 변형에 있어 단독 max-w-*보다 명시도가 높다.
          // 그래서 너비를 넓힐 때도 같은 접두사를 붙여야 적용된다.
          className={view?.wide ? "data-[size=default]:max-w-md data-[size=default]:sm:max-w-lg" : undefined}
          // 설명이 없으면 aria-describedby를 만들지 않는다(Radix는 설명이 없으면 경고함).
          {...(hasDescription ? {} : { "aria-describedby": undefined })}
          onOpenAutoFocus={(event) => {
            // 위험한 동작의 기본 포커스는 "취소"에 준다. 실수로 Enter를 눌러 무언가가 삭제되면 안 된다.
            if (!destructive) return;
            event.preventDefault();
            cancelRef.current?.focus();
          }}
        >
          <AlertDialogHeader>
            <AlertDialogTitle>{view?.title ?? ""}</AlertDialogTitle>
            {hasDescription ? (
              <AlertDialogDescription className="whitespace-pre-line">{view?.description}</AlertDialogDescription>
            ) : null}
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel ref={cancelRef} onClick={() => settle(false)}>
              {view?.cancelText ?? tfNow("common.cancel", "취소")}
            </AlertDialogCancel>
            <AlertDialogAction
              variant={destructive ? "destructive-solid" : "default"}
              onClick={() => settle(true)}
            >
              {view?.confirmText ?? tfNow("shell.i146", "확인")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </ConfirmContext.Provider>
  );
}

export function useConfirm(): ConfirmFn {
  const ctx = React.useContext(ConfirmContext);
  if (!ctx) throw new Error(tfNow("shell.i147", "useConfirm은 ConfirmProvider 내부에서 사용해야 합니다(루트 레이아웃에 마운트됨)"));
  return ctx;
}
