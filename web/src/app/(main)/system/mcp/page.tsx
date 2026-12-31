"use client";

import * as React from "react";

import { PlusIcon, RefreshCwIcon, ServerIcon, Trash2Icon } from "lucide-react";
import { toast } from "sonner";

import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Switch } from "@/components/ui/switch";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Textarea } from "@/components/ui/textarea";
import { api } from "@/lib/api";
import { useT } from "@/lib/i18n/i18n-provider";
import { tfNow } from "@/lib/i18n/now";
import type { Agent, MCPServer, MCPTool } from "@/lib/types";

type Transport = "stdio" | "http" | "sse";
type FormState = {
  name: string;
  transport: Transport;
  command: string;
  args: string;
  url: string;
  env: string;
  insecure: boolean;
};
const emptyForm: FormState = {
  name: "",
  transport: "stdio",
  command: "",
  args: "",
  url: "",
  env: "",
  insecure: false,
};

// 자주 쓰는 MCP 프리셋 목록(v0.4.56): 클릭 한 번으로 폼을 채워 패키지 이름과 시작 인자를 외울 필요가 없다.
// 공개적으로 쓸 수 있는 공식/주류 구현만 싣는다. 의존성이 없으면 대화 상자에서 안내한다(예: uvx는 uv를 먼저 설치해야 함).
type MCPPreset = {
  name: string;
  title: string;
  description: string;
  transport: Transport;
  command?: string;
  args?: string;
  url?: string;
  requires?: string; // 실행 전제 조건 안내
  env?: string; // 미리 채우는 환경 변수/요청 헤더 템플릿(한 줄에 KEY=VALUE, 값만 채우면 사용 가능)
  tools?: string[]; // 공식 server의 도구 목록(연결 후에는 실제 발견 결과가 기준)
};

