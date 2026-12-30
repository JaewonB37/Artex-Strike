"use client";

import * as React from "react";

import { CopyIcon } from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { api } from "@/lib/api";
import type { ChainItem, Target } from "@/lib/chain-model";
import { modeLabel, promptScopeLabel } from "@/lib/chain-model";
import { EFFORT_LEVELS, fromStore, toStore } from "@/lib/effort";
import { tfNow } from "@/lib/i18n/now";
import type {
  AgentPromptChain as AgentPromptChainData,
  PromptChainMCP,
  PromptChainSegment,
  PromptChainSkill,
  PromptChainTool,
} from "@/lib/types";
import { cn } from "@/lib/utils";

import { StatusWord } from "./chain-status";

const fmt = (n: number) => n.toLocaleString("en-US");
const copyCls = "text-xs focus-visible:ring-2 focus-visible:ring-foreground";

/** 키-값: 88px 키 열 + 유동 폭 값 열. 키는 12px, 값은 14px. */
export function Kv({ rows }: { rows: [string, React.ReactNode][] }) {
  return (
    <dl className="mb-3.5 grid grid-cols-[88px_minmax(0,1fr)] gap-x-3 gap-y-1.5">
      {rows.map(([k, v], i) => (
        <React.Fragment key={`${k}-${i}`}>
          <dt className="text-muted-foreground text-xs leading-5">{k}</dt>
          <dd className="m-0 break-words text-sm leading-5">{v}</dd>
        </React.Fragment>
      ))}
    </dl>
  );
}

/** 그룹 상세가 공유하는 구성원 목록: 구성원 상태와 순서는 모두 모델에서 오며 API 데이터를 각자 해석하지 않는다. */
export function MemberList({ item, onSelect }: { item: ChainItem; onSelect: (id: string) => void }) {
  const kids = item.children ?? [];
  if (kids.length === 0) return null;
  return (
    <div>
      <div className="mb-1.5 text-muted-foreground text-xs">{tfNow("chain.i192", "멤버")} {kids.length} {tfNow("common.items", "건")}</div>
      <div className="grid gap-0.5">
        {kids.map((c) => (
          <button
            key={c.id}
            type="button"
            className="flex min-h-8 w-full items-center gap-2 rounded-md px-2 py-1 text-left hover:bg-accent focus-visible:ring-2 focus-visible:ring-foreground"
            onClick={() => onSelect(c.id)}
          >
            <span className="min-w-0 flex-1 truncate text-sm" title={c.title}>
              {c.title}
            </span>
            <StatusWord state={c.state} word={c.stateWord} />
            {c.chars != null && (
              <span className="font-mono text-muted-foreground text-xs tabular-nums">{fmt(c.chars)}</span>
            )}
          </button>
        ))}
      </div>
    </div>
  );
}

function leadOf(seg: PromptChainSegment): string {
  switch (seg.kind) {
    case "profile_prompt":
      return tfNow(
        "chain.i006",
        "사용자 작성 일반 텍스트 2개 레이어: 구성 기본값(LLM 구성 페이지)과 이 Agent 재정의(이 페이지). 재정의가 우선하며 상속 스위치 영향 없음. 변수 미해석, 주입 위치가 본문 앞/뒤/대체를 결정.",
      );
    case "body":
      return seg.present
        ? tfNow("chain.i007", "프롬프트 본문; 출처: {source}, Agent 설정에서 편집 가능.", {
            source: seg.source_label || seg.source,
          })
        : tfNow("chain.i008", "개별 프롬프트로 대체됨; 스킬 인덱스와 코드 고정 테일은 유지.");
    case "skill_index":
      return tfNow("chain.i009", "바인딩된 Skill에서 생성된 치트시트 블록 — 이름과 설명만 나열, 본문은 필요 시 로드.");
    case "host":
      return tfNow("chain.i010", "호스트가 배포 환경에 따라 주입하는 로컬 도구 목록; 구성 레이어로 재정의 불가.");
    case "code_tail":
      return tfNow("chain.i011", "코드 상수, UI 변경 불가; 구성 레이어는 하드 경계를 넘을 수 없습니다.");
    default:
      return tfNow("chain.i012", "읽기 전용 프로젝션; 런타임 세그먼트는 본문을 펼치지 않습니다.");
  }
}

