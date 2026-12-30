// 조립 관계도 기하: 스테이지 너비 + 모델 구조 → 노드 사각형, 그룹 상자, 제목 위치, 연결선 꺾임점.
//
// 순수 함수이며 DOM에 의존하지 않는다. 레이아웃은 스테이지 너비와 모델 구조에만 의존하고 선택 상태와는 무관하다. 그래서
// 선택해도 그림이 다시 배치되지 않고, 두 렌더링 사이에 위치가 안정적이다.
//
// 설계 규칙(방안 §4.4 참고):
//   - 3열 모드(너비 ≥ 672): 출처는 왼쪽, 줄기는 가운데, 요청과 함께 전달되는 것은 오른쪽.
//   - 2열 모드(520–671): 요청과 함께 전달되는 것을 왼쪽 열 아래로 옮긴다.
//   - < 520이면 관계도를 제공하지 않는다(mode = "one", 노드 없음).
//   - 출처와 그것이 공급하는 줄기 노드는 같은 행에 있으며, 연결선은 수평 직선이다.
//   - 요청과 함께 전달되는 것은 그룹 상자 하나에 담고, 그룹 전체에서 연결선 하나만 모델 요청으로 들어간다.
//   - 모델 요청은 모이는 결과이므로 이중선 테두리를 쓴다(렌더링 계층이 처리).

import { tfNow } from "./i18n/now.ts";

import type { ChainModel } from "./chain-model";

export const SCHEMATIC_G = {
  NODE_H: 44,
  GAP: 12,
  PAD: 16,
  GUT: 40,
  BOUND: 24,
  CAP: 24,
  BOX: 8,
  SIDE_MIN: 160,
  SIDE_MAX: 200,
  TRUNK_MAX: 440,
} as const;

export type NodeCol = "left" | "trunk" | "right" | "out";

export interface SchematicNode {
  id: string;
  col: NodeCol;
  x: number;
  y: number;
  w: number;
  h: number;
  box?: string;
}

export interface SchematicEdge {
  from: string;
  to: string;
  members: string[];
  pts: [number, number][];
}

export interface SchematicBox {
  id: string;
  x: number;
  y: number;
  w: number;
  h: number;
  label: string;
}

export interface SchematicCap {
  x: number;
  y: number;
  text: string;
}

export interface SchematicTick {
  x: number;
  y1: number;
  y2: number;
}

export interface SchematicBoundary {
  x: number;
  w: number;
  y: number;
}

export interface SchematicLayout {
  mode: "three" | "two" | "one";
  w: number;
  h: number;
  nodes: SchematicNode[];
  edges: SchematicEdge[];
  caps: SchematicCap[];
  boxes: SchematicBox[];
  boundary: SchematicBoundary | null;
  ticks: SchematicTick[];
  side: number;
  trunkW: number;
}

export interface SchematicInput {
  width: number;
  trunk: { id: string; boundaryBefore?: boolean }[];
  sources: { id: string; feeds?: string }[];
  sidecar: string[];
  hasExcluded: boolean;
}

/** 모델에서 기하 입력을 도출한다. 관계도와 목록이 같은 모델을 읽으므로 순서가 저절로 일치한다. */
export function schematicInputFromModel(model: ChainModel, width: number): SchematicInput {
  const system = model.items.filter((i) => i.group === "system");
  return {
    width,
    trunk: [...system.map((i) => ({ id: i.id, boundaryBefore: i.boundaryBefore })), { id: "model" }],
    sources: model.items.filter((i) => i.group === "source").map((i) => ({ id: i.id, feeds: i.feeds })),
    sidecar: model.items.filter((i) => i.group === "sidecar").map((i) => i.id),
    hasExcluded: model.items.some((i) => i.group === "excluded"),
  };
}