const mcpPresets: MCPPreset[] = [
  {
    name: "playwright",
    title: tfNow("mcp.preset.playwright.title", "Playwright 브라우저"),
    description: tfNow("mcp.preset.playwright.desc", "브라우저 자동화: 렌더링, 스크린샷, DOM, 폼."),
    transport: "stdio",
    command: "npx",
    args: "@playwright/mcp@latest --headless --no-sandbox",
    requires: tfNow("mcp.preset.playwright.requires", "이미지 내장. 베어메탈은 node ≥ 20"),
  },
  {
    name: "chrome-devtools",
    title: "Chrome DevTools",
    description: tfNow(
      "mcp.preset.chrome-devtools.desc",
      "Chrome 네이티브 디버깅: 성능, 네트워크, 콘솔, DOM.",
    ),
    transport: "stdio",
    command: "npx",
    args: "chrome-devtools-mcp@latest --headless",
    requires: tfNow("mcp.preset.chrome-devtools.requires", "로컬 Chrome/Chromium 필요"),
  },
  {
    name: "burp",
    title: "Burp Suite MCP",
    description: tfNow("mcp.preset.burp.desc", "Burp 프록시 히스토리·스캔 연동(공식 MCP 확장)."),
    transport: "sse",
    url: "http://127.0.0.1:9876/sse",
    requires: tfNow("mcp.preset.burp.requires", "Burp에 MCP 확장·9876 포트 필요"),
  },
  {
    name: "fetch",
    title: tfNow("mcp.preset.fetch.title", "Fetch 웹수집"),
    description: tfNow("mcp.preset.fetch.desc", "페이지를 가져와 본문을 Markdown으로 변환(외부 자료·문서)."),
    transport: "stdio",
    command: "uvx",
    args: "mcp-server-fetch",
    requires: tfNow("mcp.preset.fetch.requires", "uv 필요(pip install uv)"),
  },
  {
    name: "sequential-thinking",
    title: "Sequential Thinking",
    description: tfNow("mcp.preset.sequential-thinking.desc", "단계 추론 스케치판: 복잡 문제를 되돌릴 수 있는 사고 체인으로 분해."),
    transport: "stdio",
    command: "npx",
    args: "@modelcontextprotocol/server-sequential-thinking",
    requires: tfNow("mcp.preset.sequential-thinking.requires", "node ≥ 18 필요"),
  },
  {
    name: "memory",
    title: tfNow("mcp.preset.memory.title", "Memory 지식"),
    description: tfNow("mcp.i001", "세션 간 지속되는 엔티티/관계 메모리(로컬 JSON)."),
    transport: "stdio",
    command: "npx",
    args: "@modelcontextprotocol/server-memory",
    requires: tfNow("mcp.preset.sequential-thinking.requires", "node ≥ 18 필요"),
  },
  {
    name: "filesystem",
    title: tfNow("mcp.preset.filesystem.title", "파일시스템 접근"),
    description: tfNow("mcp.preset.filesystem.desc", "지정 디렉터리 파일 읽기·쓰기(기본값: 작업 데이터 디렉터리)."),
    transport: "stdio",
    command: "npx",
    args: "@modelcontextprotocol/server-filesystem /opt/artex_strike/data",
    requires: tfNow("mcp.preset.filesystem.requires", "node ≥ 18 필요. 경로 조정"),
  },
  {
    name: "hexstrike",
    title: tfNow("mcp.preset.hexstrike.title", "HexStrike 도구 브리지"),
    description: tfNow(
      "mcp.preset.hexstrike.desc",
      "150+ 보안 도구 연결로 AI 통합 실행.",
    ),
    transport: "stdio",
    command: "python3",
    args: "mcp-servers/hexstrike-ai/hexstrike_mcp.py --server http://127.0.0.1:5000",
    requires: tfNow(
      "mcp.preset.hexstrike.requires",
      "hexstrike-ai를 mcp-servers/에 클론 후 hexstrike_server.py(:5000) 실행",
    ),
  },
  // 아래 두 개는 사이버 공간 검색 엔진 공식/내장 MCP 프리셋이다.
  // - Shodan: 내장 stdio 서버. API 키 없이도 무료 InternetDB(IP 조회)가 즉시 동작하며,
  //   SHODAN_API_KEY를 넣으면 전체 검색/호스트 상세/DNS API를 추가로 사용할 수 있다.
  // - Censys: 공식 관리형 MCP(Streamable HTTP)이며 env가 곧 인증 요청 헤더다.
  // 프리셋은 폼 템플릿일 뿐이라 저장 전에는 DB에 저장되지 않고 기존 설정을 덮어쓰지 않는다.
  {
    name: "shodan",
    title: tfNow("mcp.preset.shodan.title", "Shodan 자산 매핑"),
    description: tfNow(
      "mcp.preset.shodan.desc",
      "내장 Shodan MCP: 무료 InternetDB IP 조회(키 불필요) + Shodan API 호스트/검색/DNS 조회.",
    ),
    transport: "stdio",
    command: "uv",
    args: "--directory mcp-servers/shodan run python shodan.py",
    requires: tfNow(
      "mcp.preset.shodan.requires",
      "uv 필요(--with-tools 설치됨). SHODAN_API_KEY는 선택 사항(비워 두면 무료 InternetDB 모드로 동작)",
    ),
    env: "SHODAN_API_KEY=",
    tools: [
      "internetdb_lookup",
      "shodan_host",
      "shodan_search",
      "shodan_dns_domain",
      "shodan_dns_resolve",
    ],
  },
  {
    name: "censys",
    title: tfNow("mcp.preset.censys.title", "Censys 자산 매핑"),
    description: tfNow(
      "mcp.preset.censys.desc",
      "Censys 공식 관리형 MCP: 자연어→CenQL 자산 검색·노출 분석·CVE 영향 점검.",
    ),
    transport: "http",
    url: "https://mcp.platform.censys.io/platform/mcp/",
    requires: tfNow(
      "mcp.i005",
      "헤더에 Authorization=Bearer <개인 액세스 토큰> 및 X-Organization-ID=<조직 ID> 설정; 이 서버의 도구 목록에도 인증 필요. 입력 후 「새로고침」 클릭",
    ),
    env: "Authorization=Bearer \nX-Organization-ID=",
    tools: [
      "investigate_host",
      "discover_attack_surface",
      "retrieve_cve_details",
      "investigate_cve",
      "validate_censys_query",
      "generate_query",
      "generate_and_search_query",
      "search_field_help",
      "get_query_examples",
      "list_available_data_definition_groups",
      "list_available_data_definitions",
      "get_data_definition",
    ],
  },
  {
    name: "context7",
    title: tfNow("mcp.preset.context7.title", "Context7 문서 검색"),
    description: tfNow("mcp.preset.context7.desc", "라이브러리 이름으로 최신 공식 문서·용법 조회(PoC 작성 시 API 확인)."),
    transport: "stdio",
    command: "npx",
    args: "@upstash/context7-mcp",
    requires: tfNow("mcp.preset.context7.requires", "node ≥ 18 필요. 고빈도 사용 시 API_KEY 환경변수"),
  },
];

// 옛 DB/미점검 서버에는 tool_count 없이 mcp_tools_cache만 있을 수 있어 둘 중 큰 값을 쓴다.
function mcpToolCount(server: MCPServer): number {
  return Math.max(server.tool_count ?? 0, server.tools?.length ?? 0);
}

