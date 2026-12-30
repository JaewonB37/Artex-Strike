"use client";

import { PlusIcon, Trash2Icon } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { tfNow } from "@/lib/i18n/now";
import type { AssetInterceptKind, AssetInterceptRuleInput } from "@/lib/types";

// shadcn Select 대신 NativeSelect(네이티브 <select>)를 쓴다. 이 편집기는 Sheet 드로어 안에서 쓰이는데,
// shadcn Select의 드롭다운은 body로 portal되어 바깥 클릭이 드로어의 「바깥 클릭 시 닫기」를 잘못 일으킨다. 네이티브 드롭다운에는 이 문제가 없다.
export const ASSET_INTERCEPT_KIND_OPTIONS: {
  value: AssetInterceptKind;
  label: string;
  placeholder: string;
}[] = [
  { value: "exact_domain", label: tfNow("tasks.i134", "도메인(정확히)"), placeholder: "example.gov.cn" },
  { value: "exact_ip", label: tfNow("tasks.i135", "IP(정확히)"), placeholder: "203.0.113.10" },
  { value: "exact_url", label: tfNow("tasks.i136", "URL(정확히)"), placeholder: "https://example.com/login" },
  { value: "fuzzy_domain", label: tfNow("tasks.i137", "도메인(퍼지)"), placeholder: ".gov.cn" },
  { value: "fuzzy_ip", label: tfNow("tasks.i138", "IP(퍼지)"), placeholder: "203.0.113." },
  { value: "fuzzy_url", label: tfNow("tasks.i139", "URL(퍼지)"), placeholder: "/admin" },
  { value: "cidr", label: tfNow("tasks.i140", "CIDR 대역"), placeholder: "192.168.0.0/16" },
];

// AssetInterceptRulesEditor는 「차단/허용 규칙」의 제어되는 여러 행 편집 영역이다(차단 block/허용 allow +
// 유형 + 일치 내용 + 비고). 자체 영속화는 없으며, 언제 제출할지는 부모 컴포넌트가 정한다.
export function AssetInterceptRulesEditor({
  value,
  onChange,
}: {
  value: AssetInterceptRuleInput[];
  onChange: (v: AssetInterceptRuleInput[]) => void;
}) {
  function update(i: number, patch: Partial<AssetInterceptRuleInput>) {
    onChange(value.map((r, idx) => (idx === i ? { ...r, ...patch } : r)));
  }
  function remove(i: number) {
    onChange(value.filter((_, idx) => idx !== i));
  }
  function add() {
    onChange([...value, { action: "block", kind: "fuzzy_domain", pattern: "", note: "", enabled: true }]);
  }
  return (
    <div className="grid gap-2">
      {value.map((r, i) => {
        const ph = ASSET_INTERCEPT_KIND_OPTIONS.find((o) => o.value === r.kind)?.placeholder ?? "";
        return (
          // biome-ignore lint/suspicious/noArrayIndexKey: 행에 안정적인 id가 없어 인덱스로 제어하면 충분하다
          <div key={i} className="flex items-center gap-2">
            <NativeSelect
              size="sm"
              className="w-[84px] shrink-0"
              value={r.action}
              onChange={(e) => update(i, { action: e.target.value as "block" | "allow" })}
            >
              <NativeSelectOption value="block">{tfNow("status.audit.block", "차단")}</NativeSelectOption>
              <NativeSelectOption value="allow">{tfNow("tasks.i106", "허용")}</NativeSelectOption>
            </NativeSelect>
            <NativeSelect
              size="sm"
              className="w-[120px] shrink-0"
              value={r.kind}
              onChange={(e) => update(i, { kind: e.target.value as AssetInterceptKind })}
            >
              {ASSET_INTERCEPT_KIND_OPTIONS.map((o) => (
                <NativeSelectOption key={o.value} value={o.value}>
                  {o.label}
                </NativeSelectOption>
              ))}
            </NativeSelect>
            <Input
              className="flex-1"
              placeholder={ph}
              value={r.pattern}
              onChange={(e) => update(i, { pattern: e.target.value })}
            />
            <Input
              className="w-[120px] shrink-0"
              placeholder={tfNow("tasks.i141", "메모(선택)")}
              value={r.note}
              onChange={(e) => update(i, { note: e.target.value })}
            />
            <Button
              type="button"
              size="icon"
              variant="ghost"
              className="size-8 shrink-0 text-destructive hover:text-destructive"
              onClick={() => remove(i)}
            >
              <Trash2Icon className="size-4" />
            </Button>
          </div>
        );
      })}
      <Button type="button" size="sm" variant="outline" className="w-fit" onClick={add}>
        <PlusIcon className="size-4" /> {tfNow("assets.i098", "규칙 추가")}
      </Button>
    </div>
  );
}
