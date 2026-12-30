"use client";

import * as React from "react";

import {
  ActivityIcon,
  AlertTriangleIcon,
  BotIcon,
  BugIcon,
  CheckIcon,
  ChevronDownIcon,
  ChevronLeftIcon,
  ChevronRightIcon,
  ClockIcon,
  CoinsIcon,
  GlobeIcon,
  ImageIcon,
  ImageOffIcon,
  KeyRoundIcon,
  ListChecksIcon,
  PencilIcon,
  PlusIcon,
  RefreshCwIcon,
  ShieldAlertIcon,
  ShieldCheckIcon,
  TargetIcon,
  Trash2Icon,
  XIcon,
} from "lucide-react";
import { toast } from "sonner";

import { ArtifactDataViewerDialog } from "@/components/artifact-data-viewer";
import { StatusBadge } from "@/components/status-badge";
import { TaskCredentialDialog } from "@/components/task-credential-dialog";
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
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import { useConfirm } from "@/components/ui/confirm-dialog";
import { Input } from "@/components/ui/input";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { Progress } from "@/components/ui/progress";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { ZoomableImageDialog } from "@/components/zoomable-image-dialog";
import { api } from "@/lib/api";
import { useT } from "@/lib/i18n/i18n-provider";
import { tfNow } from "@/lib/i18n/now";
import type {
  AuditEntry,
  AuthCheckResult,
  AssetInterceptKind,
  AssetInterceptRule,
  AutopilotEvent,
  Finding,
  ModelTokenStat,
  ProgramProfile,
  Stats,
  Task,
  TaskArtifact,
  TaskAuthConfigView,
  TaskConstraint,
  TaskCredential,
  TaskEgressResponse,
  TaskEgressSnapshot,
  TaskGoal,
  TaskNode,
  TaskQuarantineRow,
  TaskScopeRow,
  TaskScopeViolation,
} from "@/lib/types";
import { displayBuiltinZh } from "@/lib/i18n/builtin-labels";

