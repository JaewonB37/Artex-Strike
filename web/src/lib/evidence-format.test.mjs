// evidence-format 순수 함수 테스트(issue #142): 증거를 펼치면 읽기 쉽고 완전해야 한다.

import { formatJsonForDisplay, parseEvidence, unescapeJsonNewlines } from "./evidence-format.ts";
import { strict as assert } from "node:assert";
import test from "node:test";

test("parseEvidence 소절, JSON, 코드 블록, 목록을 인식", () => {
  const blocks = parseEvidence(
    [
      "# 재현",
      "curl -s http://target/",
      '{"ok":true,"detail":"a long enough json line for detection"}',
      "```",
      "GET / HTTP/1.1",
      "```",
      "- 첫 번째",
    ].join("\n"),
  );
  assert.deepEqual(
    blocks.map((b) => b.kind),
    ["title", "text", "json", "code", "list"],
  );
});

test("formatJsonForDisplay 문자열 안의 이스케이프된 줄바꿈을 펼침", () => {
  const raw = JSON.stringify({
    by: "work#2",
    poc: "line one\nline two\nline three",
  });
  const out = formatJsonForDisplay(raw);
  assert.ok(out.includes("line one\n"));
  assert.ok(out.includes("line two\n"));
  assert.ok(!out.includes("\\n"));
});

test("unescapeJsonNewlines 이스케이프된 역슬래시와 따옴표를 유지", () => {
  const raw = '{"path":"C:\\\\tmp\\\\x","quote":"he said \\"hi\\"","multi":"a\\nb"}';
  const out = unescapeJsonNewlines(raw);
  assert.ok(out.includes("C:\\\\tmp\\\\x"));
  assert.ok(out.includes('he said \\"hi\\"'));
  assert.ok(out.includes("a\n"));
  assert.ok(!out.includes("a\\nb"));
});

test("formatJsonForDisplay 잘못된 JSON을 그대로 반환", () => {
  const raw = "not a json value";
  assert.equal(formatJsonForDisplay(raw), raw);
});

test("formatJsonForDisplay 아주 긴 문자열을 자르지 않음", () => {
  const payload = "A".repeat(20_000);
  const out = formatJsonForDisplay(JSON.stringify({ poc: payload }));
  assert.ok(out.includes(payload));
});
