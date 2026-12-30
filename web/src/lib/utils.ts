import { type ClassValue, clsx } from "clsx";
import { twMerge } from "tailwind-merge";

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs));
}

// 드로어/대화 상자(Sheet/Dialog)의 onInteractOutside 닫기 판정 보조.
//
// 배경: 드로어 안의 Radix 팝업(Select 드롭다운, DropdownMenu, Popover 등)은 드로어 밖으로
// portal된다. 팝업이 열린 채로 닫으려고 오버레이/드로어 밖을 누르면, 그 pointerdown 하나를 Select와 Sheet 두
// DismissableLayer가 함께 처리한다. Select가 먼저 닫히고 이것이 discrete 이벤트라 React가 동기적으로 flush하므로
// Sheet의 핸들러 차례에는 팝업의 data-state가 이미 closed로 바뀌어 있다. "그 순간" 팝업이 열려 있는지 검사하는 것은
// 본질적으로 믿을 수 없다(실측으로 확인).
//
// 올바른 방법: Radix의 pointerdown 리스너는 버블 단계에 있다. 우리는 (그보다 이른) capture 단계에서 먼저
// "지금 열려 있는 팝업이 있는지"를 기록하고, onInteractOutside가 그 기록값을 읽어 닫기를 허용할지 정한다.
function isRadixOverlayOpenNow(): boolean {
  if (typeof document === "undefined") return false;
  return !!document.querySelector(
    [
      "[data-slot='select-trigger'][data-state='open']",
      "[data-slot='select-content'][data-state='open']",
      "[role='listbox'][data-state='open']",
      "[data-radix-popper-content-wrapper]",
      "[aria-expanded='true'][data-state='open']",
    ].join(","),
  );
}

let overlayOpenAtLastPointerDown = false;
if (typeof document !== "undefined") {
  document.addEventListener(
    "pointerdown",
    () => {
      overlayOpenAtLastPointerDown = isRadixOverlayOpenNow();
    },
    true, // capture: Radix의 버블 단계 pointerdown 핸들러보다 먼저 기록한다
  );
}

// radixOverlayWasOpenAtPointerDown은 "가장 최근 pointerdown 때 열려 있던 Radix 팝업이 있었는지"를
// 반환한다. 드로어/대화 상자는 이에 따라, 팝업이 열린 채 오버레이를 누르면 → 팝업만 닫고 자신은 닫지 않는다.
export function radixOverlayWasOpenAtPointerDown(): boolean {
  return overlayOpenAtLastPointerDown;
}

// copyText는 텍스트를 클립보드에 쓰고 성공 여부를 반환한다.
// 배경: navigator.clipboard는 보안 컨텍스트(HTTPS / localhost)에서만 쓸 수 있다. IP + HTTP로
// 접근하면 undefined이므로 이때는 execCommand("copy")로 내려간다.
export async function copyText(text: string): Promise<boolean> {
  if (navigator.clipboard && window.isSecureContext) {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch {
      // 계속해서 대체 방식으로 진행
    }
  }
  try {
    const textarea = document.createElement("textarea");
    textarea.value = text;
    textarea.style.position = "fixed";
    textarea.style.left = "-9999px";
    textarea.style.top = "0";
    document.body.appendChild(textarea);
    textarea.focus();
    textarea.select();
    const ok = document.execCommand("copy");
    document.body.removeChild(textarea);
    return ok;
  } catch {
    return false;
  }
}

export const getInitials = (str: string): string => {
  if (typeof str !== "string" || !str.trim()) return "?";

  return (
    str
      .trim()
      .split(/\s+/)
      .filter(Boolean)
      .map((word) => word[0])
      .join("")
      .toUpperCase() || "?"
  );
};

export function formatCurrency(
  amount: number,
  opts?: {
    currency?: string;
    locale?: string;
    minimumFractionDigits?: number;
    maximumFractionDigits?: number;
    noDecimals?: boolean;
  },
) {
  const { currency = "USD", locale = "en-US", minimumFractionDigits, maximumFractionDigits, noDecimals } = opts ?? {};

  const formatOptions: Intl.NumberFormatOptions = {
    style: "currency",
    currency,
    minimumFractionDigits: noDecimals ? 0 : minimumFractionDigits,
    maximumFractionDigits: noDecimals ? 0 : maximumFractionDigits,
  };

  return new Intl.NumberFormat(locale, formatOptions).format(amount);
}
