"use client";

// ZoomableImageDialog(v0.4.48): 현장 증거 이미지 미리보기에서 휠 확대/축소 + 드래그 이동 +
// 더블클릭 원래대로 + 초기화 버튼을 지원하며 정적 img 표시를 대체한다. 보고서를 읽을 때 세부(URL/매개변수/
// 응답 특징)를 확대해야 하는데, 정적 이미지는 잘 보이지 않아 오판으로 이어졌다.

import * as React from "react";

import { Maximize2Icon } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { tfNow } from "@/lib/i18n/now";

interface ZoomState {
  scale: number;
  x: number;
  y: number;
}

const MIN_SCALE = 0.5;
const MAX_SCALE = 8;

export function ZoomableImageDialog({
  open,
  onClose,
  src,
  title,
  description,
  downloadUrl,
  footer,
}: {
  open: boolean;
  onClose: () => void;
  src: string;
  title: string;
  description?: string;
  downloadUrl?: string;
  /** 추가 컨트롤 행(예: 문서 페이지의 이전/다음). 정보 표시줄 아래에 렌더링하며, src가 바뀌면(페이지 이동) 확대/축소 상태가 자동으로 초기화된다. */
  footer?: React.ReactNode;
}) {
  const [zoom, setZoom] = React.useState<ZoomState>({ scale: 1, x: 0, y: 0 });
  const dragRef = React.useRef<{ startX: number; startY: number; baseX: number; baseY: number } | null>(null);
  const [dragging, setDragging] = React.useState(false);

  // 열 때 초기화
  React.useEffect(() => {
    if (open) setZoom({ scale: 1, x: 0, y: 0 });
  }, [open, src]);

  const handleWheel = React.useCallback((e: React.WheelEvent) => {
    e.preventDefault();
    setZoom((z) => {
      const factor = e.deltaY < 0 ? 1.15 : 0.87;
      const next = Math.min(MAX_SCALE, Math.max(MIN_SCALE, z.scale * factor));
      return { ...z, scale: next };
    });
  }, []);

  const handleDoubleClick = React.useCallback(() => {
    setZoom((z) => (z.scale > 1 ? { scale: 1, x: 0, y: 0 } : { scale: 3, x: 0, y: 0 }));
  }, []);

  const handleMouseDown = React.useCallback(
    (e: React.MouseEvent) => {
      if (zoom.scale <= 1) return;
      dragRef.current = { startX: e.clientX, startY: e.clientY, baseX: zoom.x, baseY: zoom.y };
      setDragging(true);
    },
    [zoom.scale, zoom.x, zoom.y],
  );

  const handleMouseMove = React.useCallback(
    (e: React.MouseEvent) => {
      const d = dragRef.current;
      if (!d || !dragging) return;
      setZoom((z) => ({ ...z, x: d.baseX + (e.clientX - d.startX), y: d.baseY + (e.clientY - d.startY) }));
    },
    [dragging],
  );

  const handleMouseUp = React.useCallback(() => {
    dragRef.current = null;
    setDragging(false);
  }, []);

  return (
    <Dialog open={open} onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="flex max-h-[90dvh] flex-col sm:max-w-5xl">
        <DialogHeader>
          <DialogTitle className="break-all pr-6 text-base">{title}</DialogTitle>
          {description ? <DialogDescription className="break-all">{description}</DialogDescription> : null}
        </DialogHeader>
        <div
          className="relative flex-1 overflow-hidden rounded-md border bg-black/5 select-none"
          onWheel={handleWheel}
          onDoubleClick={handleDoubleClick}
          onMouseDown={handleMouseDown}
          onMouseMove={handleMouseMove}
          onMouseUp={handleMouseUp}
          onMouseLeave={handleMouseUp}
          style={{ cursor: zoom.scale > 1 ? (dragging ? "grabbing" : "grab") : "default", minHeight: "300px" }}
        >
          {/* eslint-disable-next-line @next/next/no-img-element */}
          <img
            src={src}
            alt={title}
            draggable={false}
            className="mx-auto max-h-[62vh] w-auto max-w-full origin-center object-contain transition-transform duration-100"
            style={{
              transform: `translate(${zoom.x}px, ${zoom.y}px) scale(${zoom.scale})`,
            }}
          />
        </div>
        <div className="flex flex-wrap items-center justify-between gap-2 text-muted-foreground text-xs">
          <span className="flex items-center gap-1">
            {tfNow("shell.i286", "휠 줌 · 드래그 앤 팬 · 복원/확대하려면 두 번 클릭하세요.")}
            {zoom.scale > 1 ? ` · ${Math.round(zoom.scale * 100)}%` : ""}
          </span>
          <div className="flex items-center gap-1">
            <Button size="sm" variant="ghost" onClick={() => setZoom({ scale: 1, x: 0, y: 0 })}>
              <Maximize2Icon className="size-3.5" /> {tfNow("tasks.i717", "복원")}
            </Button>
            {downloadUrl ? (
              <Button size="sm" variant="outline" asChild>
                <a href={downloadUrl}>{tfNow("shell.i148", "원본 다운로드")}</a>
              </Button>
            ) : null}
          </div>
        </div>
        {footer}
      </DialogContent>
    </Dialog>
  );
}
