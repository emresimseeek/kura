import { describe, expect, it } from "vitest";
import type { JobStep, TeamNode } from "@/api/types";
import {
  agentFieldPermissions,
  buildTimelineSegments,
  buildTree,
  canReparent,
  computeMove,
  descendantIds,
  flattenTree,
  layoutTree,
  maxStepSeq,
  mergeSteps,
} from "./logic";

function makeNode(overrides: Partial<TeamNode> & { id: string; role: string }): TeamNode {
  return {
    project_id: "p1",
    team_of: "u1",
    agent_id: `a-${overrides.id}`,
    purpose: "",
    duty: "auto",
    effective_duty: "works",
    has_children: false,
    agent_name: overrides.role,
    owner_id: "u1",
    parent_id: null,
    position: 0,
    program: null,
    model: null,
    effort: null,
    instructions: null,
    created_at: 1,
    updated_at: 1,
    effective_program: "claude code",
    effective_model: "opus",
    effective_effort: "high",
    effective_instructions: "",
    has_setup: true,
    setup_enabled: true,
    has_runner: true,
    tokens_today: 0,
    ...overrides,
  };
}

function makeStep(overrides: Partial<JobStep> & { seq: number }): JobStep {
  return {
    job_id: "j1",
    attempt: 1,
    kind: "tool",
    title: `Step ${overrides.seq}`,
    body: "",
    at: 1_000 + overrides.seq * 5_000,
    ms: 2_000,
    ...overrides,
  };
}

describe("team tree logic", () => {
  const nodes: TeamNode[] = [
    makeNode({ id: "lead", role: "Lead", parent_id: null, position: 0 }),
    makeNode({ id: "eng", role: "Engineering", parent_id: "lead", position: 1 }),
    makeNode({ id: "des", role: "Designer", parent_id: "lead", position: 0 }),
    makeNode({ id: "fe", role: "Frontend", parent_id: "eng", position: 0 }),
    makeNode({ id: "be", role: "Backend", parent_id: "eng", position: 1 }),
  ];

  it("orders siblings by position and flattens DFS", () => {
    const tree = buildTree(nodes);
    expect(tree).toHaveLength(1);
    expect(tree[0]?.children.map((c) => c.node.id)).toEqual(["des", "eng"]);
    expect(flattenTree(nodes).map((item) => [item.node.id, item.depth])).toEqual([
      ["lead", 0],
      ["des", 1],
      ["eng", 1],
      ["fe", 2],
      ["be", 2],
    ]);
  });

  it("finds descendants and blocks cycles, self-parenting, and second roots", () => {
    expect([...descendantIds(nodes, "eng")].sort()).toEqual(["be", "fe"]);
    expect(canReparent(nodes, "eng", "eng")).toBe(false);
    expect(canReparent(nodes, "eng", "fe")).toBe(false);
    expect(canReparent(nodes, "lead", "be")).toBe(false);
    expect(canReparent(nodes, "des", null)).toBe(false);
    expect(canReparent(nodes, "lead", null)).toBe(true);
    expect(canReparent(nodes, "fe", "des")).toBe(true);
    expect(canReparent(nodes, "fe", "missing")).toBe(false);
  });

  it("computes validated move patches and ignores no-ops", () => {
    expect(computeMove(nodes, "eng", "fe")).toBeNull();
    expect(computeMove(nodes, "des", "lead", 0)).toBeNull();
    expect(computeMove(nodes, "fe", "des")).toEqual({ parent_id: "des", position: 0 });
    expect(computeMove(nodes, "fe", "lead")).toEqual({ parent_id: "lead", position: 2 });
  });

  it("lays out nodes without overlap and marks active edges", () => {
    const layout = layoutTree(nodes, new Set(["a-fe"]));
    expect(layout.nodes).toHaveLength(5);
    expect(layout.edges.find((e) => e.toId === "fe")?.active).toBe(true);
    expect(layout.edges.find((e) => e.toId === "be")?.active).toBe(false);
    expect(layout.width).toBeGreaterThan(248);
    expect(layout.height).toBeGreaterThan(72);
  });

  it("treats orphan nodes whose parent is missing as roots without looping", () => {
    const orphan = makeNode({ id: "x", role: "Orphan", parent_id: "gone" });
    expect(flattenTree([orphan]).map((i) => i.node.id)).toEqual(["x"]);
  });
});

