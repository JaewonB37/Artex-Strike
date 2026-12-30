"use client";

import * as React from "react";

import { CheckIcon, CopyIcon, FileDownIcon, FileTextIcon } from "lucide-react";
import { toast } from "sonner";

import { Markdown } from "@/components/markdown";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Spinner } from "@/components/ui/spinner";
import { api } from "@/lib/api";
import { tfNow } from "@/lib/i18n/now";
import { copyText } from "@/lib/utils";

export function ReportTab({ taskId }: { taskId: string }) {
  const [report, setReport] = React.useState<string>("");
  const [loading, setLoading] = React.useState(true);
  const [copied, setCopied] = React.useState(false);
  const [exporting, setExporting] = React.useState(false);

  React.useEffect(() => {
    let active = true;
    setLoading(true);
    api
      .report(taskId)
      .then((text) => {
        if (active) setReport(text);
      })
      .catch(() => {
        if (active) setReport("");
      })
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => {
      active = false;
    };
  }, [taskId]);

  async function copy() {
    if (!report) return;
    const ok = await copyText(report);
    if (ok) {
      setCopied(true);
      toast.success(tfNow("tasks.i245", "Markdown 복사됨"));
      setTimeout(() => setCopied(false), 1500);
    } else {
      toast.error(tfNow("tasks.i246", "복사 실패 — 텍스트를 수동 선택해 복사"));
    }
  }

  let content: React.ReactNode;
  if (loading) {
    content = (
      <div className="flex flex-col items-center justify-center gap-2 rounded-md border border-dashed py-16 text-muted-foreground text-sm">
        <FileTextIcon className="size-8 opacity-40" />
        {tfNow("common.loading", "불러오는 중…")}
      </div>
    );
  } else if (report) {
    content = (
      <div className="max-h-[60vh] overflow-auto rounded-md border bg-muted/20 p-4">
        <Markdown text={report} />
      </div>
    );
  } else {
    content = (
      <div className="flex flex-col items-center justify-center gap-2 rounded-md border border-dashed py-16 text-muted-foreground text-sm">
        <FileTextIcon className="size-8 opacity-40" />
        {tfNow("tasks.i679", "아직 보고서가 없습니다.")}
      </div>
    );
  }

  return (
    <Card>
      <CardHeader className="flex-row items-center justify-between">
        <CardTitle className="flex items-center gap-2 text-sm">
          <FileTextIcon className="size-4" /> {tfNow("tasks.i680", "침투 테스트 보고서(마크다운)")}
        </CardTitle>
        <div className="flex gap-2">
          {report && (
            <Button size="sm" variant="outline" onClick={copy}>
              {copied ? <CheckIcon /> : <CopyIcon />} {tfNow("shell.i069", "복사")}
            </Button>
          )}
          {report && (
            <Button
              size="sm"
              variant="outline"
              disabled={exporting}
              onClick={async () => {
                setExporting(true);
                try {
                  await api.downloadTaskDocx(taskId);
                  toast.success(tfNow("findings.i030", "Word 다운로드 시작(증거 첨부 포함, 파일이 크니 잠시 기다리세요)"));
                } catch (e) {
                  toast.error(tfNow("findings.i031", "내보내기 실패: {message}", { message: (e as Error).message }));
                } finally {
                  setExporting(false);
                }
              }}
            >
              {exporting ? <Spinner data-icon="inline-start" /> : <FileDownIcon />}{" "}
              {exporting ? tfNow("fd.exporting", "내보내는 중…") : tfNow("fd.exportWord", "Word 내보내기")}
            </Button>
          )}
          {report && (
            <Button
              size="sm"
              variant="outline"
              disabled={exporting}
              onClick={async () => {
                setExporting(true);
                try {
                  await api.downloadTaskDocx(taskId, "hwpx");
                  toast.success(tfNow("findings.hwpxStarted", "HWPX 다운로드 시작(증거 첨부 포함, 파일이 크니 잠시 기다리세요)"));
                } catch (e) {
                  toast.error(tfNow("findings.i031", "내보내기 실패: {message}", { message: (e as Error).message }));
                } finally {
                  setExporting(false);
                }
              }}
            >
              {exporting ? <Spinner data-icon="inline-start" /> : <FileDownIcon />}{" "}
              {exporting ? tfNow("fd.exporting", "내보내는 중…") : tfNow("fd.exportHwpx", "한글(HWPX) 내보내기")}
            </Button>
          )}
        </div>
      </CardHeader>
      <CardContent>{content}</CardContent>
    </Card>
  );
}
