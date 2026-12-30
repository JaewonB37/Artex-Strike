// terminal-notice 파서 테스트: node --experimental-strip-types --test src/lib/*.test.mjs
// 한국어 예시는 agent/terminalreason.go 의 출력 형식과 같아야 한다.
import { looksLikeTerminalNotice, parseTerminalNotice } from "./terminal-notice.ts";
import { strict as assert } from "node:assert";
import test from "node:test";

const interrupted = {
  ko: "(실행 중단: 사용자가 작업을 일시 중지함; 멈춘 곳: 도구 실행 단계, 실행 시간 3턴 / 12.5s, 미완료)\n\n- **종료 상태**: `aborted_tools` - 취소됨\n- **중단 원인** (`paused_by_user`): 사용자가 일시 중지\n- **하위 오류**: `context canceled`\n- **실행됨**: 모델 턴 3회\n- **이번 실행 소요 시간**: 12.5s\n- **누적 token**: 입력 10 / 출력 20 / 캐시 읽기 30 / 캐시 쓰기 40\n- **중단 시 실행 중이던 도구**: `Bash`(8s 동안 실행, **결과 미반환**)\n\n  ```json\n  {\"command\":\"id\"}\n  ```\n",
  zh: "（运行被中断：用户暂停了任务；停在工具执行阶段，已运行 3 轮 / 12.5s，未完成）\n\n- **终态**: `aborted_tools` - 已取消\n- **中断原因** (`paused_by_user`): 用户暂停\n- **底层错误**: `context canceled`\n- **已执行**: 3 轮\n- **本次运行耗时**: 12.5s\n- **累计 token**: 输入 10 / 输出 20 / 缓存读 30 / 缓存写 40\n- **中断时正在执行的工具**: `Bash`（已运行 8s，**未返回结果**）\n\n  ```json\n  {\"command\":\"id\"}\n  ```\n",
};

for (const [lang, text] of Object.entries(interrupted)) {
  test(`중단 안내를 해석한다 (${lang})`, () => {
    assert.ok(looksLikeTerminalNotice(text));
    const n = parseTerminalNotice(text);
    assert.equal(n.kind, "interrupted");
    assert.equal(n.stage, "tools");
    assert.equal(n.turns, 3);
    assert.equal(n.duration, "12.5s");
    assert.equal(n.abortCode, "paused_by_user");
    assert.equal(n.terminalState, "aborted_tools");
    assert.equal(n.errorText, "context canceled");
    assert.deepEqual(n.tokens, { input: 10, output: 20, cacheRead: 30, cacheWrite: 40 });
    assert.deepEqual(n.toolInFlight, { name: "Bash", duration: "8s", returned: false, input: '{"command":"id"}' });
  });
}

test("예산 상한과 요약 없음 안내를 해석한다", () => {
  const budget = "(실행 예산 상한(max_turns) 도달, 마무리하며 사실을 기록함, 실행 시간 40턴 / 5m0s; 이번에는 텍스트 요약 없음)\n\n- **중단 전 마지막 도구**: `Read`(정상 반환됨)\n";
  assert.ok(looksLikeTerminalNotice(budget));
  const b = parseTerminalNotice(budget);
  assert.equal(b.kind, "budget");
  assert.equal(b.terminalState, "max_turns");
  assert.equal(b.turns, 40);
  assert.equal(b.duration, "5m0s");
  assert.equal(b.lastTool.returned, true);

  const none = "(텍스트 요약 없음, 종료 상태 completed：모델이 정상 종료했습니다）\n\n- **도구 호출**: 이번 실행은 도구 호출 없이 끝났습니다\n";
  assert.ok(looksLikeTerminalNotice(none));
  const s = parseTerminalNotice(none);
  assert.equal(s.kind, "no-summary");
  assert.equal(s.terminalState, "completed");
  assert.equal(s.noToolCalls, true);
});

test("일반 텍스트는 종료 안내로 보지 않는다", () => {
  assert.equal(looksLikeTerminalNotice("실행 중단 없이 끝났습니다"), false);
});
