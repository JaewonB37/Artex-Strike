"use client";

import * as React from "react";

import { toast } from "sonner";

import { useConfirm } from "@/components/ui/confirm-dialog";
import { api } from "@/lib/api";
import { buildChainModel, type ChainItem, type ChainModel } from "@/lib/chain-model";
import { setAppDirty } from "@/lib/dirty-state";
import { tfNow } from "@/lib/i18n/now";
import type { AgentPromptChain as AgentPromptChainData } from "@/lib/types";

// Go의 nil slice는 null로 직렬화되고, mock 모드에서 모르는 라우트는 {}를 반환한다. 데이터를 받은 뒤 형태를 한 번에 보정해야
// 이후의 .map/.length/filter가 각자 빈 값을 검사하지 않아도 된다.
function normalizeChain(data: AgentPromptChainData): AgentPromptChainData {
  const tools = data.tools ?? {
    builtin: [],
    custom: [],
    traffic: [],
    shell: [],
    deferred_names: [],
    excluded: [],
    total: 0,
  };
  const llm = data.llm ?? {
    profile_id: null,
    name: "",
    model: "",
    format: "",
    source: "none",
    source_label: tfNow("ag.i147", "미해결"),
    prompt_scope: "none" as const,
    prompt_mode: "",
    prompt_chars: 0,
    prompt_text: "",
    prompt_apply_inherited: false,
    prompt_active: false,
    default_prompt_mode: "",
    default_prompt_chars: 0,
  };
  return {
    ...data,
    agent_key: data.agent_key ?? "",
    agent_kind: data.agent_kind ?? "builtin",
    llm,
    totals: data.totals ?? { segments: 0, chars: 0, est_tokens: 0 },
    segments: data.segments ?? [],
    mcp: (data.mcp ?? []).map((m) => ({ ...m, tools: m.tools ?? [] })),
    skills: (data.skills ?? []).map((s) => ({
      ...s,
      mcp_gated: s.mcp_gated ?? [],
      index_state: s.index_state ?? (s.in_index ? "described" : "absent"),
    })),
    warnings: data.warnings ?? [],
    static_only: data.static_only ?? true,
    prompt_max_runes: data.prompt_max_runes ?? 0,
    tools: {
      ...tools,
      builtin: tools.builtin ?? [],
      custom: tools.custom ?? [],
      traffic: tools.traffic ?? [],
      shell: tools.shell ?? [],
      deferred_names: tools.deferred_names ?? [],
      excluded: tools.excluded ?? [],
      total: tools.total ?? 0,
    },
  };
}

export interface PromptChainController {
  chain: AgentPromptChainData | null;
  model: ChainModel | null;
  loading: boolean;
  error: string;
  /** 데이터가 있는 상태에서 새로 고침 실패: 옛 데이터는 남아 있지만 낡았을 수 있다. */
  stale: boolean;
  sel: string | null;
  select: (id: string | null) => Promise<void>;
  expanded: ReadonlySet<string>;
  toggle: (id: string) => void;
  focusId: string | null;
  setFocusId: (id: string) => void;
  item: (id: string | null) => ChainItem | undefined;
  parentOf: (id: string) => ChainItem | undefined;
  /** 구성원이 어떤 그룹에 속하면 그룹 id를 주고, 아니면 자기 자신이다. */
  topId: (id: string) => string;
  related: (id: string) => ChainItem[];
  /** 그룹을 선택하고 펼치며, 필요하면 무대를 그 위치로 스크롤한다. */
  reveal: (id: string) => Promise<void>;
  reload: () => void;
  copyText: (text: string, what: string) => Promise<void>;
  copyStatic: () => Promise<void>;
  stageRef: React.RefObject<HTMLDivElement | null>;
  setDirty: (v: boolean) => void;
  /** 저장하지 않은 초안이 있으면 먼저 확인하고, 계속할지 여부를 반환한다. */
  confirmDiscard: () => Promise<boolean>;
}

