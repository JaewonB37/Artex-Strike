// 조립 체인 모델: 인터페이스 데이터를 안정적인 객체 묶음으로 바꾼다.
//
// 세 가지 규칙(방안 §4.2 참고):
//   1. 사물마다 객체는 하나뿐이다. 같은 Skill / 같은 MCP가 두 그룹에 나타나지 않는다.
//   2. 객체 사이의 관계는 feeds(무엇에 공급하는지) 하나뿐이다. 연결선, 관련 강조, 인스펙터의 「관련」은
//      모두 이 필드 하나에서 도출한다.
//   3. 순서는 모델이 정한다. 목록, 관계도, 키보드, 화면 낭독기가 모두 같은 순서를 따른다.
//
// 이 파일은 순수 함수이며 React와 DOM에 의존하지 않는다. node --experimental-strip-types로 바로 테스트할 수 있다.

import { tfNow } from "./i18n/now.ts";

import type { AgentPromptChain, PromptChainMCP, PromptChainSegment, PromptChainSkill } from "./types";

export type ItemState = "active" | "inactive" | "runtime" | "attention" | "error";
export type ItemGroup = "source" | "system" | "sidecar" | "result" | "excluded";

// 대상 종류. 앞의 10종은 이전 페이지에서 왔고, 뒤의 3종은 이번에 추가했다(개별 Skill, MCP 그룹, 제외된 개별 도구).
export type Target =
  | { kind: "segment"; key: string }
  | { kind: "code" }
  | { kind: "runtime" }
  | { kind: "deferred" }
  | { kind: "llm" }
  | { kind: "skills" }
  | { kind: "skill"; name: string }
  | { kind: "tools" }
  | { kind: "mcp"; id: number }
  | { kind: "mcp-group" }
  | { kind: "model" }
  | { kind: "excluded" }
  | { kind: "excluded-tool"; key: string };

export interface ChainItem {
  id: string;
  group: ItemGroup;
  /** 모델이 직접 매기는 순번. 이번 system 텍스트에 들어가는 객체(적용됨 또는 런타임에만 존재)에만 있다. */
  order?: number;
  /** 코드 고정 구간 앞의 구분. */
  boundaryBefore?: boolean;
  title: string;
  note: string;
  state: ItemState;
  stateWord: string;
  chars: number | null;
  /** 어느 객체에 공급하는지. 유일한 관계 필드다. */
  feeds?: string;
  target: Target;
  children?: ChainItem[];
}

export interface Attention {
  text: string;
  /** 객체에 대응시킬 수 있으면 객체 id를 준다. 화면은 이를 근거로 「보기」를 제공한다. */
  itemId?: string;
}

export interface ChainSummary {
  model: string;
  profile: string;
  sourceLabel: string;
  prompt: string;
  effort: string;
  effortSource: string;
}

export interface ChainModel {
  agentKey: string;
  agentKind: "builtin" | "custom";
  items: ChainItem[];
  /** 비율 막대의 공용 분모. */
  maxChars: number;
  attention: Attention[];
  /** 백엔드의 안내성 설명이며 판정에 넣지 않는다. */
  notes: string[];
  summary: ChainSummary;
}

export const GROUP_LABEL: Record<ItemGroup, string> = {
  source: tfNow("chain.i129", "출처 · 구성과 바인딩"),
  system: tfNow("chain.i130", "system 프롬프트 · 위에서 아래로 연결"),
  sidecar: tfNow("chain.i131", "요청과 함께 전달 · 위 system 텍스트에는 없음"),
  result: tfNow("prox.i163", "결과"),
  excluded: tfNow("chain.i065", "이번 요청에 미포함"),
};

/** 설명의 첫 의미 단위: 첫 마침표, 세미콜론 또는 줄바꿈까지. 문자 수로 자르지 않는다. */
export function firstSemanticUnit(text: string): string {
  const t = (text || "").trim();
  if (!t) return "";
  const m = t.search(/[。；;\n]|\.(?=\s|$)/);
  return m > 0 ? t.slice(0, m).trim() : t;
}

export function modeLabel(mode: string): string {
  switch (mode) {
    case "prepend":
      return tfNow("chain.i132", "본문 맨 앞");
    case "append":
      return tfNow("chain.i133", "본문 뒤");
    case "replace":
      return tfNow("chain.i134", "본문 대체");
    default:
      return tfNow("dashboard.notConfigured", "미설정");
  }
}

export function effortSourceLabel(source?: string): string {
  switch (source) {
    case "override":
      return tfNow("chain.i023", "재정의(이 Agent)");
    case "profile":
      return tfNow("chain.i024", "구성 자체");
    default:
      return tfNow("llm.i101", "미설정");
  }
}

