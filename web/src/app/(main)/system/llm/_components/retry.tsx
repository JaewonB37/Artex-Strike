"use client";

// LLM 재시도 설정의 공용 부품: 다섯 계층 재시도 각각의 「횟수 + 간격」.
//
// 다섯 계층은 안쪽부터: 연결 수립(SDK) → 빈 응답(SDK) → 같은 provider 안전 구간 → 폴링 회로 차단 → 인텐트 재실행.
// 앞의 세 계층은 엔드포인트를 따르므로 모델 설정마다 전역 기본값을 재정의할 수 있다. 뒤의 두 계층은 프로세스 수준이라 전역 설정 하나뿐이다.
//
// 모든 입력은 같은 「비워 둠 = 설정하지 않음」 의미를 따르며, 백엔드 db.RetryRule과 일치한다.
//   횟수   빈 값/0 = 내장 기본값 사용 | -1 = 이 계층 재시도 끔 | >0 = 이 횟수 사용
//   간격   빈 값/0 = 이 계층 본래의 지수 백오프 사용 | >0 = 이 고정 밀리초 간격으로 변경

import * as React from "react";

import { Loader2Icon, SaveIcon } from "lucide-react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { api } from "@/lib/api";
import { tfNow } from "@/lib/i18n/now";
import type { LLMRetryOverride, LLMRetryPolicy, LLMRetryRule } from "@/lib/types";

export const ZERO_RULE: LLMRetryRule = { attempts: 0, interval_ms: 0 };
export const ZERO_OVERRIDE: LLMRetryOverride = {
  connect: ZERO_RULE,
  empty: ZERO_RULE,
  stream: ZERO_RULE,
};
const ZERO_POLICY: LLMRetryPolicy = {
  ...ZERO_OVERRIDE,
  breaker: ZERO_RULE,
  intent: ZERO_RULE,
};

type LayerMeta = {
  title: string;
  /** 이 계층의 재시도가 어디서 일어나고 누가 수행하는지 */
  where: string;
  /** 어떤 오류가 이 계층에 오는지. 추측하지 않도록 상태 코드까지 구체적으로 쓴다 */
  trigger: string;
  /** 비슷해 보이지만 이 계층을 거치지 【않는】 오류. 값을 넣어도 반응이 없어 bug로 오해하는 일을 막는다 */
  skips?: string;
  desc: string;
  attemptsLabel: string;
  /** 횟수를 비워 뒀을 때의 기본값. 자리표시자에 쓴다 */
  defAttempts: number;
  /** 간격을 비워 뒀을 때의 기본 전략. 자리표시자에 쓴다 */
  defInterval: string;
  /** 횟수에 -1을 넣었을 때의 의미 */
  offHint: string;
};

