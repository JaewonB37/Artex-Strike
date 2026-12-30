"use client";

import * as React from "react";

import Link from "next/link";

import { ArrowLeftIcon, TriangleAlertIcon } from "lucide-react";

import { Button } from "@/components/ui/button";
import { type ChainItem, GROUP_LABEL } from "@/lib/chain-model";
import { tfNow } from "@/lib/i18n/now";
import type { AgentPromptChain as AgentPromptChainData } from "@/lib/types";
import { cn } from "@/lib/utils";

import {
  ConfigActions,
  DeferredDetail,
  ExcludedToolDetail,
  Kv,
  LLMDetail,
  MCPDetail,
  MemberList,
  ModelDetail,
  SegmentDetail,
  SkillDetail,
  ToolsDetail,
} from "./chain-details";
import { StatusWord } from "./chain-status";
import type { PromptChainController } from "./use-prompt-chain";

const linkCls =
  "inline-flex h-6 items-center rounded px-1.5 text-muted-foreground text-xs hover:bg-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-foreground";

function agentHref(chain: AgentPromptChainData) {
  return `/system/agents/detail?key=${encodeURIComponent(chain.agent_key)}`;
}

function linkFor(chain: AgentPromptChainData, item: ChainItem): { label: string; href: string } {
  if (item.id === "llm" || item.id === "seg:profile_prompt")
    return { label: tfNow("dashboard.llmConfig", "LLM 설정"), href: "/system/llm" };
  if (item.id === "skills" || item.id.startsWith("skill:")) return { label: "Skill", href: "/system/skills" };
  if (item.id === "seg:host_tools" || item.id.startsWith("xtool:"))
    return { label: tfNow("nav.tools", "도구"), href: "/system/tools" };
  if (item.id === "mcp" || item.id.startsWith("mcp:") || item.id === "seg:deferred_tools") {
    return { label: "MCP", href: "/system/mcp" };
  }
  return { label: tfNow("chain.i086", "Agent 구성"), href: agentHref(chain) };
}

export function ChainInspector({ pc }: { pc: PromptChainController }) {
  const { model, chain } = pc;
  if (!model || !chain) {
    return (
      <div className="grid gap-2 pt-1">
        {Array.from({ length: 5 }).map((_, i) => (
          <div key={i} className="h-9 animate-pulse rounded-md border bg-muted/40" />
        ))}
      </div>
    );
  }
  const item = pc.item(pc.sel);
  return item ? <DetailView pc={pc} item={item} chain={chain} /> : <Overview pc={pc} chain={chain} />;
}

