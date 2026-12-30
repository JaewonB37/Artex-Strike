// EvidenceView의 순수 표시 계층 파싱: agent가 쓴 evidence는 자유 텍스트이며, 흔히
// curl 명령 + '# ' 소절 주석 + JSON 응답이 섞여 있다. 여기서는 블록 나누기와 서식만 처리하고 데이터는 바꾸지 않는다.
export type EvidenceBlock = { kind: "title" | "json" | "code" | "list" | "text"; text: string };

export function parseEvidence(text: string): EvidenceBlock[] {
  const lines = text.replace(/\r\n/g, "\n").split("\n");
  const blocks: EvidenceBlock[] = [];
  let buf: string[] = [];
  let inFence = false;

  const flushText = () => {
    if (buf.length) {
      blocks.push({ kind: "text", text: buf.join("\n") });
      buf = [];
    }
  };

  for (const ln of lines) {
    const trimmed = ln.trim();
    if (trimmed.startsWith("```")) {
      flushText();
      inFence = !inFence;
      continue;
    }
    if (inFence) {
      blocks.push({ kind: "code", text: ln });
      continue;
    }
    // JSON 행({ 또는 [로 시작하고 parse 가능 → 독립된 정리 블록. 여러 행에 걸친 JSON은 parse 실패 시 원문 그대로 폴백)
    if ((trimmed.startsWith("{") || trimmed.startsWith("[")) && trimmed.length > 40) {
      flushText();
      blocks.push({ kind: "json", text: trimmed });
      continue;
    }
    if (/^#{1,4}\s/.test(trimmed)) {
      flushText();
      blocks.push({ kind: "title", text: trimmed.replace(/^#+\s*/, "") });
      continue;
    }
    if (/^[-*]\s/.test(trimmed)) {
      flushText();
      blocks.push({ kind: "list", text: trimmed.replace(/^[-*]\s*/, "") });
      continue;
    }
    if (trimmed === "") {
      flushText();
      continue;
    }
    buf.push(ln);
  }
  flushText();
  return blocks;
}

// JSON 텍스트 문자열 값 안의 이스케이프된 줄바꿈(\n)을 실제 줄바꿈으로 되돌려, 긴 PoC / 패킷 요약이
// 가로로 스크롤되는 긴 한 줄에 몰리지 않게 한다. 이스케이프된 백슬래시(\\n)와 다른 이스케이프 시퀀스는 그대로 둔다.
export function unescapeJsonNewlines(text: string): string {
  let out = "";
  let inString = false;
  let indent = "";
  let atLineStart = true;

  for (let i = 0; i < text.length; i++) {
    const ch = text[i];

    if (atLineStart && (ch === " " || ch === "\t")) {
      indent += ch;
      out += ch;
      continue;
    }
    if (ch === "\n") {
      out += ch;
      atLineStart = true;
      indent = "";
      continue;
    }
    atLineStart = false;

    if (inString && ch === "\\") {
      const next = text[i + 1] ?? "";
      if (next === "n") {
        out += `\n${indent}  `;
        i++;
        continue;
      }
      // 나머지 이스케이프(\\, \", \uXXXX 등)는 JSON 의미를 깨지 않도록 그대로 둔다.
      out += ch + next;
      i++;
      continue;
    }
    if (ch === '"') inString = !inString;
    out += ch;
  }
  return out;
}

// formatJsonForDisplay는 먼저 정리한 뒤 이스케이프된 줄바꿈을 펼친다. 올바른 JSON이 아니면 그대로 반환하여
// 상위의 텍스트/코드 블록 배치 처리에 맡긴다.
export function formatJsonForDisplay(raw: string): string {
  try {
    return unescapeJsonNewlines(JSON.stringify(JSON.parse(raw), null, 2));
  } catch {
    return raw;
  }
}
