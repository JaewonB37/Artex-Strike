"use client";

import * as React from "react";

import { CopyIcon } from "lucide-react";

import { Button } from "@/components/ui/button";
import { formatJsonForDisplay, parseEvidence } from "@/lib/evidence-format";
import { tfNow } from "@/lib/i18n/now";
import { cn } from "@/lib/utils";

// EvidenceView는 agent가 쓴 evidence 자유 텍스트(curl 명령 + # 소절 주석 + JSON
// 응답 혼합)를 읽기 좋은 블록 레이아웃으로 렌더링한다(사용자 피드백: 통짜 pre는 너무 성의 없음). 순수 표시 계층
// 해석이며 데이터는 바꾸지 않는다:
//   - '# '로 시작        → 소절 제목(주 색상, 위 여백으로 구분)
//   - ``` 펜스          → 코드 블록
//   - '{'로 시작하는 긴 줄 → JSON 정리 + 문자열 안의 \n 이스케이프 펼침, 너무 긴 줄은 자동 줄바꿈
//   - 나머지 줄          → 고정폭 단락(curl 명령을 그대로 유지)
// 펼치면 전체 내용이 보여야 한다. 여기서는 줄 수 자르기나 가로 스크롤을 더 하지 않고 긴 줄은 모두 줄바꿈해 표시한다.
export function EvidenceView({ text, className }: { text: string; className?: string }) {
  const blocks = React.useMemo(() => parseEvidence(text), [text]);
  const [copied, setCopied] = React.useState(false);

  const copy = async () => {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
    } catch {
      /* clipboard를 쓸 수 없으면 조용히 넘어간다 */
    }
  };

  return (
    <div className={cn("relative min-w-0", className)}>
      <Button
        variant="ghost"
        size="icon-sm"
        className="absolute top-1 right-1 z-10"
        aria-label={tfNow("shell.i071", "증거 원문 복사")}
        title={tfNow("chain.i021", "원문 복사")}
        onClick={() => void copy()}
      >
        <CopyIcon className={copied ? "text-primary" : undefined} />
      </Button>
      <div className="flex min-w-0 flex-col gap-2 pr-8 font-mono text-xs">
        {blocks.map((b, i) => {
          if (b.kind === "title") {
            return (
              <div
                key={i}
                className="mt-2 mb-1 border-primary/40 border-l-2 pl-2 font-semibold text-foreground first:mt-0"
              >
                {b.text}
              </div>
            );
          }
          if (b.kind === "json") {
            return <JsonBlock key={i} raw={b.text} />;
          }
          if (b.kind === "code") {
            return (
              <pre
                key={i}
                className="overflow-x-hidden rounded border bg-muted/60 px-2 py-1.5 whitespace-pre-wrap [overflow-wrap:anywhere]"
              >
                {b.text}
              </pre>
            );
          }
          if (b.kind === "list") {
            return (
              <div key={i} className="flex min-w-0 gap-1.5">
                <span className="text-muted-foreground select-none">•</span>
                <span className="min-w-0 whitespace-pre-wrap [overflow-wrap:anywhere]">{b.text}</span>
              </div>
            );
          }
          return (
            <div key={i} className="whitespace-pre-wrap [overflow-wrap:anywhere]">
              {b.text}
            </div>
          );
        })}
      </div>
    </div>
  );
}

function JsonBlock({ raw }: { raw: string }) {
  const display = React.useMemo(() => formatJsonForDisplay(raw), [raw]);
  return (
    <div className="min-w-0 overflow-hidden rounded border bg-muted/60">
      <pre className="overflow-x-hidden px-2 py-1.5 whitespace-pre-wrap [overflow-wrap:anywhere]">{display}</pre>
    </div>
  );
}