export function SegmentDetail({
  seg,
  onCopyText,
}: {
  seg?: PromptChainSegment;
  onCopyText: (text: string, what: string) => void;
}) {
  if (!seg) return <p className="text-muted-foreground text-sm">{tfNow("chain.i013", "(세그먼트 없음)")}</p>;
  const text = seg.text.replace(/^[\r\n]+/, "");
  // 설정했지만 적용되지 않은 독립 프롬프트도 원문을 함께 보낸다. 상세에서 사용자가 무엇을 썼는지 볼 수 있어야 하고, 미적용이라는 사실도 그대로 표시한다.
  const showText = seg.available && text !== "" && (seg.present || seg.kind === "profile_prompt");
  return (
    <div className="grid gap-3">
      <p className="text-muted-foreground text-xs leading-relaxed">{leadOf(seg)}</p>
      <Kv
        rows={[
          [tfNow("shell.egress.sourcePrefix", "출처"), seg.source_label || seg.source],
          [tfNow("chain.i014", "자"), seg.chars ? fmt(seg.chars) : "0"],
          [
            tfNow("tasks.table.status", "상태"),
            seg.present ? tfNow("chain.i015", "어셈블리 포함") : tfNow("chain.i016", "미적용"),
          ],
        ]}
      />
      {seg.gate && <p className="text-muted-foreground text-xs">{tfNow("chain.i193", "게이트:")}{seg.gate}</p>}
      {!seg.present && seg.reason && <p className="text-muted-foreground text-xs">{seg.reason}</p>}
      {!seg.present && seg.kind === "profile_prompt" && text !== "" && (
        <p className="text-muted-foreground text-xs">{tfNow("chain.i017", "아래는 구성의 원문으로, 이번 어셈블리에 주입되지 않음.")}</p>
      )}
      {showText && (
        <>
          <Button
            size="sm"
            variant="outline"
            className={cn("justify-self-start", copyCls)}
            onClick={() =>
              onCopyText(text, seg.present ? tfNow("chain.i018", "이 프롬프트 구간") : tfNow("chain.i019", "구성 원문"))
            }
          >
            <CopyIcon className="size-3.5" />{" "}
            {seg.present ? tfNow("chain.i020", "이 구간 복사") : tfNow("chain.i021", "원문 복사")}
          </Button>
          <pre className="max-h-80 overflow-auto whitespace-pre-wrap break-words rounded-md border bg-muted/40 p-3 font-mono text-xs leading-relaxed">
            {text}
          </pre>
        </>
      )}
      <p className="rounded-md border bg-muted/20 p-3 text-muted-foreground text-xs leading-relaxed">
        {tfNow("chain.i194", "읽기 전용 프로젝션: MCP에 연결되지 않고 자격 증명이 없습니다. 실행 중에는 사출 위치와 조건만 표시되고 텍스트는 확장되지 않습니다.")}
      </p>
    </div>
  );
}

export function DeferredDetail({ chain, onSelect }: { chain: AgentPromptChainData; onSelect: (id: string) => void }) {
  const seg = chain.segments.find((s) => s.kind === "deferred_tools");
  return (
    <div className="grid gap-3">
      <p className="text-muted-foreground text-xs leading-relaxed">
        {tfNow("chain.i195", "지연 도구의 스키마는 요청과 함께 독립적인 두 번째 시스템 세그먼트로 전달됩니다. 정적 뷰가 MCP에 연결되어 있지 않습니다.")}
      </p>
      {chain.tools.deferred_names.length > 0 && (
        <div>
          <div className="mb-1.5 text-muted-foreground text-xs">{tfNow("chain.i196", "지연 도구(")}{chain.tools.deferred_names.length}）</div>
          <div className="flex flex-wrap gap-1">
            {chain.tools.deferred_names.map((name) => (
              <Badge key={name} variant="outline" className="px-1.5 py-0 font-mono text-xs">
                {name}
              </Badge>
            ))}
          </div>
        </div>
      )}
      {seg && (
        <button
          type="button"
          className="rounded-md border px-2 py-1.5 text-left hover:bg-accent focus-visible:ring-2 focus-visible:ring-foreground"
          onClick={() => onSelect(`seg:${seg.key}`)}
        >
          <span className="block truncate text-sm">{seg.title}</span>
          <span className="mt-0.5 block text-muted-foreground text-xs">
            {seg.gate || seg.reason || tfNow("chain.i022", "조건부 주입")}
          </span>
        </button>
      )}
    </div>
  );
}