// token 수를 간결하게 표시한다(12345 → 12.3k, 2000000 → 2M).
function fmtTokens(n: number): string {
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(n >= 10_000_000 ? 0 : 1)}M`;
  if (n >= 1000) return `${(n / 1000).toFixed(n >= 10000 ? 0 : 1)}k`;
  return String(n);
}

// 캐시 적중률 = 캐시 읽기 / 입력(InputTokens에 cache_read 부분집합이 이미 포함되므로 비율은 0–100%).
function cacheHitRate(cacheRead: number, input: number): string {
  if (input <= 0) return "—";
  return `${Math.round((cacheRead / input) * 100)}%`;
}

// 테스트 범위 한 건의 표시 값: 도메인 / 네트워크 대역 / 회사.
function scopeValue(row: TaskScopeRow): string {
  if (row.value) return row.value;
  if (row.domain) return row.domain;
  if (row.net) return row.net;
  if (row.company_id)
    return row.company_name?.trim()
      ? row.company_name
      : tfNow("tasks.i093", "기업 #{companyId}", { companyId: row.company_id });
  return "—";
}

const SCOPE_KIND_LABELS: Record<TaskScopeRow["kind"], string> = {
  company: tfNow("tasks.i068", "회사"),
  root_domain: tfNow("dashboard.asset.rootDomain", "루트 도메인"),
  subdomain: tfNow("dashboard.asset.subdomain", "서브도메인"),
  ip: "IP",
  cidr: tfNow("tasks.i094", "네트워크 대역"),
  icp: "ICP",
  keyword: tfNow("tasks.i095", "키워드"),
};

const SCOPE_SOURCE_LABELS: Record<TaskScopeRow["source"], string> = {
  auto: tfNow("tasks.i096", "자동"),
  agent: "Agent",
  manual: tfNow("tasks.i097", "수동"),
};

const SCOPE_STATE_LABELS: Record<NonNullable<TaskScopeRow["state"]>, string> = {
  approved: tfNow("tasks.i098", "승인됨"),
  pending: tfNow("tasks.i099", "승인 대기"),
  coverage: tfNow("tasks.i100", "커버"),
  rejected: tfNow("assets.scopeRejected", "거부됨"),
};

function StatCard({
  label,
  value,
  sub,
  icon: Icon,
}: {
  label: string;
  value: React.ReactNode;
  sub?: string;
  icon: React.ElementType;
}) {
  return (
    <Card className="gap-1.5">
      <CardHeader className="pb-0">
        <CardDescription className="flex items-center gap-1.5">
          <Icon className="size-3.5" /> {label}
        </CardDescription>
        <CardTitle className="text-2xl tabular-nums">{value}</CardTitle>
      </CardHeader>
      {sub && <CardContent className="text-muted-foreground text-xs">{sub}</CardContent>}
    </Card>
  );
}

export function OverviewTab({ taskId }: { taskId: string }) {
  const { t, tf } = useT();
  const [task, setTask] = React.useState<Task | null>(null);
  const [stats, setStats] = React.useState<Stats | null>(null);
  const [intents, setIntents] = React.useState<TaskNode[]>([]);
  const [findings, setFindings] = React.useState<Finding[]>([]);
  const [coverage, setCoverage] = React.useState<{
    enabled: boolean;
    scope_rows: number;
    denominator: number;
    tested: number;
    pct: number | null;
    by_type: { type: string; total: number; tested: number }[];
  } | null>(null);
  // 재실행 중인 인텐트 id("__all__"은 일괄 처리를 뜻함). 버튼 비활성화 + 로딩 표시에 쓴다.
  const [rerunning, setRerunning] = React.useState<Set<string>>(new Set());
  // 테스트 범위 목록 + 추가 폼 상태.
  const [scope, setScope] = React.useState<TaskScopeRow[]>([]);
  const [quarantine, setQuarantine] = React.useState<TaskQuarantineRow[]>([]);
  const [scopeKind, setScopeKind] = React.useState<TaskScopeRow["kind"]>("root_domain");
  const [scopeValueInput, setScopeValueInput] = React.useState("");
  const [scopeBusy, setScopeBusy] = React.useState(false);
  const [scopeErr, setScopeErr] = React.useState("");
  // 모델별 token 사용량(항상 켜져 있는 llm_usage 계량 원장에서 가져오며, 호출마다 정확함).
  const [modelTokens, setModelTokens] = React.useState<ModelTokenStat[]>([]);
  // 목표 관리: 목표 목록 + 추가 폼 + 인라인 편집 상태.
  const [goals, setGoals] = React.useState<TaskGoal[]>([]);
  const [goalText, setGoalText] = React.useState("");
  const [goalVuln, setGoalVuln] = React.useState("");
  const [goalBusy, setGoalBusy] = React.useState(false);
  const [goalErr, setGoalErr] = React.useState("");
  const [editingGoalId, setEditingGoalId] = React.useState<string | null>(null);
  const [editText, setEditText] = React.useState("");
  const [editVuln, setEditVuln] = React.useState("");
  // 제약 관리: 제약 목록 + 추가 폼 + 인라인 편집 상태.
  const [constraints, setConstraints] = React.useState<TaskConstraint[]>([]);
  const [conText, setConText] = React.useState("");
  const [conKind, setConKind] = React.useState<TaskConstraint["kind"]>("deny");
  const [conBusy, setConBusy] = React.useState(false);
  const [conErr, setConErr] = React.useState("");
  const [editingConId, setEditingConId] = React.useState<string | null>(null);
  const [editConText, setEditConText] = React.useState("");
  const [editConKind, setEditConKind] = React.useState<TaskConstraint["kind"]>("deny");

  const loadTokens = React.useCallback(async () => {
    try {
      const resp = await api.tokensByModel(taskId);
      setModelTokens(resp.models);
    } catch {
      // 무시: PG가 없으면 인터페이스가 오류를 내고 카드는 자연히 비어 있다
    }
  }, [taskId]);

  const loadScope = React.useCallback(async () => {
    try {
      const resp = await api.taskScope(taskId);
      setScope(resp.scope);
    } catch {
      // 무시: asset store가 없으면 인터페이스가 503을 반환하고 범위 카드는 자연히 비어 있다
    }
  }, [taskId]);

  const loadQuarantine = React.useCallback(async () => {
    try {
      const resp = await api.taskQuarantine(taskId);
      setQuarantine(resp.quarantine ?? []);
    } catch {
      // 무시: asset store가 없으면 인터페이스가 503을 반환한다
    }
  }, [taskId]);

  const loadGoals = React.useCallback(async () => {
    try {
      const resp = await api.taskGoals(taskId);
      setGoals(resp.goals);
    } catch {
      // 무시: 일시적 오류이며 다음 폴링에서 재시도한다
    }
  }, [taskId]);

  const addGoal = async () => {
    const text = goalText.trim();
    if (!text) return;
    setGoalBusy(true);
    setGoalErr("");
    try {
      await api.addGoal(taskId, text, goalVuln.trim() || undefined);
      setGoalText("");
      setGoalVuln("");
      await loadGoals();
    } catch (e) {
      setGoalErr(e instanceof Error ? e.message : tfNow("tasks.i101", "추가 실패"));
    } finally {
      setGoalBusy(false);
    }
  };

  const startEditGoal = (g: TaskGoal) => {
    setEditingGoalId(g.id);
    setEditText(g.text);
    setEditVuln(g.vulnclass ?? "");
  };

  const cancelEditGoal = () => {
    setEditingGoalId(null);
    setEditText("");
    setEditVuln("");
  };

  const saveEditGoal = async (g: TaskGoal) => {
    const text = editText.trim();
    if (!text) return;
    setGoalBusy(true);
    setGoalErr("");
    try {
      await api.updateGoal(taskId, g.id, text, editVuln.trim() || undefined);
      cancelEditGoal();
      await loadGoals();
    } catch (e) {
      setGoalErr(e instanceof Error ? e.message : tfNow("common.saveFailed", "저장 실패"));
    } finally {
      setGoalBusy(false);
    }
  };

  const removeGoal = async (g: TaskGoal) => {
    setGoals((prev) => prev.filter((x) => x.id !== g.id));
    try {
      await api.deleteGoal(taskId, g.id);
    } catch {
      await loadGoals(); // 삭제 실패: 다시 가져와 복원
    }
  };

  const loadConstraints = React.useCallback(async () => {
    try {
      const resp = await api.taskConstraints(taskId);
      setConstraints(resp.constraints);
    } catch {
      // 무시: 일시적 오류이며 다음 폴링에서 재시도한다
    }
  }, [taskId]);

  const addConstraint = async () => {
    const text = conText.trim();
    if (!text) return;
    setConBusy(true);
    setConErr("");
    try {
      await api.addConstraint(taskId, text, conKind);
      setConText("");
      await loadConstraints();
    } catch (e) {
      setConErr(e instanceof Error ? e.message : tfNow("tasks.i101", "추가 실패"));
    } finally {
      setConBusy(false);
    }
  };

  const startEditConstraint = (c: TaskConstraint) => {
    setEditingConId(c.id);
    setEditConText(c.text);
    setEditConKind(c.kind);
  };

  const cancelEditConstraint = () => {
    setEditingConId(null);
    setEditConText("");
    setEditConKind("deny");
  };

  const saveEditConstraint = async (c: TaskConstraint) => {
    const text = editConText.trim();
    if (!text) return;
    setConBusy(true);
    setConErr("");
    try {
      await api.updateConstraint(taskId, c.id, text, editConKind);
      cancelEditConstraint();
      await loadConstraints();
    } catch (e) {
      setConErr(e instanceof Error ? e.message : tfNow("common.saveFailed", "저장 실패"));
    } finally {
      setConBusy(false);
    }
  };

  const removeConstraint = async (c: TaskConstraint) => {
    setConstraints((prev) => prev.filter((x) => x.id !== c.id));
    try {
      await api.deleteConstraint(taskId, c.id);
    } catch {
      await loadConstraints(); // 삭제 실패: 다시 가져와 복원
    }
  };

  const addScope = async () => {
    const value = scopeValueInput.trim();
    if (!value) return;
    setScopeBusy(true);
    setScopeErr("");
    try {
      await api.addTaskScope(taskId, scopeKind, value);
      setScopeValueInput("");
      await loadScope();
    } catch (e) {
      setScopeErr(e instanceof Error ? e.message : tfNow("tasks.i101", "추가 실패"));
    } finally {
      setScopeBusy(false);
    }
  };

  const removeScope = async (row: TaskScopeRow) => {
    setScope((prev) => prev.filter((s) => s.id !== row.id));
    try {
      await api.deleteTaskScope(taskId, row.id);
    } catch {
      await loadScope(); // 삭제 실패: 다시 가져와 복원
    }
  };

  const dismissQuarantine = async (row: TaskQuarantineRow) => {
    setQuarantine((prev) => prev.filter((q) => q.id !== row.id));
    try {
      await api.dismissTaskQuarantine(taskId, row.id);
    } catch {
      await loadQuarantine();
    }
  };

  const reviewScope = async (row: TaskScopeRow, approve: boolean) => {
    setScopeBusy(true);
    setScopeErr("");
    try {
      await (approve ? api.approveTaskScope(taskId, row.id) : api.rejectTaskScope(taskId, row.id));
      await loadScope();
    } catch (e) {
      setScopeErr(e instanceof Error ? e.message : tfNow("assets.i004", "승인 실패"));
    } finally {
      setScopeBusy(false);
    }
  };

  const markRerun = (key: string, on: boolean) =>
    setRerunning((prev) => {
      const next = new Set(prev);
      if (on) next.add(key);
      else next.delete(key);
      return next;
    });

  // 한 건 재실행: open으로 되돌린다(로컬 state를 낙관적으로 갱신하고 3s 폴링이 폴백). worker가 다시 가져가 처음부터 실행한다.
  const rerunOne = async (id: string) => {
    markRerun(id, true);
    try {
      await api.rerunIntent(taskId, id);
      setIntents((prev) => prev.map((i) => (i.id === id ? { ...i, state: "open" } : i)));
    } catch {
      // 실패는 무시한다. 다음 폴링에서도 blocked로 표시되므로 사용자가 다시 누를 수 있다
    } finally {
      markRerun(id, false);
    }
  };

  // 이 작업의 모든 blocked를 일괄 재실행한다.
  const rerunAll = async () => {
    markRerun("__all__", true);
    try {
      await api.rerunBlocked(taskId);
      setIntents((prev) => prev.map((i) => (i.state === "blocked" ? { ...i, state: "open" } : i)));
    } catch {
      // ignore
    } finally {
      markRerun("__all__", false);
    }
  };

  React.useEffect(() => {
    let cancelled = false;
    let loading = false;

    const load = async () => {
      if (loading) return;
      loading = true;
      try {
        const [taskResp, statsResp, intentsResp, findingsResp] = await Promise.all([
          api.task(taskId),
          api.stats(taskId),
          api.intents(taskId),
          api.findings(taskId),
        ]);
        if (cancelled) return;
        const activeTask = statsResp.active_task;
        setTask(
          activeTask
            ? {
                ...taskResp,
                in_flight: activeTask.in_flight,
                goals_total: activeTask.goals_total,
                goals_met: activeTask.goals_met,
                engine_mode: statsResp.engine_mode ?? activeTask.engine_mode,
                paused: activeTask.paused,
              }
            : taskResp,
        );
        setStats(statsResp);
        setIntents(intentsResp);
        setFindings(findingsResp);
        // coverage is independent + may 503 when no asset store — fetch separately so
        // its failure never blocks the others.
        api
          .taskCoverage(taskId)
          .then((c) => {
            if (!cancelled) setCoverage(c);
          })
          .catch(() => {
            // A transient coverage failure is retried by the next poll.
          });
      } catch {
        // transient errors are ignored; the next poll will retry
      } finally {
        loading = false;
      }
    };

    void load();
    void loadScope();
    void loadQuarantine();
    void loadTokens();
    void loadGoals();
    void loadConstraints();
    const timer = setInterval(() => {
      void load();
      void loadTokens();
      void loadGoals();
      void loadConstraints();
      void loadScope(); // 인가 경계는 자동으로 누적되므로, 새로 고치지 않으면 개요에 옛 범위가 계속 남는다
      void loadQuarantine();
    }, 3000);
    return () => {
      cancelled = true;
      clearInterval(timer);
    };
  }, [taskId, loadScope, loadQuarantine, loadTokens, loadGoals, loadConstraints]);

  const running = intents.filter((i) => i.state === "running");
  const open = intents.filter((i) => i.state === "open");
  const blocked = intents.filter((i) => i.state === "blocked");
  const taskFindings = findings.filter((f) => f.task_id === taskId);
  const goalsPct = task?.goals_total ? Math.round(((task.goals_met ?? 0) / task.goals_total) * 100) : 0;
  // token 합계(모든 모델). 카드 머리글의 개요에 쓴다.
  const tokenTotals = modelTokens.reduce(
    (acc, m) => {
      acc.input += m.input_tokens;
      acc.output += m.output_tokens;
      acc.cacheRead += m.cache_read_tokens;
      acc.cacheWrite += m.cache_write_tokens;
      acc.calls += m.calls;
      return acc;
    },
    { input: 0, output: 0, cacheRead: 0, cacheWrite: 0, calls: 0 },
  );

  return (
    <div className="flex flex-col gap-4">
      {/* 원래 작업 설명과 목표(생성 시 입력한 것). 언제든 다시 볼 수 있게 맨 위에 둔다. */}
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-base">
            <TargetIcon className="size-4 text-primary" /> {t("ov.descGoals")}
          </CardTitle>
        </CardHeader>
        <CardContent className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <div className="flex flex-col gap-1.5">
            <div className="font-medium text-muted-foreground text-xs">{t("ov.desc")}</div>
            <p className="whitespace-pre-wrap break-words text-sm">{task?.description?.trim() || "—"}</p>
          </div>
          <div className="flex flex-col gap-1.5">
            <div className="font-medium text-muted-foreground text-xs">{t("ov.goal")}</div>
            <p className="whitespace-pre-wrap break-words text-sm">{task?.goal?.trim() || "—"}</p>
          </div>
        </CardContent>
      </Card>
      {/* 출구 확인서(issue #39): 빌드 시점의 읽기 전용 스냅샷이며 실시간 값이 아니다. 어떤 요청 동작도 바꾸지 않는다. */}
      <TaskEgressCard taskId={taskId} status={task?.status} />
      <TaskProgramProfileCard taskId={taskId} />
      {/* 작업 수준 로그인 자격 증명(v0.4.8): 요약 + 실제 로그인 자체 점검 1회. 설정하지 않으면 렌더링하지 않는다. */}
      <TaskAuthCard taskId={taskId} />
      {/* 증거 첨부(v0.4.9): 스크린샷 썸네일 + 데이터 샘플/로그 목록 + 증거 패키지 다운로드. */}
      <TaskArtifactsCard taskId={taskId} />
      {/* 목표 관리: 이 작업의 탐색 목표를 조회/추가/수정/삭제한다. 추가와 수정은 플래너에 알리고 작업을 다시 활성화하며,
          삭제는 플래너에 알리기만 한다(다시 활성화하지 않음). 목표 = 최종적으로 전달/검증할 수 있는 결과이며, 공격 단계나 정찰 동작이 아니다. */}
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-base">
            <ListChecksIcon className="size-4 text-primary" /> {t("ov.goalsTitle")}
            <span className="font-normal text-muted-foreground text-xs">
              {tfNow("tasks.i632", "(궁극적으로 검증 가능한 목표, 총")} {goals.length} {tfNow("tasks.i633", "기사; 새로운 추가/수정 사항은 기획자에게 알리고 작업을 다시 시작합니다)")}
            </span>
          </CardTitle>
        </CardHeader>
        <CardContent className="flex flex-col gap-3">
          {/* 추가 폼 */}
          <div className="flex flex-wrap items-center gap-2">
            <Input
              className="h-7 min-w-56 flex-1 text-sm"
              placeholder={tfNow("tasks.i102", "새 목표, 예: 『관리자 계정 권한 상승 접근』")}
              value={goalText}
              onChange={(e) => setGoalText(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter") void addGoal();
              }}
              disabled={goalBusy}
            />
            <Input
              className="h-7 w-32 text-sm"
              placeholder={tfNow("tasks.i103", "취약점 유형(선택)")}
              value={goalVuln}
              onChange={(e) => setGoalVuln(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter") void addGoal();
              }}
              disabled={goalBusy}
            />
            <Button size="sm" variant="outline" disabled={goalBusy || !goalText.trim()} onClick={() => void addGoal()}>
              <PlusIcon className="size-3.5" /> {tfNow("ntf.i102", "추가")}
            </Button>
            {goalErr && <span className="text-destructive text-xs">{goalErr}</span>}{" "}
          </div>
          {/* 목표 목록 */}
          {goals.length > 0 ? (
            <div className="flex flex-col gap-1.5">
              {goals.map((g) =>
                editingGoalId === g.id ? (
                  <div key={g.id} className="flex flex-wrap items-center gap-2 rounded-md border px-2.5 py-1.5">
                    <Input
                      className="h-7 min-w-56 flex-1 text-sm"
                      value={editText}
                      onChange={(e) => setEditText(e.target.value)}
                      onKeyDown={(e) => {
                        if (e.key === "Enter") void saveEditGoal(g);
                        if (e.key === "Escape") cancelEditGoal();
                      }}
                      disabled={goalBusy}
                      autoFocus
                    />
                    <Input
                      className="h-7 w-32 text-sm"
                      placeholder={tfNow("tasks.i103", "취약점 유형(선택)")}
                      value={editVuln}
                      onChange={(e) => setEditVuln(e.target.value)}
                      onKeyDown={(e) => {
                        if (e.key === "Enter") void saveEditGoal(g);
                        if (e.key === "Escape") cancelEditGoal();
                      }}
                      disabled={goalBusy}
                    />
                    <Button
                      size="sm"
                      variant="ghost"
                      className="h-6 shrink-0 px-1.5"
                      disabled={goalBusy || !editText.trim()}
                      onClick={() => void saveEditGoal(g)}
                    >
                      <CheckIcon className="size-3.5 text-emerald-500" />
                    </Button>
                    <Button
                      size="sm"
                      variant="ghost"
                      className="h-6 shrink-0 px-1.5"
                      disabled={goalBusy}
                      onClick={cancelEditGoal}
                    >
                      <XIcon className="size-3.5" />
                    </Button>
                  </div>
                ) : (
                  <div key={g.id} className="flex items-center gap-2 rounded-md border px-2.5 py-1.5 text-sm">
                    <StatusBadge domain="goal" value={g.state} />
                    <span className="min-w-0 flex-1 break-words">{g.text}</span>
                    {g.vulnclass && (
                      <span className="shrink-0 rounded bg-muted px-1.5 py-0.5 text-muted-foreground text-xs">
                        {displayBuiltinZh(g.vulnclass)}
                      </span>
                    )}
                    <Button
                      size="sm"
                      variant="ghost"
                      className="h-6 shrink-0 px-1.5"
                      disabled={goalBusy}
                      onClick={() => startEditGoal(g)}
                    >
                      <PencilIcon className="size-3.5" />
                    </Button>
                    <Button
                      size="sm"
                      variant="ghost"
                      className="h-6 shrink-0 px-1.5"
                      disabled={goalBusy}
                      onClick={() => void removeGoal(g)}
                    >
                      <Trash2Icon className="size-3.5 text-red-500" />
                    </Button>
                  </div>
                ),
              )}
            </div>
          ) : (
            <p className="text-muted-foreground text-sm">
              {tfNow("tasks.i104", "목표 없음 — 추가하면 플래너가 탐색 인텐트를 배정하고 달성을 판정.")}
            </p>
          )}
        </CardContent>
      </Card>
      {/* 작업 제약 관리: allow=허용 / deny=금지. 제약은 다음 계획 회차에 planner/worker의 시스템
          프롬프트에 주입되어 탐색 경계를 정한다(주입 범위는 시스템 설정에서 planner/worker별로 켜고 끌 수 있음). 변경해도 즉시 중단하지 않으며
          다음 계획 회차에 자연히 읽힌다. */}
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-base">
            <ShieldAlertIcon className="size-4 text-warning" /> {t("ov.constraintsTitle")}
            <span className="font-normal text-muted-foreground text-xs">
              {tfNow("tasks.i634", "(기획자/워커의 탐색 경계를 프레임화하여 총체적으로")} {constraints.length} {tfNow("tasks.i635", "기사; 다음 계획 단계의 변경 사항이 적용됩니다)")}
            </span>
          </CardTitle>
        </CardHeader>
        <CardContent className="flex flex-col gap-3">
          {/* 추가 폼 */}
          <div className="flex flex-wrap items-center gap-2">
            <NativeSelect
              size="sm"
              value={conKind}
              onChange={(e) => setConKind(e.target.value as TaskConstraint["kind"])}
            >
              <NativeSelectOption value="deny">{tfNow("tasks.i105", "금지")}</NativeSelectOption>
              <NativeSelectOption value="allow">{tfNow("tasks.i106", "허용")}</NativeSelectOption>
            </NativeSelect>
            <Input
              className="h-7 min-w-56 flex-1 text-sm"
              placeholder={tfNow("tasks.i107", "작업 제약, 예: 『현재 포트만 테스트, 다른 포트 스캔 금지』")}
              value={conText}
              onChange={(e) => setConText(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter") void addConstraint();
              }}
              disabled={conBusy}
            />
            <Button
              size="sm"
              variant="outline"
              disabled={conBusy || !conText.trim()}
              onClick={() => void addConstraint()}
            >
              <PlusIcon className="size-3.5" /> {tfNow("ntf.i102", "추가")}
            </Button>
            {conErr && <span className="text-destructive text-xs">{conErr}</span>}
          </div>
          {/* 제약 목록 */}
          {constraints.length > 0 ? (
            <div className="flex flex-col gap-1.5">
              {constraints.map((c) =>
                editingConId === c.id ? (
                  <div key={c.id} className="flex flex-wrap items-center gap-2 rounded-md border px-2.5 py-1.5">
                    <NativeSelect
                      size="sm"
                      value={editConKind}
                      onChange={(e) => setEditConKind(e.target.value as TaskConstraint["kind"])}
                    >
                      <NativeSelectOption value="deny">{tfNow("tasks.i105", "금지")}</NativeSelectOption>
                      <NativeSelectOption value="allow">{tfNow("tasks.i106", "허용")}</NativeSelectOption>
                    </NativeSelect>
                    <Input
                      className="h-7 min-w-56 flex-1 text-sm"
                      value={editConText}
                      onChange={(e) => setEditConText(e.target.value)}
                      onKeyDown={(e) => {
                        if (e.key === "Enter") void saveEditConstraint(c);
                        if (e.key === "Escape") cancelEditConstraint();
                      }}
                      disabled={conBusy}
                      autoFocus
                    />
                    <Button
                      size="sm"
                      variant="ghost"
                      className="h-6 shrink-0 px-1.5"
                      disabled={conBusy || !editConText.trim()}
                      onClick={() => void saveEditConstraint(c)}
                    >
                      <CheckIcon className="size-3.5 text-success" />
                    </Button>
                    <Button
                      size="sm"
                      variant="ghost"
                      className="h-6 shrink-0 px-1.5"
                      disabled={conBusy}
                      onClick={cancelEditConstraint}
                    >
                      <XIcon className="size-3.5" />
                    </Button>
                  </div>
                ) : (
                  <div key={c.id} className="flex items-center gap-2 rounded-md border px-2.5 py-1.5 text-sm">
                    <span
                      className={`shrink-0 rounded px-1.5 py-0.5 text-xs ${
                        c.kind === "allow" ? "bg-success/15 text-success" : "bg-destructive/15 text-destructive"
                      }`}
                    >
                      {c.kind === "allow" ? tfNow("tasks.i106", "허용") : tfNow("tasks.i105", "금지")}
                    </span>
                    <span className="min-w-0 flex-1 break-words">{c.text}</span>
                    <Button
                      size="sm"
                      variant="ghost"
                      className="h-6 shrink-0 px-1.5"
                      disabled={conBusy}
                      onClick={() => startEditConstraint(c)}
                    >
                      <PencilIcon className="size-3.5" />
                    </Button>
                    <Button
                      size="sm"
                      variant="ghost"
                      className="h-6 shrink-0 px-1.5"
                      disabled={conBusy}
                      onClick={() => void removeConstraint(c)}
                    >
                      <Trash2Icon className="size-3.5 text-destructive" />
                    </Button>
                  </div>
                ),
              )}
            </div>
          ) : (
            <p className="text-muted-foreground text-sm">
              {tfNow("tasks.i636", "현재 운영상의 제약은 없습니다. 작업을 생성하면 설명/목표에서 자동으로 추출됩니다. 여기에서 수동으로 추가, 삭제, 수정하여 \"허용/금지되는 작업\"을 정의할 수도 있습니다.")}
            </p>
          )}
        </CardContent>
      </Card>
      <TaskInterceptRulesCard taskId={taskId} />
      {coverage?.enabled && coverage.scope_rows > 0 && (
        <Card>
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <TargetIcon className="size-4 text-success" /> {t("ov.coverageTitle")}
              <span className="font-normal text-muted-foreground text-xs">
                {tfNow("tasks.i108", "(대략적 추정, 참고용)")}
              </span>
            </CardTitle>
          </CardHeader>
          <CardContent className="flex flex-col gap-3">
            <div className="flex items-baseline gap-3">
              <span className="font-semibold text-2xl tabular-nums">
                {coverage.pct != null ? `${Math.round(coverage.pct * 100)}%` : "—"}
              </span>
              <span className="text-muted-foreground text-sm">
                {t("ov.tested")} {coverage.tested} / {t("ov.inScope")} {coverage.denominator}
              </span>
            </div>
            {coverage.pct != null && <Progress value={Math.round(coverage.pct * 100)} />}
            {coverage.by_type.length > 0 && (
              <div className="flex flex-wrap gap-1.5 text-xs">
                {coverage.by_type.map((b) => (
                  <span key={b.type} className="rounded bg-muted px-1.5 py-0.5">
                    <span className="text-muted-foreground">{b.type}</span>{" "}
                    <span className="font-medium tabular-nums">
                      {b.tested}/{b.total}
                    </span>
                  </span>
                ))}
              </div>
            )}
          </CardContent>
        </Card>
      )}
      {/* LLM Token 사용량: 모델별로 묶으며 데이터는 llm_records에서 온다(LLM 녹화를 켜야 함). */}
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-base">
            <CoinsIcon className="size-4 text-warning" /> {t("ov.tokenTitle")}
            <span className="font-normal text-muted-foreground text-xs">
              {tfNow("tasks.i637", "(모델별 통계)")}
              {tokenTotals.calls > 0 ? tfNow("tasks.i109", ", 총 {calls}회 호출", { calls: tokenTotals.calls }) : ""}）
            </span>
          </CardTitle>
        </CardHeader>
        <CardContent className="flex flex-col gap-3">
          {modelTokens.length > 0 ? (
            <>
              {/* 합계 개요 */}
              <div className="flex flex-wrap items-baseline gap-x-4 gap-y-1 text-sm">
                <span className="tabular-nums">
                  <span className="text-muted-foreground">{tfNow("sessions.in", "입력")} </span>
                  <span className="font-semibold">{fmtTokens(tokenTotals.input)}</span>
                </span>
                <span className="tabular-nums">
                  <span className="text-muted-foreground">{tfNow("sessions.out", "출력")} </span>
                  <span className="font-semibold">{fmtTokens(tokenTotals.output)}</span>
                </span>
                <span className="tabular-nums">
                  <span className="text-muted-foreground">{tfNow("dashboard.cacheRead", "캐시 읽기")} </span>
                  <span className="font-semibold">{fmtTokens(tokenTotals.cacheRead)}</span>
                </span>
                <span className="tabular-nums">
                  <span className="text-muted-foreground">{tfNow("dashboard.cacheHitRate", "캐시 적중률")} </span>
                  <span className="font-semibold text-success">
                    {cacheHitRate(tokenTotals.cacheRead, tokenTotals.input)}
                  </span>
                </span>
              </div>
              {/* 모델별 상세 표 */}
              <div className="overflow-x-auto">
                <table className="w-full text-sm">
                  <thead>
                    <tr className="border-b text-left text-muted-foreground text-xs">
                      <th className="py-1.5 pr-3 font-medium">{tfNow("tasks.i110", "모델")}</th>
                      <th className="py-1.5 pr-3 text-right font-medium">{tfNow("tasks.i111", "호출")}</th>
                      <th className="py-1.5 pr-3 text-right font-medium">{tfNow("sessions.in", "입력")}</th>
                      <th className="py-1.5 pr-3 text-right font-medium">{tfNow("sessions.out", "출력")}</th>
                      <th className="py-1.5 pr-3 text-right font-medium">{tfNow("dashboard.cacheRead", "캐시 읽기")}</th>
                      <th className="py-1.5 text-right font-medium">{tfNow("tasks.i112", "적중률")}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {modelTokens.map((m) => (
                      <tr key={m.model} className="border-b last:border-0">
                        <td className="max-w-[16rem] truncate py-1.5 pr-3 font-mono text-xs" title={m.model}>
                          {m.model}
                        </td>
                        <td className="py-1.5 pr-3 text-right tabular-nums">{m.calls}</td>
                        <td className="py-1.5 pr-3 text-right tabular-nums">{fmtTokens(m.input_tokens)}</td>
                        <td className="py-1.5 pr-3 text-right tabular-nums">{fmtTokens(m.output_tokens)}</td>
                        <td className="py-1.5 pr-3 text-right tabular-nums">{fmtTokens(m.cache_read_tokens)}</td>
                        <td className="py-1.5 text-right text-success tabular-nums">
                          {cacheHitRate(m.cache_read_tokens, m.input_tokens)}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </>
          ) : (
            <p className="text-muted-foreground text-sm">
              {tfNow("tasks.i113", "LLM 사용량 없음(호출 미발생 또는 기록 작성 중).")}
            </p>
          )}
        </CardContent>
      </Card>
      {/* 테스트 범위: 커버리지 분모 + 인가 경계. 수동으로 추가/삭제할 수 있다. */}
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-base">
            <ShieldCheckIcon className="size-4 text-success" /> {t("ov.scopeTitle")}
            <span className="font-normal text-muted-foreground text-xs">
              {tfNow("tasks.i638", "(커버리지 분모 + 승인 경계, 합계")} {scope.length} {tfNow("traffic.totalUnit", "건")}
              {scope.some((s) => s.state === "pending" && s.task_id.toString() === taskId)
                ? tfNow("tasks.i114", ", {length}개 승인 대기", {
                    length: scope.filter((s) => s.state === "pending" && s.task_id.toString() === taskId).length,
                  })
                : ""}
              ）
            </span>
          </CardTitle>
        </CardHeader>
        <CardContent className="flex flex-col gap-3">
          {/* 추가 폼 */}
          <div className="flex flex-wrap items-center gap-2">
            <NativeSelect
              size="sm"
              value={scopeKind}
              onChange={(e) => setScopeKind(e.target.value as TaskScopeRow["kind"])}
            >
              <NativeSelectOption value="root_domain">
                {tfNow("dashboard.asset.rootDomain", "루트 도메인")}
              </NativeSelectOption>
              <NativeSelectOption value="subdomain">{tfNow("dashboard.asset.subdomain", "서브도메인")}</NativeSelectOption>
              <NativeSelectOption value="ip">IP</NativeSelectOption>
              <NativeSelectOption value="cidr">{tfNow("tasks.i094", "네트워크 대역")}</NativeSelectOption>
              <NativeSelectOption value="icp">ICP</NativeSelectOption>
              <NativeSelectOption value="keyword">{tfNow("tasks.i095", "키워드")}</NativeSelectOption>
              <NativeSelectOption value="company">{tfNow("tasks.i068", "회사")}</NativeSelectOption>
            </NativeSelect>
            <Input
              className="h-7 w-56 text-sm"
              placeholder={
                scopeKind === "company"
                  ? tfNow("tasks.i115", "회사명 또는 id")
                  : scopeKind === "ip" || scopeKind === "cidr"
                    ? tfNow("tasks.i116", "예: 10.0.0.1 또는 10.0.0.0/24")
                    : scopeKind === "icp"
                      ? tfNow("tasks.i117", "예: 123-45-67890")
                      : scopeKind === "keyword"
                        ? tfNow("tasks.i118", "예: 기업명 키워드")
                        : tfNow("tasks.i119", "예: example.com")
              }
              value={scopeValueInput}
              onChange={(e) => setScopeValueInput(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter") void addScope();
              }}
              disabled={scopeBusy}
            />
            <Button
              size="sm"
              variant="outline"
              disabled={scopeBusy || !scopeValueInput.trim()}
              onClick={() => void addScope()}
            >
              <PlusIcon className="size-3.5" /> {tfNow("ntf.i102", "추가")}
            </Button>
            {scopeErr && <span className="text-destructive text-xs">{scopeErr}</span>}
          </div>
          {/* 범위 목록 */}
          {scope.length > 0 ? (
            <div className="flex flex-col gap-1.5">
              {scope.map((row) => (
                <div key={row.id} className="flex items-center gap-2 rounded-md border px-2.5 py-1.5 text-sm">
                  <span className="shrink-0 rounded bg-muted px-1.5 py-0.5 text-muted-foreground text-xs">
                    {SCOPE_KIND_LABELS[row.kind]}
                  </span>
                  <span className="min-w-0 flex-1 truncate font-mono text-xs">{scopeValue(row)}</span>
                  <span className="shrink-0 text-muted-foreground text-xs">{SCOPE_SOURCE_LABELS[row.source]}</span>
                  <span
                    className={
                      row.state === "pending"
                        ? "shrink-0 text-warning text-xs"
                        : row.state === "rejected"
                          ? "shrink-0 text-destructive text-xs"
                          : row.state === "coverage"
                            ? "shrink-0 text-muted-foreground text-xs"
                            : "shrink-0 text-success text-xs"
                    }
                  >
                    {SCOPE_STATE_LABELS[row.state ?? "approved"]}
                  </span>
                  {row.state === "pending" && row.task_id.toString() === taskId ? (
                    <>
                      <Button
                        size="sm"
                        variant="outline"
                        className="h-6 shrink-0 px-1.5 text-xs"
                        disabled={scopeBusy}
                        onClick={() => void reviewScope(row, true)}
                      >
                        {tfNow("assets.approve", "승인")}
                      </Button>
                      <Button
                        size="sm"
                        variant="ghost"
                        className="h-6 shrink-0 px-1.5 text-destructive text-xs"
                        disabled={scopeBusy}
                        onClick={() => void reviewScope(row, false)}
                      >
                        {tfNow("assets.reject", "거부")}
                      </Button>
                    </>
                  ) : null}
                  {row.task_id.toString() === taskId ? (
                    <Button
                      size="sm"
                      variant="ghost"
                      className="h-6 shrink-0 px-1.5"
                      onClick={() => void removeScope(row)}
                    >
                      <Trash2Icon className="size-3.5 text-destructive" />
                    </Button>
                  ) : (
                    <span className="shrink-0 text-muted-foreground text-xs">{tfNow("tasks.i120", "상속")}</span>
                  )}
                </div>
              ))}
            </div>
          ) : (
            <p className="text-muted-foreground text-sm">
              {tfNow("tasks.i121", "테스트 범위 없음 — 추가 시 자산 커버리지의 분모가 됩니다.")}
            </p>
          )}
        </CardContent>
      </Card>
      {/* S1b: 범위 밖 자산 격리 구역 */}
      {quarantine.length > 0 && (
        <Card>
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <ShieldAlertIcon className="size-4 text-warning" /> {tfNow("tasks.i639", "자산 격리 구역")}
              <span className="font-normal text-muted-foreground text-xs">
                （{quarantine.length} {tfNow("tasks.i640", "이 작업과 연결되지 않은 국경 간 자산)")}
              </span>
            </CardTitle>
            <CardDescription>
              {tfNow("tasks.i641", "이러한 자산은 글로벌 자산으로만 등록되며 본 업무의 적용 범위 및 배포에는 참여하지 않습니다. 정말 대상이라면 먼저 \"테스트 범위\"에서 신청하시고 승인을 기다리신 후 에이전트가 재등록을 하도록 해주세요.")}
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col gap-1.5">
            {quarantine.map((q) => (
              <div key={q.id} className="flex items-center gap-2 rounded-md border px-2.5 py-1.5 text-sm">
                <span className="shrink-0 rounded bg-muted px-1.5 py-0.5 text-muted-foreground text-xs">
                  {q.asset_type}
                </span>
                <span className="min-w-0 flex-1 truncate font-mono text-xs" title={q.reason}>
                  {q.asset_label}
                </span>
                <span className="shrink-0 text-muted-foreground text-xs">{q.tool}</span>
                <Button
                  size="sm"
                  variant="ghost"
                  className="h-6 shrink-0 px-1.5"
                  onClick={() => void dismissQuarantine(q)}
                >
                  <Trash2Icon className="size-3.5 text-destructive" />
                </Button>
              </div>
            ))}
          </CardContent>
        </Card>
      )}
      {/* S2 게이트 4: 범위 이탈 기록(범위 게이트가 차단한 시도이며 표시/교정에만 사용) */}
      <TaskScopeViolationsCard taskId={taskId} />
      {/* 가드 감사: PreToolUse 차단 감사 + Observer/G5 도구 결과 귀인 카운트 */}
      <TaskGuardAuditCard taskId={taskId} />
      {/* 자율 진행 이벤트 타임라인(개요에 들어올 때 한 번 가져오며 폴링하지 않음) */}
      <TaskAutopilotEventsCard taskId={taskId} />
      {/* Heartbeat */}
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-base">
            <ActivityIcon className="size-4 text-info" /> {tfNow("tasks.i642", "하트비트")}
          </CardTitle>
        </CardHeader>
        <CardContent className="grid grid-cols-2 gap-4 sm:grid-cols-4">
          <div>
            <div className="text-muted-foreground text-xs">{tfNow("tasks.i122", "엔진 상태")}</div>
            <StatusBadge
              domain="engine"
              value={stats?.engine_mode ?? task?.engine_mode ?? "idle"}
              dot
              className="mt-1"
            />
          </div>
          <div>
            <div className="text-muted-foreground text-xs">{tfNow("tasks.runningWorkersCol", "실행 중 워커")}</div>
            <div className="mt-1 font-semibold text-lg tabular-nums">{running.length}</div>
          </div>
          <div>
            <div className="text-muted-foreground text-xs">{tfNow("dashboard.lastActivityCol", "최근 활동")}</div>
            <div className="mt-1 inline-flex items-center gap-1 text-sm">
              <ClockIcon className="size-3.5" />
              {task?.last_activity ? new Date(task.last_activity).toLocaleTimeString("zh-CN") : "—"}
            </div>
          </div>
          <div>
            <div className="text-muted-foreground text-xs">
              {tfNow("nav.domain.targets", "표적")} {task?.goals_met ?? 0}/{task?.goals_total ?? 0}
            </div>
            <Progress value={goalsPct} className="mt-2" />
          </div>
          {task?.completed_unix && task.completed_unix > 0 ? (
            <div>
              <div className="text-muted-foreground text-xs">{tfNow("tasks.i123", "완료 시각")}</div>
              <div className="mt-1 inline-flex items-center gap-1 text-sm">
                <ClockIcon className="size-3.5" />
                {new Date(task.completed_unix * 1000).toLocaleString("zh-CN")}
              </div>
            </div>
          ) : null}
        </CardContent>
      </Card>

      {/* Work set */}
      <div className="grid grid-cols-1 gap-4 lg:grid-cols-3">
        <Card>
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-sm">
              <TargetIcon className="size-4" /> {tfNow("tasks.i643", "지속적인 인텐트")}
            </CardTitle>
          </CardHeader>
          <CardContent className="flex flex-col gap-2">
            {running.slice(0, 6).map((i) => (
              <div key={i.id} className="flex items-center gap-2 text-sm">
                <StatusBadge domain="intent" value={i.state} />
                <span className="min-w-0 flex-1 truncate">{i.payload}</span>
              </div>
            ))}
            {running.length === 0 && (
              <p className="text-muted-foreground text-sm">{tfNow("tasks.i124", "진행 중인 인텐트 없음")}</p>
            )}
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-sm">
              <AlertTriangleIcon className="size-4 text-warning" /> {tfNow("tasks.i644", "주의가 필요하다")}
            </CardTitle>
          </CardHeader>
          <CardContent className="grid grid-cols-2 gap-3 text-sm">
            <div>
              <div className="font-semibold text-2xl text-destructive tabular-nums">{taskFindings.length}</div>
              <div className="text-muted-foreground text-xs">{tfNow("tasks.i125", "발견(모든 상태)")}</div>
            </div>
            <div>
              <div className="font-semibold text-2xl text-info tabular-nums">{running.length}</div>
              <div className="text-muted-foreground text-xs">{tfNow("status.intent.running", "실행 중")}</div>
            </div>
            <div>
              <div className="font-semibold text-2xl tabular-nums">{open.length}</div>
              <div className="text-muted-foreground text-xs">{tfNow("tasks.i126", "frontier 수령 대기")}</div>
            </div>
            <div>
              <div className="font-semibold text-2xl text-destructive tabular-nums">{blocked.length}</div>
              <div className="text-muted-foreground text-xs">{tfNow("tasks.i127", "오류 인텐트")}</div>
            </div>
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-sm">
              <BugIcon className="size-4 text-destructive" /> {tfNow("tasks.i645", "최근에 발견된")}
            </CardTitle>
          </CardHeader>
          <CardContent className="flex flex-col gap-2">
            {taskFindings.slice(0, 6).map((f) => (
              <div key={f.id} className="flex items-center gap-2 text-sm">
                <StatusBadge domain="severity" value={f.severity} dot />
                <span className="min-w-0 flex-1 truncate">{f.summary}</span>
              </div>
            ))}
            {taskFindings.length === 0 && (
              <p className="text-muted-foreground text-sm">{tfNow("dashboard.noFindings", "발견 없음")}</p>
            )}
          </CardContent>
        </Card>
      </div>

      {/* Blocked intents — 오류가 나거나 차단된(예: LLM 네트워크 문제) 인텐트이며 한 번에 재실행할 수 있다. open으로 되돌리면
          worker가 다시 가져가 처음부터 실행한다(그래프에 이미 기록한 데이터는 유지). 작업이 이미 종료/일시중지 상태면 자동으로 다시 활성화된다. */}
      {blocked.length > 0 && (
        <Card className="border-destructive/30">
          <CardHeader className="flex-row items-center justify-between gap-2 space-y-0">
            <CardTitle className="flex items-center gap-2 text-sm">
              <AlertTriangleIcon className="size-4 text-destructive" /> {tfNow("tasks.i646", "차단/잘못된 인텐트")}
              <span className="font-normal text-muted-foreground text-xs">{tfNow("tasks.i647", "(흔한")} {blocked.length} {tfNow("tasks.i648", "기사, 재방송 가능)")}</span>
            </CardTitle>
            <Button size="sm" variant="outline" disabled={rerunning.has("__all__")} onClick={() => void rerunAll()}>
              <RefreshCwIcon className={`size-3.5 ${rerunning.has("__all__") ? "animate-spin" : ""}`} />
              {tfNow("tasks.i649", "모든 재방송")}
            </Button>
          </CardHeader>
          <CardContent className="flex flex-col gap-2">
            {blocked.slice(0, 20).map((i) => (
              <div key={i.id} className="flex items-center gap-2 text-sm">
                <StatusBadge domain="intent" value={i.state} />
                <span className="min-w-0 flex-1 truncate">{i.payload}</span>
                <Button
                  size="sm"
                  variant="ghost"
                  className="h-7 shrink-0 px-2 text-xs"
                  disabled={rerunning.has(i.id)}
                  onClick={() => void rerunOne(i.id)}
                >
                  <RefreshCwIcon className={`size-3 ${rerunning.has(i.id) ? "animate-spin" : ""}`} />
                  {tfNow("tasks.i650", "재방송")}
                </Button>
              </div>
            ))}
            {blocked.length > 20 && (
              <p className="text-muted-foreground text-xs">
                {tfNow("tasks.i651", "처음 20개 항목만 표시됩니다. 나머지 항목을 처리하려면 \"모두 다시 실행\"을 클릭하세요.")} {blocked.length - 20} {tfNow("tasks.i652", "조각.")}
              </p>
            )}
          </CardContent>
        </Card>
      )}

      {/* Stat cards */}
      <div className="grid grid-cols-2 gap-4 lg:grid-cols-3">
        <StatCard
          label={tfNow("tasks.i128", "수령 대기 인텐트")}
          value={open.length}
          icon={ShieldCheckIcon}
          sub={tfNow("tasks.i129", "frontier 오픈")}
        />
        <StatCard
          label={tfNow("tasks.i130", "확정 발견")}
          value={taskFindings.length}
          icon={BugIcon}
          sub={tfNow("tasks.i131", "이 작업")}
        />
        <StatCard
          label={tfNow("tasks.i132", "인텐트 총수")}
          value={intents.length}
          icon={AlertTriangleIcon}
          sub={tfNow("tasks.i133", "이 작업의 모든 인텐트")}
        />
      </div>
    </div>
  );
}

// relTimeStr은 RFC3339/unix를 상대 시간(방금/N분 전/N시간 전/N일 전)으로 렌더링하며,
// 파싱에 실패하면 빈 문자열로 폴백한다(자리표시자는 호출자가 정함).
function relTimeStr(ts: string | number): string {
  const ms = typeof ts === "number" ? ts * 1000 : Date.parse(ts);
  if (!Number.isFinite(ms) || ms <= 0) return "";
  const sec = Math.max(0, (Date.now() - ms) / 1000);
  if (sec < 60) return "방금";
  if (sec < 3600) return `${Math.floor(sec / 60)}분 전`;
  if (sec < 86400) return `${Math.floor(sec / 3600)}시간 전`;
  return `${Math.floor(sec / 86400)}일 전`;
}

// 범위 이탈을 잡은 게이트의 출처 라벨(백엔드 db.ScopeViolation 상수에 대응).
const SCOPE_VIOLATION_KIND_LABELS: Record<string, string> = {
  egress_gate: "출구 게이트",
  http_scope: "HTTP 범위",
  asset_quarantine: "자산 격리",
  intent_anchor: "인텐트 앵커",
};

// TaskScopeViolationsCard는 S2 게이트 4의 범위 이탈 기록을 보여 준다. 최근 24시간 카운트 + 최근 몇 건
// (시간 + 요약). 데이터는 작업 프로세스 안에서 늘기만 하므로 개요에 들어올 때 한 번만 가져오면 되고 폴링하지 않는다.
function TaskScopeViolationsCard({ taskId }: { taskId: string }) {
  const [rows, setRows] = React.useState<TaskScopeViolation[]>([]);
  const [count24h, setCount24h] = React.useState(0);
  const [loaded, setLoaded] = React.useState(false);

  React.useEffect(() => {
    let alive = true;
    api
      .taskScopeViolations(taskId)
      .then((resp) => {
        if (!alive) return;
        setRows(resp.violations ?? []);
        setCount24h(resp.count_24h ?? 0);
      })
      .catch(() => {
        // asset store가 없으면 인터페이스가 503을 반환한다. 빈 상태로 두면 된다
      })
      .finally(() => {
        if (alive) setLoaded(true);
      });
    return () => {
      alive = false;
    };
  }, [taskId]);

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2 text-base">
          <ShieldAlertIcon className="size-4 text-warning" /> 범위 이탈
          <span className="font-normal text-muted-foreground text-xs">
            (최근 24시간 {count24h}회 · 최근 기록 {rows.length}건)
          </span>
        </CardTitle>
        <CardDescription>
          범위 게이트가 차단한 시도를 방향 교정에 참고하도록 여기에 기록합니다. 차단은 항상 적용되며 범위를 벗어난 요청은 실제로 전송되지 않습니다.
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-1.5">
        {rows.length === 0 ? (
          <p className="text-muted-foreground text-sm">{loaded ? "범위 이탈 기록 없음" : "불러오는 중…"}</p>
        ) : (
          rows.slice(0, 5).map((v) => (
            <div key={v.id} className="flex items-center gap-2 rounded-md border px-2.5 py-1.5 text-sm">
              <span className="shrink-0 rounded bg-muted px-1.5 py-0.5 text-muted-foreground text-xs">
                {SCOPE_VIOLATION_KIND_LABELS[v.kind] ?? v.kind}
              </span>
              <span className="min-w-0 flex-1 truncate font-mono text-xs" title={v.detail || v.target}>
                {v.target || v.detail}
              </span>
              <span className="shrink-0 text-muted-foreground text-xs">{relTimeStr(v.created_at) || "—"}</span>
            </div>
          ))
        )}
      </CardContent>
    </Card>
  );
}

// TaskGuardAuditCard는 가드(Guard)의 PreToolUse 감사와 Observer/G5 도구 결과
// 귀인 카운트를 보여 준다. 감사 항목은 작업 프로세스 메모리에 있으며(최신이 끝, 상한 2000건), 개요에 들어올 때
// 한 번만 가져오면 되고 폴링하지 않는다.
function TaskGuardAuditCard({ taskId }: { taskId: string }) {
  const [entries, setEntries] = React.useState<AuditEntry[]>([]);
  const [attributions, setAttributions] = React.useState<Record<string, number>>({});
  const [loaded, setLoaded] = React.useState(false);

  React.useEffect(() => {
    let alive = true;
    api
      .audit(taskId)
      .then((resp) => {
        if (!alive) return;
        // 작업이 해석되지 않으면 백엔드가 객체 대신 빈 배열을 반환하므로 여기서 한 번 정규화한다.
        const data = Array.isArray(resp) ? {} : resp;
        setEntries(data.entries ?? []);
        setAttributions(data.attributions ?? {});
      })
      .catch(() => {
        // 무시: 일시적 오류는 빈 상태로 두고 다음에 개요에 들어올 때 재시도한다
      })
      .finally(() => {
        if (alive) setLoaded(true);
      });
    return () => {
      alive = false;
    };
  }, [taskId]);

  // 스냅샷은 「최신이 끝」이다. 최근 8건을 최신이 맨 위에 오도록 보여 준다. seq는 스냅샷의 원래 인덱스에서 가져오므로
  // 같은 초에 여러 감사가 있어도 안정적인 key를 얻는다.
  const recent = React.useMemo(
    () =>
      entries
        .map((entry, seq) => ({ entry, seq }))
        .slice(-8)
        .reverse(),
    [entries],
  );
  const blockedCount = attributions.blocked ?? 0;
  const errorCount = attributions.error ?? 0;

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2 text-base">
          <ShieldCheckIcon className="size-4 text-info" /> 가드 감사
          <span className="font-normal text-muted-foreground text-xs">(최근 도구 호출 감사 {entries.length}건)</span>
        </CardTitle>
      </CardHeader>
      <CardContent className="flex flex-col gap-2">
        <div className="flex flex-wrap items-center gap-2 text-sm">
          <span className="text-muted-foreground text-xs">도구 호출 귀인(Observer/G5)</span>
          <Badge variant="destructive" className="font-mono text-[11px]">
            blocked × {blockedCount}
          </Badge>
          <Badge variant="outline" className="font-mono text-[11px]">
            error × {errorCount}
          </Badge>
        </div>
        {recent.length === 0 ? (
          <p className="text-muted-foreground text-sm">{loaded ? "감사 기록 없음" : "불러오는 중…"}</p>
        ) : (
          <div className="flex flex-col">
            {recent.map(({ entry, seq }) => (
              <div
                key={seq}
                className="flex items-center gap-2 border-b py-1.5 font-mono text-xs last:border-b-0"
              >
                <span className="shrink-0 text-muted-foreground">{relTimeStr(entry.ts) || "—"}</span>
                <Badge
                  variant={entry.action === "block" ? "destructive" : "secondary"}
                  className="shrink-0 px-1.5 text-[10px]"
                >
                  {entry.action === "block" ? "차단" : "허용"}
                </Badge>
                <span className="shrink-0">{entry.tool}</span>
                <span className="min-w-0 flex-1 truncate" title={entry.command ? `${entry.command} — ${entry.reason ?? ""}` : entry.reason}>
                  {entry.reason || entry.command || "—"}
                </span>
              </div>
            ))}
            {entries.length > 8 && (
              <p className="text-muted-foreground text-xs">최근 8건만 표시합니다(메모리 스냅샷 총 {entries.length}건).</p>
            )}
          </div>
        )}
      </CardContent>
    </Card>
  );
}

// 자율 진행 이벤트의 기록 출처 라벨(백엔드 InsertAutopilotEvent의 kind에 대응).
const AUTOPILOT_KIND_LABELS: Record<string, string> = {
  stall_nudge: "정체 재계획",
  deadline_extended: "deadline 연장",
  extend_goals: "목표 미달 추가 라운드",
  settle_suppressed: "마무리 억제",
};

// TaskAutopilotEventsCard는 자율 진행(autopilot)의 결정 타임라인을 보여 준다. 정체 시 재계획 /
// deadline 연장 등의 기록이다. 백엔드는 시간 역순으로 반환하며, 여기서 시간순으로 뒤집어 처음부터 읽게 한다. 개요에
// 들어올 때 한 번 가져오고 폴링하지 않는다(이벤트 빈도가 낮아 개요에 다시 들어오면 최신을 볼 수 있음).
function TaskAutopilotEventsCard({ taskId }: { taskId: string }) {
  const [events, setEvents] = React.useState<AutopilotEvent[]>([]);
  const [loaded, setLoaded] = React.useState(false);

  React.useEffect(() => {
    let alive = true;
    api
      .taskAutopilotEvents(taskId)
      .then(setEvents)
      .catch(() => {
        // PG가 없으면 인터페이스가 오류를 낸다. 빈 상태로 두면 된다
      })
      .finally(() => {
        if (alive) setLoaded(true);
      });
    return () => {
      alive = false;
    };
  }, [taskId]);

  // 역순 입력을 시간순으로 뒤집어 표시한다(가장 이른 것이 맨 위).
  const chronological = React.useMemo(() => [...events].reverse(), [events]);

  return (
    <Card>
      <Collapsible>
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-base">
            <BotIcon className="size-4 text-primary" /> 자율 진행 이벤트
            <span className="font-normal text-muted-foreground text-xs">
              (총 {events.length}건: 정체 재계획 / deadline 연장 등 결정 기록)
            </span>
            <CollapsibleTrigger asChild>
              <Button variant="ghost" size="sm" className="ml-auto h-7 gap-1 px-2">
                <ChevronDownIcon className="size-3.5" /> 펼치기
              </Button>
            </CollapsibleTrigger>
          </CardTitle>
        </CardHeader>
        <CollapsibleContent>
          <CardContent className="flex flex-col">
            {chronological.length === 0 ? (
              <p className="text-muted-foreground text-sm">{loaded ? "이벤트 없음" : "불러오는 중…"}</p>
            ) : (
              chronological.map((ev) => (
                <div key={ev.id} className="flex items-start gap-2 border-b py-1.5 font-mono text-xs last:border-b-0">
                  <span className="shrink-0 text-muted-foreground">{relTimeStr(ev.created_at) || "—"}</span>
                  <span className="shrink-0 rounded bg-muted px-1.5 py-0.5">
                    {AUTOPILOT_KIND_LABELS[ev.kind] ?? ev.kind}
                  </span>
                  <span className="min-w-0 flex-1 break-words">{ev.detail}</span>
                </div>
              ))
            )}
          </CardContent>
        </CollapsibleContent>
      </Collapsible>
    </Card>
  );
}

const TASK_RULE_KIND_OPTIONS: { value: AssetInterceptKind; label: string; placeholder: string }[] = [
  { value: "exact_domain", label: tfNow("tasks.i134", "도메인(정확히)"), placeholder: "example.com" },
  { value: "exact_ip", label: tfNow("tasks.i135", "IP(정확히)"), placeholder: "203.0.113.10" },
  { value: "exact_url", label: tfNow("tasks.i136", "URL(정확히)"), placeholder: "https://example.com/login" },
  { value: "fuzzy_domain", label: tfNow("tasks.i137", "도메인(퍼지)"), placeholder: ".example" },
  { value: "fuzzy_ip", label: tfNow("tasks.i138", "IP(퍼지)"), placeholder: "203.0.113." },
  { value: "fuzzy_url", label: tfNow("tasks.i139", "URL(퍼지)"), placeholder: "/admin" },
  { value: "cidr", label: tfNow("tasks.i140", "CIDR 대역"), placeholder: "192.168.0.0/16" },
];

const TASK_RULE_KIND_LABEL: Record<AssetInterceptKind, string> = Object.fromEntries(
  TASK_RULE_KIND_OPTIONS.map((o) => [o.value, o.label]),
) as Record<AssetInterceptKind, string>;

// TaskInterceptRulesCard는 작업 상세 개요에서 「작업 수준 자산 차단 / 허용 규칙」을 관리한다.
// 목록 + 추가 + 인라인 편집 + 삭제 + 활성화 스위치. 규칙은 이 작업에만 적용되며 전역 표에는 들어가지 않는다.
function TaskInterceptRulesCard({ taskId }: { taskId: string }) {
  const [rules, setRules] = React.useState<AssetInterceptRule[]>([]);
  const [busy, setBusy] = React.useState(false);
  const [err, setErr] = React.useState("");
  const [newAction, setNewAction] = React.useState<"block" | "allow">("block");
  const [newKind, setNewKind] = React.useState<AssetInterceptKind>("fuzzy_domain");
  const [newPattern, setNewPattern] = React.useState("");
  const [newNote, setNewNote] = React.useState("");
  const [editId, setEditId] = React.useState<number | null>(null);
  const [editAction, setEditAction] = React.useState<"block" | "allow">("block");
  const [editKind, setEditKind] = React.useState<AssetInterceptKind>("fuzzy_domain");
  const [editPattern, setEditPattern] = React.useState("");
  const [editNote, setEditNote] = React.useState("");

  const load = React.useCallback(async () => {
    try {
      setRules(await api.taskInterceptRules(taskId));
    } catch {
      // 일시적 오류는 무시한다
    }
  }, [taskId]);

  React.useEffect(() => {
    void load();
  }, [load]);

  async function add() {
    if (!newPattern.trim()) return;
    setBusy(true);
    setErr("");
    try {
      await api.createTaskInterceptRule(taskId, {
        action: newAction,
        kind: newKind,
        pattern: newPattern.trim(),
        note: newNote.trim(),
        enabled: true,
      });
      setNewPattern("");
      setNewNote("");
      await load();
    } catch (e) {
      setErr((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  function startEdit(r: AssetInterceptRule) {
    setEditId(r.id);
    setEditAction(r.action ?? "block");
    setEditKind(r.kind);
    setEditPattern(r.pattern);
    setEditNote(r.note);
    setErr("");
  }

  async function saveEdit(r: AssetInterceptRule) {
    if (!editPattern.trim()) return;
    setBusy(true);
    setErr("");
    try {
      await api.updateTaskInterceptRule(taskId, r.id, {
        action: editAction,
        kind: editKind,
        pattern: editPattern.trim(),
        note: editNote.trim(),
        enabled: r.enabled,
      });
      setEditId(null);
      await load();
    } catch (e) {
      setErr((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  async function remove(r: AssetInterceptRule) {
    setRules((prev) => prev.filter((x) => x.id !== r.id));
    try {
      await api.deleteTaskInterceptRule(taskId, r.id);
    } catch {
      await load();
    }
  }

  async function toggle(r: AssetInterceptRule) {
    setRules((prev) => prev.map((x) => (x.id === r.id ? { ...x, enabled: !x.enabled } : x)));
    try {
      await api.toggleTaskInterceptRule(taskId, r.id, !r.enabled);
    } catch {
      await load();
    }
  }

  const placeholder = TASK_RULE_KIND_OPTIONS.find((o) => o.value === newKind)?.placeholder ?? "";

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2 text-base">
          <ShieldCheckIcon className="size-4 text-sky-500" /> {tfNow("tasks.i653", "작업 수준 자산 차단/허용")}
          <span className="font-normal text-muted-foreground text-xs">
            {tfNow("tasks.i654", "(이 작업만 적용되며 글로벌 상황에 진입하지 않습니다. 먼저 차단한 후 허용합니다.")} {rules.length} {tfNow("findings.i121", "건)")}
          </span>
        </CardTitle>
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        {/* 추가 폼 */}
        <div className="flex flex-wrap items-center gap-2">
          <NativeSelect size="sm" value={newAction} onChange={(e) => setNewAction(e.target.value as "block" | "allow")}>
            <NativeSelectOption value="block">{tfNow("status.audit.block", "차단")}</NativeSelectOption>
            <NativeSelectOption value="allow">{tfNow("tasks.i106", "허용")}</NativeSelectOption>
          </NativeSelect>
          <NativeSelect size="sm" value={newKind} onChange={(e) => setNewKind(e.target.value as AssetInterceptKind)}>
            {TASK_RULE_KIND_OPTIONS.map((o) => (
              <NativeSelectOption key={o.value} value={o.value}>
                {o.label}
              </NativeSelectOption>
            ))}
          </NativeSelect>
          <Input
            className="h-7 min-w-56 flex-1 text-sm"
            placeholder={placeholder}
            value={newPattern}
            onChange={(e) => setNewPattern(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter") void add();
            }}
            disabled={busy}
          />
          <Input
            className="h-7 w-36 text-sm"
            placeholder={tfNow("tasks.i141", "메모(선택)")}
            value={newNote}
            onChange={(e) => setNewNote(e.target.value)}
            disabled={busy}
          />
          <Button size="sm" variant="outline" disabled={busy || !newPattern.trim()} onClick={() => void add()}>
            <PlusIcon className="size-3.5" /> {tfNow("ntf.i102", "추가")}
          </Button>
          {err && <span className="text-red-500 text-xs">{err}</span>}
        </div>
        {/* 규칙 목록 */}
        {rules.length > 0 ? (
          <div className="flex flex-col gap-1.5">
            {rules.map((r) =>
              editId === r.id ? (
                <div key={r.id} className="flex flex-wrap items-center gap-2 rounded-md border px-2.5 py-1.5">
                  <NativeSelect
                    size="sm"
                    value={editAction}
                    onChange={(e) => setEditAction(e.target.value as "block" | "allow")}
                  >
                    <NativeSelectOption value="block">{tfNow("status.audit.block", "차단")}</NativeSelectOption>
                    <NativeSelectOption value="allow">{tfNow("tasks.i106", "허용")}</NativeSelectOption>
                  </NativeSelect>
                  <NativeSelect
                    size="sm"
                    value={editKind}
                    onChange={(e) => setEditKind(e.target.value as AssetInterceptKind)}
                  >
                    {TASK_RULE_KIND_OPTIONS.map((o) => (
                      <NativeSelectOption key={o.value} value={o.value}>
                        {o.label}
                      </NativeSelectOption>
                    ))}
                  </NativeSelect>
                  <Input
                    className="h-7 min-w-56 flex-1 text-sm"
                    value={editPattern}
                    onChange={(e) => setEditPattern(e.target.value)}
                    onKeyDown={(e) => {
                      if (e.key === "Enter") void saveEdit(r);
                      if (e.key === "Escape") setEditId(null);
                    }}
                    disabled={busy}
                    autoFocus
                  />
                  <Input
                    className="h-7 w-36 text-sm"
                    placeholder={tfNow("tasks.i141", "메모(선택)")}
                    value={editNote}
                    onChange={(e) => setEditNote(e.target.value)}
                    disabled={busy}
                  />
                  <Button
                    size="sm"
                    variant="ghost"
                    className="h-6 shrink-0 px-1.5"
                    disabled={busy || !editPattern.trim()}
                    onClick={() => void saveEdit(r)}
                  >
                    <CheckIcon className="size-3.5 text-emerald-500" />
                  </Button>
                  <Button
                    size="sm"
                    variant="ghost"
                    className="h-6 shrink-0 px-1.5"
                    disabled={busy}
                    onClick={() => setEditId(null)}
                  >
                    <XIcon className="size-3.5" />
                  </Button>
                </div>
              ) : (
                <div key={r.id} className="flex items-center gap-2 rounded-md border px-2.5 py-1.5 text-sm">
                  <span
                    className={`shrink-0 rounded px-1.5 py-0.5 text-xs ${
                      r.action === "allow"
                        ? "bg-emerald-500/15 text-emerald-600 dark:text-emerald-400"
                        : "bg-red-500/15 text-red-600 dark:text-red-400"
                    }`}
                  >
                    {r.action === "allow" ? tfNow("tasks.i106", "허용") : tfNow("status.audit.block", "차단")}
                  </span>
                  <span className="shrink-0 text-muted-foreground text-xs">{TASK_RULE_KIND_LABEL[r.kind]}</span>
                  <code className="min-w-0 flex-1 truncate rounded bg-muted px-1.5 py-0.5 text-xs">{r.pattern}</code>
                  {r.note && (
                    <span className="max-w-[120px] shrink-0 truncate text-muted-foreground text-xs">{r.note}</span>
                  )}
                  <Switch checked={r.enabled} onCheckedChange={() => void toggle(r)} />
                  <Button
                    size="sm"
                    variant="ghost"
                    className="h-6 shrink-0 px-1.5"
                    disabled={busy}
                    onClick={() => startEdit(r)}
                  >
                    <PencilIcon className="size-3.5" />
                  </Button>
                  <Button
                    size="sm"
                    variant="ghost"
                    className="h-6 shrink-0 px-1.5"
                    disabled={busy}
                    onClick={() => void remove(r)}
                  >
                    <Trash2Icon className="size-3.5 text-red-500" />
                  </Button>
                </div>
              ),
            )}
          </div>
        ) : (
          <p className="text-muted-foreground text-sm">
            {tfNow("tasks.i655", "아직 작업 수준 규칙이 없습니다. \"Intercept\"가 명중되면 테스트가 금지됩니다. \"허용\"은 화이트리스트입니다. 구성 후 이 작업은 허용된 규칙에 맞는 자산만 허용합니다(구성되지 않은 경우 화이트리스트가 활성화되지 않습니다).")}
          </p>
        )}
      </CardContent>
    </Card>
  );
}

// ── 출구 확인서(issue #39)──
// 작업이 Agent를 빌드할 때 실제로 주입한 출구 스냅샷을 보여 준다. 현재 시스템 설정도,
// 대상 측에서 실제로 관측한 값도 아니다. 카드는 읽기 전용이며 스위치나 쓰기 동작을 제공하지 않는다.
const EGRESS_KIND_LABEL: Record<string, string> = {
  recording_proxy: tfNow("tasks.i142", "기록 프록시"),
  proxy_pool: tfNow("shell.egress.source.pool", "프록시 풀"),
  global_proxy: tfNow("shell.egress.source.global", "전역 프록시"),
  direct: tfNow("shell.egress.source.direct", "직접 연결"),
  strict_block: tfNow("shell.egress.strictBlock", "엄격 출구 차단"),
};

const UA_CLASS_LABEL: Record<string, string> = {
  platform_fixed: tfNow("tasks.i143", "플랫폼 고정"),
  runtime_default: tfNow("tasks.i144", "런타임 기본값"),
  tool_own: tfNow("tasks.i145", "도구 내장"),
};

// 시스템 설정 → 프록시 풀 페이지의 STRATEGY_LABEL과 일치시켜, 확인서에 내부 열거형 문자열이 그대로 드러나지 않게 한다.
const POOL_STRATEGY_LABEL: Record<string, string> = {
  round_robin: tfNow("tasks.i146", "로테이션(가중치)"),
  sticky_host: tfNow("tasks.i147", "대상 고정(같은 대상은 같은 egress)"),
  sticky_host_random: tfNow("tasks.i148", "대상 고정(첫 회는 랜덤)"),
  random: tfNow("tasks.i149", "랜덤"),
};

function poolStrategyText(strategy?: string): string {
  if (!strategy) return tfNow("tasks.i150", "알 수 없음");
  return POOL_STRATEGY_LABEL[strategy] ?? strategy;
}

function egressBadgeVariant(kind: string): "secondary" | "destructive" | "outline" {
  if (kind === "direct" || kind === "strict_block") return "destructive";
  if (kind === "recording_proxy" || kind === "proxy_pool" || kind === "global_proxy") return "secondary";
  return "outline";
}

function egressAddressText(snapshot: TaskEgressSnapshot): string {
  const r = snapshot.egress;
  if (r.kind === "direct") return tfNow("tasks.i151", "—(직접 연결, 플랫폼 실제 IP)");
  if (r.kind === "strict_block") return tfNow("tasks.i152", "직접 연결 폴백 없음(대상 요청 빠르게 실패)");
  if (!r.parse_ok) return tfNow("tasks.i153", "프록시 주소 파싱 불가(마스킹됨)");
  return r.address || "—";
}

// SRC/크라우드 테스트 program profile 카드(v0.4.112): 작업 수준 메타데이터이며, 기본 미설정 = 동작 변화 없음.
// 저장하면 agent bundle을 invalidate하고 다음 planner/worker 조립부터 적용된다. 실행 중인 run은 중단하지 않는다.
function TaskProgramProfileCard({ taskId }: { taskId: string }) {
  const { t, tf } = useT();
  type Form = {
    platform: string;
    handle: string;
    scope: string;
    excluded: string;
    scanners: string;
    rps: string;
    dryRun: boolean;
    allowRace: boolean;
    allowedHosts: string;
    deniedHosts: string;
    windowStart: string;
    windowEnd: string;
    timezone: string;
    maxConcurrent: string;
  };
  const empty: Form = {
    platform: "",
    handle: "",
    scope: "",
    excluded: "",
    scanners: "",
    rps: "",
    dryRun: false,
    allowRace: false,
    allowedHosts: "",
    deniedHosts: "",
    windowStart: "",
    windowEnd: "",
    timezone: "",
    maxConcurrent: "",
  };
  const fromProfile = (p: ProgramProfile | null): Form => ({
    platform: p?.platform ?? "",
    handle: p?.handle ?? "",
    scope: (p?.scope ?? []).join("\n"),
    excluded: (p?.excluded ?? []).join("\n"),
    scanners: (p?.scanners_allowed ?? []).join(", "),
    rps: p?.rps ? String(p.rps) : "",
    dryRun: !!p?.dry_run,
    allowRace: !!p?.allow_race,
    allowedHosts: (p?.allowed_hosts ?? []).join("\n"),
    deniedHosts: (p?.denied_hosts ?? []).join("\n"),
    windowStart: p?.window_start ?? "",
    windowEnd: p?.window_end ?? "",
    timezone: p?.timezone ?? "",
    maxConcurrent: p?.max_concurrent ? String(p.max_concurrent) : "",
  });
  const splitLines = (s: string) =>
    s
      .split(/\r?\n/)
      .map((x) => x.trim())
      .filter(Boolean);
  const splitList = (s: string) =>
    s
      .split(/[,\n]/)
      .map((x) => x.trim())
      .filter(Boolean);

  const [form, setForm] = React.useState<Form>(empty);
  const [saved, setSaved] = React.useState<ProgramProfile | null>(null);
  const [loading, setLoading] = React.useState(true);
  const [saving, setSaving] = React.useState(false);
  const [error, setError] = React.useState(false);

  React.useEffect(() => {
    let alive = true;
    setLoading(true);
    api
      .taskProgramProfile(taskId)
      .then((r) => {
        if (!alive) return;
        setSaved(r.profile);
        setForm(fromProfile(r.profile));
        setError(false);
      })
      .catch(() => {
        if (alive) setError(true);
      })
      .finally(() => {
        if (alive) setLoading(false);
      });
    return () => {
      alive = false;
    };
  }, [taskId]);

  async function persist(profile: ProgramProfile) {
    setSaving(true);
    try {
      const r = await api.saveTaskProgramProfile(taskId, profile);
      setSaved(r.profile);
      setForm(fromProfile(r.profile));
      toast.success(
        r.profile ? tfNow("tasks.i154", "Program profile 저장됨") : tfNow("tasks.i155", "Program profile 삭제됨"),
      );
    } catch (e) {
      toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message }));
    } finally {
      setSaving(false);
    }
  }

  function save() {
    const rps = form.rps.trim() ? Number(form.rps) : 0;
    if (!Number.isFinite(rps) || rps < 0 || rps > 100) {
      toast.error(tfNow("tasks.i156", "RPS는 0–100이어야 합니다"));
      return;
    }
    const maxConcurrent = form.maxConcurrent.trim() ? Number(form.maxConcurrent) : 0;
    if (!Number.isFinite(maxConcurrent) || maxConcurrent < 0 || maxConcurrent > 32) {
      toast.error(tfNow("tasks.i157", "동시 상한은 0–32여야 합니다"));
      return;
    }
    void persist({
      platform: form.platform.trim(),
      handle: form.handle.trim(),
      scope: splitLines(form.scope),
      excluded: splitLines(form.excluded),
      scanners_allowed: splitList(form.scanners),
      allow_race: form.allowRace,
      dry_run: form.dryRun,
      rps,
      allowed_hosts: splitLines(form.allowedHosts),
      denied_hosts: splitLines(form.deniedHosts),
      window_start: form.windowStart,
      window_end: form.windowEnd,
      timezone: form.timezone.trim(),
      max_concurrent: maxConcurrent,
    });
  }

  const configured =
    !!saved &&
    (saved.platform ||
      saved.handle ||
      saved.scope?.length ||
      saved.excluded?.length ||
      saved.scanners_allowed?.length ||
      saved.allow_race ||
      saved.dry_run ||
      saved.rps ||
      saved.allowed_hosts?.length ||
      saved.denied_hosts?.length ||
      saved.window_start ||
      saved.max_concurrent);
  const platformLabel: Record<string, string> = {
    hackerone: "HackerOne",
    bugcrowd: "Bugcrowd",
    intigriti: "Intigriti",
    yeswehack: "YesWeHack",
    other: tfNow("tasks.i158", "기타"),
  };

  return (
    <Card>
      <Collapsible>
        <CardHeader>
          <CardTitle className="flex flex-wrap items-center gap-2 text-base">
            <TargetIcon className="size-4 text-primary" /> {t("ov.programProfile")}
            <Badge variant="outline">{tfNow("tasks.i159", "작업 수준")}</Badge>
            {configured ? (
              <>
                {saved?.platform ? (
                  <Badge variant="secondary">{platformLabel[saved.platform] ?? saved.platform}</Badge>
                ) : null}
                {saved?.handle ? <span className="text-muted-foreground text-sm">{saved.handle}</span> : null}
                {saved?.rps ? <Badge variant="secondary">{saved.rps} req/s</Badge> : null}
                {saved?.dry_run ? <Badge variant="destructive">dry-run</Badge> : null}
                {saved?.allow_race ? <Badge variant="secondary">{tfNow("tasks.i160", "레이스 허용")}</Badge> : null}
                {saved?.window_start ? (
                  <Badge variant="outline">
                    {saved.window_start}-{saved.window_end}
                  </Badge>
                ) : null}
              </>
            ) : (
              <span className="text-muted-foreground text-sm">{tfNow("tasks.i161", "미구성(기존 흐름에 영향 없음)")}</span>
            )}
            <CollapsibleTrigger asChild>
              <Button variant="ghost" size="sm" className="ml-auto h-7 gap-1 px-2">
                <ChevronDownIcon className="size-3.5" /> {tfNow("mcp.i033", "구성")}
              </Button>
            </CollapsibleTrigger>
          </CardTitle>
          <CardDescription>
            {tfNow("tasks.i656", "플랫폼/핸들, 공개 범위, 제외, 허용 스캐너, 대상 RPS 및 시험 실행. 저장 후 실행 중인 실행을 중단하지 않고 다음 에이전트 설치가 적용됩니다.")}
          </CardDescription>
        </CardHeader>
        <CollapsibleContent>
          <CardContent className="flex flex-col gap-4">
            {loading ? <p className="text-muted-foreground text-sm">{tfNow("common.loading", "불러오는 중…")}</p> : null}
            {error ? (
              <p className="text-destructive text-sm">{tfNow("tasks.i162", "읽기 실패 — 재시도하거나 직접 입력 후 저장.")}</p>
            ) : null}
            <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
              <label className="flex flex-col gap-1.5 text-sm">
                <span className="text-muted-foreground text-xs">{tfNow("tasks.i163", "플랫폼")}</span>
                <NativeSelect value={form.platform} onChange={(e) => setForm({ ...form, platform: e.target.value })}>
                  <NativeSelectOption value="">{tfNow("tasks.i164", "미지정")}</NativeSelectOption>
                  <NativeSelectOption value="hackerone">HackerOne</NativeSelectOption>
                  <NativeSelectOption value="bugcrowd">Bugcrowd</NativeSelectOption>
                  <NativeSelectOption value="intigriti">Intigriti</NativeSelectOption>
                  <NativeSelectOption value="yeswehack">YesWeHack</NativeSelectOption>
                  <NativeSelectOption value="other">{tfNow("tasks.i158", "기타")}</NativeSelectOption>
                </NativeSelect>
              </label>
              <label className="flex flex-col gap-1.5 text-sm">
                <span className="text-muted-foreground text-xs">Program handle</span>
                <Input
                  value={form.handle}
                  onChange={(e) => setForm({ ...form, handle: e.target.value })}
                  placeholder="acme"
                />
              </label>
              <label className="flex flex-col gap-1.5 text-sm">
                <span className="text-muted-foreground text-xs">{tfNow("tasks.i165", "목표 RPS(0 = 무제한)")}</span>
                <Input
                  type="number"
                  min={0}
                  max={100}
                  step="0.1"
                  value={form.rps}
                  onChange={(e) => setForm({ ...form, rps: e.target.value })}
                  placeholder="2"
                />
              </label>
              <label className="flex flex-col gap-1.5 text-sm">
                <span className="text-muted-foreground text-xs">{tfNow("tasks.i166", "허용 스캐너(쉼표 구분)")}</span>
                <Input
                  value={form.scanners}
                  onChange={(e) => setForm({ ...form, scanners: e.target.value })}
                  placeholder="nuclei, httpx"
                />
              </label>
            </div>
            <div className="grid gap-3 lg:grid-cols-2">
              <label className="flex flex-col gap-1.5 text-sm">
                <span className="text-muted-foreground text-xs">
                  {tfNow("tasks.i167", "Program 공개 scope(한 줄에 하나, 컨텍스트 전용)")}
                </span>
                <Textarea
                  rows={3}
                  value={form.scope}
                  onChange={(e) => setForm({ ...form, scope: e.target.value })}
                  placeholder="example.com"
                />
              </label>
              <label className="flex flex-col gap-1.5 text-sm">
                <span className="text-muted-foreground text-xs">
                  {tfNow("tasks.i168", "Excluded(한 줄에 하나, 절대 테스트 불가)")}
                </span>
                <Textarea
                  rows={3}
                  value={form.excluded}
                  onChange={(e) => setForm({ ...form, excluded: e.target.value })}
                  placeholder="admin.example.com"
                />
              </label>
            </div>
            <div className="grid gap-3 lg:grid-cols-2">
              <label className="flex flex-col gap-1.5 text-sm">
                <span className="text-muted-foreground text-xs">
                  {tfNow("tasks.i169", "네이티브 HTTP allowlist(한 줄에 host 하나, *.example.com 지원; 비우면 무제한)")}
                </span>
                <Textarea
                  rows={3}
                  value={form.allowedHosts}
                  onChange={(e) => setForm({ ...form, allowedHosts: e.target.value })}
                  placeholder={tfNow("tasks.i170", "example.com 또는 *.api.example.com")}
                />
              </label>
              <label className="flex flex-col gap-1.5 text-sm">
                <span className="text-muted-foreground text-xs">
                  {tfNow("tasks.i171", "네이티브 HTTP denylist(한 줄에 host 하나, allow보다 우선)")}
                </span>
                <Textarea
                  rows={3}
                  value={form.deniedHosts}
                  onChange={(e) => setForm({ ...form, deniedHosts: e.target.value })}
                  placeholder="admin.example.com"
                />
              </label>
            </div>
            <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
              <label className="flex flex-col gap-1.5 text-sm">
                <span className="text-muted-foreground text-xs">{tfNow("tasks.i172", "테스트 시간창 시작(HH:MM)")}</span>
                <Input
                  type="time"
                  value={form.windowStart}
                  onChange={(e) => setForm({ ...form, windowStart: e.target.value })}
                />
              </label>
              <label className="flex flex-col gap-1.5 text-sm">
                <span className="text-muted-foreground text-xs">{tfNow("tasks.i173", "테스트 시간창 종료(HH:MM)")}</span>
                <Input
                  type="time"
                  value={form.windowEnd}
                  onChange={(e) => setForm({ ...form, windowEnd: e.target.value })}
                />
              </label>
              <label className="flex flex-col gap-1.5 text-sm">
                <span className="text-muted-foreground text-xs">
                  {tfNow("tasks.i174", "시간대(IANA; 비우면 서버 로컬)")}
                </span>
                <Input
                  value={form.timezone}
                  onChange={(e) => setForm({ ...form, timezone: e.target.value })}
                  placeholder="Asia/Seoul"
                />
              </label>
              <label className="flex flex-col gap-1.5 text-sm">
                <span className="text-muted-foreground text-xs">
                  {tfNow("tasks.i175", "네이티브 HTTP 동시 상한(0 = 무제한)")}
                </span>
                <Input
                  type="number"
                  min={0}
                  max={32}
                  value={form.maxConcurrent}
                  onChange={(e) => setForm({ ...form, maxConcurrent: e.target.value })}
                  placeholder="4"
                />
              </label>
            </div>
            <div className="flex flex-wrap items-center gap-x-6 gap-y-3">
              <label className="flex items-center gap-2 text-sm">
                <Switch checked={form.dryRun} onCheckedChange={(v) => setForm({ ...form, dryRun: v })} />
                {tfNow("tasks.i657", "테스트 실행(네이티브 http_request는 메소드 작성을 거부함)")}
              </label>
              <label className="flex items-center gap-2 text-sm">
                <Switch checked={form.allowRace} onCheckedChange={(v) => setForm({ ...form, allowRace: v })} />
                {tfNow("tasks.i658", "경쟁/조건 허용")}
              </label>
              <div className="ml-auto flex gap-2">
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => {
                    setForm(empty);
                    void persist({});
                  }}
                  disabled={saving}
                >
                  {tfNow("tasks.i620", "지우기")}
                </Button>
                <Button size="sm" onClick={() => void save()} disabled={saving || loading}>
                  {saving ? tfNow("common.saving", "저장 중…") : tfNow("common.save", "저장")}
                </Button>
              </div>
            </div>
            <p className="text-muted-foreground text-xs">
              {tfNow("tasks.i659", "범위는 인증 범위를 대체하지 않습니다. 실제 테스트 가능한 범위는 여전히 task_scope/constraints의 적용을 받습니다. 제외된 조회수는 테스트할 수 없습니다. RPS/dry-run/host 허용 거부/시간 창/동시성은 기본 http_request/session_login 하드에만 적용됩니다. Bash/MCP에는 통합 요청 항목이 없습니다. 프롬프트된 말에 따라 자율적으로 수행되며 완전한 하드 경계로 간주되어서는 안 됩니다.")}
            </p>
          </CardContent>
        </CollapsibleContent>
      </Collapsible>
    </Card>
  );
}

function TaskEgressCard({ taskId, status }: { taskId: string; status?: string }) {
  const { t, tf } = useT();
  const [data, setData] = React.useState<TaskEgressResponse | null>(null);
  const [error, setError] = React.useState(false);
  const [busy, setBusy] = React.useState(false);

  const load = React.useCallback(async () => {
    setBusy(true);
    try {
      const resp = await api.taskEgress(taskId);
      setData(resp);
      setError(false);
    } catch {
      // 확인서 조회가 실패해도 다른 카드에는 영향이 없다. 마지막 성공 값을 유지하고 다음 트리거를 기다린다.
      setError(true);
    } finally {
      setBusy(false);
    }
  }, [taskId]);

  React.useEffect(() => {
    void load();
    // 스냅샷은 Agent bundle을 조립할 때 기록된다. 작업이 막 running으로 바뀐 직후의 첫 조회는 DB 저장보다 빠를 수 있다.
    // 「실행 중이면서 아직 확인서가 없을 때」만 낮은 빈도로 재시도하며, 상시 폴링은 하지 않는다.
    if (data?.built || status !== "running") return;
    const timer = setInterval(() => void load(), 10000);
    return () => clearInterval(timer);
  }, [load, status, data?.built]);

  // compatible=false면 백엔드가 snapshot을 주지 않은 것이므로(형식을 이해할 수 없음), 프런트엔드는
  // undefined를 구조 분해하지 말고 「표시할 수 없음」에서 멈춰야 한다.
  const snapshot = data?.built && data.compatible !== false ? data.snapshot : undefined;
  const fixedUAs = snapshot?.ua?.surfaces?.filter((s) => s.class === "platform_fixed" && s.value) ?? [];
  const runtimeUAs = snapshot?.ua?.surfaces?.filter((s) => s.class === "runtime_default") ?? [];
  const fixedValues = Array.from(new Set(fixedUAs.map((s) => s.value).filter(Boolean)));
  const singleFixedUA = fixedValues.length === 1 ? (fixedValues[0] ?? "") : "";
  const chrome = singleFixedUA ? (singleFixedUA.match(/Chrome\/[\d.]+/)?.[0] ?? singleFixedUA) : "";
  const capturedAt = snapshot?.captured_at ? new Date(snapshot.captured_at).toLocaleString("zh-CN") : "";
  const captureLabel = !snapshot
    ? "—"
    : snapshot.capture.enabled
      ? snapshot.capture.effective
        ? tfNow("tasks.i176", "켜짐(리스너 정상)")
        : snapshot.capture.injected
          ? tfNow("tasks.i177", "켜짐(리스너 미준비)")
          : tfNow("tasks.i178", "켜짐(기록 프록시 불가)")
      : tfNow("common.off", "꺼짐");

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex flex-wrap items-center gap-2 text-base">
          <GlobeIcon className="size-4 text-primary" /> {t("ov.egressReceipt")}
          <Badge variant="outline">{tfNow("tasks.i179", "읽기 전용")}</Badge>
          <Button
            variant="ghost"
            size="sm"
            className="ml-auto h-7 gap-1 px-2"
            disabled={busy}
            onClick={() => void load()}
          >
            <RefreshCwIcon className={busy ? "size-3.5 animate-spin" : "size-3.5"} /> {tfNow("common.refresh", "새로 고침")}
          </Button>
        </CardTitle>
        <CardDescription>
          {tfNow("tasks.i660", "작업이 빌드될 때 실제로 삽입된 종료의 스냅샷(비실시간) 시스템 설정이 변경되면 다음에 작업이 에이전트를 구축할 때 새로 고쳐집니다.")}
          {capturedAt ? tfNow("tasks.i180", " {capturedat}에 빌드됨.", { capturedat: capturedAt }) : ""}
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        {!data && !error && <p className="text-muted-foreground text-sm">{tfNow("common.loading", "불러오는 중…")}</p>}
        {!data && error && (
          <p className="text-muted-foreground text-sm">{tfNow("tasks.i181", "회수 불가, 잠시 후 재시도.")}</p>
        )}
        {data && !data.built && (
          <p className="text-muted-foreground text-sm">
            {tfNow("tasks.i661", "빌드 스냅샷은 아직 기록되지 않았습니다. 작업이 처음으로 실행되고 에이전트가 빌드된 후에 생성됩니다. 보관/복원된 작업은 다음 실행 때까지 다시 기록되지 않습니다.")}
          </p>
        )}
        {data && data.built && data.compatible === false && (
          <p className="text-muted-foreground text-sm">
            {data.reason === "unsupported_schema_version"
              ? tfNow(
                  "tasks.i182",
                  "이 회수는 더 새 버전의 플랫폼(schema v{schemaVersion})이 기록 — 업그레이드 후 확인 가능.",
                  { schemaVersion: data.schema_version ?? "?" },
                )
              : tfNow("tasks.i183", "회수 데이터 형식 이상 — 표시 불가.")}
          </p>
        )}
        {snapshot && (
          <>
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
              <div className="flex min-w-0 flex-col gap-1.5">
                <div className="font-medium text-muted-foreground text-xs">{t("ov.egressType")}</div>
                <div>
                  <Badge variant={egressBadgeVariant(snapshot.egress.kind)}>
                    {EGRESS_KIND_LABEL[snapshot.egress.kind] ?? snapshot.egress.kind}
                  </Badge>
                </div>
              </div>
              <div className="flex min-w-0 flex-col gap-1.5">
                <div className="font-medium text-muted-foreground text-xs">{t("ov.egressAddr")}</div>
                <code className="block truncate font-mono text-xs" title={egressAddressText(snapshot)}>
                  {egressAddressText(snapshot)}
                </code>
                {snapshot.egress.has_auth && (
                  <span className="text-muted-foreground text-xs">
                    {tfNow("tasks.i184", "자격 증명 포함(마스킹됨 — 사용자명/비밀번호 미표시)")}
                  </span>
                )}
                {snapshot.egress.kind === "proxy_pool" && (
                  <span className="text-muted-foreground text-xs">
                    {tfNow("prox.i159", "로테이션 정책")} {poolStrategyText(snapshot.pool.strategy)} {tfNow("tasks.i662", "· 사용 가능")} {snapshot.pool.available}
                  </span>
                )}
                {snapshot.egress.kind === "recording_proxy" && (
                  <span className="text-muted-foreground text-xs">
                    {tfNow("tasks.i185", "로컬 기록 프록시(루프백), 실제 업스트림은 아래 정책 참조")}
                  </span>
                )}
              </div>
              <div className="flex min-w-0 flex-col gap-1.5">
                <div className="font-medium text-muted-foreground text-xs">{t("ov.capture")}</div>
                <div>
                  <Badge variant="outline">{captureLabel}</Badge>
                </div>
                {snapshot.capture.note && (
                  <span
                    className={
                      snapshot.capture.effective
                        ? "text-muted-foreground text-xs"
                        : "text-xs text-amber-600 dark:text-amber-500"
                    }
                  >
                    {snapshot.capture.note}
                  </span>
                )}
              </div>
              <div className="flex min-w-0 flex-col gap-1.5">
                <div className="font-medium text-muted-foreground text-xs">{t("ov.defaultUa")}</div>
                <div className="truncate text-sm" title={singleFixedUA || undefined}>
                  {chrome ||
                    (fixedValues.length > 1 ? tfNow("tasks.i186", "상세 보기") : tfNow("tasks.i187", "런타임 결정"))}
                </div>
                <span className="text-muted-foreground text-xs">
                  {runtimeUAs.length} {tfNow("tasks.i663", "실행 표면은 런타임 기본값입니다. · 작업 수준 적용 범위: 없음")}
                </span>
              </div>
            </div>
            {snapshot.upstream && (
              <div className="flex flex-col gap-1 rounded-md border p-3">
                <div className="flex flex-wrap items-center gap-2 text-xs">
                  <span className="font-medium">{tfNow("tasks.i188", "업스트림(선언 정책, 실제 egress 아님)")}</span>
                  <Badge variant={egressBadgeVariant(snapshot.upstream.kind)}>
                    {EGRESS_KIND_LABEL[snapshot.upstream.kind] ?? snapshot.upstream.kind}
                  </Badge>
                  {snapshot.upstream.kind === "proxy_pool" && (
                    <span className="text-muted-foreground">
                      {tfNow("prox.i159", "로테이션 정책")} {poolStrategyText(snapshot.pool.strategy)} {tfNow("tasks.i662", "· 사용 가능")} {snapshot.pool.available}
                    </span>
                  )}
                </div>
                {snapshot.upstream.address && (
                  <code className="truncate font-mono text-xs" title={snapshot.upstream.address}>
                    {snapshot.upstream.address}
                  </code>
                )}
                {snapshot.upstream.note && (
                  <span className="text-muted-foreground text-xs">{snapshot.upstream.note}</span>
                )}
              </div>
            )}
            <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-muted-foreground text-xs">
              <span>{tfNow("tasks.i189", "실제 egress IP: 빌드 시점 관측 불가(선언 정책; IP급 대조는 #25 트래픽 귀속 대기)")}</span>
              {!snapshot.roles_uniform && (
                <Badge variant="destructive">{tfNow("tasks.i190", "3역할 egress 불일치(풀 로테이션/랜덤)")}</Badge>
              )}
            </div>
            <Collapsible>
              <CollapsibleTrigger className="flex items-center gap-1 text-muted-foreground text-xs hover:text-foreground">
                <ChevronDownIcon className="size-3.5" /> {tfNow("tasks.i664", "세부정보(3가지 역할 내보내기/UA 설명)")}
              </CollapsibleTrigger>
              <CollapsibleContent className="mt-2 flex flex-col gap-3">
                <div className="overflow-x-auto">
                  <table className="w-full text-xs">
                    <thead>
                      <tr className="text-muted-foreground">
                        <th className="py-1 pr-3 text-left font-medium">{tfNow("tasks.i191", "역할")}</th>
                        <th className="py-1 pr-3 text-left font-medium">{tfNow("tasks.i192", "egress")}</th>
                        <th className="py-1 text-left font-medium">{tfNow("tasks.i024", "주소")}</th>
                      </tr>
                    </thead>
                    <tbody>
                      {(snapshot.roles ?? []).map((r) => (
                        <tr key={r.role} className="border-t">
                          <td className="py-1 pr-3">{r.role}</td>
                          <td className="py-1 pr-3">
                            <Badge variant={egressBadgeVariant(r.kind)}>{EGRESS_KIND_LABEL[r.kind] ?? r.kind}</Badge>
                          </td>
                          <td className="max-w-[18rem] truncate py-1 font-mono" title={r.address || "—"}>
                            {r.kind === "direct"
                              ? tfNow("tasks.i193", "—(직접)")
                              : !r.parse_ok
                                ? tfNow("tasks.i194", "주소 파싱 불가")
                                : r.address || "—"}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
                <div className="flex flex-col gap-2">
                  <div className="font-medium text-xs">{tfNow("tasks.i195", "우회 실행면(3역할 bundle 밖)")}</div>
                  <div className="text-muted-foreground text-xs">{snapshot.platform_surfaces?.note}</div>
                  <div className="overflow-x-auto">
                    <table className="w-full text-xs">
                      <thead>
                        <tr className="text-muted-foreground">
                          <th className="py-1 pr-3 text-left font-medium">{tfNow("tasks.i196", "실행면")}</th>
                          <th className="py-1 pr-3 text-left font-medium">{tfNow("tasks.i197", "egress 값")}</th>
                          <th className="py-1 text-left font-medium">{tfNow("tasks.i198", "재정의 지점 / 설명")}</th>
                        </tr>
                      </thead>
                      <tbody>
                        {(snapshot.platform_surfaces?.surfaces ?? []).map((s) => (
                          <tr key={s.id} className="border-t">
                            <td className="py-1 pr-3">{s.id}</td>
                            <td className="py-1 pr-3">
                              {s.egress === "live_proxy_addr" ? tfNow("tasks.i199", "호출마다 실시간 해석") : s.egress}
                            </td>
                            <td className="py-1">
                              {s.override?.length ? `${s.override.join(" / ")} · ` : ""}
                              {s.note ?? ""}
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                </div>
                <div className="flex flex-col gap-2">
                  <div className="text-muted-foreground text-xs">
                    {snapshot.ua?.note ?? ""} {tfNow("tasks.i665", "다음에 적합한 플랫폼 고정 UA")} {fixedUAs.length} {tfNow("tasks.i666", "실행측,")}{runtimeUAs.length}{" "}
                    {tfNow("tasks.i667", "실행 평면은 런타임 기본값입니다.")}
                  </div>
                  <div className="overflow-x-auto">
                    <table className="w-full text-xs">
                      <thead>
                        <tr className="text-muted-foreground">
                          <th className="py-1 pr-3 text-left font-medium">{tfNow("tasks.i196", "실행면")}</th>
                          <th className="py-1 pr-3 text-left font-medium">{tfNow("findings.i016", "유형")}</th>
                          <th className="py-1 pr-3 text-left font-medium">{tfNow("tasks.i200", "기본값")}</th>
                          <th className="py-1 text-left font-medium">{tfNow("tasks.i201", "재정의 지점")}</th>
                        </tr>
                      </thead>
                      <tbody>
                        {(snapshot.ua?.surfaces ?? []).map((s) => (
                          <tr key={s.id} className="border-t">
                            <td className="py-1 pr-3">{s.id}</td>
                            <td className="py-1 pr-3">{UA_CLASS_LABEL[s.class] ?? s.class}</td>
                            <td
                              className="max-w-[18rem] truncate py-1 pr-3 font-mono"
                              title={s.value || s.note || tfNow("tasks.i187", "런타임 결정")}
                            >
                              {s.value || s.note || tfNow("tasks.i187", "런타임 결정")}
                            </td>
                            <td className="py-1">
                              {s.override?.length ? s.override.join(" / ") : tfNow("common.none", "없음")}
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                  <div className="text-muted-foreground text-xs">
                    {tfNow("tasks.i668", "영수증 스키마 v")}{snapshot.schema_version}
                    {snapshot.build_version
                      ? tfNow("tasks.i202", " · 빌드 {buildVersion}", { buildVersion: snapshot.build_version })
                      : ""}{" "}
                    {tfNow("tasks.i669", "· 작업 수준 UA 적용 범위: 없음")}
                  </div>
                </div>
              </CollapsibleContent>
            </Collapsible>
          </>
        )}
      </CardContent>
    </Card>
  );
}

// TaskAuthCard는 작업 수준 로그인 자격 증명 요약을 보여 주고 실제 로그인 자체 점검을 1회 제공한다(백엔드가 실제 요청을 보내며,
// 표시 내용에는 상태 코드/적중 설명만 있고 비밀번호는 없음). 자격 증명을 설정하지 않으면 카드 전체를 렌더링하지 않는다.
function TaskAuthCard({ taskId }: { taskId: string }) {
  const { t, tf } = useT();
  const confirm = useConfirm();
  const [cfg, setCfg] = React.useState<TaskAuthConfigView | null>(null);
  const [creds, setCreds] = React.useState<TaskCredential[]>([]);
  const [result, setResult] = React.useState<AuthCheckResult | null>(null);
  const [busy, setBusy] = React.useState(false);
  const [dialogOpen, setDialogOpen] = React.useState(false);
  const [editing, setEditing] = React.useState<TaskCredential | null>(null);
  const [checkingId, setCheckingId] = React.useState<number | null>(null);

  const load = React.useCallback(async () => {
    try {
      const [t, list] = await Promise.all([
        api.task(taskId),
        api.taskCredentials(taskId).catch(() => ({ credentials: [] })),
      ]);
      setCfg(t.auth_config ?? null);
      setCreds(list.credentials);
    } catch {
      // transient errors leave the last successful view in place
    }
  }, [taskId]);

  React.useEffect(() => {
    void load();
  }, [load]);

  const checkLegacy = async () => {
    setBusy(true);
    try {
      setResult(await api.taskAuthCheck(taskId));
    } catch (e) {
      setResult({ ok: false, matched: false, detail: (e as Error).message, elapsed_ms: 0, checked_at: "" });
    } finally {
      setBusy(false);
    }
  };

  const checkCredential = async (c: TaskCredential) => {
    setCheckingId(c.id);
    try {
      const r = await api.checkTaskCredential(taskId, c.id);
      setCreds((prev) => prev.map((x) => (x.id === c.id ? r.credential : x)));
      toast.success(tfNow("tasks.i203", "자격 증명 {role}: {detail}", { role: c.role, detail: r.result.detail }));
    } catch (e) {
      toast.error(tfNow("tasks.i204", "자가 검사 실패: {message}", { message: (e as Error).message }));
    } finally {
      setCheckingId(null);
    }
  };

  const removeCredential = async (c: TaskCredential) => {
    const ok = await confirm({
      title: tfNow("tasks.i205", "자격 증명을 삭제할까요?"),
      description: tfNow("tasks.i206", "자격 증명「{role}」을(를) 삭제하면 관련 로그인 상태를 다시 구성해야 합니다.", { role: c.role }),
      confirmText: tfNow("common.delete", "삭제"),
      destructive: true,
    });
    if (!ok) return;
    try {
      await api.deleteTaskCredential(taskId, c.id);
      setCreds((prev) => prev.filter((x) => x.id !== c.id));
      toast.success(tfNow("tasks.i207", "자격 증명 삭제됨"));
    } catch (e) {
      toast.error(tfNow("chat.i029", "삭제 실패: {message}", { message: (e as Error).message }));
    }
  };

  const statusBadge = (s: string) => {
    if (s === "ok") return <Badge variant="secondary">{tfNow("he.available", "사용 가능")}</Badge>;
    if (s === "locked") return <Badge variant="destructive">{tfNow("tasks.i208", "차단됨")}</Badge>;
    if (s === "failed") return <Badge variant="destructive">{tfNow("tasks.failed", "실패")}</Badge>;
    return <Badge variant="outline">{tfNow("tasks.i209", "미검증")}</Badge>;
  };

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex flex-wrap items-center gap-2 text-base">
          <KeyRoundIcon className="size-4 text-primary" /> {t("ov.creds")}
          {creds.length > 0 ? <Badge variant="secondary">{tfNow("tasks.i670", "다양한 역할 ·")} {creds.length}</Badge> : null}
          {creds.length === 0 && cfg?.enabled ? (
            <Badge variant="outline">{tfNow("tasks.i210", "구형 단일 계정")}</Badge>
          ) : null}
          <Button
            size="sm"
            variant="outline"
            className="ml-auto"
            onClick={() => {
              setEditing(null);
              setDialogOpen(true);
            }}
          >
            {t("ov.addRole")}
          </Button>
          {creds.length === 0 && cfg?.enabled ? (
            <Button size="sm" variant="outline" disabled={busy} onClick={() => void checkLegacy()}>
              {busy ? tfNow("tasks.i211", "검증 중…") : tfNow("tasks.i212", "로그인 테스트")}
            </Button>
          ) : null}
        </CardTitle>
        <CardDescription>
          {creds.length > 0
            ? tfNow(
                "tasks.i213",
                "다중 역할 자격 풀: worker는 credential_id / 역할 / 상태만 보고 session_login의 비밀은 플랫폼이 해석; 연속 인증 실패 시 자동 차단.",
              )
            : cfg?.enabled
              ? tfNow("tasks.i214", "구형 단일 계정: {method} {loginUrl} · 사용자 {username}{hasPassword}{totp}", {
                  method: cfg.method,
                  loginUrl: cfg.login_url,
                  username: cfg.username || "—",
                  hasPassword: cfg.has_password ? tfNow("tasks.i215", " · 비밀번호 저장됨(재표시 없음)") : "",
                  totp: cfg.has_totp ? tfNow("tasks.i216", " · TOTP 포함") : "",
                })
              : tfNow("tasks.i217", "로그인 자격 증명 없음. admin / user_a / user_b 등 다중 역할을 추가해 권한 상승 대조에 사용.")}
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-3 text-sm">
        {creds.length > 0 ? (
          <div className="flex flex-col gap-2">
            {creds.map((c) => (
              <div key={c.id} className="flex flex-wrap items-center gap-2 rounded-md border p-2.5">
                <span className="font-mono text-xs text-muted-foreground">#{c.id}</span>
                <span className="font-medium">{c.role}</span>
                {statusBadge(c.status)}
                <span className="text-muted-foreground text-xs">
                  {c.auth_mode || "form"} · {c.method} {c.login_url}
                </span>
                {c.last_error ? (
                  <span className="max-w-full truncate text-destructive text-xs" title={c.last_error}>
                    {c.last_error}
                  </span>
                ) : null}
                <div className="ml-auto flex gap-1">
                  <Button
                    size="sm"
                    variant="ghost"
                    disabled={checkingId === c.id}
                    onClick={() => void checkCredential(c)}
                  >
                    {checkingId === c.id ? tfNow("tasks.i211", "검증 중…") : tfNow("tasks.i218", "자가 검사")}
                  </Button>
                  <Button
                    size="sm"
                    variant="ghost"
                    onClick={() => {
                      setEditing(c);
                      setDialogOpen(true);
                    }}
                  >
                    {tfNow("common.edit", "편집")}
                  </Button>
                  <Button
                    size="sm"
                    variant="ghost"
                    className="text-destructive"
                    onClick={() => void removeCredential(c)}
                  >
                    {tfNow("common.delete", "삭제")}
                  </Button>
                </div>
              </div>
            ))}
            {cfg?.enabled ? (
              <p className="text-muted-foreground text-xs">
                {tfNow("tasks.i671", "다중 역할 풀이 존재하면 이전 단일 계정 구성이 워커에 주입되지 않습니다. 다중 역할 풀이 안정된 후에 이전 구성을 수동으로 지울 수 있습니다.")}
              </p>
            ) : null}
          </div>
        ) : cfg?.enabled && result ? (
          <div className="text-sm">
            <span className={result.ok ? "text-emerald-600" : "text-red-600"}>
              {result.ok ? tfNow("auth.login.success", "로그인되었습니다") : tfNow("tasks.i219", "로그인 실패")}
            </span>
            <span className="text-muted-foreground">
              {" "}
              · {result.detail} · {result.elapsed_ms}ms
            </span>
          </div>
        ) : null}
      </CardContent>

      <TaskCredentialDialog
        open={dialogOpen}
        taskId={taskId}
        credential={editing}
        onOpenChange={setDialogOpen}
        onSaved={(c) => {
          setCreds((prev) => {
            const idx = prev.findIndex((x) => x.id === c.id);
            if (idx < 0) return [...prev, c];
            return prev.map((x) => (x.id === c.id ? c : x));
          });
        }}
      />
    </Card>
  );
}

// TaskArtifactsCard 작업 증거 첨부(v0.4.9부터, v0.4.15에서 상호작용 재작업):
// 기본으로 접혀 있다. 썸네일은 서버 측 480px 썸네일을 사용한다(3MB 원본 수십 장을 한 번에 가져오면 일부가
// 로드에 실패함). 마우스를 올리면 살짝 확대되고, 클릭하면 팝업에서 원본을 보며, 다운로드는 별도 버튼을 사용한다.
function TaskArtifactsCard({ taskId }: { taskId: string }) {
  const [list, setList] = React.useState<TaskArtifact[]>([]);
  const [scanning, setScanning] = React.useState(false);
  const [expanded, setExpanded] = React.useState(false);
  const [preview, setPreview] = React.useState<TaskArtifact | null>(null);
  const [dataPreview, setDataPreview] = React.useState<TaskArtifact | null>(null);
  const [broken, setBroken] = React.useState<Record<number, boolean>>({});
  // v0.4.20: 과거/작업 수준 이미지를 취약점에 일괄 귀속.
  const [selected, setSelected] = React.useState<number[]>([]);
  const [findings, setFindings] = React.useState<Finding[]>([]);
  const [assignTo, setAssignTo] = React.useState("0");
  const [assigning, setAssigning] = React.useState(false);
  // v0.4.21: 문서 미리보기와 필터.
  const [filter, setFilter] = React.useState<"all" | "image" | "document" | "data" | "file">("all");
  const [docPreview, setDocPreview] = React.useState<{ artifact: TaskArtifact; page: number } | null>(null);
  const load = React.useCallback(
    (alive: { v: boolean }) =>
      api
        .taskArtifacts(taskId)
        .then((items) => {
          if (alive.v) setList(items);
        })
        .catch(() => {}),
    [taskId],
  );
  React.useEffect(() => {
    const alive = { v: true };
    void load(alive);
    return () => {
      alive.v = false;
    };
  }, [load]);
  React.useEffect(() => {
    if (!expanded) return;
    let alive = true;
    api
      .findings(taskId)
      .then((fs) => {
        if (alive) setFindings(fs);
      })
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, [expanded, taskId]);
  const findingOptions = findings
    .filter((f) => f.finding_id && /^\d+$/.test(String(f.finding_id)))
    .map((f) => ({ id: String(f.finding_id), label: `#${f.finding_id} ${f.name || displayBuiltinZh(f.vulnclass)}` }));
  const toggleSelected = (id: number) =>
    setSelected((cur) => (cur.includes(id) ? cur.filter((x) => x !== id) : [...cur, id]));
  const applyAssignment = async () => {
    if (selected.length === 0) return;
    setAssigning(true);
    try {
      for (const id of selected) {
        await api.updateTaskArtifact(taskId, id, Number(assignTo));
      }
      toast.success(tfNow("tasks.i220", "{length}개 귀속 업데이트됨", { length: selected.length }));
      setSelected([]);
      await load({ v: true });
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setAssigning(false);
    }
  };
  const [deleting, setDeleting] = React.useState(false);
  // #50: 상한에 닿은 뒤 할당량을 확보하는 입구. 선택한 첨부(DB 기록 + 저장된 파일)를 재확인을 거쳐 삭제한다.
  const deleteSelected = async () => {
    if (selected.length === 0) return;
    setDeleting(true);
    try {
      let freed = 0;
      for (const id of selected) {
        const r = await api.deleteTaskArtifact(taskId, id);
        freed += r.freed_bytes ?? 0;
      }
      toast.success(
        tfNow("tasks.i221", "{length}개 첨부 삭제, {tofixed} MB 확보", {
          length: selected.length,
          tofixed: (freed / (1024 * 1024)).toFixed(1),
        }),
      );
      setSelected([]);
      await load({ v: true });
    } catch (e) {
      toast.error(tfNow("chat.i029", "삭제 실패: {message}", { message: (e as Error).message }));
      await load({ v: true });
    } finally {
      setDeleting(false);
      setConfirmDeleteOpen(false);
    }
  };
  const scan = async () => {
    setScanning(true);
    try {
      const r = await api.scanTaskArtifacts(taskId);
      toast.success(
        tfNow("tasks.i222", "{added}개 보충 등록({skipped}개 건너뜀, {truncated}개 초과)", {
          added: r.added,
          skipped: r.skipped,
          truncated: r.truncated,
        }),
      );
      await load({ v: true });
      setExpanded(true);
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setScanning(false);
    }
  };
  const images = list.filter((a) => a.kind === "image");
  const isDoc = (a: TaskArtifact) =>
    ["document", "spreadsheet", "presentation", "pdf"].includes(a.kind) ||
    /\.(docx?|xlsx?|pptx?|pdf|odt|ods|odp|rtf)$/i.test(a.name);
  const isDataFile = (a: TaskArtifact) =>
    ["data", "log"].includes(a.kind) || /\.(json|jsonl|ndjson|csv|tsv|txt|log|out|diff)$/i.test(a.name);
  const documents = list.filter((a) => a.kind !== "image" && isDoc(a) && !isDataFile(a));
  const dataFiles = list.filter((a) => a.kind !== "image" && isDataFile(a));
  const files = list.filter((a) => a.kind !== "image" && !isDoc(a) && !isDataFile(a));
  const docLabel = (a: TaskArtifact) => {
    const ext = (a.name.split(".").pop() || "").toLowerCase();
    if (["doc", "docx", "odt", "rtf"].includes(ext) || a.kind === "document") return "Word";
    if (["xls", "xlsx", "ods", "csv"].includes(ext) || a.kind === "spreadsheet") return "Excel/CSV";
    if (["ppt", "pptx", "odp"].includes(ext) || a.kind === "presentation") return "PPT";
    if (ext === "pdf" || a.kind === "pdf") return "PDF";
    return a.kind;
  };
  const fmtSize = (n: number) =>
    n >= 1 << 20 ? `${(n / (1 << 20)).toFixed(1)}MB` : `${Math.max(1, Math.round(n / 1024))}KB`;
  const thumbUrl = (id: number) => `${api.artifactUrl(taskId, id)}?thumb=1`;
  const fullUrl = (id: number) => api.artifactUrl(taskId, id);
  const downloadUrl = (id: number) => `${api.artifactUrl(taskId, id)}?download=1`;
  const previewUrl = (id: number, page: number) => api.artifactPreviewUrl(taskId, id, page);
  const [confirmDeleteOpen, setConfirmDeleteOpen] = React.useState(false);
  const [autoBinding, setAutoBinding] = React.useState(false);
  const autoBind = async () => {
    setAutoBinding(true);
    try {
      const r = await api.artifactsAutoBind(taskId);
      if (r.bound > 0) {
        toast.success(
          tfNow("tasks.i223", "스마트 연결: {bound}개 데이터 증거를 취약점에 귀속{skipped}", {
            bound: r.bound,
            skipped: r.skipped
              ? tfNow("tasks.i224", "({skipped}개는 모호/호스트 특징 없음으로 건너뜀)", { skipped: r.skipped })
              : "",
          }),
        );
        await load({ v: true });
      } else {
        toast.info(tfNow("tasks.i225", "자동 귀속할 데이터 증거 없음(호스트 특징 없음 또는 다중 취약점 모호 — 건너뜀)"));
      }
    } catch (e) {
      toast.error(tfNow("tasks.i226", "스마트 연결 실패: {message}", { message: (e as Error).message }));
    } finally {
      setAutoBinding(false);
    }
  };
  const regeneratePreview = async (a: TaskArtifact) => {
    try {
      await api.regenerateArtifactPreview(taskId, a.id);
      toast.success(tfNow("tasks.i227", "미리보기 생성 제출됨 — 곧 자동 새로고침"));
      await load({ v: true });
    } catch (e) {
      toast.error((e as Error).message);
    }
  };
  // 생성 중인 문서가 있으면 자동으로 폴링하므로 완료 후 직접 새로 고칠 필요가 없다.
  React.useEffect(() => {
    if (!expanded || !list.some((a) => a.preview_state === "pending")) return;
    const t = window.setInterval(() => {
      void load({ v: true });
    }, 4000);
    return () => window.clearInterval(t);
  }, [expanded, list, load]);
  const filterChips: { key: typeof filter; label: string }[] = [
    { key: "all", label: tfNow("tasks.i228", "전체 {length}", { length: list.length }) },
    { key: "image", label: tfNow("tasks.i229", "이미지 {length}", { length: images.length }) },
    { key: "document", label: tfNow("tasks.i230", "문서 {length}", { length: documents.length }) },
    { key: "data", label: tfNow("tasks.i231", "데이터 {length}", { length: dataFiles.length }) },
    { key: "file", label: tfNow("tasks.i232", "기타 {length}", { length: files.length }) },
  ];
  const visibleIDs =
    filter === "image"
      ? images.map((a) => a.id)
      : filter === "document"
        ? documents.map((a) => a.id)
        : filter === "data"
          ? dataFiles.map((a) => a.id)
          : filter === "file"
            ? files.map((a) => a.id)
            : list.map((a) => a.id);
  const selectVisible = () => setSelected((cur) => Array.from(new Set([...cur, ...visibleIDs])));
  return (
    <>
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-base">
            <ImageIcon className="size-4 text-primary" /> {tfNow("tasks.i672", "증거첨부(")}{list.length}）
            <div className="ml-auto flex flex-wrap items-center gap-2">
              <Button size="sm" variant="ghost" disabled={scanning || autoBinding} onClick={() => void autoBind()}>
                {autoBinding ? tfNow("tasks.i233", "연결 중…") : tfNow("tasks.i234", "스마트 연결")}
              </Button>
              <Button size="sm" variant="ghost" disabled={scanning} onClick={() => void scan()}>
                {scanning ? tfNow("tasks.i235", "스캔 중…") : tfNow("tasks.i236", "스캔 보충 등록")}
              </Button>
              {list.length > 0 && (
                <>
                  <Button size="sm" variant="outline" onClick={() => setExpanded((v) => !v)}>
                    {expanded ? tfNow("common.collapse", "접기") : tfNow("fd.expandView", "펼쳐 보기")}
                  </Button>
                  <Button size="sm" variant="outline" asChild>
                    <a href={api.artifactsExportUrl(taskId)}>{tfNow("tasks.i237", "증거 팩 다운로드")}</a>
                  </Button>
                </>
              )}
            </div>
          </CardTitle>
          <CardDescription>
            {tfNow("tasks.i673", "스크린샷과 데이터 샘플은 작업 실행 프로세스에서 제공되며 모두 충실하고 일반 텍스트로 표시됩니다. 데이터 증거(JSON/CSV/로그 등)는 \"데이터 보기\"를 클릭하여 온라인으로 읽을 수 있습니다. 이를 확인하여 일괄적으로 취약점이 발생한 것으로 간주합니다. 속성이 부여된 후에는 취약점 세부정보 및 단일 취약점 보고서에만 표시됩니다.")}
          </CardDescription>
        </CardHeader>
        {expanded && (
          <CardContent className="flex flex-col gap-4">
            {list.length === 0 && (
              <p className="text-muted-foreground text-sm">
                {tfNow("tasks.i674", "아직 증거 첨부 파일이 없습니다. 오른쪽 상단에 있는 \"스캔 및 등록\"을 클릭하면 역사적 작업에서 캡처한 사진을 증거 라이브러리에 포함할 수 있습니다. 증거 수집 시 워커가 새로운 작업을 자동으로 등록합니다.")}
              </p>
            )}
            {selected.length > 0 && (
              <div className="flex flex-wrap items-center gap-2 rounded-lg border bg-muted/30 px-3 py-2 text-sm">
                <span className="font-medium">{tfNow("findings.i108", "선택됨")} {selected.length} {tfNow("common.items", "건")}</span>
                <NativeSelect
                  size="sm"
                  value={assignTo}
                  onChange={(e) => setAssignTo(e.target.value)}
                  className="max-w-[22rem]"
                >
                  <NativeSelectOption value="0">{tfNow("tasks.i238", "작업 수준(취약점에 귀속 안 함)")}</NativeSelectOption>
                  {findingOptions.map((f) => (
                    <NativeSelectOption key={f.id} value={f.id}>
                      {f.label}
                    </NativeSelectOption>
                  ))}
                </NativeSelect>
                <Button size="sm" disabled={assigning} onClick={() => void applyAssignment()}>
                  {assigning ? tfNow("common.saving", "저장 중…") : tfNow("tasks.i239", "귀속 적용")}
                </Button>
                <Button size="sm" variant="destructive" disabled={deleting} onClick={() => setConfirmDeleteOpen(true)}>
                  <Trash2Icon className="size-3.5" />
                  {tfNow("tasks.i675", "선택 항목 삭제")}
                </Button>
                <Button size="sm" variant="ghost" onClick={() => setSelected([])}>
                  {tfNow("traffic.i001", "비우기")}
                </Button>
              </div>
            )}
            {list.length > 0 && (
              <div className="flex flex-wrap items-center gap-1.5">
                {filterChips.map((c) => (
                  <Button
                    key={c.key}
                    size="sm"
                    variant={filter === c.key ? "default" : "outline"}
                    onClick={() => setFilter(c.key)}
                  >
                    {c.label}
                  </Button>
                ))}
                <Button size="sm" variant="ghost" onClick={selectVisible}>
                  {tfNow("tasks.i676", "현재 모두 선택")}
                </Button>
                <Button size="sm" variant="ghost" onClick={() => setSelected([])}>
                  {tfNow("traffic.i001", "비우기")}
                </Button>
              </div>
            )}
            {(filter === "all" || filter === "image") && images.length > 0 && (
              <div className="grid grid-cols-3 gap-2 sm:grid-cols-4 lg:grid-cols-6">
                {images.map((a) => (
                  <div key={a.id} className="relative">
                    <button
                      type="button"
                      onClick={() => setPreview(a)}
                      className="group relative aspect-square w-full overflow-hidden rounded-md border bg-muted/40 text-left"
                      title={a.note || a.name}
                    >
                      {broken[a.id] ? (
                        <span className="flex h-full w-full flex-col items-center justify-center gap-1 p-2 text-center text-[11px] text-muted-foreground">
                          <ImageOffIcon className="size-5" />
                          {tfNow("findings.i116", "미리보기 불가")}
                          <span className="line-clamp-2 break-all">{a.name}</span>
                        </span>
                      ) : (
                        // eslint-disable-next-line @next/next/no-img-element
                        <img
                          src={thumbUrl(a.id)}
                          alt={a.note || a.name}
                          loading="lazy"
                          onError={() => setBroken((b) => ({ ...b, [a.id]: true }))}
                          className="h-full w-full object-cover transition-transform duration-200 group-hover:scale-105"
                        />
                      )}
                      <span className="pointer-events-none absolute inset-x-0 bottom-0 line-clamp-1 bg-black/55 px-1.5 py-0.5 text-[10px] text-white">
                        {a.finding_id ? `#${a.finding_id} · ` : ""}
                        {a.note || a.name}
                      </span>
                    </button>
                    <label className="absolute top-1.5 left-1.5 z-10 flex size-5 cursor-pointer items-center justify-center rounded bg-black/55">
                      <input
                        type="checkbox"
                        aria-label={tfNow("tasks.i240", "{name} 선택", { name: a.name })}
                        className="size-3.5 accent-primary"
                        checked={selected.includes(a.id)}
                        onChange={() => toggleSelected(a.id)}
                      />
                    </label>
                  </div>
                ))}
              </div>
            )}
            {(filter === "all" || filter === "document") && documents.length > 0 && (
              <div className="grid grid-cols-2 gap-2 sm:grid-cols-3 lg:grid-cols-4">
                {documents.map((a) => {
                  const ready = a.preview_state === "ready" && (a.preview_pages ?? 0) > 0;
                  const stateText =
                    a.preview_state === "pending"
                      ? tfNow("findings.i034", "미리보기 생성 중…")
                      : a.preview_state === "failed"
                        ? tfNow("findings.i041", "미리보기 실패")
                        : a.preview_state === "skipped"
                          ? tfNow("findings.i042", "미리보기 미생성")
                          : tfNow("findings.i043", "클릭하여 미리보기 생성");
                  return (
                    <div key={a.id} className="relative">
                      <button
                        type="button"
                        onClick={() => {
                          if (ready) setDocPreview({ artifact: a, page: 1 });
                          else void regeneratePreview(a);
                        }}
                        className="group relative flex aspect-[3/4] w-full flex-col overflow-hidden rounded-md border bg-muted/40 text-left"
                        title={a.preview_error || a.note || a.name}
                      >
                        {ready ? (
                          // eslint-disable-next-line @next/next/no-img-element
                          <img
                            src={previewUrl(a.id, 1)}
                            alt={a.note || a.name}
                            loading="lazy"
                            className="h-full w-full object-cover object-top transition-transform duration-200 group-hover:scale-105"
                          />
                        ) : (
                          <span className="flex h-full w-full flex-col items-center justify-center gap-1 p-3 text-center text-[11px] text-muted-foreground">
                            <BugIcon className="size-5" />
                            {stateText}
                            {a.preview_error ? <span className="line-clamp-2 break-all">{a.preview_error}</span> : null}
                          </span>
                        )}
                        <span className="pointer-events-none absolute inset-x-0 bottom-0 bg-black/60 px-1.5 py-0.5 text-[10px] text-white">
                          {docLabel(a)}
                          {ready
                            ? tfNow("findings.i044", " · {previewPages}페이지", { previewPages: a.preview_pages })
                            : ""}
                          {a.finding_id ? ` · #${a.finding_id}` : ""}
                          {" · "}
                          {a.name}
                        </span>
                      </button>
                      <label className="absolute top-1.5 left-1.5 z-10 flex size-5 cursor-pointer items-center justify-center rounded bg-black/55">
                        <input
                          type="checkbox"
                          aria-label={tfNow("tasks.i240", "{name} 선택", { name: a.name })}
                          className="size-3.5 accent-primary"
                          checked={selected.includes(a.id)}
                          onChange={() => toggleSelected(a.id)}
                        />
                      </label>
                      {!ready && a.preview_state !== "pending" && (
                        <Button
                          size="sm"
                          variant="secondary"
                          className="absolute right-1.5 bottom-7 z-10 h-6 px-2 text-[11px]"
                          onClick={() => void regeneratePreview(a)}
                        >
                          {a.preview_state === "failed"
                            ? tfNow("setup.retry", "다시 시도")
                            : tfNow("tasks.i241", "미리보기 생성")}
                        </Button>
                      )}
                    </div>
                  );
                })}
              </div>
            )}
            {(filter === "all" || filter === "data") && dataFiles.length > 0 && (
              <div className="flex flex-col divide-y rounded border">
                {dataFiles.map((a) => (
                  <div key={a.id} className="flex min-w-0 items-center gap-2 px-3 py-2 text-sm">
                    <input
                      type="checkbox"
                      aria-label={tfNow("tasks.i240", "{name} 선택", { name: a.name })}
                      className="size-3.5 shrink-0 accent-primary"
                      checked={selected.includes(a.id)}
                      onChange={() => toggleSelected(a.id)}
                    />
                    <span className="shrink-0 rounded bg-muted px-1.5 py-0.5 text-muted-foreground text-xs">
                      {tfNow("findings.i039", "데이터")}
                    </span>
                    <span className="min-w-0 flex-1 truncate" title={a.note || a.name}>
                      {a.name}
                    </span>
                    {a.finding_id ? (
                      <span className="shrink-0 text-muted-foreground text-xs">#{a.finding_id}</span>
                    ) : null}
                    <span className="shrink-0 text-muted-foreground text-xs">{fmtSize(a.size_bytes)}</span>
                    <Button size="sm" variant="outline" onClick={() => setDataPreview(a)}>
                      {tfNow("findings.i115", "데이터 보기")}
                    </Button>
                    <Button size="sm" variant="ghost" asChild>
                      <a href={downloadUrl(a.id)}>{tfNow("findings.i040", "다운로드")}</a>
                    </Button>
                  </div>
                ))}
              </div>
            )}
            {(filter === "all" || filter === "file") && files.length > 0 && (
              <div className="flex flex-col divide-y rounded border">
                {files.map((a) => (
                  <div key={a.id} className="flex min-w-0 items-center gap-2 px-3 py-2 text-sm">
                    <input
                      type="checkbox"
                      aria-label={tfNow("tasks.i240", "{name} 선택", { name: a.name })}
                      className="size-3.5 shrink-0 accent-primary"
                      checked={selected.includes(a.id)}
                      onChange={() => toggleSelected(a.id)}
                    />
                    <span className="shrink-0 rounded bg-muted px-1.5 py-0.5 text-muted-foreground text-xs">
                      {a.kind}
                    </span>
                    <span className="min-w-0 flex-1 truncate">{a.name}</span>
                    {a.finding_id ? (
                      <span className="shrink-0 text-muted-foreground text-xs">#{a.finding_id}</span>
                    ) : null}
                    <span className="shrink-0 text-muted-foreground text-xs">{fmtSize(a.size_bytes)}</span>
                    <Button size="sm" variant="ghost" asChild>
                      <a href={downloadUrl(a.id)}>{tfNow("findings.i040", "다운로드")}</a>
                    </Button>
                  </div>
                ))}
              </div>
            )}
          </CardContent>
        )}
      </Card>
      {/* v0.4.53: 이미지 미리보기에 정적 img 대신 ZoomableImageDialog(휠 확대/축소, 드래그 이동)를 연결했다.
          이전 v0.4.48은 취약점 상세 페이지만 교체하고 작업 개요를 빠뜨려, 큰 이미지(2250x1500 그래프 등)의 세부가 보이지 않았다. */}
      <ZoomableImageDialog
        open={!!preview}
        onClose={() => setPreview(null)}
        src={preview ? fullUrl(preview.id) : ""}
        title={preview?.note || preview?.name || ""}
        description={
          preview
            ? tfNow("tasks.i242", "{name} · {sizeBytes}{findingId}", {
                name: preview.name,
                sizeBytes: fmtSize(preview.size_bytes),
                findingId: preview.finding_id
                  ? tfNow("tasks.i243", " · 취약점 #{findingId}", { findingId: preview.finding_id })
                  : "",
              })
            : ""
        }
        downloadUrl={preview ? downloadUrl(preview.id) : ""}
      />
      <ArtifactDataViewerDialog
        taskId={taskId}
        artifact={dataPreview}
        open={!!dataPreview}
        onClose={() => setDataPreview(null)}
      />
      {/* v0.4.53: 문서 페이지별 미리보기에도 확대/축소 컴포넌트를 연결했다. Word/PDF를 이미지로 변환하면 각 페이지가 정적 이미지 한 장이라,
          보고서 세부(표/서명/작은 글씨)는 확대하지 않으면 잘 보이지 않는다. 페이지를 넘겨 src가 바뀌면 확대/축소가 자동으로 초기화된다. */}
      <ZoomableImageDialog
        open={!!docPreview}
        onClose={() => setDocPreview(null)}
        src={docPreview ? previewUrl(docPreview.artifact.id, docPreview.page) : ""}
        title={docPreview?.artifact.note || docPreview?.artifact.name || ""}
        description={
          docPreview
            ? tfNow("tasks.i244", "{name} · {page} / {previewPages} 페이지{findingId}", {
                name: docPreview.artifact.name,
                page: docPreview.page,
                previewPages: docPreview.artifact.preview_pages ?? 0,
                findingId: docPreview.artifact.finding_id
                  ? tfNow("tasks.i243", " · 취약점 #{findingId}", { findingId: docPreview.artifact.finding_id })
                  : "",
              })
            : ""
        }
        downloadUrl={docPreview ? downloadUrl(docPreview.artifact.id) : ""}
        footer={
          docPreview ? (
            <div className="flex items-center justify-center gap-2">
              <Button
                size="sm"
                variant="outline"
                disabled={docPreview.page <= 1}
                onClick={() => setDocPreview((cur) => (cur ? { ...cur, page: cur.page - 1 } : cur))}
              >
                <ChevronLeftIcon className="size-3.5" /> {tfNow("shell.i023", "이전 페이지")}
              </Button>
              <Button
                size="sm"
                variant="outline"
                disabled={docPreview.page >= (docPreview.artifact.preview_pages ?? 1)}
                onClick={() => setDocPreview((cur) => (cur ? { ...cur, page: cur.page + 1 } : cur))}
              >
                {tfNow("shell.i024", "다음 페이지")} <ChevronRightIcon className="size-3.5" />
              </Button>
            </div>
          ) : null
        }
      />

      {/* #50: 첨부 삭제 재확인. 증거는 보고서의 일부이므로 잘못 삭제하면 복구할 수 없다 */}
      <AlertDialog open={confirmDeleteOpen} onOpenChange={setConfirmDeleteOpen}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{tfNow("common.delete", "삭제")} {selected.length} {tfNow("tasks.i677", "증거 첨부?")}</AlertDialogTitle>
            <AlertDialogDescription>
              {tfNow("tasks.i678", "기록과 디스크 파일은 삭제되며 보고서의 해당 참조는 무효화되어 복구할 수 없습니다. 단순히 할당량을 해제하는 것이라면 만료된 대용량 샘플을 삭제하는 것이 우선적으로 적용됩니다.")}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deleting}>{tfNow("common.cancel", "취소")}</AlertDialogCancel>
            <AlertDialogAction
              disabled={deleting}
              variant="destructive-solid"
              onClick={(e) => {
                e.preventDefault();
                void deleteSelected();
              }}
            >
              {deleting ? tfNow("common.deleting", "삭제 중…") : tfNow("chat.i046", "삭제 확인")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  );
}
