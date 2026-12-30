"use client";

import * as React from "react";

import {
  BotIcon,
  CheckIcon,
  ChevronDownIcon,
  ChevronRightIcon,
  ClipboardListIcon,
  CopyIcon,
  RefreshCwIcon,
  ShieldAlertIcon,
  XIcon,
} from "lucide-react";
import { toast } from "sonner";

import { TablePagination } from "@/components/table-pagination";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Field, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Select, SelectContent, SelectGroup, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { api } from "@/lib/api";
import { tfNow } from "@/lib/i18n/now";
import { listenMedia } from "@/lib/media-query";
import type {
  InterceptApprovalFilter,
  InterceptApprovalRow,
  InterceptAudit,
  InterceptDetail,
  InterceptPending,
  InterceptReviewInput,
} from "@/lib/types";
import { cn } from "@/lib/utils";
import { displayBuiltinZh } from "@/lib/i18n/builtin-labels";

function fmtTime(value?: string) {
  if (!value) return "—";
  return new Date(value).toLocaleString("zh-CN", {
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
  });
}

function source(row: InterceptApprovalRow) {
  if (row.decision_source) return row.decision_source;
  if (row.rule_id) return "rule";
  return row.reason?.startsWith(tfNow("icept.i128", "[모델]")) ? "model" : "unknown";
}

function originLabel(row: InterceptApprovalRow) {
  if (row.task_id) return row.task_id;
  if (row.conversation_id)
    return tfNow("icept.i129", "대화 #{conversationId}", { conversationId: row.conversation_id });
  return "—";
}

function ApprovalOrigin({ row, detail = false }: { row: InterceptApprovalRow; detail?: boolean }) {
  const [locating, setLocating] = React.useState(false);
  const label =
    detail && row.task_id ? tfNow("icept.i130", "작업 {taskId}", { taskId: row.task_id }) : originLabel(row);
  const query = new URLSearchParams({ approval: String(row.id) });
  let href: string | undefined;
  if (row.conversation_id) {
    query.set("c", String(row.conversation_id));
    href = `/chat?${query}`;
  } else if (row.task_id) {
    query.set("id", row.task_id);
    href = `/function/tasks/detail?${query}`;
  }
  return href ? (
    <a
      href={href}
      className="text-primary underline-offset-4 hover:underline"
      aria-label={tfNow("icept.i131", "승인 #{id}의 출처 찾기: {label}", { id: row.id, label: label })}
      aria-busy={locating}
      onClick={async (e) => {
        e.stopPropagation();
        if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
        e.preventDefault();
        if (locating) return;
        setLocating(true);
        try {
          await api.interceptExecution(row.id, row.conversation_id ?? undefined);
          window.location.assign(href);
        } catch (error) {
          toast.error((error as Error).message || tfNow("icept.i132", "해당 실행을 찾을 수 없음"));
          setLocating(false);
        }
      }}
    >
      {label}
    </a>
  ) : (
    <span>{label}</span>
  );
}

function StatusBadge({ status }: { status: string }) {
  const labels: Record<string, string> = {
    pending: tfNow("c2n.i002", "승인 대기"),
    allowed: tfNow("icept.i133", "허용됨"),
    denied: tfNow("assets.scopeRejected", "거부됨"),
    timeout: tfNow("status.task.timeout", "시간 초과"),
  };
  let variant: "default" | "destructive" | "secondary" | "outline" = "outline";
  if (status === "allowed") variant = "default";
  if (status === "denied") variant = "destructive";
  if (status === "pending") variant = "secondary";
  return <Badge variant={variant}>{labels[status] ?? status}</Badge>;
}

function MatchCell({ row, showReason = true }: { row: InterceptApprovalRow; showReason?: boolean }) {
  const reason = row.reason?.replace(/^\[(?:模型|모델)\]\s*/, "");
  return (
    <div className="flex min-w-0 flex-col gap-1">
      {source(row) === "model" ? (
        <Badge variant="outline">
          <BotIcon />
          {tfNow("icept.i217", "모델 판정")}
        </Badge>
      ) : (
        <span className="truncate">{row.rule_name || tfNow("icept.i134", "규칙 미기록 또는 삭제됨")}</span>
      )}
      {showReason ? (
        <p className="truncate text-muted-foreground text-xs" title={reason}>
          {reason || tfNow("icept.i135", "이유 미기록")}
        </p>
      ) : null}
    </div>
  );
}

function CodeBlock({ label, text, truncated = false }: { label: string; text: string; truncated?: boolean }) {
  async function copy() {
    try {
      await navigator.clipboard.writeText(text);
      toast.success(tfNow("common.copied", "복사됨"));
    } catch {
      toast.error(tfNow("icept.i136", "복사 실패 — 수동으로 선택해 복사하세요"));
    }
  }
  return (
    <section className="flex min-w-0 flex-col gap-2" aria-label={label}>
      <div className="flex items-center justify-between gap-2">
        <h3 className="font-medium text-muted-foreground text-xs">{label}</h3>
        {text ? (
          <Button
            variant="ghost"
            size="icon-xs"
            aria-label={tfNow("icept.i137", "{label} 복사", { label: label })}
            onClick={() => void copy()}
          >
            <CopyIcon />
          </Button>
        ) : null}
      </div>
      <pre className="max-h-80 min-w-0 overflow-auto whitespace-pre-wrap break-words rounded-lg bg-muted/60 p-3 font-mono text-xs leading-6 [overflow-wrap:anywhere]">
        {text || tfNow("ag.i189", "미기록")}
      </pre>
      {truncated ? (
        <p className="text-muted-foreground text-xs">{tfNow("icept.i138", "내용이 잘림 — 저장된 조각을 표시.")}</p>
      ) : null}
    </section>
  );
}

