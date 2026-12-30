// 조립 체인 읽기 전용 투영의 mock(NEXT_PUBLIC_MOCK=1의 webui 시연용).
// 형태는 server/prompt_chain.go의 출력과 필드 단위로 대응한다. segments의 kind/게이트/출처,
// 도구 그룹, MCP 정상 여부, Skill 색인 상태까지 담아 백엔드 없이도 실제 페이지를 재현한다.
//
// 독립 프롬프트는 실제와 같은 2계층 3상태로 해석한다:
//   설정 기본값(llm_profiles.prompt, inherit 스위치의 제약을 받음)
//   (Agent × 설정) 재정의(행 없음=상속, 빈 본문=이 Agent에서 끔, 비어 있지 않음=재정의, 항상 적용)
// 데모 데이터에서 planner는 #2에 명시적으로 바인딩되고 나머지 Agent는 바인딩 없이 전역 #1을 쓴다. 운영 기본 배포와 같다.

import type { AgentPromptChain, PromptChainSegment } from "../types";

// 데모 모드의 가변 상태: '오른쪽 설정 패널'의 저장/지우기 효과가 mock에서도 보이게 한다.
const effortOverrides = new Map<string, string>();
const profileDefaults = new Map<number, { prompt: string; mode: string; inherit: boolean }>();
// key = `${agentKey}:${profileId}`. 실제 테이블과 같다. 키 없음 = 상속, 값의 빈 본문 = 끔.
const promptOverrides = new Map<string, { prompt: string; mode: string }>();

export function setMockEffortOverride(agentKey: string, profileId: number, effort: string) {
  // 빈 문자열 = 명시적으로 지움(센티널을 남겨 데모 기본값 "high"로 되돌아가지 않게 한다).
  effortOverrides.set(`${agentKey}:${profileId}`, effort);
}

export function getMockEffortOverride(agentKey: string, profileId: number): string | undefined {
  return effortOverrides.get(`${agentKey}:${profileId}`);
}

export function setMockProfilePrompt(
  profileId: number,
  prompt: string,
  mode: string,
  inherit: boolean,
) {
  profileDefaults.set(profileId, { prompt, mode, inherit });
}

export function getMockProfilePrompt(profileId: number) {
  return profileDefaults.get(profileId);
}

export function setMockPromptOverride(agentKey: string, profileId: number, prompt: string, mode: string) {
  promptOverrides.set(`${agentKey}:${profileId}`, { prompt, mode });
}

export function deleteMockPromptOverride(agentKey: string, profileId: number) {
  promptOverrides.delete(`${agentKey}:${profileId}`);
}

export function listMockPromptOverrides(agentKey: string) {
  const out: { profile_id: number; prompt: string; prompt_mode: string }[] = [];
  for (const [key, value] of promptOverrides) {
    const [agent, pid] = key.split(":");
    if (agent === agentKey) out.push({ profile_id: Number(pid), prompt: value.prompt, prompt_mode: value.mode });
  }
  return out.sort((a, b) => a.profile_id - b.profile_id);
}

/** 전체 역조회(LLM 설정 페이지의 '어떤 Agent가 재정의했는지'). */
export function allMockPromptOverrides() {
  const out: { agent_key: string; profile_id: number; prompt: string; prompt_mode: string }[] = [];
  for (const [key, value] of promptOverrides) {
    const [agent, pid] = key.split(":");
    out.push({ agent_key: agent, profile_id: Number(pid), prompt: value.prompt, prompt_mode: value.mode });
  }
  return out.sort((a, b) => a.profile_id - b.profile_id || a.agent_key.localeCompare(b.agent_key));
}

const seg = (
  key: string,
  title: string,
  kind: string,
  over: Partial<PromptChainSegment> = {},
): PromptChainSegment => ({
  key,
  title,
  kind,
  source: kind === "code_tail" ? "code" : kind,
  source_label:
    kind === "body"
      ? "DB 템플릿"
      : kind === "profile_prompt"
        ? "LLM 설정"
        : kind === "skill_index"
          ? "호스트 주입"
          : kind === "host"
            ? "호스트 주입"
            : kind === "code_tail"
              ? "코드 고정"
              : "런타임",
  editable: kind === "body" || kind === "profile_prompt",
  present: true,
  available: true,
  order: 1,
  chars: 0,
  text: "",
  ...over,
});

const MOCK_PROFILES: {
  id: number;
  name: string;
  model: string;
  format: string;
  effort: string;
  prompt: string;
  promptMode: string;
  inherit: boolean;
}[] = [
  {
    id: 1,
    name: "Claude Opus 4.8",
    model: "claude-opus-4-8",
    format: "anthropic",
    effort: "high",
    prompt: "가장 작은 변경으로 가설을 먼저 검증하고, 도구를 호출할 때마다 현재 결론과 다음 단계를 다시 정리하세요.",
    promptMode: "append",
    inherit: true,
  },
  {
    id: 2,
    name: "DeepSeek V4",
    model: "deepseek-v4-flash",
    format: "openai",
    effort: "",
    prompt: "",
    promptMode: "",
    inherit: false,
  },
];

