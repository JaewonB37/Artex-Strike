// chain-model 순수 함수 테스트: node --experimental-strip-types --test src/lib/*.test.mjs
import {
  buildChainModel,
  firstSemanticUnit,
  modeLabel,
  GROUP_LABEL,
} from "./chain-model.ts";
import { strict as assert } from "node:assert";
import test from "node:test";

const seg = (key, kind, present, extra = {}) => ({
  key,
  title: extra.title || key,
  kind,
  source: extra.source || kind,
  source_label: extra.source_label || kind,
  editable: false,
  gate: extra.gate,
  present,
  available: extra.available !== undefined ? extra.available : true,
  reason: extra.reason,
  order: extra.order || 0,
  chars: extra.chars || 0,
  text: extra.text || "",
});

function fixture(over = {}) {
  const base = {
    agent_key: "worker",
    agent_kind: "builtin",
    llm: {
      profile_id: 1,
      name: "Opus",
      model: "claude-opus-4-8",
      format: "anthropic",
      source: "agent_binding",
      source_label: "Agent 명시적 바인딩",
      prompt_mode: "append",
      prompt_chars: 412,
      prompt_apply_inherited: false,
      prompt_active: true,
      effort: "high",
      effort_source: "profile",
    },
    segments: [
      seg("body", "body", true, { source_label: "DB 템플릿 본문 v3", chars: 3260 }),
      seg("skill_index", "skill_index", true, { source_label: "호스트 주입", chars: 1580 }),
      seg("profile_prompt", "profile_prompt", true, { source_label: "LLM 설정 · 본문 뒤에 배치", chars: 412 }),
      seg("traffic_tools", "code_tail", false, { title: "트래픽 도구 설명", reason: "트래픽 캡처 활성화 필요" }),
      seg("artifact_spec", "code_tail", true, { title: "중간 산출물 출력 규약", chars: 420 }),
      seg("host_tools", "host", true, { chars: 640 }),
      seg("runtime_intent", "runtime_intent", false, { available: false, title: "인텐트와 자산 스냅샷", gate: "매 run마다 주입" }),
      seg("finding_guidance", "finding_guidance", false, { available: false, title: "증거 규율" }),
      seg("deferred_tools", "deferred_tools", false, { available: false, title: "지연 도구 블록" }),
    ],
    tools: {
      builtin: [],
      custom: [],
      traffic: [],
      shell: [],
      deferred_names: ["custom_tool"],
      excluded: [{ key: "kb_search", reason: "이 Agent에 바인딩되지 않음" }],
      total: 27,
    },
    mcp: [
      { id: 1, name: "filesystem", transport: "stdio", enabled: true, mode: "global", skill: "", health: "ok", tool_count: 9, cache_stale: false, tools: [] },
      { id: 2, name: "playwright", transport: "http", enabled: true, mode: "skill_gated", skill: "web-recon", health: "failed", tool_count: 5, cache_stale: true, tools: [] },
      { id: 3, name: "nuclei", transport: "stdio", enabled: true, mode: "excluded", skill: "", health: "never_checked", tool_count: 0, cache_stale: false, tools: [] },
    ],
    skills: [
      { name: "web-recon", description: "사이트 정찰; 서브도메인과 포트 스캔", in_index: true, index_state: "described", mcp_gated: ["playwright"] },
      { name: "report-writing", description: "보고서 작성", in_index: true, index_state: "name_only", mcp_gated: [] },
      { name: "traffic-replay", description: "트래픽 재생", in_index: false, index_state: "absent", mcp_gated: [] },
    ],
    totals: { segments: 9, chars: 8762, est_tokens: 4381 },
    warnings: [
      "트래픽 캡처가 꺼져 있습니다: traffic_* 도구가 런타임에 나타나지 않습니다",
      "MCP「playwright」를 아직 확인하지 않았습니다: 도구 목록은 캐시에서 가져왔으며 런타임에는 비어 있을 수 있습니다",
      "처음 보는 어떤 경고",
      "이 LLM 설정에 API Key가 없어 런타임에 다른 설정으로 대체될 수 있습니다",
    ],
    static_only: true,
    prompt_max_runes: 65535,
    ...over,
  };
  return base;
}

const byId = (m, id) => m.items.find((i) => i.id === id);

test("출처는 공급하는 구간의 순서대로 정렬: append 모드에서 Skill 바인딩이 LLM 설정보다 앞", () => {
  const m = buildChainModel(fixture());
  const ids = m.items.filter((i) => i.group === "source").map((i) => i.id);
  assert.deepEqual(ids, ["skills", "llm"]);
});

test("prepend 모드에서 LLM 설정이 Skill 바인딩보다 앞", () => {
  const c = fixture();
  c.llm.prompt_mode = "prepend";
  const m = buildChainModel(c);
  const ids = m.items.filter((i) => i.group === "source").map((i) => i.id);
  assert.deepEqual(ids, ["llm", "skills"]);
  // 독립 프롬프트가 본문보다 앞에 온다
  const sys = m.items.filter((i) => i.group === "system").map((i) => i.id);
  assert.ok(sys.indexOf("seg:profile_prompt") < sys.indexOf("seg:body"));
});

test("순번은 적용되거나 런타임에만 있는 객체에만 매김; 미적용 구간은 번호 없음", () => {
  const m = buildChainModel(fixture());
  assert.equal(byId(m, "seg:body").order, 1);
  assert.equal(byId(m, "seg:skill_index").order, 2);
  assert.equal(byId(m, "seg:profile_prompt").order, 3);
  assert.equal(byId(m, "code").order, 4);
  assert.equal(byId(m, "runtime").order, 6);
  // code에서 적용되지 않은 구성원에는 번호를 매기지 않는다
  const traffic = byId(m, "code").children.find((c) => c.id === "seg:traffic_tools");
  assert.equal(traffic.order, undefined);
});