// McpHealthBadge는 가장 최근 시작/수동 점검 결과를 보여 준다: 미점검 / 정상(지연) / 이상.
// 이상일 때는 title에 마스킹된 오류가 들어가고 카드 본문에도 오류 요약 한 줄이 표시된다.
function McpHealthBadge({ server }: { server: MCPServer }) {
  if (!server.enabled) {
    return <Badge variant="outline">{tfNow("traffic.disabled", "중지됨")}</Badge>;
  }
  if (server.last_ok == null) {
    return <Badge variant="outline">{tfNow("mcp.i007", "미검사")}</Badge>;
  }
  if (server.last_ok) {
    return (
      <Badge variant="secondary" className="gap-1" title={server.last_check_at}>
        <span className="size-1.5 rounded-full bg-emerald-500" />
        {tfNow("chain.i048", "상태")}
        {server.last_latency_ms ? ` · ${server.last_latency_ms}ms` : ""}
      </Badge>
    );
  }
  return (
    <Badge variant="destructive" title={server.last_error || tfNow("mcp.i008", "상태 확인 실패")}>
      {tfNow("c2n.i001", "이상")}
    </Badge>
  );
}

export default function MCPPage() {
  const { t, tf } = useT();
  const [servers, setServers] = React.useState<MCPServer[]>([]);
  const [agents, setAgents] = React.useState<Agent[]>([]);
  const [visibility, setVisibility] = React.useState<Record<number, string[]>>({});

  const [open, setOpen] = React.useState(false);
  const [editing, setEditing] = React.useState<MCPServer | null>(null); // null = add mode
  // 삭제 재확인(tasks/skills의 표준 상호작용과 맞춤: 삭제는 agent가 쓸 수 있는 도구 범위를 바로 바꾸므로 확인 필수)
  const [pendingDelete, setPendingDelete] = React.useState<MCPServer | null>(null);
  const [deleting, setDeleting] = React.useState(false);
  const [tab, setTab] = React.useState<"config" | "tools">("config");
  const [form, setForm] = React.useState<FormState>(emptyForm);
  // 프리셋이 가져온 Key 변수 이름 템플릿과 공식 도구 목록('프리셋에서 추가'일 때만 값이 있음).
  const [presetEnv, setPresetEnv] = React.useState("");
  const [presetTools, setPresetTools] = React.useState<string[]>([]);
  const [saving, setSaving] = React.useState(false);
  const [tools, setTools] = React.useState<MCPTool[]>([]);
  const [toolsLoading, setToolsLoading] = React.useState(false);
  const [refreshing, setRefreshing] = React.useState(false);

  const load = React.useCallback(() => {
    api
      .agents()
      .then(setAgents)
      .catch(() => {});
    api
      .mcpServers()
      .then((ss) => {
        setServers(ss);
        ss.forEach((s) =>
          api
            .resourceVisibility("mcp", s.id)
            .then((ids) => setVisibility((v) => ({ ...v, [s.id]: ids })))
            .catch(() => {}),
        );
      })
      .catch(() => {});
  }, []);
  React.useEffect(() => {
    load();
  }, [load]);

  function setF(patch: Partial<FormState>) {
    setForm((f) => ({ ...f, ...patch }));
  }

  function parseEnv(text: string): Record<string, string> {
    const out: Record<string, string> = {};
    for (const line of text.split("\n")) {
      const trimmed = line.trim();
      if (!trimmed) continue;
      const idx = trimmed.indexOf("=");
      if (idx > 0) {
        const key = trimmed.slice(0, idx).trim();
        if (key) out[key] = trimmed.slice(idx + 1).trim();
      }
    }
    return out;
  }
  function envToText(env: Record<string, string> | undefined): string {
    return Object.entries(env ?? {})
      .map(([k, v]) => `${k}=${v}`)
      .join("\n");
  }

  /** env 텍스트에서 특정 KEY의 값을 읽는다(Shodan 전용 패널용). */
  function envValue(envText: string, key: string): string {
    for (const line of envText.split("\n")) {
      const i = line.indexOf("=");
      if (i > 0 && line.slice(0, i).trim() === key) return line.slice(i + 1);
    }
    return "";
  }

  /** env 텍스트의 특정 KEY를 쓰거나 지운다(value가 빈 문자열 = 그 줄 삭제). 나머지 줄은 그대로 둔다. */
  function setEnvValue(envText: string, key: string, value: string): string {
    const lines = envText.split("\n").filter((l) => {
      const i = l.indexOf("=");
      return !(i > 0 && l.slice(0, i).trim() === key);
    });
    if (value.trim() !== "") lines.push(`${key}=${value}`);
    return lines.join("\n");
  }

  const [shodanTesting, setShodanTesting] = React.useState(false);
  const [shodanTestMsg, setShodanTestMsg] = React.useState<{ ok: boolean; text: string } | null>(null);

  // Shodan 연결 테스트: API 키가 있으면 /api-info로 플랜/크레딧을 확인하고, 비어 있으면 무료 InternetDB 연결을 탐지한다.
  async function testShodan() {
    setShodanTesting(true);
    setShodanTestMsg(null);
    try {
      const apiKeys = envValue(form.env, "SHODAN_API_KEYS")
        .split(/[\s,;]+/)
        .map((k) => k.trim())
        .filter(Boolean);
      const r = await api.testShodan({
        base_url: envValue(form.env, "SHODAN_BASE_URL").trim() || undefined,
        api_key: envValue(form.env, "SHODAN_API_KEY").trim() || undefined,
        api_keys: apiKeys.length ? apiKeys.join("\n") : undefined,
      });
      if (r.ok) {
        if (r.mode === "internetdb") {
          setShodanTestMsg({
            ok: true,
            text: tfNow("mcp.shodan.ok_internetdb", "연결 성공 · 무료 InternetDB 모드 (API 키 불필요)"),
          });
        } else {
          setShodanTestMsg({
            ok: true,
            text: tfNow("mcp.shodan.ok_api", "연결 성공 · 플랜 {plan} · 쿼리 크레딧 {credits}", {
              plan: r.plan || "unknown",
              credits: r.query_credits ?? "-",
            }),
          });
        }
      } else {
        setShodanTestMsg({ ok: false, text: r.error || tfNow("mcp.i011", "연결 실패") });
      }
    } catch (e) {
      setShodanTestMsg({ ok: false, text: (e as Error).message });
    } finally {
      setShodanTesting(false);
    }
  }

  function openAdd() {
    setEditing(null);
    setForm(emptyForm);
    setPresetEnv("");
    setPresetTools([]);
    setTools([]);
    setTab("config");
    setOpen(true);
  }

  function openPreset(p: MCPPreset) {
    setEditing(null);
    setForm({
      name: p.name,
      transport: p.transport,
      command: p.command ?? "",
      args: p.args ?? "",
      url: p.url ?? "",
      env: p.env ?? "",
      insecure: false,
    });
    // 이 프리셋이 선언한 Key 변수 이름과 공식 도구 목록을 기억해 폼 아래 안내에 표시한다.
    setPresetEnv(p.env ?? "");
    setPresetTools(p.tools ?? []);
    setTools([]);
    setTab("config");
    setOpen(true);
  }

  function openEdit(s: MCPServer) {
    setEditing(s);
    setForm({
      name: s.name,
      transport: s.transport,
      command: s.command ?? "",
      args: (s.args ?? []).join(" "),
      url: s.url ?? "",
      env: envToText(s.env),
      insecure: s.insecure ?? false,
    });
    setPresetEnv("");
    setPresetTools([]);
    setTab("config");
    setOpen(true);
    loadTools(s.id);
  }

  async function loadTools(id: number) {
    setToolsLoading(true);
    try {
      setTools(await api.mcpTools(id));
    } catch {
      setTools([]);
    } finally {
      setToolsLoading(false);
    }
  }

  async function saveForm() {
    if (!form.name.trim()) {
      toast.error(tfNow("mcp.i012", "이름을 입력하세요"));
      return;
    }
    if (form.transport === "stdio" && !form.command.trim()) {
      toast.error(tfNow("mcp.i013", "명령을 입력하세요"));
      return;
    }
    if (form.transport !== "stdio" && !form.url.trim()) {
      toast.error(tfNow("mcp.i014", "원격 URL을 입력하세요"));
      return;
    }
    setSaving(true);
    try {
      const base =
        form.transport !== "stdio"
          ? {
              transport: form.transport,
              url: form.url.trim(),
              command: "",
              args: [] as string[],
              env: parseEnv(form.env), // 원격 모드에서는 env가 곧 요청 헤더
              insecure: form.insecure,
            }
          : {
              transport: "stdio" as const,
              command: form.command.trim(),
              args: form.args.trim() ? form.args.trim().split(/\s+/) : [],
              env: parseEnv(form.env),
              insecure: false,
            };
      await api.saveMcpServer({
        ...(editing ? { id: editing.id } : {}),
        name: form.name.trim(),
        enabled: editing ? editing.enabled : true,
        ...base,
      });
      toast.success(editing ? tfNow("common.saved", "저장되었습니다") : tfNow("mcp.i015", "MCP 서버가 추가되었습니다"));
      if (!editing) setOpen(false);
      load();
    } catch (e) {
      toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message }));
    } finally {
      setSaving(false);
    }
  }

  async function refreshTools() {
    if (!editing) return;
    setRefreshing(true);
    try {
      const t = await api.refreshMcpServer(editing.id);
      setTools(t);
      toast.success(tfNow("mcp.i016", "도구 {length}개 발견", { length: t.length }));
      load();
    } catch (e) {
      toast.error(tfNow("mcp.i017", "새로고침 실패: {message}", { message: (e as Error).message }));
    } finally {
      setRefreshing(false);
    }
  }

  async function removeServer(s: MCPServer) {
    setDeleting(true);
    try {
      await api.deleteMcpServer(s.id);
      toast.success(tfNow("llm.i291", "삭제됨: {name}", { name: s.name }));
      setOpen(false);
      load();
      setPendingDelete(null);
    } catch (e) {
      toast.error(tfNow("chat.i029", "삭제 실패: {message}", { message: (e as Error).message }));
    } finally {
      setDeleting(false);
    }
  }

  async function toggleEnabled(s: MCPServer) {
    try {
      await api.saveMcpServer({ ...s, enabled: !s.enabled });
      load();
    } catch (e) {
      toast.error(tfNow("tasks.i328", "작업 실패: {message}", { message: (e as Error).message }));
    }
  }

  async function toggleVisibility(serverId: number, agentId: string, agentName: string) {
    const on = (visibility[serverId] ?? []).includes(agentId);
    try {
      await api.toggleVisibility(agentId, "mcp", serverId, !on);
      toast.success(
        tfNow("mcp.i018", "{on}「{agentname}」에 표시", {
          on: on ? tfNow("common.cancel", "취소") : tfNow("mcp.i019", "부여"),
          agentname: agentName,
        }),
      );
      load();
    } catch (e) {
      toast.error(tfNow("tasks.i328", "작업 실패: {message}", { message: (e as Error).message }));
    }
  }

  function renderForm() {
    return (
      <div className="grid gap-4 py-4">
        <div className="grid gap-2">
          <Label>{tfNow("mcp.i020", "전송 방식")}</Label>
          <div className="flex gap-2">
            <Button
              type="button"
              variant={form.transport === "stdio" ? "default" : "outline"}
              onClick={() => setF({ transport: "stdio" })}
            >
              {tfNow("mcp.i036", "stdio(로컬)")}
            </Button>
            <Button
              type="button"
              variant={form.transport === "http" ? "default" : "outline"}
              onClick={() => setF({ transport: "http" })}
            >
              {tfNow("mcp.i037", "http(원격)")}
            </Button>
            <Button
              type="button"
              variant={form.transport === "sse" ? "default" : "outline"}
              onClick={() => setF({ transport: "sse" })}
            >
              {tfNow("mcp.i038", "sse(구버전)")}
            </Button>
          </div>
        </div>
        <div className="grid gap-2">
          <Label htmlFor="m-name">{tfNow("tasks.table.name", "이름")}</Label>
          <Input
            id="m-name"
            placeholder="filesystem"
            value={form.name}
            onChange={(e) => setF({ name: e.target.value })}
          />
        </div>
        {form.transport === "stdio" ? (
          <>
            <div className="grid gap-2">
              <Label htmlFor="m-cmd">{tfNow("mcp.i021", "명령")}</Label>
              <Input
                id="m-cmd"
                className="font-mono"
                placeholder="npx"
                value={form.command}
                onChange={(e) => setF({ command: e.target.value })}
              />
            </div>
            <div className="grid gap-2">
              <Label htmlFor="m-args">{tfNow("mcp.i022", "인수(공백 구분)")}</Label>
              <Input
                id="m-args"
                className="font-mono"
                placeholder="-y @modelcontextprotocol/server-filesystem /data"
                value={form.args}
                onChange={(e) => setF({ args: e.target.value })}
              />
            </div>
          </>
        ) : (
          <div className="grid gap-2">
            <Label htmlFor="m-url">{tfNow("mcp.i023", "원격 URL")}</Label>
            <Input
              id="m-url"
              className="font-mono"
              placeholder="https://mcp.example.com/mcp"
              value={form.url}
              onChange={(e) => setF({ url: e.target.value })}
            />
            <label className="flex items-center gap-2 text-sm">
              <Checkbox checked={form.insecure} onCheckedChange={(v) => setF({ insecure: v === true })} />
              {tfNow("mcp.i039", "TLS 인증서 확인 건너뛰기(자체 서명 인증서)")}
            </label>
          </div>
        )}
        {/* Shodan 전용 설정 패널: API 키(선택 — 비우면 무료 InternetDB 모드) + Base URL(선택).
            단일 사실 출처는 여전히 form.env다. 여기서는 env의 해당 KEY를 바꾸며 고급 편집기도 그대로 쓸 수 있다. */}
        {form.transport === "stdio" && form.name === "shodan" && (
          <div className="grid gap-3 rounded-md border bg-muted/30 p-3">
            <div className="grid gap-1.5">
              <Label htmlFor="m-shodan-key">
                {tfNow("mcp.shodan.api_key", "Shodan API Key (선택 — 비워 두면 무료 InternetDB 모드)")}
              </Label>
              <Input
                id="m-shodan-key"
                type="password"
                className="font-mono text-sm"
                placeholder={tfNow("mcp.shodan.api_key_placeholder", "비워 두면 키 없이 IP 조회(InternetDB)만 사용")}
                value={envValue(form.env, "SHODAN_API_KEY")}
                onChange={(e) => setF({ env: setEnvValue(form.env, "SHODAN_API_KEY", e.target.value) })}
              />
              <span className="text-muted-foreground text-xs">
                {tfNow("mcp.shodan.api_key_hint", "무료 InternetDB는 IP별 포트/호스트명/CPE/CVE를 조회합니다. DSL 검색(shodan_search)과 도메인 서브도메인 조회(shodan_dns_domain)에는 API 키가 필요합니다.")}
              </span>
            </div>
            <div className="grid gap-1.5">
              <Label htmlFor="m-shodan-base">{tfNow("mcp.shodan.base_url", "엔드포인트 URL (선택, 비우면 공식 api.shodan.io)")}</Label>
              <Input
                id="m-shodan-base"
                className="font-mono text-sm"
                placeholder="https://api.shodan.io"
                value={envValue(form.env, "SHODAN_BASE_URL")}
                onChange={(e) => setF({ env: setEnvValue(form.env, "SHODAN_BASE_URL", e.target.value) })}
              />
            </div>
            <div className="flex items-center gap-3">
              <Button type="button" variant="outline" onClick={() => void testShodan()} disabled={shodanTesting}>
                {shodanTesting ? tfNow("mcp.i026", "테스트 중…") : tfNow("mcp.i027", "연결 테스트")}
              </Button>
              {shodanTestMsg && (
                <span className={shodanTestMsg.ok ? "text-success text-xs" : "text-destructive text-xs"}>
                  {shodanTestMsg.text}
                </span>
              )}
            </div>
          </div>
        )}
        <div className="grid gap-2">
          <Label htmlFor="m-env">
            {form.transport !== "stdio"
              ? tfNow("mcp.i028", "요청 헤더(한 줄에 KEY=VALUE, 예: Authorization=Bearer xxx)")
              : tfNow("mcp.i029", "환경 변수(한 줄에 KEY=VALUE)")}
          </Label>
          <Textarea
            id="m-env"
            className="font-mono"
            placeholder={form.transport !== "stdio" ? "Authorization=Bearer xxxx" : "API_KEY=xxxx\nFOO=bar"}
            value={form.env}
            onChange={(e) => setF({ env: e.target.value })}
          />
          {presetEnv ? (
            <p className="text-muted-foreground text-xs">
              {tfNow("mcp.i042", "프리셋 템플릿 \"")}<code className="font-mono">{presetEnv.trim()}</code>
              {tfNow("mcp.i043", "” 값이면 충분하며 불필요한 변수 행은 삭제할 수 있습니다.")}
            </p>
          ) : null}
          {presetTools.length > 0 ? (
            <p className="text-muted-foreground text-xs leading-relaxed">
              {tfNow("mcp.i044", "공식 도구(연결 후 실제 조사 결과에 따라 다름):")}
              <span className="font-mono">{presetTools.join("、")}</span>
            </p>
          ) : null}
        </div>
      </div>
    );
  }

  function renderTools() {
    return (
      <div className="flex flex-col gap-3 py-4">
        <div className="flex items-center justify-between">
          <span className="text-muted-foreground text-sm">{tf("mcp.toolsN", "{n}개 도구", { n: tools.length })}</span>
          <Button size="sm" variant="outline" disabled={refreshing} onClick={refreshTools}>
            <RefreshCwIcon className={refreshing ? "animate-spin" : ""} /> {tfNow("common.refresh", "새로 고침")}
          </Button>
        </div>
        {toolsLoading ? (
          <p className="text-muted-foreground text-sm">{tfNow("common.loading", "불러오는 중…")}</p>
        ) : tools.length === 0 ? (
          <p className="text-muted-foreground text-sm">{tfNow("mcp.i030", "아직 발견된 도구가 없습니다. 새로고침을 클릭해 다시 가져오세요.")}</p>
        ) : (
          <div className="flex flex-col divide-y">
            {tools.map((t) => (
              <div key={t.name} className="py-2.5">
                <code className="font-mono text-sm">{t.name}</code>
                {t.description && (
                  <p className="mt-0.5 text-muted-foreground text-xs leading-relaxed">{t.description}</p>
                )}
              </div>
            ))}
          </div>
        )}
      </div>
    );
  }

  return (
    <div className="flex flex-1 flex-col gap-4 md:gap-6">
      <div className="rounded-xl bg-card px-5 py-4 ring-1 ring-foreground/10 shadow-xs">
        <h1 className="font-semibold text-xl tracking-tight">MCP</h1>
        <p className="text-muted-foreground text-sm">{t("mcp.subtitle")}</p>
      </div>

      <div className="flex flex-col gap-2">
        <div className="flex items-baseline gap-2">
          <h2 className="font-medium text-sm">{t("mcp.presets")}</h2>
          <span className="text-muted-foreground text-xs">
            {tfNow("mcp.i034", "클릭하면 구성이 채워짐 — 확인 후 저장(요건은 각 프리셋 설명 참조)")}
          </span>
        </div>
        <div className="grid grid-cols-1 gap-2 sm:grid-cols-2 lg:grid-cols-4">
          {mcpPresets.map((p) => (
            <button
              key={p.name}
              type="button"
              onClick={() => openPreset(p)}
              className="flex flex-col items-start gap-1 rounded-lg border bg-card p-3 text-left transition hover:border-primary/60 hover:shadow-sm"
            >
              <span className="flex items-center gap-2 font-medium text-sm">
                <ServerIcon className="size-4 text-muted-foreground" /> {tf(`mcp.preset.${p.name}.title`, p.title)}
              </span>
              <span className="line-clamp-2 text-muted-foreground text-xs leading-relaxed">
                {tf(`mcp.preset.${p.name}.desc`, p.description)}
              </span>
              {p.requires ? (
                <span className="text-[11px] text-muted-foreground/80">
                  {tf(`mcp.preset.${p.name}.requires`, p.requires)}
                </span>
              ) : null}
              {p.tools?.length ? (
                <span className="text-[11px] text-muted-foreground/80">{tfNow("mcp.i045", "공식 도구")} {p.tools.length} {tfNow("tasks.i716", "개")}</span>
              ) : null}
            </button>
          ))}
        </div>
      </div>

      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
        <button
          type="button"
          onClick={openAdd}
          className="flex min-h-[116px] flex-col items-center justify-center gap-2 rounded-xl border border-foreground/70 border-dashed text-foreground/70 transition hover:bg-muted/60 hover:shadow-sm"
        >
          <PlusIcon className="size-6" />
          <span className="text-sm">{t("mcp.add")}</span>
        </button>

        {servers.map((s) => (
          <Card
            key={s.id}
            onClick={() => openEdit(s)}
            className="cursor-pointer gap-3 transition hover:border-primary/60 hover:shadow-sm"
          >
            <CardHeader>
              <div className="flex items-center gap-2">
                <ServerIcon className="size-4 shrink-0 text-muted-foreground" />
                <CardTitle className="truncate text-base">{s.name}</CardTitle>
                <Badge variant="outline" className="uppercase">
                  {s.transport}
                </Badge>
                <McpHealthBadge server={s} />
                <div className="ml-auto flex items-center gap-2" onClick={(e) => e.stopPropagation()}>
                  <Switch
                    checked={s.enabled}
                    onCheckedChange={() => toggleEnabled(s)}
                    aria-label={tfNow("icept.i020", "활성")}
                  />
                  <Button
                    size="icon"
                    variant="outline"
                    aria-label={tfNow("common.delete", "삭제")}
                    onClick={() => setPendingDelete(s)}
                  >
                    <Trash2Icon className="text-destructive" />
                  </Button>
                </div>
              </div>
            </CardHeader>
            <CardContent className="grid gap-3">
              <p className="text-muted-foreground flex flex-wrap items-center gap-2 text-sm">
                {mcpToolCount(s) > 0
                  ? tf("mcp.toolsN", "{n}개 도구", { n: mcpToolCount(s) })
                  : tf("mcp.noTools", "도구 미발견")}
                {s.tools_changed ? (
                  <Badge
                    variant="outline"
                    className="border-amber-500/50 text-amber-600"
                    title={s.tools_hash_at || tfNow("mcp.i031", "도구 설명이 지난번 발견과 다릅니다")}
                  >
                    {tfNow("mcp.i046", "설명이 변경됨")}
                  </Badge>
                ) : null}
                {(s.tools_suspicious ?? 0) > 0 ? (
                  <Badge
                    variant="destructive"
                    title={tfNow("mcp.i032", "도구 설명이 프롬프트 인젝션 문구와 일치; 경고만 하며 자동 비활성화하지 않습니다")}
                  >
                    {tfNow("mcp.i047", "주입 의심")} {s.tools_suspicious}
                  </Badge>
                ) : null}
              </p>
              {s.enabled && s.last_ok === false && s.last_error ? (
                <p className="text-destructive line-clamp-2 text-xs break-all" title={s.last_error}>
                  {s.last_error}
                </p>
              ) : null}
              <div className="grid gap-2" onClick={(e) => e.stopPropagation()}>
                <span className="text-muted-foreground text-xs">{t("mcp.visibility")}</span>
                <div className="flex flex-wrap gap-x-4 gap-y-2">
                  {agents.map((a) => (
                    <label key={a.key} className="flex items-center gap-2 text-sm">
                      <Checkbox
                        checked={(visibility[s.id] ?? []).includes(a.id)}
                        onCheckedChange={() => toggleVisibility(s.id, a.id, a.name)}
                      />
                      {a.name}
                    </label>
                  ))}
                </div>
              </div>
            </CardContent>
          </Card>
        ))}
      </div>

      <Sheet open={open} onOpenChange={setOpen}>
        <SheetContent side="right" className="w-full data-[side=right]:sm:max-w-lg">
          <SheetHeader>
            <SheetTitle>{editing ? editing.name : t("mcp.addServer")}</SheetTitle>
            <SheetDescription>
              {tfNow("mcp.i035", "stdio(로컬 프로세스) 또는 http(원격 Streamable HTTP)")}
            </SheetDescription>
          </SheetHeader>

          {editing ? (
            <Tabs
              value={tab}
              onValueChange={(v) => setTab(v as "config" | "tools")}
              className="flex min-h-0 flex-1 flex-col px-4"
            >
              <TabsList>
                <TabsTrigger value="config">{tfNow("mcp.i033", "구성")}</TabsTrigger>
                <TabsTrigger value="tools">{tfNow("mcp.i048", "도구 목록")}{tools.length ? `（${tools.length}）` : ""}</TabsTrigger>
              </TabsList>
              <TabsContent value="config" className="min-h-0 flex-1 overflow-y-auto">
                {renderForm()}
                <div className="flex gap-2 pt-2 pb-6">
                  <Button onClick={saveForm} disabled={saving}>
                    {tfNow("common.save", "저장")}
                  </Button>
                </div>
              </TabsContent>
              <TabsContent value="tools" className="min-h-0 flex-1 overflow-y-auto">
                {renderTools()}
              </TabsContent>
            </Tabs>
          ) : (
            <div className="flex min-h-0 flex-1 flex-col overflow-y-auto px-4">
              {renderForm()}
              <div className="pt-2 pb-6">
                <Button onClick={saveForm} disabled={saving}>
                  <PlusIcon /> {tfNow("ntf.i102", "추가")}
                </Button>
              </div>
            </div>
          )}
        </SheetContent>
      </Sheet>

      {/* ── 삭제 재확인 ── */}
      <AlertDialog
        open={!!pendingDelete}
        onOpenChange={(o) => {
          if (!o) setPendingDelete(null);
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{tfNow("mcp.i049", "MCP 서버 삭제\"")}{pendingDelete?.name}」？</AlertDialogTitle>
            <AlertDialogDescription>
              {tfNow("mcp.i050", "서버 및 모든 도구 검색 결과가 제거됩니다. 해당 도구를 참조한 에이전트는 해당 도구를 즉시 잃게 됩니다. 이 작업은 취소할 수 없습니다.")}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deleting}>{tfNow("common.cancel", "취소")}</AlertDialogCancel>
            <AlertDialogAction
              disabled={deleting}
              onClick={(e) => {
                e.preventDefault();
                if (pendingDelete) void removeServer(pendingDelete);
              }}
            >
              {deleting ? tfNow("common.deleting", "삭제 중…") : tfNow("common.delete", "삭제")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
