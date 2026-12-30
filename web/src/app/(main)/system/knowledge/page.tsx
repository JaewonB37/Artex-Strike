"use client";

// 지식 베이스 관리 페이지(KB v2).
//
// 데이터 흐름: 지식 팩/agent의 되돌려 기록은 기본적으로 초안으로 저장되며, 사람이 여기서 채택한 뒤에야 기본 검색에 들어간다.
// 이 페이지는 검색 품질 요약(최근 N일 결과 없음 비율/P95/귀인율)과 facets(제품/
// 취약점 유형/플랫폼/CVE)도 함께 보여, 「아무도 조회하지 않는 문제」와 「항목이 많은 차원」에서 보충할 항목을 역으로 찾기 쉽게 한다.

import * as React from "react";

import {
  BookOpenIcon,
  CheckIcon,
  ChevronLeftIcon,
  ChevronRightIcon,
  Loader2Icon,
  PencilIcon,
  PlusIcon,
  SearchIcon,
  Trash2Icon,
} from "lucide-react";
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
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Sheet, SheetContent, SheetDescription, SheetFooter, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Textarea } from "@/components/ui/textarea";
import { api } from "@/lib/api";
import { tfNow } from "@/lib/i18n/now";
import type { KnowledgeEntry, KnowledgeEntryInput, KnowledgeFacets, KnowledgeRetrievalStats } from "@/lib/types";
import { cn } from "@/lib/utils";
import { displayBuiltinZh } from "@/lib/i18n/builtin-labels";

const PAGE_SIZES = [10, 20, 50, 100];

const LAYER_LABELS: Record<string, string> = {
  general: tfNow("kb.i001", "일반"),
  object: tfNow("kb.i002", "객체"),
  infra: tfNow("kb.i003", "인프라"),
  weakness: tfNow("kb.i004", "약점"),
  evidence: tfNow("kb.i005", "증거"),
};

const STATUS_LABELS: Record<string, string> = {
  draft: tfNow("kb.i006", "초안"),
  approved: tfNow("tasks.i044", "채택됨"),
  deprecated: tfNow("kb.i007", "폐기됨"),
};

const ORIGIN_LABELS: Record<string, string> = {
  seed: tfNow("kb.i008", "내장/지식팩"),
  learned: tfNow("kb.i009", "실전 기록 반영"),
  manual: tfNow("kb.i010", "수동 입력"),
};

const EMPTY_FACETS: KnowledgeFacets = {
  products: [],
  vuln_classes: [],
  platforms: [],
  cve_ids: [],
};

type FormState = {
  title: string;
  description: string;
  detail: string;
  commandsText: string;
  tagsText: string;
  layer: string;
  status: string;
  confidence: string;
  source: string;
  productsText: string;
  vulnClassesText: string;
  platformsText: string;
  cveIdsText: string;
  license: string;
};

const EMPTY_FORM: FormState = {
  title: "",
  description: "",
  detail: "",
  commandsText: "",
  tagsText: "",
  layer: "general",
  status: "approved",
  confidence: "observed",
  source: "",
  productsText: "",
  vulnClassesText: "",
  platformsText: "",
  cveIdsText: "",
  license: "",
};

function splitList(s: string): string[] {
  return s
    .split(/[,，\s]+/)
    .map((v) => v.trim().toLowerCase())
    .filter(Boolean);
}

function entryToForm(e: KnowledgeEntry): FormState {
  return {
    title: e.title,
    description: e.description,
    detail: e.detail,
    commandsText: (e.commands ?? []).join("\n"),
    tagsText: (e.tags ?? []).join(", "),
    layer: e.layer || "general",
    status: e.status || "draft",
    confidence: e.confidence || "observed",
    source: e.source ?? "",
    productsText: (e.products ?? []).join(", "),
    vulnClassesText: (e.vuln_classes ?? []).join(", "),
    platformsText: (e.platforms ?? []).join(", "),
    cveIdsText: (e.cve_ids ?? []).join(", "),
    license: e.license ?? "",
  };
}