test("replace 적용 시에도 본문을 나열하고, 대체됨으로 표시하며 번호를 매기지 않음", () => {
  const c = fixture();
  c.llm.prompt_mode = "replace";
  c.segments = c.segments.map((s) => (s.kind === "body" ? { ...s, present: false, chars: 3260, reason: "독립 프롬프트로 대체됨" } : s));
  const m = buildChainModel(c);
  const body = byId(m, "seg:body");
  assert.equal(body.state, "inactive");
  assert.equal(body.stateWord, "대체됨");
  assert.equal(body.order, undefined);
  assert.equal(body.chars, 3260);
});

test("스킬의 세 상태: 설명 있음 / 이름만 / 인덱스 밖", () => {
  const m = buildChainModel(fixture());
  const kids = byId(m, "skills").children;
  assert.equal(kids.find((k) => k.id === "skill:web-recon").stateWord, "치트시트 포함");
  assert.equal(kids.find((k) => k.id === "skill:report-writing").stateWord, "이름만");
  assert.equal(kids.find((k) => k.id === "skill:traffic-replay").stateWord, "인덱스 밖");
  // 구성원 note는 첫 의미 단위이며, 문자 수로 자른 것이 아니다
  assert.equal(kids.find((k) => k.id === "skill:web-recon").note, "사이트 정찰");
});

test("판정은 이상만 셈: 실패한 MCP 한 건; warning의 미확인은 중복해서 세지 않음", () => {
  const m = buildChainModel(fixture());
  const mcpAttention = m.attention.filter((a) => a.itemId === "mcp:2");
  assert.equal(mcpAttention.length, 1);
  assert.ok(mcpAttention[0].text.includes("도구 캐시가 오래되었을 수 있음"));
  // excluded인 MCP는 세지 않는다
  assert.equal(m.attention.filter((a) => a.itemId === "mcp:3").length, 0);
  // warning의 「아직 확인하지 않았습니다」는 파생 항목에 합쳐져 두 번째 항목이 없다
  assert.equal(m.attention.filter((a) => a.text.includes("아직 확인하지 않았습니다")).length, 0);
});

test("안내성 설명은 판정에 넣지 않음; 알아볼 수 없는 경고는 주의 필요로 셈", () => {
  const m = buildChainModel(fixture());
  assert.ok(m.notes.some((n) => n.startsWith("트래픽 캡처가 꺼져 있습니다")));
  assert.ok(!m.attention.some((a) => a.text.startsWith("트래픽 캡처가 꺼져 있습니다")));
  assert.ok(m.attention.some((a) => a.text === "처음 보는 어떤 경고"));
  assert.ok(m.attention.some((a) => a.itemId === "llm" && a.text.includes("API Key")));
});

test("같은 사물에는 객체가 하나뿐: 제외된 MCP는 제외됨에만 있음", () => {
  const m = buildChainModel(fixture());
  const inMCP = (byId(m, "mcp").children || []).some((c) => c.id === "mcp:3");
  const inExcluded = (byId(m, "excluded").children || []).some((c) => c.id === "mcp:3");
  assert.equal(inMCP, false);
  assert.equal(inExcluded, true);
});

test("코드 고정 구간: 문자 수는 적용된 구성원의 합이며 하드 경계 표시가 있음", () => {
  const m = buildChainModel(fixture());
  const code = byId(m, "code");
  assert.equal(code.chars, 420);
  assert.equal(code.boundaryBefore, true);
  assert.equal(code.note, "1개 적용 · 1개 미적용");
});

test("독립 프롬프트를 설정하지 않으면 해당 객체도 출처 연결선도 만들지 않음", () => {
  const c = fixture();
  c.llm.prompt_mode = "";
  c.llm.prompt_chars = 0;
  c.llm.prompt_active = false;
  c.segments = c.segments.filter((s) => s.kind !== "profile_prompt");
  const m = buildChainModel(c);
  assert.equal(byId(m, "seg:profile_prompt"), undefined);
  assert.equal(byId(m, "llm").feeds, undefined);
  assert.ok(!m.attention.some((a) => a.text.includes("개별 프롬프트 구성됐으나 미적용")));
});

test("독립 프롬프트를 설정했지만 미적용: 판정에 넣고 해당 객체를 가리킴", () => {
  const c = fixture();
  c.llm.prompt_active = false;
  c.segments = c.segments.map((s) => (s.kind === "profile_prompt" ? { ...s, present: false } : s));
  const m = buildChainModel(c);
  assert.ok(m.attention.some((a) => a.itemId === "seg:profile_prompt"));
});

test("firstSemanticUnit은 마침표, 세미콜론, 줄바꿈에서 자르고 말줄임표를 붙이지 않음", () => {
  assert.equal(firstSemanticUnit("站点侦察。扫描子域"), "站点侦察");
  assert.equal(firstSemanticUnit("第一句；第二句"), "第一句");
  assert.equal(firstSemanticUnit("한 줄 설명"), "한 줄 설명");
  assert.equal(firstSemanticUnit(""), "");
  assert.equal(firstSemanticUnit("문장 부호 없이 아주 긴 글".repeat(30)).endsWith("…"), false);
});

test("그룹 제목이 모두 있음", () => {
  assert.equal(GROUP_LABEL.source, "출처 · 구성과 바인딩");
  assert.equal(modeLabel("append"), "본문 뒤");
});
