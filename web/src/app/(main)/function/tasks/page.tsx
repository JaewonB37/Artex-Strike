"use client";

import * as React from "react";

import Link from "next/link";

import {
  DndContext,
  type DragEndEvent,
  DragOverlay,
  type DragStartEvent,
  KeyboardSensor,
  PointerSensor,
  useDraggable,
  useDroppable,
  useSensor,
  useSensors,
} from "@dnd-kit/core";
import {
  ArchiveIcon,
  ArrowDownIcon,
  ArrowUpDownIcon,
  ArrowUpIcon,
  ChevronRightIcon,
  EyeIcon,
  FolderInputIcon,
  GripVerticalIcon,
  Loader2Icon,
  PaperclipIcon,
  PauseIcon,
  PencilIcon,
  PinIcon,
  PinOffIcon,
  PlayCircleIcon,
  PlayIcon,
  PlusIcon,
  RotateCcwIcon,
  SaveIcon,
  SearchIcon,
  SlidersHorizontalIcon,
  StarIcon,
  TagsIcon,
  Trash2Icon,
  Undo2Icon,
  XIcon,
} from "lucide-react";
import { toast } from "sonner";

import { AssetInterceptRulesEditor } from "@/components/asset-intercept-rules-editor";
import { StatHero } from "@/components/stat-hero";
import { StatusBadge } from "@/components/status-badge";
import { TablePagination } from "@/components/table-pagination";
import { TaskLLMProfileChain } from "@/components/task-llm-profile-chain";
import { TaskTemplateControls } from "@/components/task-template-controls";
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
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import {
  Combobox,
  ComboboxChip,
  ComboboxChips,
  ComboboxChipsInput,
  ComboboxContent,
  ComboboxEmpty,
  ComboboxItem,
  ComboboxList,
  ComboboxValue,
} from "@/components/ui/combobox";
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import { Empty, EmptyDescription, EmptyHeader, EmptyTitle } from "@/components/ui/empty";
import {
  Field,
  FieldContent,
  FieldDescription,
  FieldGroup,
  FieldLabel,
  FieldLegend,
  FieldSet,
} from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Item, ItemActions, ItemContent, ItemDescription, ItemGroup, ItemMedia, ItemTitle } from "@/components/ui/item";
import { Label } from "@/components/ui/label";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { Progress } from "@/components/ui/progress";
import { ScrollArea } from "@/components/ui/scroll-area";
import { Select, SelectContent, SelectGroup, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import {
  Sheet,
  SheetClose,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
  SheetTrigger,
} from "@/components/ui/sheet";
import { Spinner } from "@/components/ui/spinner";
import { Switch } from "@/components/ui/switch";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Textarea } from "@/components/ui/textarea";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { api } from "@/lib/api";
import { useT } from "@/lib/i18n/i18n-provider";
import { tfNow } from "@/lib/i18n/now";
import { getLocalStorageValue, setLocalStorageValue } from "@/lib/local-storage.client";
import { type SortDirection, useStoredSortPreference } from "@/lib/sort-preference";
import { taskStatusView } from "@/lib/status";
import type {
  AssetInterceptRuleInput,
  ChatAttachment,
  CleanupJob,
  Company,
  DeleteTaskOptions,
  DeleteTaskResult,
  LLMProfile,
  Task,
  TaskArchive,
  TaskArchiveState,
  TaskAuthConfigInput,
  TaskCategory,
  TaskStatus,
} from "@/lib/types";
import { cn } from "@/lib/utils";

import { BatchCreateDialog } from "./_components/batch-create-dialog";

// fmtBytes renders a human file size for the upload manifest.
function fmtBytes(n: number): string {
  if (n >= 1 << 20) return `${(n / (1 << 20)).toFixed(1)} MB`;
  if (n >= 1 << 10) return `${(n / (1 << 10)).toFixed(1)} KB`;
  return `${n} B`;
}

// UPLOAD_MARKER labels the auto-appended block of uploaded-file paths inside the task
// description, so re-uploads append under the same block instead of adding a new header.
const UPLOAD_MARKER = "【업로드 파일(절대 경로)】";
const LEGACY_UPLOAD_MARKER = "【上传文件（绝对路径）】"; // 이전 버전에서 저장된 작업 설명

// appendUploads folds newly-uploaded files' ABSOLUTE paths into the description as a
// Read/Bash-friendly manifest — the worker opens them by path. Keeps one marked block:
// first upload adds the header, later uploads append bullets under it.
function appendUploads(desc: string, atts: ChatAttachment[]): string {
  const bullets = atts.map((a) => `- ${a.abs ?? a.path}(${fmtBytes(a.size)})`).join("\n");
  if (desc.includes(UPLOAD_MARKER) || desc.includes(LEGACY_UPLOAD_MARKER)) {
    return `${desc.replace(/\s*$/, "")}\n${bullets}\n`;
  }
  const head = desc.trim() ? `${desc.replace(/\s*$/, "")}\n\n` : "";
  return `${head}${UPLOAD_MARKER} worker가 Read/Bash로 경로를 열 수 있음:\n${bullets}\n`;
}

// POLL_MS is the task-list refresh interval. Task state moves on the server (planner /
// worker), so the list has to be pulled; 10s is plenty for status / 진행률 / token 변화.
const POLL_MS = 10_000;
const MAX_SOURCE_TASKS = 8;

// fmtTokens renders a compact token count (1234 → 1.2k, 2_000_000 → 2M).
function fmtTokens(n: number): string {
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(n >= 10_000_000 ? 0 : 1)}M`;
  if (n >= 1000) return `${(n / 1000).toFixed(n >= 10000 ? 0 : 1)}k`;
  return String(n);
}

// fmtDuration renders a run duration in seconds as a compact human string.
function fmtDuration(sec: number): string {
  if (sec <= 0) return "—";
  const d = Math.floor(sec / 86400);
  const h = Math.floor((sec % 86400) / 3600);
  const m = Math.floor((sec % 3600) / 60);
  const s = sec % 60;
  if (d > 0) return `${d}d ${h}h`;
  if (h > 0) return `${h}h ${m}m`;
  if (m > 0) return `${m}m ${s}s`;
  return `${s}s`;
}

// taskDuration is the task's run duration in seconds: created → now while running,
// created → completion for a finished task, else created → last activity. 0 when it
// never ran (no activity yet).
// taskStalled는 「running이지만 Worker가 0개」인 작업이 멈췄을 가능성이 있는지 판단한다.
//
// 판단 기준은 last_activity_unix(마지막 planner/worker 활동)로부터 지난 시간이 임계값을 넘는지다.
// 임계값은 20분이다. planner 하트비트가 10분이므로 정상이라면 길어도 10분마다 활동이
// 한 번은 있어야 한다. 20분이면 하트비트조차 동작하지 않은 것이며, 대개 어느 계획 회차가 멈춰 runRound를
// 막아 버려 이후의 깨우기가 전혀 들어오지 못하는 경우다.
//
// 방금 시작한 작업에는 아직 last_activity가 없는데(0/undefined), 이는 멈춘 것으로 보지 않는다.
// 아직 첫 회차를 실행하지 않았을 뿐일 수 있다.
const TASK_STALL_SECONDS = 20 * 60;

function taskStalled(task: Task, nowSec: number): boolean {
  const last = task.last_activity_unix ?? 0;
  if (!last) return false;
  return nowSec - last > TASK_STALL_SECONDS;
}

function taskDuration(task: Task, nowSec: number): number {
  const start = task.created_unix ?? 0;
  if (!start) return 0;
  const end =
    task.status === "running"
      ? nowSec
      : task.completed_unix && task.completed_unix > 0
        ? task.completed_unix
        : (task.last_activity_unix ?? 0);
  return end > start ? end - start : 0;
}

// deleteDetails takes only the countable part of the result so callers can pass an
// aggregate accumulated over a bulk delete.
type DeleteCounts = Omit<DeleteTaskResult, "deleted" | "cleanup_warning">;

function deleteDetails(result: DeleteCounts): string[] {
  const details: string[] = [];
  if (result.assets_deleted > 0)
    details.push(tfNow("tasks.i345", "자산 {assetsDeleted}개 삭제", { assetsDeleted: result.assets_deleted }));
  if (result.assets_detached > 0)
    details.push(
      tfNow("tasks.i346", "공유 자산 연관 {assetsDetached}개 해제", { assetsDetached: result.assets_detached }),
    );
  if (result.traffic_deleted > 0)
    details.push(tfNow("tasks.i347", "트래픽 {trafficDeleted}개 삭제", { trafficDeleted: result.traffic_deleted }));
  if (result.files_deleted) details.push(tfNow("tasks.i348", "작업 파일 삭제"));
  if (result.findings_deleted > 0)
    details.push(tfNow("tasks.i349", "취약점 {findingsDeleted}개 삭제", { findingsDeleted: result.findings_deleted }));
  if (result.llm_records_deleted > 0)
    details.push(
      tfNow("tasks.i350", "LLM 요청/응답 기록 {llmRecordsDeleted}개 삭제", {
        llmRecordsDeleted: result.llm_records_deleted,
      }),
    );
  return details;
}

function deleteSummary(result: DeleteTaskResult): string {
  const details = deleteDetails(result);
  return details.length > 0
    ? tfNow("tasks.i351", "작업 삭제됨({join})", { join: details.join("，") })
    : tfNow("tasks.i352", "작업 삭제됨");
}

const CLEANUP_KIND_LABEL: Record<string, string> = {
  traffic: tfNow("tasks.i353", "트래픽 인덱스"),
  llm: tfNow("tasks.i354", "LLM 감사"),
  files: tfNow("tasks.i355", "작업 파일"),
};

function cleanupKindLabel(kind: string): string {
  return CLEANUP_KIND_LABEL[kind] ?? kind;
}

function cleanupProgress(job: CleanupJob): string {
  if (job.state === "failed") return tfNow("tasks.failed", "실패");
  if (job.state === "pending") return tfNow("status.task.queued", "대기 중");
  if (job.total > 0) return `${Math.min(100, Math.round((job.done / job.total) * 100))}%`;
  return tfNow("status.finding.in_progress", "처리 중");
}

// CleanupBanner keeps the difference between “작업이 이미 삭제됨” and “디스크의 무거운 작업이
// 아직 실행 중” visible. Traffic cleanup is deliberately asynchronous; hiding it would
// make a long batch look like a hang.
function CleanupBanner({
  jobs,
  retrying,
  onRetry,
}: {
  jobs: CleanupJob[];
  retrying: boolean;
  onRetry: (id: number) => void;
}) {
  const active = jobs.filter((job) => job.state === "pending" || job.state === "running");
  const failed = jobs.filter((job) => job.state === "failed");
  if (active.length === 0 && failed.length === 0) return null;

  return (
    <Card className="mx-4 border-primary/30 bg-primary/5 lg:mx-6">
      <CardContent className="flex flex-col gap-3 p-4">
        <div className="flex flex-wrap items-center gap-2 text-sm">
          <Loader2Icon className="size-4 animate-spin text-primary" />
          <span className="font-medium">
            {active.length > 0
              ? tfNow("tasks.i356", "{length}개 항목을 백그라운드에서 정리 중", { length: active.length })
              : tfNow("tasks.i357", "정리 작업 실패 있음")}
          </span>
          <span className="text-muted-foreground text-xs">
            {tfNow("tasks.i704", "작업이 목록에서 제거되었습니다. 트래픽, LLM 감사 및 작업 파일이 일괄적으로 정리되고 있습니다. 이 페이지를 떠날 수 있습니다.")}
          </span>
        </div>
        <div className="flex flex-col gap-1.5">
          {active.slice(0, 6).map((job) => (
            <div key={job.id} className="flex flex-wrap items-center gap-2 text-xs">
              <Badge variant="secondary">{cleanupKindLabel(job.kind)}</Badge>
              {job.task_id != null && <span className="font-mono">#{job.task_id}</span>}
              <span className="text-muted-foreground tabular-nums">
                {job.done.toLocaleString()}
                {job.total > 0 ? ` / ${job.total.toLocaleString()}` : ""} · {cleanupProgress(job)}
              </span>
            </div>
          ))}
          {active.length > 6 && <span className="text-muted-foreground text-xs">{tfNow("tasks.i705", "…등")} {active.length} {tfNow("common.items", "건")}</span>}
          {failed.map((job) => (
            <div key={job.id} className="flex flex-wrap items-center gap-2 text-xs">
              <Badge variant="destructive">{cleanupKindLabel(job.kind)}</Badge>
              {job.task_id != null && <span className="font-mono">#{job.task_id}</span>}
              <span className="max-w-[42rem] truncate text-muted-foreground" title={job.last_error}>
                {job.last_error || tfNow("tasks.i358", "정리 실패")}
              </span>
              <Button size="sm" variant="outline" disabled={retrying} onClick={() => onRetry(job.id)}>
                {retrying && <Spinner data-icon="inline-start" />}
                {tfNow("common.retry", "재시도")}
              </Button>
            </div>
          ))}
        </div>
      </CardContent>
    </Card>
  );
}

// fmtDateTime renders a unix-seconds timestamp as a compact local date-time
// (MM-DD HH:mm), or "—" when unset.
function fmtDateTime(unix?: number): string {
  if (!unix || unix <= 0) return "—";
  const d = new Date(unix * 1000);
  const p = (n: number) => String(n).padStart(2, "0");
  return `${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
}

const STATUS_OPTIONS: { value: TaskStatus }[] = [
  { value: "created" },
  { value: "queued" },
  { value: "running" },
  { value: "paused" },
  { value: "done" },
  { value: "failed" },
  { value: "timeout" },
];

// Select는 빈 문자열 value를 받지 않으므로, 「분류 없음」은 필터, 생성 폼, 일괄 이동에서
// 모두 이 센티널 값을 쓰고 제출할 때 백엔드의 null로 바꾼다.
const UNCATEGORIZED_VALUE = "uncategorized";

// 일시중지 가능 = 종료 상태가 아니고 일시중지되지 않음. 백엔드 applyTaskControlWithCause의 게이트와 일치한다
// (done/failed/timeout은 종료 상태). paused일 때만 계속할 수 있다. 인라인 버튼과 일괄 제어가 이 판단을 공유하므로
// 한쪽은 누를 수 있고 다른 쪽은 누를 수 없는 불일치가 생기지 않는다.
const PAUSABLE_STATUSES = new Set<TaskStatus>(["created", "queued", "running"]);

// taskEffectiveStatus: created_only(등록만 하고 아직 실행하지 않음)는 독립된 뷰 상태이며 paused/status보다 우선한다.
function taskEffectiveStatus(task: Task): string {
  if (task.created_only) return "created_only";
  return task.paused && PAUSABLE_STATUSES.has(task.status) ? "paused" : task.status;
}
const ARCHIVABLE_STATUSES = new Set<TaskStatus>(["paused", "done", "failed", "timeout"]);

function taskControlAction(status: TaskStatus): "pause" | "resume" | null {
  if (status === "paused") return "resume";
  if (PAUSABLE_STATUSES.has(status)) return "pause";
  return null;
}

type TaskSortField = "id" | "created" | "duration" | "status";

const TASK_SORT_FIELDS: readonly TaskSortField[] = ["id", "created", "duration", "status"];
const TASK_SORT_PREFERENCE_KEY = "artex-strike_task_list_sort";
const TASK_FILTER_PREFERENCE_KEY = "artex-strike_task_list_filters";

const TASK_STATUS_RANK = new Map(STATUS_OPTIONS.map((option, index) => [option.value, index]));

function taskIsPinned(task: Task): boolean {
  return task.pinned ?? Boolean(task.pinned_at);
}

function compareTaskIDs(left: string, right: string): number {
  return left.localeCompare(right, undefined, { numeric: true, sensitivity: "base" });
}

function taskCreatedUnix(task: Task): number {
  if (task.created_unix) return task.created_unix;
  const parsed = Date.parse(task.created_at);
  return Number.isNaN(parsed) ? 0 : Math.floor(parsed / 1000);
}

function compareTasks(left: Task, right: Task, field: TaskSortField, direction: SortDirection, nowSec: number): number {
  const leftPinned = taskIsPinned(left);
  const rightPinned = taskIsPinned(right);
  if (leftPinned !== rightPinned) return leftPinned ? -1 : 1;
  if (leftPinned && left.pinned_at !== right.pinned_at) {
    return (right.pinned_at ?? "").localeCompare(left.pinned_at ?? "");
  }

  let compared = 0;
  switch (field) {
    case "created":
      compared = taskCreatedUnix(left) - taskCreatedUnix(right);
      break;
    case "duration":
      compared = taskDuration(left, nowSec) - taskDuration(right, nowSec);
      break;
    case "status":
      compared = (TASK_STATUS_RANK.get(left.status) ?? 0) - (TASK_STATUS_RANK.get(right.status) ?? 0);
      break;
    default:
      compared = compareTaskIDs(left.id, right.id);
  }
  if (compared !== 0) return direction === "asc" ? compared : -compared;
  return -compareTaskIDs(left.id, right.id);
}