describe("live step merge", () => {
  it("tracks max seq and returns -1 when empty", () => {
    expect(maxStepSeq([])).toBe(-1);
    expect(maxStepSeq([makeStep({ seq: 3 }), makeStep({ seq: 1 })])).toBe(3);
  });

  it("merges new steps sorted, skips identical duplicates, and updates changed steps", () => {
    const base = [makeStep({ seq: 0 }), makeStep({ seq: 2 })];
    const unchanged = mergeSteps(base, [makeStep({ seq: 2 })]);
    expect(unchanged).toBe(base);

    const merged = mergeSteps(base, [
      makeStep({ seq: 1 }),
      makeStep({ seq: 2, title: "Updated 2" }),
      makeStep({ seq: 3, kind: "error" }),
    ]);
    expect(merged.map((s) => s.seq)).toEqual([0, 1, 2, 3]);
    expect(merged[2]?.title).toBe("Updated 2");
    expect(merged[3]?.kind).toBe("error");
  });

  it("builds timeline segments with active and error tones", () => {
    const steps = [
      makeStep({ seq: 0, kind: "text", ms: 3_000 }),
      makeStep({ seq: 1, kind: "error", ms: 6_000 }),
      makeStep({ seq: 2, kind: "tool", ms: 9_000 }),
    ];
    const segs = buildTimelineSegments(
      steps,
      { state: "running", started_at: 1_000, ended_at: null },
      25_000,
    );
    expect(segs.map((s) => s.tone)).toEqual(["text", "error", "active"]);
  });
});

describe("agent field permissions", () => {
  it("grants owner full setup, overrides, pause and brain rights", () => {
    const perms = agentFieldPermissions({
      accountId: "u1",
      ownerId: "u1",
      projectAccess: "write",
      projectArchived: false,
    });
    expect(perms.canEditSetup).toBe(true);
    expect(perms.canEditOverrides).toBe(true);
    expect(perms.canEditBrain).toBe(true);
    expect(perms.canReadCommonBrain).toBe(true);
    expect(perms.canEditPlace).toBe(true);
    expect(perms.canRemove).toBe(true);
  });

  it("gives non-owner manager place, remove, override-read and project-brain-read only", () => {
    const perms = agentFieldPermissions({
      accountId: "u2",
      ownerId: "u1",
      projectAccess: "manage",
      projectArchived: false,
    });
    expect(perms.canEditPlace).toBe(false);
    expect(perms.canRemove).toBe(true);
    expect(perms.canReadOverrides).toBe(false);
    expect(perms.canReadProjectBrain).toBe(true);
    expect(perms.canReadCommonBrain).toBe(false);
    expect(perms.canEditSetup).toBe(false);
    expect(perms.canReadSetup).toBe(false);
    expect(perms.canEditOverrides).toBe(false);
    expect(perms.canEditBrain).toBe(false);
    expect(perms.canPause).toBe(false);
  });

  it("locks mutations when the project is archived", () => {
    const perms = agentFieldPermissions({
      accountId: "u1",
      ownerId: "u1",
      projectAccess: "manage",
      projectArchived: true,
    });
    expect(perms.canEditPlace).toBe(false);
    expect(perms.canEditOverrides).toBe(false);
    expect(perms.canEditSetup).toBe(false);
    expect(perms.canEditBrain).toBe(false);
    expect(perms.canRemove).toBe(false);
    expect(perms.canPause).toBe(true);
  });

  it("keeps writer who does not own the agent strictly read-only", () => {
    const perms = agentFieldPermissions({
      accountId: "u3",
      ownerId: "u1",
      projectAccess: "write",
      projectArchived: false,
    });
    expect(perms.canReadSetup).toBe(false);
    expect(perms.canReadOverrides).toBe(false);
    expect(perms.canReadProjectBrain).toBe(false);
    expect(perms.canReadCommonBrain).toBe(false);
    expect(perms.canEditPlace).toBe(false);
  });
});
