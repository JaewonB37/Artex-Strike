// Centralised status → color/label semantics, reused across the whole app.
// Spec §8.3: 인텐트 / 커버리지 / 작업 / 심각도 each have a consistent color set.

import { tfNow } from "./i18n/now.ts";

export type Tone = "neutral" | "blue" | "green" | "amber" | "red" | "rose" | "violet" | "slate";

export const toneClasses: Record<Tone, string> = {
  neutral: "bg-muted text-muted-foreground border-transparent",
  blue: "bg-info/15 text-info border-info/25",
  green: "bg-success/15 text-success border-success/25",
  amber: "bg-warning/15 text-warning border-warning/25",
  red: "bg-destructive/15 text-destructive border-destructive/25",
  // rose는 '심각'에 쓴다. 채워진 강한 강조로, '높음'의 옅은 빨간 외곽선보다 시각적으로 뚜렷이 높다.
  rose: "bg-destructive text-destructive-foreground border-destructive",
  violet: "bg-primary/15 text-primary border-primary/25",
  slate: "bg-muted/70 text-muted-foreground border-border",
};

export const toneDot: Record<Tone, string> = {
  neutral: "bg-muted-foreground",
  blue: "bg-info",
  green: "bg-success",
  amber: "bg-warning",
  red: "bg-destructive",
  rose: "bg-destructive-foreground",
  violet: "bg-primary",
  slate: "bg-muted-foreground",
};

interface StatusMeta {
  label: string;
  tone: Tone;
}

const intent: Record<string, StatusMeta> = {
  open: { label: tfNow("status.intent.open", "대기"), tone: "slate" },
  running: { label: tfNow("status.intent.running", "실행 중"), tone: "blue" },
  paused: { label: tfNow("tasks.paused", "일시중지"), tone: "amber" },
  done: { label: tfNow("tasks.done", "완료"), tone: "green" },
  // blocked = 모델/API/네트워크 장애로 재시도를 다 써 버려 이 인텐트는 사실상 탐색되지 못함(대상의 차단이 아님).
  blocked: { label: tfNow("status.intent.blocked", "실행 오류"), tone: "red" },
  // exhausted = 단계/시간 예산에 도달해 중간에 끊기고 일부 결과만 되돌려 기록함(방향을 다 탐색했다는 뜻이 아님).
  exhausted: { label: tfNow("status.intent.exhausted", "예산 소진"), tone: "violet" },
  // stopped = 과거의 소프트 삭제 상태(유지, 과거 데이터).
  stopped: { label: tfNow("status.intent.stopped", "중지됨"), tone: "slate" },
  // deleted = 사용자가 이 인텐트를 가짜 삭제함(노드와 계보는 유지, 삭제 이유는 delete_reason 필드 참고).
  deleted: { label: tfNow("status.intent.deleted", "삭제됨"), tone: "slate" },
};

const task: Record<string, StatusMeta> = {
  created: { label: tfNow("status.task.created", "생성됨"), tone: "slate" },
  queued: { label: tfNow("status.task.queued", "대기 중"), tone: "amber" },
  running: { label: tfNow("tasks.running", "실행 중"), tone: "blue" },
  paused: { label: tfNow("tasks.paused", "일시중지"), tone: "amber" },
  // '생성만 됨' = 일시 중지 상태로 DB에 저장됐지만 실행된 적 없음(DB에서는 똑같이 paused=true). '실행 후
  // 일시 중지됨'과 의미가 다르므로 전용 라벨과 색을 준다(slate 중립색, amber와 구별).
  created_only: { label: tfNow("status.task.created_only", "생성만 됨"), tone: "slate" },
  done: { label: tfNow("tasks.done", "완료"), tone: "green" },
  failed: { label: tfNow("tasks.failed", "실패"), tone: "red" },
  timeout: { label: tfNow("status.task.timeout", "시간 초과"), tone: "amber" },
};

const severity: Record<string, StatusMeta> = {
  critical: { label: tfNow("status.severity.critical", "치명"), tone: "rose" },
  high: { label: tfNow("status.severity.high", "높음"), tone: "red" },
  medium: { label: tfNow("status.severity.medium", "중간"), tone: "amber" },
  low: { label: tfNow("status.severity.low", "낮음"), tone: "slate" },
};

const finding: Record<string, StatusMeta> = {
  pending: { label: tfNow("status.finding.pending", "처리 대기"), tone: "amber" },
  in_progress: { label: tfNow("status.finding.in_progress", "처리 중"), tone: "blue" },
  confirmed: { label: tfNow("status.finding.confirmed", "확인됨"), tone: "red" },
  resolved: { label: tfNow("status.finding.resolved", "해결됨"), tone: "green" },
  fixed: { label: tfNow("status.finding.fixed", "수정됨"), tone: "green" },
  false_positive: { label: tfNow("status.finding.false_positive", "오탐"), tone: "slate" },
  ignored: { label: tfNow("status.finding.ignored", "무시"), tone: "neutral" },
  duplicate: { label: tfNow("status.finding.duplicate", "중복"), tone: "neutral" },
  risk_accepted: { label: tfNow("status.finding.risk_accepted", "위험 수용"), tone: "violet" },
};

