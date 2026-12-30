// chain-schematic 기하 테스트: 레이아웃 규칙 + 자체 점검 함수 자체.
import { checkGeometry, layoutSchematic, schematicInputFromModel, SCHEMATIC_G } from "./chain-schematic.ts";
import { buildChainModel } from "./chain-model.ts";
import { strict as assert } from "node:assert";
import test from "node:test";

const trunk = [
  { id: "seg:body" },
  { id: "seg:skill_index" },
  { id: "seg:profile_prompt" },
  { id: "code", boundaryBefore: true },
  { id: "seg:host_tools" },
  { id: "model" },
];
const sources = [
  { id: "skills", feeds: "seg:skill_index" },
  { id: "llm", feeds: "seg:profile_prompt" },
];
const sidecar = ["tools", "mcp", "seg:deferred_tools"];

const at = (g, id) => g.nodes.find((n) => n.id === id);

test("3열 모드: 출처는 왼쪽, 줄기는 가운데, 요청과 함께 전달되는 것은 오른쪽", () => {
  const g = layoutSchematic({ width: 900, trunk, sources, sidecar, hasExcluded: true });
  assert.equal(g.mode, "three");
  assert.equal(at(g, "seg:body").col, "trunk");
  assert.equal(at(g, "skills").col, "left");
  assert.equal(at(g, "tools").col, "right");
  assert.equal(at(g, "excluded").col, "out");
  // 왼쪽·가운데·오른쪽의 x가 증가한다
  assert.ok(at(g, "skills").x < at(g, "seg:body").x);
  assert.ok(at(g, "seg:body").x + at(g, "seg:body").w < at(g, "tools").x);
});

test("2열 모드: 요청과 함께 전달되는 것은 왼쪽 열 아래로 옮기고 그룹 상자는 여전히 하나", () => {
  const g = layoutSchematic({ width: 600, trunk, sources, sidecar, hasExcluded: false });
  assert.equal(g.mode, "two");
  assert.equal(at(g, "tools").col, "left");
  assert.equal(g.boxes.length, 1);
  assert.equal(g.boxes[0].id, "sidecar");
  // 그룹 상자는 출처 아래에 있고 겹치지 않는다
  assert.ok(g.boxes[0].y >= at(g, "skills").y + SCHEMATIC_G.NODE_H);
  assert.deepEqual(checkGeometry(g).overlaps, []);
});

test("폭이 520 미만: 관계도를 제공하지 않고 빈 노드를 반환", () => {
  const g = layoutSchematic({ width: 480, trunk, sources, sidecar, hasExcluded: true });
  assert.equal(g.mode, "one");
  assert.equal(g.nodes.length, 0);
  assert.equal(g.h, 0);
});

test("출처와 그것이 공급하는 구간은 같은 행이고 연결선은 수평 직선 하나", () => {
  const g = layoutSchematic({ width: 900, trunk, sources, sidecar, hasExcluded: false });
  for (const s of sources) {
    assert.equal(at(g, s.id).y, at(g, s.feeds).y, s.id);
    const e = g.edges.find((x) => x.from === s.id);
    assert.equal(e.pts.length, 2, "직선에는 끝점이 두 개뿐");
    assert.equal(e.pts[0][1], e.pts[1][1], "양 끝의 y가 같음");
  }
});

test("요청과 함께 전달되는 그룹 전체에는 모델 요청으로 들어가는 연결선이 하나뿐", () => {
  const g = layoutSchematic({ width: 900, trunk, sources, sidecar, hasExcluded: false });
  const boxEdges = g.edges.filter((e) => e.from === "sidecar");
  assert.equal(boxEdges.length, 1);
  assert.equal(boxEdges[0].to, "model");
  assert.deepEqual(boxEdges[0].members, sidecar);
  // 3열 모드에서는 오른쪽에 있고 연결선은 상자 왼쪽 가장자리에서 출발한다
  assert.equal(boxEdges[0].pts[0][0], g.boxes[0].x);
});

