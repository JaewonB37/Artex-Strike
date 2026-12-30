"use client";

import * as React from "react";

import {
  ArrowLeftIcon,
  ArrowRightIcon,
  CheckIcon,
  ChevronDownIcon,
  EyeIcon,
  EyeOffIcon,
  ImageIcon,
  Loader2Icon,
  PlugZapIcon,
  RefreshCwIcon,
  SaveIcon,
  SparklesIcon,
  ZapIcon,
} from "lucide-react";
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
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import { useConfirm } from "@/components/ui/confirm-dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectLabel,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { api } from "@/lib/api";
import { tfNow } from "@/lib/i18n/now";
import type { LLMPreset, LLMProfile, LLMRetryOverride, LLMURLHint } from "@/lib/types";
import { cn } from "@/lib/utils";

import { ProfileRetryFields, ZERO_OVERRIDE } from "./retry";
import {
  CUSTOM_UA,
  EFFORT_LEVELS,
  fromStore,
  humanizeTestError,
  MAX_TOKENS_FIELD_HINTS,
  MAX_TOKENS_FIELDS,
  NONE,
  THINKING_TYPES,
  toStore,
  UA_BROWSER_PRESETS,
  UA_PRESETS,
  UA_TOOL_PRESETS,
} from "./shared";

const CATEGORY_LABELS: Record<string, string> = {
  official: tfNow("llm.i015", "공식"),
  aggregate: tfNow("llm.i016", "애그리게이터"),
  relay: tfNow("llm.i017", "중계"),
  local: tfNow("llm.i018", "로컬"),
  custom: tfNow("ag.custom", "커스텀"),
};

const CATEGORY_DOTS: Record<string, string> = {
  official: "bg-emerald-500",
  aggregate: "bg-sky-500",
  relay: "bg-amber-500",
  local: "bg-violet-500",
  custom: "bg-amber-500",
};

const FORMAT_LABELS: Record<string, string> = {
  anthropic: tfNow("llm.i019", "Anthropic 프로토콜"),
  openai: tfNow("llm.i020", "OpenAI 프로토콜"),
  "openai-responses": tfNow("llm.i021", "OpenAI Responses 프로토콜"),
};

// 비전 3상태: 저장값 ''=자동, UI는 NONE 센티널 사용. on/off는 그대로.
const VISION_MODES: { value: string; label: string }[] = [
  { value: NONE, label: tfNow("llm.i022", "자동(모델에서 추론)") },
  { value: "on", label: tfNow("llm.i023", "이미지 입력 지원") },
  { value: "off", label: tfNow("llm.i024", "텍스트 전용(이미지 없음)") },
];

// 결론의 출처 문구: '지원/미지원'이 실측인지, 사용자가 지정한 것인지, 추측인지 알려 준다.
const VISION_SOURCE_LABELS: Record<string, string> = {
  profile: tfNow("llm.i025", "사용자 지정"),
  probe: tfNow("llm.i026", "감지됨"),
  preset: tfNow("llm.i027", "벤더 프리셋"),
  name: tfNow("llm.i028", "모델명에서 추론"),
  default: tfNow("llm.i029", "기본(비전 모델로 인식 안 됨)"),
};

