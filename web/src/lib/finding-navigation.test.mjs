// finding-navigation 순수 함수 테스트(issue #115): 작업 안의 발견 항목/재테스트에서 취약점 상세로 들어간 뒤
// 뒤로 버튼은 전역 발견 항목 목록이 아니라 작업의 해당 tab으로 돌아가야 한다.
import { strict as assert } from "node:assert";
import test from "node:test";

import { findingBackTarget, findingDetailHref } from "./finding-navigation.ts";

test("전역 발견 항목 목록 진입은 작업 컨텍스트를 싣지 않음", () => {
  assert.equal(findingDetailHref("42"), "/function/findings/detail?id=42");
});

test("작업 발견 항목 진입은 context_task와 출처 tab을 실음", () => {
  assert.equal(
    findingDetailHref("42", "7", "findings"),
    "/function/findings/detail?id=42&context_task=7&context_tab=findings",
  );
});

test("작업 재테스트 진입은 context_task와 출처 tab을 실음", () => {
  assert.equal(
    findingDetailHref("42", "7", "retests"),
    "/function/findings/detail?id=42&context_task=7&context_tab=retests",
  );
});

test("돌아갈 대상: 작업 발견 항목", () => {
  assert.deepEqual(findingBackTarget("7", "findings"), {
    href: "/function/tasks/detail?id=7&tab=findings",
    label: "작업 발견으로 돌아가기",
  });
});

test("돌아갈 대상: 작업 재테스트", () => {
  assert.deepEqual(findingBackTarget("7", "retests"), {
    href: "/function/tasks/detail?id=7&tab=retests",
    label: "작업 재테스트로 돌아가기",
  });
});

test("돌아갈 대상: 모르는 출처 tab은 작업 발견 항목으로 폴백", () => {
  assert.deepEqual(findingBackTarget("7", "unknown"), {
    href: "/function/tasks/detail?id=7&tab=findings",
    label: "작업 발견으로 돌아가기",
  });
});

test("돌아갈 대상: 작업 컨텍스트가 없으면 전역 발견 항목 목록", () => {
  assert.deepEqual(findingBackTarget("", "retests"), {
    href: "/function/findings",
    label: "발견 목록으로 돌아가기",
  });
  assert.deepEqual(findingBackTarget(undefined, undefined), {
    href: "/function/findings",
    label: "발견 목록으로 돌아가기",
  });
});
