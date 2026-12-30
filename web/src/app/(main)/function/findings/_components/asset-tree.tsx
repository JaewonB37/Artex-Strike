"use client";

import * as React from "react";

import {
  BuildingIcon,
  ChevronRightIcon,
  CircleDashedIcon,
  GlobeIcon,
  LayoutTemplateIcon,
  LinkIcon,
  type LucideIcon,
  NetworkIcon,
  RefreshCwIcon,
  SearchIcon,
  SmartphoneIcon,
} from "lucide-react";

import { Button } from "@/components/ui/button";
import { InputGroup, InputGroupAddon, InputGroupInput } from "@/components/ui/input-group";
import { tfNow } from "@/lib/i18n/now";
import type { FindingAssetKind, FindingAssetNode } from "@/lib/types";
import { cn } from "@/lib/utils";

// 아이콘은 자산 페이지의 유형 매핑을 그대로 써서 같은 자산이 두 곳에서 똑같이 보이게 한다.
const KIND_ICON: Record<FindingAssetKind, LucideIcon> = {
  company: BuildingIcon,
  root_domain: GlobeIcon,
  subdomain: GlobeIcon,
  ip: NetworkIcon,
  app: SmartphoneIcon,
  service: LayoutTemplateIcon,
  endpoint: LinkIcon,
  none: CircleDashedIcon,
};

const KIND_LABEL: Record<FindingAssetKind, string> = {
  company: tfNow("assets.kind.company", "기업"),
  root_domain: tfNow("dashboard.asset.rootDomain", "루트 도메인"),
  subdomain: tfNow("dashboard.asset.subdomain", "서브도메인"),
  ip: "IP",
  app: tfNow("dashboard.asset.app", "앱"),
  service: tfNow("dashboard.asset.service", "서비스"),
  endpoint: tfNow("assets.i001", "인터페이스"),
  none: tfNow("findings.i001", "미연결"),
};

// TreeNode는 노드 배열로 조립한 트리다. 백엔드가 이미 '같은 부모 아래 발견 항목이 많은 순'으로 정렬했으므로
// 여기서는 배열 순서대로 붙이기만 하면 된다.
interface TreeNode extends FindingAssetNode {
  children: TreeNode[];
  depth: number;
  /** 트리에 실제로 렌더링하는 텍스트. 전체 label은 label에 그대로 둔다(호버 툴팁과 브레드크럼용). */
  display: string;
}

function stripBrackets(host: string) {
  return host.startsWith("[") && host.endsWith("]") ? host.slice(1, -1) : host;
}

function parseAssetURL(raw: string): URL | null {
  try {
    return new URL(raw);
  } catch {
    return null;
  }
}

// hostOf는 노드가 대표하는 호스트를 구한다. URL이면 hostname, 'host:port'면 host, 나머지는
// 라벨 자체(루트 도메인 / 서브도메인 / IP)이다.
function hostOf(label: string): string {
  const url = parseAssetURL(label);
  if (url) return stripBrackets(url.hostname);
  const hostPort = label.match(/^(.+):(\d+)$/);
  return stripBrackets(hostPort ? hostPort[1] : label);
}