function formToInput(f: FormState): KnowledgeEntryInput {
  return {
    title: f.title.trim(),
    description: f.description.trim(),
    detail: f.detail,
    commands: f.commandsText
      .split("\n")
      .map((s) => s.trim())
      .filter(Boolean),
    tags: splitList(f.tagsText),
    layer: f.layer,
    status: f.status,
    confidence: f.confidence,
    source: f.source.trim(),
    products: splitList(f.productsText),
    vuln_classes: splitList(f.vulnClassesText),
    platforms: splitList(f.platformsText),
    cve_ids: splitList(f.cveIdsText).map((v) => v.toUpperCase()),
    license: f.license.trim(),
  };
}

function statusBadge(status: string) {
  switch (status) {
    case "approved":
      return (
        <Badge variant="outline" className="border-success/40 text-success">
          {tfNow("tasks.i044", "채택됨")}
        </Badge>
      );
    case "deprecated":
      return (
        <Badge variant="outline" className="text-muted-foreground">
          {tfNow("kb.i007", "폐기됨")}
        </Badge>
      );
    default:
      return (
        <Badge variant="outline" className="border-warning/40 text-warning">
          {tfNow("kb.i006", "초안")}
        </Badge>
      );
  }
}

function fmtTime(ts?: string) {
  if (!ts) return "-";
  return new Date(ts).toLocaleString("zh-CN", {
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
  });
}

function qualityBadge(score?: number) {
  if (typeof score !== "number") {
    return <span className="text-muted-foreground text-xs">—</span>;
  }
  return (
    <Badge
      variant={score >= 0.7 ? "default" : score >= 0.4 ? "secondary" : "outline"}
      className="font-normal text-[10px] tabular-nums"
      title={tfNow("kb.i011", "휴리스틱 품질 점수(본문/명령/출처/증거 강도)")}
    >
      {(score * 100).toFixed(0)}
    </Badge>
  );
}

