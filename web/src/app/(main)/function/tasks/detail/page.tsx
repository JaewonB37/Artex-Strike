"use client";

import * as React from "react";

import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";

import {
  ArchiveIcon,
  ArrowLeftIcon,
  BotIcon,
  BrainIcon,
  CheckIcon,
  CircleAlertIcon,
  PauseIcon,
  PlayIcon,
  PlayCircleIcon,
  RotateCcwIcon,
} from "lucide-react";
import { toast } from "sonner";

import { StatusBadge } from "@/components/status-badge";
import { TaskLLMProfileChain } from "@/components/task-llm-profile-chain";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import {
  Popover,
  PopoverContent,
  PopoverDescription,
  PopoverHeader,
  PopoverTitle,
  PopoverTrigger,
} from "@/components/ui/popover";
import { Separator } from "@/components/ui/separator";
import { Spinner } from "@/components/ui/spinner";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { api } from "@/lib/api";
import { useT } from "@/lib/i18n/i18n-provider";
import { tfNow } from "@/lib/i18n/now";
import { taskStatusLabel, taskStatusView } from "@/lib/status";
import type { LLMProfile, Task } from "@/lib/types";

import { AssetsTab } from "./_tabs/assets-tab";
import { BroadcastTab } from "./_tabs/broadcast-tab";
import { CoverageGraphTab } from "./_tabs/coverage-graph-tab";
import { FindingsTab } from "./_tabs/findings-tab";
import { GraphTab } from "./_tabs/graph-tab";
import { InterceptTab } from "./_tabs/intercept-tab";
import { OverviewTab } from "./_tabs/overview-tab";
import { ReportTab } from "./_tabs/report-tab";
import { RetestsTab } from "./_tabs/retests-tab";
import { SessionsTab } from "./_tabs/sessions-tab";
import { PlanReviewSheet } from "./plan-review-sheet";

const TABS = [
  { value: "sessions", label: tfNow("c2n.sessions", "세션") },
  { value: "overview", label: tfNow("nav.dashboard", "개요") },
  { value: "graph", label: tfNow("tasks.i306", "탐색 체인") },
  { value: "broadcast", label: tfNow("tasks.i307", "방송판") },
  { value: "findings", label: tfNow("dashboard.findingsFeed", "탐지 결과") },
  { value: "retests", label: tfNow("findings.retest", "재검증") },
  { value: "assets", label: tfNow("tasks.i023", "테스트 자산") },
  { value: "coverage", label: tfNow("tasks.i308", "자산 커버 그래프") },
  { value: "intercept", label: tfNow("nav.approvals", "차단 승인") },
  { value: "report", label: tfNow("tasks.i309", "보고서") },
];

// 평평하게 늘어놓은 Tab 10개는 처음 쓰는 사람에게 인지 부담이다. 1차 그룹 3개로 모으고 2차에는 기존 Tab을 유지한다.
const TAB_GROUPS: { key: string; label: string; tabs: string[] }[] = [
  { key: "ops", label: tfNow("tasks.i310", "작전 데스크"), tabs: ["sessions", "access", "broadcast"] },
  {
    key: "situation",
    label: tfNow("nav.domain.situation", "상황"),
    tabs: ["overview", "graph", "coverage", "capabilities", "assets"],
  },
  { key: "output", label: tfNow("tasks.i039", "산출물"), tabs: ["findings", "retests", "report"] },
];

function groupForTab(tab: string): string {
  return TAB_GROUPS.find((g) => g.tabs.includes(tab))?.key ?? "ops";
}

function taskProfileIDs(task: Task): string[] {
  if (task.llm_profile_ids && task.llm_profile_ids.length > 0) {
    return task.llm_profile_ids.map(String);
  }
  return task.llm_profile_id ? [String(task.llm_profile_id)] : [];
}