export const RETRY_LAYERS = {
  connect: {
    title: tfNow("llm.i198", "연결 재시도"),
    where: tfNow("llm.i199", "SDK · 200 받기 전"),
    trigger: tfNow(
      "llm.i200",
      "연결 불가 또는 200 미수신: 연결 리셋/읽기 쓰기 타임아웃/DNS 실패 등 네트워크 계층 오류와 HTTP 408, 429, 500, 502, 503, 504.",
    ),
    skips: tfNow(
      "llm.i201",
      "나머지 코드(400 / 401 / 403 / 404 / 413 / 422 등)는 확정적 거부 — 재전송해도 동일 실패. 그대로 상향.",
    ),
    desc: tfNow("llm.i202", "같은 요청을 그대로 재전송. 스트림 시작 후(200 수신 후) 중간 끊김은 이 레이어 소관 아님."),
    attemptsLabel: tfNow("llm.i203", "재시도 횟수"),
    defAttempts: 3,
    defInterval: tfNow("llm.i204", "0.5s→1s→2s 지수(상한 8s)"),
    offHint: tfNow("llm.i205", "-1 = 재시도 안 함, 즉시 실패 상향"),
  },
  empty: {
    title: tfNow("llm.i206", "빈 응답 재시도"),
    where: tfNow("llm.i207", "SDK · openai 형식만"),
    trigger: tfNow(
      "llm.i208",
      "HTTP 200에 finish_reason이 정상 stop이지만 콘텐츠 블록이 하나도 없음 — 게이트웨이 빈 프레임, thinking 필드 유실, 샘플링 오류 등.",
    ),
    skips: tfNow("llm.i209", "max_tokens 절단으로 인한 빈 콘텐츠는 제외(출력 상한을 올려야 함, 재전송해도 동일)."),
    desc: tfNow("llm.i210", "전체 프롬프트 재전송 — 긴 컨텍스트에서 비용 큼. 횟수는 작게."),
    attemptsLabel: tfNow("llm.i203", "재시도 횟수"),
    defAttempts: 2,
    defInterval: tfNow("llm.i204", "0.5s→1s→2s 지수(상한 8s)"),
    offHint: tfNow("llm.i211", "-1 = 빈 응답 그대로 반환"),
  },
  stream: {
    title: tfNow("llm.i212", "동일 provider 안전 창 재시도"),
    where: tfNow("llm.i213", "이 프로젝트 · 출력 전달 전"),
    trigger: tfNow(
      "llm.i214",
      "스트림 확립 후(200 수신) 장애: 중간 끊김, provider overloaded, 스트림 내 429 / 5xx 오류 — 호출자에게 토큰 하나도 전달 안 됨.",
    ),
    skips: tfNow(
      "llm.i215",
      "쿼터 소진(402 / insufficient_quota → 로테이션으로 구성 교체), 컨텍스트 초과(413 / context length → 압축), 400 / 401 / 403 / 404 / 422 확정적 거부 — 모두 재시도 안 함.",
    ),
    desc: tfNow("llm.i216", "같은 구성에서 같은 요청 재생. 아무것도 전달 안 됐으므로 모델 출력·도구 실행 중복 없음."),
    attemptsLabel: tfNow("llm.i203", "재시도 횟수"),
    defAttempts: 2,
    defInterval: tfNow("llm.i217", "0.5s→1s 지수(상한 4s)"),
    offHint: tfNow("llm.i218", "-1 = 끊긴 스트림을 외층 인텐트 재실행으로"),
  },
  breaker: {
    title: tfNow("llm.i219", "로테이션 서킷 브레이커"),
    where: tfNow("llm.i220", "이 프로젝트 · 프로세스급, 전역 하나"),
    trigger: tfNow(
      "llm.i221",
      "일시적 실패(429, 5xx, 네트워크 오류)가 연속으로 임계값 도달 시 차단; 잔액 부족(402), 키 무효(401 / 403), 모델 없음(404) 같은 확정적 실패는 첫 회에 차단.",
    ),
    skips: tfNow("llm.i222", "성공 한 번에 카운터 리셋 — 간헐적 오류로 서서히 차단되지 않음."),
    desc: tfNow("llm.i223", "차단 후 쿨다운 진입 — 기간 중 로테이션에서 건너뜀. 상태는 저장되어 재시작해도 유지."),
    attemptsLabel: tfNow("llm.i224", "연속 실패 몇 회에 차단"),
    defAttempts: 3,
    defInterval: tfNow("llm.i225", "1min→5min→30min 단계"),
    offHint: tfNow("llm.i226", "-1 = 일시적 실패는 차단 안 함(확정적 실패는 차단)"),
  },
  intent: {
    title: tfNow("llm.i227", "인텐트 재실행"),
    where: tfNow("llm.i220", "이 프로젝트 · 프로세스급, 전역 하나"),
    trigger: tfNow(
      "llm.i228",
      "하위 계층이 못 잡은 경우: worker가 model_error로 종료 — 내부 재시도 소진 또는 출력 전달 시작 후 끊김(그때는 재생이 위험해 전체를 다시).",
    ),
    skips: tfNow(
      "llm.i229",
      "쿼터 소진은 로테이션 구성 교체로 처리됐으므로 여기서 재실행 안 함; 일시 정지/종료/마무리 작업은 즉시 양보하고 백오프 시간을 쓰지 않음.",
    ),
    desc: tfNow("llm.i230", "인텐트 전체를 처음부터 다시 실행. 최외층이라 한 번의 재실행은 내부 계층 횟수를 다시 곱합니다."),
    attemptsLabel: tfNow("llm.i231", "재실행 횟수"),
    defAttempts: 2,
    defInterval: tfNow("llm.i232", "고정 3초"),
    offHint: tfNow("llm.i233", "-1 = 재실행 안 함, 인텐트는 blocked 판정"),
  },
} satisfies Record<string, LayerMeta>;

type LayerKey = keyof typeof RETRY_LAYERS;

/** 밀리초를 읽기 쉽게 바꾼 표현. 0의 개수를 세지 않도록 입력란 옆에 표시하는 데만 쓴다. */
function humanMs(ms: number) {
  if (!Number.isFinite(ms) || ms <= 0) return "";
  if (ms < 1000) return `${ms}ms`;
  if (ms < 60_000) return `${Number((ms / 1000).toFixed(2))}s`;
  return `${Number((ms / 60_000).toFixed(2))}min`;
}