// shortLabel은 부모 노드와 겹치는 접두사를 뗀다. service / endpoint의 label은 전체 URL인데
// 호스트 도메인/IP는 이미 윗줄에 있다. 깊은 노드는 원래 폭이 좁아 host를 한 번 더 쓰면 정작
// 정보가 있는 포트와 경로가 전부 잘린다. 전체 값은 title과 브레드크럼에 남아 있다.
function shortLabel(node: FindingAssetNode, parent?: FindingAssetNode): string {
  if (!parent) return node.label;

  // 서브도메인이 루트 도메인 아래에 있으면 루트 도메인 접미사를 떼고 자기 부분만 남긴다.
  if (node.kind === "subdomain" && node.label.endsWith(`.${parent.label}`)) {
    return node.label.slice(0, -(parent.label.length + 1)) || node.label;
  }
  if (node.kind !== "service" && node.kind !== "endpoint") return node.label;

  // 부모 라벨이 그대로 자신의 접두사인 경우(같은 URL의 서비스 아래 엔드포인트, 같은 IP 아래 서비스): 바로 잘라낸다.
  if (node.label.startsWith(parent.label)) {
    return node.label.slice(parent.label.length) || node.label;
  }

  // 그 외에는 부모 노드가 실제로 이 URL의 호스트일 때만 줄여 쓴다. 아니면 식별 정보를 잃는다
  // (예: 서브도메인 자산 행이 없어 서비스가 루트 도메인에 바로 붙었다면 전체 URL을 보여야 한다).
  if (hostOf(node.label) !== hostOf(parent.label)) return node.label;

  const url = parseAssetURL(node.label);
  if (!url) return node.label;
  if (node.kind === "endpoint") return `${url.pathname}${url.search}` || "/";
  const scheme = url.protocol.replace(":", "");
  const port = url.port || (url.protocol === "https:" ? "443" : "80");
  return `${scheme} :${port}`;
}

export function buildAssetTree(nodes: FindingAssetNode[]): TreeNode[] {
  const byKey = new Map<string, TreeNode>();
  for (const node of nodes) {
    byKey.set(node.key, { ...node, children: [], depth: 0, display: node.label });
  }
  const roots: TreeNode[] = [];
  for (const node of nodes) {
    const current = byKey.get(node.key);
    if (!current) continue;
    const parent = node.parent ? byKey.get(node.parent) : undefined;
    // 부모 노드가 없으면(잘린 계층에서 유실) 최상위로 올려 하위 트리가 통째로 사라지지 않게 한다.
    if (parent) {
      parent.children.push(current);
      current.display = shortLabel(node, parent);
    } else {
      roots.push(current);
    }
  }
  const setDepth = (node: TreeNode, depth: number) => {
    node.depth = depth;
    for (const child of node.children) setDepth(child, depth + 1);
  };
  for (const root of roots) setDepth(root, 0);
  return roots;
}

// assetPathOf는 최상위에서 해당 노드까지의 경로를 반환하며 오른쪽 브레드크럼에 쓴다. 각 단계도 마찬가지로
// 윗단계 대비 추가된 부분(display)만 보여 주고 전체 값은 label에 남긴다.
export function assetPathOf(nodes: FindingAssetNode[], key: string | null): (FindingAssetNode & { display: string })[] {
  if (!key) return [];
  const byKey = new Map(nodes.map((n) => [n.key, n]));
  const path: FindingAssetNode[] = [];
  const seen = new Set<string>();
  let current = byKey.get(key);
  while (current && !seen.has(current.key)) {
    seen.add(current.key);
    path.unshift(current);
    current = current.parent ? byKey.get(current.parent) : undefined;
  }
  return path.map((node, index) => ({ ...node, display: shortLabel(node, path[index - 1]) }));
}

// filterTree는 키워드로 트리를 거른다. 일치한 노드와 그 조상 체인 전체를 남긴다(조상 자체는 일치하지 않아도 된다).
// 일치한 노드의 자손도 함께 남겨 계속 파고들 수 있게 한다.
function filterTree(nodes: TreeNode[], keyword: string): TreeNode[] {
  const kw = keyword.trim().toLowerCase();
  if (!kw) return nodes;
  const walk = (node: TreeNode): TreeNode | null => {
    const hit = node.label.toLowerCase().includes(kw);
    if (hit) return node;
    const children = node.children.map(walk).filter((c): c is TreeNode => c !== null);
    if (children.length === 0) return null;
    return { ...node, children };
  };
  return nodes.map(walk).filter((n): n is TreeNode => n !== null);
}

// collectKeys는 (하위) 트리의 모든 key를 모은다. '일치 항목 모두 펼치기'에 쓴다.
function collectKeys(nodes: TreeNode[], out: Set<string> = new Set()): Set<string> {
  for (const node of nodes) {
    out.add(node.key);
    collectKeys(node.children, out);
  }
  return out;
}