function TaskLLMControl({ task, profiles, onUpdated }: { task: Task; profiles: LLMProfile[]; onUpdated: () => void }) {
  const [open, setOpen] = React.useState(false);
  const [profileIDs, setProfileIDs] = React.useState<string[]>(() => taskProfileIDs(task));
  const [activeProfileID, setActiveProfileID] = React.useState(
    task.active_llm_profile_id ? String(task.active_llm_profile_id) : (taskProfileIDs(task)[0] ?? ""),
  );
  const [saving, setSaving] = React.useState(false);
  const popoverContentRef = React.useRef<HTMLDivElement>(null);

  const chain = taskProfileIDs(task);
  const exhausted = task.llm_failover_state === "chain_exhausted";
  // 어떤 상태에서도 체인을 바꿀 수 있고 종료 상태도 예외가 아니다. 작업이 끝난 뒤에도 메인 Agent 대화는 이 체인을 쓰므로
  // 체인의 모델에 문제가 생기면 바꿀 수 있어야 한다. 아니면 완료된 작업과 더는 상호작용할 수 없다.
  const terminal = ["done", "failed", "timeout"].includes(task.status);
  // A null active profile on an exhausted, non-empty chain is a persisted end
  // cursor. Keep the status display honest; choosing the first profile is only
  // the editor's reset draft and does not mean it is currently active.
  let activeID = chain[0] ?? "";
  if (exhausted) activeID = "";
  if (task.active_llm_profile_id) activeID = String(task.active_llm_profile_id);
  const activeProfile = profiles.find((profile) => profile.id === activeID);
  const currentLabel = exhausted
    ? tfNow("tasks.i311", "구성 체인 소진")
    : (activeProfile?.name ??
      (activeID
        ? tfNow("tasks.i312", "구성 #{activeid}", { activeid: activeID })
        : tfNow("tasks.i313", "기본 구성 따름")));
  const activeIndex = chain.indexOf(activeID);
  const backupCount = activeIndex >= 0 ? Math.max(0, chain.length - activeIndex - 1) : 0;
  const currentTitle = [
    currentLabel,
    activeProfile?.model,
    backupCount > 0 ? tfNow("tasks.i314", "예비 {backupcount}개", { backupcount: backupCount }) : "",
  ]
    .filter(Boolean)
    .join(" · ");
  let editorDescription = tfNow("tasks.i315", "순서나 현재 구성 변경은 다음 LLM 호출부터 적용.");
  if (terminal) editorDescription = tfNow("tasks.i316", "작업 종료됨 — 변경은 이후 메인 Agent 대화에만 영향.");
  let saveLabel = tfNow("common.save", "저장");
  if (exhausted) saveLabel = tfNow("tasks.i317", "저장 및 리셋");
  if (saving) saveLabel = tfNow("tasks.i318", "저장 중");

  const syncDraft = React.useCallback(() => {
    const next = taskProfileIDs(task);
    setProfileIDs(next);
    setActiveProfileID(task.active_llm_profile_id ? String(task.active_llm_profile_id) : (next[0] ?? ""));
  }, [task]);

  const handleOpenChange = (next: boolean) => {
    setOpen(next);
    if (next) syncDraft();
  };

  const handleProfileIDsChange = (next: string[]) => {
    setProfileIDs(next);
    setActiveProfileID((current) => (next.includes(current) ? current : (next[0] ?? "")));
  };

  const save = async () => {
    setSaving(true);
    try {
      const result = await api.updateTaskLLMProfiles(
        task.id,
        profileIDs.map(Number),
        activeProfileID ? Number(activeProfileID) : undefined,
      );
      if (result.switch_event) {
        toast.info(result.switch_event.summary, { id: `task-${task.id}-llm-${result.switch_event.seq}` });
      } else {
        toast.success(
          result.reopened_intents > 0
            ? tfNow("tasks.i319", "LLM 구성 업데이트, 쿼터 차단 인텐트 {reopenedIntents}개 재개", {
                reopenedIntents: result.reopened_intents,
              })
            : tfNow("tasks.i320", "LLM 구성 업데이트됨"),
        );
      }
      setOpen(false);
      onUpdated();
    } catch (error) {
      toast.error(tfNow("findings.i028", "업데이트 실패: {message}", { message: (error as Error).message }));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Popover open={open} onOpenChange={handleOpenChange}>
      <PopoverTrigger asChild>
        <Button
          size="sm"
          variant={exhausted ? "destructive" : "outline"}
          aria-label={tfNow("tasks.i321", "작업 LLM 구성 보기/전환")}
          title={currentTitle}
        >
          <BrainIcon data-icon="inline-start" />
          <span className="hidden max-w-36 truncate lg:inline">{currentLabel}</span>
          {backupCount > 0 && <span className="hidden text-muted-foreground xl:inline">+{backupCount}</span>}
        </Button>
      </PopoverTrigger>
      <PopoverContent ref={popoverContentRef} align="start" className="w-[min(28rem,calc(100vw-2rem))] gap-4 p-4">
        <PopoverHeader>
          <PopoverTitle>{tfNow("tasks.i322", "작업 LLM 구성 체인")}</PopoverTitle>
          <PopoverDescription>{editorDescription}</PopoverDescription>
        </PopoverHeader>

        {exhausted && (
          <Alert variant="destructive">
            <CircleAlertIcon />
            <AlertTitle>{tfNow("tasks.i323", "구성 체인 쿼터 소진")}</AlertTitle>
            <AlertDescription>
              {task.llm_failover_reason ??
                tfNow("tasks.i324", "선택된 모든 구성이 쿼터 부족으로 판정. 구성 체인 저장 시 장애 상태 리셋.")}
            </AlertDescription>
          </Alert>
        )}

        <TaskLLMProfileChain
          profiles={profiles}
          value={profileIDs}
          onValueChange={handleProfileIDsChange}
          activeProfileId={activeProfileID}
          onActiveProfileChange={setActiveProfileID}
          inputId="task-llm-profiles"
          disabled={saving}
          portalContainer={popoverContentRef}
        />

        <div className="flex justify-end gap-2">
          <Button type="button" variant="outline" size="sm" onClick={() => setOpen(false)}>
            {tfNow("common.close", "닫기")}
          </Button>
          <Button type="button" size="sm" onClick={save} disabled={saving}>
            {saving && <Spinner data-icon="inline-start" />}
            {saveLabel}
          </Button>
        </div>
      </PopoverContent>
    </Popover>
  );
}

function TaskDetailInner() {
  const router = useRouter();
  const { t, tf } = useT();
  const searchParams = useSearchParams();
  const id = searchParams.get("id") ?? "";
  const [task, setTask] = React.useState<Task | null>(null);
  const [paused, setPaused] = React.useState(false);
  const [loaded, setLoaded] = React.useState(false);
  const [tab, setTab] = React.useState(searchParams.get("tab") || "sessions");
  const activeGroup = groupForTab(tab);
  const changeTab = (next: string) => {
    setTab(next);
    if (typeof window !== "undefined") {
      const url = new URL(window.location.href);
      url.searchParams.set("tab", next);
      window.history.replaceState({}, "", url);
    }
  };
  const [interceptPendingCount, setInterceptPendingCount] = React.useState(0);
  const [profiles, setProfiles] = React.useState<LLMProfile[]>([]);
  const [archiving, setArchiving] = React.useState(false);
  const [restarting, setRestarting] = React.useState(false);
  const [restartOpen, setRestartOpen] = React.useState(false);
  const [reopening, setReopening] = React.useState(false);
  const [reopenOpen, setReopenOpen] = React.useState(false);

  React.useEffect(() => {
    api
      .llmProfiles()
      .then(setProfiles)
      .catch(() => setProfiles([]));
  }, []);

  // 작업이 없으면 그 작업과 관련된 **모든** 폴링을 멈춘다.
  //
  // 이유: 작업이 삭제/보관된 뒤에는 /api/tasks/{id}가 계속 404를 반환하지만 페이지는 여전히 5초마다
  // 요청한다. 실측 결과 삭제된 작업의 상세 페이지가 50초 동안 404를 10번 냈고(같은
  // 횟수의 stats 404는 별도) 그동안 얻는 정보는 전혀 없었다. UI는 원래 '작업이 삭제됨'을 표시할 수 있으므로
  // (아래 !task 분기 참고) 폴링을 멈춰도 사용자에게 보이는 정보는 하나도 잃지 않는다.
  //
  // 404(리소스가 실제로 없음)일 때만 멈춘다. 네트워크 불안정이나 5xx는 일시적 장애이므로 계속 재시도한다.
  //
  // 이 플래그는 **공유**된다. 이 페이지에는 작업 관련 폴링이 두 곳(작업 자체 + 그 작업의
  // 승인 대기 수) 있고 둘 다 멈춰야 한다. 한 곳을 빠뜨리면 고치지 않은 것과 같다.
  // ref가 아니라 state를 쓰는 이유: 두 폴링(작업 자체 + 그 작업의 승인 대기 수)은 서로 독립된
  // effect라서 ref를 쓰면 '누가 먼저 404를 받느냐'의 경합이 된다. 차단 쪽 API는 존재하지 않는
  // 작업에 200 빈 목록을 반환하므로(404가 아님) 스스로는 작업이 사라진 것을 영영 알 수 없다.
  // state로 만들면 작업 폴링이 부재를 확인하는 즉시 다른 effect가 다시 만들어지며 멈춘다.
  const [taskMissing, setTaskMissing] = React.useState(false);

  React.useEffect(() => {
    if (taskMissing) return;
    let alive = true;
    const load = () => {
      api
        .interceptTask(id)
        .then((rows) => {
          if (alive) setInterceptPendingCount(rows.filter((r) => r.status === "pending").length);
        })
        .catch(() => {
          // Polling is best-effort; the next interval retries automatically.
        });
    };
    void load();
    const t = setInterval(load, 5000);
    return () => {
      alive = false;
      clearInterval(t);
    };
  }, [id, taskMissing]);

  const taskLoadInFlight = React.useRef<string | null>(null);
  const load = React.useCallback(() => {
    if (taskLoadInFlight.current === id) return;
    // 작업이 없음을 확인함 → 더는 가져오지 않는다. taskMissing이 의존성에 들어가면 이 useCallback이 다시 만들어지고
    // 위의 effect도 (새 load를 쓰므로) 함께 다시 만들어져 폴링이 여기서 멈춘다.
    if (taskMissing) return;
    taskLoadInFlight.current = id;
    Promise.all([api.task(id), api.stats(id).catch(() => null)])
      .then(([task, s]) => {
        if (taskLoadInFlight.current !== id) return;
        const base = { ...task };
        const at = s?.active_task;
        if (at) {
          base.in_flight = at.in_flight;
          base.goals_total = at.goals_total;
          base.goals_met = at.goals_met;
          base.engine_mode = s?.engine_mode ?? at.engine_mode;
          base.paused = at.paused;
        }
        setTask(base);
        setPaused(at?.paused ?? base.paused ?? false);
        setAutopilot(Boolean(base.autopilot));
      })
      .catch((err: unknown) => {
        const status = (err as { status?: number } | null)?.status;
        if (status === 404) {
          // 작업이 정말로 없다: 폴링을 멈추고 UI에 '삭제됨'을 표시한다.
          setTaskMissing(true);
        }
        // 그 외 오류(5xx/네트워크 포함)는 직전 렌더링 상태를 유지하고 다음 회차에 다시 시도한다.
      })
      .finally(() => {
        if (taskLoadInFlight.current === id) {
          taskLoadInFlight.current = null;
          setLoaded(true);
        }
      });
  }, [id, taskMissing]);
  React.useEffect(() => {
    load();
    const timer = setInterval(load, 5000);
    return () => clearInterval(timer);
  }, [load]);

  const [autopilot, setAutopilot] = React.useState(false);
  const [togglingAutopilot, setTogglingAutopilot] = React.useState(false);
  const [planReviewOpen, setPlanReviewOpen] = React.useState(false);

  async function toggleAutopilot() {
    if (!task) return;
    const next = !autopilot;
    setTogglingAutopilot(true);
    try {
      // 켤 때 resume도 함께 한다. 일시 정지/대기 중인 작업을 한 번에 이어 가는 것이 바로 '원클릭 진행'이다.
      const r = await api.setTaskAutopilot(task.id, next, next);
      setAutopilot(next);
      if (r.resumed) setPaused(false);
      toast.success(
        next
          ? r.resumed
            ? tfNow("tasks.i325", "자율 추진 켜고 작업 재개")
            : tfNow("tasks.i326", "자율 추진 켜짐")
          : tfNow("tasks.i327", "자율 추진 꺼짐"),
      );
    } catch (e) {
      toast.error(tfNow("tasks.i328", "작업 실패: {message}", { message: (e as Error).message }));
    } finally {
      setTogglingAutopilot(false);
    }
  }

  async function togglePause() {
    if (task && ["done", "failed", "timeout"].includes(task.status)) return;
    const next = !paused;
    try {
      await api.controlTask(id, next ? "pause" : "resume");
      setPaused(next);
      toast.success(next ? tfNow("tasks.i329", "탐색 일시 정지됨") : tfNow("tasks.i330", "탐색 재개됨"));
    } catch (e) {
      toast.error(tfNow("tasks.i328", "작업 실패: {message}", { message: (e as Error).message }));
    }
  }

  async function archiveTask() {
    if (!task || archiving) return;
    setArchiving(true);
    try {
      await api.archiveTask(task.id);
      toast.success(tfNow("tasks.i331", "작업이 아카이브 큐에 추가됨"));
      router.push("/function/tasks");
    } catch (error) {
      toast.error(tfNow("tasks.i332", "아카이브 실패: {message}", { message: (error as Error).message }));
      setArchiving(false);
    }
  }

  // 시간 초과 작업 재시작(issue #110): timeout → running으로 이어서 실행하며 그래프/발견 항목은 유지한다.
  // 백엔드는 timeout이 아닌 상태에 409를 반환해 중복 클릭을 막아 준다. 여기서는 평소처럼 load()로 최신 상태를 다시 표시한다.
  async function restartTask() {
    if (!task || restarting) return;
    setRestarting(true);
    try {
      const result = await api.restartTask(task.id);
      toast.success(
        tfNow("tasks.i333", "작업 재시작됨{resetIntents}", {
          resetIntents:
            result.reset_intents > 0
              ? tfNow("tasks.i334", ", 잔여 인텐트 {resetIntents}개 리셋", { resetIntents: result.reset_intents })
              : "",
        }),
      );
      setRestartOpen(false);
      load();
    } catch (e) {
      toast.error(tfNow("tasks.i335", "재시작 실패: {message}", { message: (e as Error).message }));
    } finally {
      setRestarting(false);
    }
  }

  // 종료 상태 복구 후 이어서 실행(배치 7 A11): done/failed는 모든 성과를 유지한 채 계속 실행한다(timeout은 restartTask 사용).
  async function reopenTask() {
    if (!task || reopening) return;
    setReopening(true);
    try {
      const result = await api.reopenTask(task.id);
      toast.success(
        result.queued
          ? tfNow("tasks.reopenQueued", "작업 #{id} 재개됨 (동시 실행 한도 초과, 대기열에서 대기)", { id: task.id })
          : tfNow("tasks.reopenOk", "작업 #{id} 재개됨: 결과 모두 유지, 예산 초기화", { id: task.id }),
      );
      setReopenOpen(false);
      load();
    } catch (e) {
      toast.error(tfNow("tasks.reopenFail", "재개 실패: {message}", { message: (e as Error).message }));
    } finally {
      setReopening(false);
    }
  }

  if (!task) {
    return (
      <div className="flex flex-1 flex-col items-center justify-center gap-3 p-10 text-center">
        <p className="text-muted-foreground">
          {loaded
            ? tfNow("tasks.i336", "작업 {id}은(는) 삭제·아카이브됐거나 존재하지 않습니다", { id: id })
            : tfNow("common.loading", "불러오는 중…")}
        </p>
        {loaded && (
          <Button asChild variant="outline">
            <Link href="/function/tasks">
              <ArrowLeftIcon /> {tfNow("tasks.i601", "작업 목록으로")}
            </Link>
          </Button>
        )}
      </div>
    );
  }

  const completed = task.status === "done";
  const terminal = ["done", "failed", "timeout"].includes(task.status);
  const archiveLifecycleEligible = terminal || paused || task.status === "paused";
  const canArchive = archiveLifecycleEligible && !task.archive_blocked_by_task_id;
  let archiveDisabledReason = task.queued
    ? tf("tasks.archiveQueuedReason", "대기 중 작업은 먼저 일시중지 필요")
    : tf("tasks.archiveRunningReason", "실행 중 작업은 먼저 일시중지 필요");
  if (archiveLifecycleEligible && task.archive_blocked_by_task_id) {
    archiveDisabledReason = tf("tasks.archiveInheritedReason", "보관되지 않은 작업 #{id}가 직접 상속 중. 먼저 그것을 보관하세요", {
      id: task.archive_blocked_by_task_id,
    });
  }
  const engineMode = paused ? "paused" : (task.engine_mode ?? "idle");
  let controlVariant: "default" | "secondary" | "outline" = "outline";
  let controlIcon = <PauseIcon data-icon="inline-start" />;
  let controlLabel = t("tasks.control.pause");
  if (terminal) {
    controlVariant = "secondary";
    controlIcon = <CheckIcon data-icon="inline-start" />;
    controlLabel = completed ? t("status.task.done") : tf("tasks.ended", "종료됨");
  } else if (paused) {
    controlVariant = "default";
    controlIcon = <PlayIcon data-icon="inline-start" />;
    controlLabel = t("tasks.control.resume");
  }
  const archiveTrigger = (
    <Button
      size="icon-sm"
      variant="ghost"
      disabled={!canArchive || archiving}
      aria-label={canArchive ? t("tasks.archive") : archiveDisabledReason}
    >
      {archiving ? <Spinner /> : <ArchiveIcon />}
    </Button>
  );

  return (
    <Tabs value={tab} onValueChange={setTab} className="flex flex-1 flex-col gap-0">
      {/* Top fixed area */}
      <header className="sticky top-(--statusbar-h) z-10 flex flex-col gap-2 border-b bg-background/95 px-4 py-2.5 backdrop-blur lg:px-6">
        <div className="c-detail-toolbar flex flex-wrap items-center gap-2">
          <div className="flex min-w-0 basis-full items-center gap-2 sm:flex-1 sm:basis-auto">
            <Button asChild variant="ghost" size="icon" className="size-7">
              <Link href="/function/tasks">
                <ArrowLeftIcon />
              </Link>
            </Button>
            <h1 className="min-w-0 flex-1 truncate font-semibold text-sm" title={task.name || task.description}>
              {task.name || task.description}
            </h1>
            <code className="hidden rounded bg-muted px-1.5 py-0.5 font-mono text-muted-foreground text-xs sm:inline">
              {task.id}
            </code>
            <span className="inline-flex shrink-0 items-center gap-1">
              <StatusBadge domain="task" value={taskStatusView(task)} dot />
              {!terminal && !paused && engineMode === "stalled" && <StatusBadge domain="engine" value="stalled" dot />}
            </span>
          </div>
          <Separator orientation="vertical" className="mx-1 hidden h-4 sm:block" />
          <span className="hidden sm:inline-flex">
            <TaskLLMControl task={task} profiles={profiles} onUpdated={load} />
          </span>
          <span className="hidden sm:inline-flex">
            {canArchive ? (
              <AlertDialog>
                <AlertDialogTrigger asChild>{archiveTrigger}</AlertDialogTrigger>
                <AlertDialogContent>
                  <AlertDialogHeader>
                    <AlertDialogTitle>{tf("tasks.archiveTitle", "작업 #{id}을(를) 보관할까요?", { id: task.id })}</AlertDialogTitle>
                    <AlertDialogDescription>
                      {tf(
                        "tasks.archiveBody",
                        "작업 그래프·관련 기록·전용 자산·트래픽·작업 파일·LLM 이력이 콜드 스토리지로 압축됩니다. '보관됨' 탭에서 복원 가능.",
                      )}
                    </AlertDialogDescription>
                  </AlertDialogHeader>
                  <AlertDialogFooter>
                    <AlertDialogCancel>{t("common.cancel")}</AlertDialogCancel>
                    <AlertDialogAction onClick={() => void archiveTask()}>
                      {tf("tasks.archiveConfirm", "보관 확인")}
                    </AlertDialogAction>
                  </AlertDialogFooter>
                </AlertDialogContent>
              </AlertDialog>
            ) : (
              <Tooltip>
                <TooltipTrigger asChild>
                  <span className="inline-flex">{archiveTrigger}</span>
                </TooltipTrigger>
                <TooltipContent>{archiveDisabledReason}</TooltipContent>
              </Tooltip>
            )}
          </span>
          <Button
            size="sm"
            variant={autopilot ? "default" : "outline"}
            onClick={toggleAutopilot}
            disabled={terminal || togglingAutopilot}
            title={tf(
              "tasks.autopilotTip",
              "자율 추진: 정체 시 재계획, 미달성 목표 있으면 종료 금지, 마감 자동 연장(승인 게이트 유지)",
            )}
          >
            <BotIcon className="size-4" />
            {autopilot ? tf("tasks.autopilotOn", "자율 추진 중") : tf("tasks.autopilot", "자율 추진")}
          </Button>
          <Button
            size="sm"
            variant="outline"
            onClick={() => setPlanReviewOpen(true)}
            disabled={terminal}
            title={tf(
              "tasks.planReviewTip",
              "계획 수정: 우선순위 조정, 대기 인텐트 중지/재개, 실행 중 인텐트 수정·종료, 새 방향을 플래너에 제안",
            )}
          >
            <BrainIcon className="size-4" />
            {tf("tasks.planReview", "계획 수정")}
          </Button>
          <Button size="sm" variant={controlVariant} onClick={togglePause} disabled={terminal}>
            {controlIcon}
            {controlLabel}
          </Button>
          {/* 시간 초과 작업 재시작(issue #110): timeout에서만 렌더링하며 AlertDialog로 재확인한다. */}
          {task.status === "timeout" && (
            <AlertDialog open={restartOpen} onOpenChange={(next) => !restarting && setRestartOpen(next)}>
              <AlertDialogTrigger asChild>
                <Button
                  size="sm"
                  variant="outline"
                  disabled={restarting}
                  aria-label={tf("tasks.restartTimeoutAria", "시간 초과 작업 #{id} 재시작", { id: task.id })}
                  title={tf("tasks.restartTip", "재시작: 시간 예산 초기화 후 탐색 계속. 그래프·발견 유지.")}
                >
                  <RotateCcwIcon data-icon="inline-start" />
                  {t("tasks.restart")}
                </Button>
              </AlertDialogTrigger>
              <AlertDialogContent>
                <AlertDialogHeader>
                  <AlertDialogTitle>{tfNow("tasks.i602", "시간 초과 작업 # 재시작")}{task.id}？</AlertDialogTitle>
                  <AlertDialogDescription className="[overflow-wrap:anywhere]">
                    {tfNow("tasks.i603", "작업은 시간 초과 상태에서 실행 중으로 재설정되고 탐색이 다시 시작됩니다. 시간 초과 예산의 시간이 재조정되고 나머지 진행 중인 인텐트는 보류 중으로 재설정됩니다. 탐색 맵, 사실, 취약점 및 자산은 모두 유지되며 다시 시작 이유 및 이전 시간 초과 예산이 작업 설명에 기록됩니다.")}
                  </AlertDialogDescription>
                </AlertDialogHeader>
                <AlertDialogFooter>
                  <AlertDialogCancel disabled={restarting}>{tfNow("common.cancel", "취소")}</AlertDialogCancel>
                  <AlertDialogAction disabled={restarting} onClick={() => void restartTask()}>
                    {restarting && <Spinner data-icon="inline-start" />}
                    {tfNow("tasks.i604", "재시작 확인")}
                  </AlertDialogAction>
                </AlertDialogFooter>
              </AlertDialogContent>
            </AlertDialog>
          )}
          {/* 종료 상태 복구 후 이어서 실행(배치 7 A11): done/failed에서 렌더링하며 AlertDialog로 재확인한다. */}
          {(task.status === "done" || task.status === "failed") && (
            <AlertDialog open={reopenOpen} onOpenChange={(next) => !reopening && setReopenOpen(next)}>
              <AlertDialogTrigger asChild>
                <Button
                  size="sm"
                  variant="outline"
                  disabled={reopening}
                  aria-label={tf("tasks.reopenAria", "작업 #{id} 재개", { id: task.id })}
                  title={tf("tasks.reopenTip", "재개: 결과는 유지하고 예산만 초기화")}
                >
                  <PlayCircleIcon data-icon="inline-start" />
                  {t("tasks.reopen")}
                </Button>
              </AlertDialogTrigger>
              <AlertDialogContent>
                <AlertDialogHeader>
                  <AlertDialogTitle>{tf("tasks.reopenTitle", "작업 #{id}을(를) 재개할까요?", { id: task.id })}</AlertDialogTitle>
                  <AlertDialogDescription className="[overflow-wrap:anywhere]">
                    {tf("tasks.reopenDesc1", "사실·취약점·자산·보고서는 모두 유지되며 타임아웃과 라운드 예산만 초기화됩니다. 모델 할당량은 계속 소비됩니다.")}
                    <br />
                    {tf("tasks.reopenDesc2", "종료된 인텐트는 자동으로 부활하지 않으며 플래너가 필요에 따라 다시 배분합니다. 처음부터 다시 하려면 작업을 삭제하고 새로 만드세요.")}
                  </AlertDialogDescription>
                </AlertDialogHeader>
                <AlertDialogFooter>
                  <AlertDialogCancel disabled={reopening}>{tfNow("common.cancel", "취소")}</AlertDialogCancel>
                  <AlertDialogAction disabled={reopening} onClick={() => void reopenTask()}>
                    {reopening && <Spinner data-icon="inline-start" />}
                    {reopening ? tf("tasks.reopenRunning", "재개 중") : tf("tasks.reopenConfirm", "재개")}
                  </AlertDialogAction>
                </AlertDialogFooter>
              </AlertDialogContent>
            </AlertDialog>
          )}
        </div>
        {/* 모바일 둘째 줄: 엔진/모델/보관(작업 상태는 이미 제목 줄에 있음) */}
        <div className="flex flex-wrap items-center gap-2 sm:hidden">
          {!terminal && !paused && engineMode === "stalled" && <StatusBadge domain="engine" value="stalled" dot />}
          <TaskLLMControl task={task} profiles={profiles} onUpdated={load} />
          <span className="inline-flex">{archiveTrigger}</span>
        </div>
        <p className="line-clamp-2 text-muted-foreground text-xs sm:truncate">{task.goal}</p>
        {/* 1차 그룹: 작전대 / 상황 / 산출물. 2차에는 기존 Tab 10개를 유지한다 */}
        <div className="flex flex-wrap items-center gap-1">
          {TAB_GROUPS.map((g) => (
            <Button
              key={g.key}
              size="sm"
              variant={activeGroup === g.key ? "secondary" : "ghost"}
              className="h-7 px-2.5 text-xs"
              onClick={() => changeTab(g.tabs[0])}
            >
              {tf(`tasks.group.${g.key}`, g.label)}
            </Button>
          ))}
        </div>
        <div className="min-w-0">
          <TabsList variant="default" className="flex-wrap">
            {TABS.filter((t) => TAB_GROUPS.find((g) => g.key === activeGroup)?.tabs.includes(t.value)).map((t) => (
              <TabsTrigger key={t.value} value={t.value}>
                {tf(`tasks.tab.${t.value}`, t.label)}
                {t.value === "intercept" && interceptPendingCount > 0 && (
                  <span className="ml-1.5 inline-flex h-4 min-w-[16px] items-center justify-center rounded-full bg-amber-500 px-1 font-semibold text-[10px] text-white leading-none">
                    {interceptPendingCount > 99 ? "99+" : interceptPendingCount}
                  </span>
                )}
              </TabsTrigger>
            ))}
          </TabsList>
        </div>
      </header>

      {/* Tab content */}
      <div className="flex-1 p-4 lg:p-6">
        <TabsContent value="sessions" className="mt-0">
          <SessionsTab taskId={id} />
        </TabsContent>
        <TabsContent value="overview" className="mt-0">
          <OverviewTab taskId={id} />
        </TabsContent>
        <TabsContent value="graph" className="mt-0">
          <GraphTab taskId={id} />
        </TabsContent>
        <TabsContent value="broadcast" className="mt-0">
          <BroadcastTab taskId={id} />
        </TabsContent>
        <TabsContent value="findings" className="mt-0">
          <FindingsTab taskId={id} />
        </TabsContent>
        <TabsContent value="retests" className="mt-0">
          <RetestsTab key={id} taskId={id} />
        </TabsContent>
        <TabsContent value="assets" className="mt-0">
          <AssetsTab taskId={id} />
        </TabsContent>
        <TabsContent value="coverage" className="mt-0">
          <CoverageGraphTab taskId={id} coverageEnabled={task?.coverage_enabled !== false} />
        </TabsContent>
        <TabsContent value="intercept" className="mt-0">
          <InterceptTab taskId={id} />
        </TabsContent>
        <TabsContent value="report" className="mt-0">
          <ReportTab taskId={id} />
        </TabsContent>
      </div>
      <PlanReviewSheet taskId={id} open={planReviewOpen} onOpenChange={setPlanReviewOpen} />
    </Tabs>
  );
}

// useSearchParams must sit under a Suspense boundary for static export.
export default function TaskDetailPage() {
  return (
    <React.Suspense fallback={null}>
      <TaskDetailInner />
    </React.Suspense>
  );
}