/** 제어되는 숫자 입력: 빈 문자열 ↔ 0. 중간 상태("-", "1e")는 부모를 건드리지 않고 로컬에 그대로 둔다. */
function NumField({
  id,
  value,
  onChange,
  placeholder,
  min,
}: {
  id: string;
  value: number;
  onChange: (n: number) => void;
  placeholder: string;
  min: number;
}) {
  const [text, setText] = React.useState(value === 0 ? "" : String(value));
  // 부모가 값 전체를 바꾸면(정책을 읽어 옴, 설정 전환) 따라간다. 직접 입력할 때는 여기에 오지 않는다.
  // 그때의 value는 이미 로컬 텍스트를 parse한 결과와 같기 때문이다.
  React.useEffect(() => {
    const incoming = value === 0 ? "" : String(value);
    setText((cur) => (Number(cur || 0) === value ? cur : incoming));
  }, [value]);
  return (
    <Input
      id={id}
      type="number"
      min={min}
      className="w-28 shrink-0"
      value={text}
      placeholder={placeholder}
      onChange={(e) => {
        setText(e.target.value);
        const n = Number(e.target.value);
        onChange(e.target.value.trim() === "" || !Number.isFinite(n) ? 0 : Math.trunc(n));
      }}
    />
  );
}

/** 한 계층 재시도의 두 조절값. idPrefix는 같은 페이지에 여러 번 나올 때 label의 htmlFor를 지키는 데 쓴다. */
export function RetryRuleFields({
  layer,
  idPrefix,
  value,
  onChange,
  compact,
}: {
  layer: LayerKey;
  idPrefix: string;
  value: LLMRetryRule;
  onChange: (r: LLMRetryRule) => void;
  /** true = 설정 드로어용 간결한 버전: 펼침 설명을 생략하고 「어떤 오류가 이 계층에 오는지」 한 문장만 남긴다 */
  compact?: boolean;
}) {
  const meta = RETRY_LAYERS[layer];
  const human = humanMs(value.interval_ms);
  return (
    <div className={compact ? "grid gap-2" : "grid gap-3 rounded-lg border p-3"}>
      <div className="grid gap-0.5">
        <div className="flex flex-wrap items-baseline gap-2">
          <Label className="text-sm">{meta.title}</Label>
          <span className="text-muted-foreground text-xs">{meta.where}</span>
        </div>
        {/* 어떤 오류가 이 계층에 오는지 상태 코드까지 구체적으로 쓴다. 값을 넣었는데 효과가 없다면, 대개 오류가 애초에 이 계층에 해당하지 않는 것이다. */}
        <p className="text-muted-foreground text-xs">
          <span className="font-medium text-foreground">{tfNow("llm.i234", "트리거")}</span>：{meta.trigger}
        </p>
        {!compact && meta.skips && (
          <p className="text-muted-foreground text-xs">
            <span className="font-medium text-foreground">{tfNow("llm.i235", "이 계층 통과 안 함")}</span>：{meta.skips}
          </p>
        )}
        {!compact && <p className="text-muted-foreground text-xs">{meta.desc}</p>}
      </div>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
        <div className="flex items-center gap-2">
          <Label htmlFor={`${idPrefix}-${layer}-n`} className="text-muted-foreground text-xs">
            {meta.attemptsLabel}
          </Label>
          <NumField
            id={`${idPrefix}-${layer}-n`}
            min={-1}
            value={value.attempts}
            placeholder={tfNow("llm.i236", "기본 {defattempts}", { defattempts: meta.defAttempts })}
            onChange={(n) => onChange({ ...value, attempts: n })}
          />
        </div>
        <div className="flex items-center gap-2">
          <Label htmlFor={`${idPrefix}-${layer}-ms`} className="text-muted-foreground text-xs">
            {tfNow("llm.i372", "간격 ms")}
          </Label>
          <NumField
            id={`${idPrefix}-${layer}-ms`}
            min={0}
            value={value.interval_ms}
            placeholder={tfNow("llm.i237", "기본 백오프")}
            onChange={(n) => onChange({ ...value, interval_ms: n })}
          />
          <span className="text-muted-foreground text-xs">
            {human ? tfNow("llm.i238", "고정 {human}", { human: human }) : meta.defInterval}
          </span>
        </div>
      </div>
      {!compact && <p className="text-muted-foreground text-xs">{tfNow("llm.i373", "비워두면 기본값;")}{meta.offHint}。</p>}
    </div>
  );
}

