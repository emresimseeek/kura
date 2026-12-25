import { describe, expect, it } from "vitest";
import type { JobStep } from "@/api/types";
import { setLocale, t } from "@/i18n";
import { buildTimelineSegments } from "./logic";
import {
  extractFirstJsonValue,
  foldPrepRows,
  formatEffortLabel,
  formatToolCall,
  formatToolCallActive,
  pairSteps,
  parseJsonValue,
} from "./run-steps";

function makeStep(overrides: Partial<JobStep> & { seq: number }): JobStep {
  return {
    job_id: "j1",
    attempt: 1,
    kind: "tool",
    title: "",
    body: "",
    at: 1_000 + overrides.seq * 1_000,
    ms: 0,
    ...overrides,
  };
}

describe("pairSteps", () => {
  it("pairs sequential and overlapping calls with different titles", () => {
    const steps: JobStep[] = [
      makeStep({ seq: 1, kind: "tool", title: "Read: a.ts", body: `{"path":"a.ts"}` }),
      makeStep({ seq: 2, kind: "tool", title: "Read: b.ts", body: `{"path":"b.ts"}` }),
      makeStep({ seq: 3, kind: "result", title: "Read: b.ts", body: "contents b", ms: 400 }),
      makeStep({ seq: 4, kind: "result", title: "Read: a.ts", body: "contents a", ms: 900 }),
    ];
    const { rows, seqToRowSeq } = pairSteps(steps);
    expect(rows).toHaveLength(2);
    expect(rows[0]?.seq).toBe(1);
    expect(rows[0]?.result?.seq).toBe(4);
    expect(rows[0]?.ms).toBe(900);
    expect(rows[1]?.seq).toBe(2);
    expect(rows[1]?.result?.seq).toBe(3);
    expect(rows[1]?.ms).toBe(400);
    expect(seqToRowSeq.get(4)).toBe(1);
    expect(seqToRowSeq.get(3)).toBe(2);
  });

  it("keeps overlapping calls with identical titles unpaired, then pairs later clean call", () => {
    const steps: JobStep[] = [
      makeStep({ seq: 1, kind: "tool", title: "mcp__kura__get_task", body: `{"task_id":"KUR-1"}` }),
      makeStep({ seq: 2, kind: "tool", title: "mcp__kura__get_task", body: `{"task_id":"KUR-2"}` }),
      makeStep({ seq: 3, kind: "result", title: "mcp__kura__get_task", body: "res A", ms: 100 }),
      makeStep({ seq: 4, kind: "result", title: "mcp__kura__get_task", body: "res B", ms: 200 }),
      makeStep({ seq: 5, kind: "tool", title: "mcp__kura__get_task", body: `{"task_id":"KUR-3"}` }),
      makeStep({ seq: 6, kind: "result", title: "mcp__kura__get_task", body: "res C", ms: 300 }),
    ];
    const { rows, seqToRowSeq } = pairSteps(steps);
    expect(rows).toHaveLength(5);
    expect(rows[0]?.result).toBeUndefined();
    expect(rows[1]?.result).toBeUndefined();
    expect(rows[2]?.step.seq).toBe(3);
    expect(rows[3]?.step.seq).toBe(4);
    expect(rows[4]?.step.seq).toBe(5);
    expect(rows[4]?.result?.seq).toBe(6);
    expect(rows[4]?.ms).toBe(300);
    expect(seqToRowSeq.get(3)).toBe(3);
    expect(seqToRowSeq.get(6)).toBe(5);
  });

  it("marks failed tool result recorded as error on its paired call row", () => {
    const steps: JobStep[] = [
      makeStep({ seq: 1, kind: "tool", title: "Edit: a.ts", body: `{"path":"a.ts"}` }),
      makeStep({ seq: 2, kind: "error", title: "Edit: a.ts", body: "permission denied", ms: 50 }),
    ];
    const { rows } = pairSteps(steps);
    expect(rows).toHaveLength(1);
    expect(rows[0]?.failed).toBe(true);
    expect(rows[0]?.result?.body).toBe("permission denied");
    expect(rows[0]?.ms).toBe(50);
  });
});

