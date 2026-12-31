/**
 * 냉각과 지터가 있는 페이지 전체 다시 로드.
 *
 * 배포가 바뀌면 모든 옛 탭이 동시에 세대 불일치를 발견한다. 냉각이 없으면 다시 로드가 한꺼번에 몰리고, 지터가
 * 없으면 같은 밀리초에 함께 새 프로세스로 몰려간다.
 *
 * 이 모듈은 일부러 다른 모듈을 import하지 않는다. `npm test`는 node로 .ts를 직접 실행하는데, Node의 ESM
 * 해석은 명시적 확장자를 요구하지만 프로젝트의 관례는 확장자를 생략하는 것이다(webpack/tsc 해석). 의존성을
 * 0으로 유지하면 양쪽에서 모두 쓸 수 있다.
 */

/** 같은 탭에서 두 번의 자동 다시 로드 사이의 최소 간격. */
export const RELOAD_COOLDOWN_MS = 30_000;

const STORAGE_KEY = "artex-strike:last-reload-at";

/** 이번 페이지 수명 안에서 이미 다시 로드를 한 번 예약했다. */
let scheduled = false;

/**
 * 마지막으로 다시 로드한 시각. **null은 저장소를 사용할 수 없음을 뜻한다**.
 *
 * 저장소를 쓸 수 없으면 로드를 넘나드는 냉각이 없다. `location.reload()`는 모듈 상태를 초기화하므로, 그래도 자동으로 다시 로드하면
 * "로드할 때마다 재현되는" 실패(예: 온디맨드 chunk가 매번 404)가 무한 다시 로드로 이어져 사용자는
 * 배너조차 제대로 볼 수 없다. 이런 경우에는 모두 "안내만 하고 사용자가 누르는" 방식으로 낮춘다.
 */
function readLastReloadAt(): number | null {
  try {
    const raw = window.sessionStorage.getItem(STORAGE_KEY);
    const n = raw ? Number(raw) : 0;
    return Number.isFinite(n) ? n : 0;
  } catch {
    return null;
  }
}

function writeLastReloadAt(at: number): void {
  try {
    window.sessionStorage.setItem(STORAGE_KEY, String(at));
  } catch {
    // 기록에 실패해도 이번 다시 로드에는 영향이 없다. scheduled가 이미 설정되어 이 페이지는 두 번째를 예약하지 않는다.
  }
}

/**
 * 자동으로 한 번 다시 로드한다. 냉각 중이거나, 이미 예약했거나, 저장소를 쓸 수 없으면 false를 반환한다(호출자는 안내만 하는 방식으로 낮춰야 함).
 */
export function reloadOnce(): boolean {
  if (typeof window === "undefined") return false;
  if (scheduled) return false;
  const last = readLastReloadAt();
  if (last === null) return false;
  if (last > 0 && Date.now() - last < RELOAD_COOLDOWN_MS) return false;
  scheduled = true;
  writeLastReloadAt(Date.now());
  const jitter = Math.floor(Math.random() * 2000);
  window.setTimeout(() => window.location.reload(), jitter);
  return true;
}

/** 사용자가 "다시 로드"를 직접 누름: 냉각 제한을 받지 않고 무조건 실행한다. */
export function reloadNow(): void {
  if (typeof window === "undefined") return;
  window.location.reload();
}

/** 테스트용: 모듈 상태를 초기화한다. */
export function resetReloadGuardForTest(): void {
  scheduled = false;
}