export default function TasksPage() {
  const { t, tf } = useT();
  const [activeTab, setActiveTab] = React.useState("current");
  const [tasks, setTasks] = React.useState<Task[]>([]);
  const [categories, setCategories] = React.useState<TaskCategory[]>([]);
  const [categoriesLoaded, setCategoriesLoaded] = React.useState(false);
  const [query, setQuery] = React.useState("");
  const [statusFilter, setStatusFilter] = React.useState<TaskStatus | "all">("all");
  const [categoryFilter, setCategoryFilter] = React.useState("all");
  const [filtersHydrated, setFiltersHydrated] = React.useState(false);
  const [sortPreference, setSortPreference, sortHydrated] = useStoredSortPreference(
    TASK_SORT_PREFERENCE_KEY,
    TASK_SORT_FIELDS,
    "id",
    "desc",
  );
  const { field: sortField, direction: sortDirection } = sortPreference;
  const [page, setPage] = React.useState(1);
  const [pageSize, setPageSize] = React.useState(20);
  const [nowSec, setNowSec] = React.useState(() => Math.floor(Date.now() / 1000));
  const [batchControlling, setBatchControlling] = React.useState<"pause" | "resume" | null>(null);
  const [movingCategory, setMovingCategory] = React.useState(false);
  // 콜드 스타트 안내: LLM 채널이 하나도 없으면 새 작업은 반드시 실행되지 않는다(점검 O1. 이전에는
  // 빈 체인 제출을 허용해 작업이 엔진까지 가서야 실패했음). null=확인 중이며 막지 않는다.
  const [llmReady, setLlmReady] = React.useState<boolean | null>(null);
  const [cleanupJobs, setCleanupJobs] = React.useState<CleanupJob[]>([]);
  const [retryingCleanup, setRetryingCleanup] = React.useState(false);

  // 삭제 이후의 트래픽/LLM/파일 정리는 서버 큐가 처리한다. 여기서는 진행 중인 작업만 폴링하여
  // “작업은 이미 사라졌지만 디스크의 무거운 작업은 아직 실행 중”임을 사용자에게 알린다.
  React.useEffect(() => {
    let alive = true;
    const tick = async () => {
      try {
        const res = await api.cleanupJobs(false);
        if (alive) {
          setCleanupJobs(res.jobs.filter((job) => job.state !== "done"));
        }
      } catch {
        // 정리 상태는 보조 정보이므로, 확인에 실패해도 사용자를 방해하지 않는다.
      }
    };
    void tick();
    const timer = window.setInterval(tick, 5000);
    return () => {
      alive = false;
      window.clearInterval(timer);
    };
  }, []);

  React.useEffect(() => {
    let alive = true;
    api
      .llmProfiles()
      .then((profiles) => {
        if (alive) setLlmReady(profiles.length > 0);
      })
      .catch(() => {
        // 확인에 실패해도 생성을 막지 않는다. 읽기 전용 확인 하나 때문에 사용자를 막지 말고 실행 시 오류로 폴백한다.
        if (alive) setLlmReady(null);
      });
    return () => {
      alive = false;
    };
  }, []);

  React.useEffect(() => {
    const raw = getLocalStorageValue(TASK_FILTER_PREFERENCE_KEY);
    if (raw) {
      try {
        const parsed = JSON.parse(raw) as { status?: unknown; category?: unknown };
        if (parsed.status === "all" || STATUS_OPTIONS.some((option) => option.value === parsed.status)) {
          setStatusFilter(parsed.status as TaskStatus | "all");
        }
        if (
          typeof parsed.category === "string" &&
          (parsed.category === "all" || parsed.category === UNCATEGORIZED_VALUE || /^\d+$/.test(parsed.category))
        ) {
          setCategoryFilter(parsed.category);
        }
      } catch {
        // Ignore malformed or legacy preferences and retain the defaults.
      }
    }
    setFiltersHydrated(true);
  }, []);

  React.useEffect(() => {
    if (!filtersHydrated) return;
    setLocalStorageValue(
      TASK_FILTER_PREFERENCE_KEY,
      JSON.stringify({ status: statusFilter, category: categoryFilter }),
    );
  }, [categoryFilter, filtersHydrated, statusFilter]);

  const filtered = React.useMemo(() => {
    const q = query.trim().toLowerCase();
    return tasks.filter((t) => {
      if (statusFilter !== "all" && t.status !== statusFilter) return false;
      if (categoryFilter === UNCATEGORIZED_VALUE && t.category_id != null) return false;
      if (
        categoryFilter !== "all" &&
        categoryFilter !== UNCATEGORIZED_VALUE &&
        String(t.category_id) !== categoryFilter
      )
        return false;
      if (!q) return true;
      return (
        (t.name ?? "").toLowerCase().includes(q) ||
        (t.category_name ?? "").toLowerCase().includes(q) ||
        t.description.toLowerCase().includes(q) ||
        t.goal.toLowerCase().includes(q) ||
        t.id.toLowerCase().includes(q)
      );
    });
  }, [tasks, query, statusFilter, categoryFilter]);

  const sortNowSec = sortField === "duration" ? nowSec : 0;
  const ordered = React.useMemo(() => {
    return [...filtered].sort((left, right) => compareTasks(left, right, sortField, sortDirection, sortNowSec));
  }, [filtered, sortDirection, sortField, sortNowSec]);

  const sortTasksBy = React.useCallback(
    (field: TaskSortField) => {
      setSortPreference((current) => {
        if (current.field !== field) return { field, direction: "desc" };
        return { field, direction: current.direction === "asc" ? "desc" : "asc" };
      });
    },
    [setSortPreference],
  );

  // reset to page 1 whenever filters or ordering change
  // biome-ignore lint/correctness/useExhaustiveDependencies: both filters intentionally reset pagination.
  React.useEffect(() => {
    setPage(1);
  }, [query, statusFilter, categoryFilter, sortField, sortDirection]);

  const paginated = React.useMemo(
    () => ordered.slice((page - 1) * pageSize, page * pageSize),
    [ordered, page, pageSize],
  );

  // 다중 선택 삭제: 선택은 페이지 이동/필터를 넘어 유지되고, 작업이 정말 사라졌을 때만(삭제됐거나 백엔드가 더는 반환하지 않음) 줄어든다.
  const [selectedIds, setSelectedIds] = React.useState<Set<string>>(() => new Set());

  React.useEffect(() => {
    setSelectedIds((prev) => {
      if (prev.size === 0) return prev;
      const live = new Set(tasks.map((t) => t.id));
      const next = new Set([...prev].filter((id) => live.has(id)));
      return next.size === prev.size ? prev : next;
    });
  }, [tasks]);

  const toggleSelected = React.useCallback((id: string, checked: boolean) => {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (checked) next.add(id);
      else next.delete(id);
      return next;
    });
  }, []);

  const pageIds = React.useMemo(() => paginated.map((t) => t.id), [paginated]);
  const pageSelectedCount = React.useMemo(
    () => pageIds.filter((id) => selectedIds.has(id)).length,
    [pageIds, selectedIds],
  );
  let headerChecked: boolean | "indeterminate" = false;
  if (pageIds.length > 0 && pageSelectedCount === pageIds.length) {
    headerChecked = true;
  } else if (pageSelectedCount > 0) {
    headerChecked = "indeterminate";
  }

  const toggleSelectedPage = React.useCallback(
    (checked: boolean) => {
      setSelectedIds((prev) => {
        const next = new Set(prev);
        for (const id of pageIds) {
          if (checked) next.add(id);
          else next.delete(id);
        }
        return next;
      });
    },
    [pageIds],
  );

  // lastRef holds the previous poll's serialized payload: the list is re-fetched every
  // POLL_MS but usually comes back unchanged, and setTasks on an identical payload would
  // re-render the whole page for nothing. Bail out when it matches.
  const lastRef = React.useRef<string>("");

  // 경쟁 상태를 막는 요청 순번: 늦게 도착한 옛 응답이 새 필터의 새 데이터를 덮어쓰면 안 된다(내부 버전 v0.12.63에서 차용).
  const taskLoadSeq = React.useRef(0);

  const load = React.useCallback(() => {
    const seq = ++taskLoadSeq.current;
    api
      .tasks()
      .then((r) => {
        if (seq !== taskLoadSeq.current) return;
        const next = r.tasks.map((t) => (t.id === r.active ? { ...t, active: true } : t));
        const sig = JSON.stringify(next);
        if (sig === lastRef.current) return;
        lastRef.current = sig;
        setTasks(next);
      })
      .catch(() => {
        // Polling is best-effort; the next interval retries automatically.
      });
  }, []);

  const loadCategories = React.useCallback(() => {
    api
      .taskCategories()
      .then((next) => {
        setCategories(next);
        setCategoriesLoaded(true);
      })
      .catch(() => {
        // Category management remains retryable without blocking the task list.
      });
  }, []);

  // 환경설정 하이드레이션이 끝나기 전에는 첫 조회를 보내지 않는다. 그러지 않으면 기본 정렬로 한 페이지를 먼저 가져온 뒤 하이드레이션된 조건으로 덮어써
  // 뒤로 가기/새로 고침 때 잠시 잘못된 목록이 보인다(내부 버전 v0.12.63에서 차용).
  const preferencesReady = filtersHydrated && sortHydrated;

  React.useEffect(() => {
    if (!preferencesReady) return;
    load();
    loadCategories();
    const i = setInterval(load, POLL_MS);
    return () => clearInterval(i);
  }, [preferencesReady, load, loadCategories]);

  const refreshCategoriesAndTasks = React.useCallback(() => {
    lastRef.current = "";
    loadCategories();
    load();
  }, [load, loadCategories]);

  const applyTaskCategoryMove = React.useCallback(
    (taskID: string, category: TaskCategory | null) => {
      setTasks((current) => {
        const next = current.map((task) =>
          task.id === taskID ? { ...task, category_id: category?.id, category_name: category?.name } : task,
        );
        lastRef.current = JSON.stringify(next);
        return next;
      });
      loadCategories();
    },
    [loadCategories],
  );

  React.useEffect(() => {
    if (!categoriesLoaded) return;
    if (categoryFilter === "all" || categoryFilter === UNCATEGORIZED_VALUE) return;
    if (!categories.some((category) => String(category.id) === categoryFilter)) setCategoryFilter("all");
  }, [categories, categoriesLoaded, categoryFilter]);

  // 정말 running 작업이 있을 때만 매초 tick 한다. 그 외에는 「실행 시간」이 고정 값이라 헛도는 tick이
  // 표 전체를 공연히 다시 렌더링한다.
  const hasRunning = React.useMemo(() => tasks.some((t) => t.status === "running"), [tasks]);

  // tick every second so running tasks' 실행 시간 counts up live.
  React.useEffect(() => {
    if (!hasRunning) return;
    setNowSec(Math.floor(Date.now() / 1000));
    const i = setInterval(() => setNowSec(Math.floor(Date.now() / 1000)), 1000);
    return () => clearInterval(i);
  }, [hasRunning]);

  const deleteTask = React.useCallback(
    async (id: string, options: DeleteTaskOptions) => {
      try {
        const result = await api.deleteTask(id, options);
        const suffix =
          result.cleanup_queued || options.delete_traffic || options.delete_llm_records || options.delete_files
            ? tfNow("tasks.i359", "; 트래픽/파일/감사 정리는 백그라운드로 이동")
            : "";
        if (result.cleanup_warning) {
          toast.warning(
            tfNow("tasks.i360", "{result}{suffix}; 일부 외부 데이터 정리 미완료: {cleanupWarning}", {
              result: deleteSummary(result),
              suffix: suffix,
              cleanupWarning: result.cleanup_warning,
            }),
          );
        } else {
          toast.success(`${deleteSummary(result)}${suffix}`);
        }
        load();
      } catch (e) {
        toast.error(tfNow("chat.i029", "삭제 실패: {message}", { message: (e as Error).message }));
        throw e;
      }
    },
    [load],
  );

  // controlTask는 인라인 일시중지/계속이다. 일괄은 controlTasksBatch를, 한 행은 단일 작업 인터페이스를 써서
  // 「먼저 선택하고 일괄을 누르는」 과정을 없앤다. lastRef를 비워 다음 폴링이 페이로드가 같아도 받아들이게 한다. 그러지 않으면
  // 상태 반영이 중복 제거에 막혀 버튼이 반응하지 않는 것처럼 보인다.
  const controlTask = React.useCallback(
    async (id: string, action: "pause" | "resume") => {
      try {
        const result = await api.controlTask(id, action);
        toast.success(
          action === "pause"
            ? tfNow("tasks.i361", "작업 #{id} 일시 정지됨", { id: id })
            : tfNow("tasks.i362", "작업 #{id} 재개됨{queued}", {
                id: id,
                queued: result.queued ? tfNow("tasks.i363", ", 큐에 들어감") : "",
              }),
        );
      } catch (e) {
        toast.error(
          tfNow("tasks.i364", "{pause} 실패: {message}", {
            pause: action === "pause" ? tfNow("tasks.control.pause", "일시중지") : tfNow("tasks.i365", "재개"),
            message: (e as Error).message,
          }),
        );
      } finally {
        // 성공하든 실패하든 새로 고친다. 실패는 대개 상태가 이미 바뀐 것이며, 다시 가져와야 버튼이 올바른 형태로 돌아온다.
        lastRef.current = "";
        load();
      }
    },
    [load],
  );

  const renameTask = React.useCallback(
    async (task: Task, name: string) => {
      try {
        await api.renameTask(task.id, name);
        toast.success(tfNow("tasks.i366", "작업 #{id} 이름 변경됨", { id: task.id }));
        lastRef.current = "";
        load();
      } catch (error) {
        toast.error(tfNow("chat.i036", "이름 변경 실패: {message}", { message: (error as Error).message }));
        throw error;
      }
    },
    [load],
  );

  // restartTask는 시간 초과된 작업의 「다시 시작」이다. timeout → running으로 이어서 실행하며, 그래프/발견 항목을 모두 유지한다.
  // 중복 클릭은 백엔드의 원자적 가드가 폴백으로 막으며(timeout 상태가 아니면 409 반환), 여기서는 평소처럼 목록을 새로 고쳐 표시한다.
  const restartTask = React.useCallback(
    async (id: string) => {
      try {
        const result = await api.restartTask(id);
        toast.success(
          tfNow("tasks.i367", "작업 #{id} 재시작됨{resetIntents}", {
            id: id,
            resetIntents:
              result.reset_intents > 0
                ? tfNow("tasks.i334", ", 잔여 인텐트 {resetIntents}개 리셋", { resetIntents: result.reset_intents })
                : "",
          }),
        );
      } catch (e) {
        toast.error(tfNow("tasks.i335", "재시작 실패: {message}", { message: (e as Error).message }));
      } finally {
        lastRef.current = "";
        load();
      }
    },
    [load],
  );

  // reopenTask 종료 상태 복구 후 이어서 실행(7차 묶음 A11): 모든 성과를 유지하고 예산만 초기화해 계속 실행한다.
  // done/failed를 다룬다(timeout은 restartTask 사용). 중복 클릭은 백엔드 가드가 폴백으로 막는다(종료 상태가 아니면 409).
  const reopenTask = React.useCallback(
    async (task: Task) => {
      try {
        const result = await api.reopenTask(task.id);
        if (result.queued) {
          toast.success(tfNow("tasks.reopenQueued", "작업 #{id} 재개됨 (동시 실행 한도 초과, 대기열에서 대기)", { id: task.id }));
        } else {
          toast.success(tfNow("tasks.reopenOk", "작업 #{id} 재개됨: 결과 모두 유지, 예산 초기화", { id: task.id }));
        }
      } catch (e) {
        toast.error(tfNow("tasks.reopenFail", "재개 실패: {message}", { message: (e as Error).message }));
      } finally {
        lastRef.current = "";
        load();
      }
    },
    [load],
  );

  const toggleTaskPinned = React.useCallback(
    async (task: Task) => {
      const pinned = taskIsPinned(task);
      try {
        await api.pinTask(task.id, !pinned);
        toast.success(
          pinned
            ? tfNow("tasks.i368", "작업 #{id} 고정 해제됨", { id: task.id })
            : tfNow("tasks.i369", "작업 #{id} 고정됨", { id: task.id }),
        );
        lastRef.current = "";
        load();
      } catch (error) {
        toast.error(
          tfNow("chat.i035", "{pinned} 실패: {message}", {
            pinned: pinned ? tfNow("chat.i020", "고정 해제") : tfNow("chat.i021", "고정"),
            message: (error as Error).message,
          }),
        );
        throw error;
      }
    },
    [load],
  );

  const queueTaskArchive = React.useCallback(
    async (task: Task) => {
      try {
        await api.archiveTask(task.id);
        toast.success(tfNow("tasks.i370", "작업 #{id} 아카이브 큐 진입", { id: task.id }));
        setActiveTab("archived");
        lastRef.current = "";
        load();
      } catch (error) {
        toast.error(tfNow("tasks.i332", "아카이브 실패: {message}", { message: (error as Error).message }));
        throw error;
      }
    },
    [load],
  );

  // deleteTasks는 선택한 작업을 하나씩 삭제한다. 백엔드에 일괄 인터페이스가 없고, 한 건 삭제도 자산/트래픽/파일을 함께 정리하므로
  // 순차 실행하여 백엔드에 한꺼번에 부하를 주지 않는다. 성공한 것은 선택 집합에서 빼고, 실패한 것은 재시도할 수 있게 남긴다.
  const deleteTasks = React.useCallback(
    async (ids: string[], options: DeleteTaskOptions, onProgress: (done: number) => void) => {
      const total: DeleteCounts = {
        assets_deleted: 0,
        assets_detached: 0,
        traffic_deleted: 0,
        files_deleted: false,
        findings_deleted: 0,
        llm_records_deleted: 0,
      };
      const deleted: string[] = [];
      const failed: { id: string; message: string }[] = [];
      const warnings: string[] = [];

      for (const id of ids) {
        try {
          const r = await api.deleteTask(id, options);
          total.assets_deleted += r.assets_deleted;
          total.assets_detached += r.assets_detached;
          total.traffic_deleted += r.traffic_deleted;
          total.files_deleted = total.files_deleted || r.files_deleted;
          total.findings_deleted += r.findings_deleted;
          total.llm_records_deleted += r.llm_records_deleted;
          if (r.cleanup_warning) warnings.push(`#${id}：${r.cleanup_warning}`);
          deleted.push(id);
        } catch (e) {
          failed.push({ id, message: (e as Error).message });
        }
        onProgress(deleted.length + failed.length);
      }

      if (deleted.length > 0) {
        setSelectedIds((prev) => {
          const next = new Set(prev);
          for (const id of deleted) next.delete(id);
          return next;
        });
        const details = deleteDetails(total);
        const summary = tfNow("tasks.i371", "{length}개 작업 삭제됨{join}", {
          length: deleted.length,
          join: details.length > 0 ? `（${details.join("，")}）` : "",
        });
        if (warnings.length > 0) {
          toast.warning(
            tfNow("tasks.i372", "{summary}; 일부 외부 데이터 정리 미완료: {join}", {
              summary: summary,
              join: warnings.join("；"),
            }),
          );
        } else {
          toast.success(summary);
        }
      }
      if (failed.length > 0) {
        const head = failed
          .slice(0, 3)
          .map((f) => `#${f.id}（${f.message}）`)
          .join("；");
        toast.error(
          tfNow("tasks.i373", "{length}개 작업 삭제 실패: {head}{length2}", {
            length: failed.length,
            head: head,
            length2: failed.length > 3 ? tfNow("chat.i033", " 등") : "",
          }),
        );
      }
      load();
    },
    [load],
  );

  const selectedTasks = React.useMemo(() => tasks.filter((task) => selectedIds.has(task.id)), [tasks, selectedIds]);
  const pausableTaskIDs = React.useMemo(
    () => selectedTasks.filter((task) => taskControlAction(task.status) === "pause").map((task) => task.id),
    [selectedTasks],
  );
  const resumableTaskIDs = React.useMemo(
    () => selectedTasks.filter((task) => taskControlAction(task.status) === "resume").map((task) => task.id),
    [selectedTasks],
  );
  const archivableTaskIDs = React.useMemo(
    () => selectedTasks.filter((task) => ARCHIVABLE_STATUSES.has(task.status) && !task.queued).map((task) => task.id),
    [selectedTasks],
  );

  const archiveSelectedTasks = React.useCallback(async () => {
    if (archivableTaskIDs.length === 0) return;
    const result = await api.archiveTasks(archivableTaskIDs);
    const succeeded = result.items.filter((item) => item.ok);
    const failed = result.items.filter((item) => !item.ok);
    if (succeeded.length > 0)
      toast.success(tfNow("tasks.i374", "{length}개 작업을 아카이브 큐에 추가", { length: succeeded.length }));
    if (failed.length > 0) {
      toast.error(
        tfNow("tasks.i375", "{length}개 작업은 아카이브 불가: {join}", {
          length: failed.length,
          join: failed
            .slice(0, 3)
            .map((item) =>
              tfNow("tasks.i376", "#{id}（{error}）", {
                id: item.id,
                error: item.error || tfNow("tasks.i377", "상태 변경됨"),
              }),
            )
            .join("；"),
        }),
      );
    }
    setSelectedIds(new Set());
    setActiveTab("archived");
    lastRef.current = "";
    load();
  }, [archivableTaskIDs, load]);

  const controlSelectedTasks = React.useCallback(
    async (action: "pause" | "resume", ids: string[]) => {
      if (ids.length === 0 || batchControlling) return;
      if (ids.length > 100) {
        toast.error(tfNow("tasks.i378", "한 번에 최대 100개 작업 제어"));
        return;
      }
      setBatchControlling(action);
      try {
        const result = await api.controlTasksBatch(ids, action);
        const succeeded = result.items.filter((item) => item.ok);
        const failed = result.items.filter((item) => !item.ok);
        if (succeeded.length > 0) {
          toast.success(
            action === "pause"
              ? tfNow("tasks.i379", "{length}개 작업 일시 정지됨", { length: succeeded.length })
              : tfNow("tasks.i380", "{length}개 작업 재개됨{queued}", {
                  length: succeeded.length,
                  queued: succeeded.some((item) => item.queued) ? tfNow("tasks.i381", ", 일부 작업은 큐에 들어감") : "",
                }),
          );
        }
        if (failed.length > 0) {
          const details = failed
            .slice(0, 3)
            .map((item) =>
              tfNow("tasks.i376", "#{id}（{error}）", {
                id: item.id,
                error: item.error || tfNow("tasks.i377", "상태 변경됨"),
              }),
            )
            .join("；");
          toast.error(
            tfNow("tasks.i382", "{length}개 작업 실패: {details}{length2}", {
              length: failed.length,
              details: details,
              length2: failed.length > 3 ? tfNow("chat.i033", " 등") : "",
            }),
          );
        }
        lastRef.current = "";
        load();
      } catch (error) {
        toast.error(
          tfNow("tasks.i364", "{pause} 실패: {message}", {
            pause: action === "pause" ? tfNow("tasks.i383", "일괄 일시 정지") : tfNow("tasks.i384", "일괄 재개"),
            message: (error as Error).message,
          }),
        );
      } finally {
        setBatchControlling(null);
      }
    },
    [batchControlling, load],
  );

  // 백엔드는 전체 분류 기록을 하나의 트랜잭션에 넣으므로, 실패 항목은 선택한 뒤 삭제된 작업일 수밖에 없다.
  const moveSelectedTasksCategory = React.useCallback(
    async (categoryID?: number) => {
      const ids = [...selectedIds];
      if (ids.length === 0 || movingCategory) return;
      if (ids.length > 100) {
        toast.error(tfNow("tasks.i385", "한 번에 최대 100개 작업 분류 변경"));
        return;
      }
      setMovingCategory(true);
      try {
        const result = await api.updateTasksCategory(ids, categoryID);
        const succeeded = result.items.filter((item) => item.ok);
        const failed = result.items.filter((item) => !item.ok);
        const target = result.category?.name ?? tfNow("tasks.uncategorized", "미분류");
        if (succeeded.length > 0) {
          toast.success(
            tfNow("tasks.i386", "{length}개 작업을 「{target}」(으)로 이동", { length: succeeded.length, target: target }),
          );
          setSelectedIds(new Set());
        }
        if (failed.length > 0) {
          const details = failed
            .slice(0, 3)
            .map((item) =>
              tfNow("tasks.i376", "#{id}（{error}）", {
                id: item.id,
                error: item.error || tfNow("tasks.i387", "작업이 더 이상 존재하지 않음"),
              }),
            )
            .join("；");
          toast.error(
            tfNow("tasks.i388", "{length}개 작업 이동 불가: {details}{length2}", {
              length: failed.length,
              details: details,
              length2: failed.length > 3 ? tfNow("chat.i033", " 등") : "",
            }),
          );
        }
        refreshCategoriesAndTasks();
      } catch (error) {
        toast.error(tfNow("tasks.i389", "분류 변경 실패: {message}", { message: (error as Error).message }));
      } finally {
        setMovingCategory(false);
      }
    },
    [movingCategory, refreshCategoriesAndTasks, selectedIds],
  );

  const retryCleanup = React.useCallback(async (id: number) => {
    setRetryingCleanup(true);
    try {
      await api.retryCleanupJob(id);
      toast.success(tfNow("tasks.i390", "정리 작업 재큐잉됨"));
      const res = await api.cleanupJobs(false);
      setCleanupJobs(res.jobs.filter((job) => job.state !== "done"));
    } catch (error) {
      toast.error(tfNow("tasks.i391", "정리 재시도 실패: {message}", { message: (error as Error).message }));
    } finally {
      setRetryingCleanup(false);
    }
  }, []);

  return (
    <div className="flex min-w-0 flex-col gap-5">
      <StatHero
        eyebrow={t("tasks.eyebrow")}
        title={t("tasks.title")}
        description={t("tasks.description")}
        actions={
          <div className="flex flex-wrap items-center gap-2">
            <BatchCreateDialog onCreated={refreshCategoriesAndTasks} />
            <CreateTaskSheet
              tasks={tasks}
              categories={categories}
              onCreated={refreshCategoriesAndTasks}
              onCategoriesChanged={refreshCategoriesAndTasks}
            />
          </div>
        }
        stats={[
          { label: t("tasks.running"), value: tasks.filter((t) => taskEffectiveStatus(t) === "running").length },
          { label: t("tasks.queued"), value: tasks.filter((t) => taskEffectiveStatus(t) === "queued").length },
          {
            label: t("tasks.table.findings"),
            value: tasks.reduce(
              (n, t) =>
                n +
                (t.findings?.critical ?? 0) +
                (t.findings?.high ?? 0) +
                (t.findings?.medium ?? 0) +
                (t.findings?.low ?? 0),
              0,
            ),
          },
        ]}
      />
      {cleanupJobs.length > 0 && <CleanupBanner jobs={cleanupJobs} retrying={retryingCleanup} onRetry={retryCleanup} />}
      <Tabs value={activeTab} onValueChange={setActiveTab} className="gap-4">
        <TabsList variant="line" className="mb-1">
          <TabsTrigger value="current">{t("tasks.tab.current")}</TabsTrigger>
          <TabsTrigger value="archived">{t("tasks.tab.archived")}</TabsTrigger>
        </TabsList>
        <TabsContent value="current">
          <Card>
            <CardContent className="flex flex-col gap-4 px-0 pt-6">
              <div className="flex flex-wrap items-center gap-2 px-4 lg:px-6">
                <div className="relative w-full sm:max-w-xs">
                  <SearchIcon className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
                  <Input
                    placeholder={tf("tasks.searchPlaceholder", "설명·목표·ID 검색")}
                    value={query}
                    onChange={(e) => setQuery(e.target.value)}
                    className="pl-8"
                  />
                  {query && (
                    <button
                      type="button"
                      onClick={() => setQuery("")}
                      aria-label={tf("tasks.clearSearch", "검색 지우기")}
                      className="absolute top-1/2 right-2 -translate-y-1/2 text-muted-foreground hover:text-foreground"
                    >
                      <XIcon className="size-4" />
                    </button>
                  )}
                </div>
                <Select value={statusFilter} onValueChange={(v) => setStatusFilter(v as TaskStatus | "all")}>
                  <SelectTrigger className="w-36">
                    <SelectValue placeholder={t("common.status")} />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectGroup>
                      <SelectItem value="all">{tf("tasks.filter.allStatuses", "전체 상태")}</SelectItem>
                      {STATUS_OPTIONS.map((s) => (
                        <SelectItem key={s.value} value={s.value}>
                          {tf(`status.task.${s.value}`, "")}
                        </SelectItem>
                      ))}
                    </SelectGroup>
                  </SelectContent>
                </Select>
                <Select value={categoryFilter} onValueChange={setCategoryFilter}>
                  <SelectTrigger className="w-40">
                    <SelectValue placeholder={tf("tasks.filter.category", "카테고리")} />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectGroup>
                      <SelectItem value="all">{tf("tasks.filter.allCategories", "전체 카테고리")}</SelectItem>
                      <SelectItem value={UNCATEGORIZED_VALUE}>{tf("tasks.uncategorized", "미분류")}</SelectItem>
                      {categories.map((category) => (
                        <SelectItem key={category.id} value={String(category.id)}>
                          {category.name}
                        </SelectItem>
                      ))}
                    </SelectGroup>
                  </SelectContent>
                </Select>
                <span className="text-muted-foreground text-xs tabular-nums">
                  {filtered.length}/{tasks.length} {tfNow("traffic.totalUnit", "건")}
                </span>
                {selectedIds.size > 0 && (
                  <>
                    <span className="text-xs tabular-nums">
                      {tf("tasks.selectedCount", "{n}개 선택", { n: selectedIds.size })}
                    </span>
                    <Button size="sm" variant="ghost" onClick={() => setSelectedIds(new Set())}>
                      {tf("tasks.clearSelection", "선택 해제")}
                    </Button>
                    {pausableTaskIDs.length > 0 && (
                      <Button
                        size="sm"
                        variant="outline"
                        disabled={batchControlling !== null}
                        onClick={() => void controlSelectedTasks("pause", pausableTaskIDs)}
                      >
                        {batchControlling === "pause" ? (
                          <Spinner data-icon="inline-start" />
                        ) : (
                          <PauseIcon data-icon="inline-start" />
                        )}
                        {t("tasks.control.pause")} {pausableTaskIDs.length}
                      </Button>
                    )}
                    {resumableTaskIDs.length > 0 && (
                      <Button
                        size="sm"
                        variant="outline"
                        disabled={batchControlling !== null}
                        onClick={() => void controlSelectedTasks("resume", resumableTaskIDs)}
                      >
                        {batchControlling === "resume" ? (
                          <Spinner data-icon="inline-start" />
                        ) : (
                          <PlayIcon data-icon="inline-start" />
                        )}
                        {t("tasks.control.resume")} {resumableTaskIDs.length}
                      </Button>
                    )}
                    {archivableTaskIDs.length > 0 && (
                      <ArchiveConfirmDialog
                        count={archivableTaskIDs.length}
                        onConfirm={archiveSelectedTasks}
                        trigger={
                          <Button size="sm" variant="outline">
                            <ArchiveIcon data-icon="inline-start" />
                            {tf("tasks.archiveN", "보관 {n}", { n: archivableTaskIDs.length })}
                          </Button>
                        }
                      />
                    )}
                    <MoveTasksCategoryDialog
                      categories={categories}
                      count={selectedIds.size}
                      moving={movingCategory}
                      onMove={moveSelectedTasksCategory}
                    />
                    <BulkDeleteTasksDialog ids={[...selectedIds]} onDelete={deleteTasks} />
                  </>
                )}
                <ConcurrencySettingsDialog />
                <CategoryManagementSheet
                  categories={categories}
                  tasks={tasks}
                  onChanged={refreshCategoriesAndTasks}
                  onTaskMoved={applyTaskCategoryMove}
                />
                <BatchCreateDialog onCreated={refreshCategoriesAndTasks} />
                <CreateTaskSheet
                  tasks={tasks}
                  categories={categories}
                  onCreated={refreshCategoriesAndTasks}
                  onCategoriesChanged={refreshCategoriesAndTasks}
                />
              </div>

              {tasks.length === 0 ? (
                llmReady === false ? (
                  // 콜드 스타트 첫 화면: LLM을 설정하지 않았을 때 빈 목록만 보이면 막막하므로 다음 단계를 바로 알려 준다.
                  <div className="mx-4 flex flex-col items-center justify-center gap-3 rounded-lg border border-dashed py-16 text-center lg:mx-6">
                    <p className="font-medium text-sm text-foreground">
                      {tf("tasks.emptyNoLLMTitle", "먼저 LLM 채널을 설정한 뒤 첫 작업을 만드세요")}
                    </p>
                    <p className="text-muted-foreground max-w-md text-sm">
                      {tf(
                        "tasks.emptyNoLLMBody",
                        "탐색은 LLM 멀티 에이전트가 구동합니다. 사용 가능한 채널이 없으면 작업이 진행되지 않습니다. Anthropic/OpenAI/호환 게이트웨이 지원. 2개 이상 채널 로테이션 권장.",
                      )}
                    </p>
                    <Button asChild size="sm">
                      <Link href="/system/llm">{tf("tasks.goConfigureLLM", "LLM 설정하러 가기")}</Link>
                    </Button>
                  </div>
                ) : (
                  <div className="mx-4 flex items-center justify-center rounded-lg border border-dashed py-20 text-muted-foreground text-sm lg:mx-6">
                    {tf("tasks.emptyNoTasks", "작업 없음. 오른쪽 위 '새 작업'으로 시작하세요.")}
                  </div>
                )
              ) : filtered.length === 0 ? (
                <div className="mx-4 flex items-center justify-center rounded-lg border border-dashed py-20 text-muted-foreground text-sm lg:mx-6">
                  {tf("tasks.emptyNoMatch", "일치하는 작업이 없습니다.")}
                </div>
              ) : (
                <>
                  {/* 모바일(<md) 카드 목록: 표가 1624px 너비라 모바일에서는 ID/동작 두 열만 남는다.
                    카드는 이름/상태/설명/목표 진행률/취약점 수/시간/Token/동작을 모두 한 화면에 담는다. */}
                  <div className="divide-y border-t md:hidden">
                    {paginated.map((task) => (
                      <TaskMobileCard
                        key={task.id}
                        task={task}
                        nowSec={task.status === "running" ? nowSec : 0}
                        onDelete={deleteTask}
                        onControl={controlTask}
                        onRestart={restartTask}
                        onReopen={reopenTask}
                        onRename={renameTask}
                        onTogglePinned={toggleTaskPinned}
                        onArchive={queueTaskArchive}
                        selected={selectedIds.has(task.id)}
                        onSelectedChange={toggleSelected}
                      />
                    ))}
                  </div>
                  <Table className="hidden **:data-[slot='table-cell']:px-4 **:data-[slot='table-head']:px-4 md:table">
                    <TableHeader className="[&_tr]:border-t">
                      <TableRow>
                        <TableHead className="w-10">
                          <Checkbox
                            checked={headerChecked}
                            onCheckedChange={(checked) => toggleSelectedPage(checked === true)}
                            aria-label={tf("tasks.selectAllPage", "이 페이지 전체 작업 선택")}
                          />
                        </TableHead>
                        <SortableTaskHead
                          field="id"
                          label={t("tasks.table.id")}
                          activeField={sortField}
                          direction={sortDirection}
                          className="w-24 font-mono text-[11px]"
                          onSort={sortTasksBy}
                        />
                        <TableHead>{t("tasks.table.name")}</TableHead>
                        <TableHead className="hidden min-[1700px]:table-cell">{t("tasks.table.description")}</TableHead>
                        <TableHead className="hidden min-[1700px]:table-cell">{t("tasks.table.goal")}</TableHead>
                        <SortableTaskHead
                          field="status"
                          label={t("tasks.table.status")}
                          activeField={sortField}
                          direction={sortDirection}
                          onSort={sortTasksBy}
                        />
                        <TableHead className="hidden w-20 text-center xl:table-cell">
                          {t("tasks.table.goalProgress")}
                        </TableHead>
                        <TableHead
                          className="hidden w-32 text-center xl:table-cell"
                          title={tf("tasks.sevHeader", "치명/높음/중간/낮음")}
                        >
                          {t("tasks.table.findings")}
                        </TableHead>
                        <TableHead className="w-24 text-center" title={tf("shell.runningWorkers", "실행 중 워커")}>
                          Worker
                        </TableHead>
                        <TableHead className="text-center">{tf("tasks.runningWorkersCol", "실행 중 워커")}</TableHead>
                        <SortableTaskHead
                          field="created"
                          label={tf("tasks.createdCol", "생성 시각")}
                          activeField={sortField}
                          direction={sortDirection}
                          align="right"
                          onSort={sortTasksBy}
                        />
                        <SortableTaskHead
                          field="duration"
                          label={tf("tasks.durationCol", "실행 시간")}
                          activeField={sortField}
                          direction={sortDirection}
                          align="right"
                          onSort={sortTasksBy}
                        />
                        <TableHead
                          className="hidden w-44 text-right min-[1700px]:table-cell"
                          title={tf("tasks.tokenHeader", "입력/캐시/출력(행 호버로 정확값)")}
                        >
                          {t("tasks.table.token")}
                        </TableHead>
                        <TableHead className="sticky right-0 z-10 w-60 bg-card text-right shadow-[-1px_0_0_0_var(--border)]">
                          {t("common.actions")}
                        </TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {paginated.map((task) => (
                        <TaskRow
                          key={task.id}
                          task={task}
                          // running 작업만 nowSec을 받고 나머지 행은 0을 받는다. props가 바뀌지 않으므로 memo가 매초 tick
                          // 때문에 생기는 표 전체 재렌더링을 막고, 실행 중인 몇 행만 시간이 흐르게 한다.
                          nowSec={task.status === "running" ? nowSec : 0}
                          onDelete={deleteTask}
                          onControl={controlTask}
                          onRestart={restartTask}
                          onReopen={reopenTask}
                          onRename={renameTask}
                          onTogglePinned={toggleTaskPinned}
                          onArchive={queueTaskArchive}
                          selected={selectedIds.has(task.id)}
                          onSelectedChange={toggleSelected}
                        />
                      ))}
                    </TableBody>
                  </Table>
                </>
              )}
              <TablePagination
                page={page}
                pageSize={pageSize}
                total={filtered.length}
                onPageChange={setPage}
                onPageSizeChange={(nextPageSize) => {
                  setPageSize(nextPageSize);
                  setPage(1);
                }}
              />
            </CardContent>
          </Card>
        </TabsContent>
        <TabsContent value="archived">
          <TaskArchivesPanel onChanged={load} />
        </TabsContent>
      </Tabs>
    </div>
  );
}