/** 모델 설정 드로어의 세 계층 재정의(엔드포인트를 따르는 세 계층). */
export function ProfileRetryFields({
  value,
  onChange,
}: {
  value: LLMRetryOverride;
  onChange: (o: LLMRetryOverride) => void;
}) {
  return (
    <div className="grid gap-3 rounded-lg border p-3">
      <div className="grid gap-0.5">
        <Label className="text-sm">{tfNow("llm.i239", "재시도 재정의")}</Label>
        <p className="text-muted-foreground text-xs">
          {tfNow("llm.i374", "이 구성에만 적용되며 \"재시도 및 백오프\"의 전역 기본값을 재정의합니다. 각 상자를 비워 두십시오 = 글로벌 상황을 따르십시오. 횟수를 입력하세요. -1 = 이 레이어를 끄고 다시 시도하세요. 간격을 채우고 지수 백오프를 고정 간격으로 바꿉니다. 회로 차단기 및 인텐트 재실행은 프로세스 수준에 있으며 전역 페이지에서만 조정할 수 있습니다.")}
        </p>
      </div>
      {(["connect", "empty", "stream"] as const).map((k) => (
        <div key={k} className="border-t pt-3 first:border-t-0 first:pt-0">
          <RetryRuleFields
            compact
            layer={k}
            idPrefix="pf"
            value={value[k]}
            onChange={(r) => onChange({ ...value, [k]: r })}
          />
        </div>
      ))}
    </div>
  );
}

/** 「재시도 및 백오프」 tab: 다섯 계층의 전역 기본값. */
export function RetryPolicyPanel() {
  const [policy, setPolicy] = React.useState<LLMRetryPolicy>(ZERO_POLICY);
  const [loading, setLoading] = React.useState(true);
  const [saving, setSaving] = React.useState(false);

  const load = React.useCallback(async () => {
    setLoading(true);
    try {
      const p = await api.llmRetryPolicy();
      setPolicy({ ...ZERO_POLICY, ...p });
    } catch (e) {
      toast.error(tfNow("llm.i240", "재시도 정책 읽기 실패: {message}", { message: (e as Error).message }));
    } finally {
      setLoading(false);
    }
  }, []);

  React.useEffect(() => {
    void load();
  }, [load]);

  async function save() {
    if (saving) return;
    setSaving(true);
    try {
      // 백엔드는 범위를 벗어난 값을 구간 안으로 조정해 돌려주므로, 돌려받은 값으로 바로 갱신하여 보이는 그대로 저장되게 한다.
      const saved = await api.saveLLMRetryPolicy(policy);
      setPolicy({ ...ZERO_POLICY, ...saved });
      toast.success(tfNow("llm.i241", "저장됨, 즉시 적용(실행 중인 호출은 기존 파라미터 유지)"));
    } catch (e) {
      toast.error(tfNow("findings.i050", "저장 실패: {message}", { message: (e as Error).message }));
    } finally {
      setSaving(false);
    }
  }

  const set = (k: LayerKey) => (r: LLMRetryRule) => setPolicy((p) => ({ ...p, [k]: r }));

  if (loading) {
    return (
      <div className="flex items-center gap-2 rounded-lg border border-dashed p-10 text-muted-foreground text-sm">
        <Loader2Icon className="size-4 animate-spin" /> {tfNow("llm.i375", "재시도 정책 로딩 중…")}
      </div>
    );
  }

  return (
    <div className="grid gap-4">
      <div className="rounded-lg border bg-muted/30 p-3 text-muted-foreground text-xs leading-relaxed">
        {tfNow("llm.i376", "모델 호출이 실패하면 내부에서 외부로 순서대로 5개 계층의 재시도를 거칩니다.")}
        <span className="text-foreground">
          {" "}
          {tfNow("llm.i242", "연결 → 빈 응답 → 동일 provider 안전 창 → 로테이션 차단 → 인텐트 재실행")}
        </span>
        {tfNow("llm.i377", ". 내층이 소진되면 외층의 차례가 되므로 횟수는")}
        <span className="text-foreground">{tfNow("llm.i243", "곱하기")}</span>
        {tfNow("llm.i378", "——각 레이어가 가득 차면 한 번의 지터로 수십 개의 요청을 태울 수 있습니다. 모든 항목을 비워 두는 것이 현재 기본값이며, 이는 이 페이지가 없는 동작과 정확히 동일합니다. 처음 세 개의 레이어는 각 모델 구성에서 개별적으로 재정의될 수 있습니다.")}
      </div>

      <div className="grid gap-3 md:grid-cols-2 xl:grid-cols-3">
        {(Object.keys(RETRY_LAYERS) as LayerKey[]).map((k) => (
          <RetryRuleFields key={k} layer={k} idPrefix="gl" value={policy[k]} onChange={set(k)} />
        ))}
      </div>

      <div className="flex gap-2">
        <Button onClick={save} disabled={saving}>
          {saving ? <Loader2Icon className="animate-spin" /> : <SaveIcon />}
          {tfNow("common.save", "저장")}
        </Button>
        <Button variant="outline" onClick={() => setPolicy(ZERO_POLICY)} disabled={saving}>
          {tfNow("llm.i379", "모두 기본값 복원")}
        </Button>
      </div>
    </div>
  );
}