// 데모 바인딩: planner는 #2에 명시적으로 바인딩. 나머지 Agent는 바인딩이 없어 런타임에 전역 #1을 쓴다.
const MOCK_AGENT_BINDINGS: Record<string, number> = { planner: 2 };
const MOCK_ACTIVE_PROFILE = 1;

const profileDefault = (pid: number) => {
  const base = MOCK_PROFILES.find((p) => p.id === pid) ?? MOCK_PROFILES[0];
  return profileDefaults.get(pid) ?? { prompt: base.prompt, mode: base.promptMode, inherit: base.inherit };
};

export function mockPromptChain(agentKey: string, profileId?: string | number): AgentPromptChain {
  const preview = Number(profileId) || 0;
  const bound = preview ? 0 : (MOCK_AGENT_BINDINGS[agentKey] ?? 0);
  const pid = preview || bound || MOCK_ACTIVE_PROFILE;
  const prof = MOCK_PROFILES.find((p) => p.id === pid) ?? MOCK_PROFILES[0];
  const source = preview ? "preview_override" : bound ? "agent_binding" : "global_profile";
  const def = profileDefault(prof.id);
  const ov = promptOverrides.get(`${agentKey}:${prof.id}`);

  let scope: "agent_override" | "agent_disabled" | "profile_default" | "profile_default_inactive" | "none";
  let effective = { text: "", mode: "" };
  let promptActive = false;
  let reason = "";
  if (ov) {
    effective = { text: ov.prompt, mode: ov.mode };
    if (!ov.prompt.trim()) {
      scope = "agent_disabled";
      reason = "이 Agent는 해당 설정의 독립 프롬프트를 껐습니다(주입 안 함). 이 페이지에서 되돌릴 수 있습니다";
    } else {
      scope = "agent_override";
      promptActive = !!ov.mode;
      if (!promptActive) reason = "이 Agent의 재정의 모드가 유효하지 않아 주입되지 않았습니다";
    }
  } else {
    effective = { text: def.prompt, mode: def.mode };
    const applies = source !== "global_profile" || def.inherit;
    promptActive = applies && !!def.prompt.trim() && !!def.mode;
    if (promptActive) {
      scope = "profile_default";
    } else if (def.prompt.trim()) {
      scope = "profile_default_inactive";
      reason = !applies
        ? "전역 활성 설정에 독립 프롬프트가 있지만 「상속 시에도 적용」이 꺼져 있습니다"
        : "독립 프롬프트 미적용";
    } else {
      scope = "none";
      reason = "이 LLM 설정에 독립 프롬프트가 없습니다";
    }
  }

  const codeTail = (n: number, present = true, gate = "") =>
    seg(`tail-${n}`, `고정 꼬리 #${n}`, "code_tail", {
      present,
      gate: gate || undefined,
      chars: 240 + n * 30,
      source_label: "코드 고정",
      reason: present ? undefined : "이 도구 세트는 켜져 있지 않습니다",
    });

  const promptLabel =
    scope === "agent_override"
      ? "이 Agent 재정의"
      : scope === "agent_disabled"
        ? "이 Agent에서 끔"
        : scope === "profile_default"
          ? preview
            ? "LLM 설정 · 미리보기 지정"
            : bound
              ? "LLM 설정 · 명시적 연결"
              : "LLM 설정 · 상속 적용"
          : "LLM 설정 · 미적용";

  const segments: PromptChainSegment[] = [
    seg("body", "프롬프트 본문", "body", {
      chars: 3260,
      text: "당신은 {{agent}}이며 승인된 범위 안에서 목표를 완수할 책임이 있습니다……(DB 템플릿 본문, 설정에서 편집 가능)",
    }),
    seg("profile_prompt", "독립 프롬프트", "profile_prompt", {
      chars: Array.from(effective.text).length,
      text: effective.text,
      present: promptActive,
      source: "llm_profile",
      source_label: promptLabel,
      reason: promptActive ? undefined : reason,
    }),
    seg("skill_index", "스킬 치트시트", "skill_index", { chars: 1580 }),
    seg("host", "로컬에서 쓸 수 있는 도구", "host", { chars: 640 }),
    codeTail(1),
    codeTail(2),
    codeTail(3),
    codeTail(4, false, "traffic 도구 세트가 켜져 있지 않습니다"),
    seg("deferred_tools", "지연 도구 블록", "deferred_tools", {
      chars: 0,
      present: false,
      available: false,
      source_label: "두 번째 system(필요 시)",
    }),
    seg("runtime-step", "런타임 주입", "runtime", {
      chars: 0,
      present: false,
      available: false,
      source_label: "런타임",
      reason: "작업 실행 시 생성",
    }),
  ].map((s, i) => ({ ...s, order: i + 1 }));

  // 백엔드 해석 순서와 일치: 명시적 재정의 > 설정 자체 단계 > 미설정.
  // 빈 문자열은 '재정의 삭제됨' 센티널이므로 재정의 값으로 보지 않고 설정 자체로 되돌아가야 한다.
  const override = getMockEffortOverride(agentKey, pid);
  const overrideEffort = override && override !== "" ? override : "";
  const effort = overrideEffort || prof.effort;
  const effortSource = overrideEffort ? "override" : prof.effort ? "profile" : "unset";
  // server/prompt_chain.go와 같은 기준: present이면서 available인 구간만 합산하고 token은 (chars+1)/2로 추정한다.
  const presentChars = segments
    .filter((s) => s.present && s.available)
    .reduce((n, s) => n + s.chars, 0);

  return {
    agent_key: agentKey,
    agent_kind: agentKey === "worker" || agentKey === "planner" ? "builtin" : "custom",
    llm: {
      profile_id: prof.id,
      name: prof.name,
      model: prof.model,
      format: prof.format,
      source,
      source_label: preview
        ? "미리보기 지정 설정"
        : bound
          ? "Agent 명시적 연결"
          : def.inherit
            ? "전역 활성 설정 · 상속 적용"
            : "전역 활성 설정 · 미적용",
      prompt_scope: scope,
      prompt_mode: effective.mode,
      prompt_chars: Array.from(effective.text).length,
      prompt_text: effective.text,
      prompt_apply_inherited: def.inherit,
      prompt_active: promptActive,
      default_prompt_mode: def.mode,
      default_prompt_chars: Array.from(def.prompt).length,
      effort,
      effort_source: effortSource,
    },
    segments,
    tools: {
      builtin: Array.from({ length: 12 }, (_, i) => ({
        key: `builtin_${i + 1}`,
        description: "내장 도구",
        deferred: false,
      })),
      custom: Array.from({ length: 8 }, (_, i) => ({
        key: `custom_${i + 1}`,
        description: "사용자 정의 도구",
        deferred: false,
      })),
      traffic: Array.from({ length: 3 }, (_, i) => ({
        key: `traffic_${i + 1}`,
        description: "트래픽 도구",
        deferred: false,
      })),
      shell: Array.from({ length: 4 }, (_, i) => ({
        key: `shell_${i + 1}`,
        description: "Shell 도구",
        deferred: false,
      })),
      deferred_names: ["browser_run", "http_request", "session_login", "proxy_rotate", "dns_lookup", "port_scan"],
      excluded: [
        { key: "kb_search", reason: "이 Agent에 지식 베이스가 연결되지 않음" },
        { key: "browser_run", reason: "도구 세트가 켜져 있지 않음" },
      ],
      total: 27,
    },
    mcp: [
      {
        id: 1,
        name: "filesystem",
        transport: "stdio",
        enabled: true,
        mode: "global",
        skill: "",
        health: "ok",
        last_check_at: "2026-11-25T09:12:00Z",
        tool_count: 9,
        cache_stale: false,
        tools: Array.from({ length: 9 }, (_, i) => ({ name: `fs_${i + 1}`, description: "파일 작업" })),
      },
      {
        id: 2,
        name: "playwright",
        transport: "http",
        enabled: true,
        mode: "skill_gated",
        skill: "web-recon",
        health: "failed",
        last_check_at: "2026-11-25T08:40:00Z",
        last_error: "connect timeout after 10s",
        tool_count: 14,
        cache_stale: true,
        tools: Array.from({ length: 6 }, (_, i) => ({ name: `pw_${i + 1}`, description: "브라우저 조작" })),
      },
      {
        id: 3,
        name: "nuclei",
        transport: "stdio",
        enabled: false,
        mode: "excluded",
        skill: "",
        health: "never_checked",
        tool_count: 0,
        cache_stale: false,
        tools: [],
      },
    ],
    skills: [
      { name: "web-recon", description: "사이트 정찰", in_index: true, mcp_gated: ["playwright"], index_state: "described" },
      { name: "web-exploit", description: "Web 취약점 검증", in_index: true, mcp_gated: [], index_state: "described" },
      { name: "mini-program", description: "미니 프로그램 리버싱", in_index: true, mcp_gated: [], index_state: "described" },
      { name: "traffic-replay", description: "트래픽 재생", in_index: false, mcp_gated: [], index_state: "absent" },
      { name: "report-writing", description: "보고서 작성", in_index: true, mcp_gated: [], index_state: "name_only" },
    ],
    totals: {
      // server/prompt_chain.go와 같은 기준: present 구간만 합산하고 token은 (chars+1)/2로 추정한다.
      segments: segments.length,
      chars: presentChars,
      est_tokens: Math.floor((presentChars + 1) / 2),
    },
    warnings: [
      // server/prompt_chain.go의 경고 원문과 일치한다. MCP 정상 여부 문제는 프런트엔드가 health로 파생하므로 여기서 반복하지 않는다.
      "정적 보기의 출구 프록시 주소는 마스킹되었거나 런타임 자리표시자일 수 있습니다. 실제 출구는 실행 시점 기준입니다",
      "트래픽 캡처가 꺼져 있습니다: traffic_* 도구가 런타임에 나타나지 않습니다",
    ],
    static_only: true,
    prompt_max_runes: 65535,
  };
}