const engine: Record<string, StatusMeta> = {
  exploring: { label: tfNow("status.engine.exploring", "탐색 중"), tone: "blue" },
  paused: { label: tfNow("tasks.paused", "일시중지"), tone: "amber" },
  stalled: { label: tfNow("status.engine.stalled", "정체"), tone: "red" },
  idle: { label: tfNow("status.engine.idle", "유휴"), tone: "neutral" },
};

const goal: Record<string, StatusMeta> = {
  open: { label: tfNow("status.goal.open", "진행 중"), tone: "blue" },
  met: { label: tfNow("status.goal.met", "달성"), tone: "green" },
  abandoned: { label: tfNow("status.goal.abandoned", "포기"), tone: "slate" },
};

const audit: Record<string, StatusMeta> = {
  allow: { label: tfNow("status.audit.allow", "허용"), tone: "green" },
  block: { label: tfNow("status.audit.block", "차단"), tone: "red" },
};

const node: Record<string, StatusMeta> = {
  observed: { label: tfNow("status.node.observed", "관측"), tone: "slate" },
  confirmed: { label: tfNow("status.node.confirmed", "확인"), tone: "green" },
  tombstoned: { label: tfNow("status.node.tombstoned", "폐기"), tone: "neutral" },
};

// 푸시 전송 상태. sending은 amber가 아니라 blue를 쓴다. '문제가 있음'이 아니라
// '이미 가져가 보내는 중'이며, pending의 대기 의미와 구별되어야 한다.
const delivery: Record<string, StatusMeta> = {
  pending: { label: tfNow("status.delivery.pending", "전송 대기"), tone: "amber" },
  sending: { label: tfNow("status.delivery.sending", "전송 중"), tone: "blue" },
  sent: { label: tfNow("status.delivery.sent", "전송됨"), tone: "green" },
  failed: { label: tfNow("tasks.failed", "실패"), tone: "red" },
  skipped: { label: tfNow("status.delivery.skipped", "건너뜀"), tone: "neutral" },
};

const maps = {
  intent,
  task,
  severity,
  finding,
  engine,
  goal,
  audit,
  node,
  delivery,
} as const;

export type StatusDomain = keyof typeof maps;

export function statusMeta(domain: StatusDomain, key: string): StatusMeta {
  const meta = maps[domain][key];
  if (!meta) return { label: key, tone: "neutral" };
  return { label: tfNow(`status.${domain}.${key}`, meta.label), tone: meta.tone };
}

// taskStatusLabel은 '목표를 달성하지 못했는데 시간 초과/턴 수 상한으로 멈춘' 작업을 UI에 미완료로 표시하고
// 정상 종료로 오해하기 쉬운 '시간 초과' 같은 라벨을 쓰지 않는다(v0.6.31).
// taskStatusView는 Task를 표시 상태로 매핑한다. 생성만 된 작업은 '생성만 됨'을 우선 표시하고
// 나머지는 백엔드가 준 status를 그대로 쓴다. 목록, 카드, 상세 페이지 배지가 공유해 곳곳에서 따로 계산하지 않게 한다.
export function taskStatusView(task: { status: string; created_only?: boolean; paused?: boolean }): string {
  if (task.created_only) return "created_only";
  return task.status;
}

export function taskStatusLabel(task: {
  status: string;
  goals_met?: number;
  goals_total?: number;
  terminal_reason?: string;
}): string | undefined {
  if (task.status === "timeout") {
    // 종료 원인 코드(배치 7 A10): 수동 중지/턴 수 상한/예산 소진은 '시간 초과'가 아니므로 원인대로 표시하고
    // 미완료 마무리를 모두 '시간 초과'로 뭉뚱그리지 않는다. 키가 없거나 과거 데이터면 '미완료' 기준으로 되돌린다.
    const reason = (task.terminal_reason ?? "").trim();
    if (reason) {
      const label = tfNow(`status.task.reason.${reason}`, "");
      if (label) return label;
    }
    if ((task.goals_total ?? 0) > 0 && (task.goals_met ?? 0) < (task.goals_total ?? 0)) {
      return tfNow("status.task.unmetGoals", `미완료 · 중단됨 ({met}/{total} 목표)`, {
        met: task.goals_met,
        total: task.goals_total,
      });
    }
  }
  return undefined;
}