test("경계: 코드 고정 구간 앞에 구분선을 그리며 boundaryBefore일 때만 나타남", () => {
  const g = layoutSchematic({ width: 900, trunk, sources, sidecar, hasExcluded: false });
  assert.ok(g.boundary);
  const noBoundary = layoutSchematic({
    width: 900,
    trunk: trunk.map((t) => ({ id: t.id })),
    sources,
    sidecar,
    hasExcluded: false,
  });
  assert.equal(noBoundary.boundary, null);
});

test("기하 자체 점검: 3열, 2열, excluded 포함 모두 겹침/경계 이탈/노드 관통 없음", () => {
  for (const [width, excluded] of [
    [900, true],
    [900, false],
    [672, false],
    [600, true],
    [520, false],
  ]) {
    const g = layoutSchematic({ width, trunk, sources, sidecar, hasExcluded: excluded });
    const c = checkGeometry(g);
    assert.deepEqual(c.overlaps, [], `overlaps @${width}`);
    assert.deepEqual(c.outOfBounds, [], `outOfBounds @${width}`);
    assert.deepEqual(c.edgesThroughNodes, [], `through @${width}`);
    assert.deepEqual(c.boxOverlaps, [], `boxOverlaps @${width}`);
    assert.deepEqual(c.labelOverlaps, [], `labelOverlaps @${width}`);
    assert.equal(c.crossings, 0, `crossings @${width}`);
  }
});

test("연결선 꺾임 수: 출처는 0회, 요청과 함께 전달되는 것은 최대 2곳", () => {
  const g = layoutSchematic({ width: 900, trunk, sources, sidecar, hasExcluded: false });
  assert.equal(checkGeometry(g).bends <= 2, true);
  const side = g.edges.find((e) => e.from === "sidecar");
  assert.equal(side.pts.length - 2 <= 2, true);
});

test("schematicInputFromModel: 모델 순서가 그대로 줄기에 들어가고 코드 고정 구간에는 경계가 붙음", () => {
  const chain = {
    agent_key: "worker",
    agent_kind: "builtin",
    llm: {
      profile_id: 1,
      name: "Opus",
      model: "m",
      format: "anthropic",
      source: "agent_binding",
      source_label: "바인딩",
      prompt_mode: "append",
      prompt_chars: 10,
      prompt_apply_inherited: false,
      prompt_active: true,
      effort: "",
      effort_source: "",
    },
    segments: [
      { key: "body", title: "본문", kind: "body", source: "db", source_label: "DB", editable: false, present: true, available: true, order: 0, chars: 100, text: "" },
      { key: "skill_index", title: "치트시트", kind: "skill_index", source: "host", source_label: "호스트", editable: false, present: true, available: true, order: 0, chars: 50, text: "" },
      { key: "profile_prompt", title: "독립", kind: "profile_prompt", source: "profile", source_label: "설정", editable: false, present: true, available: true, order: 0, chars: 10, text: "" },
      { key: "spec", title: "규약", kind: "code_tail", source: "code", source_label: "코드", editable: false, present: true, available: true, order: 0, chars: 20, text: "" },
    ],
    tools: { builtin: [], custom: [], traffic: [], shell: [], deferred_names: [], excluded: [], total: 3 },
    mcp: [],
    skills: [{ name: "s", description: "d", in_index: true, index_state: "described", mcp_gated: [] }],
    totals: { segments: 4, chars: 180, est_tokens: 90 },
    warnings: [],
    static_only: true,
    prompt_max_runes: 65535,
  };
  const model = buildChainModel(chain);
  const input = schematicInputFromModel(model, 900);
  assert.deepEqual(
    input.trunk.map((t) => t.id),
    ["seg:body", "seg:skill_index", "seg:profile_prompt", "code", "model"],
  );
  assert.equal(input.trunk.find((t) => t.id === "code").boundaryBefore, true);
  assert.deepEqual(input.sources.map((s) => s.id), ["skills", "llm"]);
  assert.deepEqual(input.sidecar, ["tools"]);
  assert.equal(input.hasExcluded, false);
  const g = layoutSchematic(input);
  assert.deepEqual(checkGeometry(g).overlaps, []);
});