export function LLMDetail({
  chain,
  onCopyText,
}: {
  chain: AgentPromptChainData;
  onCopyText: (text: string, what: string) => void;
}) {
  const llm = chain.llm;
  const profile = chain.segments.find((s) => s.kind === "profile_prompt");
  const profileText = (profile?.text ?? "").replace(/^[\r\n]+|[\r\n]+$/g, "");
  const proof = `${chain.agent_key} → #${llm.profile_id ?? "?"} · ${llm.source_label} · ${llm.prompt_scope ?? "none"} · ${modeLabel(llm.prompt_mode)} · inherit ${llm.prompt_apply_inherited ? "on" : "off"} · ${fmt(llm.prompt_chars)}c`;
  const effortSource =
    llm.effort_source === "override"
      ? tfNow("chain.i023", "재정의(이 Agent)")
      : llm.effort_source === "profile"
        ? tfNow("chain.i024", "구성 자체")
        : tfNow("llm.i101", "미설정");
  return (
    <div className="grid gap-3">
      <Kv
        rows={[
          [
            tfNow("mcp.i033", "구성"),
            tfNow("chain.i025", "{name}{profileId}", {
              name: llm.name || tfNow("ag.i147", "미해결"),
              profileId: llm.profile_id ? ` · #${llm.profile_id}` : "",
            }),
          ],
          [
            tfNow("tasks.i110", "모델"),
            <span className="font-mono text-xs">{`${llm.format} · ${llm.model || "—"}`}</span>,
          ],
          [tfNow("shell.egress.sourcePrefix", "출처"), llm.source_label],
          [
            tfNow("llm.i292", "개별 프롬프트"),
            llm.prompt_scope === "agent_disabled"
              ? tfNow("chain.i026", "이 Agent에서 꺼짐(주입 안 함)")
              : tfNow("chain.i027", "{promptScope} · {promptMode} · {promptChars}자 · {promptActive}", {
                  promptScope: promptScopeLabel(llm.prompt_scope),
                  promptMode: modeLabel(llm.prompt_mode),
                  promptChars: fmt(llm.prompt_chars),
                  promptActive: llm.prompt_active ? tfNow("chain.i028", "적용 중") : tfNow("chain.i016", "미적용"),
                }),
          ],
          [
            tfNow("llm.i102", "구성 기본값"),
            tfNow("chain.i029", "{defaultPromptMode} · {defaultPromptChars}자 · 상속{promptApplyInherited}", {
              defaultPromptMode: modeLabel(llm.default_prompt_mode ?? ""),
              defaultPromptChars: fmt(llm.default_prompt_chars ?? 0),
              promptApplyInherited: llm.prompt_apply_inherited ? tfNow("chain.i030", "켜짐") : tfNow("llm.i294", "끔"),
            }),
          ],
          [
            tfNow("chain.i031", "사고 강도"),
            tfNow("chain.i032", "{effort}（{effortsource}）", {
              effort: llm.effort || tfNow("llm.i101", "미설정"),
              effortsource: effortSource,
            }),
          ],
        ]}
      />
      <p className="text-muted-foreground text-xs leading-relaxed">
        {tfNow("chain.i197", "독립 프롬프트는 2단계:")}<b>{tfNow("llm.i102", "구성 기본값")}</b>{tfNow("chain.i198", "LLM 구성 페이지에서 편집하고 \"상속 시에도 적용됩니다\"를 바인딩하거나 켤 때만 삽입합니다.")}
        <b>{tfNow("chain.i033", "이 Agent 재정의")}</b>{tfNow("chain.i199", "아래 편집 내용은 항상 우선 순위를 가지며 상속 전환의 대상이 되지 않습니다.")}
      </p>
      <p className="text-muted-foreground text-xs leading-relaxed">
        {tfNow("chain.i200", "정적 보기: 미리보기/명시적 바인딩/전역 활성화 해상도를 누릅니다. 작업 체인 및 세션 핀에서 실행될 때 다른 구성을 사용할 수 있습니다.")}
      </p>
      {profile && !profile.present && profile.reason && (
        <p className="text-muted-foreground text-xs">{profile.reason}</p>
      )}
      <div className="flex flex-wrap items-center gap-2">
        <Button
          size="sm"
          variant="outline"
          className={copyCls}
          onClick={() => onCopyText(proof, tfNow("chain.i034", "해석 증명"))}
        >
          <CopyIcon className="size-3.5" /> {tfNow("chain.i201", "증명 문자열 복사")}
        </Button>
        <code
          className="min-w-0 flex-1 truncate rounded-md border bg-muted/30 px-2 py-1 font-mono text-muted-foreground text-xs"
          title={proof}
        >
          {proof}
        </code>
      </div>
      {profileText && (
        <>
          <p className="text-muted-foreground text-xs">
            {profile?.present
              ? tfNow("chain.i035", "어셈블리에 들어간 개별 프롬프트 원문")
              : tfNow("chain.i036", "구성 원문 — 이번 어셈블리에 미주입")}
          </p>
          <pre className="max-h-80 overflow-auto whitespace-pre-wrap break-words rounded-md border bg-muted/40 p-3 font-mono text-xs leading-relaxed">
            {profileText}
          </pre>
        </>
      )}
    </div>
  );
}