describe("formatToolCall", () => {
  it("formats Kura tools in English and Turkish", () => {
    setLocale("en");
    expect(
      formatToolCall("mcp__kura__create_task_comment", `{"task_id":"KUR-145","body":"Done"}`, t)
        .label,
    ).toBe("Commented on KUR-145");
    expect(formatToolCall("mcp__kura__get_task", `{"task_id":"KUR-145"}`, t).label).toBe(
      "Read KUR-145",
    );
    expect(formatToolCall("kura: search", `{"kind":"page","query":"deploy"}`, t).label).toBe(
      "Searched the wiki: deploy",
    );
    expect(formatToolCall("mcp__kura__get_task", "", t).label).toBe("Read");

    setLocale("tr");
    expect(
      formatToolCall("mcp__kura__create_task_comment", `{"task_id":"KUR-145","body":"Done"}`, t)
        .label,
    ).toBe("Yorum yaptı: KUR-145");
    expect(formatToolCall("mcp__kura__get_task", "", t).label).toBe("Okudu");
    setLocale("en");
  });

  it("strips mcp__server__ prefix for unknown tools and falls back for old steps", () => {
    expect(
      formatToolCall("mcp__context7__query-docs", `{"query":"radix sheet overlay"}`, t).label,
    ).toBe("query-docs radix sheet overlay");
    expect(
      formatToolCall("ToolSearch", `{"query":"select:mcp__kura__create_task_comment"}`, t).label,
    ).toBe("ToolSearch select:mcp__kura__create_task_comment");
    expect(formatToolCall("Read: src/main.ts", "", t)).toEqual({
      verb: "Read",
      target: "src/main.ts",
      label: "Read src/main.ts",
    });
  });

  it("extracts useful values from truncated JSON and formats effort labels", () => {
    const truncated = `{"task_id":"KUR-145","body":"very long text...`;
    expect(parseJsonValue(truncated)).toBeUndefined();
    expect(extractFirstJsonValue(truncated)).toBe("KUR-145");
    setLocale("en");
    expect(formatEffortLabel("xhigh", t)).toBe("Extra high");
  });

  it("records raw seqs on compacted timeline segments", () => {
    const steps = Array.from({ length: 60 }, (_, idx) => makeStep({ seq: idx + 1, ms: 2_000 }));
    const segments = buildTimelineSegments(
      steps,
      { state: "done", started_at: 1_000, ended_at: 120_000 },
      120_000,
    );
    expect(segments.length).toBe(48);
    expect(segments.flatMap((s) => s.seqs)).toHaveLength(60);
  });

  it("formats present-form tool actions for live talk lines in English and Turkish", () => {
    setLocale("en");
    expect(formatToolCallActive("mcp__kura__get_task", `{"task_id":"KUR-145"}`, t)).toBe(
      "Reading KUR-145",
    );
    expect(formatToolCallActive("Bash: go test", `{"command":"go test ./..."}`, t)).toBe(
      "Running go test ./...",
    );
    expect(formatToolCallActive("ToolSearch", `{"query":"kura"}`, t)).toBe("Preparing tools");

    setLocale("tr");
    expect(formatToolCallActive("mcp__kura__get_task", `{"task_id":"KUR-145"}`, t)).toBe(
      "Okuyor: KUR-145",
    );
    expect(formatToolCallActive("ToolSearch", `{"query":"kura"}`, t)).toBe("Tool hazırlıyor");
    setLocale("en");
  });

  it("folds consecutive preparation tool rows without hiding failed ones", () => {
    const steps: JobStep[] = [
      makeStep({ seq: 1, kind: "tool", title: "ToolSearch" }),
      makeStep({ seq: 2, kind: "result", title: "ToolSearch", ms: 100 }),
      makeStep({ seq: 3, kind: "tool", title: "mcp__kura__whoami" }),
      makeStep({ seq: 4, kind: "result", title: "mcp__kura__whoami", ms: 150 }),
      makeStep({ seq: 5, kind: "tool", title: "mcp__kura__get_task", body: `{"task_id":"KUR-1"}` }),
      makeStep({ seq: 6, kind: "tool", title: "ToolSearch" }),
      makeStep({ seq: 7, kind: "error", title: "ToolSearch", body: "failed", ms: 50 }),
    ];
    const entries = foldPrepRows(pairSteps(steps).rows);
    expect(entries).toHaveLength(3);
    expect(entries[0]?.kind).toBe("prep");
    if (entries[0]?.kind === "prep") {
      expect(entries[0].rows).toHaveLength(2);
      expect(entries[0].ms).toBe(250);
    }
    expect(entries[1]?.kind).toBe("row");
    expect(entries[2]?.kind).toBe("row");
  });
});