/** 적용된 프롬프트의 범위(백엔드 prompt_scope와 같은 기준). */
export function promptScopeLabel(scope?: string): string {
  switch (scope) {
    case "agent_override":
      return tfNow("chain.i033", "이 Agent 재정의");
    case "agent_disabled":
      return tfNow("chain.i135", "이 Agent에서 꺼짐");
    case "profile_default":
      return tfNow("chain.i136", "구성 기본값 · 적용");
    case "profile_default_inactive":
      return tfNow("chain.i137", "구성 기본값 · 미적용");
    default:
      return tfNow("dashboard.notConfigured", "미설정");
  }
}

function healthWord(m: PromptChainMCP): string {
  switch (m.health) {
    case "ok":
      return tfNow("chain.i048", "상태");
    case "failed":
      return tfNow("chain.i049", "마지막 실패");
    default:
      return tfNow("mcp.i007", "미검사");
  }
}

function healthState(m: PromptChainMCP): ItemState {
  return m.health === "ok" ? "active" : "attention";
}

const NOTE_PREFIXES = [
  tfNow("chain.i138", "정적 보기의 출구 프록시 주소"),
  tfNow("chain.i139", "이 Agent에 LLM 설정이 연결되지 않았습니다"),
  tfNow("chain.i140", "장애 조치 대체가 켜져 있습니다"),
  tfNow("chain.i141", "트래픽 캡처가 꺼져 있습니다"),
];

function attentionForWarning(text: string): Attention {
  if (/^MCP「.+」(?:尚未检查|를 아직 확인하지 않았습니다)/.test(text)) {
    // MCP 파생 항목에서 이미 셌으므로 중복하지 않는다.
    return { text: "" };
  }
  if (
    text.startsWith(tfNow("chain.i142", "이 LLM 설정에 API Key가 없어")) ||
    text.startsWith(tfNow("chain.i143", "미리보기로 지정한 LLM 설정이 존재하지 않습니다")) ||
    text.startsWith(tfNow("chain.i144", "Agent에 연결된 LLM 설정이 존재하지 않습니다")) ||
    text.startsWith(tfNow("chain.i145", "LLM 설정 #"))
  ) {
    return { text, itemId: "llm" };
  }
  return { text };
}