const contextLabels: Record<string, string> = {
  user: tfNow("icept.i139", "사용자 메시지"),
  assistant: tfNow("icept.i140", "Agent 메시지"),
  text: tfNow("icept.i140", "Agent 메시지"),
  tool_use: tfNow("icept.i141", "도구 요청"),
  tool_result: tfNow("icept.i142", "도구 출력"),
};

const actionLabels: Record<string, string> = {
  allow: tfNow("tasks.i106", "허용"),
  ask: tfNow("icept.i143", "사람에게 요청"),
  deny: tfNow("assets.reject", "거부"),
};
const executionLabels: Record<InterceptAudit["execution_status"], string> = {
  not_started: tfNow("icept.i144", "미실행"),
  not_executed: tfNow("icept.i145", "미실행"),
  awaiting_result: tfNow("icept.i146", "허용됨, 실행 결과 대기"),
  succeeded: tfNow("icept.i147", "실행 성공"),
  failed: tfNow("icept.i148", "실행 실패"),
  unknown: tfNow("icept.i149", "결과 알 수 없음"),
};

function ModelReviewContext({ input }: { input: InterceptReviewInput }) {
  return (
    <section className="flex min-w-0 flex-col gap-4" aria-label={tfNow("icept.i150", "모델 검토 컨텍스트")}>
      <div className="flex flex-col gap-2">
        <h3 className="font-medium text-sm">{tfNow("icept.i150", "모델 검토 컨텍스트")}</h3>
        <p className="text-muted-foreground text-xs">
          {tfNow("shell.i234", "아래는 이번에 리뷰 모델에 실제로 전송된 입력의 스냅샷입니다. 배경은 현재의 행동을 이해하는 데에만 사용되며, 검토 전략에 따라 판단이 내려집니다.")}
          {input.version < 4 ? tfNow("icept.i151", "이 기록은 구버전 입력 사용 — 당시 실제 전송 내용 보존.") : null}
        </p>
      </div>
      <CodeBlock
        label={tfNow("icept.i152", "현재 검토 중인 호출")}
        text={JSON.stringify({ tool_name: input.tool_name, arguments: input.arguments }, null, 2)}
      />
      {input.version >= 2 ? (
        input.background ? (
          <div className="flex min-w-0 flex-col gap-2">
            <CodeBlock
              label={
                input.background.source === "user_message"
                  ? tfNow("icept.i153", "배경 · 사용자 메시지")
                  : tfNow("icept.i154", "배경 · Worker 인텐트 요약(구버전)")
              }
              text={input.background.text}
              truncated={input.background.truncated}
            />
            <p className="text-muted-foreground text-xs">
              {input.background.source === "user_message"
                ? tfNow("icept.i155", "현재 사용자 메시지에서 가져옴.")
                : tfNow("icept.i156", "구버전이 보낸 Worker 인텐트 요약; 신버전 Worker 검토는 이를 보내지 않습니다.")}
            </p>
          </div>
        ) : (
          <p className="text-muted-foreground text-xs">{tfNow("icept.i157", "이번 검토에 배경 메시지 없음.")}</p>
        )
      ) : (
        <>
          {input.turn_input ? (
            <CodeBlock
              label={tfNow("icept.i158", "이번 턴 입력(구버전)")}
              text={input.turn_input}
              truncated={input.background_truncated}
            />
          ) : null}
          {input.task ? (
            <>
              <CodeBlock
                label={tfNow("icept.i159", "작업 설명(구버전)")}
                text={input.task.description}
                truncated={input.task.truncated}
              />
              <CodeBlock
                label={tfNow("icept.i160", "작업 목표(구버전)")}
                text={input.task.goal}
                truncated={input.task.truncated}
              />
              <CodeBlock
                label={tfNow("icept.i161", "작업 작업 제약(구버전)")}
                text={JSON.stringify(input.task.constraints, null, 2)}
              />
            </>
          ) : null}
          {input.worker_intent ? (
            <CodeBlock
              label={tfNow("icept.i162", "Worker 인텐트(구버전)")}
              text={input.worker_intent}
              truncated={input.background_truncated}
            />
          ) : null}
        </>
      )}
      {input.working_directory ? (
        <CodeBlock label={tfNow("icept.i163", "작업 디렉터리")} text={input.working_directory} />
      ) : null}
      {input.version >= 3 ? (
        <p className="text-muted-foreground text-xs">{tfNow("icept.i164", "이번 검토에 이전 호출이나 실행 결과는 전송되지 않았습니다.")}</p>
      ) : (
        <div className="flex min-w-0 flex-col gap-3">
          <h4 className="font-medium text-muted-foreground text-xs">
            {tfNow("icept.i165", "당시 모델에 제공된 이전 호출(구버전)")}
          </h4>
          {input.history?.length ? (
            input.history.map((entry) => (
              <div key={entry.tool_use_id} className="flex min-w-0 flex-col gap-2 rounded-lg border p-3">
                <p className="break-words font-medium text-xs">
                  {entry.tool} ·{" "}
                  {entry.status === "succeeded"
                    ? tfNow("icept.i166", "성공")
                    : tfNow("icept.i167", "실패(일부 부작용 가능)")}
                </p>
                <CodeBlock
                  label={tfNow("icept.i168", "이전 호출 매개변수")}
                  text={entry.arguments_preview}
                  truncated={entry.truncated}
                />
                <CodeBlock
                  label={tfNow("icept.i169", "이전 실행 결과")}
                  text={entry.result}
                  truncated={entry.truncated}
                />
              </div>
            ))
          ) : (
            <p className="text-muted-foreground text-xs">
              {tfNow("icept.i170", "페어링 가능한 이전 도구 실행 기록이 제공되지 않았습니다.")}
            </p>
          )}
          {input.history_truncated ? (
            <p className="text-muted-foreground text-xs">{tfNow("icept.i171", "이력은 제한된 창 — 일부 내용 잘림.")}</p>
          ) : null}
        </div>
      )}

      <Collapsible>
        <CollapsibleTrigger asChild>
          <Button variant="outline" size="sm" className="self-start">
            <ChevronDownIcon data-icon="inline-start" />
            {tfNow("shell.i235", "전체 모델 검토 입력 JSON 보기")}
          </Button>
        </CollapsibleTrigger>
        <CollapsibleContent className="pt-3">
          <CodeBlock label={tfNow("icept.i172", "모델 검토 입력")} text={JSON.stringify(input, null, 2)} />
        </CollapsibleContent>
      </Collapsible>
    </section>
  );
}