export function usePromptChain({
  agentKey,
  profileId,
  active,
  reloadKey,
  sel,
  onSelect,
}: {
  agentKey: string;
  profileId?: string;
  active: boolean;
  reloadKey?: number;
  sel: string | null;
  onSelect: (id: string | null) => void;
}): PromptChainController {
  const [chain, setChain] = React.useState<AgentPromptChainData | null>(null);
  const [loading, setLoading] = React.useState(false);
  const confirm = useConfirm();
  const [error, setError] = React.useState("");
  const [stale, setStale] = React.useState(false);
  const [expanded, setExpanded] = React.useState<ReadonlySet<string>>(() => new Set());
  const [focusId, setFocusIdState] = React.useState<string | null>(null);
  const stageRef = React.useRef<HTMLDivElement>(null);
  const reqRef = React.useRef(0);
  const dirtyRef = React.useRef(false);
  // The URL key the user is looking at right now. load() reads this ref instead
  // of closing over agentKey/profileId: a save callback captured by an unmounted
  // ConfigActions can otherwise reload the *previous* agent after a switch and
  // overwrite the current graph with another agent's chain (F3).
  const keyRef = React.useRef({ agentKey, profileId });
  keyRef.current = { agentKey, profileId };

  const model = React.useMemo(() => (chain ? buildChainModel(chain) : null), [chain]);

  // Declared BEFORE the loader: on mount it runs first (seq 1), then load takes
  // seq 2. On a key change it invalidates any in-flight response for the old key
  // before the new load starts.
  React.useEffect(() => {
    reqRef.current++;
    setChain(null);
    setExpanded(new Set());
    setFocusIdState(null);
    setStale(false);
    setLoading(false);
  }, [agentKey, profileId]);

  const load = React.useCallback(async (keepData = false) => {
    const started = keyRef.current;
    const seq = ++reqRef.current;
    setLoading(true);
    setError("");
    try {
      const data = await api.agentPromptChain(started.agentKey, started.profileId);
      if (reqRef.current !== seq) return;
      const now = keyRef.current;
      if (now.agentKey !== started.agentKey || now.profileId !== started.profileId) return;
      // Defense in depth: never render a payload that names another agent.
      if (data.agent_key && data.agent_key !== started.agentKey) return;
      setChain(normalizeChain(data));
      setStale(false);
    } catch (e) {
      if (reqRef.current !== seq) return;
      if (keepData) {
        setStale(true);
        toast.error(tfNow("chain.i109", "어셈블리 체인 새로고침 실패: {message}", { message: (e as Error).message }));
      } else {
        setChain(null);
        setError((e as Error).message);
      }
    } finally {
      if (reqRef.current === seq) setLoading(false);
    }
  }, []);

  React.useEffect(() => {
    if (active) void load();
  }, [active, agentKey, profileId, reloadKey, load]);

  const item = React.useCallback(
    (id: string | null): ChainItem | undefined => {
      if (!model || !id) return undefined;
      for (const it of model.items) {
        if (it.id === id) return it;
        const kid = it.children?.find((c) => c.id === id);
        if (kid) return kid;
      }
      return undefined;
    },
    [model],
  );

  const parentOf = React.useCallback(
    (id: string): ChainItem | undefined => model?.items.find((it) => it.children?.some((c) => c.id === id)),
    [model],
  );

  const topId = React.useCallback((id: string): string => parentOf(id)?.id ?? id, [parentOf]);

  const related = React.useCallback(
    (id: string): ChainItem[] => {
      if (!model) return [];
      const it = item(id);
      if (!it) return [];
      const ids = new Set<string>();
      if (it.feeds) ids.add(it.feeds);
      for (const other of model.items) {
        if (other.feeds === it.id) ids.add(other.id);
      }
      ids.delete(it.id);
      return [...ids].map((x) => item(x)).filter((x): x is ChainItem => !!x);
    },
    [model, item],
  );

  const confirmDiscard = React.useCallback(async (): Promise<boolean> => {
    if (!dirtyRef.current) return true;
    // window.confirm이 아니라 앱 내 AlertDialog를 쓴다. 네이티브 창은 제품 스타일과 동떨어지고
    // 브라우저가 억제할 수 있다(Chrome '이 페이지가 추가 대화상자를 만들지 못하도록 차단'). 이것이 "눌러도 반응이 없다"의 원인이다.
    const go = await confirm({
      title: tfNow("chain.i110", "저장하지 않은 변경을 버릴까요?"),
      description: tfNow("chain.i111", "개별 프롬프트에 미저장 변경이 있어 떠나면 사라집니다."),
      confirmText: tfNow("chain.i112", "변경 버리기"),
      cancelText: tfNow("llm.i158", "계속 편집"),
      destructive: true,
    });
    if (go) {
      dirtyRef.current = false;
      setAppDirty(false);
      return true;
    }
    return false;
  }, [confirm]);

  const select = React.useCallback(
    async (id: string | null): Promise<void> => {
      // 다른 객체로 바꾸면(개요로 돌아가기 포함) 먼저 미저장 초안을 막아 확인한다. 이미 선택된 객체를 다시 누르면 막지도 바꾸지도 않는다.
      if (dirtyRef.current && id !== sel && !(await confirmDiscard())) return;
      if (id) {
        const parent = parentOf(id);
        if (parent) {
          setExpanded((prev) => (prev.has(parent.id) ? prev : new Set(prev).add(parent.id)));
        }
        setFocusIdState(id);
      }
      onSelect(id);
    },
    [onSelect, parentOf, sel, confirmDiscard],
  );

  // 새로 고친 뒤 선택한 객체가 없어졌을 수 있다: 선택을 지운다. 구성원이 선택됐으면 속한 그룹을 펼친다.
  React.useEffect(() => {
    if (!model || !sel) return;
    if (!item(sel)) {
      onSelect(null);
      return;
    }
    const parent = parentOf(sel);
    if (parent) {
      setExpanded((prev) => (prev.has(parent.id) ? prev : new Set(prev).add(parent.id)));
    }
  }, [model, sel, item, parentOf, onSelect]);

  // focusId가 사라진 객체를 가리키면(Skill 바인딩 해제, 구간 교체) 비운다. 아니면 목록과 관계도 모두
  // tabIndex=0인 착지점이 없어 Tab 키가 내용 전체를 건너뛴다.
  React.useEffect(() => {
    if (focusId && !item(focusId)) setFocusIdState(null);
  }, [model, focusId, item]);

  const toggle = React.useCallback((id: string) => {
    setExpanded((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }, []);

  const reveal = React.useCallback(
    async (id: string) => {
      await select(id);
      requestAnimationFrame(() => {
        stageRef.current
          ?.querySelector<HTMLElement>(`[data-id="${CSS.escape(id)}"]`)
          ?.scrollIntoView({ block: "nearest" });
      });
    },
    [select],
  );

  const copyText = React.useCallback(async (text: string, what: string) => {
    if (!text) {
      toast.error(tfNow("chain.i113", "복사할 내용 없음"));
      return;
    }
    try {
      await navigator.clipboard.writeText(text);
      toast.success(tfNow("chain.i114", "{what} 복사됨", { what: what }));
    } catch {
      toast.error(tfNow("chain.i115", "복사 실패: 브라우저가 클립보드 접근을 거부"));
    }
  }, []);

  const copyStatic = React.useCallback(async () => {
    if (!chain) return;
    const text = chain.segments
      .filter((s) => s.present && s.available && s.text)
      .map((s) => s.text)
      .join("");
    await copyText(text, tfNow("chain.i116", "정적 어셈블리 프롬프트(런타임 구간 제외)"));
  }, [chain, copyText]);

  const setDirty = React.useCallback((v: boolean) => {
    dirtyRef.current = v;
    // 루트 레이아웃의 BuildGuard는 이 ref를 볼 수 없으므로, 자동 새로 고침 가능 여부를 판단하려면 모듈 수준 사본이 필요하다.
    setAppDirty(v);
  }, []);

  // 체인 페이지를 떠날 때 사본을 지운다. 아니면 초안 표시가 사용자를 따라 다른 페이지까지 간다.
  React.useEffect(() => () => setAppDirty(false), []);

  React.useEffect(() => {
    const onBeforeUnload = (e: BeforeUnloadEvent) => {
      if (!dirtyRef.current) return;
      e.preventDefault();
      e.returnValue = "";
    };
    window.addEventListener("beforeunload", onBeforeUnload);
    return () => window.removeEventListener("beforeunload", onBeforeUnload);
  }, []);

  const setFocusId = React.useCallback((id: string) => setFocusIdState(id), []);

  return {
    chain,
    model,
    loading,
    error,
    stale,
    sel,
    select,
    expanded,
    toggle,
    focusId,
    setFocusId,
    item,
    parentOf,
    topId,
    related,
    reveal,
    reload: () => void load(true),
    copyText,
    copyStatic,
    stageRef,
    setDirty,
    confirmDiscard,
  };
}
