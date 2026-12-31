import { tfNow } from "@/lib/i18n/now";
// 채널 필드 표와 설정값 해석 도구.
//
// 페이지와 나눈 이유는 이것이 뷰가 아니라 **데이터**이기 때문이다. 채널마다 어떤 필드가 있고
// 각각 어떤 컨트롤을 써야 하는지, 그리고 폼 텍스트와 설정값(JSON)의 양방향 변환을 기술한다.
// 별도 파일로 두면 채널을 추가할 때 여기만 고치면 되고 페이지 자체는 바꿀 필요가 없다.
// 채널 유형의 표시 이름과 소개. 문구에만 영향을 주므로 프런트엔드에 두며 백엔드는 알 필요가 없다.
export const KIND_LABEL: Record<string, string> = {
  slack: tfNow("ntf.i001", "Slack"),
  discord: tfNow("ntf.i002", "Discord"),
  teams: tfNow("ntf.i003", "Microsoft Teams"),
  webhook: tfNow("ntf.i004", "범용 Webhook"),
  telegram: "Telegram",
  email: tfNow("ntf.i005", "이메일"),
};

// 채널별 설정 필드 정의.
//
// 백엔드가 schema를 내려주게 하지 않고 일부러 프런트엔드 필드 표를 둔다. 백엔드는
// Validate(필수/형식)만 맡고 UI에는 레이아웃과 컨트롤 유형이 필요하므로 둘의 관심사가 다르다.
// 유일한 결합점은 secret_keys다. 어떤 필드를 비밀번호 입력란으로 렌더링할지는 백엔드가 알려 준다.
// 어떤 값이 자격 증명인지는 채널 구현만 알기 때문이다(Slack/Discord/Teams는 Webhook 전체가 자격 증명이다).
// 조용히 잘못되지는 않는다(아래 hasFields가 안내한다).
export type FieldKind = "text" | "password" | "number" | "select" | "textarea" | "switch" | "kv" | "list";
export interface FieldDef {
  key: string;
  label: string;
  kind: FieldKind;
  placeholder?: string;
  help?: string;
  options?: { value: string; label: string }[];
}
export const CHANNEL_FIELDS: Record<string, FieldDef[]> = {
  slack: [
    {
      key: "webhook",
      label: tfNow("ntf.i006", "Webhook 주소"),
      kind: "text",
      placeholder: "https://hooks.slack.com/services/T.../B.../...",
    },
    {
      key: "username",
      label: tfNow("ntf.slack.username", "표시 이름 (선택)"),
      kind: "text",
      placeholder: "Artex Strike",
    },
    {
      key: "channel",
      label: tfNow("ntf.slack.channel", "채널 덮어쓰기 (선택, 예: #security-alerts)"),
      kind: "text",
      placeholder: "#security-alerts",
    },
  ],
  discord: [
    {
      key: "webhook",
      label: tfNow("ntf.i006", "Webhook 주소"),
      kind: "text",
      placeholder: "https://discord.com/api/webhooks/...",
    },
    {
      key: "username",
      label: tfNow("ntf.discord.username", "표시 이름 (선택)"),
      kind: "text",
      placeholder: "Artex Strike",
    },
  ],
  teams: [
    {
      key: "webhook",
      label: tfNow("ntf.i006", "Webhook 주소"),
      kind: "text",
      placeholder: "https://prod-00.westus.logic.azure.com/workflows/...",
      help: tfNow("ntf.teams.help", "Teams Workflows(Power Automate) 또는 Incoming Webhook URL을 입력하세요."),
    },
  ],
  webhook: [
    {
      key: "url",
      label: tfNow("ntf.i011", "대상 URL"),
      kind: "text",
      placeholder: "https://your-endpoint.example.com/hook",
    },
    {
      key: "method",
      label: tfNow("ntf.i012", "요청 메서드"),
      kind: "select",
      options: [
        { value: "POST", label: tfNow("ntf.i013", "POST(본문 포함)") },
        { value: "PUT", label: tfNow("ntf.i014", "PUT(본문 포함)") },
        { value: "PATCH", label: tfNow("ntf.i015", "PATCH(본문 포함)") },
        { value: "GET", label: tfNow("ntf.i016", "GET(본문 없음)") },
      ],
    },
    {
      key: "headers",
      label: tfNow("ntf.i017", "커스텀 요청 헤더"),
      kind: "kv",
      help: tfNow("ntf.i018", "한 줄에 KEY=VALUE, 예: Authorization=Bearer xxx"),
    },
    {
      key: "body_template",
      label: tfNow("ntf.i019", "본문 템플릿"),
      kind: "textarea",
      help:
        tfNow("ntf.i020", "비우면 내장 기본 템플릿 사용. 변수: {{.Title}} {{.Batch}} {{.Count}} {{.HomeURL}} {{.SentAt}},") +
        tfNow(
          "ntf.i021",
          "및 range .Items 아래의 .Name/.VulnClass/.Severity/.Summary/.Assets/.DetailURL/.StatusLabel.",
        ) +
        tfNow("ntf.i022", "문자열은 {{.Xxx}} 대신 {{json .Xxx}}를 사용하세요. 제목의 따옴표가 JSON을 깨뜨립니다."),
    },
  ],
  telegram: [
    { key: "bot_token", label: "Bot Token", kind: "password", placeholder: "123456:ABC-DEF..." },
    { key: "chat_id", label: "Chat ID", kind: "text", placeholder: "-1001234567890" },
    {
      key: "base_url",
      label: tfNow("ntf.i023", "API 주소"),
      kind: "text",
      placeholder: "https://api.telegram.org",
      help: tfNow("ntf.i024", "비우면 공식 주소; 자체 Bot API 리버스 프록시 사용 시 입력"),
    },
  ],
  email: [
    { key: "host", label: tfNow("ntf.i025", "SMTP 서버"), kind: "text", placeholder: "smtp.example.com" },
    {
      key: "port",
      label: tfNow("assets.i020", "포트"),
      kind: "number",
      placeholder: "587",
      help: tfNow("ntf.i026", "587은 STARTTLS; 465는 「암묵적 TLS」를 켜세요"),
    },
    { key: "username", label: tfNow("ntf.i027", "계정"), kind: "text" },
    { key: "password", label: tfNow("ntf.i028", "비밀번호 / 인증 코드"), kind: "password" },
    { key: "from", label: tfNow("ntf.i029", "보낸 사람"), kind: "text", placeholder: "artex-strike@example.com" },
    { key: "to", label: tfNow("ntf.i030", "받는 사람"), kind: "list", help: tfNow("ntf.i031", "여러 주소는 쉼표로 구분") },
    {
      key: "tls",
      label: tfNow("ntf.i032", "암묵적 TLS"),
      kind: "switch",
      help: tfNow("ntf.i033", "465 포트는 켜기; 587은 끄기(자동 STARTTLS)"),
    },
  ],
};