export function layoutSchematic({ width, trunk, sources, sidecar, hasExcluded }: SchematicInput): SchematicLayout {
  const G = SCHEMATIC_G;
  const W = Math.round(width);
  const mode: SchematicLayout["mode"] = W >= 672 ? "three" : W >= 520 ? "two" : "one";
  // 빈 trunk는 정상 입력일 수 없지만(schematicInputFromModel은 항상 model을 포함), 레이아웃 함수는
  // 내보낸 함수다. 빈 배열로 직접 호출하면 trunk[0]/last를 읽다가 오류가 나거나 Infinity 높이가 나온다.
  if (mode === "one" || trunk.length === 0) {
    return {
      mode,
      w: W,
      h: 0,
      nodes: [],
      edges: [],
      caps: [],
      boxes: [],
      boundary: null,
      ticks: [],
      side: 0,
      trunkW: 0,
    };
  }
  const side = mode === "three" ? Math.max(G.SIDE_MIN, Math.min(G.SIDE_MAX, Math.round(W * 0.2))) : G.SIDE_MIN;
  const fixed = mode === "three" ? 2 * side + 2 * G.GUT : side + G.GUT;
  const trunkW = Math.min(G.TRUNK_MAX, W - 2 * G.PAD - fixed);
  const group = fixed + trunkW;
  const x0 = Math.round((W - group) / 2);
  const leftX = x0;
  const trunkX = x0 + side + G.GUT;
  const rightX = trunkX + trunkW + G.GUT;
  const n = trunk.length;
  const yRow: number[] = [];
  let y = G.PAD + G.CAP;
  trunk.forEach((t, i) => {
    if (i > 0) y += G.GAP + (t.boundaryBefore ? G.BOUND : 0);
    yRow[i] = y;
    y += G.NODE_H;
  });
  const slotY = (k: number) => (k < n ? yRow[k] : yRow[n - 1] + (k - n + 1) * (G.NODE_H + G.GAP));
  const mid = (yy: number) => yy + G.NODE_H / 2;
  const sinkY = mid(yRow[n - 1]);
  const nodes: SchematicNode[] = [];
  const edges: SchematicEdge[] = [];
  const ticks: SchematicTick[] = [];
  const boxes: SchematicBox[] = [];
  const caps: SchematicCap[] = [
    { x: trunkX, y: yRow[0] - 20, text: tfNow("chain.i130", "system 프롬프트 · 위에서 아래로 연결") },
  ];
  trunk.forEach((t, i) => {
    nodes.push({ id: t.id, col: "trunk", x: trunkX, y: yRow[i], w: trunkW, h: G.NODE_H });
    if (i > 0) ticks.push({ x: trunkX + 18, y1: yRow[i - 1] + G.NODE_H, y2: yRow[i] });
  });
  const bi = trunk.findIndex((t) => t.boundaryBefore);
  const boundary: SchematicBoundary | null =
    bi > 0 ? { x: trunkX + 36, w: trunkW - 36, y: yRow[bi] - (G.GAP + G.BOUND) / 2 - 8 } : null;
  // 출처: 공급하는 줄기 노드와 같은 행에 두고 연결선은 수평 직선이다. 공급할 구간이 없으면 첫 번째 빈 행에 두고 선을 그리지 않는다.
  const used = new Set<number>();
  sources.forEach((s) => {
    let k = trunk.findIndex((t) => t.id === s.feeds);
    const linked = k >= 0 && !used.has(k);
    if (!linked) {
      k = 0;
      while (used.has(k)) k++;
    }
    used.add(k);
    const yy = slotY(k);
    nodes.push({ id: s.id, col: "left", x: leftX, y: yy, w: side, h: G.NODE_H });
    if (linked) {
      edges.push({
        from: s.id,
        to: s.feeds as string,
        members: [s.id],
        pts: [
          [leftX + side, mid(yy)],
          [trunkX, mid(yy)],
        ],
      });
    }
  });
  if (used.size)
    caps.push({ x: leftX, y: slotY(Math.min(...used)) - 20, text: tfNow("shell.egress.sourcePrefix", "출처") });
  // 요청과 함께 전달: 그룹 상자 하나에 담고, 그룹 전체에서 연결선 하나만 모델 요청으로 들어간다.
  const m = sidecar.length;
  if (m) {
    const right = mode === "three";
    const colX = right ? rightX : leftX;
    const r0 = right ? Math.max(0, n - m) : Math.max((used.size ? Math.max(...used) : -1) + 2, n - m, 0);
    const ys = sidecar.map((_, k) => slotY(r0 + k));
    sidecar.forEach((id, k) =>
      nodes.push({ id, col: right ? "right" : "left", x: colX, y: ys[k], w: side, h: G.NODE_H, box: "sidecar" }),
    );
    const box: SchematicBox = {
      id: "sidecar",
      x: colX - G.BOX,
      y: ys[0] - G.CAP,
      w: side + 2 * G.BOX,
      h: ys[m - 1] + G.NODE_H + G.BOX - (ys[0] - G.CAP),
      label: tfNow("chain.i191", "요청과 함께 전달"),
    };
    boxes.push(box);
    const facing = right ? box.x : box.x + box.w;
    const tx = right ? trunkX + trunkW : trunkX;
    const busX = Math.round((facing + tx) / 2);
    const yOut = Math.max(box.y + 12, Math.min(box.y + box.h - 12, sinkY));
    edges.push({
      from: "sidecar",
      to: trunk[n - 1].id,
      members: sidecar.slice(),
      pts:
        yOut === sinkY
          ? [
              [facing, sinkY],
              [tx, sinkY],
            ]
          : [
              [facing, yOut],
              [busX, yOut],
              [busX, sinkY],
              [tx, sinkY],
            ],
    });
  }
  let bottom = Math.max(...nodes.map((b) => b.y + b.h), ...boxes.map((b) => b.y + b.h));
  if (hasExcluded) {
    nodes.push({ id: "excluded", col: "out", x: leftX, y: bottom + G.GAP, w: group, h: G.NODE_H });
    bottom += G.GAP + G.NODE_H;
  }
  return { mode, w: W, h: bottom + G.PAD, nodes, edges, caps, boxes, boundary, ticks, side, trunkW };
}