export function ProfileSheet({
  profile,
  open,
  onOpenChange,
  onSaved,
  promptMaxRunes = 0,
}: {
  profile: LLMProfile | null; // null = 새로 만들기(3단계 마법사)
  open: boolean;
  onOpenChange: (o: boolean) => void;
  onSaved: (id: string) => void;
  // 독립 프롬프트 상한. 백엔드가 /llm/profiles로 내려준다. 0 = 알 수 없음이며 이때는 클라이언트 사전 검증을 하지 않고
  // 저장 실패 시 백엔드 오류 문구를 그대로 보여 준다(문구의 숫자도 백엔드 상수에서 온다).
  promptMaxRunes?: number;
}) {
  const isNew = !profile;
  const confirm = useConfirm();
  // ── 마법사 상태(새로 만들기 전용) ──
  const [step, setStep] = React.useState(1);
  const [presets, setPresets] = React.useState<LLMPreset[]>([]);
  const [presetId, setPresetId] = React.useState("");
  const [presetSearch, setPresetSearch] = React.useState("");
  const [presetCategory, setPresetCategory] = React.useState<"all" | string>("all");
  // ── 핵심 필드 ──
  const [name, setName] = React.useState("");
  const [format, setFormat] = React.useState<"anthropic" | "openai" | "openai-responses">("anthropic");
  const [model, setModel] = React.useState("");
  const [baseUrl, setBaseUrl] = React.useState("");
  const [proxy, setProxy] = React.useState("");
  const [apiKey, setApiKey] = React.useState("");
  const [keyHint, setKeyHint] = React.useState("");
  const [cw, setCw] = React.useState("0"); // 컨텍스트 창(K tokens)
  const [cwTouched, setCwTouched] = React.useState(false);
  const [mtfTouched, setMtfTouched] = React.useState(false);
  const [maxTokensTouched, setMaxTokensTouched] = React.useState(false); // 사용자가 직접 바꿨으면 더 이상 자동 추론으로 덮어쓰지 않는다
  const [presetIdStore, setPresetIdStore] = React.useState("");
  // ── 고급 필드(두 모드 공용) ──
  const [rps, setRps] = React.useState("0");
  const [rpm, setRpm] = React.useState("0");
  const [thinkingType, setThinkingType] = React.useState(NONE);
  const [effort, setEffort] = React.useState(NONE);
  const [priority, setPriority] = React.useState("0");
  const [poolExclude, setPoolExclude] = React.useState(false);
  const [streaming, setStreaming] = React.useState(true);
  const [maxTokens, setMaxTokens] = React.useState("0");
  const [maxTokensField, setMaxTokensField] = React.useState(NONE);
  const [sessionHeaderKey, setSessionHeaderKey] = React.useState("");
  const [userAgent, setUserAgent] = React.useState("");
  const [stripHistoryThinking, setStripHistoryThinking] = React.useState(false);
  const [retry, setRetry] = React.useState<LLMRetryOverride>(ZERO_OVERRIDE);
  // 비전: 3상태 + 로컬 '비전 테스트' 결과 + 모델 메타데이터 추론(자동 단계의 즉시 결론).
  const [visionMode, setVisionMode] = React.useState(NONE);
  const [modelVision, setModelVision] = React.useState<{ vision: boolean; source: string } | null>(null);
  const [probeVerdict, setProbeVerdict] = React.useState<{ ok: boolean; reply?: string } | null>(null);
  const [probing, setProbing] = React.useState(false);
  // Base URL 포커스 해제 시 안내 + 프로토콜 제안(로컬 정규화, 네트워크 요청 없음).
  const [urlHint, setUrlHint] = React.useState<LLMURLHint | null>(null);
  const [advOpen, setAdvOpen] = React.useState(false);
  // ── 독립 프롬프트(이 설정) ──
  const [prompt, setPrompt] = React.useState("");
  const [promptMode, setPromptMode] = React.useState("prepend");
  const [promptApplyInherited, setPromptApplyInherited] = React.useState(false);
  const [promptOpen, setPromptOpen] = React.useState(false);
  const [boundAgents, setBoundAgents] = React.useState<string[]>([]);
  // '영향 범위'를 아는지 여부. loading / error일 때는 절대 0으로 취급하면 안 된다.
  const [agentsLoad, setAgentsLoad] = React.useState<"loading" | "ready" | "error">("loading");
  // 이 설정에 명시적으로 바인딩되지 않은 Agent: 이 설정이 전역 활성이고 '상속 시에도 적용'이 켜져 있으면
  // 런타임 라우팅이 이 설정으로 떨어지므로 기본 프롬프트 변경이 그 Agent들에도 영향을 준다(P15/P24).
  const [unboundAgents, setUnboundAgents] = React.useState<string[]>([]);
  // ── 모델 목록 ──
  const [models, setModels] = React.useState<string[]>([]);
  const [modelsSource, setModelsSource] = React.useState<"" | "fetched" | "preset">("");
  const [loadingModels, setLoadingModels] = React.useState(false);
  const [modelsOpen, setModelsOpen] = React.useState(false);
  // ── 저장/테스트 ──
  const [saveAndActivate, setSaveAndActivate] = React.useState(true);
  const [testing, setTesting] = React.useState(false);
  const [saving, setSaving] = React.useState(false);
  const [showKey, setShowKey] = React.useState(false);
  // ── 초안 닫기 확인 ──
  const [confirmClose, setConfirmClose] = React.useState(false);
  const initialRef = React.useRef("");

  const profileId = profile ? Number(profile.id) : undefined;
  const uaPresetValue = UA_PRESETS.find((p) => p.ua === userAgent)?.value ?? CUSTOM_UA;
  const activePreset = presets.find((p) => p.id === presetId);

  const coreSnapshot = () =>
    JSON.stringify({
      name,
      format,
      model,
      baseUrl,
      proxy,
      apiKey,
      cw,
      rps,
      rpm,
      thinkingType,
      effort,
      priority,
      poolExclude,
      streaming,
      maxTokens,
      maxTokensField,
      sessionHeaderKey,
      userAgent,
      stripHistoryThinking,
      retry,
      presetId: presetIdStore,
      prompt,
      promptMode,
      promptApplyInherited,
      visionMode,
    });
  const dirty = open && coreSnapshot() !== initialRef.current;
  // 백엔드와 같은 기준: 먼저 CRLF→LF, 끝 공백 제거 후 코드 포인트로 센다. 아니면 줄 끝 공백 하나 때문에
  // 백엔드가 받아들일 프롬프트를 프런트엔드가 먼저 막게 된다.
  const promptNormalized = prompt.replace(/\r\n/g, "\n").replace(/[ \t\r\n]+$/, "");
  const promptChars = Array.from(promptNormalized).length;
  const promptTooLong = promptMaxRunes > 0 && promptChars > promptMaxRunes;

  // ── 기본 프롬프트의 영향 범위(저장 확인과 상시 라벨이 공유) ──
  // 명시적으로 바인딩된 Agent는 항상 영향을 받는다. 이 설정이 전역 활성이고 상속 스위치가 켜져 있으면 바인딩되지 않은
  // Agent도 런타임에 이 설정으로 떨어진다. (Agent × 이 설정)으로 이미 덮어쓰거나 끈 Agent는
  // 기본 계층 변경의 영향을 받지 않으므로 따로 나열해 '누가 영향받는지'가 부풀려지지 않게 한다.
  const promptOverrideRefs = profile?.prompt_overrides ?? [];
  const overriddenAgents = new Set(promptOverrideRefs.map((r) => r.agent_key));
  const inheritors = profile?.is_default && promptApplyInherited ? unboundAgents : [];
  const defaultAffected = Array.from(new Set([...boundAgents, ...inheritors]))
    .filter((k) => !overriddenAgents.has(k))
    .sort();
  const agentListText = (list: string[], max = 8) =>
    list.length > max
      ? tfNow("llm.i030", "{join} 외 {length}개", { join: list.slice(0, max).join("、"), length: list.length })
      : list.join("、");
  const promptChanged =
    !isNew &&
    !!profile &&
    ((profile.prompt ?? "") !== prompt ||
      (profile.prompt_mode ?? "") !== (prompt.trim() ? promptMode : "") ||
      !!profile.prompt_apply_inherited !== (prompt.trim() ? promptApplyInherited : false));

  // 열 때마다 폼을 다시 채운다. 새로 만들기는 마법사를 1단계로 되돌리고 프리셋을 가져온다.
  React.useEffect(() => {
    if (!open) return;
    const p = profile;
    setName(p?.name ?? "");
    setFormat(p?.format === "openai" || p?.format === "openai-responses" ? p.format : "anthropic");
    setModel(p?.model ?? "");
    setBaseUrl(p?.base_url ?? "");
    setProxy(p?.proxy ?? "");
    setCw(String(p?.context_window_k ?? 0));
    setCwTouched(false);
    setPresetIdStore(p?.preset_id ?? "");
    setPresetId(p?.preset_id ?? "");
    setRps(String(p?.rate_per_second ?? 0));
    setRpm(String(p?.rate_per_minute ?? 0));
    setThinkingType(fromStore(p?.thinking_type));
    setEffort(fromStore(p?.reasoning_effort));
    setPriority(String(p?.priority ?? 0));
    setPoolExclude(p?.pool_exclude ?? false);
    setStreaming(p?.streaming ?? true);
    setMaxTokens(String(p?.max_tokens ?? 0));
    setMaxTokensTouched(false);
    setMaxTokensField(fromStore(p?.max_tokens_field));
    setMtfTouched(false);
    setSessionHeaderKey(p?.session_header_key ?? "");
    setUserAgent(p?.user_agent ?? "");
    setStripHistoryThinking(p?.strip_history_thinking ?? false);
    setRetry(p?.retry ?? ZERO_OVERRIDE);
    setVisionMode(fromStore(p?.vision_mode));
    setModelVision(null);
    setProbeVerdict(null);
    setUrlHint(null);
    setApiKey("");
    setKeyHint(p?.api_key_hint ?? "");
    setPrompt(p?.prompt ?? "");
    setPromptMode(p?.prompt_mode || "prepend");
    setPromptApplyInherited(!!p?.prompt_apply_inherited);
    setPromptOpen(!!p?.prompt?.trim());
    setBoundAgents([]);
    setUnboundAgents([]);
    // Agent 목록은 '영향 범위'의 유일한 출처다. 가져오지 못했을 때 0으로 보면 확인 창을 건너뛰게 되는데
    // 실제 쓰기는 모든 상속자에게 영향을 준다.
    setAgentsLoad("loading");
    if (p) {
      const pid = Number(p.id);
      api
        .agents()
        .then((as) => {
          setBoundAgents(as.filter((a) => a.llm_profile_id === pid).map((a) => a.key));
          setUnboundAgents(as.filter((a) => a.llm_profile_id !== pid).map((a) => a.key));
          setAgentsLoad("ready");
        })
        .catch(() => setAgentsLoad("error"));
    }
    setModels([]);
    setModelsSource("");
    setModelsOpen(false);
    setSaveAndActivate(true);
    setStep(1);
    setPresetSearch("");
    setAdvOpen(false);
    // 상태 일괄 갱신 후 초기 스냅샷을 확정한다(dirty 감지 기준선)
    const t = setTimeout(() => {
      initialRef.current = coreSnapshot();
    }, 0);
    return () => clearTimeout(t);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, profile]);

  // 새로 만들기 모드에서 프리셋 목록을 가져온다
  React.useEffect(() => {
    if (!open || !isNew) return;
    api
      .llmPresets()
      .then((r) => setPresets(r.presets ?? []))
      .catch(() => toast.error(tfNow("llm.i031", "벤더 프리셋 로드 실패 — 「커스텀 중계」를 골라 수동 입력 가능")));
  }, [open, isNew]);

  const handleClose = (o: boolean) => {
    if (!o && dirty) {
      setConfirmClose(true); // 저장하지 않은 초안이 있음: 먼저 확인
      return;
    }
    onOpenChange(o);
  };

  // ── 모델 목록: 온라인으로 가져오고 실패하면 공급자 프리셋 목록으로 폴백(one-api의 교훈: 프리셋+온라인 병용) ──
  async function loadModels() {
    if (loadingModels) return;
    setLoadingModels(true);
    setModels([]);
    setModelsSource("");
    try {
      const r = await api.fetchLLMModels(format, baseUrl, apiKey, proxy, profileId, userAgent.trim());
      if (r.ok && r.models && r.models.length > 0) {
        setModels(r.models);
        setModelsSource("fetched");
        setModelsOpen(true);
        toast.success(tfNow("llm.i032", "{length}개 모델 로드됨", { length: r.models.length }));
      } else {
        fallbackModels(r.error ?? tfNow("llm.i033", "모델을 가져오지 못함"));
      }
    } catch (e) {
      fallbackModels((e as Error).message);
    } finally {
      setLoadingModels(false);
    }
  }
  function fallbackModels(reason: string) {
    const pm = activePreset?.models.map((m) => m.id) ?? [];
    if (pm.length > 0) {
      setModels(pm);
      setModelsSource("preset");
      setModelsOpen(true);
      toast.warning(tfNow("llm.i034", "온라인 가져오기 실패({reason}) — 프리셋 목록 표시; 수동 입력도 가능", { reason: reason }));
    } else {
      toast.error(tfNow("llm.i035", "모델 로드 실패: {reason} — 모델명 직접 입력 가능", { reason: reason }));
    }
  }

  // 모델 매개변수 자동 완성: 직접 입력과 목록 선택이 공유한다. 빈 값만 채우고 사용자가 바꾼 값은 덮어쓰지 않는다.
  // 백엔드 /llm/model-meta는 공급자 지식 계층이 확정할 수 있는 기본값(context / 출력 상한 /
  // max_completion_tokens 필드 이름 / Anthropic max_tokens)을 반환한다.
  async function inferModelMeta(m: string, fmt: string = format) {
    const id = m.trim();
    if (!id) return;
    try {
      const meta = await api.llmModelMeta(id, fmt);
      if (!cwTouched && meta.context_k > 0) setCw(String(meta.context_k));
      if (!maxTokensTouched && (meta.max_tokens ?? 0) > 0) {
        setMaxTokens((prev) => (Number(prev) > 0 ? prev : String(meta.max_tokens)));
      }
      if (!mtfTouched && fmt === "openai" && meta.max_tokens_field) {
        setMaxTokensField(fromStore(meta.max_tokens_field));
      }
      // 비전: 자동 단계의 실제 결론(프리셋/모델 이름/기본값). 저장을 기다리지 않고 설정 페이지에 바로 표시한다
      setModelVision({ vision: !!meta.vision, source: meta.vision_source ?? "default" });
    } catch {
      /* 추론 실패는 조용히 넘긴다. 직접 입력에는 영향 없음 */
    }
  }

  async function pickModel(m: string) {
    setModel(m);
    setModelsOpen(false);
    void inferModelMeta(m);
    // 모델 단위 매개변수 덮어쓰기(프리셋 항목에 딸린 권장 매개변수): 사용자가 직접 바꾸지 않았을 때만 적용한다.
    const me = activePreset?.models.find((mm) => mm.id.toLowerCase() === m.toLowerCase());
    if (me) {
      if (!cwTouched && me.context_k > 0) setCw(String(me.context_k));
      if (!maxTokensTouched && me.max_tokens) setMaxTokens(String(me.max_tokens));
      if (!mtfTouched && me.max_tokens_field) setMaxTokensField(fromStore(me.max_tokens_field));
      if (me.thinking_type) setThinkingType(fromStore(me.thinking_type));
      if (me.reasoning_effort) setEffort(fromStore(me.reasoning_effort));
      if (me.user_agent) setUserAgent(me.user_agent);
    }
  }

  // Base URL 포커스 해제: 정규화 + 프로토콜 제안. 확정적인 교정은 입력란에 바로 되쓴다(모호함 없음).
  async function handleBaseUrlBlur() {
    const raw = baseUrl.trim();
    if (!raw) {
      setUrlHint(null);
      return;
    }
    try {
      const h = await api.llmURLHint(format, raw, model.trim());
      setUrlHint(h);
      if (h.changed && h.confident && h.normalized && h.normalized !== raw) {
        setBaseUrl(h.normalized);
        toast.info(tfNow("llm.i036", "Base URL 자동 완성: {normalized}", { normalized: h.normalized }));
      }
    } catch {
      /* 안내 실패는 직접 입력에 영향 없음 */
    }
  }

  // 프로토콜 제안은 사용자 확인이 필요하다. 자동으로 바꾸지 않는다(요청 헤더와 요청 본문 형태까지 함께 바뀌기 때문).
  function applyProtocolSuggestion() {
    if (!urlHint?.suggested_format) return;
    setFormat(urlHint.suggested_format);
    if (urlHint.suggested_base_url) setBaseUrl(urlHint.suggested_base_url);
    setUrlHint(null);
    toast.success(tfNow("llm.i037", "프로토콜과 주소 전환됨(미저장 — 저장 클릭)"));
  }

  // 연결 테스트를 '탐지'로 바꿨다. 먼저 모델 목록으로 후보를 추리고 가장 유력한 두 조합으로 실제 추론을 한다.
  // 쓸 수 있는 조합(프로토콜/주소가 다름)을 찾으면 폼에 바로 되써서 사용자가 주소를 추측하지 않아도 된다.
  async function testConnection() {
    if (testing) return;
    if (!model.trim()) {
      toast.error(tfNow("llm.i038", "테스트 전에 모델명 입력"));
      return;
    }
    setTesting(true);
    try {
      const r = await api.llmProbe(
        format,
        model,
        baseUrl,
        apiKey,
        proxy,
        toStore(thinkingType),
        toStore(effort),
        profileId,
        streaming,
        sessionHeaderKey.trim(),
        userAgent.trim(),
        stripHistoryThinking,
      );
      if (r.ok && r.best?.base_url) {
        const corrected =
          baseUrl.trim().length > 0 && (r.best.base_url !== baseUrl.trim() || r.best.provider !== format);
        if (corrected) {
          setFormat(r.best.provider as typeof format);
          setBaseUrl(r.best.base_url);
          setUrlHint(null);
        }
        toast.success(
          tfNow("llm.i039", "연결 성공 · {latencyMs}ms{corrected}", {
            latencyMs: r.best.latency_ms || "?",
            corrected: corrected ? tfNow("llm.i040", " · 탐지 결과로 주소 자동 완성") : "",
          }),
          { description: r.best.reply ? tfNow("llm.i041", "응답: {reply}", { reply: r.best.reply }) : undefined },
        );
      } else {
        const first = r.attempts.find((a) => !a.ok);
        const detail = r.attempts
          .slice(0, 4)
          .map((a) =>
            tfNow("llm.i042", "{provider} {baseUrl} · {stage}: {errorClass}", {
              provider: a.provider,
              baseUrl: a.base_url,
              stage: a.stage,
              errorClass: a.ok ? "ok" : a.error || a.error_class || tfNow("tasks.failed", "실패"),
            }),
          )
          .join("\n");
        toast.error(
          tfNow("llm.i043", "연결 실패: {errorClass}", {
            errorClass: first?.error || first?.error_class || tfNow("llm.i044", "사용 가능한 조합 없음"),
          }),
          {
            description: detail || undefined,
            duration: 12000,
          },
        );
      }
    } catch (e) {
      toast.error(tfNow("llm.i045", "테스트 오류: {message}", { message: humanizeTestError((e as Error).message) }), {
        duration: 10000,
      });
    } finally {
      setTesting(false);
    }
  }

  // ── '비전 테스트': 순수한 빨간색 작은 이미지를 보내 모델이 정말 이미지를 읽는지 확인한다 ──
  async function testVision() {
    if (probing) return;
    if (!profileId) {
      toast.error(tfNow("llm.i046", "비전 테스트 전에 구성 저장"));
      return;
    }
    if (dirty) {
      toast.error(tfNow("llm.i047", "비전 테스트 전 현재 변경 저장(탐지는 저장된 구성으로 요청)"));
      return;
    }
    setProbing(true);
    try {
      const r = await api.llmVisionProbe(profileId);
      if (r.ok) {
        setProbeVerdict({ ok: true, reply: r.reply });
        toast.success(tfNow("llm.i048", "비전 테스트 통과 · {latencyMs}ms", { latencyMs: r.latency_ms ?? "?" }), {
          description: r.reply ? tfNow("llm.i049", "모델 응답: {reply}", { reply: r.reply }) : undefined,
        });
        onSaved(String(profileId));
      } else {
        setProbeVerdict({ ok: false, reply: undefined });
        toast.error(
          tfNow("llm.i050", "비전 테스트 실패: {error}", { error: r.error ?? tfNow("llm.i051", "모델이 이미지를 인식하지 못함") }),
          {
            description: r.hint,
            duration: 12000,
          },
        );
      }
    } catch (e) {
      toast.error(tfNow("llm.i052", "비전 테스트 오류: {message}", { message: (e as Error).message }), { duration: 12000 });
    } finally {
      setProbing(false);
    }
  }

  // ── 저장: DB 저장(+활성화) → 연결 분류 진단 → 실제 추론. 실패해도 저장은 막지 않되 알기 쉽게 설명한다 ──
  async function save(andActivate: boolean) {
    if (!name.trim() || !model.trim()) {
      toast.error(tfNow("llm.i053", "이름과 모델을 입력하세요"));
      return;
    }
    if (promptTooLong) {
      toast.error(
        tfNow("llm.i054", "개별 프롬프트가 너무 김(상한 {promptmaxrunes}자)", { promptmaxrunes: promptMaxRunes }),
      );
      return;
    }
    // 기본 계층은 '이 Agent의 프롬프트'가 아니다. 저장하면 이 설정을 상속하는 모든 Agent가 함께 바뀐다.
    // 쓰기 전에 영향받는 대상을 짚어 주어 체인 페이지/설정 페이지가 각자 자기 것만 바꿨다고 여기지 않게 한다.
    // 영향 범위를 모르면(Agent 목록을 가져오지 못함) 저장을 거부한다. 조용히 0으로 처리하면 아무 안내 없이 쓰게 된다.
    if (promptChanged && agentsLoad !== "ready") {
      toast.error(tfNow("llm.i055", "이 기본 프롬프트가 어떤 Agent에 영향 주는지 확인 불가(Agent 목록 미조회) — 잠시 후 재시도"));
      return;
    }
    if (promptChanged && defaultAffected.length > 0) {
      const ok = await confirm({
        title: tfNow("llm.i056", "기본 개별 프롬프트를 덮어쓸까요?"),
        description:
          tfNow("llm.i057", "구성「{name}」의 기본 개별 프롬프트를 덮어쓰며 {length}개 Agent에 적용: {affected}.", {
            name: name.trim(),
            length: defaultAffected.length,
            affected: agentListText(defaultAffected),
          }) +
          (overriddenAgents.size > 0
            ? tfNow(
                "llm.i058",
                "\n\n다른 {size}개 Agent는 (Agent × 이 구성)으로 재정의/비활성되어 영향 없음: {sort}.",
                { size: overriddenAgents.size, sort: agentListText([...overriddenAgents].sort(), 6) },
              )
            : "") +
          tfNow("llm.i059", "\n\n기본 레이어는 이 구성을 상속하는 모든 Agent에 적용. 특정 Agent 하나만 바꾸려면 전체 체인 페이지에서 재정의를 편집."),
        confirmText: tfNow("llm.i060", "계속 저장"),
        wide: true,
      });
      if (!ok) return;
    }
    if (saving) return;
    setSaving(true);
    try {
      const saved = await api.saveLLMProfile({
        ...(profile ? { id: Number(profile.id) } : {}),
        name: name.trim(),
        format,
        model: model.trim(),
        base_url: baseUrl.trim(),
        proxy: proxy.trim(),
        api_key: apiKey,
        rate_per_second: Number(rps) || 0,
        rate_per_minute: Number(rpm) || 0,
        context_window_k: Number(cw) || 0,
        thinking_type: toStore(thinkingType),
        reasoning_effort: toStore(effort),
        priority: Number(priority) || 0,
        pool_exclude: poolExclude,
        streaming,
        max_tokens: Math.max(0, Number(maxTokens) || 0),
        // 필드 이름 스위치는 openai(Chat Completions)에만 의미가 있고 다른 형식은 모두 기본값으로 되돌린다.
        // 백엔드가 같은 정규화를 한 번 더 하며, 여기서는 UI가 모순된 값을 보내지 않게 할 뿐이다.
        max_tokens_field: format === "openai" ? toStore(maxTokensField) : "",
        session_header_key: sessionHeaderKey.trim(),
        user_agent: userAgent.trim(),
        strip_history_thinking: stripHistoryThinking,
        retry,
        preset_id: presetIdStore,
        prompt,
        prompt_mode: prompt.trim() ? promptMode : "",
        prompt_apply_inherited: prompt.trim() ? promptApplyInherited : false,
        vision_mode: toStore(visionMode) as "" | "on" | "off",
      });
      const id = saved.id;
      // 저장할 때 백엔드가 주소를 정규화했을 수 있다(전체 엔드포인트의 접미사 제거, /v1 보충, 중복 /v1 제거).
      // 돌려받은 값으로 입력란을 새로 고쳐 사용자가 적용되지 않았다고 오해하지 않게 한다.
      if (saved.base_url) {
        setBaseUrl(saved.base_url);
        if (saved.note) toast.info(tfNow("llm.i061", "저장 시 Base URL 수정됨: {note}", { note: saved.note }));
      }
      if (andActivate && isNew) {
        try {
          await api.activateLLMProfile(String(id));
        } catch (e) {
          toast.error(
            tfNow("llm.i062", "저장됐지만 활성화 실패: {message} — 카드에서 「활성으로 설정」", { message: (e as Error).message }),
          );
        }
      }
      toast.success(
        isNew
          ? andActivate
            ? tfNow("llm.i063", "생성 및 활성화됨: {trim}", { trim: name.trim() })
            : tfNow("llm.i064", "생성됨: {trim}(카드에서 「활성으로 설정」으로 사용)", { trim: name.trim() })
          : profile?.is_default
            ? tfNow("llm.i065", "저장됨 — 활성 구성 즉시 적용, 재시작 불필요")
            : tfNow("common.saved", "저장되었습니다"),
      );
      // 저장 성공 ≠ 실제로 동작함: 탐지 API로 최종 검수한다(실패해도 막지 않음. 설정은 이미 적용됨).
      // 쓸 수 있는 프로토콜/주소 조합을 찾으면 교정값을 한 번 더 저장해 '저장은 됐는데 실행하면 실패'를 막는다.
      // 저장 후 돌려받은 정규화 주소를 써서 클로저 안의 옛 값을 쓰지 않게 한다.
      const effectiveBase = saved.base_url || baseUrl.trim();
      const pid = profile ? profileId : Number(id);
      try {
        const probe = await api.llmProbe(
          format,
          model.trim(),
          effectiveBase,
          apiKey,
          proxy.trim(),
          toStore(thinkingType),
          toStore(effort),
          pid,
          streaming,
          sessionHeaderKey.trim(),
          userAgent.trim(),
          stripHistoryThinking,
        );
        if (!probe.ok) {
          const first = probe.attempts.find((a) => !a.ok);
          toast.warning(
            tfNow("llm.i066", "저장됐지만 연결 탐지 실패: {errorClass}", {
              errorClass: first?.error || first?.error_class || tfNow("llm.i044", "사용 가능한 조합 없음"),
            }),
            {
              duration: 12000,
            },
          );
        } else if (
          probe.suggestion &&
          effectiveBase.length > 0 &&
          (probe.suggestion.provider !== format || probe.suggestion.base_url !== effectiveBase)
        ) {
          try {
            await api.saveLLMProfile({
              id,
              name: name.trim(),
              format: probe.suggestion.provider,
              model: model.trim(),
              base_url: probe.suggestion.base_url,
              proxy: proxy.trim(),
              api_key: "",
              rate_per_second: Number(rps) || 0,
              rate_per_minute: Number(rpm) || 0,
              context_window_k: Number(cw) || 0,
              thinking_type: toStore(thinkingType),
              reasoning_effort: toStore(effort),
              priority: Number(priority) || 0,
              pool_exclude: poolExclude,
              streaming,
              max_tokens: Math.max(0, Number(maxTokens) || 0),
              max_tokens_field: probe.suggestion.provider === "openai" ? toStore(maxTokensField) : "",
              session_header_key: sessionHeaderKey.trim(),
              user_agent: userAgent.trim(),
              strip_history_thinking: stripHistoryThinking,
              retry,
              preset_id: presetIdStore,
              prompt,
              prompt_mode: prompt.trim() ? promptMode : "",
              prompt_apply_inherited: prompt.trim() ? promptApplyInherited : false,
              vision_mode: toStore(visionMode) as "" | "on" | "off",
            });
            setFormat(probe.suggestion.provider as typeof format);
            setBaseUrl(probe.suggestion.base_url);
            toast.success(tfNow("llm.i067", "사용 가능 주소로 자동 수정: {baseUrl}", { baseUrl: probe.suggestion.base_url }));
          } catch {
            toast.warning(tfNow("llm.i068", "사용 가능 주소를 찾았으나 자동 수정 저장 실패 — 구성을 다시 열어 수동 수정"));
          }
        }
      } catch {
        // 검증 요청 자체가 실패했다고 '저장 성공'을 가려서는 안 된다. 설정은 이미 적용됐다.
      }
      onSaved(String(id));
      onOpenChange(false);
    } catch (e) {
      toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message }));
    } finally {
      setSaving(false);
    }
  }

  // ── 마법사 1단계: 공급자 카드 필터 ──
  const presetCategories = React.useMemo(() => {
    const seen: { key: string; label: string }[] = [];
    for (const p of presets) {
      if (!seen.some((c) => c.key === p.category))
        seen.push({ key: p.category, label: CATEGORY_LABELS[p.category] ?? p.category });
    }
    return seen;
  }, [presets]);
  const filteredPresets = presets.filter((p) => {
    if (presetCategory !== "all" && p.category !== presetCategory) return false;
    const q = presetSearch.trim().toLowerCase();
    if (!q) return true;
    return p.name.toLowerCase().includes(q) || p.base_url.toLowerCase().includes(q) || p.id.includes(q);
  });
  function pickPreset(p: LLMPreset) {
    setPresetId(p.id);
    setPresetIdStore(p.id);
    setFormat(p.format);
    setBaseUrl(p.base_url);
    // 차별화된 profile 매개변수 프리셋(v0.4.93): 세션 헤더/UA/상한 필드 이름이 프리셋과 함께 들어와
    // 'Key만 넣으면 바로 사용'할 수 있다. 사용자가 고급 설정에서 직접 맞출 필요가 없다.
    setSessionHeaderKey(p.session_header_key ?? "");
    setUserAgent(p.user_agent ?? "");
    setStripHistoryThinking(p.strip_history_thinking ?? false);
    setMaxTokensField(p.max_tokens_field ? fromStore(p.max_tokens_field) : NONE);
    setMtfTouched(false);
    setMaxTokens(p.max_tokens ? String(p.max_tokens) : "");
    setMaxTokensTouched(false);
    setThinkingType(fromStore(p.thinking_type));
    if (p.context_window_k) setCw(String(p.context_window_k)); // 압축 창 미리 채우기(실측에서 더 나은 값이 프리셋과 함께 들어옴)
    setEffort(fromStore(p.reasoning_effort));
    // 이름 자동 채우기(아직 이름이 없거나 어떤 프리셋 이름과 똑같을 때만 덮어씀)
    if (!name.trim() || presets.some((x) => x.name === name.trim())) setName(p.name);
    setModels([]); // 공급자를 바꾸면 옛 목록은 무효
    setModelsSource("");
  }

  const nameInvalid = !name.trim();
  const modelInvalid = !model.trim() && (!isNew || step >= 3);

  // ── 공유 렌더링 조각 ──
  const nameField = (
    <div className="grid gap-2">
      <Label htmlFor="p-name">
        {tfNow("tasks.table.name", "이름")} <span className="text-destructive">*</span>
      </Label>
      <Input
        id="p-name"
        placeholder={tfNow("llm.i069", "예: OpenAI 프로덕션 / OpenCode 메인")}
        value={name}
        onChange={(e) => setName(e.target.value)}
        className={cn(nameInvalid && "border-destructive")}
      />
    </div>
  );

  const modelField = (
    <div className="grid gap-2">
      <Label htmlFor="p-model">
        {tfNow("tasks.i110", "모델")} <span className="text-destructive">*</span>
      </Label>
      <div className="flex gap-2">
        <Input
          id="p-model"
          className={cn("font-mono", modelInvalid && "border-destructive")}
          placeholder={tfNow("llm.i070", "목록에서 선택하거나 모델 ID 직접 입력")}
          value={model}
          onChange={(e) => setModel(e.target.value)}
          // 직접 입력해도 매개변수(context / 출력 상한 / 필드 이름)를 보충하며 빈 값만 채운다.
          onBlur={() => void inferModelMeta(model)}
        />
        {/* modal: Popover 내용은 <body>로 portal되어 Sheet 스크롤 잠금 밖에 있으므로
            modal이 없으면 목록이 렌더링돼도 스크롤되지 않는다. modal로 최상위 스크롤 잠금을 직접 갖게 한다. */}
        <Popover open={modelsOpen} onOpenChange={setModelsOpen} modal>
          <PopoverTrigger asChild>
            <Button
              type="button"
              variant="outline"
              size="sm"
              className="shrink-0 whitespace-nowrap"
              disabled={loadingModels}
              onClick={loadModels}
              title={tfNow("llm.i071", "온라인에서 사용 가능 모델 가져오기; 실패 시 벤더 프리셋으로 폴백")}
            >
              {loadingModels ? <Loader2Icon className="animate-spin" /> : <RefreshCwIcon />}
              {modelsSource === "preset" ? tfNow("llm.i072", "프리셋") : tfNow("llm.i073", "모델 가져오기")}
            </Button>
          </PopoverTrigger>
          {models.length > 0 && (
            <PopoverContent className="max-h-72 w-72 gap-0 overflow-y-auto overscroll-contain p-1" align="end">
              {modelsSource === "preset" && (
                <p className="px-2 py-1 text-muted-foreground text-[11px]">
                  {tfNow("llm.i074", "온라인 가져오기 불가 — 벤더 프리셋 목록 표시")}
                </p>
              )}
              {models.map((m) => (
                <button
                  key={m}
                  type="button"
                  className="w-full shrink-0 rounded-md px-2 py-1.5 text-left font-mono text-xs hover:bg-accent hover:text-accent-foreground"
                  onClick={() => void pickModel(m)}
                >
                  {m}
                </button>
              ))}
            </PopoverContent>
          )}
        </Popover>
      </div>
    </div>
  );

  const baseUrlField = (
    <div className="grid gap-2">
      <Label htmlFor="p-base-url">
        Base URL{isNew && presetId === "custom-relay" ? <span className="text-destructive"> *</span> : ""}
      </Label>
      <Input
        id="p-base-url"
        className="font-mono"
        placeholder={tfNow("llm.i075", "https://api.openai.com/v1(벤더 문서 기준)")}
        value={baseUrl}
        onChange={(e) => {
          setBaseUrl(e.target.value);
          setUrlHint(null);
        }}
        // 포커스를 잃으면 로컬 정규화를 한다. 전체 엔드포인트의 접미사 제거 / 버전 세그먼트 보충 등 확정적 교정은 바로 되쓴다.
        onBlur={() => void handleBaseUrlBlur()}
      />
      {urlHint?.note && (
        <p className="text-muted-foreground text-xs">
          {urlHint.note}
          {urlHint.changed && !urlHint.confident && tfNow("llm.i076", "(자동 수정 안 함 — 직접 확인)")}
        </p>
      )}
      {urlHint?.suggested_format && urlHint.suggested_format !== format && (
        <p className="flex flex-wrap items-center gap-1 text-amber-600 text-xs dark:text-amber-400">
          {tfNow("llm.i320", "권장:")} {FORMAT_LABELS[urlHint.suggested_format] ?? urlHint.suggested_format}
          {urlHint.protocol_reason ? `（${urlHint.protocol_reason}）` : ""}
          <Button type="button" variant="link" size="sm" className="h-auto p-0" onClick={applyProtocolSuggestion}>
            {tfNow("llm.i321", "제안 적용")}
          </Button>
        </p>
      )}
      {activePreset?.format === "anthropic" && (
        <p className="text-muted-foreground text-xs">
          {tfNow("llm.i077", "이 벤더는 Anthropic 프로토콜(x-api-key 헤더) 사용; 주소는 공식 엔드포인트로 입력됨.")}
        </p>
      )}
    </div>
  );

  const proxyField = (
    <div className="grid gap-2">
      <Label htmlFor="p-proxy">{tfNow("llm.i078", "프록시(선택)")}</Label>
      <Input
        id="p-proxy"
        className="font-mono"
        placeholder="socks5://user:pass@127.0.0.1:1080 · http://127.0.0.1:8080"
        value={proxy}
        onChange={(e) => setProxy(e.target.value)}
      />
      <p className="text-muted-foreground text-xs">
        {tfNow("llm.i322", "LLM의 아웃바운드 요청만 http/https/socks5를 지원하고 계정 및 비밀번호를 포함할 수 있는 이 프록시를 통과합니다(특수 문자가 포함된 비밀번호에는 URL 인코딩이 필요함). 공백으로 두면 직접 연결을 나타냅니다.")}
      </p>
    </div>
  );

  const keyField = (
    <div className="grid gap-2">
      <Label htmlFor="p-key">
        API Key
        {isNew ? (
          <span className="text-destructive"> *</span>
        ) : (
          <span className="text-muted-foreground text-xs">{tfNow("llm.i079", "(비우면 유지)")}</span>
        )}
      </Label>
      <div className="relative">
        <Input
          id="p-key"
          type={showKey ? "text" : "password"}
          autoComplete="off"
          placeholder={
            isNew
              ? tfNow("llm.i080", "벤더 콘솔의 키 붙여넣기")
              : keyHint
                ? tfNow("llm.i081", "저장된 키({keyhint}), 비우면 유지", { keyhint: keyHint })
                : tfNow("llm.i082", "키 붙여넣기")
          }
          value={apiKey}
          onChange={(e) => setApiKey(e.target.value)}
          className="pr-10"
        />
        <button
          type="button"
          onClick={() => setShowKey(!showKey)}
          className="absolute top-1/2 right-2.5 -translate-y-1/2 text-muted-foreground transition-colors hover:text-foreground"
          aria-label={showKey ? tfNow("llm.i083", "키 숨기기") : tfNow("llm.i084", "키 보기")}
          title={showKey ? tfNow("llm.i083", "키 숨기기") : tfNow("llm.i084", "키 보기")}
        >
          {showKey ? <EyeOffIcon className="size-4" /> : <EyeIcon className="size-4" />}
        </button>
      </div>
      {activePreset?.auth_note && <p className="text-muted-foreground text-xs">{activePreset.auth_note}</p>}
    </div>
  );

  const cwField = (() => {
    const k = Number(cw) || 0;
    const metaKnown = activePreset?.models.find((m) => m.id.toLowerCase() === model.trim().toLowerCase());
    const hint = cwTouched
      ? tfNow("llm.i085", "수동 입력한 윈도우 값.")
      : k > 0
        ? tfNow("llm.i086", "자동 인식: 약 {k}K tokens{metaknown}, 수동 재정의 가능.", {
            k: k,
            metaknown: metaKnown ? tfNow("llm.i087", "(벤더 프리셋)") : tfNow("llm.i088", "(모델 메타데이터)"),
          })
        : tfNow("llm.i089", "이 모델의 윈도우 인식 불가 — 비우면 기본값. 벤더 문서에서 정확한 값을 확인해 입력 권장.");
    return (
      <div className="grid gap-2">
        <Label htmlFor="p-cw">{tfNow("llm.i090", "컨텍스트 윈도우(K tokens, 선택)")}</Label>
        <Input
          id="p-cw"
          inputMode="numeric"
          placeholder={tfNow("llm.i091", "예: 200 / 128")}
          value={cw === "0" ? "" : cw}
          onChange={(e) => {
            setCw(e.target.value.replace(/[^0-9]/g, ""));
            setCwTouched(true);
          }}
        />
        <p className="flex items-start gap-1.5 rounded-md bg-muted/50 px-2 py-1.5 text-muted-foreground text-xs">
          <SparklesIcon className="mt-0.5 size-3 shrink-0 text-primary" />
          <span>{hint}</span>
        </p>
      </div>
    );
  })();

  // 비전 3상태 + 실제 결론 + '비전 테스트'. 결론은 이번 탐지 결과를 우선하고, 그다음은 백엔드가
  // 해석해 둔 profile(탐지 캐시 포함), 마지막은 모델 선택 시 얻은 메타데이터 추론이다.
  const visionSection = (() => {
    const mode = toStore(visionMode);
    let supported: boolean | null = null;
    let source = "default";
    if (mode === "on") {
      supported = true;
      source = "profile";
    } else if (mode === "off") {
      supported = false;
      source = "profile";
    } else if (probeVerdict) {
      supported = probeVerdict.ok;
      source = "probe";
    } else if (profile && profile.model.trim().toLowerCase() === model.trim().toLowerCase()) {
      supported = !!profile.vision;
      source = profile.vision_source ?? "default";
    } else if (modelVision) {
      supported = modelVision.vision;
      source = modelVision.source;
    }
    const sourceLabel = VISION_SOURCE_LABELS[source] ?? source;
    const conclusion =
      supported === null
        ? tfNow("llm.i092", "저장 후 확인 가능(인식 안 된 모델명)")
        : supported
          ? tfNow("llm.i093", "이미지 입력 지원({sourcelabel})", { sourcelabel: sourceLabel })
          : tfNow("llm.i094", "텍스트 전용, 이미지 없음({sourcelabel})", { sourcelabel: sourceLabel });
    return (
      <div className="grid gap-2">
        <Label htmlFor="p-vision">{tfNow("llm.i095", "비전(이미지 입력)")}</Label>
        <Select value={visionMode} onValueChange={setVisionMode}>
          <SelectTrigger id="p-vision">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {VISION_MODES.map((v) => (
              <SelectItem key={v.value} value={v.value}>
                {v.label}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <p className="flex items-start gap-1.5 rounded-md bg-muted/50 px-2 py-1.5 text-muted-foreground text-xs">
          <ImageIcon className="mt-0.5 size-3 shrink-0 text-primary" />
          <span>
            {tfNow("llm.i323", "실제 결과:")}<b className={supported ? "text-foreground" : ""}>{conclusion}</b>
            {tfNow("llm.i324", ". 자동 파일은 \"탐지 캐시 → 제조업체 기본값 → 모델명\"으로 유추됩니다. 인식할 수 없는 경우에는 텍스트로만 처리됩니다(요청에 이미지가 표시되지 않습니다).")}
          </span>
        </p>
        <div className="flex flex-wrap items-center gap-2">
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={probing || !profileId}
            onClick={() => void testVision()}
            title={
              !profileId
                ? tfNow("llm.i096", "먼저 구성 저장")
                : tfNow("llm.i097", "작은 빨간 이미지를 보내 모델/게이트웨이가 실제로 이미지를 읽는지 확인")
            }
          >
            {probing ? <Loader2Icon className="animate-spin" /> : <ImageIcon />} {tfNow("llm.i325", "비전 테스트")}
          </Button>
          {!profileId && <span className="text-muted-foreground text-xs">{tfNow("llm.i096", "먼저 구성 저장")}</span>}
          {probeVerdict && (
            <span
              className={cn("text-xs", probeVerdict.ok ? "text-emerald-600 dark:text-emerald-400" : "text-destructive")}
            >
              {tfNow("llm.i326", "이번 테스트:")}{probeVerdict.ok ? tfNow("llm.i098", "이미지 지원") : tfNow("llm.i099", "이미지 인식 못함")}
            </span>
          )}
        </div>
      </div>
    );
  })();

  // 독립 프롬프트: 이 설정이 명시적으로 바인딩됐을 때(또는 상속 시에도 적용이 켜졌을 때)만 Agent의 system prompt에 들어간다.
  const promptSection = (
    <Collapsible open={promptOpen} onOpenChange={setPromptOpen} className="rounded-lg border">
      <CollapsibleTrigger className="group flex w-full items-center gap-2 px-3 py-2 text-sm font-medium">
        {tfNow("llm.i327", "독립적인 프롬프트 단어(에이전트에 로드될 때 유효)")}
        <span className="ml-auto text-muted-foreground text-xs">
          {prompt.trim()
            ? tfNow("llm.i100", "설정됨 · {promptchars}자", { promptchars: promptChars })
            : tfNow("llm.i101", "미설정")}
        </span>
        <ChevronDownIcon className="size-4 text-muted-foreground transition-transform group-data-[state=open]:rotate-180" />
      </CollapsibleTrigger>
      <CollapsibleContent className="grid gap-3 border-t px-3 py-3">
        <p className="text-muted-foreground text-xs leading-relaxed">
          {tfNow("llm.i328", "독립적인 프롬프트 단어는 두 가지 수준으로 나뉩니다. 여기에서 편집하세요.")}<b>{tfNow("llm.i102", "구성 기본값")}</b>{tfNow("llm.i329", ";\"Full Link\" 페이지에서는 단일 에이전트를 사용할 수 있습니다(에이전트 × 이 구성).")} <b>{tfNow("llm.i103", "재정의 또는 비활성")}</b>
          {tfNow("llm.i104", " — 재정의는 항상 우선하며 아래 스위치 영향 없음. 기본 레이어는 이 구성이")}
          <b>{tfNow("llm.i105", "명시적 바인딩")}</b>{tfNow("llm.i330", "항상 적용됩니다. 작업 체인/전역 라우팅은 아래에서 \"상속 시에도 적용됩니다\"가 켜져 있는 경우에만 주입됩니다. 비워두세요 = 추가하지 마세요.")}
        </p>
        <p className="rounded-md border bg-muted/20 px-2 py-1.5 text-muted-foreground text-xs leading-relaxed">
          {agentsLoad === "ready" ? (
            <>
              {tfNow("llm.i331", "이 기본값은")} <b>{defaultAffected.length}</b> {tfNow("llm.i332", "개 Agent:")}
              {defaultAffected.length > 0 ? agentListText(defaultAffected, 10) : tfNow("llm.i106", "(없음)")}
            </>
          ) : (
            <>
              {tfNow("llm.i107", "이 기본값의 적용 범위 불명: Agent 목록 미조회.")}
              <b>{tfNow("llm.i108", "지금 저장하면 거부됨")}</b>
              {tfNow("llm.i109", ", 잠시 후 재시도하세요.")}
            </>
          )}
          {overriddenAgents.size > 0 && (
            <>
              {tfNow("llm.i333", "; 추가로")} {overriddenAgents.size} {tfNow("llm.i334", "에이전트는 (에이전트 × 이 구성)을 사용하여 덮어쓰거나 닫혔으며 기본 변경 사항의 영향을 받지 않습니다.")}
              {agentListText([...overriddenAgents].sort(), 6)}
            </>
          )}
          。
          {!profile?.is_default &&
            tfNow(
              "llm.i110",
              "이 구성은 전역 활성이 아님; 바인딩되지 않은 Agent의 정적 라우팅은 여기로 가지 않음(런타임 작업 체인/세션 pin은 선택 가능).",
            )}
        </p>
        <div className="grid gap-1.5">
          <Label htmlFor="p-prompt-mode" className="text-xs">
            {tfNow("llm.i111", "주입 위치")}
          </Label>
          <Select value={promptMode} onValueChange={setPromptMode}>
            <SelectTrigger id="p-prompt-mode" className="h-8">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="prepend">{tfNow("llm.i112", "본문 앞(prepend)")}</SelectItem>
              <SelectItem value="append">{tfNow("llm.i113", "본문 뒤(append)")}</SelectItem>
              <SelectItem value="replace">{tfNow("llm.i114", "본문 대체(replace)")}</SelectItem>
            </SelectContent>
          </Select>
          <p className="text-muted-foreground text-[11px]">
            {tfNow("llm.i335", "추가는 텍스트 + 스킬 인덱스 뒤, 코드 하드 테일 앞에 위치합니다. 교체는 본체만 교체하고 스킬 인덱스와 코드 하드 테일은 그대로 유지됩니다.")}
          </p>
        </div>
        <Textarea
          id="p-prompt"
          className={cn("font-mono text-xs", promptTooLong && "border-destructive")}
          rows={8}
          value={prompt}
          onChange={(e) => setPrompt(e.target.value)}
          placeholder={tfNow("llm.i115", "비우면 개별 프롬프트 추가 안 함")}
        />
        <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
          <span className={cn("tabular-nums", promptTooLong ? "text-destructive" : "text-muted-foreground")}>
            {promptChars}
            {promptMaxRunes > 0 ? ` / ${promptMaxRunes}` : ""} {tfNow("llm.i336", "자 · 약")} {Math.ceil(promptChars / 2)} {tfNow("llm.i337", "토큰(추정)")}
          </span>
          <span className="text-muted-foreground">{tfNow("llm.i338", "일반 텍스트:")}{"{{.Now}}"} {tfNow("llm.i339", "변수는 있는 그대로 전송되며 대체되지 않습니다.")}</span>
        </div>
        <div className="flex items-start gap-2 border-t pt-2">
          <Switch id="p-prompt-inherited" checked={promptApplyInherited} onCheckedChange={setPromptApplyInherited} />
          <div className="grid gap-0.5">
            <Label htmlFor="p-prompt-inherited" className="text-sm">
              {tfNow("llm.i116", "상속 시에도 적용")}
            </Label>
            <span className="text-muted-foreground text-xs">
              {tfNow("llm.i340", "활성화되면 이 구성은 전역 기본값으로 주입되거나 작업 체인 활성화 항목이 선택될 때도 주입됩니다. 에이전트에 대한 세션 핀의 명시적 바인딩은 항상 적용됩니다.")}
            </span>
          </div>
        </div>
        {promptMode === "replace" && (
          <div className="rounded-md border border-amber-500/40 bg-amber-500/5 px-2 py-1.5 text-xs">
            {tfNow("llm.i341", "교체하면 이 구성을 사용하는 모든 에이전트의 기존 본체가 제거됩니다(스킬 인덱스, 코드 하드 테일은 그대로 유지됨). (에이전트 × 이 구성)으로 덮어쓰거나 닫힌 에이전트는 제외됩니다.")}
            {boundAgents.length > 0
              ? tfNow("llm.i117", "현재 {length}개 Agent에 명시 바인딩됨: {boundagents}.", {
                  length: boundAgents.length,
                  boundagents: agentListText(boundAgents, 8),
                })
              : tfNow("llm.i118", "명시적으로 바인딩된 Agent 없음.")}
          </div>
        )}
        <p className="text-muted-foreground text-[11px]">
          {tfNow("llm.i342", "현재 다음 에이전트에 의해 명시적으로 바인딩되어 있습니다.")}
          {boundAgents.length > 0 ? agentListText(boundAgents, 12) : tfNow("llm.i106", "(없음)")}
          {profile?.is_default
            ? promptApplyInherited
              ? tfNow("llm.i119", "; 바인딩 안 된 Agent는 전역 기본값으로 상속: {unboundagents}", {
                  unboundagents:
                    unboundAgents.length > 0 ? agentListText(unboundAgents, 10) : tfNow("llm.i106", "(없음)"),
                })
              : tfNow("llm.i120", "; 바인딩 안 된 Agent는 상속 안 함(「상속 시 적용」 꺼짐)")
            : tfNow("llm.i121", "; 이 구성은 전역 활성이 아님")}
          {tfNow("llm.i343", ";변경사항은 다음 실행부터 적용됩니다.")}
        </p>
      </CollapsibleContent>
    </Collapsible>
  );

  // 역참조: 어떤 Agent가 이 설정의 사고 강도를 덮어썼는지(읽기 전용, 설정을 정리할 때 빠뜨리지 않게 돕는다).
  const effortRefsSection = profile?.effort_overrides?.length ? (
    <div className="rounded-lg border px-3 py-2">
      <p className="font-medium text-sm">{tfNow("llm.i122", "사고 강도 재정의 Agent")}</p>
      <p className="mt-0.5 text-muted-foreground text-xs">
        {tfNow("llm.i344", "이는 (에이전트, 이 구성)의 독립적인 노력 재정의이며 이 구성의 자체 Reasoning_effort보다 우선합니다. 요청 매개변수에만 영향을 미치며 모델 선택에는 영향을 주지 않습니다.")}
      </p>
      <div className="mt-2 grid gap-1">
        {profile.effort_overrides!.map((r) => (
          <div key={r.agent_key} className="flex flex-wrap items-center gap-2 text-xs">
            <span className="font-mono">{r.agent_key}</span>
            <span className="text-muted-foreground">effort → {r.reasoning_effort}</span>
            {r.updated_at && <span className="text-muted-foreground text-[10px]">{r.updated_at}</span>}
          </div>
        ))}
      </div>
    </div>
  ) : null;

  // 고급 설정 접기 영역(전문가용 매개변수를 모두 모음. 두 모드 공용)
  const advancedSection = (
    <Collapsible open={advOpen} onOpenChange={setAdvOpen} className="rounded-lg border">
      <CollapsibleTrigger className="group flex w-full items-center justify-between px-3 py-2 text-sm font-medium">
        {tfNow("llm.i345", "고급 설정(속도 제한/사고 매개변수/폴링 순서/재시도 무시...)")}
        <ChevronDownIcon className="size-4 text-muted-foreground transition-transform group-data-[state=open]:rotate-180" />
      </CollapsibleTrigger>
      <CollapsibleContent className="grid gap-4 border-t px-3 py-3">
        <div className="grid gap-4 sm:grid-cols-2">
          <div className="grid gap-2">
            <Label htmlFor="p-rps">{tfNow("llm.i123", "초당 요청 상한(0 = 무제한)")}</Label>
            <Input id="p-rps" inputMode="decimal" value={rps} onChange={(e) => setRps(e.target.value)} />
          </div>
          <div className="grid gap-2">
            <Label htmlFor="p-rpm">{tfNow("llm.i124", "분당 요청 상한(0 = 무제한)")}</Label>
            <Input id="p-rpm" inputMode="decimal" value={rpm} onChange={(e) => setRpm(e.target.value)} />
          </div>
        </div>

        <div className="grid gap-4 sm:grid-cols-2">
          <div className="grid gap-2">
            <Label htmlFor="p-thinking">{tfNow("llm.i125", "사고 스위치(thinking.type)")}</Label>
            <Select value={thinkingType} onValueChange={setThinkingType}>
              <SelectTrigger id="p-thinking">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {THINKING_TYPES.map((t) => (
                  <SelectItem key={t.value} value={t.value}>
                    {t.label}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
          <div className="grid gap-2">
            <Label htmlFor="p-effort">{tfNow("llm.i126", "사고 강도(reasoning_effort)")}</Label>
            <Select value={effort} onValueChange={setEffort}>
              <SelectTrigger id="p-effort">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {EFFORT_LEVELS.map((t) => (
                  <SelectItem key={t.value} value={t.value}>
                    {t.label}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
        </div>

        <div className="grid gap-4 sm:grid-cols-2">
          <div className="grid gap-2">
            <Label htmlFor="p-max-tokens">{tfNow("llm.i127", "응답당 출력 상한(0 = 전송 안 함)")}</Label>
            <Input
              id="p-max-tokens"
              inputMode="numeric"
              value={maxTokens}
              onChange={(e) => setMaxTokens(e.target.value)}
            />
          </div>
          <div className="grid gap-2">
            <Label htmlFor="p-mtf">{tfNow("llm.i128", "출력 상한 필드명(OpenAI 프로토콜만)")}</Label>
            <Select
              value={maxTokensField}
              onValueChange={(v) => {
                setMaxTokensField(v);
                setMtfTouched(true);
              }}
              disabled={format !== "openai"}
            >
              <SelectTrigger id="p-mtf">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {MAX_TOKENS_FIELDS.map((t) => (
                  <SelectItem key={t.value} value={t.value}>
                    {t.label}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            <p className="text-muted-foreground text-xs">{MAX_TOKENS_FIELD_HINTS[format] ?? ""}</p>
          </div>
        </div>

        <div className="flex items-center justify-between gap-4 rounded-md border px-3 py-2">
          <div>
            <Label htmlFor="p-streaming">{tfNow("llm.i129", "스트리밍(SSE)")}</Label>
            <p className="text-muted-foreground text-xs">
              {tfNow("llm.i346", "공개 = 스트리밍(실시간 진행 상황을 볼 수 있음); 폐쇄 = 비스트리밍(프로세스가 진행되지 않는 대가로 일부 게이트웨이의 불안정한 SSE를 우회하여 전체 섹션이 반환됨)")}
            </p>
          </div>
          <Switch id="p-streaming" checked={streaming} onCheckedChange={setStreaming} />
        </div>

        <div className="grid gap-2">
          <Label htmlFor="p-session-header">{tfNow("llm.i130", "커스텀 세션 헤더(선택)")}</Label>
          <Input
            id="p-session-header"
            className="font-mono"
            placeholder={tfNow("llm.i131", "예: x-session-id(비우면 전송 안 함)")}
            value={sessionHeaderKey}
            onChange={(e) => setSessionHeaderKey(e.target.value)}
          />
          <p className="text-muted-foreground text-xs">
            {tfNow("llm.i347", "입력한 후 각 요청은 이 HTTP 헤더를 전달하며 헤더 값은 자동으로 현재 세션의 세션 ID로 채워집니다. 세션 ID를 기반으로 하는 프롬프트 캐싱/고정 라우팅에 사용되는 게이트웨이. 비워두고 보내지 마세요.")}
          </p>
        </div>

        <div className="grid gap-2">
          <div className="flex items-center justify-between">
            <Label htmlFor="p-strip-thinking">{tfNow("llm.i132", "이력 thinking 제거(서드파티 호환 엔드포인트용)")}</Label>
            <Switch id="p-strip-thinking" checked={stripHistoryThinking} onCheckedChange={setStripHistoryThinking} />
          </div>
          <p className="text-muted-foreground text-xs">
            {tfNow("llm.i348", "인류학적 형식만 적용됩니다. 즉, 요청을 보내기 전에 대화 기록에 반환된 사고 블록을 제거합니다. DeepSeek/OpenCode Zen과 같은 타사 호환 게이트웨이에는 생각의 복귀가 필요하지 않습니다. 실제 측정에 따르면 재생 사고는 장기 세션 입력 토큰의 40% 이상을 차지합니다. 이를 활성화하면 예산을 크게 절약하고 동일한 예산 내에서 더 많은 라운드를 실행할 수 있습니다. 공식 Anthropic API는 폐쇄되어야 합니다.")}
          </p>
        </div>

        <div className="grid gap-2">
          <Label htmlFor="p-ua">{tfNow("llm.i133", "LLM 요청 User-Agent(선택)")}</Label>
          <Select
            value={uaPresetValue}
            onValueChange={(v) => {
              const preset = UA_PRESETS.find((x) => x.value === v);
              if (preset) setUserAgent(preset.ua);
            }}
          >
            <SelectTrigger id="p-ua">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectGroup>
                <SelectLabel>{tfNow("llm.i134", "코딩 도구(클라이언트 허용 목록 게이트웨이용)")}</SelectLabel>
                {UA_PRESETS.filter((p) => p.value !== NONE && p.value !== CUSTOM_UA).map((p) =>
                  UA_TOOL_PRESETS.some((t) => t.value === p.value) ? (
                    <SelectItem key={`tool-${p.value}`} value={p.value}>
                      {p.label}
                    </SelectItem>
                  ) : null,
                )}
              </SelectGroup>
              <SelectGroup>
                <SelectLabel>{tfNow("llm.i135", "브라우저(WAF가 Go UA 차단 시)")}</SelectLabel>
                {UA_BROWSER_PRESETS.map((p) => (
                  <SelectItem key={p.value} value={p.value}>
                    {p.label}
                  </SelectItem>
                ))}
              </SelectGroup>
              <SelectItem value={NONE}>{tfNow("llm.i136", "재정의 안 함(기본 Go UA)")}</SelectItem>
              <SelectItem value={CUSTOM_UA}>{tfNow("llm.i137", "커스텀(직접 입력)")}</SelectItem>
            </SelectContent>
          </Select>
          <Input
            className="font-mono text-xs"
            placeholder={tfNow("llm.i138", "커스텀 User-Agent(템플릿 선택 시 자동 입력, 수정 가능)")}
            value={userAgent}
            onChange={(e) => setUserAgent(e.target.value)}
          />
        </div>

        <div className="grid gap-4 sm:grid-cols-2">
          <div className="grid gap-2">
            <Label htmlFor="p-priority">{tfNow("llm.i139", "로테이션 우선순위(클수록 먼저)")}</Label>
            <Input id="p-priority" inputMode="numeric" value={priority} onChange={(e) => setPriority(e.target.value)} />
            <p className="text-muted-foreground text-xs">
              {tfNow("llm.i140", "활성 구성은 이 값과 무관하게 항상 1순위; 같은 우선순위는 번갈아 선두.")}
            </p>
          </div>
          <div className="flex items-center justify-between gap-4 rounded-md border px-3 py-2">
            <div>
              <Label htmlFor="p-pool-exclude">{tfNow("llm.i141", "로테이션 미참여")}</Label>
              <p className="text-muted-foreground text-xs">
                {tfNow("llm.i142", "페일오버 대상은 아니지만 Agent/작업에서 명시 지정 가능.")}
              </p>
            </div>
            <Switch id="p-pool-exclude" checked={poolExclude} onCheckedChange={setPoolExclude} />
          </div>
        </div>

        <ProfileRetryFields value={retry} onChange={setRetry} />
      </CollapsibleContent>
    </Collapsible>
  );

  return (
    <Sheet open={open} onOpenChange={handleClose}>
      <SheetContent side="right" className="flex w-full! max-w-none! flex-col gap-0 p-0 sm:min-w-[420px]! sm:max-w-xl!">
        <SheetHeader className="px-4">
          <SheetTitle className="flex items-center gap-2">
            {isNew ? tfNow("llm.i143", "새 모델 구성") : tfNow("llm.i144", "편집: {name}", { name: profile?.name })}
            {profile?.is_default && (
              <Badge variant="outline" className="border-amber-400/50 text-amber-500">
                {tfNow("llm.i349", "활성화 중")}
              </Badge>
            )}
          </SheetTitle>
          <SheetDescription>
            {isNew
              ? tfNow("llm.i145", "3단계: 벤더 선택 → 키 붙여넣기 → 모델 선택. 저장 후 연결 자동 검증.")
              : tfNow("llm.i146", "수정 후 저장 클릭; 활성 구성은 저장 즉시 모든 Agent에 적용.")}
          </SheetDescription>
        </SheetHeader>

        <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-4 pb-4">
          {isNew ? (
            <>
              {/* 단계 표시: 번호 점 + 완료 체크 + 연결선 */}
              <div className="flex items-center gap-1.5">
                {[tfNow("llm.i147", "벤더 선택"), tfNow("llm.i148", "자격 증명 입력"), tfNow("llm.i149", "모델 선택")].map(
                  (label, i) => {
                    const n = i + 1;
                    const done = step > n;
                    const active = step === n;
                    return (
                      <React.Fragment key={label}>
                        {i > 0 && <div className={cn("h-px w-6", done ? "bg-primary/60" : "bg-border")} />}
                        <div className="flex items-center gap-1.5">
                          <span
                            className={cn(
                              "flex size-5 items-center justify-center rounded-full text-[10px] font-semibold transition-colors",
                              done && "bg-primary text-primary-foreground",
                              active && "border-2 border-primary text-primary",
                              !done && !active && "border border-border text-muted-foreground",
                            )}
                          >
                            {done ? <CheckIcon className="size-3" /> : n}
                          </span>
                          <span
                            className={cn("text-xs", active ? "font-medium text-foreground" : "text-muted-foreground")}
                          >
                            {label}
                          </span>
                        </div>
                      </React.Fragment>
                    );
                  },
                )}
              </div>

              {step === 1 && (
                <>
                  <div className="flex flex-wrap items-center gap-1.5">
                    <button
                      type="button"
                      onClick={() => setPresetCategory("all")}
                      className={cn(
                        "rounded-full border px-2.5 py-1 text-xs transition-colors",
                        presetCategory === "all"
                          ? "border-primary bg-primary/10 text-primary"
                          : "text-muted-foreground hover:border-primary/40 hover:text-foreground",
                      )}
                    >
                      {tfNow("llm.i350", "전체(")}{presets.length}）
                    </button>
                    {presetCategories.map((c) => (
                      <button
                        key={c.key}
                        type="button"
                        onClick={() => setPresetCategory(c.key)}
                        className={cn(
                          "rounded-full border px-2.5 py-1 text-xs transition-colors",
                          presetCategory === c.key
                            ? "border-primary bg-primary/10 text-primary"
                            : "text-muted-foreground hover:border-primary/40 hover:text-foreground",
                        )}
                      >
                        {c.label}
                      </button>
                    ))}
                  </div>
                  <Input
                    placeholder={tfNow("llm.i150", "벤더명 또는 도메인 검색…")}
                    value={presetSearch}
                    onChange={(e) => setPresetSearch(e.target.value)}
                  />
                  <div className="grid gap-2 sm:grid-cols-2">
                    {filteredPresets.map((p) => {
                      const selected = presetId === p.id;
                      const dot = CATEGORY_DOTS[p.category] ?? "bg-amber-500";
                      return (
                        <button
                          key={p.id}
                          type="button"
                          onClick={() => pickPreset(p)}
                          className={cn(
                            "relative rounded-lg border p-3 text-left transition-all hover:border-primary/50 hover:shadow-sm",
                            selected && "border-primary bg-primary/5 ring-1 ring-primary",
                          )}
                        >
                          {selected && <CheckIcon className="absolute top-2 right-2 size-4 text-primary" />}
                          <div className="flex items-center gap-1.5">
                            <span className={cn("size-1.5 shrink-0 rounded-full", dot)} />
                            <span className="truncate text-sm font-medium">{p.name}</span>
                            <span className="ml-auto shrink-0 text-muted-foreground text-[10px]">
                              {FORMAT_LABELS[p.format]}
                            </span>
                          </div>
                          {p.base_url && (
                            <p className="mt-1 truncate font-mono text-muted-foreground text-[11px]">{p.base_url}</p>
                          )}
                          <p className="mt-1 line-clamp-2 text-muted-foreground text-xs">{p.note}</p>
                          {p.models.length > 0 && (
                            <p className="mt-1.5 text-muted-foreground/80 text-[10px]">
                              {p.models.length} {tfNow("llm.i351", "개 상용 모델 ·")} {p.models[0].context_k}{tfNow("llm.i352", "K 윈도우")}
                            </p>
                          )}
                        </button>
                      );
                    })}
                    {filteredPresets.length === 0 && (
                      <p className="text-muted-foreground col-span-full py-6 text-center text-sm">
                        {tfNow("llm.i353", "일치하는 기본값이 없습니다. \"Custom Transfer Station\"으로 드롭다운하여 수동으로 입력할 수 있습니다.")}
                      </p>
                    )}
                  </div>
                </>
              )}

              {step === 2 && (
                <>
                  {activePreset && (
                    <div className="rounded-lg border bg-muted/30 px-3 py-2 text-sm">
                      <span className="font-medium">{activePreset.name}</span>
                      <span className="ml-2 text-muted-foreground text-xs">{FORMAT_LABELS[activePreset.format]}</span>
                      <button type="button" className="ml-2 text-primary text-xs underline" onClick={() => setStep(1)}>
                        {tfNow("chat.i049", "변경")}
                      </button>
                    </div>
                  )}
                  {nameField}
                  {keyField}
                  {(presetId === "custom-relay" || !activePreset?.base_url) && baseUrlField}
                  {proxyField}
                </>
              )}

              {step === 3 && (
                <>
                  {modelField}
                  {cwField}
                  {visionSection}
                  {promptSection}
                  {effortRefsSection}
                  {advancedSection}
                </>
              )}
            </>
          ) : (
            <>
              {/* 편집 모드: 핵심 영역 + 고급 접기 */}
              {nameField}
              {modelField}
              {cwField}
              {visionSection}
              {baseUrlField}
              {keyField}
              {proxyField}
              {promptSection}
              {advancedSection}
            </>
          )}
        </div>

        {/* 하단 동작 바 */}
        <div className="flex items-center gap-2 border-t px-4 py-3">
          {isNew ? (
            <>
              {step > 1 && (
                <Button variant="outline" size="sm" onClick={() => setStep(step - 1)} disabled={saving}>
                  <ArrowLeftIcon /> {tfNow("llm.i354", "이전")}
                </Button>
              )}
              <div className="ml-auto flex items-center gap-2">
                {step < 3 ? (
                  <Button
                    size="sm"
                    onClick={() => {
                      if (step === 1 && !presetId) {
                        toast.error(tfNow("llm.i151", "먼저 벤더 프리셋 선택"));
                        return;
                      }
                      if (step === 2) {
                        if (!name.trim()) {
                          toast.error(tfNow("llm.i152", "이름 입력 필요"));
                          return;
                        }
                        if (!apiKey.trim() && !keyHint) {
                          toast.error(tfNow("llm.i153", "먼저 API 키 입력(키 없는 구성은 호출 불가)"));
                          return;
                        }
                        if (presetId === "custom-relay" && !baseUrl.trim()) {
                          toast.error(tfNow("llm.i154", "커스텀 중계는 Base URL 필요"));
                          return;
                        }
                      }
                      setStep(step + 1);
                    }}
                  >
                    {tfNow("llm.i355", "다음")} <ArrowRightIcon />
                  </Button>
                ) : (
                  <>
                    <Button variant="outline" size="sm" onClick={() => void save(false)} disabled={saving}>
                      <SaveIcon /> {tfNow("llm.i356", "저장만")}
                    </Button>
                    <Button size="sm" onClick={() => void save(saveAndActivate)} disabled={saving}>
                      {saving ? <Loader2Icon className="animate-spin" /> : <ZapIcon />} {tfNow("common.save", "저장")}
                      {saveAndActivate ? tfNow("llm.i155", "및 활성화") : ""}
                    </Button>
                  </>
                )}
              </div>
            </>
          ) : (
            <>
              <Button variant="outline" size="sm" onClick={() => void testConnection()} disabled={testing}>
                {testing ? <Loader2Icon className="animate-spin" /> : <PlugZapIcon />} {tfNow("mcp.i027", "연결 테스트")}
              </Button>
              <Button className="ml-auto" size="sm" onClick={() => void save(false)} disabled={saving}>
                {saving ? <Loader2Icon className="animate-spin" /> : <SaveIcon />} {tfNow("common.save", "저장")}
              </Button>
            </>
          )}
        </div>

        {/* 새로 만들기 3단계의 저장 후 활성화 스위치 */}
        {isNew && step === 3 && (
          <div className="flex items-center gap-2 border-t px-4 py-2 text-sm">
            <Switch checked={saveAndActivate} onCheckedChange={setSaveAndActivate} id="save-activate" />
            <Label htmlFor="save-activate" className="cursor-pointer text-muted-foreground">
              {tfNow("llm.i357", "저장 후 활성 구성으로 설정합니다. (기존 작업은 영향을 받지 않으며 다음 라운드에서 사용됩니다.)")}
            </Label>
          </div>
        )}

        {/* 초안 닫기 확인 */}
        <AlertDialog open={confirmClose} onOpenChange={setConfirmClose}>
          <AlertDialogContent>
            <AlertDialogHeader>
              <AlertDialogTitle>{tfNow("llm.i156", "저장하지 않은 변경을 버릴까요?")}</AlertDialogTitle>
              <AlertDialogDescription>
                {tfNow("llm.i157", "드로어에 미저장 변경이 있어 닫으면 사라집니다.")}
              </AlertDialogDescription>
            </AlertDialogHeader>
            <AlertDialogFooter>
              <AlertDialogCancel>{tfNow("llm.i158", "계속 편집")}</AlertDialogCancel>
              <AlertDialogAction
                variant="destructive-solid"
                onClick={() => {
                  setConfirmClose(false);
                  onOpenChange(false);
                }}
              >
                {tfNow("llm.i358", "변경 취소")}
              </AlertDialogAction>
            </AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>
      </SheetContent>
    </Sheet>
  );
}