export default function KnowledgePage() {
  const [items, setItems] = React.useState<KnowledgeEntry[]>([]);
  const [total, setTotal] = React.useState(0);
  const [page, setPage] = React.useState(1);
  const [size, setSize] = React.useState(20);
  const [query, setQuery] = React.useState("");
  const [debouncedQuery, setDebouncedQuery] = React.useState("");
  const [status, setStatus] = React.useState("all");
  const [layer, setLayer] = React.useState("all");
  const [product, setProduct] = React.useState("all");
  const [vulnClass, setVulnClass] = React.useState("all");
  const [minQuality, setMinQuality] = React.useState("0");
  const [loading, setLoading] = React.useState(false);
  const [stats, setStats] = React.useState<Record<string, number>>({});
  const [facets, setFacets] = React.useState<KnowledgeFacets>(EMPTY_FACETS);
  const [retrieval, setRetrieval] = React.useState<KnowledgeRetrievalStats | null>(null);

  const [sheetOpen, setSheetOpen] = React.useState(false);
  const [editing, setEditing] = React.useState<KnowledgeEntry | null>(null);
  const [form, setForm] = React.useState<FormState>(EMPTY_FORM);
  const [saving, setSaving] = React.useState(false);
  const [pendingDelete, setPendingDelete] = React.useState<KnowledgeEntry | null>(null);

  React.useEffect(() => {
    const t = setTimeout(() => {
      setDebouncedQuery(query.trim());
      setPage(1);
    }, 300);
    return () => clearTimeout(t);
  }, [query]);

  const load = React.useCallback(() => {
    let alive = true;
    setLoading(true);
    api
      .knowledgeList({
        q: debouncedQuery || undefined,
        status: status === "all" ? undefined : status,
        layer: layer === "all" ? undefined : layer,
        product: product === "all" ? undefined : product,
        vuln_class: vulnClass === "all" ? undefined : vulnClass,
        min_quality: Number(minQuality) > 0 ? Number(minQuality) : undefined,
        page,
        page_size: size,
      })
      .then((r) => {
        if (!alive) return;
        setItems(r.entries ?? []);
        setTotal(r.total);
      })
      .catch(() => {
        /* 목록 로드 실패: 이전 결과를 유지하고 페이지를 중단하지 않는다 */
      })
      .finally(() => {
        if (alive) setLoading(false);
      });
    return () => {
      alive = false;
    };
  }, [debouncedQuery, status, layer, product, vulnClass, minQuality, page, size]);

  React.useEffect(() => load(), [load]);

  const loadMeta = React.useCallback(() => {
    api
      .knowledgeStats()
      .then(setStats)
      .catch(() => {
        /* 통계 실패는 주 목록에 영향을 주지 않는다 */
      });
    api
      .knowledgeFacets()
      .then(setFacets)
      .catch(() => {
        /* facets가 실패해도 필터는 「전체」를 쓸 수 있다 */
      });
    api
      .knowledgeRetrievalStats(7)
      .then(setRetrieval)
      .catch(() => {
        /* 검색 로그가 비었거나 인터페이스가 실패하면 품질 카드를 표시하지 않는다 */
      });
  }, []);

  React.useEffect(() => loadMeta(), [loadMeta]);

  const totalPages = Math.max(1, Math.ceil(total / size));

  const openCreate = () => {
    setEditing(null);
    setForm(EMPTY_FORM);
    setSheetOpen(true);
  };

  const openEdit = (e: KnowledgeEntry) => {
    setEditing(e);
    setForm(entryToForm(e));
    setSheetOpen(true);
  };

  const save = () => {
    if (!form.title.trim()) {
      toast.error(tfNow("kb.i012", "제목은 비울 수 없습니다"));
      return;
    }
    setSaving(true);
    const body = formToInput(form);
    const req = editing ? api.updateKnowledge(editing.id, body) : api.createKnowledge(body);
    req
      .then(() => {
        toast.success(editing ? tfNow("common.saved", "저장되었습니다") : tfNow("status.task.created", "생성됨"));
        setSheetOpen(false);
        load();
        loadMeta();
      })
      .catch((e: Error) => toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: e.message })))
      .finally(() => setSaving(false));
  };

  const quickStatus = (e: KnowledgeEntry, next: string) => {
    api
      .updateKnowledge(e.id, { status: next })
      .then(() => {
        toast.success(
          next === "approved" ? tfNow("kb.i013", "채택됨 — 이후 agent가 검색에서 찾을 수 있습니다") : tfNow("kb.i014", "상태 업데이트됨"),
        );
        load();
        loadMeta();
      })
      .catch((err: Error) => toast.error(tfNow("tasks.i328", "작업 실패: {message}", { message: err.message })));
  };

  const remove = () => {
    if (!pendingDelete) return;
    api
      .deleteKnowledge(pendingDelete.id)
      .then(() => {
        toast.success(tfNow("status.intent.deleted", "삭제됨"));
        setPendingDelete(null);
        load();
        loadMeta();
      })
      .catch((err: Error) => toast.error(tfNow("chat.i029", "삭제 실패: {message}", { message: err.message })));
  };

  const statChip = (label: string, key: string, cls: string) => (
    <div key={key} className="flex items-center gap-2 rounded-md border px-3 py-1.5">
      <span className="text-muted-foreground text-xs">{label}</span>
      <span className={cn("font-semibold text-sm tabular-nums", cls)}>{stats[key] ?? 0}</span>
    </div>
  );

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-4">
      <div>
        <div className="mb-1 font-mono text-[10px] text-muted-foreground uppercase tracking-[0.14em]">
          SYSTEM / KNOWLEDGE
        </div>
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl bg-card px-5 py-4 ring-1 ring-foreground/10 shadow-xs">
          <div className="flex items-center gap-2">
            <BookOpenIcon className="h-5 w-5 text-muted-foreground" />
            <h1 className="font-semibold text-xl tracking-tight">{tfNow("nav.knowledge", "지식 베이스")}</h1>
            <Badge variant="secondary">{total}</Badge>
          </div>
          <div className="flex items-center gap-2">
            {statChip(tfNow("tasks.i044", "채택됨"), "approved", "text-success")}
            {statChip(tfNow("kb.i006", "초안"), "draft", "text-warning")}
            {statChip(tfNow("kb.i007", "폐기됨"), "deprecated", "text-muted-foreground")}
            <Button size="sm" onClick={openCreate}>
              <PlusIcon className="size-4" />
              {tfNow("llm.new", "새로 만들기")}
            </Button>
          </div>
        </div>
      </div>

      {retrieval ? (
        <div className="grid gap-2 sm:grid-cols-2 lg:grid-cols-4">
          <div className="rounded-md border px-3 py-2">
            <div className="text-muted-foreground text-xs">{tfNow("kb.i051", "최근")} {retrieval.days} {tfNow("kb.i052", "일 검색")}</div>
            <div className="font-semibold text-lg tabular-nums">{retrieval.total}</div>
          </div>
          <div className="rounded-md border px-3 py-2">
            <div className="text-muted-foreground text-xs">{tfNow("kb.i015", "결과 없음 비율")}</div>
            <div className="font-semibold text-lg tabular-nums">{(retrieval.zero_result_rate * 100).toFixed(1)}%</div>
          </div>
          <div className="rounded-md border px-3 py-2">
            <div className="text-muted-foreground text-xs">{tfNow("kb.i016", "P95 지연")}</div>
            <div className="font-semibold text-lg tabular-nums">{Math.round(retrieval.p95_latency_ms)}ms</div>
          </div>
          <div className="rounded-md border px-3 py-2">
            <div className="text-muted-foreground text-xs">{tfNow("kb.i017", "Actor+Task 귀속률")}</div>
            <div className="font-semibold text-lg tabular-nums">{(retrieval.attributed_rate * 100).toFixed(1)}%</div>
          </div>
        </div>
      ) : null}

      <div className="flex flex-wrap items-center gap-2">
        <div className="relative max-w-sm flex-1">
          <SearchIcon className="absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
          <Input
            placeholder={tfNow("kb.i018", "제목/본문 검색(중국어는 바이그램 매칭)…")}
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            className="h-8 pl-8"
          />
        </div>
        <Select
          value={status}
          onValueChange={(v) => {
            setStatus(v);
            setPage(1);
          }}
        >
          <SelectTrigger size="sm" className="w-32">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="all">{tfNow("tasks.filter.allStatuses", "전체 상태")}</SelectItem>
            <SelectItem value="approved">{tfNow("tasks.i044", "채택됨")}</SelectItem>
            <SelectItem value="draft">{tfNow("kb.i006", "초안")}</SelectItem>
            <SelectItem value="deprecated">{tfNow("kb.i007", "폐기됨")}</SelectItem>
          </SelectContent>
        </Select>
        <Select
          value={layer}
          onValueChange={(v) => {
            setLayer(v);
            setPage(1);
          }}
        >
          <SelectTrigger size="sm" className="w-32">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="all">{tfNow("kb.i019", "전체 계층")}</SelectItem>
            {Object.entries(LAYER_LABELS).map(([k, v]) => (
              <SelectItem key={k} value={k}>
                {v}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <Select
          value={product}
          onValueChange={(v) => {
            setProduct(v);
            setPage(1);
          }}
        >
          <SelectTrigger size="sm" className="w-36">
            <SelectValue placeholder={tfNow("kb.i020", "제품")} />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="all">{tfNow("kb.i021", "전체 제품")}</SelectItem>
            {facets.products.map((f) => (
              <SelectItem key={f.value} value={f.value}>
                {displayBuiltinZh(f.value)} ({f.count})
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <Select
          value={vulnClass}
          onValueChange={(v) => {
            setVulnClass(v);
            setPage(1);
          }}
        >
          <SelectTrigger size="sm" className="w-36">
            <SelectValue placeholder={tfNow("kb.i022", "취약점 유형")} />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="all">{tfNow("kb.i023", "전체 취약점 유형")}</SelectItem>
            {facets.vuln_classes.map((f) => (
              <SelectItem key={f.value} value={f.value}>
                {displayBuiltinZh(f.value)} ({f.count})
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <Select
          value={minQuality}
          onValueChange={(v) => {
            setMinQuality(v);
            setPage(1);
          }}
        >
          <SelectTrigger size="sm" className="w-32">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="0">{tfNow("kb.i024", "품질 무관")}</SelectItem>
            <SelectItem value="0.4">{tfNow("kb.i025", "품질 ≥40")}</SelectItem>
            <SelectItem value="0.7">{tfNow("kb.i026", "품질 ≥70")}</SelectItem>
          </SelectContent>
        </Select>
        <Select value={String(size)} onValueChange={(v) => setSize(Number(v))}>
          <SelectTrigger size="sm" className="w-28">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {PAGE_SIZES.map((n) => (
              <SelectItem key={n} value={String(n)}>
                {n} {tfNow("traffic.perPage", "/ 페이지")}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>

        <div className="ml-auto flex items-center gap-2 text-muted-foreground text-xs">
          {loading && <Loader2Icon className="size-3.5 animate-spin" />}
          <span className="tabular-nums">
            {total === 0 ? 0 : (page - 1) * size + 1}–{(page - 1) * size + items.length} / {total}
          </span>
          <Button
            variant="outline"
            size="icon"
            className="size-8"
            disabled={page <= 1}
            onClick={() => setPage((p) => Math.max(1, p - 1))}
          >
            <ChevronLeftIcon />
          </Button>
          <span className="tabular-nums">
            {page} / {totalPages}
          </span>
          <Button
            variant="outline"
            size="icon"
            className="size-8"
            disabled={page >= totalPages}
            onClick={() => setPage((p) => Math.min(totalPages, p + 1))}
          >
            <ChevronRightIcon />
          </Button>
        </div>
      </div>

      <Card className="min-h-0 flex-1 overflow-y-auto overflow-x-hidden py-0">
        <Table className="table-fixed">
          <TableHeader>
            <TableRow>
              <TableHead>{tfNow("assets.i022", "제목")}</TableHead>
              <TableHead className="hidden w-16 sm:table-cell">{tfNow("kb.i027", "계층")}</TableHead>
              <TableHead className="hidden w-20 sm:table-cell">{tfNow("tasks.table.status", "상태")}</TableHead>
              <TableHead className="hidden w-28 md:table-cell">{tfNow("shell.egress.sourcePrefix", "출처")}</TableHead>
              <TableHead className="hidden w-40 lg:table-cell">{tfNow("kb.i028", "제품 / 취약점 유형")}</TableHead>
              <TableHead className="hidden w-14 text-right md:table-cell">{tfNow("kb.i029", "품질")}</TableHead>
              <TableHead className="hidden w-12 text-right sm:table-cell">{tfNow("kb.i030", "채택")}</TableHead>
              <TableHead className="hidden w-28 lg:table-cell">{tfNow("tasks.i504", "업데이트")}</TableHead>
              <TableHead className="w-24 text-right">{tfNow("common.actions", "작업")}</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {items.length === 0 ? (
              <TableRow>
                <TableCell colSpan={9} className="h-32 whitespace-normal text-center text-muted-foreground text-sm">
                  {loading
                    ? tfNow("common.loading", "불러오는 중…")
                    : tfNow(
                        "kb.i031",
                        "아직 지식 항목이 없습니다. 시작 시 배포되는 3개 kb-pack을 가져오며(초안/채택은 manifest 기준), 「새로 만들기」로 수동 입력도 가능합니다.",
                      )}
                </TableCell>
              </TableRow>
            ) : (
              items.map((e) => (
                <TableRow key={e.id} className="align-top">
                  <TableCell className="min-w-0">
                    <div className="truncate font-medium text-sm" title={e.title}>
                      {e.title}
                    </div>
                    {e.description ? (
                      <div className="mt-0.5 line-clamp-1 text-muted-foreground text-xs">{e.description}</div>
                    ) : null}
                    <div className="mt-1 flex flex-wrap items-center gap-1 text-[10px] text-muted-foreground sm:hidden">
                      <span>{STATUS_LABELS[e.status] ?? e.status}</span>
                      <span>·</span>
                      <span>{LAYER_LABELS[e.layer] ?? e.layer}</span>
                      <span>·</span>
                      <span>{ORIGIN_LABELS[e.origin] ?? e.origin}</span>
                      <span>·</span>
                      <span>{fmtTime(e.updated_at)}</span>
                    </div>
                  </TableCell>
                  <TableCell className="hidden sm:table-cell">
                    <span className="text-xs">{LAYER_LABELS[e.layer] ?? e.layer}</span>
                  </TableCell>
                  <TableCell className="hidden sm:table-cell">{statusBadge(e.status)}</TableCell>
                  <TableCell className="hidden md:table-cell">
                    <div className="text-xs">{ORIGIN_LABELS[e.origin] ?? e.origin}</div>
                    {e.source ? (
                      <div className="max-w-28 truncate text-[10px] text-muted-foreground" title={e.source}>
                        {e.source}
                      </div>
                    ) : null}
                  </TableCell>
                  <TableCell className="hidden lg:table-cell">
                    <div className="flex flex-wrap gap-1">
                      {(e.products ?? []).slice(0, 2).map((p) => (
                        <Badge key={`p-${p}`} variant="secondary" className="font-normal text-[10px]">
                          {p}
                        </Badge>
                      ))}
                      {(e.vuln_classes ?? []).slice(0, 2).map((c) => (
                        <Badge key={`c-${c}`} variant="outline" className="font-normal text-[10px]">
                          {displayBuiltinZh(c)}
                        </Badge>
                      ))}
                    </div>
                  </TableCell>
                  <TableCell className="hidden text-right md:table-cell">{qualityBadge(e.quality_score)}</TableCell>
                  <TableCell className="hidden text-right tabular-nums sm:table-cell">{e.uses}</TableCell>
                  <TableCell className="hidden text-muted-foreground text-xs lg:table-cell">
                    {fmtTime(e.updated_at)}
                  </TableCell>
                  <TableCell className="text-right">
                    <div className="flex justify-end gap-1">
                      {e.status !== "approved" && (
                        <Button
                          variant="ghost"
                          size="icon"
                          className="size-7"
                          title={tfNow("kb.i032", "채택(이후 agent가 검색할 수 있습니다)")}
                          onClick={() => quickStatus(e, "approved")}
                        >
                          <CheckIcon className="size-3.5" />
                        </Button>
                      )}
                      <Button
                        variant="ghost"
                        size="icon"
                        className="size-7"
                        title={tfNow("common.edit", "편집")}
                        onClick={() => openEdit(e)}
                      >
                        <PencilIcon className="size-3.5" />
                      </Button>
                      <Button
                        variant="ghost"
                        size="icon"
                        className="size-7 text-destructive"
                        title={tfNow("common.delete", "삭제")}
                        onClick={() => setPendingDelete(e)}
                      >
                        <Trash2Icon className="size-3.5" />
                      </Button>
                    </div>
                  </TableCell>
                </TableRow>
              ))
            )}
          </TableBody>
        </Table>
      </Card>

      <Sheet open={sheetOpen} onOpenChange={setSheetOpen}>
        <SheetContent className="flex w-full flex-col overflow-y-auto data-[side=right]:w-full! data-[side=right]:sm:max-w-2xl!">
          <SheetHeader>
            <SheetTitle>{editing ? tfNow("kb.i033", "지식 항목 편집") : tfNow("kb.i034", "새 지식 항목")}</SheetTitle>
            <SheetDescription>
              {editing
                ? tfNow("kb.i035", "#{id} · {origin} · 채택 후에만 agent가 검색 가능", {
                    id: editing.id,
                    origin: ORIGIN_LABELS[editing.origin] ?? editing.origin,
                  })
                : tfNow("kb.i036", "수동 입력은 기본적으로 바로 채택됩니다. 제목이 중복 제거 키라서 같은 제목은 다시 생성되지 않습니다.")}
            </SheetDescription>
          </SheetHeader>

          <div className="flex flex-col gap-4 px-1 py-2">
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="kb-title">{tfNow("kb.i037", "제목(필수, 같은 제목은 같은 항목으로 간주)")}</Label>
              <Input
                id="kb-title"
                value={form.title}
                onChange={(e) => setForm({ ...form, title: e.target.value })}
                placeholder={tfNow("kb.i038", "예: Nacos 무인가/기본 token 키")}
              />
            </div>

            <div className="flex flex-col gap-1.5">
              <Label htmlFor="kb-desc">{tfNow("kb.i039", "한 줄 설명")}</Label>
              <Input
                id="kb-desc"
                value={form.description}
                onChange={(e) => setForm({ ...form, description: e.target.value })}
                placeholder={tfNow("kb.i040", "이 지식이 해결하는 문제")}
              />
            </div>

            <div className="flex flex-col gap-1.5">
              <Label htmlFor="kb-detail">{tfNow("kb.i041", "본문(markdown: 적용 조건, 단계, 검증, 경계)")}</Label>
              <Textarea
                id="kb-detail"
                value={form.detail}
                onChange={(e) => setForm({ ...form, detail: e.target.value })}
                className="min-h-40 font-mono text-xs"
              />
            </div>

            <div className="flex flex-col gap-1.5">
              <Label htmlFor="kb-cmds">{tfNow("kb.i053", "재현 가능한 명령(한 줄에 하나씩,")} {"{{TARGET}}"} {tfNow("kb.i054", "이(가) 대상)")}</Label>
              <Textarea
                id="kb-cmds"
                value={form.commandsText}
                onChange={(e) => setForm({ ...form, commandsText: e.target.value })}
                className="min-h-24 font-mono text-xs"
                placeholder={"curl -sS 'https://{{TARGET}}/nacos/'\nnuclei -u https://{{TARGET}} -tags ..."}
              />
            </div>

            <div className="grid grid-cols-2 gap-4">
              <div className="flex flex-col gap-1.5">
                <Label htmlFor="kb-tags">{tfNow("kb.i042", "태그(쉼표 구분)")}</Label>
                <Input
                  id="kb-tags"
                  value={form.tagsText}
                  onChange={(e) => setForm({ ...form, tagsText: e.target.value })}
                  placeholder="web, rce, nacos"
                />
              </div>
              <div className="flex flex-col gap-1.5">
                <Label>{tfNow("kb.i027", "계층")}</Label>
                <Select value={form.layer} onValueChange={(v) => setForm({ ...form, layer: v })}>
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {Object.entries(LAYER_LABELS).map(([k, v]) => (
                      <SelectItem key={k} value={k}>
                        {v}（{k}）
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
            </div>

            <div className="grid grid-cols-2 gap-4">
              <div className="flex flex-col gap-1.5">
                <Label>{tfNow("tasks.table.status", "상태")}</Label>
                <Select value={form.status} onValueChange={(v) => setForm({ ...form, status: v })}>
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {Object.entries(STATUS_LABELS).map(([k, v]) => (
                      <SelectItem key={k} value={k}>
                        {v}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
              <div className="flex flex-col gap-1.5">
                <Label>{tfNow("kb.i043", "증거 강도")}</Label>
                <Select value={form.confidence} onValueChange={(v) => setForm({ ...form, confidence: v })}>
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="observed">{tfNow("kb.i044", "observed(직접 확인/실행됨)")}</SelectItem>
                    <SelectItem value="inferred">{tfNow("kb.i045", "inferred(현상으로부터 추론)")}</SelectItem>
                  </SelectContent>
                </Select>
              </div>
            </div>

            <div className="flex flex-col gap-1.5">
              <Label htmlFor="kb-source">{tfNow("shell.egress.sourcePrefix", "출처")}</Label>
              <Input
                id="kb-source"
                value={form.source}
                onChange={(e) => setForm({ ...form, source: e.target.value })}
                placeholder={tfNow("kb.i046", "writeup URL / CVE 번호 / 실전:task#id")}
              />
            </div>

            <div className="grid grid-cols-2 gap-4">
              <div className="flex flex-col gap-1.5">
                <Label htmlFor="kb-products">{tfNow("kb.i047", "제품 facets(쉼표 구분)")}</Label>
                <Input
                  id="kb-products"
                  value={form.productsText}
                  onChange={(e) => setForm({ ...form, productsText: e.target.value })}
                  placeholder="nacos, spring-boot"
                />
              </div>
              <div className="flex flex-col gap-1.5">
                <Label htmlFor="kb-classes">{tfNow("kb.i048", "취약점 유형 facets(쉼표 구분)")}</Label>
                <Input
                  id="kb-classes"
                  value={form.vulnClassesText}
                  onChange={(e) => setForm({ ...form, vulnClassesText: e.target.value })}
                  placeholder="unauthorized-access, rce"
                />
              </div>
            </div>

            <div className="grid grid-cols-3 gap-4">
              <div className="flex flex-col gap-1.5">
                <Label htmlFor="kb-platforms">{tfNow("tasks.i163", "플랫폼")}</Label>
                <Input
                  id="kb-platforms"
                  value={form.platformsText}
                  onChange={(e) => setForm({ ...form, platformsText: e.target.value })}
                  placeholder="java, web"
                />
              </div>
              <div className="flex flex-col gap-1.5">
                <Label htmlFor="kb-cves">CVE</Label>
                <Input
                  id="kb-cves"
                  value={form.cveIdsText}
                  onChange={(e) => setForm({ ...form, cveIdsText: e.target.value })}
                  placeholder="cve-2022-22947"
                />
              </div>
              <div className="flex flex-col gap-1.5">
                <Label htmlFor="kb-license">{tfNow("kb.i049", "라이선스")}</Label>
                <Input
                  id="kb-license"
                  value={form.license}
                  onChange={(e) => setForm({ ...form, license: e.target.value })}
                  placeholder="CC0-1.0"
                />
              </div>
            </div>
          </div>

          <SheetFooter className="flex-row justify-end gap-2">
            <Button variant="outline" onClick={() => setSheetOpen(false)}>
              {tfNow("common.cancel", "취소")}
            </Button>
            <Button onClick={save} disabled={saving}>
              {saving && <Loader2Icon className="size-4 animate-spin" />}
              {tfNow("common.save", "저장")}
            </Button>
          </SheetFooter>
        </SheetContent>
      </Sheet>

      <AlertDialog open={!!pendingDelete} onOpenChange={(o) => !o && setPendingDelete(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{tfNow("kb.i050", "지식 항목 삭제")}</AlertDialogTitle>
            <AlertDialogDescription>
              {tfNow("kb.i055", "\"")}{pendingDelete?.title}{tfNow("kb.i056", "삭제 후에는 복구할 수 없으며, 단순히 복구를 원하지 않는 경우에는 \"Deprecated\"로 변경하는 것이 좋습니다.")}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{tfNow("common.cancel", "취소")}</AlertDialogCancel>
            <AlertDialogAction onClick={remove}>{tfNow("common.delete", "삭제")}</AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