const SKILL_STATE_LABEL = {
  described: tfNow("chain.i037", "설명 있음"),
  name_only: tfNow("chain.i038", "이름만(예산 소진)"),
  absent: tfNow("chain.i039", "치트시트 밖"),
} as const;

export function SkillDetail({ skill }: { skill?: PromptChainSkill }) {
  if (!skill) return <p className="text-muted-foreground text-sm">{tfNow("chain.i040", "(Skill 없음)")}</p>;
  return (
    <div className="grid gap-3">
      <p className="text-muted-foreground text-xs leading-relaxed">
        {tfNow("chain.i202", "Skill은 요청 시 로드되는 기능 패키지입니다. 빠른 확인 블록에는 이름과 설명만 나열되고, 모델에서 필요할 때 텍스트는 이름별로 로드됩니다.")}
      </p>
      <Kv
        rows={[
          [tfNow("chain.i041", "치트시트"), SKILL_STATE_LABEL[skill.index_state] ?? tfNow("chain.i039", "치트시트 밖")],
          [
            tfNow("chain.i042", "MCP 게이팅"),
            skill.mcp_gated.length ? skill.mcp_gated.join("、") : tfNow("common.none", "없음"),
          ],
          [
            tfNow("chain.i043", "바인딩"),
            skill.in_index ? tfNow("chain.i044", "바인딩됨 · 치트시트 포함") : tfNow("chain.i045", "바인딩됨 · 인덱스 밖"),
          ],
        ]}
      />
      {skill.description ? (
        <div>
          <div className="mb-1.5 text-muted-foreground text-xs">{tfNow("chain.i046", "설명 전체")}</div>
          <p className="text-sm leading-relaxed">{skill.description}</p>
        </div>
      ) : (
        <p className="text-muted-foreground text-xs">{tfNow("ag.noDesc", "(설명 없음)")}</p>
      )}
    </div>
  );
}

export function ToolsDetail({ chain }: { chain: AgentPromptChainData }) {
  return (
    <div className="grid gap-3">
      <p className="text-muted-foreground text-xs leading-relaxed">
        {tfNow("chain.i203", "도구 스키마는 시스템 텍스트를 입력하지 않으며 요청과 별도로 제공됩니다. 지연된 도구는 두 번째 시스템 섹션으로 이동합니다.")}
      </p>
      <ToolGroup name={tfNow("ag.builtin", "내장")} items={chain.tools.builtin} />
      <ToolGroup name={tfNow("ag.custom", "커스텀")} items={chain.tools.custom} />
      <ToolGroup name={tfNow("traffic.title", "트래픽")} items={chain.tools.traffic} />
      <ToolGroup name="Shell" items={chain.tools.shell} />
      {chain.tools.deferred_names.length > 0 && (
        <div>
          <div className="mb-1.5 text-muted-foreground text-xs">{tfNow("chain.i204", "지연 스키마(")}{chain.tools.deferred_names.length}）</div>
          <p className="font-mono text-muted-foreground text-xs leading-relaxed">
            {chain.tools.deferred_names.join("、")}
          </p>
        </div>
      )}
    </div>
  );
}

function ToolLine({ item }: { item: PromptChainTool }) {
  return (
    <li className="rounded-md border px-2 py-1.5">
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-mono text-sm">{item.key}</span>
        {item.deferred && (
          <Badge variant="outline" className="px-1.5 py-0 text-xs">
            {tfNow("chain.i205", "지연 스키마")}
          </Badge>
        )}
        {item.gate && (
          <Badge variant="outline" className="px-1.5 py-0 text-muted-foreground text-xs">
            {item.gate}
          </Badge>
        )}
      </div>
      {item.description && <p className="mt-0.5 line-clamp-2 text-muted-foreground text-xs">{item.description}</p>}
    </li>
  );
}

function ToolGroup({ name, items }: { name: string; items: PromptChainTool[] }) {
  if (items.length === 0) return null;
  return (
    <div>
      <div className="mb-1.5 text-muted-foreground text-xs">
        {name}（{items.length}）
      </div>
      <ul className="grid gap-1">
        {items.map((t) => (
          <ToolLine key={t.key} item={t} />
        ))}
      </ul>
    </div>
  );
}