export const SEVERITY_OPTIONS = [
  { value: "", label: tfNow("ntf.i034", "전체") },
  { value: "low", label: tfNow("ntf.i035", "낮음 이상") },
  { value: "medium", label: tfNow("ntf.i036", "중간 이상") },
  { value: "high", label: tfNow("ntf.i037", "높음 이상") },
  { value: "critical", label: tfNow("ntf.i038", "치명만") },
];

export type ChannelForm = {
  name: string;
  kind: string;
  mode: "realtime" | "digest";
  enabled: boolean;
  ratePerMin: string;
  config: Record<string, unknown>;
  minSeverity: string;
  includeText: string;
  excludeText: string;
  taskIDsText: string;
  assetIDsText: string;
  onStatusChange: boolean;
};

export const emptyForm = (kind: string): ChannelForm => ({
  name: "",
  kind,
  mode: "realtime",
  enabled: true,
  ratePerMin: "",
  config: {},
  minSeverity: "",
  includeText: "",
  excludeText: "",
  taskIDsText: "",
  assetIDsText: "",
  onStatusChange: false,
});

// parseKV는 '한 줄에 KEY=VALUE' 텍스트 영역을 해석한다.
export function parseKV(text: string): Record<string, string> {
  const out: Record<string, string> = {};
  for (const line of text.split("\n")) {
    const t = line.trim();
    if (!t) continue;
    const i = t.indexOf("=");
    if (i > 0) out[t.slice(0, i).trim()] = t.slice(i + 1).trim();
  }
  return out;
}
// parseIDs는 쉼표/공백으로 구분된 id 목록을 해석한다.
export function parseIDs(text: string): number[] {
  return text
    .split(/[\s,，]+/)
    .map((s) => s.trim())
    .filter(Boolean)
    .map((s) => Number(s))
    .filter((n) => Number.isFinite(n) && n > 0);
}
// parseKeywords는 줄/쉼표로 구분된 키워드 목록을 해석한다(취약점 유형 이름에 공백이 있을 수 있어 줄이나 쉼표로 나눈다).
export function parseKeywords(text: string): string[] {
  return text
    .split(/[\n,，]+/)
    .map((s) => s.trim())
    .filter(Boolean);
}
