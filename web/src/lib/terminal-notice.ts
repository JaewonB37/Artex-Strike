

// 공개판에는 i18n tr 체계가 없어 한국어 문구를 그대로 통과시킨다.
const tr = (s: string): string => s;
// agent.terminalreason이 활동 detail에 쓴 중단/오류 Markdown을 해석한다(기존 데이터와 새 데이터 공통).
// 저장 형식은 바꾸지 않는다. 해석에 실패한 필드는 모두 raw 원문에 남겨 Markdown으로 렌더링한다.

export type TerminalNoticeKind = "interrupted" | "budget" | "no-summary" | "error" | "unknown";
export type TerminalStage = "streaming" | "tools" | "general";

export interface TerminalNotice {
  kind: TerminalNoticeKind;
  raw: string;
  summary: string;
  stage?: TerminalStage;
  turns?: number;
  duration?: string;
  reasonShort?: string;
  abortCode?: string;
  abortReason?: string;
  terminalState?: string;
  terminalHint?: string;
  errorText?: string;
  verdict?: string;
  partialOutput?: string;
  tokens?: { input: number; output: number; cacheRead: number; cacheWrite: number };
  toolInFlight?: { name: string; duration?: string; returned?: boolean; input?: string };
  lastTool?: { name: string; duration?: string; returned?: boolean };
  noToolCalls?: boolean;
  extraFields: { label: string; value: string }[];
  hasDetails: boolean;
}

const RE_INTERRUPTED_SUMMARY =
  /^(?:（运行被中断：|\(실행 중단: )(.*?)(?:；停在|; 멈춘 곳: )(.*?)(?:(?:，已运行|, 실행 시간)\s*([\s\S]*?))?(?:，未完成）|, 미완료\))$/;
const RE_BUDGET_SUMMARY = /^(?:（达到运行预算上限|\(실행 예산 상한)\(([^)]*)\)/;
const RE_NOSUMMARY_SUMMARY = /^(?:（无文字总结，终态|\(텍스트 요약 없음, 종료 상태) ([^：:]+)[：:]\s*([\s\S]*)[）)]$/;
const RE_BULLET = /^- \*\*(.+?)\*\*(.*)$/;

// Go(agent/terminalreason.go)는 한국어 라벨을 쓰고, 기존 DB 기록에는 중국어 라벨이 남아 있다.
// 두 표기를 모두 받아 중국어 라벨로 정규화한 뒤 아래 분기에서 처리한다.
const FIELD_LABELS: Record<string, string> = {
  "终态": "종료 상태",
  "中断原因": "중단 원인",
  "底层错误": "하위 오류",
  "判定": "판정",
  "取消前已生成的部分输出": "취소 전 생성된 일부 출력",
  "已执行": "실행됨",
  "本次运行耗时": "이번 실행 소요 시간",
  "累计 token": "누적 token",
  "工具调用": "도구 호출",
  "中断时正在执行的工具": "중단 시 실행 중이던 도구",
  "中断前最后一个工具": "중단 전 마지막 도구",
};
const CANONICAL_LABEL = new Map(Object.entries(FIELD_LABELS).map(([zh, ko]) => [ko, zh]));
const KNOWN_FIELD_PREFIXES = Object.entries(FIELD_LABELS).flatMap(([zh, ko]) => [`- **${zh}**`, `- **${ko}**`]);

function isKnownFieldLine(line: string): boolean {
  const trimmed = line.trimStart();
  return KNOWN_FIELD_PREFIXES.some((prefix) => trimmed.startsWith(prefix));
}

function stageFromText(stage: string): TerminalStage {
  if (stage.includes("模型输出") || stage.includes("모델 출력")) return "streaming";
  if (stage.includes("工具执行") || stage.includes("도구 실행")) return "tools";
  return "general";
}