export function MCPDetail({ mcp }: { mcp?: PromptChainMCP }) {
  if (!mcp) return <p className="text-muted-foreground text-sm">{tfNow("chain.i047", "(MCP 없음)")}</p>;
  const health =
    mcp.health === "ok"
      ? tfNow("chain.i048", "상태")
      : mcp.health === "failed"
        ? tfNow("chain.i049", "마지막 실패")
        : tfNow("mcp.i007", "미검사");
  return (
    <div className="grid gap-3">
      <Kv
        rows={[
          ["transport", mcp.transport],
          [tfNow("chain.i048", "상태"), health],
          [tfNow("nav.tools", "도구"), tfNow("chain.i050", "{toolCount}개", { toolCount: mcp.tool_count })],
          [
            tfNow("chain.i051", "캐시"),
            mcp.cache_stale ? tfNow("chain.i052", "오래되었을 수 있음") : tfNow("chain.i053", "최신"),
          ],
        ]}
      />
      <p className="text-muted-foreground text-xs leading-relaxed">
        {tfNow("icept.i085", "패턴")} {mcp.mode}
        {mcp.skill ? tfNow("chain.i054", " · Skill「{skill}」로 잠금 해제", { skill: mcp.skill }) : ""}{tfNow("chain.i206", "；읽기 전용 캐시, 미연결.")}
        {mcp.last_error ? tfNow("chain.i055", " 마지막 오류: {lastError}", { lastError: mcp.last_error }) : ""}
      </p>
      <ul className="grid gap-0.5">
        {mcp.tools.map((t) => (
          <li key={t.name} className="font-mono text-xs leading-relaxed">
            {t.name}
            {t.description && <span className="ml-1 font-sans text-muted-foreground">— {t.description}</span>}
          </li>
        ))}
      </ul>
    </div>
  );
}

/** 모델 요청의 조립 결과 미리 보기: 이어 붙이는 순서대로 각 구간의 첫머리를 나열하고, 누르면 그 구간으로 이동한다. */
export function ModelDetail({
  chain,
  items,
  onSelect,
  onCopyStatic,
}: {
  chain: AgentPromptChainData;
  items: ChainItem[];
  onSelect: (id: string) => void;
  onCopyStatic: () => void;
}) {
  const ordered = items.filter((i) => i.group === "system" && i.order != null);
  const previewOf = (it: ChainItem): string => {
    const t = it.target;
    if (t.kind === "segment") {
      const seg = chain.segments.find((s) => s.key === t.key);
      if (!seg || !seg.available) return tfNow("chain.i056", "[런타임 전용, 미수집]");
      const line = seg.text.replace(/^\s+/, "").split("\n")[0]?.trim();
      return line || tfNow("chain.i057", "({chars}자)", { chars: fmt(seg.chars) });
    }
    if (t.kind === "code") {
      const first = chain.segments
        .filter((s) => s.kind === "code_tail" && s.present && s.available)
        .map((s) => s.text.replace(/^\s+/, "").split("\n")[0]?.trim())
        .find(Boolean);
      return first || tfNow("chain.i058", "[코드 상수 · {chars}자]", { chars: fmt(it.chars ?? 0) });
    }
    if (t.kind === "runtime") return tfNow("chain.i056", "[런타임 전용, 미수집]");
    return it.note;
  };
  return (
    <div className="grid gap-3">
      <Kv
        rows={[
          ["system", tfNow("chain.i059", "{chars}자", { chars: fmt(chain.totals.chars) })],
          ["tokens", tfNow("chain.i060", "약 {estTokens}", { estTokens: fmt(chain.totals.est_tokens) })],
          ["tools", tfNow("chain.i061", "{total}개", { total: chain.tools.total })],
          [tfNow("chain.i062", "두 번째 system"), tfNow("chain.i022", "조건부 주입")],
        ]}
      />
      <div>
        <div className="mb-1.5 text-muted-foreground text-xs">
          {tfNow("chain.i063", "어셈블리 결과 미리보기 · 클릭하여 해당 구간으로")}
        </div>
        <div className="overflow-hidden rounded-md border">
          {ordered.map((it) => (
            <button
              key={it.id}
              type="button"
              className="grid w-full grid-cols-[104px_minmax(0,1fr)] items-start border-t text-left first:border-t-0 hover:bg-accent focus-visible:ring-2 focus-visible:ring-foreground"
              onClick={() => onSelect(it.id)}
            >
              <span className="h-full border-r px-2 py-1.5 text-muted-foreground text-xs">
                {it.order} {it.title}
              </span>
              <span className="min-w-0 truncate px-2.5 py-1.5 font-mono text-xs">{previewOf(it)}</span>
            </button>
          ))}
        </div>
      </div>
      <Button size="sm" variant="outline" className={cn("justify-self-start", copyCls)} onClick={onCopyStatic}>
        <CopyIcon className="size-3.5" /> {tfNow("chain.i207", "정적 프롬프트 복사")}
      </Button>
      {chain.warnings.length > 0 && (
        <ul className="list-disc pl-5 text-muted-foreground text-xs">
          {chain.warnings.map((w, i) => (
            <li key={i}>{w}</li>
          ))}
        </ul>
      )}
    </div>
  );
}