export interface GeometryCheck {
  overlaps: string[];
  outOfBounds: string[];
  crossings: number;
  bends: number;
  edgesThroughNodes: string[];
  boxOverlaps: string[];
  labelOverlaps: string[];
}

/** 자체 점검: 노드 겹침, 범위 이탈, 연결선 교차, 연결선이 노드나 그룹 상자를 관통, 그룹 상자가 다른 노드를 덮음, 제목이 노드를 덮음. */
export function checkGeometry(g: SchematicLayout): GeometryCheck {
  const hit = (a: { x: number; y: number; w: number; h: number }, b: { x: number; y: number; w: number; h: number }) =>
    a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h;
  const inside = (a: { x: number; y: number; w: number; h: number }) =>
    a.x >= 0 && a.y >= 0 && a.x + a.w <= g.w + 0.5 && a.y + a.h <= g.h + 0.5;
  const ov: string[] = [];
  const out: string[] = [];
  const boxOv: string[] = [];
  const capOv: string[] = [];
  g.nodes.forEach((a, i) => {
    if (!inside(a)) out.push(a.id);
    g.nodes.slice(i + 1).forEach((b) => {
      if (hit(a, b)) ov.push(a.id + "×" + b.id);
    });
  });
  g.boxes.forEach((bx) => {
    if (!inside(bx)) out.push("box:" + bx.id);
    g.nodes.forEach((nd) => {
      if (nd.box !== bx.id && hit(bx, nd)) boxOv.push(bx.id + "×" + nd.id);
    });
  });
  // 텍스트 너비는 글자당 12px의 상한으로 추정한다.
  const labels: { id: string; x: number; y: number; w: number; h: number }[] = g.caps.map((c) => ({
    id: "cap:" + c.text,
    x: c.x,
    y: c.y,
    w: c.text.length * 12,
    h: 16,
  }));
  if (g.boundary) labels.push({ id: "boundary", x: g.boundary.x, y: g.boundary.y, w: g.boundary.w, h: 16 });
  labels.forEach((lb) => {
    if (lb.x < 0 || lb.y < 0 || lb.y + lb.h > g.h + 0.5) out.push(lb.id);
    g.nodes.forEach((nd) => {
      if (hit(lb, nd)) capOv.push(lb.id + "×" + nd.id);
    });
    g.boxes.forEach((bx) => {
      if (hit(lb, bx)) capOv.push(lb.id + "×box");
    });
  });
  const segs = g.edges.flatMap((e, ei) => e.pts.slice(1).map((p, i) => ({ ei, a: e.pts[i], b: p })));
  let cross = 0;
  let bends = 0;
  g.edges.forEach((e) => (bends += e.pts.length - 2));
  segs.forEach((s, i) =>
    segs.slice(i + 1).forEach((t) => {
      if (s.ei === t.ei) return;
      const sh = s.a[1] === s.b[1];
      const th = t.a[1] === t.b[1];
      if (sh === th) return;
      const h = sh ? s : t;
      const v = sh ? t : s;
      const hx1 = Math.min(h.a[0], h.b[0]);
      const hx2 = Math.max(h.a[0], h.b[0]);
      const vy1 = Math.min(v.a[1], v.b[1]);
      const vy2 = Math.max(v.a[1], v.b[1]);
      if (v.a[0] > hx1 && v.a[0] < hx2 && h.a[1] > vy1 && h.a[1] < vy2) cross++;
    }),
  );
  const through: string[] = [];
  segs.forEach((s) =>
    [...g.nodes, ...g.boxes.map((b) => ({ ...b, id: "box:" + b.id }))].forEach((nd) => {
      const x1 = Math.min(s.a[0], s.b[0]);
      const x2 = Math.max(s.a[0], s.b[0]);
      const y1 = Math.min(s.a[1], s.b[1]);
      const y2 = Math.max(s.a[1], s.b[1]);
      if (x1 < nd.x + nd.w && x2 > nd.x && y1 < nd.y + nd.h && y2 > nd.y) through.push(nd.id);
    }),
  );
  return {
    overlaps: ov,
    outOfBounds: out,
    crossings: cross,
    bends,
    edgesThroughNodes: through,
    boxOverlaps: boxOv,
    labelOverlaps: capOv,
  };
}