function taskSortIcon(active: boolean, direction: SortDirection) {
  if (!active) {
    return <ArrowUpDownIcon className="size-3.5 opacity-40 transition-opacity group-hover/sort:opacity-100" />;
  }
  if (direction === "asc") return <ArrowUpIcon className="size-3.5" />;
  return <ArrowDownIcon className="size-3.5" />;
}

function SortableTaskHead({
  field,
  label,
  activeField,
  direction,
  align = "left",
  className,
  onSort,
}: {
  field: TaskSortField;
  label: string;
  activeField: TaskSortField;
  direction: SortDirection;
  align?: "left" | "right";
  className?: string;
  onSort: (field: TaskSortField) => void;
}) {
  const active = activeField === field;
  let ariaSort: React.AriaAttributes["aria-sort"] = "none";
  if (active) ariaSort = direction === "asc" ? "ascending" : "descending";

  let actionLabel = tfNow("tasks.i392", "{label} 내림차순 정렬", { label: label });
  if (active)
    actionLabel = tfNow("tasks.i393", "{label} 현재 {asc}, 클릭 시 정렬 전환", {
      label: label,
      asc: direction === "asc" ? tfNow("tasks.i090", "오름차순") : tfNow("tasks.i091", "내림차순"),
    });

  return (
    <TableHead className={className} aria-sort={ariaSort}>
      <button
        type="button"
        className={cn(
          "group/sort inline-flex h-full w-full items-center gap-1 outline-none focus-visible:underline",
          align === "right" && "justify-end",
        )}
        aria-label={actionLabel}
        onClick={() => onSort(field)}
      >
        <span>{label}</span>
        {taskSortIcon(active, direction)}
      </button>
    </TableHead>
  );
}