type Decide = (id: number, decision: "allowed" | "denied") => Promise<void>;

function DecisionActions({ row, busy, decide }: { row: InterceptApprovalRow; busy: boolean; decide: Decide }) {
  if (row.status !== "pending") return null;
  return (
    <div className="flex flex-wrap gap-2">
      <Button size="sm" disabled={busy} onClick={() => void decide(row.id, "allowed")}>
        <CheckIcon data-icon="inline-start" />
        {tfNow("tasks.i106", "허용")}
      </Button>
      <Button size="sm" variant="destructive" disabled={busy} onClick={() => void decide(row.id, "denied")}>
        <XIcon data-icon="inline-start" />
        {tfNow("assets.reject", "거부")}
      </Button>
    </div>
  );
}

export function ApprovalDetail({
  row,
  busy,
  decide,
  revision,
  readOnly = false,
  defaultExpanded = false,
  onResolved,
}: {
  row: InterceptApprovalRow;
  busy: boolean;
  decide: Decide;
  revision: number;
  readOnly?: boolean;
  defaultExpanded?: boolean;
  onResolved?: (status: "allowed" | "denied" | "timeout") => void;
}) {
  const [detail, setDetail] = React.useState<InterceptDetail | null>(null);
  const [error, setError] = React.useState("");
  const [retry, setRetry] = React.useState(0);
  const [more, setMore] = React.useState(defaultExpanded);

  // biome-ignore lint/correctness/useExhaustiveDependencies: Status, refresh and retry invalidate details without closing the panel.
  React.useEffect(() => {
    let cancelled = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function load() {
      try {
        const next = await api.interceptDetail(row.id);
        if (cancelled) return;
        setDetail(next);
        setError("");
        if (next.status !== "pending") onResolved?.(next.status);
        if (next.status === "pending" || next.audit?.execution_status === "awaiting_result")
          timer = setTimeout(() => void load(), 5000);
      } catch (e) {
        if (!cancelled) setError((e as Error).message || tfNow("icept.i173", "상세 로드 실패"));
      }
    }
    void load();
    return () => {
      cancelled = true;
      clearTimeout(timer);
    };
  }, [row.id, row.status, revision, retry, onResolved]);

  // Row updates are authoritative until the lazy detail has caught up.
  const current = detail?.status === row.status ? detail : row;
  const audit = detail?.audit;
  let execution = audit ? executionLabels[audit.execution_status] : tfNow("ag.i189", "미기록");
  if (row.status === "pending") execution = tfNow("icept.i144", "미실행");
  if (audit && audit.correlation !== "exact" && audit.effective_action === "allow")
    execution = tfNow("icept.i174", "연결된 실행 결과 없음");
  const command = typeof row.tool_input?.command === "string" ? row.tool_input.command : undefined;
  let initialLabel = source(row) === "model" ? tfNow("icept.i175", "모델 초기 판정") : tfNow("icept.i176", "규칙 초기 판정");
  if (audit?.model_fallback) initialLabel = tfNow("icept.i177", "모델 오류 폴백");

  return (
    <div className="flex min-w-0 flex-col gap-4 p-3 sm:p-5">
      <div className="grid min-w-0 gap-5 rounded-xl border bg-muted/20 p-4 lg:grid-cols-2">
        <div className="flex min-w-0 flex-col gap-3">
          <CodeBlock
            label={tfNow("icept.i178", "{agent} · 도구 요청", {
              agent: displayBuiltinZh(current.agent_name || current.conv_agent_key) || "Agent",
            })}
            text={JSON.stringify(row.tool_input ?? {}, null, 2)}
          />
          {command ? (
            <Collapsible>
              <CollapsibleTrigger asChild>
                <Button variant="ghost" size="sm">
                  <ChevronDownIcon data-icon="inline-start" />
                  {tfNow("shell.i236", "명령 내용 보기")}
                </Button>
              </CollapsibleTrigger>
              <CollapsibleContent className="pt-2">
                <CodeBlock label={tfNow("icept.i179", "명령 내용")} text={command} />
              </CollapsibleContent>
            </Collapsible>
          ) : null}
          <p className="text-muted-foreground text-xs">
            {tfNow("shell.i237", "실행 결과:")}<span className="text-foreground">{detail ? execution : tfNow("common.loading", "불러오는 중…")}</span>
          </p>
        </div>
        <div className="flex min-w-0 flex-col gap-4 lg:border-l lg:pl-5">
          <h3 className="font-medium text-muted-foreground text-xs">
            {current.status === "pending" ? tfNow("icept.i180", "검토 상태") : tfNow("icept.i181", "승인 판정")}
          </h3>
          <div className="flex flex-wrap items-center gap-2">
            <StatusBadge status={current.status} />
            <MatchCell row={current} showReason={false} />
          </div>
          <p className="whitespace-pre-wrap break-words text-sm leading-7 [overflow-wrap:anywhere]">
            {current.reason?.replace(/^\[(?:模型|모델)\]\s*/, "") || tfNow("icept.i182", "승인 이유 미기록")}
          </p>
          {audit?.decision_reason ? <p className="text-sm">{audit.decision_reason}</p> : null}
          {audit?.effective_action ? <p className="text-sm">{tfNow("shell.i238", "최종 동작:")}{actionLabels[audit.effective_action]}</p> : null}
          <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-2 text-xs">
            <dt className="text-muted-foreground">{tfNow("shell.egress.sourcePrefix", "출처")}</dt>
            <dd className="break-words">
              <ApprovalOrigin row={current} detail />
            </dd>
            <dt className="text-muted-foreground">{tfNow("icept.i183", "요청 시각")}</dt>
            <dd>{fmtTime(row.created_at)}</dd>
            <dt className="text-muted-foreground">{tfNow("icept.i184", "결정 시각")}</dt>
            <dd>{fmtTime(current.decided_at)}</dd>
            {audit?.rule_name ? (
              <>
                <dt className="text-muted-foreground">{tfNow("icept.i185", "규칙 스냅샷")}</dt>
                <dd>{audit.rule_name}</dd>
              </>
            ) : null}
            {audit?.profile_id ? (
              <>
                <dt className="text-muted-foreground">{tfNow("icept.i186", "승인 모델 구성")}</dt>
                <dd>#{audit.profile_id}</dd>
              </>
            ) : null}
          </dl>
          {!readOnly ? <DecisionActions row={current} busy={busy} decide={decide} /> : null}
        </div>
      </div>
      {error ? (
        <Alert variant="destructive">
          <AlertDescription>
            <div className="flex flex-wrap items-center gap-2">
              <span>{tfNow("shell.i239", "상세 로드 실패:")}{error}</span>
              <Button variant="outline" size="sm" onClick={() => setRetry((v) => v + 1)}>
                {tfNow("shell.i138", "재시도 상세")}
              </Button>
            </div>
          </AlertDescription>
        </Alert>
      ) : null}
      {!detail && !error ? <Skeleton className="h-8 w-60" /> : null}
      {detail && !audit ? (
        <Alert>
          <AlertDescription>
            {tfNow("icept.i187", "이 기록은 승인 상세 스냅샷을 저장하지 않아 당시 컨텍스트·모델 초판·실행 출력을 복원할 수 없습니다.")}
          </AlertDescription>
        </Alert>
      ) : null}
      {audit ? (
        <Collapsible open={more} onOpenChange={setMore}>
          <CollapsibleTrigger asChild>
            <Button variant="ghost" size="sm">
              <ChevronDownIcon data-icon="inline-start" className={cn(more && "rotate-180")} />
              {more ? tfNow("icept.i188", "컨텍스트 접기") : tfNow("icept.i189", "컨텍스트와 실행 결과 보기")}
            </Button>
          </CollapsibleTrigger>
          <CollapsibleContent className="pt-4">
            <div className="flex min-w-0 flex-col gap-5">
              {audit.model_input ? (
                <ModelReviewContext input={audit.model_input} />
              ) : (
                <Alert>
                  <AlertDescription>
                    {audit.model_input_digest
                      ? tfNow(
                          "icept.i190",
                          "이 이력은 검토 입력 지문만 저장하고 원문은 없어 당시 모델에 보낸 컨텍스트를 복원할 수 없습니다. 검토 시 컨텍스트가 없던 것은 아니며, 새 모델 판정은 입력 스냅샷을 보존합니다.",
                        )
                      : tfNow(
                          "icept.i191",
                          "이 기록에는 모델 검토 입력이 없습니다 — 규칙이 직접 판정했거나, 모델 호출 전 오류, 또는 구버전에서 생성됐을 수 있습니다.",
                        )}
                  </AlertDescription>
                </Alert>
              )}
              {audit.user_message || audit.context?.length ? (
                <Collapsible>
                  <CollapsibleTrigger asChild>
                    <Button variant="ghost" size="sm">
                      <ChevronDownIcon data-icon="inline-start" />
                      {audit.model_input && audit.model_input.version >= 3
                        ? tfNow("icept.i192", "세션 감사 조각 보기(모델 미전송)")
                        : tfNow("icept.i193", "세션 감사 조각 보기")}
                    </Button>
                  </CollapsibleTrigger>
                  <CollapsibleContent className="pt-3">
                    <div className="flex min-w-0 flex-col gap-3">
                      {audit.user_message ? (
                        <CodeBlock
                          label={tfNow("icept.i194", "세션 현재 턴 입력(감사 조각)")}
                          text={audit.user_message}
                          truncated={audit.user_truncated}
                        />
                      ) : null}
                      <section className="flex min-w-0 flex-col gap-3">
                        <h3 className="font-medium text-muted-foreground text-xs">
                          {tfNow("icept.i195", "표시되는 세션 컨텍스트")}
                        </h3>
                        <p className="text-muted-foreground text-xs">
                          {tfNow("shell.i240", "저장 시각")} {fmtTime(audit.captured_at)} {tfNow("shell.i241", "세션 녹화 스니펫. 모델이 사용하는 실제 콘텐츠는 \"모델 검토 입력\"에 따릅니다.")}
                        </p>
                        {audit.context_truncated ? (
                          <p className="text-muted-foreground text-xs">
                            {tfNow("icept.i196", "최근 컨텍스트만 저장 — 일부 내용 잘림.")}
                          </p>
                        ) : null}
                        {audit.context?.length ? (
                          audit.context.map((entry, index) => (
                            <CodeBlock
                              key={`${entry.kind}-${entry.tool_use_id || index}`}
                              label={tfNow("icept.i197", "{kind}{tool}{isError}", {
                                kind: contextLabels[entry.kind] ?? entry.kind,
                                tool: entry.tool ? ` · ${entry.tool}` : "",
                                isError: entry.is_error ? tfNow("icept.i198", " · 이상") : "",
                              })}
                              text={entry.text}
                              truncated={entry.truncated}
                            />
                          ))
                        ) : (
                          <p className="text-muted-foreground text-sm">{tfNow("icept.i199", "연결 가능한 컨텍스트 미기록")}</p>
                        )}
                      </section>
                    </div>
                  </CollapsibleContent>
                </Collapsible>
              ) : null}
              <CodeBlock
                label={`${initialLabel}：${actionLabels[audit.initial_action] ?? audit.initial_action}`}
                text={audit.initial_reason.replace(/^\[(?:模型|모델)\]\s*/, "")}
              />
              <CodeBlock
                label={tfNow("icept.i200", "실행 출력")}
                text={
                  audit.output ??
                  (audit.execution_status === "not_executed"
                    ? tfNow("icept.i201", "도구가 실행되지 않았습니다.")
                    : tfNow("icept.i202", "실행 출력 없음"))
                }
                truncated={audit.output_truncated}
              />
              {audit.correlation !== "exact" ? (
                <Alert>
                  <AlertDescription>
                    {audit.correlation === "ambiguous"
                      ? tfNow(
                          "icept.i203",
                          "동일 매개변수의 동시 호출이 있어 도구 호출을 유일하게 연결 불가 — 추정 결과는 표시하지 않습니다.",
                        )
                      : tfNow("icept.i204", "유일하게 연결 가능한 도구 호출 ID 미기록.")}
                  </AlertDescription>
                </Alert>
              ) : null}
              <dl className="grid gap-2 text-muted-foreground text-xs [overflow-wrap:anywhere]">
                <div>{tfNow("shell.i242", "도구 호출 ID:")}{audit.tool_use_id || tfNow("ag.i189", "미기록")}</div>
                <div>{tfNow("shell.i243", "매개변수 요약 SHA-256:")}{audit.input_digest}</div>
                <div>{tfNow("shell.i244", "구성 지문 SHA-256 검토:")}{audit.config_digest || tfNow("ag.i189", "미기록")}</div>
                {audit.model_input_digest ? <div>{tfNow("shell.i245", "모델 검토 입력 SHA-256:")}{audit.model_input_digest}</div> : null}
                {audit.execution_ended_at ? <div>{tfNow("shell.i246", "결과 기록 시각:")}{fmtTime(audit.execution_ended_at)}</div> : null}
              </dl>
            </div>
          </CollapsibleContent>
        </Collapsible>
      ) : null}
    </div>
  );
}