interface AssetTreeProps {
  nodes: FindingAssetNode[];
  selected: string | null;
  onSelect: (key: string | null) => void;
  loading?: boolean;
  truncated?: boolean;
  droppedKinds?: string[];
  /** 자산을 선택하지 않았을 때 오른쪽에 표시하는 발견 항목 총수. '전체 자산' 행에 쓴다. */
  findingTotal: number;
  /** 자산 보기는 폴링하지 않는다. 트리의 개수는 이 버튼이나 페이지 내 추가·삭제·수정으로 갱신된다. */
  onRefresh?: () => void;
}

export function AssetTree({
  nodes,
  selected,
  onSelect,
  loading,
  truncated,
  droppedKinds,
  findingTotal,
  onRefresh,
}: AssetTreeProps) {
  const [keyword, setKeyword] = React.useState("");
  const [expanded, setExpanded] = React.useState<Set<string>>(() => new Set());
  // 사용자가 직접 접은 노드를 기억해 '최상위 기본 펼침'이 새로 고칠 때마다 다시 펼치지 않게 한다.
  const [collapsed, setCollapsed] = React.useState<Set<string>>(() => new Set());

  const roots = React.useMemo(() => buildAssetTree(nodes), [nodes]);
  const visible = React.useMemo(() => filterTree(roots, keyword), [roots, keyword]);

  // 검색할 때는 일치한 가지를 모두 펼친다. 아니면 일치 항목이 접힌 노드에 숨어 검색하지 않은 것과 같다.
  const searching = keyword.trim() !== "";
  const searchKeys = React.useMemo(() => (searching ? collectKeys(visible) : null), [searching, visible]);

  const isExpanded = React.useCallback(
    (node: TreeNode) => {
      if (searchKeys) return searchKeys.has(node.key);
      if (expanded.has(node.key)) return true;
      // 최상위는 기본으로 한 단계만 펼친다. 더 깊은 계층은 사용자가 직접 열게 해 한꺼번에 수천 행이 펼쳐지지 않게 한다.
      return node.depth === 0 && !collapsed.has(node.key);
    },
    [collapsed, expanded, searchKeys],
  );

  const toggle = React.useCallback(
    (node: TreeNode) => {
      const open = isExpanded(node);
      setExpanded((prev) => {
        const next = new Set(prev);
        if (open) next.delete(node.key);
        else next.add(node.key);
        return next;
      });
      setCollapsed((prev) => {
        const next = new Set(prev);
        if (open) next.add(node.key);
        else next.delete(node.key);
        return next;
      });
    },
    [isExpanded],
  );

  let emptyHint = tfNow("findings.i002", "현재 필터에서 자산에 연결된 발견이 없습니다.");
  if (loading) emptyHint = tfNow("common.loading", "불러오는 중…");
  else if (searching) emptyHint = tfNow("findings.i003", "일치하는 자산이 없습니다.");

  const rows: React.ReactNode[] = [];
  const pushRows = (list: TreeNode[]) => {
    for (const node of list) {
      const open = isExpanded(node);
      rows.push(
        <AssetTreeRow
          key={node.key}
          node={node}
          open={open}
          selected={selected === node.key}
          onToggle={() => toggle(node)}
          onSelect={() => onSelect(selected === node.key ? null : node.key)}
        />,
      );
      if (open && node.children.length > 0) pushRows(node.children);
    }
  };
  pushRows(visible);

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-2">
      <div className="flex items-center gap-1">
        <InputGroup className="flex-1">
          <InputGroupInput
            type="search"
            value={keyword}
            onChange={(event) => setKeyword(event.target.value)}
            placeholder={tfNow("findings.i004", "자산 필터")}
            aria-label={tfNow("findings.i004", "자산 필터")}
          />
          <InputGroupAddon>
            <SearchIcon aria-hidden="true" />
          </InputGroupAddon>
        </InputGroup>
        {onRefresh && (
          <Button
            size="icon"
            variant="ghost"
            className="size-8 shrink-0 text-muted-foreground"
            onClick={onRefresh}
            disabled={loading}
            aria-label={tfNow("findings.i005", "자산 트리 새로고침")}
            title={tfNow("findings.i005", "자산 트리 새로고침")}
          >
            <RefreshCwIcon className={cn("size-4", loading && "animate-spin")} />
          </Button>
        )}
      </div>

      <button
        type="button"
        onClick={() => onSelect(null)}
        className={cn(
          "flex items-center justify-between gap-2 rounded-md px-2 py-1.5 text-left text-sm",
          selected === null ? "bg-accent font-medium" : "hover:bg-accent/50",
        )}
      >
        <span>{tfNow("findings.i006", "모든 자산")}</span>
        <span className="text-muted-foreground text-xs tabular-nums">{findingTotal}</span>
      </button>

      <div className="max-h-[24rem] min-h-0 flex-1 overflow-y-auto pr-2 lg:max-h-[calc(100vh-16rem)]">
        <div className="flex flex-col">
          {rows}
          {rows.length === 0 && <p className="px-2 py-8 text-center text-muted-foreground text-xs">{emptyHint}</p>}
        </div>
      </div>

      {truncated && (
        <p className="px-1 text-muted-foreground text-xs">
          {tfNow("findings.i128", "자산이 너무 많아 숨김")}{(droppedKinds ?? []).map((k) => KIND_LABEL[k as FindingAssetKind] ?? k).join(" / ")}
          {tfNow("findings.i129", "계층(수는 여전히 상위 계층에 포함됨) 필터 또는 필터 상자를 사용하여 범위를 좁혀 전체 계층 구조를 확인하세요.")}
        </p>
      )}
    </div>
  );
}