function Overview({ pc, chain }: { pc: PromptChainController; chain: AgentPromptChainData }) {
  const model = pc.model!;
  const n = model.attention.length;
  return (
    <div className="grid content-start gap-3.5 pt-1">
      <h2 className="font-semibold text-base">
        {n > 0 ? tfNow("chain.i087", "{n}개 주의 필요", { n: n }) : tfNow("chain.i088", "모두 정상")}
      </h2>
      <p className="-mt-2 text-muted-foreground text-xs leading-relaxed">
        {n > 0
          ? tfNow("chain.i089", "나머지 구간은 정상. 「보기」가 있는 항목을 클릭해 대상을 찾으세요.")
          : tfNow("chain.i090", "이상 없음. 목록이나 그래프의 항목을 클릭해 상세 보기.")}
      </p>
      {n > 0 && (
        <div className="grid gap-0.5">
          {model.attention.map((a, i) => {
            const target = a.itemId ? pc.item(a.itemId) : undefined;
            return (
              <button
                key={i}
                type="button"
                className={cn(
                  "flex w-full items-start gap-2 rounded-md px-2 py-1 text-left",
                  target ? "hover:bg-accent" : "cursor-default",
                  "focus-visible:ring-2 focus-visible:ring-foreground",
                )}
                onClick={() => (target ? pc.reveal(target.id) : undefined)}
              >
                <span className="min-w-0 flex-1 text-sm leading-5">{a.text}</span>
                {target && (
                  <span className="inline-flex shrink-0 items-center gap-1 pt-0.5 text-amber-700 text-xs dark:text-amber-400">
                    <TriangleAlertIcon className="size-3.5" aria-hidden="true" />
                    {tfNow("chain.i220", "보기")}
                  </span>
                )}
              </button>
            );
          })}
        </div>
      )}
      {model.notes.length > 0 && (
        <div>
          <div className="mb-1.5 text-muted-foreground text-xs">{tfNow("vi.i022", "설명")} {model.notes.length} {tfNow("chain.i221", "건 · 주의 필요에 미포함")}</div>
          <div className="grid gap-1">
            {model.notes.map((t, i) => (
              <p key={i} className="px-2 text-muted-foreground text-xs leading-relaxed">
                {t}
              </p>
            ))}
          </div>
        </div>
      )}
      <div>
        <div className="mb-1 text-muted-foreground text-xs">{tfNow("chain.i091", "해석 요약")}</div>
        <Kv
          rows={[
            [tfNow("tasks.i110", "모델"), <span className="font-mono text-xs">{model.summary.model}</span>],
            [tfNow("chain.i092", "구성 출처"), `${model.summary.profile} · ${model.summary.sourceLabel}`],
            [tfNow("llm.i292", "개별 프롬프트"), model.summary.prompt],
            [tfNow("chain.i031", "사고 강도"), `${model.summary.effort}（${model.summary.effortSource}）`],
          ]}
        />
      </div>
      <div>
        <div className="mb-1 text-muted-foreground text-xs">{tfNow("shell.i036", "설정하기")}</div>
        <div className="flex flex-wrap gap-1">
          {[
            [tfNow("chain.i086", "Agent 구성"), agentHref(chain)],
            [tfNow("dashboard.llmConfig", "LLM 설정"), "/system/llm"],
            ["Skill", "/system/skills"],
            [tfNow("nav.tools", "도구"), "/system/tools"],
            ["MCP", "/system/mcp"],
          ].map(([label, href]) => (
            <Link key={href} href={href} className={linkCls}>
              {label} ↗
            </Link>
          ))}
        </div>
      </div>
      <p className="text-muted-foreground text-xs leading-relaxed">
        {tfNow("chain.i222", "이는 읽기 전용 프로젝션입니다. MCP에 대한 연결이 없고 자격 증명이 없습니다. 런타임 주입 지점은 위치와 조건만 제공하고 텍스트를 확장하지 않습니다.")}
      </p>
    </div>
  );
}

function DetailView({ pc, item, chain }: { pc: PromptChainController; item: ChainItem; chain: AgentPromptChainData }) {
  const model = pc.model!;
  const parent = pc.parentOf(item.id);
  const totalOrdered = model.items.filter((i) => i.order != null).length;
  const pos = item.order
    ? tfNow("chain.i093", "{order}번째 / 총 {totalordered}개", { order: item.order, totalordered: totalOrdered })
    : parent
      ? tfNow("chain.i094", "「{title}」에 속함", { title: parent.title })
      : item.id === "model"
        ? tfNow("chain.i095", "어셈블리 결과")
        : GROUP_LABEL[item.group].split(" · ")[0];
  const link = linkFor(chain, item);
  const related = pc.related(item.id);
  // 「본문」 객체는 본문만 표시한다. 독립 프롬프트는 전용 객체와 「LLM 설정」 객체에서만 편집한다.
  const configurable = item.id === "llm" || item.id === "seg:profile_prompt";

  return (
    <div className="grid content-start gap-3 pt-1">
      <div className="-ml-1 flex items-center gap-2">
        <button
          type="button"
          className="inline-flex h-7 items-center gap-1 rounded-md px-1.5 text-muted-foreground text-xs hover:bg-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-foreground"
          onClick={() => {
            void (async () => {
              if (!(await pc.confirmDiscard())) return;
              void pc.select(null);
            })();
          }}
        >
          <ArrowLeftIcon className="size-3.5" /> {tfNow("nav.dashboard", "개요")}
        </button>
      </div>
      <div className="flex flex-wrap items-baseline gap-3">
        <h2 className="font-semibold text-base">{item.title}</h2>
        <span className="text-muted-foreground text-xs">{pos}</span>
      </div>
      <p className="-mt-2 flex flex-wrap items-center gap-1.5 text-muted-foreground text-xs">
        <StatusWord state={item.state} word={item.stateWord} />
        <span>{item.note}</span>
      </p>
      {parent && (
        <div className="flex flex-wrap gap-2">
          <Button
            size="sm"
            variant="outline"
            className="text-xs focus-visible:ring-2 focus-visible:ring-foreground"
            onClick={() => pc.reveal(parent.id)}
          >
            {tfNow("chain.i223", "\"")}{parent.title}」
          </Button>
        </div>
      )}
      {configurable && (
        <ConfigActions chain={chain} target={item.target} onReload={pc.reload} onDirtyChange={pc.setDirty} />
      )}
      <Body pc={pc} item={item} chain={chain} />
      {related.length > 0 && (
        <div>
          <div className="mb-1.5 text-muted-foreground text-xs">{tfNow("chain.i096", "관련")}</div>
          <div className="flex flex-wrap gap-2">
            {related.map((r) => (
              <Button
                key={r.id}
                size="sm"
                variant="outline"
                className="text-xs focus-visible:ring-2 focus-visible:ring-foreground"
                onClick={() => pc.reveal(r.id)}
              >
                {r.title}
              </Button>
            ))}
          </div>
        </div>
      )}
      <div>
        <div className="mb-1 text-muted-foreground text-xs">{tfNow("shell.i036", "설정하기")}</div>
        <div className="flex flex-wrap gap-1">
          <Link href={link.href} className={linkCls}>
            {link.label} ↗
          </Link>
        </div>
      </div>
    </div>
  );
}