function ConcurrencySettingsDialog() {
  const [open, setOpen] = React.useState(false);
  const [enabled, setEnabled] = React.useState(false);
  const [limit, setLimit] = React.useState("5");
  const [loading, setLoading] = React.useState(false);
  const [saving, setSaving] = React.useState(false);

  React.useEffect(() => {
    if (!open) return;
    setLoading(true);
    api
      .settings()
      .then((settings) => {
        setEnabled(!!settings.task_concurrency_enabled);
        setLimit(String(settings.task_concurrency_limit ?? 5));
      })
      .catch(() => {
        // Keep the dialog usable with defaults; reopening retries the request.
      })
      .finally(() => setLoading(false));
  }, [open]);

  async function save() {
    const nextLimit = Math.max(1, Math.floor(Number(limit) || 5));
    setSaving(true);
    try {
      await api.setSettings({ task_concurrency_enabled: enabled, task_concurrency_limit: nextLimit });
      toast.success(
        enabled
          ? tfNow("tasks.i394", "동시 제한 켜짐: 동시 실행 최대 {nextlimit}개 작업", { nextlimit: nextLimit })
          : tfNow("tasks.i395", "작업 동시 제한 꺼짐"),
      );
      setOpen(false);
    } catch (error) {
      toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (error as Error).message }));
    } finally {
      setSaving(false);
    }
  }

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger asChild>
        <Button size="sm" variant="outline" className="ml-auto" aria-label={tfNow("tasks.i396", "작업 동시 설정")}>
          <SlidersHorizontalIcon /> {tfNow("tasks.i706", "동시 실행 설정")}
        </Button>
      </DialogTrigger>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>{tfNow("tasks.i397", "작업 동시 제한")}</DialogTitle>
          <DialogDescription>
            {tfNow("tasks.i707", "동시에 실행되는 작업 수를 제한합니다. 한도에 도달하면 새 작업이 생성된 순서대로 대기열에 추가되고 슬롯을 사용할 수 있게 되면 자동으로 시작됩니다.")}
          </DialogDescription>
        </DialogHeader>
        <div className="grid gap-5 py-2">
          <div className="flex items-center justify-between gap-4">
            <div className="grid gap-1">
              <Label htmlFor="task-concurrency-enabled">{tfNow("tasks.i398", "작업 동시 제한 활성화")}</Label>
              <span className="text-muted-foreground text-xs">{tfNow("tasks.i399", "기본 꺼짐")}</span>
            </div>
            <Switch id="task-concurrency-enabled" checked={enabled} onCheckedChange={setEnabled} disabled={loading} />
          </div>
          {enabled && (
            <div className="grid gap-2">
              <Label htmlFor="task-concurrency-limit">{tfNow("tasks.i400", "동시 실행 상한")}</Label>
              <Input
                id="task-concurrency-limit"
                type="number"
                min={1}
                className="w-32"
                value={limit}
                onChange={(event) => setLimit(event.target.value)}
                disabled={loading}
              />
            </div>
          )}
        </div>
        <DialogFooter>
          <DialogClose asChild>
            <Button variant="outline">{tfNow("common.cancel", "취소")}</Button>
          </DialogClose>
          <Button onClick={save} disabled={loading || saving}>
            {saving && <Loader2Icon className="animate-spin" />} {tfNow("common.save", "저장")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

// TaskRow renders one row of the task table. Memoized so the per-second 실행 시간 tick and
// the POLL_MS list refresh only re-render the rows whose data actually moved — a table page
// is 20 rows × (StatusBadge + Link + a Radix AlertDialog tree), far too heavy to rebuild
// wholesale on every parent render.
const TaskRow = React.memo(function TaskRow({
  task,
  nowSec,
  onDelete,
  onControl,
  onRestart,
  onReopen,
  onRename,
  onTogglePinned,
  onArchive,
  selected,
  onSelectedChange,
}: {
  task: Task;
  nowSec: number;
  onDelete: (id: string, options: DeleteTaskOptions) => Promise<void>;
  onControl: (id: string, action: "pause" | "resume") => Promise<void>;
  onRestart: (id: string) => Promise<void>;
  onReopen: (task: Task) => Promise<void>;
  onRename: (task: Task, name: string) => Promise<void>;
  onTogglePinned: (task: Task) => Promise<void>;
  onArchive: (task: Task) => Promise<void>;
  selected: boolean;
  onSelectedChange: (id: string, checked: boolean) => void;
}) {
  return (
    <TableRow className="group border-border/60" data-state={selected ? "selected" : undefined}>
      <TableCell>
        <Checkbox
          checked={selected}
          onCheckedChange={(checked) => onSelectedChange(task.id, checked === true)}
          aria-label={tfNow("tasks.i401", "작업 {id} 선택", { id: task.id })}
        />
      </TableCell>
      <TableCell>
        <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-xs">{task.id}</code>
      </TableCell>
      <TableCell className="font-medium">
        <div className="flex max-w-xs items-center gap-2">
          <TaskNameEditor task={task} onRename={onRename} />
          {task.active && <StarIcon className="size-4 shrink-0 fill-warning text-warning" />}
          {taskIsPinned(task) && (
            <PinIcon className="size-4 shrink-0 text-primary" aria-label={tfNow("chat.i017", "고정됨")} />
          )}
        </div>
      </TableCell>
      <TableCell className="hidden max-w-40 text-muted-foreground min-[1700px]:table-cell">
        <Link
          href={`/function/tasks/detail?id=${encodeURIComponent(task.id)}`}
          className="block truncate rounded-sm hover:text-foreground hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          title={task.description}
        >
          {task.description}
        </Link>
      </TableCell>
      <TableCell className="hidden max-w-40 truncate text-muted-foreground min-[1700px]:table-cell" title={task.goal}>
        {task.goal}
      </TableCell>
      <TableCell>
        <div className="flex items-center justify-center gap-1">
          <StatusBadge domain="task" value={task.status} dot />
          {/* 자율 진행 배지: 자율 진행을 켰고 작업이 실행/일시중지 중일 때 표시한다(실행 중/일시중지일 때만 진행 속도에 신경 쓸 필요가 있음) */}
          {task.autopilot === true && (task.status === "running" || task.status === "paused") && (
            <Badge variant="secondary" className="px-1.5 text-[10px] text-primary" title="자율 진행 중">
              자율
            </Badge>
          )}
        </div>
      </TableCell>
      <TableCell className="text-center text-muted-foreground text-xs tabular-nums">
        {typeof task.goals_total === "number" && task.goals_total > 0 ? (
          `${task.goals_met}/${task.goals_total}`
        ) : (
          <span className="text-muted-foreground">—</span>
        )}
      </TableCell>
      <TableCell className="hidden px-2 text-center xl:table-cell">
        {(() => {
          const f = task.findings;
          const total = f ? f.critical + f.high + f.medium + f.low : 0;
          if (!f || total === 0) return <span className="text-muted-foreground">0</span>;
          const chip = (n: number, label: string, cls: string) =>
            n > 0 ? (
              <span
                className={cn(
                  "inline-flex h-3.5 min-w-3.5 items-center justify-center rounded-[2px] px-1 font-mono text-[9px]",
                  cls,
                )}
                title={`${label} ${n}`}
              >
                {label}
                {n}
              </span>
            ) : null;
          return (
            <span
              className="inline-flex items-center gap-1"
              title={tfNow("tasks.i402", "치명 {critical} · 고위험 {high} · 중위험 {medium} · 저위험 {low}", {
                critical: f.critical,
                high: f.high,
                medium: f.medium,
                low: f.low,
              })}
            >
              {chip(f.critical, tfNow("tasks.i403", "치"), "bg-destructive text-destructive-foreground")}
              {chip(f.high, tfNow("tasks.i404", "고"), "bg-destructive/15 text-destructive")}
              {chip(f.medium, tfNow("tasks.i405", "중"), "bg-warning/15 text-warning")}
              {chip(f.low, tfNow("tasks.i406", "저"), "bg-muted text-muted-foreground")}
            </span>
          );
        })()}
      </TableCell>
      <TableCell className="text-center text-xs tabular-nums">
        {task.in_flight && task.in_flight > 0 ? (
          <span className="font-medium text-foreground">{task.in_flight}</span>
        ) : task.status === "running" && taskStalled(task, nowSec) ? (
          // Worker가 0개인데 작업은 아직 running이다. 대개 planner가 멈춘 것이다.
          //
          // 이 안내가 필요한 이유: planner의 계획 회차는 직렬이라, 한 회차가 멈추면(예: 업스트림의
          // 반열림 연결) 새 인텐트가 더는 디스패치되지 않고, 일을 받지 못한 worker가 차례로 종료되어
          // 결국 「실행 중 Worker」가 계속 0이 된다. 이때 작업 상태는 여전히 running이라
          // 「실행 중인데 아무도 일하지 않는」 것처럼 보이며, 화면만으로는 「작업이 정말 끝난 것」과 구별되지 않는다.
          //
          // 실측(운영 환경 2026-10-20): planner가 멈춘 뒤 6시간 동안 계획 회차도 새 인텐트도 0이었지만,
          // 화면에는 「실행 중 Worker 0」만 표시되어 작업이 이미 죽었다는 것을 전혀 알 수 없었다.
          <span
            className="font-medium text-warning"
            title={tfNow("tasks.i407", "{nowsec} 동안 활동 없음 — planner가 멈췄을 수 있음(일시 정지/재개로 재계획 유발)", {
              nowsec: fmtDuration(nowSec - (task.last_activity_unix ?? nowSec)),
            })}
          >
            {tfNow("tasks.i708", "멈춤 의심")}
          </span>
        ) : (
          <span className="text-muted-foreground">0</span>
        )}
      </TableCell>
      <TableCell className="whitespace-nowrap text-right text-muted-foreground text-xs tabular-nums">
        {fmtDateTime(task.created_unix)}
      </TableCell>
      <TableCell className="whitespace-nowrap text-right text-xs tabular-nums">
        {(() => {
          const secs = taskDuration(task, nowSec);
          if (secs <= 0) return <span className="text-muted-foreground">—</span>;
          return (
            <span className={task.status === "running" ? "text-foreground" : "text-muted-foreground"}>
              {fmtDuration(secs)}
            </span>
          );
        })()}
      </TableCell>
      <TableCell
        // table-fixed에서 고정 너비 + nowrap인 텍스트는 오른쪽 sticky 동작 열로 넘친다(눈 아이콘과 겹침).
        // 여기서는 고정 열 너비를 유지하되 truncate로 자르고 title로 정확한 값을 제공한다.
        className="hidden text-right text-xs tabular-nums min-[1700px]:table-cell"
        title={
          task.tokens
            ? tfNow("tasks.i408", "입력 {inputTokens} · 캐시 {cacheReadTokens} · 출력 {outputTokens}", {
                inputTokens: task.tokens.input_tokens,
                cacheReadTokens: task.tokens.cache_read_tokens,
                outputTokens: task.tokens.output_tokens,
              })
            : undefined
        }
      >
        {task.tokens ? (
          <span className="text-muted-foreground">
            {tfNow("tasks.i256", "입")} <span className="text-foreground">{fmtTokens(task.tokens.input_tokens)}</span>
            {tfNow("tasks.i409", " · 캐 ")}
            <span className="text-foreground">{fmtTokens(task.tokens.cache_read_tokens)}</span>
            {tfNow("tasks.i410", " · 출 ")}
            <span className="text-foreground">{fmtTokens(task.tokens.output_tokens)}</span>
          </span>
        ) : (
          "—"
        )}
      </TableCell>
      <TableCell className="sticky right-0 z-10 bg-card text-right shadow-[-1px_0_0_0_var(--border)] group-hover:bg-muted/50">
        <div className="flex items-center justify-end gap-0.5">
          <Button
            size="icon"
            variant="ghost"
            asChild
            aria-label={tfNow("tasks.i411", "작업 상세 보기")}
            title={tfNow("tasks.i411", "작업 상세 보기")}
          >
            <Link href={`/function/tasks/detail?id=${encodeURIComponent(task.id)}`}>
              <EyeIcon />
            </Link>
          </Button>
          <TaskControlButton task={task} onControl={onControl} />
          {task.status === "timeout" && <TaskRestartAction task={task} onRestart={onRestart} />}
        {(task.status === "done" || task.status === "failed") && (
          <TaskReopenAction task={task} onReopen={onReopen} />
        )}
          {(task.status === "done" || task.status === "failed") && (
            <TaskReopenAction task={task} onReopen={onReopen} />
          )}
          <TaskPinAction task={task} onTogglePinned={onTogglePinned} />
          <TaskArchiveAction task={task} onArchive={onArchive} />
          <DeleteTaskDialog task={task} onDelete={onDelete} />
        </div>
      </TableCell>
    </TableRow>
  );
});

// TaskMobileCard는 작업 목록의 모바일(<md) 카드 형태다. 1624px 너비의 표는 모바일에서
// ID/동작 두 열만 남고, 핵심 정보(이름/상태/목표 진행률/취약점 수/시간/Token)는 모두 가로 스크롤 밖에 있다.
// 카드는 이 정보를 한 화면에 접어 넣고 동작 버튼은 유지한다(아이콘 터치 영역 ≥32px).
function TaskMobileCard({
  task,
  nowSec,
  onDelete,
  onControl,
  onRestart,
  onReopen,
  onRename,
  onTogglePinned,
  onArchive,
  selected,
  onSelectedChange,
}: {
  task: Task;
  nowSec: number;
  onDelete: (id: string, options: DeleteTaskOptions) => Promise<void>;
  onControl: (id: string, action: "pause" | "resume") => Promise<void>;
  onRestart: (id: string) => Promise<void>;
  onReopen: (task: Task) => Promise<void>;
  onRename: (task: Task, name: string) => Promise<void>;
  onTogglePinned: (task: Task) => Promise<void>;
  onArchive: (task: Task) => Promise<void>;
  selected: boolean;
  onSelectedChange: (id: string, checked: boolean) => void;
}) {
  const findings = task.findings;
  const findingTotal = findings ? findings.critical + findings.high + findings.medium + findings.low : 0;
  const dur = taskDuration(task, nowSec);
  return (
    <div className="flex flex-col gap-2 px-4 py-3" data-state={selected ? "selected" : undefined}>
      <div className="flex items-start gap-2">
        <Checkbox
          className="mt-1"
          checked={selected}
          onCheckedChange={(checked) => onSelectedChange(task.id, checked === true)}
          aria-label={tfNow("tasks.i401", "작업 {id} 선택", { id: task.id })}
        />
        <div className="min-w-0 flex-1">
          <div className="flex min-w-0 items-center gap-1.5">
            <TaskNameEditor task={task} onRename={onRename} />
            {task.active && <StarIcon className="size-3.5 shrink-0 fill-warning text-warning" />}
            {taskIsPinned(task) && (
              <PinIcon className="size-3.5 shrink-0 text-primary" aria-label={tfNow("chat.i017", "고정됨")} />
            )}
          </div>
          <div className="mt-0.5 flex items-center gap-2 text-muted-foreground text-xs">
            <code className="rounded bg-muted px-1 font-mono">{task.id}</code>
            <span className="tabular-nums">{fmtDateTime(task.created_unix)}</span>
          </div>
        </div>
        <div className="flex shrink-0 items-center gap-1">
          {/* 자율 진행 배지: 자율 진행을 켰고 작업이 실행/일시중지 중일 때 표시한다(실행 중/일시중지일 때만 진행 속도에 신경 쓸 필요가 있음) */}
          {task.autopilot === true && (task.status === "running" || task.status === "paused") && (
            <Badge variant="secondary" className="px-1.5 text-[10px] text-primary" title="자율 진행 중">
              자율
            </Badge>
          )}
          <StatusBadge domain="task" value={task.status} dot />
        </div>
      </div>
      {task.description ? (
        <Link
          href={`/function/tasks/detail?id=${encodeURIComponent(task.id)}`}
          className="line-clamp-2 text-muted-foreground text-sm"
        >
          {task.description}
        </Link>
      ) : null}
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs">
        <span className="text-muted-foreground">
          {tfNow("nav.domain.targets", "표적")}{" "}
          <span className="text-foreground tabular-nums">
            {typeof task.goals_total === "number" && task.goals_total > 0
              ? `${task.goals_met}/${task.goals_total}`
              : "—"}
          </span>
        </span>
        <span className="text-muted-foreground">
          {tfNow("tasks.table.findings", "탐지")}{" "}
          {findingTotal > 0 && findings ? (
            <span className="font-medium tabular-nums">
              <span className="text-destructive">{findings.critical}</span>/
              <span className="text-destructive">{findings.high}</span>/
              <span className="text-warning">{findings.medium}</span>/
              <span className="text-muted-foreground">{findings.low}</span>
            </span>
          ) : (
            <span className="text-foreground">0</span>
          )}
        </span>
        <span className="text-muted-foreground">
          Worker <span className="text-foreground tabular-nums">{task.in_flight ?? 0}</span>
        </span>
        {dur > 0 && (
          <span className="text-muted-foreground">
            {tfNow("tasks.i709", "소요 시간")} <span className={task.status === "running" ? "text-foreground" : ""}>{fmtDuration(dur)}</span>
          </span>
        )}
        {task.tokens && (
          <span className="text-muted-foreground">
            Token{" "}
            <span className="text-foreground tabular-nums">
              {fmtTokens(task.tokens.input_tokens + task.tokens.cache_read_tokens + task.tokens.output_tokens)}
            </span>
          </span>
        )}
      </div>
      <div className="flex items-center justify-end gap-0.5 border-t pt-1">
        <Button
          size="icon"
          variant="ghost"
          asChild
          aria-label={tfNow("tasks.i411", "작업 상세 보기")}
          title={tfNow("tasks.i411", "작업 상세 보기")}
        >
          <Link href={`/function/tasks/detail?id=${encodeURIComponent(task.id)}`}>
            <EyeIcon />
          </Link>
        </Button>
        <TaskControlButton task={task} onControl={onControl} />
        {task.status === "timeout" && <TaskRestartAction task={task} onRestart={onRestart} />}
        <TaskPinAction task={task} onTogglePinned={onTogglePinned} />
        <TaskArchiveAction task={task} onArchive={onArchive} />
        <DeleteTaskDialog task={task} onDelete={onDelete} />
      </div>
    </div>
  );
}

// TaskReopenAction은 종료 상태 작업의 「복구 후 이어서 실행」 입구다(7차 묶음 A11). done/failed 작업의
// 모든 사실/취약점/자산/보고서를 유지하고, 시간 초과와 회차 예산만 초기화한 뒤 계속 실행한다(timeout은 restartTask 사용).
// 모델 할당량을 계속 소비하므로 AlertDialog로 재확인한다. 이미 마무리된 인텐트는 자동으로 다시 활성화되지 않으며 플래너가 다시 디스패치한다.
function TaskReopenAction({ task, onReopen }: { task: Task; onReopen: (task: Task) => Promise<void> }) {
  const [open, setOpen] = React.useState(false);
  const [pending, setPending] = React.useState(false);
  return (
    <AlertDialog open={open} onOpenChange={(next) => !pending && setOpen(next)}>
      <AlertDialogTrigger asChild>
        <Button
          size="icon"
          variant="ghost"
          disabled={pending}
          aria-label={tfNow("tasks.reopenAria", "작업 #{id} 재개", { id: task.id })}
          title={tfNow("tasks.reopenTip", "재개: 결과는 유지하고 예산만 초기화")}
        >
          <PlayCircleIcon />
        </Button>
      </AlertDialogTrigger>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{tfNow("tasks.reopenTitle", "작업 #{id}을(를) 재개할까요?", { id: task.id })}</AlertDialogTitle>
          <AlertDialogDescription className="[overflow-wrap:anywhere]">
            {tfNow("tasks.reopenDesc1", "사실·취약점·자산·보고서는 모두 유지되며 타임아웃과 라운드 예산만 초기화됩니다. 모델 할당량은 계속 소비됩니다.")}
            <br />
            {tfNow("tasks.reopenDesc2", "종료된 인텐트는 자동으로 부활하지 않으며 플래너가 필요에 따라 다시 배분합니다. 처음부터 다시 하려면 작업을 삭제하고 새로 만드세요.")}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel disabled={pending}>{tfNow("common.cancel", "취소")}</AlertDialogCancel>
          <AlertDialogAction
            disabled={pending}
            onClick={async (event) => {
              event.preventDefault();
              setPending(true);
              try {
                await onReopen(task);
                setOpen(false);
              } finally {
                setPending(false);
              }
            }}
          >
            {pending && <Spinner data-icon="inline-start" />}
            {pending ? tfNow("tasks.reopenRunning", "재개 중") : tfNow("tasks.reopenConfirm", "재개")}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

// TaskRestartAction은 시간 초과된 작업의 「다시 시작」 입구다(issue #110). timeout 상태에서만
// 렌더링한다(호출자가 이미 상태에 따라 마운트). AlertDialog 재확인: 다시 시작하면 작업이 running으로 돌아가
// 탐색을 계속하고 그래프/발견 항목은 유지되지만, 시간 초과 예산은 처음부터 다시 센다. 사용자가 한 번 멈춰 생각할 만한 일이다.
function TaskRestartAction({ task, onRestart }: { task: Task; onRestart: (id: string) => Promise<void> }) {
  const [open, setOpen] = React.useState(false);
  const [pending, setPending] = React.useState(false);
  return (
    <AlertDialog open={open} onOpenChange={(next) => !pending && setOpen(next)}>
      <AlertDialogTrigger asChild>
        <Button
          size="icon"
          variant="ghost"
          disabled={pending}
          aria-label={tfNow("tasks.i412", "타임아웃 작업 #{id} 재시작", { id: task.id })}
          title={tfNow("tasks.restartTip", "재시작: 시간 예산 초기화 후 탐색 계속. 그래프·발견 유지.")}
        >
          <RotateCcwIcon />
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
          <AlertDialogCancel disabled={pending}>{tfNow("common.cancel", "취소")}</AlertDialogCancel>
          <AlertDialogAction
            disabled={pending}
            onClick={async (event) => {
              event.preventDefault();
              setPending(true);
              try {
                await onRestart(task.id);
                setOpen(false);
              } finally {
                setPending(false);
              }
            }}
          >
            {pending && <Spinner data-icon="inline-start" />}
            {tfNow("tasks.i604", "재시작 확인")}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

function TaskNameEditor({ task, onRename }: { task: Task; onRename: (task: Task, name: string) => Promise<void> }) {
  const [editing, setEditing] = React.useState(false);
  const [name, setName] = React.useState(task.name ?? "");
  const [saving, setSaving] = React.useState(false);
  const inputRef = React.useRef<HTMLInputElement>(null);
  const cancelOnBlurRef = React.useRef(false);

  React.useEffect(() => {
    if (!editing) setName(task.name ?? "");
  }, [editing, task.name]);

  async function finishEditing() {
    if (cancelOnBlurRef.current) {
      cancelOnBlurRef.current = false;
      setName(task.name ?? "");
      setEditing(false);
      return;
    }

    const next = name.trim();
    if (!next || next === task.name?.trim()) {
      setName(task.name ?? "");
      setEditing(false);
      return;
    }

    setSaving(true);
    try {
      await onRename(task, next);
      setEditing(false);
    } catch {
      requestAnimationFrame(() => inputRef.current?.focus());
    } finally {
      setSaving(false);
    }
  }

  if (editing) {
    return (
      <div className="flex min-w-0 items-center gap-1">
        <Input
          ref={inputRef}
          value={name}
          maxLength={200}
          autoFocus
          disabled={saving}
          aria-label={tfNow("tasks.i413", "작업 #{id} 이름", { id: task.id })}
          className="h-7 min-w-28 max-w-48 px-2 font-medium"
          onFocus={(event) => event.currentTarget.select()}
          onChange={(event) => setName(event.target.value)}
          onBlur={() => void finishEditing()}
          onKeyDown={(event) => {
            if (event.key === "Enter") {
              event.preventDefault();
              event.currentTarget.blur();
            } else if (event.key === "Escape") {
              event.preventDefault();
              cancelOnBlurRef.current = true;
              event.currentTarget.blur();
            }
          }}
        />
        {saving && <Spinner className="shrink-0" />}
      </div>
    );
  }

  return (
    <div className="flex min-w-0 items-center gap-1">
      <Link
        href={`/function/tasks/detail?id=${encodeURIComponent(task.id)}`}
        className="min-w-0 truncate rounded-sm hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        title={task.name?.trim() ? task.name : task.description}
      >
        {task.name?.trim() ? (
          task.name
        ) : task.description?.trim() ? (
          <span className="line-clamp-1 text-muted-foreground">{task.description}</span>
        ) : (
          <span className="text-muted-foreground">{tfNow("tasks.i414", "이름 없음")}</span>
        )}
      </Link>
      <Button
        type="button"
        variant="ghost"
        size="icon-xs"
        className="shrink-0 opacity-100 transition-opacity [@media(hover:hover)]:opacity-0 [@media(hover:hover)]:group-focus-within:opacity-100 [@media(hover:hover)]:group-hover:opacity-100"
        aria-label={tfNow("tasks.i415", "작업 #{id} 이름 변경", { id: task.id })}
        title={tfNow("tasks.i416", "이름 변경")}
        onClick={() => {
          setName(task.name ?? "");
          setEditing(true);
        }}
      >
        <PencilIcon />
      </Button>
    </div>
  );
}

function taskPinIcon(pinning: boolean, pinned: boolean) {
  if (pinning) return <Spinner />;
  if (pinned) return <PinOffIcon />;
  return <PinIcon />;
}

function TaskPinAction({ task, onTogglePinned }: { task: Task; onTogglePinned: (task: Task) => Promise<void> }) {
  const [pinning, setPinning] = React.useState(false);
  const pinned = taskIsPinned(task);

  return (
    <Button
      type="button"
      variant="ghost"
      size="icon"
      disabled={pinning}
      aria-label={
        pinned
          ? tfNow("tasks.i417", "작업 #{id} 고정 해제", { id: task.id })
          : tfNow("tasks.i418", "작업 #{id} 고정", { id: task.id })
      }
      title={pinned ? tfNow("chat.i020", "고정 해제") : tfNow("chat.i021", "고정")}
      onClick={async () => {
        setPinning(true);
        try {
          await onTogglePinned(task);
        } finally {
          setPinning(false);
        }
      }}
    >
      {taskPinIcon(pinning, pinned)}
    </Button>
  );
}

// 세 가지 상태의 아이콘은 중첩 삼항 대신 나눠 쓴다. 저장소의 Biome 기준선이 noNestedTernary를 금지한다.
function taskControlIcon(pending: boolean, action: "pause" | "resume" | null) {
  if (pending) return <Loader2Icon className="animate-spin" />;
  if (action === "resume") return <PlayIcon />;
  return <PauseIcon />;
}

// TaskControlButton은 인라인 일시중지/계속 스위치다. 종료 상태 작업은 숨기지 않고 disabled로 렌더링하여
// 각 행의 동작 열 너비를 일정하게 하고 버튼 위치가 상태에 따라 움직이지 않게 한다.
function TaskControlButton({
  task,
  onControl,
}: {
  task: Task;
  onControl: (id: string, action: "pause" | "resume") => Promise<void>;
}) {
  const [pending, setPending] = React.useState(false);
  const action = taskControlAction(task.status);
  const label = action === "resume" ? tfNow("tasks.i419", "작업 재개") : tfNow("tasks.i420", "작업 일시 정지");
  return (
    <Button
      size="icon"
      variant="ghost"
      aria-label={label}
      title={action ? label : tfNow("tasks.i421", "이 상태는 일시 정지/재개 불가")}
      disabled={!action || pending}
      onClick={async () => {
        if (!action) return;
        setPending(true);
        try {
          await onControl(task.id, action);
        } finally {
          setPending(false);
        }
      }}
    >
      {taskControlIcon(pending, action)}
    </Button>
  );
}

function archiveBlockReason(task: Task): string {
  if (task.queued) return tfNow("tasks.archiveQueuedReason", "대기 중 작업은 먼저 일시중지 필요");
  if (!ARCHIVABLE_STATUSES.has(task.status)) return tfNow("tasks.i422", "실행 중이거나 미종료 작업은 먼저 일시 정지 필요");
  if (task.archive_blocked_by_task_id) {
    return tfNow("tasks.i423", "이 작업은 미아카이브 작업 #{archiveBlockedByTaskId}이 직접 상속 — 의존 작업을 먼저 아카이브하세요", {
      archiveBlockedByTaskId: task.archive_blocked_by_task_id,
    });
  }
  return "";
}

function ArchiveConfirmDialog({
  count,
  trigger,
  onConfirm,
}: {
  count: number;
  trigger: React.ReactNode;
  onConfirm: () => Promise<void>;
}) {
  const [open, setOpen] = React.useState(false);
  const [pending, setPending] = React.useState(false);
  return (
    <AlertDialog open={open} onOpenChange={(next) => !pending && setOpen(next)}>
      <AlertDialogTrigger asChild>{trigger}</AlertDialogTrigger>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>
            {count === 1
              ? tfNow("tasks.archive", "작업 아카이브")
              : tfNow("tasks.i424", "{count}개 작업 아카이브", { count: count })}
          </AlertDialogTitle>
          <AlertDialogDescription className="[overflow-wrap:anywhere]">
            {tfNow("tasks.i710", "보관하면 작업 예약이 중지되고 그래프, LLM 기록, 파일, 독점 자산 및 트래픽이 로컬 콜드 스토리지로 압축됩니다. 보관이 완료된 후 \"보관됨\"에서 복원할 수 있습니다.")}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel disabled={pending}>{tfNow("common.cancel", "취소")}</AlertDialogCancel>
          <AlertDialogAction
            disabled={pending}
            onClick={async (event) => {
              event.preventDefault();
              setPending(true);
              try {
                await onConfirm();
                setOpen(false);
              } finally {
                setPending(false);
              }
            }}
          >
            {pending && <Spinner data-icon="inline-start" />}
            {tfNow("tasks.archiveConfirm", "보관 확인")}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

function TaskArchiveAction({ task, onArchive }: { task: Task; onArchive: (task: Task) => Promise<void> }) {
  const reason = archiveBlockReason(task);
  const trigger = (
    <Button
      size="icon"
      variant="ghost"
      disabled={Boolean(reason)}
      aria-label={tfNow("tasks.i425", "작업 #{id} 아카이브", { id: task.id })}
    >
      <ArchiveIcon />
    </Button>
  );
  if (reason) {
    return (
      <Tooltip>
        <TooltipTrigger asChild>
          <span className="inline-flex">{trigger}</span>
        </TooltipTrigger>
        <TooltipContent>{reason}</TooltipContent>
      </Tooltip>
    );
  }
  return <ArchiveConfirmDialog count={1} trigger={trigger} onConfirm={() => onArchive(task)} />;
}

const ARCHIVE_PROCESSING_STATES = new Set<TaskArchiveState>([
  "archive_queued",
  "archiving",
  "restore_queued",
  "restoring",
  "delete_queued",
  "deleting",
]);

const ARCHIVE_FAILED_STATES = new Set<TaskArchiveState>(["archive_failed", "restore_failed", "delete_failed"]);

function archiveStateLabel(state: TaskArchiveState): string {
  const labels: Record<TaskArchiveState, string> = {
    archive_queued: tfNow("tasks.i426", "아카이브 대기"),
    archiving: tfNow("tasks.i427", "아카이브 중"),
    archive_failed: tfNow("tasks.i428", "아카이브 실패"),
    ready: tfNow("tasks.i429", "복원 가능"),
    restore_queued: tfNow("tasks.i430", "복원 대기"),
    restoring: tfNow("tasks.i431", "복원 중"),
    restore_failed: tfNow("tasks.i432", "복원 실패"),
    delete_queued: tfNow("tasks.i433", "삭제 대기"),
    deleting: tfNow("chat.i045", "삭제 중"),
    delete_failed: tfNow("tasks.i434", "삭제 실패"),
  };
  return labels[state];
}

function ArchiveStateBadge({ state }: { state: TaskArchiveState }) {
  let variant: "default" | "secondary" | "destructive" | "outline" = "outline";
  if (state === "ready") variant = "secondary";
  if (ARCHIVE_PROCESSING_STATES.has(state)) variant = "default";
  if (ARCHIVE_FAILED_STATES.has(state)) variant = "destructive";
  return <Badge variant={variant}>{archiveStateLabel(state)}</Badge>;
}

function formatArchiveBytes(bytes: number): string {
  if (bytes <= 0) return "—";
  if (bytes >= 1024 ** 3) return `${(bytes / 1024 ** 3).toFixed(1)} GB`;
  if (bytes >= 1024 ** 2) return `${(bytes / 1024 ** 2).toFixed(1)} MB`;
  if (bytes >= 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${bytes} B`;
}

function archiveCompressionLabel(archive: TaskArchive): string {
  if (archive.original_size <= 0 || archive.compressed_size <= 0) return "—";
  const saved = Math.max(0, 100 - (archive.compressed_size / archive.original_size) * 100);
  return tfNow("tasks.i435", "{compressedSize} · {tofixed}% 절약", {
    compressedSize: formatArchiveBytes(archive.compressed_size),
    tofixed: saved.toFixed(0),
  });
}

function archiveDataTotal(archive: TaskArchive): number {
  return Object.values(archive.data_counts).reduce((sum, value) => sum + (Number(value) || 0), 0);
}

function archiveDate(value?: string): string {
  if (!value) return "—";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return "—";
  return date.toLocaleString();
}

function ArchiveDeleteDialog({
  archives,
  onConfirm,
  trigger,
}: {
  archives: TaskArchive[];
  onConfirm: () => Promise<void>;
  trigger: React.ReactNode;
}) {
  const [open, setOpen] = React.useState(false);
  const [pending, setPending] = React.useState(false);
  const rows = archives.reduce((sum, archive) => sum + archiveDataTotal(archive), 0);
  const bytes = archives.reduce((sum, archive) => sum + archive.compressed_size, 0);
  return (
    <AlertDialog open={open} onOpenChange={(next) => !pending && setOpen(next)}>
      <AlertDialogTrigger asChild>{trigger}</AlertDialogTrigger>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{tfNow("tasks.i459", "영구 삭제")} {archives.length} {tfNow("tasks.i711", "개 보관 작업?")}</AlertDialogTitle>
          <AlertDialogDescription className="[overflow-wrap:anywhere]">
            {tfNow("tasks.i712", "약")} {formatArchiveBytes(bytes)} {tfNow("tasks.i713", "의 보관 패키지와")} {rows.toLocaleString()} {tfNow("tasks.i714", "관련 데이터의 스냅샷입니다. 이 작업은 되돌릴 수 없습니다.")}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel disabled={pending}>{tfNow("common.cancel", "취소")}</AlertDialogCancel>
          <AlertDialogAction
            variant="destructive"
            disabled={pending}
            onClick={async (event) => {
              event.preventDefault();
              setPending(true);
              try {
                await onConfirm();
                setOpen(false);
              } finally {
                setPending(false);
              }
            }}
          >
            {pending && <Spinner data-icon="inline-start" />}
            {tfNow("tasks.i459", "영구 삭제")}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

function TaskArchivesPanel({ onChanged }: { onChanged: () => void }) {
  const [archives, setArchives] = React.useState<TaskArchive[]>([]);
  const [query, setQuery] = React.useState("");
  const [stateFilter, setStateFilter] = React.useState("all");
  const [page, setPage] = React.useState(1);
  const [pageSize, setPageSize] = React.useState(20);
  const [total, setTotal] = React.useState(0);
  const [selected, setSelected] = React.useState<Set<number>>(() => new Set());
  const [loading, setLoading] = React.useState(true);
  const pendingRestoreIDs = React.useRef(new Set<number>());

  const load = React.useCallback(async () => {
    try {
      const result = await api.taskArchives({
        page,
        size: pageSize,
        q: query.trim(),
        state: stateFilter === "all" ? undefined : stateFilter,
      });
      setArchives(result.items);
      setTotal(result.total);
      setSelected((current) => {
        const visible = new Set(result.items.map((archive) => archive.id));
        return new Set([...current].filter((id) => visible.has(id)));
      });
      const pending = [...pendingRestoreIDs.current];
      if (pending.length > 0) {
        const states = await Promise.allSettled(pending.map((id) => api.taskArchive(id)));
        let restored = false;
        states.forEach((state, index) => {
          if (state.status !== "rejected" || !(state.reason instanceof Error)) return;
          if (!state.reason.message.includes(tfNow("tasks.i436", "아카이브가 존재하지 않음"))) return;
          pendingRestoreIDs.current.delete(pending[index]);
          restored = true;
        });
        if (restored) onChanged();
      }
    } catch (error) {
      toast.error(tfNow("tasks.i437", "아카이브 목록 읽기 실패: {message}", { message: (error as Error).message }));
    } finally {
      setLoading(false);
    }
  }, [onChanged, page, pageSize, query, stateFilter]);

  React.useEffect(() => {
    void load();
    const timer = setInterval(() => void load(), 2_000);
    return () => clearInterval(timer);
  }, [load]);

  const selectable = React.useMemo(
    () => archives.filter((archive) => !ARCHIVE_PROCESSING_STATES.has(archive.state)),
    [archives],
  );
  const selectedArchives = React.useMemo(
    () => archives.filter((archive) => selected.has(archive.id)),
    [archives, selected],
  );
  const restorable = selectedArchives.filter(
    (archive) => archive.state === "ready" || archive.state === "restore_failed",
  );
  const deletable = selectedArchives.filter(
    (archive) => archive.state === "ready" || archive.state === "delete_failed",
  );
  const selectedAll = selectable.length > 0 && selectable.every((archive) => selected.has(archive.id));
  const selectedSome = selectable.some((archive) => selected.has(archive.id));

  const afterAction = React.useCallback(() => {
    setSelected(new Set());
    void load();
    onChanged();
  }, [load, onChanged]);

  async function restoreMany(items: TaskArchive[]) {
    try {
      const result =
        items.length === 1
          ? {
              items: [
                {
                  id: String(items[0].id),
                  ok: true,
                  queued: true,
                  archive_id: (await api.restoreTaskArchive(items[0].id)).id,
                },
              ],
            }
          : await api.restoreTaskArchives(items.map((archive) => archive.id));
      const succeeded = result.items.filter((item) => item.ok).length;
      const failed = result.items.length - succeeded;
      for (const item of result.items) {
        const archiveID = Number(item.archive_id ?? item.id);
        if (item.ok && Number.isSafeInteger(archiveID) && archiveID > 0) pendingRestoreIDs.current.add(archiveID);
      }
      if (succeeded > 0)
        toast.success(tfNow("tasks.i438", "{succeeded}개 작업을 복원 큐에 추가", { succeeded: succeeded }));
      if (failed > 0) toast.error(tfNow("tasks.i439", "{failed}개 작업 복원 불가", { failed: failed }));
      afterAction();
    } catch (error) {
      toast.error(tfNow("tasks.i440", "복원 실패: {message}", { message: (error as Error).message }));
    }
  }

  async function deleteMany(items: TaskArchive[]) {
    try {
      const result =
        items.length === 1
          ? {
              items: [
                {
                  id: String(items[0].id),
                  ok: true,
                  queued: true,
                  archive_id: (await api.deleteTaskArchive(items[0].id)).id,
                },
              ],
            }
          : await api.deleteTaskArchives(items.map((archive) => archive.id));
      const succeeded = result.items.filter((item) => item.ok).length;
      const failed = result.items.length - succeeded;
      if (succeeded > 0)
        toast.success(tfNow("tasks.i441", "{succeeded}개 아카이브를 영구 삭제 큐에 추가", { succeeded: succeeded }));
      if (failed > 0) toast.error(tfNow("tasks.i442", "{failed}개 아카이브 삭제 불가", { failed: failed }));
      afterAction();
    } catch (error) {
      toast.error(tfNow("tasks.i443", "영구 삭제 실패: {message}", { message: (error as Error).message }));
      throw error;
    }
  }

  async function retry(archive: TaskArchive) {
    try {
      if (archive.state === "archive_failed") await api.archiveTask(String(archive.task_id));
      if (archive.state === "restore_failed") await api.restoreTaskArchive(archive.id);
      if (archive.state === "delete_failed") await api.deleteTaskArchive(archive.id);
      toast.success(tfNow("tasks.i444", "처리 큐에 재추가됨"));
      afterAction();
    } catch (error) {
      toast.error(tfNow("tasks.i445", "재시도 실패: {message}", { message: (error as Error).message }));
    }
  }

  return (
    <Card>
      <CardContent className="flex flex-col gap-4 px-0 pt-6">
        <div className="flex flex-wrap items-center gap-2 px-4 lg:px-6">
          <div className="relative w-full sm:max-w-xs">
            <SearchIcon className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
            <Input
              value={query}
              onChange={(event) => {
                setQuery(event.target.value);
                setPage(1);
              }}
              placeholder={tfNow("tasks.i446", "작업명 / 설명 / ID 검색")}
              className="pl-8"
            />
          </div>
          <Select
            value={stateFilter}
            onValueChange={(value) => {
              setStateFilter(value);
              setPage(1);
            }}
          >
            <SelectTrigger className="w-36">
              <SelectValue placeholder={tfNow("fd.fieldStatus", "처리 상태")} />
            </SelectTrigger>
            <SelectContent>
              <SelectGroup>
                <SelectItem value="all">{tfNow("tasks.filter.allStatuses", "전체 상태")}</SelectItem>
                <SelectItem value="archive_queued">{tfNow("tasks.i426", "아카이브 대기")}</SelectItem>
                <SelectItem value="archiving">{tfNow("tasks.i427", "아카이브 중")}</SelectItem>
                <SelectItem value="ready">{tfNow("tasks.i429", "복원 가능")}</SelectItem>
                <SelectItem value="restore_queued">{tfNow("tasks.i430", "복원 대기")}</SelectItem>
                <SelectItem value="restoring">{tfNow("tasks.i431", "복원 중")}</SelectItem>
                <SelectItem value="delete_queued">{tfNow("tasks.i433", "삭제 대기")}</SelectItem>
                <SelectItem value="deleting">{tfNow("chat.i045", "삭제 중")}</SelectItem>
                <SelectItem value="archive_failed">{tfNow("tasks.i428", "아카이브 실패")}</SelectItem>
                <SelectItem value="restore_failed">{tfNow("tasks.i432", "복원 실패")}</SelectItem>
                <SelectItem value="delete_failed">{tfNow("tasks.i434", "삭제 실패")}</SelectItem>
              </SelectGroup>
            </SelectContent>
          </Select>
          <span className="text-muted-foreground text-xs tabular-nums">{total} {tfNow("tasks.i715", "개 보관")}</span>
          {selectedArchives.length > 0 && (
            <>
              <span className="text-xs tabular-nums">{tfNow("findings.i108", "선택됨")} {selectedArchives.length} {tfNow("tasks.i716", "개")}</span>
              {restorable.length > 0 && (
                <Button size="sm" variant="outline" onClick={() => void restoreMany(restorable)}>
                  <Undo2Icon data-icon="inline-start" />
                  {tfNow("tasks.i717", "복원")} {restorable.length}
                </Button>
              )}
              {deletable.length > 0 && (
                <ArchiveDeleteDialog
                  archives={deletable}
                  onConfirm={() => deleteMany(deletable)}
                  trigger={
                    <Button size="sm" variant="destructive">
                      <Trash2Icon data-icon="inline-start" />
                      {tfNow("tasks.i459", "영구 삭제")} {deletable.length}
                    </Button>
                  }
                />
              )}
            </>
          )}
        </div>
        {loading ? (
          <div className="flex justify-center py-20">
            <Spinner />
          </div>
        ) : archives.length === 0 ? (
          <Empty className="mx-4 border border-dashed lg:mx-6">
            <EmptyHeader>
              <EmptyTitle>{tfNow("tasks.i447", "작업 아카이브 없음")}</EmptyTitle>
              <EmptyDescription>{tfNow("tasks.i448", "일시 정지 또는 종료 상태 작업은 작업 목록에서 아카이브 가능.")}</EmptyDescription>
            </EmptyHeader>
          </Empty>
        ) : (
          <Table className="**:data-[slot='table-cell']:px-4 **:data-[slot='table-head']:px-4">
            <TableHeader className="[&_tr]:border-t">
              <TableRow>
                <TableHead className="w-10">
                  <Checkbox
                    checked={selectedAll || (selectedSome ? "indeterminate" : false)}
                    onCheckedChange={(checked) =>
                      setSelected(checked === true ? new Set(selectable.map((archive) => archive.id)) : new Set())
                    }
                    aria-label={tfNow("tasks.i449", "현재 페이지 아카이브 선택")}
                  />
                </TableHead>
                <TableHead>{tfNow("tasks.title", "작업")}</TableHead>
                <TableHead>{tfNow("tasks.i450", "원래 상태")}</TableHead>
                <TableHead>{tfNow("assets.i019", "분류")}</TableHead>
                <TableHead>{tfNow("tasks.i451", "아카이브 시각")}</TableHead>
                <TableHead>{tfNow("tasks.i452", "압축 크기")}</TableHead>
                <TableHead>{tfNow("tasks.i453", "데이터 양")}</TableHead>
                <TableHead className="min-w-44">{tfNow("fd.fieldStatus", "처리 상태")}</TableHead>
                <TableHead className="text-right">{tfNow("common.actions", "작업")}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {archives.map((archive) => {
                const processing = ARCHIVE_PROCESSING_STATES.has(archive.state);
                const canRestore = archive.state === "ready" || archive.state === "restore_failed";
                const canDelete = archive.state === "ready" || archive.state === "delete_failed";
                return (
                  <TableRow key={archive.id} data-state={selected.has(archive.id) ? "selected" : undefined}>
                    <TableCell>
                      <Checkbox
                        checked={selected.has(archive.id)}
                        disabled={processing}
                        onCheckedChange={(checked) =>
                          setSelected((current) => {
                            const next = new Set(current);
                            if (checked === true) next.add(archive.id);
                            else next.delete(archive.id);
                            return next;
                          })
                        }
                        aria-label={tfNow("tasks.i454", "작업 아카이브 #{taskId} 선택", { taskId: archive.task_id })}
                      />
                    </TableCell>
                    <TableCell className="max-w-sm">
                      <div className="flex min-w-0 flex-col gap-0.5">
                        <span className="truncate font-medium">
                          {archive.task_name ||
                            archive.task_description ||
                            tfNow("findings.i056", "작업 #{taskId}", { taskId: archive.task_id })}
                        </span>
                        <span className="truncate text-muted-foreground text-xs">
                          #{archive.task_id} · {archive.task_description}
                        </span>
                      </div>
                    </TableCell>
                    <TableCell>
                      <StatusBadge domain="task" value={archive.original_status} dot />
                    </TableCell>
                    <TableCell className="text-muted-foreground">
                      {archive.category_name || tfNow("tasks.uncategorized", "미분류")}
                    </TableCell>
                    <TableCell className="whitespace-nowrap text-muted-foreground text-xs">
                      {archiveDate(archive.archived_at || archive.requested_at)}
                    </TableCell>
                    <TableCell
                      className="whitespace-nowrap text-xs"
                      title={tfNow("tasks.i455", "압축 전 {originalSize}", {
                        originalSize: formatArchiveBytes(archive.original_size),
                      })}
                    >
                      {archiveCompressionLabel(archive)}
                    </TableCell>
                    <TableCell className="text-xs tabular-nums">{archiveDataTotal(archive).toLocaleString()}</TableCell>
                    <TableCell>
                      <div className="flex min-w-0 flex-col gap-1.5">
                        <ArchiveStateBadge state={archive.state} />
                        {processing && <Progress value={archive.progress} />}
                        {archive.error && (
                          <p className="text-destructive text-xs [overflow-wrap:anywhere]">{archive.error}</p>
                        )}
                        {[...new Set(archive.warnings ?? [])].map((warning) => (
                          <p key={warning} className="text-warning text-xs [overflow-wrap:anywhere]">
                            {warning}
                          </p>
                        ))}
                        <span className="text-muted-foreground text-xs">
                          {archive.phase} · {archive.progress}%
                        </span>
                      </div>
                    </TableCell>
                    <TableCell className="text-right">
                      <div className="flex justify-end gap-0.5">
                        {ARCHIVE_FAILED_STATES.has(archive.state) && (
                          <Button
                            size="icon"
                            variant="ghost"
                            onClick={() => void retry(archive)}
                            aria-label={tfNow("tasks.i456", "아카이브 작업 재시도")}
                            title={tfNow("setup.retry", "다시 시도")}
                          >
                            <Undo2Icon />
                          </Button>
                        )}
                        {canRestore && (
                          <Button
                            size="icon"
                            variant="ghost"
                            onClick={() => void restoreMany([archive])}
                            aria-label={tfNow("tasks.i457", "작업 복원")}
                            title={tfNow("tasks.i457", "작업 복원")}
                          >
                            <Undo2Icon />
                          </Button>
                        )}
                        {canDelete && (
                          <ArchiveDeleteDialog
                            archives={[archive]}
                            onConfirm={() => deleteMany([archive])}
                            trigger={
                              <Button
                                size="icon"
                                variant="ghost"
                                aria-label={tfNow("tasks.i458", "아카이브 영구 삭제")}
                                title={tfNow("tasks.i459", "영구 삭제")}
                              >
                                <Trash2Icon />
                              </Button>
                            }
                          />
                        )}
                      </div>
                    </TableCell>
                  </TableRow>
                );
              })}
            </TableBody>
          </Table>
        )}
        <TablePagination
          page={page}
          pageSize={pageSize}
          total={total}
          onPageChange={setPage}
          onPageSizeChange={(size) => {
            setPageSize(size);
            setPage(1);
          }}
        />
      </CardContent>
    </Card>
  );
}

const emptyDeleteOptions = (): DeleteTaskOptions => ({
  delete_assets: false,
  delete_traffic: false,
  delete_files: false,
  delete_findings: false,
  delete_llm_records: false,
});

const deleteOptionKeys: (keyof DeleteTaskOptions)[] = [
  "delete_assets",
  "delete_traffic",
  "delete_files",
  "delete_findings",
  "delete_llm_records",
];

// DeleteOptionFields renders the 「관련 데이터도 함께 정리」 checkbox block shared by the
// single-task and bulk delete dialogs. idPrefix keeps the label/input ids unique when
// several dialogs live in the same table.
function DeleteOptionFields({
  idPrefix,
  options,
  onOptionsChange,
  disabled,
}: {
  idPrefix: string;
  options: DeleteTaskOptions;
  onOptionsChange: React.Dispatch<React.SetStateAction<DeleteTaskOptions>>;
  disabled: boolean;
}) {
  const selectedCount = deleteOptionKeys.filter((key) => options[key]).length;
  let allChecked: boolean | "indeterminate" = false;
  if (selectedCount === deleteOptionKeys.length) {
    allChecked = true;
  } else if (selectedCount > 0) {
    allChecked = "indeterminate";
  }

  const updateOption = (key: keyof DeleteTaskOptions, checked: boolean) => {
    onOptionsChange((current) => ({ ...current, [key]: checked }));
  };

  const updateAllOptions = (checked: boolean) => {
    onOptionsChange({
      delete_assets: checked,
      delete_traffic: checked,
      delete_files: checked,
      delete_findings: checked,
      delete_llm_records: checked,
    });
  };

  return (
    <FieldSet disabled={disabled}>
      <FieldLegend variant="label">{tfNow("tasks.i460", "관련 데이터도 함께 정리")}</FieldLegend>
      <FieldGroup className="gap-3">
        <Field orientation="horizontal">
          <Checkbox
            id={`delete-all-${idPrefix}`}
            checked={allChecked}
            onCheckedChange={(checked) => updateAllOptions(checked === true)}
          />
          <FieldContent>
            <FieldLabel htmlFor={`delete-all-${idPrefix}`}>{tfNow("tasks.i461", "전부 삭제")}</FieldLabel>
            <FieldDescription>
              {tfNow("tasks.i462", "아래 모든 관련 데이터 선택 — 자산, 트래픽, 파일, 취약점, LLM 요청/응답 기록.")}
            </FieldDescription>
          </FieldContent>
        </Field>
        <Field orientation="horizontal">
          <Checkbox
            id={`delete-assets-${idPrefix}`}
            checked={options.delete_assets}
            onCheckedChange={(checked) => updateOption("delete_assets", checked === true)}
          />
          <FieldContent>
            <FieldLabel htmlFor={`delete-assets-${idPrefix}`}>{tfNow("tasks.i463", "관련 자산")}</FieldLabel>
            <FieldDescription>
              {tfNow("tasks.i464", "이 작업 전용 자산만 삭제; 공유 자산은 현재 작업과의 연결만 해제.")}
            </FieldDescription>
          </FieldContent>
        </Field>
        <Field orientation="horizontal">
          <Checkbox
            id={`delete-traffic-${idPrefix}`}
            checked={options.delete_traffic}
            onCheckedChange={(checked) => updateOption("delete_traffic", checked === true)}
          />
          <FieldContent>
            <FieldLabel htmlFor={`delete-traffic-${idPrefix}`}>{tfNow("tasks.i465", "관련 트래픽")}</FieldLabel>
            <FieldDescription>
              {tfNow("tasks.i466", "관련 자산의 정확한 호스트명으로 삭제; 다른 작업이 참조하는 공유 호스트 트래픽은 유지.")}
            </FieldDescription>
          </FieldContent>
        </Field>
        <Field orientation="horizontal">
          <Checkbox
            id={`delete-files-${idPrefix}`}
            checked={options.delete_files}
            onCheckedChange={(checked) => updateOption("delete_files", checked === true)}
          />
          <FieldContent>
            <FieldLabel htmlFor={`delete-files-${idPrefix}`}>{tfNow("tasks.i355", "작업 파일")}</FieldLabel>
            <FieldDescription>
              {tfNow("tasks.i467", "이 작업 작업 디렉터리의 업로드 파일, 명령 출력 및 기타 산출물 삭제.")}
            </FieldDescription>
          </FieldContent>
        </Field>
        <Field orientation="horizontal">
          <Checkbox
            id={`delete-findings-${idPrefix}`}
            checked={options.delete_findings}
            onCheckedChange={(checked) => updateOption("delete_findings", checked === true)}
          />
          <FieldContent>
            <FieldLabel htmlFor={`delete-findings-${idPrefix}`}>{tfNow("tasks.i468", "관련 취약점")}</FieldLabel>
            <FieldDescription>{tfNow("tasks.i469", "이 작업이 생성한 독립 취약점 기록과 보고서를 영구 삭제.")}</FieldDescription>
          </FieldContent>
        </Field>
        <Field orientation="horizontal">
          <Checkbox
            id={`delete-llm-records-${idPrefix}`}
            checked={options.delete_llm_records}
            onCheckedChange={(checked) => updateOption("delete_llm_records", checked === true)}
          />
          <FieldContent>
            <FieldLabel htmlFor={`delete-llm-records-${idPrefix}`}>
              {tfNow("tasks.i470", "LLM 요청/응답 기록")}
            </FieldLabel>
            <FieldDescription>
              {tfNow("tasks.i471", "이 작업이 기록한 LLM 요청, 응답, Token, 오류 상세를 영구 삭제.")}
            </FieldDescription>
          </FieldContent>
        </Field>
      </FieldGroup>
    </FieldSet>
  );
}

function DeleteTaskDialog({
  task,
  onDelete,
}: {
  task: Task;
  onDelete: (id: string, options: DeleteTaskOptions) => Promise<void>;
}) {
  const [open, setOpen] = React.useState(false);
  const [deleting, setDeleting] = React.useState(false);
  const [options, setOptions] = React.useState<DeleteTaskOptions>(emptyDeleteOptions);

  const handleOpenChange = (next: boolean) => {
    if (deleting) return;
    setOpen(next);
    if (next) setOptions(emptyDeleteOptions());
  };

  const handleDelete = async () => {
    setDeleting(true);
    try {
      await onDelete(task.id, options);
      setOpen(false);
    } finally {
      setDeleting(false);
    }
  };

  return (
    <AlertDialog open={open} onOpenChange={handleOpenChange}>
      <AlertDialogTrigger asChild>
        <Button size="icon" variant="outline" aria-label={tfNow("tasks.i472", "작업 삭제")}>
          <Trash2Icon className="text-destructive" />
        </Button>
      </AlertDialogTrigger>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{tfNow("tasks.i718", "작업 # 삭제")}{task.id}？</AlertDialogTitle>
          <AlertDialogDescription className="break-words">
            {task.description ? (
              <>
                「
                <span className="break-all">
                  {task.description.length > 80 ? `${task.description.slice(0, 80)}…` : task.description}
                </span>
                」
              </>
            ) : (
              tfNow("tasks.i473", "이 작업")
            )}
            {tfNow("tasks.i719", "실행 기록 및 탐색 링크가 영구적으로 삭제됩니다.")}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <DeleteOptionFields idPrefix={task.id} options={options} onOptionsChange={setOptions} disabled={deleting} />
        <AlertDialogFooter>
          <AlertDialogCancel disabled={deleting}>{tfNow("common.cancel", "취소")}</AlertDialogCancel>
          <AlertDialogAction
            variant="destructive"
            disabled={deleting}
            onClick={(event) => {
              event.preventDefault();
              void handleDelete();
            }}
          >
            {deleting && <Spinner data-icon="inline-start" />}
            {deleting ? tfNow("chat.i045", "삭제 중") : tfNow("common.delete", "삭제")}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

// BulkDeleteTasksDialog deletes every checked task with one shared set of cleanup options.
// The backend has no batch endpoint, so deletion runs one task at a time (see deleteTasks)
// and the button shows live progress.
// MoveTasksCategoryDialog confirms a target before applying, so a mis-click on a
// large selection cannot silently re-file every task. UNCATEGORIZED_VALUE stands
// in for "no category" because Select rejects an empty string value.
function MoveTasksCategoryDialog({
  categories,
  count,
  moving,
  onMove,
}: {
  categories: TaskCategory[];
  count: number;
  moving: boolean;
  onMove: (categoryID?: number) => Promise<void>;
}) {
  const [open, setOpen] = React.useState(false);
  const [target, setTarget] = React.useState(UNCATEGORIZED_VALUE);

  const handleOpenChange = (next: boolean) => {
    if (moving) return;
    setOpen(next);
    if (next) setTarget(UNCATEGORIZED_VALUE);
  };

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogTrigger asChild>
        <Button size="sm" variant="outline">
          <FolderInputIcon data-icon="inline-start" /> {tfNow("tasks.i720", "분류 변경")}
        </Button>
      </DialogTrigger>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{tfNow("tasks.i721", "선택한")} {count} {tfNow("tasks.i722", "개 작업의 분류")}</DialogTitle>
          <DialogDescription>
            {tfNow("tasks.i474", "대상 분류는 선택된 모든 작업에 적용; 「미분류」 선택 시 현재 분류에서 제외.")}
          </DialogDescription>
        </DialogHeader>
        <Field>
          <FieldLabel htmlFor="bulk-category">{tfNow("tasks.i475", "대상 분류")}</FieldLabel>
          <Select value={target} onValueChange={setTarget} disabled={moving}>
            <SelectTrigger id="bulk-category" className="w-full">
              <SelectValue placeholder={tfNow("tasks.i476", "분류 선택")} />
            </SelectTrigger>
            <SelectContent>
              <SelectGroup>
                <SelectItem value={UNCATEGORIZED_VALUE}>{tfNow("tasks.uncategorized", "미분류")}</SelectItem>
                {categories.map((category) => (
                  <SelectItem key={category.id} value={String(category.id)}>
                    {category.name}
                  </SelectItem>
                ))}
              </SelectGroup>
            </SelectContent>
          </Select>
          {categories.length === 0 && (
            <FieldDescription>{tfNow("tasks.i477", "분류 없음 — 「분류 관리」에서 먼저 생성하세요.")}</FieldDescription>
          )}
        </Field>
        <DialogFooter>
          <DialogClose asChild>
            <Button variant="outline" disabled={moving}>
              {tfNow("common.cancel", "취소")}
            </Button>
          </DialogClose>
          <Button
            disabled={moving}
            onClick={() => {
              void onMove(target === UNCATEGORIZED_VALUE ? undefined : Number(target)).then(() => setOpen(false));
            }}
          >
            {moving && <Spinner data-icon="inline-start" />}
            {tfNow("tasks.i723", "이동")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function BulkDeleteTasksDialog({
  ids,
  onDelete,
}: {
  ids: string[];
  onDelete: (ids: string[], options: DeleteTaskOptions, onProgress: (done: number) => void) => Promise<void>;
}) {
  const [open, setOpen] = React.useState(false);
  const [deleting, setDeleting] = React.useState(false);
  const [done, setDone] = React.useState(0);
  const [options, setOptions] = React.useState<DeleteTaskOptions>(emptyDeleteOptions);

  const handleOpenChange = (next: boolean) => {
    if (deleting) return;
    setOpen(next);
    if (next) {
      setOptions(emptyDeleteOptions());
      setDone(0);
    }
  };

  const handleDelete = async () => {
    setDeleting(true);
    setDone(0);
    try {
      await onDelete(ids, options, setDone);
      setOpen(false);
    } finally {
      setDeleting(false);
    }
  };

  return (
    <AlertDialog open={open} onOpenChange={handleOpenChange}>
      <AlertDialogTrigger asChild>
        <Button size="sm" variant="outline">
          <Trash2Icon className="text-destructive" /> {tfNow("tasks.i675", "선택 항목 삭제")} {ids.length}
        </Button>
      </AlertDialogTrigger>
      <AlertDialogContent className="max-h-[85vh] overflow-y-auto">
        <AlertDialogHeader>
          <AlertDialogTitle>{tfNow("tasks.i724", "선택한")} {ids.length} {tfNow("tasks.i725", "개 작업?")}</AlertDialogTitle>
          <AlertDialogDescription>
            {tfNow("tasks.i726", "해당 작업의 실행 기록과 탐색 링크는 영구적으로 삭제되며, 아래 정리 옵션은 선택한 작업에 동일하게 적용됩니다.")}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <div className="flex flex-wrap gap-1 text-muted-foreground text-xs">
          {ids.slice(0, 30).map((id) => (
            <code key={id} className="rounded bg-muted px-1.5 py-0.5 font-mono">
              #{id}
            </code>
          ))}
          {ids.length > 30 && <span className="self-center">{tfNow("tasks.i705", "…등")} {ids.length} {tfNow("tasks.i716", "개")}</span>}
        </div>
        <DeleteOptionFields idPrefix="bulk" options={options} onOptionsChange={setOptions} disabled={deleting} />
        <AlertDialogFooter>
          <AlertDialogCancel disabled={deleting}>{tfNow("common.cancel", "취소")}</AlertDialogCancel>
          <AlertDialogAction
            variant="destructive"
            disabled={deleting}
            onClick={(event) => {
              event.preventDefault();
              void handleDelete();
            }}
          >
            {deleting && <Spinner data-icon="inline-start" />}
            {deleting
              ? tfNow("tasks.i478", "삭제 중 {done}/{length}", { done: done, length: ids.length })
              : tfNow("tasks.i479", "{length}개 작업 삭제", { length: ids.length })}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

// CreateTaskSheet is the 새 작업 drawer. Its form state lives HERE, not in TasksPage: with
// 설명/목표 held by the page component every keystroke re-rendered the whole task table
// behind the drawer (plus its sticky column and 20 AlertDialog trees), which showed up as
// input lag. Now typing only re-renders the drawer.
function SourceTaskPicker({
  tasks,
  value,
  onValueChange,
  portalContainer,
}: {
  tasks: Task[];
  value: string[];
  onValueChange: (value: string[]) => void;
  portalContainer?: React.RefObject<HTMLElement | null>;
}) {
  const tasksByID = React.useMemo(() => new Map(tasks.map((task) => [task.id, task])), [tasks]);
  const taskIDs = React.useMemo(() => tasks.map((task) => task.id), [tasks]);
  const atLimit = value.length >= MAX_SOURCE_TASKS;

  const handleValueChange = (next: string[]) => {
    onValueChange(next.slice(0, MAX_SOURCE_TASKS));
  };

  return (
    <Combobox
      items={taskIDs}
      itemToStringValue={(taskID) => {
        const task = tasksByID.get(taskID);
        return task ? `${task.id} ${task.description} ${task.goal}` : taskID;
      }}
      multiple
      value={value}
      onValueChange={handleValueChange}
    >
      <ComboboxChips>
        <ComboboxValue>
          {value.map((taskID) => (
            <ComboboxChip key={taskID}>#{taskID}</ComboboxChip>
          ))}
        </ComboboxValue>
        <ComboboxChipsInput
          id="source-tasks"
          placeholder={
            atLimit
              ? tfNow("tasks.i480", "최대 {maxSourceTasks}개 작업 연결", { maxSourceTasks: MAX_SOURCE_TASKS })
              : tfNow("tasks.i481", "작업 ID, 설명 또는 목표 검색")
          }
          disabled={atLimit}
        />
      </ComboboxChips>
      <ComboboxContent portalContainer={portalContainer}>
        <ComboboxEmpty>{tfNow("tasks.i482", "일치하는 작업 없음")}</ComboboxEmpty>
        <ComboboxList>
          {(taskID) => {
            const task = tasksByID.get(taskID);
            return (
              <ComboboxItem key={taskID} value={taskID} disabled={atLimit && !value.includes(taskID)}>
                <div className="flex min-w-0 flex-1 items-center gap-2">
                  <div className="min-w-0 flex-1">
                    <p className="truncate font-medium text-sm">
                      #{taskID} · {task?.description ?? tfNow("tasks.i483", "알 수 없는 작업")}
                    </p>
                    {task?.goal && <p className="truncate text-muted-foreground text-xs">{task.goal}</p>}
                  </div>
                  {task && <StatusBadge domain="task" value={task.status} />}
                </div>
              </ComboboxItem>
            );
          }}
        </ComboboxList>
      </ComboboxContent>
    </Combobox>
  );
}

// CategoryPicker는 새 작업의 단일 선택 분류 선택기다. 기존 분류를 검색할 수 있고, DB에 없는 이름을 입력한 뒤
// Enter를 누르면(또는 드롭다운의 「생성」을 누르면) 즉시 분류를 만들어 선택하며, 선택 항목은 제거할 수 있는 tag로 표시한다. 분류는
// 전역 리소스이므로 여기서 즉시 만드는 것은 「분류 관리」에서 직접 만드는 것과 같다. 분류는 하나만 허용한다.
function CategoryPicker({
  categories,
  value,
  onValueChange,
  onCategoryCreated,
  portalContainer,
}: {
  categories: TaskCategory[];
  value?: number;
  onValueChange: (categoryID?: number) => void;
  onCategoryCreated: () => void;
  portalContainer?: React.RefObject<HTMLElement | null>;
}) {
  const [inputValue, setInputValue] = React.useState("");
  const [creating, setCreating] = React.useState(false);
  // 새로 만든 분류는 상위 계층이 다시 가져와야 categories로 돌아오므로 먼저 로컬에 하나 남겨 두어, 선택한 chip과
  // 드롭다운이 그 사이에 「알 수 없는 분류」로 표시되지 않게 한다.
  const [localExtra, setLocalExtra] = React.useState<TaskCategory[]>([]);

  const allCategories = React.useMemo(() => {
    const byID = new Map<number, TaskCategory>();
    for (const category of categories) byID.set(category.id, category);
    for (const category of localExtra) if (!byID.has(category.id)) byID.set(category.id, category);
    return [...byID.values()];
  }, [categories, localExtra]);

  const byID = React.useMemo(() => new Map(allCategories.map((c) => [String(c.id), c])), [allCategories]);
  const categoryIDs = React.useMemo(() => allCategories.map((c) => String(c.id)), [allCategories]);
  const selectedIDs = value != null ? [String(value)] : [];

  const trimmed = inputValue.trim();
  const lower = trimmed.toLowerCase();
  // base-ui의 기본 부분 문자열 필터와 일치시키며, 「관련 분류가 있는지」 판단에 쓴다.
  const matchCount = trimmed
    ? allCategories.filter((c) => c.name.toLowerCase().includes(lower)).length
    : allCategories.length;

  const createAndSelect = async () => {
    if (!trimmed || creating) return;
    // 이름이 정확히 같은 것이 이미 있으면 새로 만들지 않고 바로 선택한다.
    const existing = allCategories.find((c) => c.name.toLowerCase() === lower);
    if (existing) {
      onValueChange(existing.id);
      setInputValue("");
      return;
    }
    setCreating(true);
    try {
      const created = await api.createTaskCategory(trimmed);
      setLocalExtra((prev) => [...prev, created]);
      onValueChange(created.id);
      setInputValue("");
      onCategoryCreated();
      toast.success(tfNow("tasks.i484", "분류「{name}」 생성됨", { name: created.name }));
    } catch (e) {
      toast.error(tfNow("tasks.i485", "분류 생성 실패: {message}", { message: (e as Error).message }));
    } finally {
      setCreating(false);
    }
  };

  return (
    <Combobox
      items={categoryIDs}
      itemToStringValue={(id) => byID.get(id)?.name ?? id}
      multiple
      value={selectedIDs}
      onValueChange={(next: string[]) => {
        // 단일 선택: 가장 최근에 선택한 하나를 취한다. chip을 제거하면(비우기) 미분류로 돌아간다.
        const last = next[next.length - 1];
        onValueChange(last ? Number(last) : undefined);
        setInputValue("");
      }}
      inputValue={inputValue}
      onInputValueChange={setInputValue}
    >
      <ComboboxChips>
        <ComboboxValue>
          {selectedIDs.map((id) => (
            <ComboboxChip key={id}>{byID.get(id)?.name ?? tfNow("tasks.i486", "알 수 없는 분류")}</ComboboxChip>
          ))}
        </ComboboxValue>
        <ComboboxChipsInput
          id="task-category"
          placeholder={selectedIDs.length ? "" : tfNow("tasks.i487", "분류 검색, 또는 새 이름 입력 후 Enter로 생성")}
          onKeyDown={(e) => {
            // 일치 항목이 전혀 없으면 Enter = 생성. 일치 항목이 있으면 base-ui의 「Enter로 강조 항목 선택」을 유지한다.
            if (e.key === "Enter" && matchCount === 0 && trimmed) {
              e.preventDefault();
              void createAndSelect();
            }
          }}
        />
      </ComboboxChips>
      <ComboboxContent portalContainer={portalContainer}>
        <ComboboxList>
          {(id: string) => (
            <ComboboxItem key={id} value={id}>
              {byID.get(id)?.name ?? id}
            </ComboboxItem>
          )}
        </ComboboxList>
        {matchCount === 0 &&
          (trimmed ? (
            <button
              type="button"
              disabled={creating}
              onClick={() => void createAndSelect()}
              className="flex w-full items-center gap-2 px-2 py-2 text-left text-sm hover:bg-accent hover:text-accent-foreground disabled:opacity-50"
            >
              {creating ? <Spinner className="size-4" /> : <PlusIcon className="size-4" />}
              {tfNow("tasks.i727", "분류 \"")}{trimmed}」
            </button>
          ) : (
            <div className="px-2 py-2 text-muted-foreground text-sm">
              {tfNow("tasks.i488", "이름을 입력해 검색 또는 생성")}
            </div>
          ))}
      </ComboboxContent>
    </Combobox>
  );
}

const COMPANY_SCOPE_LABELS: Record<string, string> = {
  domain: tfNow("assets.i008", "도메인"),
  ip: "IP",
  cidr: "CIDR",
  icp: "ICP",
  keyword: tfNow("tasks.i095", "키워드"),
};

function companyScopeSummary(company: Company): string {
  const rows = company.scope ?? [];
  if (rows.length === 0) return tfNow("tasks.i489", "자산 범위 미구성");
  const preview = rows.slice(0, 3).map((row) => {
    const value = row.raw || row.value || row.domain || row.net || "";
    return `${COMPANY_SCOPE_LABELS[row.kind] ?? row.kind}：${value}`;
  });
  return tfNow("tasks.i490", "{join}{length}", {
    join: preview.join(" · "),
    length:
      rows.length > preview.length
        ? tfNow("tasks.i491", " · 외 {length}개", { length: rows.length - preview.length })
        : "",
  });
}

function CompanyPicker({
  companies,
  value,
  onValueChange,
  portalContainer,
}: {
  companies: Company[];
  value: number[];
  onValueChange: (value: number[]) => void;
  portalContainer?: React.RefObject<HTMLElement | null>;
}) {
  const companiesByID = React.useMemo(
    () => new Map(companies.map((company) => [String(company.id), company])),
    [companies],
  );
  const companyIDs = React.useMemo(() => companies.map((company) => String(company.id)), [companies]);
  const selectedIDs = React.useMemo(() => value.map(String), [value]);

  return (
    <Combobox
      items={companyIDs}
      itemToStringValue={(companyID) => {
        const company = companiesByID.get(companyID);
        return company ? `${company.name} ${companyScopeSummary(company)}` : companyID;
      }}
      multiple
      value={selectedIDs}
      onValueChange={(next) => onValueChange(next.map(Number).filter(Number.isFinite))}
    >
      <ComboboxChips>
        <ComboboxValue>
          {selectedIDs.map((companyID) => (
            <ComboboxChip key={companyID}>
              {companiesByID.get(companyID)?.name ?? tfNow("tasks.i492", "기업 #{companyid}", { companyid: companyID })}
            </ComboboxChip>
          ))}
        </ComboboxValue>
        <ComboboxChipsInput id="task-companies" placeholder={tfNow("tasks.i493", "기업명 또는 자산 범위 검색")} />
      </ComboboxChips>
      <ComboboxContent portalContainer={portalContainer}>
        <ComboboxEmpty>{tfNow("tasks.i494", "일치하는 기업 없음")}</ComboboxEmpty>
        <ComboboxList>
          {(companyID) => {
            const company = companiesByID.get(companyID);
            return (
              <ComboboxItem key={companyID} value={companyID}>
                <div className="flex min-w-0 flex-1 flex-col gap-0.5">
                  <div className="flex min-w-0 items-center gap-2">
                    <span className="min-w-0 flex-1 truncate font-medium">
                      {company?.name ?? tfNow("tasks.i492", "기업 #{companyid}", { companyid: companyID })}
                    </span>
                    <span className="shrink-0 text-muted-foreground text-xs tabular-nums">
                      {company?.asset_count ?? 0} {tfNow("tasks.i728", "개 자산")}
                    </span>
                  </div>
                  {company && (
                    <span className="truncate text-muted-foreground text-xs" title={companyScopeSummary(company)}>
                      {companyScopeSummary(company)}
                    </span>
                  )}
                </div>
              </ComboboxItem>
            );
          }}
        </ComboboxList>
      </ComboboxContent>
    </Combobox>
  );
}

type CategoryManagementView = number | "uncategorized" | "new";

function CategoryDropTarget({
  value,
  name,
  count,
  selected,
  disabled,
  onSelect,
}: {
  value: string;
  name: string;
  count: number;
  selected: boolean;
  disabled: boolean;
  onSelect: () => void;
}) {
  const { isOver, setNodeRef } = useDroppable({ id: `category:${value}`, disabled });

  return (
    <button
      ref={setNodeRef}
      type="button"
      className={cn(
        "min-w-0 rounded-md border border-transparent px-2.5 py-2 text-left transition-colors",
        selected ? "bg-accent text-accent-foreground" : "hover:bg-accent/50",
        isOver && "border-primary bg-primary/10 text-foreground",
      )}
      onClick={onSelect}
    >
      <span className="block truncate font-medium text-sm">{name}</span>
      <span className="block truncate text-muted-foreground text-xs">
        {isOver ? tfNow("tasks.i495", "놓으면 이동") : tfNow("tasks.i496", "{count}개 작업", { count: count })}
      </span>
    </button>
  );
}

function DraggableCategoryTask({ task, disabled, moving }: { task: Task; disabled: boolean; moving: boolean }) {
  const { attributes, isDragging, listeners, setNodeRef } = useDraggable({
    id: `task:${task.id}`,
    disabled,
  });

  return (
    <Item ref={setNodeRef} variant="outline" size="sm" className={cn(isDragging && "opacity-40")}>
      <ItemMedia className="group-has-data-[slot=item-description]/item:translate-y-0 group-has-data-[slot=item-description]/item:self-center">
        {moving ? (
          <Spinner />
        ) : (
          <Button
            type="button"
            size="icon-xs"
            variant="ghost"
            className="cursor-grab touch-none active:cursor-grabbing"
            disabled={disabled}
            {...listeners}
            {...attributes}
            aria-label={tfNow("tasks.i497", "작업 #{id} 드래그", { id: task.id })}
            title={tfNow("tasks.i498", "작업 드래그")}
          >
            <GripVerticalIcon />
          </Button>
        )}
      </ItemMedia>
      <ItemContent className="min-w-0">
        <ItemTitle className="w-full min-w-0">
          <Link href={`/function/tasks/detail?id=${encodeURIComponent(task.id)}`} className="truncate hover:underline">
            {task.name?.trim() || task.description || tfNow("tasks.i499", "작업 #{id}", { id: task.id })}
          </Link>
        </ItemTitle>
        <ItemDescription className="line-clamp-1">
          #{task.id} · {task.description}
        </ItemDescription>
      </ItemContent>
      <ItemActions>
        <StatusBadge domain="task" value={task.status} />
      </ItemActions>
    </Item>
  );
}

function CategoryTaskDragPreview({ task }: { task: Task }) {
  return (
    <Item variant="outline" size="sm" className="w-80 bg-background shadow-lg">
      <ItemMedia className="group-has-data-[slot=item-description]/item:translate-y-0 group-has-data-[slot=item-description]/item:self-center">
        <GripVerticalIcon className="size-4 text-muted-foreground" />
      </ItemMedia>
      <ItemContent className="min-w-0">
        <ItemTitle className="w-full min-w-0 truncate">
          {task.name?.trim() || task.description || tfNow("tasks.i499", "작업 #{id}", { id: task.id })}
        </ItemTitle>
        <ItemDescription className="line-clamp-1">#{task.id}</ItemDescription>
      </ItemContent>
    </Item>
  );
}

function CategoryManagementSheet({
  categories,
  tasks,
  onChanged,
  onTaskMoved,
}: {
  categories: TaskCategory[];
  tasks: Task[];
  onChanged: () => void;
  onTaskMoved: (taskID: string, category: TaskCategory | null) => void;
}) {
  const [open, setOpen] = React.useState(false);
  const [selectedView, setSelectedView] = React.useState<CategoryManagementView>("new");
  const [draftName, setDraftName] = React.useState("");
  const [saving, setSaving] = React.useState(false);
  const [deleteOpen, setDeleteOpen] = React.useState(false);
  const [deleting, setDeleting] = React.useState(false);
  const [movingTaskID, setMovingTaskID] = React.useState<string | null>(null);
  const [activeTaskID, setActiveTaskID] = React.useState<string | null>(null);
  const wasOpen = React.useRef(false);
  const sensors = useSensors(
    useSensor(PointerSensor, { activationConstraint: { distance: 6 } }),
    useSensor(KeyboardSensor),
  );

  React.useEffect(() => {
    if (open && !wasOpen.current) {
      const first = categories[0];
      if (first) {
        setSelectedView(first.id);
        setDraftName(first.name);
      } else if (tasks.some((task) => task.category_id == null)) {
        setSelectedView("uncategorized");
        setDraftName("");
      } else {
        setSelectedView("new");
        setDraftName("");
      }
    }
    wasOpen.current = open;
  }, [categories, open, tasks]);

  const selectedCategory = React.useMemo(
    () =>
      typeof selectedView === "number" ? (categories.find((category) => category.id === selectedView) ?? null) : null,
    [categories, selectedView],
  );

  const uncategorizedCount = React.useMemo(() => tasks.filter((task) => task.category_id == null).length, [tasks]);

  const visibleTasks = React.useMemo(() => {
    if (selectedView === "uncategorized") return tasks.filter((task) => task.category_id == null);
    if (typeof selectedView === "number") return tasks.filter((task) => task.category_id === selectedView);
    return [];
  }, [selectedView, tasks]);

  const activeTask = React.useMemo(() => tasks.find((task) => task.id === activeTaskID) ?? null, [activeTaskID, tasks]);

  const selectCategory = (category: TaskCategory) => {
    setSelectedView(category.id);
    setDraftName(category.name);
  };

  const selectUncategorized = () => {
    setSelectedView("uncategorized");
    setDraftName("");
  };

  const startNew = () => {
    setSelectedView("new");
    setDraftName("");
  };

  async function saveCategory() {
    const name = draftName.trim();
    if (!name || saving || selectedView === "uncategorized") return;
    setSaving(true);
    try {
      if (selectedView === "new") {
        const created = await api.createTaskCategory(name);
        setSelectedView(created.id);
        setDraftName(created.name);
        toast.success(tfNow("tasks.i500", "분류 생성됨"));
      } else {
        const updated = await api.renameTaskCategory(selectedView, name);
        setDraftName(updated.name);
        toast.success(tfNow("tasks.i501", "분류 업데이트됨"));
      }
      onChanged();
    } catch (error) {
      toast.error(
        tfNow("tasks.i502", "분류 {new} 실패: {message}", {
          "new": selectedView === "new" ? tfNow("tasks.i503", "생성") : tfNow("tasks.i504", "업데이트"),
          message: (error as Error).message,
        }),
      );
    } finally {
      setSaving(false);
    }
  }

  async function deleteCategory() {
    if (!selectedCategory || deleting) return;
    const deletedID = selectedCategory.id;
    setDeleting(true);
    try {
      await api.deleteTaskCategory(deletedID);
      const next = categories.find((category) => category.id !== deletedID);
      if (next) selectCategory(next);
      else selectUncategorized();
      toast.success(tfNow("tasks.i505", "분류 삭제됨, 관련 작업은 미분류로 이동"));
      setDeleteOpen(false);
      onChanged();
    } catch (error) {
      toast.error(tfNow("tasks.i506", "분류 삭제 실패: {message}", { message: (error as Error).message }));
    } finally {
      setDeleting(false);
    }
  }

  async function moveTask(task: Task, destination: string) {
    if (movingTaskID) return;
    const category =
      destination === "uncategorized" ? null : (categories.find((item) => item.id === Number(destination)) ?? null);
    if (destination !== "uncategorized" && !category) {
      toast.error(tfNow("tasks.i507", "대상 분류가 없습니다 — 새로고침 후 재시도"));
      return;
    }
    if (task.category_id === category?.id || (task.category_id == null && category == null)) return;

    setMovingTaskID(task.id);
    try {
      await api.updateTaskCategory(task.id, category?.id);
      onTaskMoved(task.id, category);
      toast.success(
        tfNow("tasks.i508", "작업 #{id}을(를) 「{name}」(으)로 이동", {
          id: task.id,
          name: category?.name ?? tfNow("tasks.uncategorized", "미분류"),
        }),
      );
    } catch (error) {
      toast.error(tfNow("tasks.i509", "작업 이동 실패: {message}", { message: (error as Error).message }));
    } finally {
      setMovingTaskID(null);
    }
  }

  function handleDragStart(event: DragStartEvent) {
    const id = String(event.active.id);
    setActiveTaskID(id.startsWith("task:") ? id.slice("task:".length) : null);
  }

  function handleDragEnd(event: DragEndEvent) {
    const activeID = String(event.active.id);
    const taskID = activeID.startsWith("task:") ? activeID.slice("task:".length) : null;
    setActiveTaskID(null);
    if (!taskID || !event.over) return;
    const destination = String(event.over.id);
    if (!destination.startsWith("category:")) return;
    const task = tasks.find((item) => item.id === taskID);
    if (!task) return;
    void moveTask(task, destination.slice("category:".length));
  }

  const saveLabel = saving
    ? tfNow("tasks.i318", "저장 중")
    : selectedView === "new"
      ? tfNow("tasks.i510", "분류 생성")
      : tfNow("tasks.i511", "변경 저장");

  return (
    <>
      <Sheet open={open} onOpenChange={setOpen}>
        <SheetTrigger asChild>
          <Button size="sm" variant="outline">
            <TagsIcon data-icon="inline-start" />
            {tfNow("tasks.i729", "분류 관리")}
          </Button>
        </SheetTrigger>
        <SheetContent className="grid h-full w-full! max-w-none! grid-rows-[auto_minmax(0,1fr)_auto] gap-0 overflow-hidden p-0 sm:w-[48rem]! sm:max-w-[48rem]!">
          <SheetHeader className="border-b px-6 py-5">
            <SheetTitle>{tfNow("tasks.i512", "작업 분류 관리")}</SheetTitle>
            <SheetDescription>
              {tfNow("tasks.i513", "분류는 작업 필터링과 아카이빙에 사용; 수정은 실행에 영향 없고 삭제 시 작업은 미분류로 이동.")}
            </SheetDescription>
          </SheetHeader>
          <DndContext
            sensors={sensors}
            onDragStart={handleDragStart}
            onDragCancel={() => setActiveTaskID(null)}
            onDragEnd={handleDragEnd}
          >
            <div className="grid min-h-0 overflow-y-auto lg:grid-cols-[15rem_minmax(0,1fr)] lg:overflow-hidden">
              <div className="flex min-h-0 flex-col border-b p-3 lg:border-r lg:border-b-0">
                <Button type="button" variant="outline" className="w-full" onClick={startNew}>
                  <PlusIcon data-icon="inline-start" />
                  {tfNow("tasks.i730", "새 분류")}
                </Button>
                <ScrollArea className="mt-2 max-h-44 lg:max-h-none lg:flex-1">
                  <div className="flex flex-col gap-1 pr-2">
                    <CategoryDropTarget
                      value="uncategorized"
                      name={tfNow("tasks.uncategorized", "미분류")}
                      count={uncategorizedCount}
                      selected={selectedView === "uncategorized"}
                      disabled={movingTaskID != null}
                      onSelect={selectUncategorized}
                    />
                    {categories.map((category) => (
                      <CategoryDropTarget
                        key={category.id}
                        value={String(category.id)}
                        name={category.name}
                        count={category.task_count}
                        selected={selectedView === category.id}
                        disabled={movingTaskID != null}
                        onSelect={() => selectCategory(category)}
                      />
                    ))}
                  </div>
                </ScrollArea>
              </div>
              <ScrollArea className="min-h-0">
                <FieldGroup className="p-6">
                  {selectedView !== "uncategorized" && (
                    <Field>
                      <FieldLabel htmlFor="task-category-name">{tfNow("tasks.i514", "분류명")}</FieldLabel>
                      <Input
                        id="task-category-name"
                        value={draftName}
                        onChange={(event) => setDraftName(event.target.value)}
                        placeholder={tfNow("tasks.i515", "예: 외부 평가")}
                        maxLength={80}
                        onKeyDown={(event) => {
                          if (event.key === "Enter") void saveCategory();
                        }}
                      />
                      <FieldDescription>
                        {selectedCategory
                          ? tfNow("tasks.i516", "현재 {taskCount}개 작업이 이 분류 사용. 이름 변경 시 작업 목록도 동기 업데이트.", {
                              taskCount: selectedCategory.task_count,
                            })
                          : tfNow("tasks.i517", "생성 후 새 작업 및 작업 목록 필터에서 사용 가능.")}
                      </FieldDescription>
                    </Field>
                  )}
                  {selectedView !== "new" && (
                    <Field>
                      <div className="flex flex-wrap items-end justify-between gap-2">
                        <div className="flex min-w-0 flex-col gap-1">
                          <FieldLabel>
                            {selectedCategory ? tfNow("tasks.i518", "분류된 작업") : tfNow("tasks.i519", "미분류 작업")}
                          </FieldLabel>
                          <FieldDescription>
                            {selectedCategory
                              ? tfNow("tasks.i520", "이 분류에 {length}개 작업이 있습니다.", { length: visibleTasks.length })
                              : tfNow("tasks.i521", "현재 {length}개 작업이 미분류입니다.", {
                                  length: visibleTasks.length,
                                })}
                          </FieldDescription>
                        </div>
                      </div>
                      {visibleTasks.length === 0 ? (
                        <Empty className="min-h-36 border">
                          <EmptyHeader>
                            <EmptyTitle>
                              {selectedCategory
                                ? tfNow("tasks.i522", "이 분류에 작업 없음")
                                : tfNow("tasks.i523", "미분류 작업 없음")}
                            </EmptyTitle>
                            <EmptyDescription>{tfNow("tasks.i524", "작업이 분류되면 여기에 표시됩니다.")}</EmptyDescription>
                          </EmptyHeader>
                        </Empty>
                      ) : (
                        <ItemGroup className="gap-2">
                          {visibleTasks.map((task) => (
                            <DraggableCategoryTask
                              key={task.id}
                              task={task}
                              moving={movingTaskID === task.id}
                              disabled={movingTaskID != null}
                            />
                          ))}
                        </ItemGroup>
                      )}
                    </Field>
                  )}
                </FieldGroup>
              </ScrollArea>
            </div>
            <DragOverlay>{activeTask ? <CategoryTaskDragPreview task={activeTask} /> : null}</DragOverlay>
          </DndContext>
          <SheetFooter className="border-t px-6 py-4 sm:flex-row sm:items-center">
            {selectedCategory && (
              <Button
                type="button"
                variant="destructive"
                className="sm:mr-auto"
                disabled={saving || deleting}
                onClick={() => setDeleteOpen(true)}
              >
                <Trash2Icon data-icon="inline-start" />
                {tfNow("tasks.i731", "분류 삭제")}
              </Button>
            )}
            <Button type="button" variant="outline" onClick={() => setOpen(false)}>
              {tfNow("common.close", "닫기")}
            </Button>
            {selectedView !== "uncategorized" && (
              <Button
                type="button"
                disabled={!draftName.trim() || saving || deleting}
                onClick={() => void saveCategory()}
              >
                {saving ? <Spinner data-icon="inline-start" /> : <SaveIcon data-icon="inline-start" />}
                {saveLabel}
              </Button>
            )}
          </SheetFooter>
        </SheetContent>
      </Sheet>
      <AlertDialog open={deleteOpen} onOpenChange={setDeleteOpen}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {tfNow("tasks.i732", "분류 \"")}{selectedCategory?.name || tfNow("tasks.i525", "이름 없는 분류")}」？
            </AlertDialogTitle>
            <AlertDialogDescription>
              {tfNow("tasks.i733", "분류 삭제 후,")} {selectedCategory?.task_count ?? 0} {tfNow("tasks.i734", "각 작업은 자동으로 \"분류되지 않음\"으로 이동되며 작업 데이터는 삭제되지 않습니다.")}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deleting}>{tfNow("common.cancel", "취소")}</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={deleting}
              onClick={(event) => {
                event.preventDefault();
                void deleteCategory();
              }}
            >
              {deleting && <Spinner data-icon="inline-start" />}
              {deleting ? tfNow("chat.i045", "삭제 중") : tfNow("common.delete", "삭제")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  );
}

function CreateTaskSheet({
  tasks,
  categories,
  onCreated,
  onCategoriesChanged,
}: {
  tasks: Task[];
  categories: TaskCategory[];
  onCreated: () => void;
  onCategoriesChanged: () => void;
}) {
  const [open, setOpen] = React.useState(false);
  const [name, setName] = React.useState("");
  const [categoryID, setCategoryID] = React.useState<number | undefined>(undefined);
  const [description, setDescription] = React.useState("");
  const [goal, setGoal] = React.useState("");
  const [selectedTemplateID, setSelectedTemplateID] = React.useState<number | null>(null);
  const [profiles, setProfiles] = React.useState<LLMProfile[]>([]);
  const [companies, setCompanies] = React.useState<Company[]>([]);
  const [sourceTaskIDs, setSourceTaskIDs] = React.useState<string[]>([]);
  const [companyIDs, setCompanyIDs] = React.useState<number[]>([]);
  const [llmProfileIDs, setLLMProfileIDs] = React.useState<string[]>([]);
  const [creating, setCreating] = React.useState(false);
  const [timeoutMin, setTimeoutMin] = React.useState(""); // 작업 수준 시간 초과(분). 빈 값/0 = 제한 없음
  const [heartbeatMin, setHeartbeatMin] = React.useState("10"); // planner 하트비트(분). 기본값 10, 하한 10(백엔드와 동일)
  const [seedFirstIntent, setSeedFirstIntent] = React.useState(false); // 생성할 때 시드 인텐트를 내려보내 worker가 첫 planner 회차를 기다리지 않고 바로 시작한다. 기본은 꺼짐이며 표준대로 계획한 뒤 실행한다
  const [coverageEnabled, setCoverageEnabled] = React.useState(true); // 자산 커버리지 기능. 기본 켜짐. 끄면=커버리지를 계산/표시하지 않고, 범위를 누적하지 않으며, 범위 관련 도구를 숨긴다(company 연결은 영향 없음)
  const [interceptRules, setInterceptRules] = React.useState<AssetInterceptRuleInput[]>([]); // 작업 수준 자산 차단 규칙(이 작업에만 적용되며 전역 표에는 들어가지 않음)
  // 작업 수준 대상 로그인 자격 증명(v0.4.8): worker가 먼저 로그인한 뒤 테스트한다. 비밀번호/TOTP는 DB에만 저장하고 표시하지 않는다.
  const [authCfg, setAuthCfg] = React.useState<TaskAuthConfigInput>({
    enabled: false,
    login_url: "",
    method: "POST",
    content_type: "json",
    username: "",
    password: "",
  });
  // 방식 1 파일 업로드: 작업을 만들기 전에 파일을 drafts/<draftId>/uploads/에 임시 저장하고, 절대 경로를 받아 설명에 덧붙인다.
  const [uploading, setUploading] = React.useState(false);
  const [uploadCount, setUploadCount] = React.useState(0);
  const draftIdRef = React.useRef<string>("");
  const fileInputRef = React.useRef<HTMLInputElement>(null);
  const sheetContentRef = React.useRef<HTMLDivElement>(null);

  // load LLM profiles once for the create-task profile picker.
  React.useEffect(() => {
    api
      .llmProfiles()
      .then(setProfiles)
      .catch(() => setProfiles([]));
    api
      .companies()
      .then(setCompanies)
      .catch(() => setCompanies([]));
  }, []);

  // pickFiles uploads the chosen files into this draft's staging dir and appends their
  // absolute paths to the description; the task's agents open them by path via Read/Bash.
  async function pickFiles(files: FileList | null) {
    if (!files || files.length === 0) return;
    // crypto.randomUUID는 보안 컨텍스트(https/localhost)에서만 쓸 수 있으므로, IP+http로 접속하면 대체 방식을 쓴다.
    if (!draftIdRef.current) {
      draftIdRef.current =
        globalThis.crypto?.randomUUID?.() ?? `d${Date.now().toString(36)}${Math.random().toString(36).slice(2, 10)}`;
    }
    setUploading(true);
    try {
      const r = await api.chatUpload("staging", draftIdRef.current, Array.from(files));
      setDescription((prev) => appendUploads(prev, r.attachments));
      setUploadCount((n) => n + r.attachments.length);
    } catch (e) {
      toast.error(tfNow("chat.i009", "업로드 실패: {message}", { message: (e as Error).message }));
    } finally {
      setUploading(false);
      if (fileInputRef.current) fileInputRef.current.value = ""; // allow re-picking the same file
    }
  }

  async function createTask() {
    if (!description.trim() || !goal.trim()) {
      toast.error(tfNow("tasks.i526", "설명과 목표를 입력하세요"));
      return;
    }
    if (profiles.length === 0) {
      // 콜드 스타트 실수 방지(점검 O1): LLM 채널이 0개인 작업은 반드시 실패하므로 생성 전에 막고 해결 방법을 알려 준다.
      toast.error(tfNow("tasks.i527", "LLM 채널 미구성 — 먼저 「시스템 → LLM」에서 추가·활성화, 그렇지 않으면 작업 진행 불가"), {
        duration: 8000,
      });
      return;
    }
    if (sourceTaskIDs.length > MAX_SOURCE_TASKS) {
      toast.error(tfNow("tasks.i528", "최대 {maxSourceTasks}개 소스 작업 연결", { maxSourceTasks: MAX_SOURCE_TASKS }));
      return;
    }
    setCreating(true);
    try {
      const timeoutSec = Math.max(0, Math.floor(Number(timeoutMin) || 0)) * 60;
      const heartbeatSec = Math.max(10, Math.floor(Number(heartbeatMin) || 10)) * 60; // 하한 10min, 백엔드 정규화와 일치
      await api.createTask({
        name: name.trim(),
        categoryId: categoryID,
        description: description.trim(),
        goal: goal.trim(),
        llmProfileIds: llmProfileIDs.map(Number),
        sourceTaskIds: sourceTaskIDs,
        companyIds: companyIDs,
        timeoutSeconds: timeoutSec,
        seedFirstIntent,
        planHeartbeatSeconds: heartbeatSec,
        coverageEnabled,
        interceptRules: interceptRules
          .map((r) => ({ ...r, pattern: r.pattern.trim() }))
          .filter((r) => r.pattern !== ""),
        authConfig: authCfg.enabled
          ? { ...authCfg, login_url: authCfg.login_url.trim(), username: authCfg.username?.trim() }
          : undefined,
      });
      toast.success(tfNow("tasks.i529", "작업 생성됨"));
      setName("");
      setCategoryID(undefined);
      setDescription("");
      setGoal("");
      setSelectedTemplateID(null);
      setSourceTaskIDs([]);
      setCompanyIDs([]);
      setLLMProfileIDs([]);
      setTimeoutMin("");
      setHeartbeatMin("10");
      setSeedFirstIntent(false);
      setCoverageEnabled(true);
      setAuthCfg({ enabled: false, login_url: "", method: "POST", content_type: "json", username: "", password: "" });
      setInterceptRules([]);
      setUploadCount(0);
      draftIdRef.current = "";
      setOpen(false);
      onCreated();
    } catch (e) {
      toast.error(tfNow("sync.i005", "생성 실패: {message}", { message: (e as Error).message }));
    } finally {
      setCreating(false);
    }
  }

  return (
    <Sheet open={open} onOpenChange={setOpen}>
      <SheetTrigger asChild>
        <Button size="sm">
          <PlusIcon /> {tfNow("tasks.create", "새 작업")}
        </Button>
      </SheetTrigger>
      {/* 45vw 너비의 오른쪽 드로어: 화면 높이 전체에서 스크롤할 수 있어 긴 폼이 더는 대화상자 높이에 제한되지 않는다. 좁은 화면에서는 전체 너비가 된다.
            내용은 flex 열이며, 머리글/바닥글은 고정되고 가운데 필드 영역은 flex-1로 독립 스크롤한다. */}
      <SheetContent
        ref={sheetContentRef}
        side="right"
        className="w-full! max-w-none! gap-0 p-0 sm:w-[45vw]! sm:max-w-[45vw]!"
      >
        <SheetHeader className="border-b p-6">
          <SheetTitle>{tfNow("tasks.create", "새 작업")}</SheetTitle>
          <SheetDescription>{tfNow("tasks.i530", "테스트 대상과 목표 입력, 고급 파라미터는 필요 시 펼침.")}</SheetDescription>
        </SheetHeader>

        <div className="flex-1 overflow-y-auto p-6">
          <div className="grid gap-5">
            <TaskTemplateControls
              description={description}
              goal={goal}
              categoryID={categoryID}
              interceptRules={interceptRules}
              selectedTemplateID={selectedTemplateID}
              onSelectedTemplateIDChange={setSelectedTemplateID}
              onApply={(template) => {
                setDescription(template.description);
                setGoal(template.goal);
                setCategoryID(template.category_id ?? undefined);
                setInterceptRules(template.intercept_rules ?? []);
                setUploadCount(0);
              }}
              portalContainer={sheetContentRef}
            />
            <div className="grid gap-2">
              <Label htmlFor="name">{tfNow("tasks.i531", "이름(선택)")}</Label>
              <Input
                id="name"
                placeholder={tfNow("tasks.i532", "식별하기 쉬운 이름, 예: Acme 공식 사이트 침투 테스트")}
                value={name}
                onChange={(e) => setName(e.target.value)}
              />
            </div>
            <Field>
              <FieldLabel htmlFor="task-category">{tfNow("tasks.filter.category", "카테고리")}</FieldLabel>
              <CategoryPicker
                categories={categories}
                value={categoryID}
                onValueChange={setCategoryID}
                onCategoryCreated={onCategoriesChanged}
                portalContainer={sheetContentRef}
              />
              <FieldDescription>
                {tfNow("tasks.i533", "선택, 단일 분류; 작업 목록 필터링과 아카이빙용 — Agent 실행에 영향 없음.")}
              </FieldDescription>
            </Field>
            <div className="grid gap-2">
              <Label htmlFor="description">{tfNow("tasks.table.description", "설명")}</Label>
              <Textarea
                id="description"
                className="min-h-32"
                placeholder={tfNow("tasks.i534", "테스트 대상과 배경, 예: example.com 사이트 테스트")}
                value={description}
                onChange={(e) => setDescription(e.target.value)}
              />
              {/* 파일 업로드(여러 개 가능): drafts/에 임시 저장하고 절대 경로를 위 설명에 덧붙이면, worker가 이를 근거로 Read/Bash로 연다. */}
              <div className="flex flex-wrap items-center gap-2">
                <input
                  ref={fileInputRef}
                  type="file"
                  multiple
                  className="hidden"
                  onChange={(e) => void pickFiles(e.target.files)}
                />
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  onClick={() => fileInputRef.current?.click()}
                  disabled={uploading}
                >
                  {uploading ? <Loader2Icon className="animate-spin" /> : <PaperclipIcon />}
                  {tfNow("chat.i002", "파일 업로드")}
                </Button>
                <span className="text-muted-foreground text-xs">
                  {uploadCount > 0
                    ? tfNow("tasks.i535", "{uploadcount}개 파일 업로드됨, 절대 경로가 설명 끝에 추가됨(편집 가능)", {
                        uploadcount: uploadCount,
                      })
                    : tfNow("tasks.i536", "복수 선택 가능; 업로드 시 파일 절대 경로를 설명에 추가해 worker가 Read/Bash로 열 수 있음")}
                </span>
              </div>
            </div>
            <div className="grid gap-2">
              <Label htmlFor="goal">{tfNow("tasks.table.goal", "목표")}</Label>
              <Textarea
                id="goal"
                className="min-h-32"
                placeholder={tfNow("tasks.i537", "달성할 목표, 예: 백엔드 관리 권한 획득, 서버 권한 획득")}
                value={goal}
                onChange={(e) => setGoal(e.target.value)}
              />
            </div>
            <Field>
              <FieldLabel htmlFor="source-tasks">{tfNow("tasks.i538", "관련 작업")}</FieldLabel>
              <SourceTaskPicker
                tasks={tasks}
                value={sourceTaskIDs}
                onValueChange={setSourceTaskIDs}
                portalContainer={sheetContentRef}
              />
              <FieldDescription>
                {tfNow("tasks.i735", "최대")} {MAX_SOURCE_TASKS}{" "}
                {tfNow("tasks.i736", "일. 선택된 작업의 영구 칠판, 자산 범위 및 관련 트래픽의 실시간 읽기 전용 상속입니다. 새로운 작업은 독립 칠판에 기록됩니다.")}
              </FieldDescription>
            </Field>
            <Field>
              <FieldLabel htmlFor="task-companies">{tfNow("tasks.i539", "기업 자산 범위 연결")}</FieldLabel>
              <CompanyPicker
                companies={companies}
                value={companyIDs}
                onValueChange={setCompanyIDs}
                portalContainer={sheetContentRef}
              />
              <FieldDescription>
                {tfNow("tasks.i737", "작업을 생성할 때 선택한 엔터프라이즈의 현재 기존 자산이 \"테스트 자산\"에 추가되고 도메인 이름, IP, CIDR, ICP 및 엔터프라이즈 키워드가 범위 컨텍스트로 에이전트에 제공됩니다. 인텐트가 자동으로 생성되지 않거나 실행 대상이 강제로 변경됩니다.")}
              </FieldDescription>
            </Field>
            <Field>
              <FieldLabel htmlFor="task-auth-url">{tfNow("tasks.i540", "대상 로그인 자격(선택)")}</FieldLabel>
              <div className="grid gap-2">
                <label className="flex items-center gap-2 text-sm">
                  <Checkbox
                    checked={authCfg.enabled}
                    onCheckedChange={(v) => setAuthCfg((c) => ({ ...c, enabled: !!v }))}
                  />
                  {tfNow("tasks.i738", "로그인 활성화(워커가 먼저 로그인하고 세션 내에서 인증을 유지한 후 테스트)")}
                </label>
                {authCfg.enabled && (
                  <div className="grid gap-2 rounded-md border p-3">
                    <Input
                      placeholder={tfNow("tasks.i541", "로그인 주소, 예: https://target.example.com/api/login")}
                      value={authCfg.login_url}
                      onChange={(e) => setAuthCfg((c) => ({ ...c, login_url: e.target.value }))}
                    />
                    <div className="flex flex-wrap gap-2">
                      <NativeSelect
                        value={authCfg.method}
                        onChange={(e) => setAuthCfg((c) => ({ ...c, method: e.target.value as "POST" | "GET" }))}
                      >
                        <NativeSelectOption value="POST">POST</NativeSelectOption>
                        <NativeSelectOption value="GET">GET</NativeSelectOption>
                      </NativeSelect>
                      <NativeSelect
                        value={authCfg.content_type}
                        onChange={(e) => setAuthCfg((c) => ({ ...c, content_type: e.target.value as "json" | "form" }))}
                      >
                        <NativeSelectOption value="json">JSON</NativeSelectOption>
                        <NativeSelectOption value="form">{tfNow("tasks.i542", "폼")}</NativeSelectOption>
                      </NativeSelect>
                    </div>
                    <div className="flex flex-wrap gap-2">
                      <Input
                        className="min-w-40 flex-1"
                        placeholder={tfNow("tasks.i543", "사용자명 필드명(기본 username)")}
                        value={authCfg.username_field ?? ""}
                        onChange={(e) => setAuthCfg((c) => ({ ...c, username_field: e.target.value }))}
                      />
                      <Input
                        className="min-w-40 flex-1"
                        placeholder={tfNow("tasks.i544", "비밀번호 필드명(기본 password)")}
                        value={authCfg.password_field ?? ""}
                        onChange={(e) => setAuthCfg((c) => ({ ...c, password_field: e.target.value }))}
                      />
                    </div>
                    <div className="flex flex-wrap gap-2">
                      <Input
                        className="min-w-40 flex-1"
                        placeholder={tfNow("auth.login.username", "사용자 이름")}
                        value={authCfg.username ?? ""}
                        onChange={(e) => setAuthCfg((c) => ({ ...c, username: e.target.value }))}
                      />
                      <Input
                        className="min-w-40 flex-1"
                        type="password"
                        placeholder={tfNow("auth.login.password", "비밀번호")}
                        value={authCfg.password ?? ""}
                        onChange={(e) => setAuthCfg((c) => ({ ...c, password: e.target.value }))}
                      />
                    </div>
                    <Input
                      placeholder={tfNow("tasks.i545", "TOTP 시크릿 Base32(선택, 2단계 인증 시)")}
                      value={authCfg.totp_secret ?? ""}
                      onChange={(e) => setAuthCfg((c) => ({ ...c, totp_secret: e.target.value }))}
                    />
                    <Input
                      placeholder={tfNow("tasks.i546", "성공 판정: 응답 포함(선택, 예: token / dashboard)")}
                      value={authCfg.success_contains ?? ""}
                      onChange={(e) => setAuthCfg((c) => ({ ...c, success_contains: e.target.value }))}
                    />
                  </div>
                )}
              </div>
              <FieldDescription>
                {tfNow("tasks.i739", "자격 증명은 로컬 데이터베이스에만 저장되며 인터페이스는 비밀번호/TOTP를 반환하지 않습니다. 생성 후 작업 개요에서 \"로그인 테스트\"를 통해 확인할 수 있습니다. 비활성화하려면 비워 두세요.")}
              </FieldDescription>
            </Field>
            <Field>
              <FieldLabel htmlFor="task-intercept-rules">
                {tfNow("tasks.i547", "작업 수준 자산 차단/허용 규칙(선택)")}
              </FieldLabel>
              <AssetInterceptRulesEditor value={interceptRules} onChange={setInterceptRules} />
              <FieldDescription>
                {tfNow("tasks.i740", "이 작업에만 적용되며 전역 규칙을 작성하지 않습니다. 결정 순서: \"가로채기\" 규칙(전역 포함)에 따른 첫 번째 일치, 작업이 적중되면 테스트가 금지됩니다. 일치하지 않고 이 작업에 대해 \"허용\" 규칙이 구성된 경우 통과가 허용되기 전에 허용 규칙에 도달해야 합니다. 그렇지 않으면 테스트가 허용되지 않습니다. 허용 규칙이 구성되지 않으면 화이트리스트가 활성화되지 않습니다.")}
              </FieldDescription>
            </Field>
            <Field>
              <FieldLabel htmlFor="llm-profiles">{tfNow("tasks.i548", "LLM 구성 체인")}</FieldLabel>
              <TaskLLMProfileChain
                profiles={profiles}
                value={llmProfileIDs}
                onValueChange={setLLMProfileIDs}
                inputId="llm-profiles"
                portalContainer={sheetContentRef}
              />
              <FieldDescription>
                {tfNow("tasks.i549", "목록 순서로 페일오버; 첫 번째가 현재 구성, 확실한 쿼터 부족 시에만 다음으로 전환.")}
              </FieldDescription>
            </Field>

            {/* 고급 매개변수는 기본으로 접혀 있다. 시간 초과/하트비트/첫 인텐트는 펼쳐야만 자리를 차지하여 자주 쓰는 경로를 깔끔하게 유지한다. */}
            <Collapsible>
              <CollapsibleTrigger className="group flex w-full items-center gap-2 border-t pt-4 font-medium text-sm">
                <ChevronRightIcon className="size-4 text-muted-foreground transition-transform group-data-[state=open]:rotate-90" />
                {tfNow("tasks.i741", "고급 설정")}
                <span className="ml-auto font-normal text-muted-foreground text-xs">
                  {tfNow("tasks.i550", "타임아웃 · 하트비트 · 첫 인텐트")}
                </span>
              </CollapsibleTrigger>
              <CollapsibleContent className="grid gap-5 pt-5">
                <div className="grid gap-2">
                  <Label htmlFor="timeout-min">{tfNow("tasks.i551", "작업 타임아웃(분, 선택)")}</Label>
                  <Input
                    id="timeout-min"
                    type="number"
                    min={0}
                    className="w-40"
                    placeholder={tfNow("tasks.i552", "비우면 무제한")}
                    value={timeoutMin}
                    onChange={(e) => setTimeoutMin(e.target.value)}
                  />
                  <p className="text-muted-foreground text-xs">
                    {tfNow("tasks.i742", "해당 지점에 도달한 후 우아한 종료가 트리거되고(각 에이전트가 답장하고 플래너가 결정을 확정함) 작업이 시간 제한 최종 상태로 들어갑니다.")}
                  </p>
                </div>
                <div className="grid gap-2">
                  <Label htmlFor="heartbeat-min">{tfNow("tasks.i553", "planner 하트비트(분)")}</Label>
                  <Input
                    id="heartbeat-min"
                    type="number"
                    min={10}
                    className="w-40"
                    placeholder={tfNow("tasks.i554", "기본 10")}
                    value={heartbeatMin}
                    onChange={(e) => setHeartbeatMin(e.target.value)}
                  />
                  <p className="text-muted-foreground text-xs">
                    {tfNow("tasks.i743", "마지막 계획 라운드 종료/작업 시작 후 시간이 경과하고 해당 기간 동안 트리거가 없으면 자동으로 계획 라운드가 시작됩니다(하단에 멈춤 + 실행 중인 워커를 감독하기 위해 깨어남). 하한은 10분입니다.")}
                  </p>
                </div>
                <div className="grid gap-2">
                  <label htmlFor="seed-first-intent" className="flex items-center gap-2 text-sm">
                    <Checkbox
                      id="seed-first-intent"
                      checked={seedFirstIntent}
                      onCheckedChange={(v) => setSeedFirstIntent(!!v)}
                    />
                    {tfNow("tasks.i744", "첫 번째 인텐트를 직접 발행(설명 + 대상)")}
                  </label>
                  <p className="text-muted-foreground text-xs">
                    {tfNow("tasks.i745", "생성 후 \"설명 + 목표\"가 인텐트로 발행됩니다. 워커는 첫 번째 계획 단계를 기다리지 않고 직접 실행을 시작합니다. 실행이 완료된 후 플래너가 결정/보충을 맡게 됩니다. 작업이 직접적으로 문제를 해결하는 경우에는 CTF를 켜는 것이 좋습니다. 꺼진 경우 표준 계획을 먼저 따르고 실행하십시오.")}
                  </p>
                </div>
                <div className="grid gap-2">
                  <label htmlFor="coverage-enabled" className="flex items-center gap-2 text-sm">
                    <Checkbox
                      id="coverage-enabled"
                      checked={coverageEnabled}
                      onCheckedChange={(v) => setCoverageEnabled(!!v)}
                    />
                    {tfNow("tasks.i746", "자산 커버리지")}
                  </label>
                  <p className="text-muted-foreground text-xs">
                    {tfNow("tasks.i747", "기본적으로 활성화됨: 테스트 범위 계산 및 표시, 상황 차트는 테스트 진행 상황을 표시하고 테스트 범위를 자동으로 누적합니다. 종료 후에는 적용 범위가 더 이상 계산/표시되지 않으며, 상황 지도에는 자산만 표시되고 진행 상태는 표시되지 않으며, 상담원은 더 이상 범위 도구를 받을 수 없습니다. 폐쇄는 \"관련 기업의 자산 범위\"에 영향을 미치지 않습니다.")}
                  </p>
                </div>
              </CollapsibleContent>
            </Collapsible>
          </div>
        </div>

        <SheetFooter className="flex-row justify-end gap-2 border-t p-4">
          <SheetClose asChild>
            <Button variant="outline">{tfNow("common.cancel", "취소")}</Button>
          </SheetClose>
          <Button onClick={createTask} disabled={creating || uploading}>
            {creating && <Spinner data-icon="inline-start" />}
            {creating ? tfNow("tasks.i555", "생성 중") : tfNow("tasks.i503", "생성")}
          </Button>
        </SheetFooter>
      </SheetContent>
    </Sheet>
  );
}