function parseProgress(progress: string | undefined): { turns?: number; duration?: string } {
  if (!progress) return {};
  const m = progress.match(/^(\d+)\s*(?:轮|턴)(?:\s*\/\s*(.+))?$/);
  if (m) return { turns: Number(m[1]), duration: m[2]?.trim() || undefined };
  const turns = progress.match(/(\d+)\s*(?:轮|턴)/);
  if (turns) {
    const rest = progress.replace(turns[0], "").replace(/^\s*\/?\s*/, "").trim();
    return { turns: Number(turns[1]), duration: rest || undefined };
  }
  return { duration: progress.trim() || undefined };
}

function parseToolMeta(meta: string | undefined): { duration?: string; returned?: boolean } {
  if (!meta) return {};
  const d = meta.match(/已运行\s*([^，）]+)/) ?? meta.match(/\(\s*([^,()]+?)\s*동안 실행/);
  const returned = /已正常返回|정상 반환됨/.test(meta) ? true : /未返回结果|결과 미반환/.test(meta) ? false : undefined;
  return { duration: d?.[1]?.trim(), returned };
}

function collectFence(lines: string[], startIndex: number): { text?: string; next: number } {
  let i = startIndex;
  while (i < lines.length && lines[i].trim() === "") i++;
  if (i >= lines.length) return { next: startIndex };
  const first = lines[i].trimStart();
  if (!first.startsWith("```")) return { next: startIndex };
  i++;
  const body: string[] = [];
  while (i < lines.length && !lines[i].trimStart().startsWith("```")) {
    const line = lines[i];
    body.push(line.startsWith("  ") ? line.slice(2) : line);
    i++;
  }
  if (i < lines.length) i++; // closing fence
  return { text: body.join("\n").trim(), next: i };
}

export function parseTerminalNotice(text: string, opts?: { isError?: boolean }): TerminalNotice | null {
  const raw = (text ?? "").replace(/\r\n/g, "\n").trim();
  if (!raw) return null;
  const lines = raw.split("\n");
  const summary = (lines[0] ?? "").trim();
  const notice: TerminalNotice = {
    kind: "unknown",
    raw,
    summary,
    extraFields: [],
    hasDetails: false,
  };

  if (/^(?:（运行被中断：|\(실행 중단: )/.test(summary)) {
    notice.kind = "interrupted";
    const m = summary.match(RE_INTERRUPTED_SUMMARY);
    if (m) {
      notice.reasonShort = m[1]?.trim();
      notice.stage = stageFromText(m[2] ?? "");
      const progress = parseProgress(m[3]);
      notice.turns = progress.turns;
      notice.duration = progress.duration;
    }
  } else if (RE_BUDGET_SUMMARY.test(summary)) {
    notice.kind = "budget";
    const m = summary.match(RE_BUDGET_SUMMARY);
    notice.terminalState = m?.[1]?.trim();
    const prog = summary.match(/(?:已运行|실행 시간)\s*([^；;）)]+)/);
    const progress = parseProgress(prog?.[1]);
    notice.turns = progress.turns;
    notice.duration = progress.duration;
  } else if (RE_NOSUMMARY_SUMMARY.test(summary)) {
    notice.kind = "no-summary";
    const m = summary.match(RE_NOSUMMARY_SUMMARY);
    notice.terminalState = m?.[1]?.trim();
    notice.terminalHint = m?.[2]?.trim();
  } else if (opts?.isError) {
    notice.kind = "error";
  }

  let i = 1;
  while (i < lines.length) {
    const line = lines[i];
    if (line.trim() === "") {
      i++;
      continue;
    }

    if (isKnownFieldLine(line)) {
      const m = line.match(RE_BULLET);
      const shownLabel = m?.[1]?.trim() ?? "";
      const label = CANONICAL_LABEL.get(shownLabel) ?? shownLabel;
      const tail = m?.[2] ?? "";
      notice.hasDetails = true;

      if (label === "终态") {
        const tm = tail.match(/^:\s*`([^`]+)`\s*(?:-\s*(.*))?$/);
        if (tm) {
          notice.terminalState = tm[1].trim();
          notice.terminalHint = tm[2]?.trim() || undefined;
        } else {
          notice.extraFields.push({ label: shownLabel, value: tail.replace(/^:\s*/, "") });
        }
        i++;
        continue;
      }
      if (label === "中断原因") {
        const am = tail.match(/^(?:\s*\(`([^`]+)`\))?\s*:\s*(.*)$/);
        if (am) {
          notice.abortCode = am[1]?.trim() || undefined;
          notice.abortReason = am[2]?.trim() || undefined;
        } else {
          notice.abortReason = tail.replace(/^:\s*/, "");
        }
        i++;
        continue;
      }
      if (label === "底层错误") {
        notice.errorText = tail.replace(/^:\s*/, "").trim().replace(/^`([\s\S]*)`$/, "$1");
        i++;
        continue;
      }
      if (label === "判定") {
        notice.verdict = tail.replace(/^:\s*/, "").trim();
        i++;
        continue;
      }
      if (label === "取消前已生成的部分输出") {
        const body: string[] = [];
        const inline = tail.replace(/^:\s*/, "");
        if (inline) body.push(inline);
        i++;
        while (i < lines.length && !isKnownFieldLine(lines[i])) {
          body.push(lines[i]);
          i++;
        }
        const out = body.join("\n").trim();
        if (out) notice.partialOutput = out;
        continue;
      }
      if (label === "已执行") {
        const tm = tail.match(/^:\s*(?:모델 턴\s*)?(\d+)/);
        if (tm) notice.turns = Number(tm[1]);
        i++;
        continue;
      }
      if (label === "本次运行耗时") {
        notice.duration = tail.replace(/^:\s*/, "").trim() || undefined;
        i++;
        continue;
      }
      if (label === "累计 token") {
        const tm = tail.match(/(?:输入|입력)\s*(\d+)\s*\/\s*(?:输出|출력)\s*(\d+)\s*\/\s*(?:缓存读|캐시 읽기)\s*(\d+)\s*\/\s*(?:缓存写|캐시 쓰기)\s*(\d+)/);
        if (tm) {
          notice.tokens = {
            input: Number(tm[1]),
            output: Number(tm[2]),
            cacheRead: Number(tm[3]),
            cacheWrite: Number(tm[4]),
          };
        }
        i++;
        continue;
      }
      if (label === "工具调用") {
        notice.noToolCalls = true;
        i++;
        continue;
      }
      if (label === "中断时正在执行的工具") {
        const tm = tail.match(/^:\s*`([^`]+)`(.*)$/);
        if (tm) {
          const meta = parseToolMeta(tm[2]);
          const fence = collectFence(lines, i + 1);
          notice.toolInFlight = { name: tm[1].trim(), duration: meta.duration, returned: meta.returned, input: fence.text };
          i = Math.max(i + 1, fence.next);
        } else {
          notice.extraFields.push({ label: shownLabel, value: tail.replace(/^:\s*/, "") });
          i++;
        }
        continue;
      }
      if (label === "中断前最后一个工具") {
        const tm = tail.match(/^:\s*`([^`]+)`(.*)$/);
        if (tm) {
          const meta = parseToolMeta(tm[2]);
          notice.lastTool = { name: tm[1].trim(), duration: meta.duration, returned: meta.returned };
        } else {
          notice.extraFields.push({ label: shownLabel, value: tail.replace(/^:\s*/, "") });
        }
        i++;
        continue;
      }
    }

    // 매핑되지 않은 - **필드**: 값(원문 유지)
    const um = line.match(/^- \*\*(.+?)\*\*:\s*(.*)$/);
    if (um) {
      notice.extraFields.push({ label: um[1].trim(), value: um[2].trim() });
      notice.hasDetails = true;
    }
    i++;
  }

  if (notice.kind === "error" && notice.errorText == null && !notice.hasDetails) {
    notice.errorText = raw;
  }
  return notice;
}