export function buildChainModel(chain: AgentPromptChain): ChainModel {
  const seg = (kind: string) => chain.segments.find((s) => s.kind === kind);
  const profileSeg = seg("profile_prompt");
  const bodySeg = seg("body");
  const skillIndexSeg = seg("skill_index");
  const hostSeg = seg("host");
  const deferredSeg = seg("deferred_tools");
  const codeSegs = chain.segments.filter((s) => s.kind === "code_tail");
  const runtimeSegs = chain.segments.filter((s) => !s.available && s.kind !== "deferred_tools");
  const append = chain.llm.prompt_mode === "append";

  const items: ChainItem[] = [];

  // ── 출처 ────────────────────────────────────────────────────────────
  const sourceItems: ChainItem[] = [];
  if (chain.skills.length > 0) {
    const inIndex = chain.skills.filter((s) => s.index_state !== "absent").length;
    sourceItems.push({
      id: "skills",
      group: "source",
      title: tfNow("chain.i146", "Skill 바인딩"),
      note: tfNow("chain.i147", "{length}개 · {inindex}개 치트시트 포함", { length: chain.skills.length, inindex: inIndex }),
      state: "active",
      stateWord: tfNow("ag.i044", "바인딩됨"),
      chars: null,
      feeds: skillIndexSeg ? "seg:skill_index" : undefined,
      target: { kind: "skills" },
      children: chain.skills.map(skillItem),
    });
  }
  sourceItems.push({
    id: "llm",
    group: "source",
    title: tfNow("dashboard.llmConfig", "LLM 설정"),
    note: chain.llm.name ? `${chain.llm.name} · ${chain.llm.source_label}` : chain.llm.source_label,
    state: chain.llm.profile_id ? "active" : "inactive",
    stateWord: chain.llm.profile_id ? tfNow("chain.i148", "해석됨") : tfNow("chain.i149", "미바인딩"),
    chars: null,
    feeds: profileSeg ? "seg:profile_prompt" : undefined,
    target: { kind: "llm" },
  });

  // ── system 프롬프트(순서는 주입 모드를 따름)──────────────────────────
  const system: ChainItem[] = [];
  const promptItem: ChainItem | null = profileSeg
    ? {
        id: "seg:profile_prompt",
        group: "system",
        title: tfNow("llm.i292", "개별 프롬프트"),
        note: promptScopeLabel(chain.llm.prompt_scope),
        state: profileSeg.present ? "active" : "inactive",
        stateWord: profileSeg.present
          ? tfNow("chain.i028", "적용 중")
          : chain.llm.prompt_scope === "agent_disabled"
            ? tfNow("llm.i005", "비활성")
            : tfNow("chain.i016", "미적용"),
        chars: profileSeg.chars,
        target: { kind: "segment", key: profileSeg.key },
      }
    : null;

  if (promptItem && !append) system.push(promptItem);
  if (bodySeg) {
    const replaced = !bodySeg.present && chain.llm.prompt_mode === "replace";
    system.push({
      id: "seg:body",
      group: "system",
      title: tfNow("chain.i150", "프롬프트 본문"),
      note: bodySeg.source_label,
      state: bodySeg.present ? "active" : "inactive",
      stateWord: bodySeg.present
        ? tfNow("chain.i028", "적용 중")
        : replaced
          ? tfNow("chain.i151", "대체됨")
          : tfNow("chain.i016", "미적용"),
      chars: bodySeg.chars,
      target: { kind: "segment", key: bodySeg.key },
    });
  }
  if (skillIndexSeg) {
    system.push({
      id: "seg:skill_index",
      group: "system",
      title: tfNow("chain.i152", "스킬 치트시트"),
      note: tfNow("chain.i153", "호스트 주입 · Skill 바인딩에서"),
      state: skillIndexSeg.present ? "active" : "inactive",
      stateWord: skillIndexSeg.present ? tfNow("chain.i028", "적용 중") : tfNow("chain.i016", "미적용"),
      chars: skillIndexSeg.chars,
      target: { kind: "segment", key: skillIndexSeg.key },
    });
  }
  if (promptItem && append) system.push(promptItem);
  if (codeSegs.length > 0) {
    const active = codeSegs.filter((s) => s.present && s.available);
    const inactive = codeSegs.length - active.length;
    system.push({
      id: "code",
      group: "system",
      boundaryBefore: true,
      title: tfNow("chain.i154", "코드 고정 구간"),
      note:
        inactive > 0
          ? tfNow("chain.i155", "{length}개 적용 · {inactive}개 미적용", { length: active.length, inactive: inactive })
          : tfNow("chain.i156", "{length}개 적용", { length: active.length }),
      state: active.length > 0 ? "active" : "inactive",
      stateWord: active.length > 0 ? tfNow("chain.i028", "적용 중") : tfNow("chain.i016", "미적용"),
      chars: active.reduce((n, s) => n + s.chars, 0),
      target: { kind: "code" },
      children: codeSegs.map((s) => segmentChild(s, tfNow("chain.i157", "코드 고정"))),
    });
  }
  if (hostSeg) {
    system.push({
      id: "seg:host_tools",
      group: "system",
      title: tfNow("chain.i158", "로컬 도구"),
      note: tfNow("chain.i159", "호스트 주입"),
      state: hostSeg.present ? "active" : "inactive",
      stateWord: hostSeg.present ? tfNow("chain.i028", "적용 중") : tfNow("chain.i016", "미적용"),
      chars: hostSeg.chars,
      target: { kind: "segment", key: hostSeg.key },
    });
  }
  if (runtimeSegs.length > 0) {
    system.push({
      id: "runtime",
      group: "system",
      title: tfNow("chain.i160", "런타임 주입 지점"),
      note: tfNow("chain.i161", "{length}곳 · 작업 실행 시에만", { length: runtimeSegs.length }),
      state: "runtime",
      stateWord: tfNow("chain.i162", "미수집"),
      chars: null,
      target: { kind: "runtime" },
      children: runtimeSegs.map((s) => ({
        id: `seg:${s.key}`,
        group: "system",
        title: s.title,
        note: s.gate || tfNow("chain.i163", "작업의 당시 사실로 주입"),
        state: "runtime",
        stateWord: tfNow("chain.i162", "미수집"),
        chars: null,
        target: { kind: "segment", key: s.key },
      })),
    });
  }

  // 순번: 이번 system 텍스트에 들어가는 객체(적용됨 또는 런타임에만 존재)에만 매긴다.
  let order = 0;
  for (const it of system) {
    if (it.state === "active" || it.state === "runtime") it.order = ++order;
  }

  // 출처는 자신이 공급하는 구간이 system에서 나오는 순서대로 정렬하고, 공급할 객체가 없으면 뒤로 보낸다.
  const posOf = (id?: string) => (id ? system.findIndex((s) => s.id === id) : -1);
  sourceItems.sort((a, b) => {
    const pa = posOf(a.feeds);
    const pb = posOf(b.feeds);
    if (pa < 0 && pb < 0) return 0;
    if (pa < 0) return 1;
    if (pb < 0) return -1;
    return pa - pb;
  });

  items.push(...sourceItems, ...system);

  // ── 요청과 함께 전달 ────────────────────────────────────────────────
  items.push({
    id: "tools",
    group: "sidecar",
    title: tfNow("chain.i164", "도구 schema"),
    note: tfNow("chain.i165", "{total}개 · 요청과 함께 별도 전달", { total: chain.tools.total }),
    state: "active",
    stateWord: tfNow("c2n.dispatch", "발행"),
    chars: null,
    feeds: "model",
    target: { kind: "tools" },
  });
  const visibleMCP = chain.mcp.filter((m) => m.mode !== "excluded");
  if (visibleMCP.length > 0) {
    const bad = visibleMCP.filter((m) => m.health !== "ok").length;
    items.push({
      id: "mcp",
      group: "sidecar",
      title: tfNow("chain.i166", "MCP 서버"),
      note: tfNow("chain.i167", "{length}대가 이 Agent에", { length: visibleMCP.length }),
      state: bad > 0 ? "attention" : "active",
      stateWord: bad > 0 ? tfNow("chain.i168", "{bad}대 이상", { bad: bad }) : tfNow("chain.i048", "상태"),
      chars: null,
      feeds: "model",
      target: { kind: "mcp-group" },
      children: visibleMCP.map((m) => ({
        id: `mcp:${m.id}`,
        group: "sidecar",
        title: m.name,
        note: tfNow("chain.i169", "{transport} · {skill}", {
          transport: m.transport,
          skill:
            m.mode === "skill_gated" && m.skill
              ? tfNow("chain.i170", "Skill {skill}로 잠금 해제", { skill: m.skill })
              : tfNow("chain.i171", "전역 표시"),
        }),
        state: healthState(m),
        stateWord: healthWord(m),
        chars: null,
        feeds: "model",
        target: { kind: "mcp", id: m.id },
      })),
    });
  }
  if (deferredSeg || chain.tools.deferred_names.length > 0) {
    items.push({
      id: "seg:deferred_tools",
      group: "sidecar",
      title: tfNow("chain.i172", "지연 도구 블록"),
      note: tfNow("chain.i173", "두 번째 system 구간 · {length}개 지연 도구", { length: chain.tools.deferred_names.length }),
      state: "runtime",
      stateWord: tfNow("chain.i174", "온디맨드"),
      chars: null,
      feeds: "model",
      target: { kind: "deferred" },
    });
  }

  // ── 결과 ────────────────────────────────────────────────────────────
  const presentCount = chain.segments.filter((s) => s.present && s.available).length;
  items.push({
    id: "model",
    group: "result",
    title: tfNow("chain.i175", "모델 요청"),
    note: tfNow("chain.i176", "총 {presentcount}개 구간 적용 · ≈{us} tok", {
      presentcount: presentCount,
      us: chain.totals.est_tokens.toLocaleString("en-US"),
    }),
    state: "active",
    stateWord: "",
    chars: chain.totals.chars,
    target: { kind: "model" },
  });

  // ── 이번 요청에 포함되지 않음 ────────────────────────────────────────
  const excludedMCP = chain.mcp.filter((m) => m.mode === "excluded");
  const excludedTools = chain.tools.excluded;
  if (excludedTools.length > 0 || excludedMCP.length > 0) {
    const parts: string[] = [];
    if (excludedTools.length > 0) parts.push(tfNow("chain.i177", "도구 {length}", { length: excludedTools.length }));
    if (excludedMCP.length > 0) parts.push(`MCP ${excludedMCP.length}`);
    items.push({
      id: "excluded",
      group: "excluded",
      title: tfNow("tasks.i042", "제외됨"),
      note: parts.join(" · "),
      state: "inactive",
      stateWord: tfNow("chain.i178", "미포함"),
      chars: null,
      target: { kind: "excluded" },
      children: [
        ...excludedTools.map((t) => ({
          id: `xtool:${t.key}`,
          group: "excluded" as ItemGroup,
          title: t.key,
          note: tfNow("chain.i179", "도구 · {reason}", { reason: t.reason }),
          state: "inactive" as ItemState,
          stateWord: tfNow("chain.i178", "미포함"),
          chars: null,
          target: { kind: "excluded-tool", key: t.key } as Target,
        })),
        ...excludedMCP.map((m) => ({
          id: `mcp:${m.id}`,
          group: "excluded" as ItemGroup,
          title: m.name,
          note: tfNow("chain.i180", "MCP · 이 Agent에 미공개"),
          state: "inactive" as ItemState,
          stateWord: tfNow("chain.i178", "미포함"),
          chars: null,
          target: { kind: "mcp", id: m.id } as Target,
        })),
      ],
    });
  }

  // ── 판정: 이상만 세고, 같은 객체는 한 건으로만 친다 ───────────────────
  const attention: Attention[] = [];
  if (chain.llm.prompt_chars > 0 && !chain.llm.prompt_active) {
    attention.push({
      text: tfNow("chain.i181", "개별 프롬프트 구성됐으나 미적용 — 이번 어셈블리에 미주입"),
      itemId: "seg:profile_prompt",
    });
  }
  for (const m of visibleMCP) {
    if (m.health === "failed") {
      attention.push({
        text: tfNow("chain.i182", "MCP「{name}」마지막 검사 실패{cacheStale}", {
          name: m.name,
          cacheStale: m.cache_stale ? tfNow("chain.i183", ", 도구 캐시가 오래되었을 수 있음") : "",
        }),
        itemId: `mcp:${m.id}`,
      });
    } else if (m.health === "never_checked") {
      attention.push({
        text: tfNow("chain.i184", "MCP「{name}」미검사: 도구 목록은 캐시 출처로 실행 시 비어 있을 수 있음", { name: m.name }),
        itemId: `mcp:${m.id}`,
      });
    }
  }
  const notes: string[] = [];
  for (const w of chain.warnings) {
    if (NOTE_PREFIXES.some((p) => w.startsWith(p))) {
      notes.push(w);
      continue;
    }
    const a = attentionForWarning(w);
    if (a.text) attention.push(a);
  }

  const maxChars = Math.max(0, ...items.filter((i) => i.chars != null).map((i) => i.chars as number));

  return {
    agentKey: chain.agent_key,
    agentKind: chain.agent_kind,
    items,
    maxChars,
    attention,
    notes,
    summary: {
      model: chain.llm.name ? `${chain.llm.format} · ${chain.llm.model}` : tfNow("ag.i147", "미해결"),
      profile: chain.llm.name || tfNow("chain.i149", "미바인딩"),
      sourceLabel: chain.llm.source_label,
      prompt:
        chain.llm.prompt_scope === "agent_disabled"
          ? tfNow("chain.i026", "이 Agent에서 꺼짐(주입 안 함)")
          : tfNow("chain.i185", "{promptScope} · {promptMode} · {promptChars}자{promptActive}", {
              promptScope: promptScopeLabel(chain.llm.prompt_scope),
              promptMode: modeLabel(chain.llm.prompt_mode),
              promptChars: chain.llm.prompt_chars,
              promptActive: chain.llm.prompt_active ? "" : tfNow("chain.i186", " · 미적용"),
            }),
      effort: chain.llm.effort || tfNow("llm.i101", "미설정"),
      effortSource: effortSourceLabel(chain.llm.effort_source),
    },
  };
}