export function ExcludedToolDetail({ tool }: { tool?: { key: string; reason: string } }) {
  if (!tool) return <p className="text-muted-foreground text-sm">{tfNow("chain.i064", "(도구 없음)")}</p>;
  return (
    <Kv
      rows={[
        [tfNow("nav.tools", "도구"), <span className="font-mono text-xs">{tool.key}</span>],
        [tfNow("tasks.table.status", "상태"), tfNow("chain.i065", "이번 요청에 미포함")],
        [tfNow("chain.i066", "이유"), tool.reason],
      ]}
    />
  );
}

type PromptChoice = "inherit" | "override" | "disabled";

function choiceOf(scope?: string): PromptChoice {
  return scope === "agent_override" ? "override" : scope === "agent_disabled" ? "disabled" : "inherit";
}

const PROMPT_CHOICE_LABEL: Record<PromptChoice, string> = {
  inherit: tfNow("chain.i067", "구성 기본값 상속(재정의 없음)"),
  override: tfNow("chain.i033", "이 Agent 재정의"),
  disabled: tfNow("chain.i068", "주입 안 함(이 Agent만)"),
};

export function ConfigActions({
  chain,
  target,
  onReload,
  onDirtyChange,
}: {
  chain: AgentPromptChainData;
  target: Target;
  onReload: () => void;
  onDirtyChange: (dirty: boolean) => void;
}) {
  const [busy, setBusy] = React.useState(false);
  const [choice, setChoice] = React.useState<PromptChoice>(() => choiceOf(chain.llm.prompt_scope));
  const [prompt, setPrompt] = React.useState(chain.llm.prompt_text ?? "");
  const [mode, setMode] = React.useState(chain.llm.prompt_mode || "prepend");
  const dirtyRef = React.useRef(false);
  const pid = chain.llm.profile_id ?? 0;
  const scopeOnChain = choiceOf(chain.llm.prompt_scope);

  const setDirty = React.useCallback(
    (v: boolean) => {
      dirtyRef.current = v;
      onDirtyChange(v);
    },
    [onDirtyChange],
  );

  // 체인 데이터로 초안을 초기화한다: 객체를 바꿀 때는 무조건 초기화한다(상위 select가 미저장 확인을 이미 처리함).
  // 체인 데이터를 새로 고칠 때는 저장하지 않은 초안이 없을 때만 동기화하며, 편집 중인 텍스트를 절대 조용히 덮어쓰지 않는다.
  const syncFromChain = React.useCallback(() => {
    setChoice(choiceOf(chain.llm.prompt_scope));
    setPrompt(chain.llm.prompt_text ?? "");
    setMode(chain.llm.prompt_mode || "prepend");
    dirtyRef.current = false;
    onDirtyChange(false);
  }, [chain.llm.prompt_scope, chain.llm.prompt_text, chain.llm.prompt_mode, onDirtyChange]);

  const segKey = target.kind === "segment" ? target.key : "";
  const surface = chain.segments.find((s) => s.key === segKey);
  // '본문' 객체에는 더 이상 프롬프트 편집기를 달지 않는다. 본문만 대표한다. 독립 프롬프트는 전용 객체와
  // 'LLM 설정' 객체에서만 편집해, 본문 객체에서 설정 단위/Agent 단위 프롬프트를 잘못 고치지 않게 한다.
  const showPromptSurface = target.kind === "llm" || surface?.kind === "profile_prompt";
  const targetKey = target.kind === "segment" ? `${target.kind}:${target.key}` : target.kind;

  React.useEffect(() => {
    syncFromChain();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [targetKey]);

  React.useEffect(() => {
    if (dirtyRef.current) return;
    syncFromChain();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [chain.llm.profile_id, chain.llm.prompt_scope, chain.llm.prompt_text, chain.llm.prompt_mode]);

  const setEffort = async (value: string) => {
    if (!pid) return;
    setBusy(true);
    try {
      if (!value) await api.deleteAgentEffortOverride(chain.agent_key, pid);
      else await api.setAgentEffortOverride(chain.agent_key, pid, value);
      toast.success(tfNow("chain.i069", "사고 강도 재정의 업데이트됨(다음 모델 호출부터)"));
      onReload();
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const savePrompt = async () => {
    if (!pid) return;
    if (choice === "override") {
      if (!prompt.trim()) {
        toast.error(tfNow("chain.i070", "재정의는 본문이 필요합니다. 이 Agent의 주입을 끄려면 「주입 안 함」 선택"));
        return;
      }
      if (chain.prompt_max_runes > 0 && Array.from(prompt).length > chain.prompt_max_runes) {
        toast.error(
          tfNow("chain.i071", "개별 프롬프트가 너무 김(상한 {promptMaxRunes}자)", {
            promptMaxRunes: chain.prompt_max_runes,
          }),
        );
        return;
      }
    }
    setBusy(true);
    try {
      if (choice === "inherit") {
        await api.deleteAgentPromptOverride(chain.agent_key, pid);
        toast.success(
          tfNow("chain.i072", "구성 기본값 상속으로 복원({agentKey} × {pid}만)", {
            agentKey: chain.agent_key,
            pid: chain.llm.name || `#${pid}`,
          }),
        );
      } else if (choice === "disabled") {
        await api.setAgentPromptOverride(chain.agent_key, pid, "", "");
        toast.success(
          tfNow("chain.i073", "{agentKey}의 개별 프롬프트 비활성(다른 Agent 영향 없음)", { agentKey: chain.agent_key }),
        );
      } else {
        await api.setAgentPromptOverride(chain.agent_key, pid, prompt, mode);
        toast.success(
          tfNow("chain.i074", "{agentKey}의 재정의 저장(다른 Agent 영향 없음)", { agentKey: chain.agent_key }),
        );
      }
      setDirty(false);
      onReload();
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  if (!pid) {
    return (
      <p className="rounded-md border bg-muted/20 p-3 text-muted-foreground text-xs">
        {tfNow("chain.i208", "LLM 구성으로 확인되지 않았습니다. 여기서 수정할 항목이 없습니다.")}
      </p>
    );
  }

  const defaultDesc = tfNow(
    "chain.i075",
    "구성 기본값: {defaultPromptChars}자 · {defaultPromptMode} · 상속{promptApplyInherited}",
    {
      defaultPromptChars: chain.llm.default_prompt_chars ?? 0,
      defaultPromptMode: modeLabel(chain.llm.default_prompt_mode ?? ""),
      promptApplyInherited: chain.llm.prompt_apply_inherited ? tfNow("chain.i030", "켜짐") : tfNow("llm.i294", "끔"),
    },
  );
  const saveDisabled =
    busy ||
    (choice === "inherit" && scopeOnChain === "inherit") ||
    (choice === "disabled" && scopeOnChain === "disabled") ||
    (choice === "override" && !prompt.trim());

  return (
    <div className="mb-3.5 grid gap-3 rounded-md border p-3">
      <div className="text-sm">{tfNow("chain.i076", "구성 가능 · 다음 모델 호출부터 적용")}</div>
      {chain.llm.source === "preview_override" && (
        <p className="-mt-2 text-muted-foreground text-xs">
          {tfNow("chain.i209", "미리보기: 저장 시 다음에 덮어쓰기(")}{chain.agent_key} × {chain.llm.name || `#${pid}`}{tfNow("chain.i210", "), 구성 기본값은 변경되지 않습니다.")}
        </p>
      )}
      {showPromptSurface && (
        <label className="grid gap-1 text-muted-foreground text-xs">
          {tfNow("chain.i211", "Effort 재정의(")}{chain.agent_key} {tfNow("chain.i212", "× 이 프로파일)")}
          <select
            className="h-7 max-w-full rounded-md border bg-background px-1.5 text-foreground text-xs focus-visible:ring-2 focus-visible:ring-foreground"
            value={fromStore(chain.llm.effort_source === "override" ? (chain.llm.effort ?? "") : "")}
            disabled={busy}
            onChange={(e) => void setEffort(toStore(e.target.value))}
          >
            {EFFORT_LEVELS.map((o) => (
              <option key={o.value} value={o.value}>
                {o.label}
              </option>
            ))}
          </select>
        </label>
      )}
      {showPromptSurface && (
        <p className="text-muted-foreground text-xs">
          {tfNow("prox.i042", "현재 적용:")}{chain.llm.effort || tfNow("llm.i101", "미설정")}（
          {chain.llm.effort_source === "override"
            ? tfNow("chain.i077", "overrides 재정의")
            : chain.llm.effort_source === "profile"
              ? tfNow("chain.i024", "구성 자체")
              : tfNow("llm.i101", "미설정")}
          ）
        </p>
      )}
      {showPromptSurface && (
        <details className="rounded-md border bg-background/60 p-2" open={surface?.kind === "profile_prompt"}>
          <summary className="cursor-pointer text-muted-foreground text-xs">
            {tfNow("chain.i213", "독립 프롬프트(")}{chain.agent_key} × {chain.llm.name || tfNow("mcp.i033", "구성")} #{pid}）
            <span className="ml-1">· {promptScopeLabel(chain.llm.prompt_scope)}</span>
          </summary>
          <div className="mt-2 grid gap-2">
            <p className="text-muted-foreground text-xs leading-relaxed">
              {defaultDesc}{tfNow("chain.i214", ". 이 페이지에서는")}<b>{tfNow("chain.i078", "이 Agent")}</b> {tfNow("chain.i215", "적용 범위; 기본 구성을 편집하려면 LLM 구성 페이지로 이동하세요.")}
            </p>
            <label className="grid gap-1 text-muted-foreground text-xs">
              {tfNow("chain.i216", "이 에이전트의 선택")}
              <select
                className="h-7 max-w-full rounded-md border bg-background px-1.5 text-foreground text-xs focus-visible:ring-2 focus-visible:ring-foreground"
                value={choice}
                disabled={busy}
                onChange={(e) => {
                  setChoice(e.target.value as PromptChoice);
                  setDirty(true);
                }}
              >
                <option value="inherit">{PROMPT_CHOICE_LABEL.inherit}</option>
                <option value="override">{PROMPT_CHOICE_LABEL.override}</option>
                <option value="disabled">{PROMPT_CHOICE_LABEL.disabled}</option>
              </select>
            </label>
            {choice === "inherit" && (
              <p className="text-muted-foreground text-xs leading-relaxed">
                {tfNow("chain.i217", "이 에이전트에 대한 재정의는 없으며 기존 규칙에 따라 기본 구성이 사용됩니다(명시적 바인딩은 항상 적용됩니다. 작업 체인/전역 보기에서 \"상속된 경우에도 적용됩니다\" 참조).")}
              </p>
            )}
            {choice === "disabled" && (
              <p className="text-muted-foreground text-xs leading-relaxed">
                {tfNow("chain.i218", "이 에이전트는 이 구성에 대해 독립적인 프롬프트 단어를 삽입하지 않습니다. 다른 에이전트의 기본값과 재정의는 영향을 받지 않습니다.")}
              </p>
            )}
            {choice === "override" && (
              <>
                <textarea
                  className="min-h-24 w-full resize-y rounded-md border bg-background px-2 py-1.5 font-mono text-xs leading-relaxed focus-visible:ring-2 focus-visible:ring-foreground"
                  value={prompt}
                  placeholder={tfNow("chain.i079", "일반 텍스트, 템플릿 변수 렌더링 안 함")}
                  onChange={(e) => {
                    setPrompt(e.target.value);
                    setDirty(true);
                  }}
                />
                <div className="flex flex-wrap items-center gap-3 text-muted-foreground text-xs">
                  <select
                    className="h-7 rounded-md border bg-background px-1 text-foreground text-xs focus-visible:ring-2 focus-visible:ring-foreground"
                    value={mode}
                    onChange={(e) => {
                      setMode(e.target.value);
                      setDirty(true);
                    }}
                  >
                    <option value="prepend">{tfNow("chain.i080", "prepend(본문 맨 앞)")}</option>
                    <option value="append">{tfNow("chain.i081", "append(하드 테일 앞)")}</option>
                    <option value="replace">{tfNow("chain.i082", "replace(본문 대체)")}</option>
                  </select>
                  <span className="ml-auto font-mono tabular-nums">
                    {Array.from(prompt).length}
                    {chain.prompt_max_runes > 0 ? ` / ${chain.prompt_max_runes}` : ""} {tfNow("chain.i014", "자")}
                  </span>
                </div>
                <p className="text-muted-foreground text-[11px] leading-relaxed">
                  {tfNow("chain.i219", "재정의는 구성 기본값보다 우선하며 \"상속 시에도 유효\" 제한이 적용되지 않습니다. 현재 에이전트에만 영향을 미칩니다.")}
                </p>
              </>
            )}
            <button
              type="button"
              className="justify-self-start rounded-md bg-foreground px-2.5 py-1 font-medium text-background text-xs disabled:opacity-50 focus-visible:ring-2 focus-visible:ring-foreground"
              disabled={saveDisabled}
              onClick={() => void savePrompt()}
            >
              {choice === "inherit"
                ? tfNow("chain.i083", "상속 복원(재정의 삭제)")
                : choice === "disabled"
                  ? tfNow("chain.i084", "주입 안 함으로 저장")
                  : tfNow("chain.i085", "이 Agent 재정의 저장")}
            </button>
          </div>
        </details>
      )}
    </div>
  );
}