export function looksLikeTerminalNotice(text: string): boolean {
  const t = (text ?? "").trim();
  return (
    t.startsWith("（运行被中断：") ||
    t.startsWith("（达到运行预算上限(") ||
    t.startsWith("（无文字总结，终态 ") ||
    t.startsWith("(실행 중단: ") ||
    t.startsWith("(실행 예산 상한(") ||
    t.startsWith("(텍스트 요약 없음, 종료 상태 ") ||
    t.includes("- **中断原因**") ||
    t.includes("- **중단 원인**")
  );
}

// ---- 현지화 라벨(모르는 code는 그대로 반환) --------------------------------

export function localizeStage(stage?: TerminalStage): string {
  switch (stage) {
    case "streaming":
      return tr("모델 출력 단계");
    case "tools":
      return tr("도구 실행 단계");
    case "general":
      return tr("실행 중");
    default:
      return "";
  }
}

export function localizeAbortShort(code?: string): string | undefined {
  switch (code) {
    case "paused_by_user":
      return tr("사용자가 작업을 일시 중지함");
    case "paused_by_orchestrator":
      return tr("오케스트레이션 Agent가 작업을 일시 중지함");
    case "paused_egress_unreachable":
      return tr("대상에 계속 도달할 수 없어 플랫폼이 자동 일시 중지함");
    case "task_deleted":
      return tr("작업이 삭제됨");
    case "paused_on_reload":
      return tr("백엔드가 작업의 일시 중지 상태를 복원함");
    case "goal_met":
      return tr("플래너가 작업 목표 달성으로 판정함");
    case "settle_drain_timeout":
      return tr("작업 마무리 대기 시간이 소진됨");
    case "idle_stop":
      return tr("증분 없음 자동 종료");
    case "intent_lease":
      return tr("인텐트 임대 만료");
    case "killed_by_planner":
      return tr("플래너가 이 인텐트를 종료함");
    case "work_paused_by_user":
      return tr("사용자가 이 Worker 인텐트를 일시 중지함");
    case "work_cancelled_by_user":
      return tr("사용자가 이 Worker 인텐트를 삭제함");
    case "work_finished":
      return tr("Worker가 정상 종료됨");
    case "paused_race_guard":
      return tr("작업 일시 중지 중 새 실행 시작 거부");
    case "chat_stopped_by_user":
      return tr("사용자가 이번 대화를 중지함");
    case "chat_paused_with_task":
      return tr("작업 일시 중지로 메인 Agent 대화가 중단됨");
    case "chat_turn_finished":
      return tr("이번 대화가 정상 종료됨");
    case "shutdown":
      return tr("백엔드 프로세스가 종료되는 중");
    case "run_hard_timeout":
      return tr("단일 실행의 하드 타임아웃 안전장치가 작동함");
    case "deadline_exceeded":
      return tr("상위 context가 deadline에 도달함");
    case "canceled_no_cause":
      return tr("취소한 쪽이 명명된 원인을 붙이지 않음");
    default:
      return undefined;
  }
}

export function localizeTerminalState(state?: string): string {
  const key = (state ?? "").trim().toLowerCase();
  switch (key) {
    case "completed":
      return tr("모델 정상 종료");
    case "max_turns":
      return tr("단계 상한 도달");
    case "timeout":
      return tr("단일 실행 시간 상한 도달");
    case "model_error":
      return tr("모델 호출 실패");
    case "blocking_limit":
      return tr("컨텍스트 강제 상한 도달");
    case "prompt_too_long":
      return tr("프롬프트가 너무 김");
    case "image_error":
      return tr("모델이 이미지를 지원하지 않음");
    case "stop_hook_prevented":
      return tr("Stop 훅이 종료를 막음");
    case "hook_stopped":
      return tr("훅이 실행을 중단함");
    case "aborted_streaming":
      return tr("모델 출력 단계에서 취소됨");
    case "aborted_tools":
      return tr("도구 실행 단계에서 취소됨");
    case "context_canceled":
      return tr("실행 컨텍스트가 취소됨");
    default:
      return state ? state : tr("알 수 없는 종료 상태");
  }
}
