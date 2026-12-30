// LLM 설정 페이지의 공용 상수와 센티널 변환(page.tsx와 profile-sheet.tsx가 공유).
// 사고 스위치(thinking.type)와 사고 강도(reasoning_effort)는 【서로 독립된】 두 필드이며
// 각각 따로 설정한다. 어떤 인터페이스는 thinking 필드 없이 강도 매개변수만으로 사고를 활성화하므로 분리해야 한다.
// DB의 빈 문자열 = 이 필드를 【보내지 않음】. Radix Select는 빈 value를 받지 않으므로 UI는 "none"
// 센티널로 보내지 않음을 나타내고, 저장하고 읽을 때 ""와 서로 변환한다(NONE / fromStore / toStore).
import { EFFORT_VALUES, fromStore, NONE, toStore } from "@/lib/effort";
import { tfNow } from "@/lib/i18n/now";

export { EFFORT_VALUES, fromStore, NONE, toStore };

// 설정 페이지의 단계 문구: 「보내지 않음」 = 이 설정 자체가 reasoning_effort 필드를 보내지 않음.
export const EFFORT_LEVELS: { value: string; label: string }[] = [
  { value: NONE, label: tfNow("llm.i244", "전송 안 함(기본)") },
  ...EFFORT_VALUES.map((v) => ({ value: v, label: v })),
];

export const THINKING_TYPES: { value: string; label: string }[] = [
  { value: NONE, label: tfNow("llm.i244", "전송 안 함(기본)") },
  { value: "disabled", label: tfNow("common.off", "꺼짐") },
  { value: "enabled", label: tfNow("common.on", "켜짐") },
];

// 출력 상한에 사용할 요청 필드 이름(openai 형식에서만 의미가 있음). NONE ↔ ""는 같은 센티널 변환을 거친다.
export const MAX_TOKENS_FIELDS: { value: string; label: string }[] = [
  { value: NONE, label: tfNow("llm.i245", "max_tokens(기본)") },
  { value: "max_completion_tokens", label: "max_completion_tokens" },
];

// 다른 두 형식은 필드 이름이 각각 고정되어 있어 이 옵션이 의미가 없으므로, 설명 문구에서 바로 분명히 밝힌다.
export const MAX_TOKENS_FIELD_HINTS: Record<string, string> = {
  openai: tfNow(
    "llm.i246",
    "상한을 어떤 키로 보낼지. max_tokens가 기본이고 대부분의 호환 게이트웨이는 이것만 인식; OpenAI 공식 추론 모델(o 시리즈 / GPT-5)은 반대로 max_completion_tokens만 인식해 max_tokens 수신 시 unsupported_parameter 오류.",
  ),
  anthropic: tfNow("llm.i247", "openai 형식만 선택 가능. Anthropic 필드명은 max_tokens 고정."),
  "openai-responses": tfNow("llm.i248", "openai 형식만 선택 가능. Responses API 필드명은 max_output_tokens 고정."),
};

export const CUSTOM_UA = "custom";

// LLM 요청 UA의 자주 쓰는 템플릿. 템플릿을 고르면 전체 UA를 입력란에 채울 뿐이며, 이후에도 직접 고칠 수 있다.
// 브라우저 UA와 프로그래밍 도구(CLI/IDE) UA는 특징이 완전히 다르다. 후자는 흔히
// `도구명/버전 (플랫폼; 아키텍처) 터미널` 또는 `도구명/버전 sdk/... runtime/...` 형태를 쓰며,
// 클라이언트 유형별로 통과시키는 게이트웨이 중에는 이 접두사만 인정하는 곳이 많다. 템플릿의 버전 번호/터미널 정보는 직접 바꿀 수 있다.
export const UA_TOOL_PRESETS: { value: string; label: string; ua: string }[] = [
  { value: "claude-code", label: "Claude Code · CLI", ua: "claude-cli/2.1.63 (external, cli)" },
  {
    value: "codex-mac",
    label: "Codex CLI · macOS",
    ua: "codex_cli_rs/0.144.6 (Mac OS 15.6.1; arm64) ghostty/1.3.0",
  },
  {
    value: "codex-win",
    label: "Codex CLI · Windows",
    ua: "codex_cli_rs/0.144.6 (Windows 11 24H2; x86_64) vscode/1.105.1",
  },
  {
    value: "gemini-cli",
    label: "Gemini CLI",
    ua: "GeminiCLI/0.46.0/gemini-3-pro-preview (linux; x64; cli)",
  },
  {
    value: "opencode",
    label: "OpenCode",
    ua: "opencode/1.18.29 ai-sdk/openai-compatible/2.0.41 ai-sdk/provider-utils/4.0.23 runtime/bun/1.3.15",
  },
  { value: "zed", label: "Zed · AI", ua: "Zed/0.219.4+stable.119.0 (macos; aarch64)" },
  {
    value: "copilot-cli",
    label: "GitHub Copilot CLI",
    ua: "copilot/1.0.25 (client/sdk win32 v22.19.0) term/unknown",
  },
  {
    value: "copilot-vscode",
    label: "GitHub Copilot Chat · VS Code",
    ua: "GitHubCopilotChat/0.37.2026011603",
  },
  {
    value: "roo-code",
    label: "Roo Code",
    ua: "roo-code/3.45.0 (darwin 25.2.0; arm64) node/22.21.1",
  },
  {
    value: "kilo-code",
    label: "Kilo Code",
    ua: "kilo-code/5.1.0 (darwin 25.2.0; arm64) node/22.21.1",
  },
];