function skillItem(s: PromptChainSkill): ChainItem {
  let state: ItemState = "active";
  let word = tfNow("chain.i187", "치트시트 포함");
  if (s.index_state === "name_only") {
    state = "inactive";
    word = tfNow("chain.i188", "이름만");
  } else if (s.index_state === "absent") {
    state = "inactive";
    word = tfNow("chain.i189", "인덱스 밖");
  }
  const purpose = firstSemanticUnit(s.description);
  return {
    id: `skill:${s.name}`,
    group: "source",
    title: s.name,
    note:
      purpose ||
      (s.mcp_gated.length > 0
        ? tfNow("chain.i190", "MCP {join} 잠금 해제", { join: s.mcp_gated.join("、") })
        : tfNow("ag.noDesc", "(설명 없음)")),
    state,
    stateWord: word,
    chars: null,
    target: { kind: "skill", name: s.name },
  };
}

function segmentChild(s: PromptChainSegment, note: string): ChainItem {
  return {
    id: `seg:${s.key}`,
    group: "system",
    title: s.title,
    note: s.present ? note : s.reason || note,
    state: s.present ? "active" : "inactive",
    stateWord: s.present ? tfNow("chain.i028", "적용 중") : tfNow("chain.i016", "미적용"),
    chars: s.present ? s.chars : null,
    target: { kind: "segment", key: s.key },
  };
}
