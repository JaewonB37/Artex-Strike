"use client";

import * as React from "react";

import { RefreshCwIcon } from "lucide-react";

import { isChunkLoadFailure, isNextAssetUrl } from "@/lib/build-policy";
import { isAppDirty } from "@/lib/dirty-state";
import { tfNow } from "@/lib/i18n/now";
import { reloadNow, reloadOnce } from "@/lib/reload-guard";

/**
 * 실제 리소스 로드 실패(스크립트/스타일/chunk)에 대한 폴백.
 *
 * BuildGuard와의 역할 분담: BuildGuard는 "페이지가 오래됐지만 아직 동작하는" 경우를 처리하고, 여기서는 "새 코드가
 * 아예 로드되지 않은" 경우를 처리한다. 동적 import chunk의 404, 진입 스크립트 차단, CSS를 가져오지 못한 경우다.
 * 오프라인일 때는 다시 로드하지 않고(다시 로드해도 또 실패할 뿐) 실패를 화면에 표시하기만 한다.
 */
export function AssetFailureGuard() {
  const [failed, setFailed] = React.useState(false);

  React.useEffect(() => {
    const handle = () => {
      if (typeof navigator !== "undefined" && !navigator.onLine) {
        setFailed(true);
        return;
      }
      // 저장하지 않은 초안이 있으면 사용자의 입력을 빼앗지 않는다. 안내만 하고 다시 로드는 사용자가 누른다.
      if (isAppDirty()) {
        setFailed(true);
        return;
      }
      if (!reloadOnce()) setFailed(true);
    };

    // 리소스 로드 실패는 버블링되지 않으므로 반드시 capture 단계에서 감시해야 한다.
    const onError = (e: Event) => {
      const target = e.target;
      if (target instanceof HTMLScriptElement) {
        if (isNextAssetUrl(target.src)) handle();
        return;
      }
      if (target instanceof HTMLLinkElement) {
        if (isNextAssetUrl(target.href)) handle();
        return;
      }
      const err = e as ErrorEvent;
      if (isChunkLoadFailure(err.message)) handle();
    };

    const onRejection = (e: PromiseRejectionEvent) => {
      const reason = e.reason as { message?: string; name?: string } | string | null | undefined;
      const message = typeof reason === "string" ? reason : (reason?.message ?? "");
      const name = typeof reason === "object" && reason ? reason.name : "";
      if (isChunkLoadFailure(message, name)) handle();
    };

    const onOffline = () => setFailed(false);

    window.addEventListener("error", onError, true);
    window.addEventListener("unhandledrejection", onRejection);
    window.addEventListener("online", onOffline);
    return () => {
      window.removeEventListener("error", onError, true);
      window.removeEventListener("unhandledrejection", onRejection);
      window.removeEventListener("online", onOffline);
    };
  }, []);

  if (!failed) return null;

  return (
    <div
      role="alert"
      className="fixed inset-x-4 bottom-4 z-[10000] mx-auto flex max-w-xl flex-wrap items-center gap-3 rounded-lg border border-destructive/40 bg-popover px-3.5 py-2.5 text-popover-foreground text-sm shadow-lg"
    >
      <span className="min-w-0 flex-1">
        {tfNow("shell.i098", "프론트엔드 리소스 로드 실패, 페이지가 불완전할 수 있습니다(네트워크 단절 또는 방금 배포됨).")}
      </span>
      <button
        type="button"
        onClick={() => {
          setFailed(false);
          reloadNow();
        }}
        className="inline-flex shrink-0 items-center gap-1.5 rounded-md bg-primary px-2.5 py-1.5 font-medium text-primary-foreground text-xs hover:opacity-90 focus-visible:ring-2 focus-visible:ring-ring"
      >
        <RefreshCwIcon className="size-3.5" aria-hidden="true" />
        {tfNow("assets.i099", "다시 로드")}
      </button>
    </div>
  );
}