// Hidden cells do not occupy table columns. Keep the detail span in sync so
// expansion cannot create empty columns and leave a gap in the selected row.
const approvalBreakpoints = ["(min-width: 40rem)", "(min-width: 48rem)", "(min-width: 64rem)", "(min-width: 80rem)"];
function subscribeColumns(onChange: () => void) {
  if (typeof window === "undefined" || typeof window.matchMedia !== "function") return () => undefined;
  const queries = approvalBreakpoints.map((query) => window.matchMedia(query));
  const offs = queries.map((query) => listenMedia(query, onChange));
  return () => {
    for (const off of offs) off();
  };
}
function visibleColumnCount() {
  if (typeof window === "undefined" || typeof window.matchMedia !== "function") return 3;
  const matches = approvalBreakpoints.map((query) => window.matchMedia(query).matches);
  return 3 + Number(matches[0]) + Number(matches[1]) + 2 * Number(matches[2]) + 2 * Number(matches[3]);
}
function serverColumnCount() {
  return 9;
}

function ApprovalTable({
  rows,
  busy,
  decide,
  revision,
  label,
}: {
  rows: InterceptApprovalRow[];
  busy: boolean;
  decide: Decide;
  revision: number;
  label: string;
}) {
  const [expanded, setExpanded] = React.useState<Set<number>>(() => new Set());
  const columns = React.useSyncExternalStore(subscribeColumns, visibleColumnCount, serverColumnCount);
  const prefix = React.useId();
  function toggle(id: number) {
    setExpanded((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }
  return (
    <Table className="table-fixed" aria-label={label}>
      <TableHeader>
        <TableRow>
          <TableHead className="w-10">
            <span className="sr-only">{tfNow("icept.i205", "상세 펼치기")}</span>
          </TableHead>
          <TableHead className="hidden w-14 sm:table-cell">#</TableHead>
          <TableHead className="w-28">{tfNow("nav.tools", "도구")}</TableHead>
          <TableHead className="hidden md:table-cell">{tfNow("shell.egress.sourcePrefix", "출처")}</TableHead>
          <TableHead className="hidden lg:table-cell">{tfNow("icept.i206", "일치 규칙")}</TableHead>
          <TableHead className="hidden xl:table-cell">{tfNow("assets.i026", "매개변수")}</TableHead>
          <TableHead className="w-24">{tfNow("tasks.table.status", "상태")}</TableHead>
          <TableHead className="hidden w-36 lg:table-cell">{tfNow("icept.i183", "요청 시각")}</TableHead>
          <TableHead className="hidden w-36 xl:table-cell">{tfNow("icept.i184", "결정 시각")}</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {rows.map((row) => {
          const open = expanded.has(row.id);
          const panelID = `${prefix}-${row.id}`;
          return (
            <React.Fragment key={row.id}>
              <TableRow
                data-state={open ? "selected" : undefined}
                className="cursor-pointer"
                onClick={() => toggle(row.id)}
              >
                <TableCell>
                  <Button
                    variant="ghost"
                    size="icon-sm"
                    aria-label={tfNow("icept.i207", "{open}승인 #{id}", {
                      open: open ? tfNow("common.collapse", "접기") : tfNow("findings.i008", "펼치기"),
                      id: row.id,
                    })}
                    aria-expanded={open}
                    aria-controls={open ? panelID : undefined}
                    onClick={(e) => {
                      e.stopPropagation();
                      toggle(row.id);
                    }}
                  >
                    {open ? <ChevronDownIcon /> : <ChevronRightIcon />}
                  </Button>
                </TableCell>
                <TableCell className="hidden text-muted-foreground sm:table-cell">{row.id}</TableCell>
                <TableCell>
                  <code className="block truncate text-xs">{row.tool_name}</code>
                </TableCell>
                <TableCell className="hidden md:table-cell">
                  <div className="flex flex-col gap-1">
                    <span className="truncate" title={originLabel(row)}>
                      <ApprovalOrigin row={row} />
                    </span>
                    <span className="truncate text-muted-foreground text-xs">
                      {displayBuiltinZh(row.agent_name || row.conv_agent_key)}
                    </span>
                  </div>
                </TableCell>
                <TableCell className="hidden lg:table-cell">
                  <MatchCell row={row} />
                </TableCell>
                <TableCell className="hidden xl:table-cell">
                  <code className="block truncate text-muted-foreground text-xs">{JSON.stringify(row.tool_input)}</code>
                </TableCell>
                <TableCell>
                  <StatusBadge status={row.status} />
                </TableCell>
                <TableCell className="hidden text-muted-foreground text-xs lg:table-cell">
                  {fmtTime(row.created_at)}
                </TableCell>
                <TableCell className="hidden text-muted-foreground text-xs xl:table-cell">
                  {fmtTime(row.decided_at)}
                </TableCell>
              </TableRow>
              {open ? (
                <TableRow className="hover:bg-transparent has-aria-expanded:bg-transparent">
                  <TableCell colSpan={columns} className="whitespace-normal p-0">
                    <section id={panelID} aria-label={tfNow("icept.i208", "승인 상세 #{id}", { id: row.id })}>
                      <ApprovalDetail row={row} busy={busy} decide={decide} revision={revision} />
                    </section>
                  </TableCell>
                </TableRow>
              ) : null}
            </React.Fragment>
          );
        })}
      </TableBody>
    </Table>
  );
}

export function ApprovalRecords({ taskId }: { taskId?: string }) {
  const [rows, setRows] = React.useState<InterceptApprovalRow[]>([]);
  const [pendingRows, setPendingRows] = React.useState<InterceptPending[]>([]);
  const [page, setPage] = React.useState(1);
  const [pageSize, setPageSize] = React.useState(20);
  const [total, setTotal] = React.useState(0);
  const [filter, setFilter] = React.useState<InterceptApprovalFilter>({});
  const [loading, setLoading] = React.useState(true);
  const [refreshing, setRefreshing] = React.useState(false);
  const [error, setError] = React.useState("");
  const [pendingError, setPendingError] = React.useState("");
  const [deciding, setDeciding] = React.useState(false);
  const [revision, setRevision] = React.useState(0);
  const request = React.useRef(0);
  const decisionLock = React.useRef(false);
  const filterID = React.useId();
  const filtered = Boolean(filter.status || filter.decision_source);

  // A task can stay mounted while the user switches between task details.
  // Reset the cursor so the new scope always starts at its newest records.
  // biome-ignore lint/correctness/useExhaustiveDependencies: taskId intentionally resets pagination when scope changes.
  React.useEffect(() => {
    setPage(1);
  }, [taskId]);

  const load = React.useCallback(
    async (manual = false) => {
      const id = ++request.current;
      if (manual) setRefreshing(true);
      try {
        // The approval queue is independent of the current history page and its
        // filter. Older requests must remain actionable even when newer decisions
        // fill the page or a filter would hide them.
        const [history, pending] = await Promise.allSettled([
          taskId
            ? api.interceptTaskPage(taskId, page, pageSize, filter)
            : api.interceptHistoryPage(page, pageSize, filter),
          api.interceptPending(),
        ]);
        if (id !== request.current) return;
        if (history.status === "fulfilled") {
          setRows(history.value.items);
          setTotal(history.value.total);
          setError("");
        } else {
          setError((history.reason as Error).message || tfNow("common.loadFailed", "불러오기 실패"));
        }
        if (pending.status === "fulfilled") {
          setPendingRows(pending.value);
          setPendingError("");
        } else {
          setPendingError((pending.reason as Error).message || tfNow("common.loadFailed", "불러오기 실패"));
        }
        if (manual) setRevision((v) => v + 1);
      } catch (e) {
        if (id === request.current) setError((e as Error).message || tfNow("common.loadFailed", "불러오기 실패"));
      } finally {
        if (id === request.current) {
          setLoading(false);
          setRefreshing(false);
        }
      }
    },
    [taskId, page, pageSize, filter],
  );
  const latestLoad = React.useRef(load);
  latestLoad.current = load;

  React.useEffect(() => {
    void load();
    const timer = setInterval(() => void load(), 5000);
    return () => {
      request.current++;
      clearInterval(timer);
    };
  }, [load]);

  const changePageSize = (next: number) => {
    setPageSize(next);
    setPage(1);
  };

  const changeFilter = (next: InterceptApprovalFilter) => {
    // An in-flight response for the old filter must not repopulate the table.
    request.current++;
    setFilter(next);
    setPage(1);
    setRows([]);
    setTotal(0);
    setError("");
    setLoading(true);
  };

  const decide: Decide = async (id, decision) => {
    if (decisionLock.current) return;
    decisionLock.current = true;
    setDeciding(true);
    try {
      await api.interceptDecide(id, decision);
      // Invalidate a list request started before this decision.
      request.current++;
      // Optimistically drop the decided item from the independent pending queue
      // for instant feedback; the re-fetch below reconciles with server truth.
      setRows((prev) =>
        prev.map((row) => (row.id === id ? { ...row, status: decision, decided_at: new Date().toISOString() } : row)),
      );
      setPendingRows((prev) => prev.filter((row) => row.id !== id));
      setRevision((v) => v + 1);
      toast.success(decision === "allowed" ? tfNow("icept.i209", "실행 허용됨") : tfNow("icept.i210", "실행 거부됨"));
      // Re-fetch counts and rows: a decided item may no longer match the filter.
      await latestLoad.current(true);
    } catch (e) {
      toast.error((e as Error).message);
      await latestLoad.current(true);
    } finally {
      decisionLock.current = false;
      setDeciding(false);
    }
  };

  const historyById = new Map(rows.map((row) => [row.id, row]));
  const pending: InterceptApprovalRow[] = pendingRows
    .filter((row) => !taskId || row.task_id === taskId)
    .map((row) => ({
      conv_title: "",
      conv_agent_key: "",
      rule_name: row.rule_id ? tfNow("icept.i211", "규칙 #{ruleId}", { ruleId: row.rule_id }) : "",
      ...historyById.get(row.id),
      ...row,
    }));
  const title = tfNow("nav.approvals", "차단 승인"); // 세 진입점(사이드바/작업 tab/세션 내장)의 이름을 하나로 통일해 사용자가 개념을 두 개 만들지 않게 한다
  return (
    <div className="flex min-w-0 flex-col gap-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-2">
          <ClipboardListIcon className="size-5 text-muted-foreground" />
          <h1 className="font-semibold text-xl">{title}</h1>
          {pending.length ? <Badge variant="secondary">{pending.length} {tfNow("c2n.i002", "승인 대기")}</Badge> : null}
        </div>
        <Button variant="outline" size="sm" onClick={() => void load(true)} disabled={loading || refreshing}>
          <RefreshCwIcon data-icon="inline-start" className={cn(refreshing && "animate-spin")} />
          {tfNow("common.refresh", "새로 고침")}
        </Button>
      </div>
      <p className="text-muted-foreground text-sm">
        {tfNow("icept.i212", "레코드를 펼쳐 도구 요청과 승인 판정, 당시 컨텍스트와 실행 결과를 보세요.")}
      </p>
      <FieldGroup className="flex-row flex-wrap items-end gap-3" aria-label={tfNow("icept.i213", "승인 기록 필터")}>
        <Field className="w-full sm:w-40">
          <FieldLabel htmlFor={`${filterID}-status`}>{tfNow("icept.i214", "승인 상태")}</FieldLabel>
          <Select
            value={filter.status ?? "all"}
            onValueChange={(value) =>
              changeFilter({
                ...filter,
                status: value === "all" ? undefined : (value as InterceptApprovalFilter["status"]),
              })
            }
          >
            <SelectTrigger id={`${filterID}-status`}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectGroup>
                <SelectItem value="all">{tfNow("tasks.filter.allStatuses", "전체 상태")}</SelectItem>
                <SelectItem value="denied">{tfNow("assets.scopeRejected", "거부됨")}</SelectItem>
                <SelectItem value="pending">{tfNow("c2n.i002", "승인 대기")}</SelectItem>
                <SelectItem value="allowed">{tfNow("icept.i133", "허용됨")}</SelectItem>
                <SelectItem value="timeout">{tfNow("status.task.timeout", "시간 초과")}</SelectItem>
              </SelectGroup>
            </SelectContent>
          </Select>
        </Field>
        <Field className="w-full sm:w-40">
          <FieldLabel htmlFor={`${filterID}-source`}>{tfNow("icept.i215", "판정 출처")}</FieldLabel>
          <Select
            value={filter.decision_source ?? "all"}
            onValueChange={(value) =>
              changeFilter({
                ...filter,
                decision_source: value === "all" ? undefined : (value as InterceptApprovalFilter["decision_source"]),
              })
            }
          >
            <SelectTrigger id={`${filterID}-source`}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectGroup>
                <SelectItem value="all">{tfNow("icept.i216", "모든 출처")}</SelectItem>
                <SelectItem value="model">{tfNow("icept.i217", "모델 판정")}</SelectItem>
                <SelectItem value="rule">{tfNow("icept.i218", "규칙 판정")}</SelectItem>
                <SelectItem value="unknown">{tfNow("icept.i219", "출처 불명")}</SelectItem>
              </SelectGroup>
            </SelectContent>
          </Select>
        </Field>
        {filtered ? (
          <Button variant="ghost" size="sm" onClick={() => changeFilter({})}>
            {tfNow("traffic.clearFilters", "필터 지우기")}
          </Button>
        ) : null}
      </FieldGroup>
      {error ? (
        <Alert variant="destructive">
          <AlertDescription>{tfNow("shell.i247", "기록 로드 실패:")}{error}{tfNow("shell.i248", ". 새로고침 후 재시도하세요.")}</AlertDescription>
        </Alert>
      ) : null}
      {pendingError ? (
        <Alert variant="destructive">
          <AlertDescription>{tfNow("shell.i249", "대기 항목 로드 실패:")}{pendingError}{tfNow("shell.i248", ". 새로고침 후 재시도하세요.")}</AlertDescription>
        </Alert>
      ) : null}
      {pending.length ? (
        <section className="overflow-hidden rounded-xl border">
          <div className="flex items-center gap-2 border-b bg-muted/40 px-4 py-3 font-medium text-sm">
            <ShieldAlertIcon className="size-4" />
            {tfNow("shell.i250", "대기 중(")}{pending.length}）
            <span className="text-muted-foreground text-xs">{tfNow("icept.i220", "펼쳐서 허용 또는 거부")}</span>
          </div>
          <ApprovalTable
            rows={pending}
            busy={deciding}
            decide={decide}
            revision={revision}
            label={tfNow("icept.i221", "처리 대기 승인")}
          />
        </section>
      ) : null}
      <section className="overflow-hidden rounded-xl border">
        <div className="border-b px-4 py-3 font-medium text-sm">
          {filtered ? tfNow("icept.i222", "필터 결과") : tfNow("icept.i223", "전체 기록")}（{total}）
        </div>
        {loading ? (
          <div className="flex flex-col gap-3 p-4">
            <Skeleton className="h-10 w-full" />
            <Skeleton className="h-10 w-full" />
            <Skeleton className="h-10 w-full" />
          </div>
        ) : null}
        {!loading && !rows.length && !error ? (
          <Empty>
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <ClipboardListIcon />
              </EmptyMedia>
              <EmptyTitle>
                {filtered ? tfNow("icept.i224", "필터 조건에 맞는 승인 기록 없음") : tfNow("icept.i225", "승인 기록 없음")}
              </EmptyTitle>
              <EmptyDescription>
                {filtered
                  ? tfNow("icept.i226", "승인 상태나 판정 출처를 조정하거나 필터를 지워 전체 보기.")
                  : tfNow("icept.i227", "규칙이나 모델이 승인 결정을 내리면 기록이 여기 표시됩니다.")}
              </EmptyDescription>
            </EmptyHeader>
          </Empty>
        ) : null}
        {rows.length ? (
          <ApprovalTable
            rows={rows}
            busy={deciding}
            decide={decide}
            revision={revision}
            label={tfNow("icept.i228", "승인 기록 목록")}
          />
        ) : null}
        {!loading && !error ? (
          <TablePagination
            page={page}
            pageSize={pageSize}
            total={total}
            onPageChange={setPage}
            onPageSizeChange={changePageSize}
            pageSizeOptions={[10, 20, 50]}
          />
        ) : null}
      </section>
    </div>
  );
}
