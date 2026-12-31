"use client";

import * as React from "react";

import { tfNow } from "@/lib/i18n/now";

// 루트 오류 경계: layout / 전역 provider 계층에서 오류가 나면 app/error.tsx로는 받을 수 없으므로,
// 반드시 global-error.tsx가 받아야 한다(자체 <html>/<body>를 갖춰야 함).
// 여기서는 일부러 인라인 스타일만 쓴다. 여기까지 왔다면 스타일 시스템 자체가 망가졌을 수 있다.
type ErrorProps = {
  error: Error & { digest?: string };
  reset: () => void;
};

export default function GlobalError({ error, reset }: ErrorProps) {
  React.useEffect(() => {
    console.error("[artex-strike] 애플리케이션 수준 오류:", error);
  }, [error]);

  const text = [error?.name, error?.message].filter(Boolean).join(": ") || String(error);
  return (
    <html lang="zh-CN">
      <body
        style={{
          margin: 0,
          minHeight: "100vh",
          display: "flex",
          alignItems: "center",
          justifyContent: "center",
          fontFamily: "system-ui, -apple-system, sans-serif",
          background: "#0b0b0c",
          color: "#e5e5e5",
          padding: 24,
        }}
      >
        <div style={{ maxWidth: 720, width: "100%" }}>
          <h1 style={{ fontSize: 18, margin: "0 0 8px" }}>{tfNow("shell.i061", "앱 시작 실패")}</h1>
          <p style={{ fontSize: 13, color: "#a3a3a3", margin: "0 0 16px" }}>
            {tfNow("shell.i174", "초기화 중에 페이지에서 예외가 발생했습니다. 다음 정보는 포지셔닝에 사용될 수 있습니다(피드백을 위해 스크린샷을 직접 찍을 수 있습니다).")}
          </p>
          <pre
            style={{
              whiteSpace: "pre-wrap",
              wordBreak: "break-all",
              fontSize: 12,
              lineHeight: 1.5,
              background: "#171717",
              border: "1px solid #2a2a2a",
              borderRadius: 8,
              padding: 12,
              maxHeight: 260,
              overflow: "auto",
            }}
          >
            {text}
          </pre>
          <button
            type="button"
            onClick={() => reset()}
            style={{
              marginTop: 16,
              padding: "8px 14px",
              borderRadius: 8,
              border: "1px solid #3a3a3a",
              background: "#1f1f1f",
              color: "#e5e5e5",
              cursor: "pointer",
            }}
          >
            {tfNow("common.retry", "재시도")}
          </button>
        </div>
      </body>
    </html>
  );
}
