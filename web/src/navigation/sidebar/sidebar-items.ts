import {
  Activity,
  Ban,
  BellRing,
  BookOpen,
  Bot,
  Brain,
  Bug,
  Cable,
  CircleHelp,
  ClipboardList,
  Crosshair,
  FolderOpen,
  FolderSync,
  LayoutDashboard,
  type LucideIcon,
  MessageSquare,
  MonitorCog,
  Network,
  Plug,
  Radio,
  RadioTower,
  ScrollText,
  TerminalSquare,
  Settings2,
  ShieldAlert,
  ShieldCheck,
  Sparkles,
  Target,
  Terminal,
  Wrench,
} from "lucide-react";

export type NavBadge = "new" | "soon";

export interface NavSubItem {
  id: string;
  title: string;
  url: string;
  icon?: LucideIcon;
  badge?: NavBadge;
  disabled?: boolean;
  newTab?: boolean;
}

interface NavItemBase {
  id: string;
  title: string;
  icon?: LucideIcon;
  badge?: NavBadge;
  disabled?: boolean;
  newTab?: boolean;
}

export interface NavMainLinkItem extends NavItemBase {
  url: string;
  subItems?: never;
}

export interface NavMainParentItem extends NavItemBase {
  subItems: NavSubItem[];
}

export type NavMainItem = NavMainLinkItem | NavMainParentItem;

export interface NavGroup {
  id: number;
  label?: string;
  /** 1차 작전 도메인 아이콘. 콘솔 rail이 사용하며 검색 그룹은 무시한다. */
  icon?: LucideIcon;
  items: NavMainItem[];
}

// v0.4.136 정보 구조(내부 버전 v0.13에 맞춤): 1차 작전 도메인 5개(현황 → 목표 → 성과 → 행동 → 시스템).
// 라우트는 그대로 두고(북마크/외부 링크에 영향 없음) 그룹과 이름만 재배치한다.
// rail에는 도메인 5개만 두고, 도메인 내 세부 항목은 상단 하위 내비게이션과 ⌘K 검색에 넣는다.
// 공개 버전 적응: experts/repeater/intranet/skill-proposals/credentials/무기고 동기화(/system/sync)는
// 내부 버전 전용 기능이고 페이지가 없으므로 내비게이션에 넣지 않는다. 공개 버전에만 있는 차단 세 페이지(규칙/자산 차단/승인)는 유지한다.
export const sidebarItems: NavGroup[] = [
  {
    id: 1,
    label: "상황",
    icon: LayoutDashboard,
    items: [
      { id: "dashboard", title: "개요", url: "/dashboard", icon: LayoutDashboard },
      { id: "chat", title: "채팅", url: "/chat", icon: MessageSquare },
    ],
  },
  {
    id: 2,
    label: "표적",
    icon: Crosshair,
    items: [
      { id: "tasks", title: "작업", url: "/function/tasks", icon: Target },
      { id: "assets", title: "자산", url: "/function/assets", icon: Network },
      { id: "sync", title: "자산 동기화", url: "/function/sync", icon: FolderSync },
      { id: "vulnintel", title: "취약성 인텔", url: "/system/vulnintel", icon: ShieldCheck },
    ],
  },
  {
    id: 3,
    label: "성과",
    icon: Bug,
    items: [
      { id: "findings", title: "탐지 결과", url: "/function/findings", icon: Bug },
      { id: "traffic", title: "트래픽", url: "/function/traffic", icon: Activity },
      { id: "workspace", title: "작업 공간", url: "/function/workspace", icon: FolderOpen },
    ],
  },
  {
    id: 4,
    label: "작전",
    icon: Terminal,
    items: [
      { id: "c2", title: "리스너 / C2", url: "/system/c2", icon: RadioTower },
      { id: "webshells", title: "웹셸 대장", url: "/system/webshells", icon: TerminalSquare },
      { id: "payload-lab", title: "페이로드 실험실", url: "/system/payload-lab", icon: Target },
      { id: "egress", title: "SSH 피벗", url: "/system/egress", icon: Cable },
      { id: "commands", title: "도구 실행", url: "/function/commands", icon: Terminal },
      { id: "hostenv", title: "호스트 환경", url: "/system/hostenv", icon: MonitorCog },
      { id: "proxypool", title: "프록시 풀", url: "/system/proxypool", icon: Network },
      { id: "clash-nodes", title: "Clash 노드", url: "/system/proxypool/singbox", icon: Network, badge: "new" },
      { id: "intercept", title: "차단 규칙", url: "/system/intercept", icon: ShieldAlert },
      { id: "asset-intercept", title: "자산 차단", url: "/system/intercept/assets", icon: Ban },
      { id: "approvals", title: "차단 승인", url: "/system/intercept/approvals", icon: ClipboardList },
    ],
  },
  {
    id: 5,
    label: "시스템",
    icon: Settings2,
    items: [
      { id: "llm", title: "모델 및 라우팅", url: "/system/llm", icon: Brain },
      { id: "llm-records", title: "LLM 기록", url: "/function/llm-records", icon: ScrollText },
      { id: "agents", title: "Agents", url: "/system/agents", icon: Bot },
      { id: "mcp", title: "MCP", url: "/system/mcp", icon: Plug },
      { id: "skills", title: "스킬", url: "/system/skills", icon: Sparkles },
      { id: "knowledge", title: "지식 베이스", url: "/system/knowledge", icon: BookOpen },
      { id: "notify", title: "알림", url: "/system/notify", icon: BellRing },
      { id: "logs", title: "로그", url: "/system/logs", icon: ScrollText },
      { id: "tools", title: "도구", url: "/system/tools", icon: Wrench },
      { id: "settings", title: "설정", url: "/system/settings", icon: Settings2 },
      { id: "help", title: "도움말", url: "/help", icon: CircleHelp },
    ],
  },
];