export const UA_BROWSER_PRESETS: { value: string; label: string; ua: string }[] = [
  {
    value: "chrome-win",
    label: "Chrome · Windows",
    ua: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
  },
  {
    value: "chrome-mac",
    label: "Chrome · macOS",
    ua: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
  },
  {
    value: "chrome-android",
    label: "Chrome · Android",
    ua: "Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36",
  },
  {
    value: "safari-mac",
    label: "Safari · macOS",
    ua: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.6 Safari/605.1.15",
  },
  {
    value: "safari-iphone",
    label: "Safari · iPhone",
    ua: "Mozilla/5.0 (iPhone; CPU iPhone OS 17_6 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.6 Mobile/15E148 Safari/604.1",
  },
  {
    value: "edge-win",
    label: "Edge · Windows",
    ua: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0",
  },
  {
    value: "firefox-win",
    label: "Firefox · Windows",
    ua: "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:132.0) Gecko/20100101 Firefox/132.0",
  },
];

// 첫 항목 ua="" = 재정의하지 않고 SDK/Go 기본값(Go-http-client/1.1)을 유지한다.
export const UA_PRESETS = [
  { value: NONE, label: tfNow("llm.i136", "재정의 안 함(기본 Go UA)"), ua: "" },
  ...UA_TOOL_PRESETS,
  ...UA_BROWSER_PRESETS,
];

// 연결 테스트 / 저장 후 실측의 원본 오류 → 읽기 쉬운 말. 주요 분류는 백엔드 /llm/check가 이미 했고,
// 여기서는 testLLM(실제 추론)의 원본 오류 텍스트를 폴백으로 처리한다.
export function humanizeTestError(msg: string): string {
  const m = msg || "";
  if (/\b401\b|\b403\b|invalid.*key|unauthorized/i.test(m))
    return tfNow("llm.i249", "키 무효 또는 권한 부족: 키가 완전한지, 이 플랫폼 소속인지, 계정에 잔액이 있는지 확인.");
  if (/\b402\b|余额|欠费|quota|insufficient/i.test(m))
    return tfNow("llm.i250", "잔액 부족: 벤더 콘솔에서 충전하거나 무료 채널로 전환.");
  if (/\b429\b|rate.?limit/i.test(m)) return tfNow("llm.i251", "속도 제한: 키는 유효하나 요청이 빠르거나 쿼터 제한 — 잠시 후 재시도.");
  if (/\b404\b|\b405\b|not found/i.test(m))
    return tfNow(
      "llm.i252",
      "엔드포인트 경로 또는 프로토콜 불일치: Base URL(보통 /v1로 끝남)과 벤더 프로토콜 확인 — Anthropic 프로토콜 게이트웨이는 해당 프리셋 선택.",
    );
  if (/timeout|deadline|refused|dns|no such host|connect/i.test(m))
    return tfNow("llm.i253", "네트워크 불통: 프록시 설정과 로컬 외부 통신 확인; 도메인 철자도 확인.");
  if (/model/i.test(m) && /not.*(exist|found)|invalid.*model/i.test(m))
    return tfNow("llm.i254", "모델명이 없음: 이전 단계에서 목록 선택 또는 벤더 문서의 모델 ID 확인.");
  return m || tfNow("llm.i255", "알 수 없는 오류.");
}

// 연결성 분류 결과 → 카드 배지 / 저장 경고의 통일된 문구.
export const CHECK_CLASS_LABELS: Record<string, string> = {
  ok: tfNow("llm.i256", "연결 정상"),
  key_invalid: tfNow("llm.i257", "키 무효 또는 권한 부족"),
  path_or_format: tfNow("llm.i258", "엔드포인트 경로 또는 프로토콜 불일치"),
  network: tfNow("llm.i259", "네트워크 불통"),
  server_error: tfNow("llm.i260", "벤더 서버 오류"),
  empty_list: tfNow("llm.i261", "게이트웨이가 모델 목록을 공개하지 않음(모델명 직접 입력 가능)"),
  missing_key: tfNow("llm.i262", "API 키 미입력"),
  unknown: tfNow("llm.i263", "알 수 없는 오류"),
};
