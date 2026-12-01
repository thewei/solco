/**
 * [INPUT]: segments timeline grouper from src/turn
 * [OUTPUT]: pins that thinking folds never swallow tool calls and each phase stays in order
 * [POS]: Cross-platform Chat page turn segmentation regression
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */
import { describe, expect, test } from "bun:test";
import type { ChatStep } from "../src/mygo";
import { segments } from "../src/turn";

describe("turn segments", () => {
  test("keeps thinking and tool calls separate in chronological order", () => {
    const steps: ChatStep[] = [
      { kind: "thinking", text: "Plan step 1" },
      { kind: "tool", toolName: "Read", toolInput: "a.go", toolDone: true },
      { kind: "tool", toolName: "Shell", toolInput: "go test ./...", toolDone: true },
      { kind: "thinking", text: "Plan step 2" },
      { kind: "tool", toolName: "Edit", toolInput: "b.go", toolDone: true },
      { kind: "narration", text: "Done." },
    ];
    const segs = segments(steps, new Map());
    expect(segs.map((s) => s.kind)).toEqual(["thinking", "tools", "thinking", "tools", "text"]);
    expect(segs[0].kind === "thinking" ? segs[0].items.length : 0).toBe(1);
    expect(segs[1].kind === "tools" ? segs[1].items.map((t) => t.toolName) : []).toEqual(["Read", "Shell"]);
    expect(segs[2].kind === "thinking" ? segs[2].items.length : 0).toBe(1);
    expect(segs[3].kind === "tools" ? segs[3].items.map((t) => t.toolName) : []).toEqual(["Edit"]);
  });
});