function GroupBody({ pc, item, intro }: { pc: PromptChainController; item: ChainItem; intro: string }) {
  return (
    <div className="grid gap-3">
      <p className="text-muted-foreground text-xs leading-relaxed">{intro}</p>
      <MemberList item={item} onSelect={pc.reveal} />
    </div>
  );
}

function Body({ pc, item, chain }: { pc: PromptChainController; item: ChainItem; chain: AgentPromptChainData }) {
  const model = pc.model!;
  const t = item.target;
  if (t.kind === "segment") {
    return <SegmentDetail seg={chain.segments.find((s) => s.key === t.key)} onCopyText={pc.copyText} />;
  }
  switch (t.kind) {
    case "deferred":
      return <DeferredDetail chain={chain} onSelect={pc.reveal} />;
    case "llm":
      return <LLMDetail chain={chain} onCopyText={pc.copyText} />;
    case "skill":
      return <SkillDetail skill={chain.skills.find((s) => s.name === t.name)} />;
    case "skills":
      return (
        <GroupBody
          pc={pc}
          item={item}
          intro={tfNow("chain.i097", "호스트 바인딩; 치트시트는 이름·설명만, 본문은 필요 시 이름으로 로드.")}
        />
      );
    case "code":
      return (
        <GroupBody
          pc={pc}
          item={item}
          intro={tfNow("chain.i098", "코드 상수 연결 — UI 변경 불가; 개별 프롬프트도 대체 불가. 구간 클릭 시 본문 표시.")}
        />
      );
    case "runtime":
      return (
        <GroupBody
          pc={pc}
          item={item}
          intro={tfNow("chain.i099", "런타임에 작업의 당시 사실로 주입; 정적 보기는 위치와 게이팅만 표시, 본문 미표시.")}
        />
      );
    case "tools":
      return <ToolsDetail chain={chain} />;
    case "mcp":
      return <MCPDetail mcp={chain.mcp.find((m) => m.id === t.id)} />;
    case "mcp-group":
      return (
        <GroupBody
          pc={pc}
          item={item}
          intro={tfNow("chain.i100", "이 서버들은 요청과 함께 전달; 열어 상태와 도구 캐시 확인. 읽기 전용 캐시, 연결 안 함.")}
        />
      );
    case "excluded":
      return <GroupBody pc={pc} item={item} intro={tfNow("chain.i101", "제외 항목은 상시 표시 — 힌트 뒤에 숨기지 않음.")} />;
    case "excluded-tool":
      return <ExcludedToolDetail tool={chain.tools.excluded.find((x) => x.key === t.key)} />;
    case "model":
      return (
        <ModelDetail chain={chain} items={model.items} onSelect={pc.reveal} onCopyStatic={() => void pc.copyStatic()} />
      );
    default:
      return null;
  }
}
