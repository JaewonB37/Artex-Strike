"use client";

import * as React from "react";

import { DownloadIcon, PlayIcon, RefreshCwIcon, ShieldCheckIcon } from "lucide-react";
import { toast } from "sonner";

import { PageHeader } from "@/components/page-header";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Textarea } from "@/components/ui/textarea";
import { api } from "@/lib/api";
import { tfNow } from "@/lib/i18n/now";
import type { PayloadBuildResult, PayloadBuildRow, PayloadTemplate } from "@/lib/types";

// 페이로드 랩: 템플릿 + 단일 계층 인코딩 + SHA-256 + 로컬 정적 자체 점검(자체 점검 게이트).
// 파일만 생성하며 실행하거나 자동으로 전달하지 않는다. 탐지 회피 결론은 운용자가 격리 환경에서 직접 검증하고 기록한다.
export default function PayloadLabPage() {
  const [templates, setTemplates] = React.useState<PayloadTemplate[]>([]);
  const [templateId, setTemplateId] = React.useState("");
  const [params, setParams] = React.useState<Record<string, string>>({});
  const [encoder, setEncoder] = React.useState("none");
  const [xorKey, setXorKey] = React.useState("k3y");
  const [taskId, setTaskId] = React.useState("");
  const [building, setBuilding] = React.useState(false);
  const [result, setResult] = React.useState<PayloadBuildResult | null>(null);
  const [buildRow, setBuildRow] = React.useState<PayloadBuildRow | null>(null);
  const [builds, setBuilds] = React.useState<PayloadBuildRow[]>([]);
  const [loading, setLoading] = React.useState(true);

  const tpl = templates.find((t) => t.id === templateId);

  const load = React.useCallback(async () => {
    setLoading(true);
    try {
      const [t, b] = await Promise.all([api.payloadTemplates(), api.payloadBuilds()]);
      setTemplates(t.templates);
      setBuilds(b.builds);
      if (!templateId && t.templates.length) {
        setTemplateId(t.templates[0].id);
        setParams(Object.fromEntries(t.templates[0].params.map((p) => [p, ""])));
      }
    } catch (e) {
      toast.error(tfNow("egress.i001", "로드 실패: {e}", { e: String(e) }));
    } finally {
      setLoading(false);
    }
  }, [templateId]);

  React.useEffect(() => {
    void load();
  }, [load]);

  const choose = (id: string) => {
    setTemplateId(id);
    const t = templates.find((x) => x.id === id);
    setParams(Object.fromEntries((t?.params || []).map((p) => [p, ""])));
    setResult(null);
    setBuildRow(null);
  };

  // 생성 전 자체 점검 게이트(프런트엔드가 먼저 매개변수의 완전성을 검증하고, 백엔드도 내용 수준 자체 점검을 하여 통과하지 못하면 디스크 저장을 거부함).
  const build = async () => {
    if (!tpl) return;
    for (const p of tpl.params) {
      if (!params[p]?.trim()) {
        toast.error(tfNow("plab.i001", "매개변수 {p}은(는) 필수입니다", { p: p }));
        return;
      }
    }
    const encoders = encoder === "none" ? [] : encoder === "xor" ? [`xor:${xorKey}`] : [encoder];
    setBuilding(true);
    try {
      const r = await api.payloadBuild({
        task_id: taskId ? Number(taskId) : undefined,
        template: tpl.id,
        params,
        encoders,
      });
      setResult(r.result);
      setBuildRow(r.build);
      toast[r.result.scan.clean ? "success" : "error"](
        r.result.scan.clean
          ? tfNow("plab.i002", "생성됨(정적 자체 검사 통과)")
          : tfNow("plab.i003", "생성되었으나 high 등급 자체 검사 문제가 있습니다"),
      );
      const b = await api.payloadBuilds();
      setBuilds(b.builds);
    } catch (e) {
      toast.error(tfNow("c2n.i016", "생성 실패: {e}", { e: String(e) }));
    } finally {
      setBuilding(false);
    }
  };

  return (
    <div className="space-y-4 p-4 md:p-6">
      <PageHeader
        title={tfNow("nav.payloadLab", "페이로드 실험실")}
        description={tfNow(
          "plab.i004",
          "파라미터화 템플릿 + 단일 계층 인코딩 + SHA-256 + 로컬 정적 자체 검사. 파일만 생성하며 실행하거나 자동 전달하지 않습니다. 플랫폼 식별자/개인 키 등 high 등급 발견이 포함된 결과물은 자체 검사 게이트에서 차단됩니다. 우회성 결론은 격리 환경에서 직접 검증하고 기록하세요.",
        )}
        actions={
          <Button variant="outline" size="icon" onClick={() => void load()} disabled={loading}>
            <RefreshCwIcon className={loading ? "size-4 animate-spin" : "size-4"} />
          </Button>
        }
      />
      <Card>
        <CardContent className="grid gap-4 pt-4 lg:grid-cols-2">
          <div className="space-y-3">
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div className="space-y-1.5">
                <Label>{tfNow("llm.i182", "템플릿")}</Label>
                <Select value={templateId} onValueChange={choose}>
                  <SelectTrigger>
                    <SelectValue placeholder={tfNow("plab.i005", "템플릿 선택")} />
                  </SelectTrigger>
                  <SelectContent>
                    {templates.map((t) => (
                      <SelectItem key={t.id} value={t.id}>
                        {t.name}（{t.language}）
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
              <div className="space-y-1.5">
                <Label>{tfNow("plab.i006", "작업 바인딩(선택)")}</Label>
                <Input
                  value={taskId}
                  onChange={(e) => setTaskId(e.target.value)}
                  placeholder={tfNow("shell.i022", "작업 ID")}
                />
              </div>
            </div>
            {tpl && <p className="text-muted-foreground text-xs">{tpl.description}</p>}
            {tpl?.params.map((p) => (
              <div key={p} className="space-y-1.5">
                <Label>{p}</Label>
                <Input
                  value={params[p] || ""}
                  onChange={(e) => setParams({ ...params, [p]: e.target.value })}
                  placeholder={p === "url" ? "https://example.com/stage.txt" : "c"}
                  className="font-mono text-xs"
                />
              </div>
            ))}
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div className="space-y-1.5">
                <Label>{tfNow("plab.i007", "인코딩")}</Label>
                <Select value={encoder} onValueChange={setEncoder}>
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="none">{tfNow("plab.i008", "인코딩 안 함")}</SelectItem>
                    <SelectItem value="base64">base64</SelectItem>
                    <SelectItem value="hex">hex</SelectItem>
                    <SelectItem value="xor">xor</SelectItem>
                  </SelectContent>
                </Select>
              </div>
              {encoder === "xor" && (
                <div className="space-y-1.5">
                  <Label>XOR key</Label>
                  <Input value={xorKey} onChange={(e) => setXorKey(e.target.value)} />
                </div>
              )}
            </div>
            <Button onClick={() => void build()} disabled={building || !tpl}>
              <PlayIcon className="size-4" /> {building ? tfNow("c2n.i040", "생성 중…") : tfNow("c2n.i025", "페이로드 생성")}
            </Button>
            {result && (
              <div className="flex flex-wrap items-center gap-2 text-xs">
                <Badge variant={result.scan.clean ? "default" : "destructive"}>
                  <ShieldCheckIcon className="mr-1 size-3" />
                  {result.scan.clean ? tfNow("plab.i009", "자체 검사 통과") : tfNow("plab.i010", "자체 검사에 문제가 있습니다")}
                </Badge>
                <Badge variant="outline" className="font-mono">
                  {result.sha256.slice(0, 16)}…
                </Badge>
                <span className="text-muted-foreground">{result.size} B</span>
                {buildRow && (
                  <Button size="sm" variant="outline" asChild>
                    <a href={api.payloadDownloadUrl(buildRow.id)}>
                      <DownloadIcon className="size-4" /> {tfNow("findings.i040", "다운로드")}
                    </a>
                  </Button>
                )}
              </div>
            )}
            {result && result.scan.findings.length > 0 && (
              <div className="space-y-1 rounded border bg-muted/20 p-2 text-xs">
                {result.scan.findings.map((f, i) => (
                  <div key={i} className="flex gap-2">
                    <Badge
                      variant={f.level === "high" ? "destructive" : f.level === "warn" ? "secondary" : "outline"}
                      className="h-5 shrink-0"
                    >
                      {f.level}
                    </Badge>
                    <span className="min-w-0 break-words">
                      {f.message}
                      {f.line ? tfNow("plab.i011", "({line}번째 줄)", { line: f.line }) : ""}
                    </span>
                  </div>
                ))}
              </div>
            )}
          </div>
          <div className="space-y-1.5">
            <Label>{tfNow("plab.i012", "생성 결과")}</Label>
            <Textarea
              readOnly
              value={result?.source || ""}
              rows={20}
              className="font-mono text-[11px]"
              placeholder={tfNow("plab.i013", "생성 후 여기서 소스를 미리 봅니다")}
            />
          </div>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle className="text-base">{tfNow("plab.i014", "빌드 기록")}</CardTitle>
        </CardHeader>
        <CardContent>
          <Table className="table-fixed w-full">
            <TableHeader>
              <TableRow>
                <TableHead className="w-12">ID</TableHead>
                <TableHead className="w-32">{tfNow("llm.i182", "템플릿")}</TableHead>
                <TableHead className="hidden w-24 md:table-cell">{tfNow("common.language", "언어")}</TableHead>
                <TableHead className="w-48">SHA-256</TableHead>
                <TableHead className="hidden w-20 lg:table-cell">{tfNow("ws.i012", "크기")}</TableHead>
                <TableHead className="hidden w-24 xl:table-cell">{tfNow("tasks.title", "작업")}</TableHead>
                <TableHead className="w-24 text-right">{tfNow("common.actions", "작업")}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {builds.length === 0 && (
                <TableRow>
                  <TableCell colSpan={7} className="text-muted-foreground py-8 text-center text-sm">
                    {loading ? tfNow("common.loading", "불러오는 중…") : tfNow("plab.i015", "빌드 기록이 아직 없습니다")}
                  </TableCell>
                </TableRow>
              )}
              {builds.map((b) => (
                <TableRow key={b.id}>
                  <TableCell className="font-mono text-xs">#{b.id}</TableCell>
                  <TableCell className="max-w-0 truncate text-xs">{b.template}</TableCell>
                  <TableCell className="hidden text-xs md:table-cell">{b.language}</TableCell>
                  <TableCell className="max-w-0 truncate font-mono text-xs" title={b.sha256}>
                    {b.sha256}
                  </TableCell>
                  <TableCell className="hidden text-xs lg:table-cell">{b.size} B</TableCell>
                  <TableCell className="hidden text-xs xl:table-cell">{b.task_id || "—"}</TableCell>
                  <TableCell className="text-right">
                    <Button variant="ghost" size="icon" asChild title={tfNow("findings.i040", "다운로드")}>
                      <a href={api.payloadDownloadUrl(b.id)}>
                        <DownloadIcon className="size-4" />
                      </a>
                    </Button>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </CardContent>
      </Card>
    </div>
  );
}