function AssetTreeRow({
  node,
  open,
  selected,
  onToggle,
  onSelect,
}: {
  node: TreeNode;
  open: boolean;
  selected: boolean;
  onToggle: () => void;
  onSelect: () => void;
}) {
  const Icon = KIND_ICON[node.kind] ?? GlobeIcon;
  const hasChildren = node.children.length > 0;
  return (
    <div
      className={cn(
        "group flex items-center gap-1 rounded-md pr-1 text-sm",
        selected ? "bg-accent" : "hover:bg-accent/50",
      )}
      style={{ paddingLeft: `${node.depth * 10}px` }}
    >
      {hasChildren ? (
        <button
          type="button"
          onClick={onToggle}
          className="flex size-5 shrink-0 items-center justify-center rounded text-muted-foreground hover:text-foreground"
          aria-label={open ? tfNow("findings.i007", "접기") : tfNow("findings.i008", "펼치기")}
          aria-expanded={open}
        >
          <ChevronRightIcon className={cn("size-3.5 transition-transform", open && "rotate-90")} />
        </button>
      ) : (
        <span className="size-5 shrink-0" />
      )}
      <button
        type="button"
        onClick={onSelect}
        className="flex min-w-0 flex-1 items-center gap-1.5 py-1 text-left"
        title={`${KIND_LABEL[node.kind] ?? node.kind} · ${node.label}`}
      >
        <Icon className="size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
        <span className={cn("min-w-0 truncate", selected && "font-medium")}>{node.display}</span>
      </button>
      <span className="flex shrink-0 items-center gap-1 text-xs tabular-nums">
        {node.critical > 0 && (
          <span
            className="text-destructive"
            title={tfNow("findings.i009", "치명 {critical}", { critical: node.critical })}
          >
            {node.critical}
          </span>
        )}
        {node.high > 0 && (
          <span className="text-destructive" title={tfNow("findings.i010", "높음 {high}", { high: node.high })}>
            {node.high}
          </span>
        )}
        <span
          className="text-muted-foreground"
          title={tfNow("findings.i011", "총 {total}개 발견", { total: node.total })}
        >
          {node.total}
        </span>
      </span>
    </div>
  );
}
