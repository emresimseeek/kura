import { describe, expect, it } from "vitest";
import type { AgentSetup, Runner, TeamNode } from "@/api/types";
import {
  defaultEffortLevels,
  getDefaultModel,
  getModelEfforts,
  getModelListEmptyReason,
  resolveInitialEnabled,
  shouldPreselectRunner,
} from "./model-picker";
import { deriveAgentStatus } from "./status";

function makeNode(overrides: Partial<TeamNode> = {}): TeamNode {
  return {
    id: "n1",
    project_id: "p1",
    team_of: "u1",
    role: "Lead",
    purpose: "",
    duty: "auto",
    effective_duty: "works",
    has_children: false,
    agent_id: "a1",
    agent_name: "Lead",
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
    effective_model: "",
    effective_effort: "high",
    effective_instructions: "",
    has_setup: false,
    has_runner: false,
    tokens_today: 0,
    setup_enabled: false,
    ...overrides,
  };
}

function makeRunner(overrides: Partial<Runner> = {}): Runner {
  return {
    id: "r1",
    name: "Box",
    version: "2.1.1",
    restart_due: false,
    platform: "linux/amd64",
    programs: {},
    max_jobs: 2,
    build_places: 1,
    build_ready: false,
    browser_ready: false,
    paused_at: null,
    quiet_hours: { enabled: false },
    in_quiet_hours: false,
    disk_used_bytes: 0,
    disk_low: false,
    disk: {
      disk_limit_gb: null,
      worktree_days: null,
      build_disk_limit_gb: null,
      build_copy_hours: null,
      min_free_gb: null,
      defaults: {
        disk_limit_gb: 20,
        worktree_days: 3,
        build_disk_limit_gb: 15,
        build_copy_hours: 24,
        min_free_gb: 5,
      },
    },
    unpushed_worktrees: [],
    memory_bytes: 0,
    created_at: 1,
    last_seen_at: 1,
    online: true,
    state: "online",
    running_jobs: 0,
    ...overrides,
  };
}

describe("first save setup defaults and status", () => {
  it("enables the first save and keeps existing disabled setups disabled", () => {
    expect(resolveInitialEnabled(false, false, undefined)).toBe(true);
    expect(resolveInitialEnabled(false, false, null)).toBe(true);
    expect(resolveInitialEnabled(true, false, undefined)).toBe(false);
    expect(resolveInitialEnabled(true, false, { enabled: false })).toBe(false);
    expect(resolveInitialEnabled(true, true, { enabled: true })).toBe(true);
  });

  it("preselects the only runner only when no setup exists yet", () => {
    const one = [makeRunner({ id: "r1" })];
    const two = [makeRunner({ id: "r1" }), makeRunner({ id: "r2" })];
    const existing = { runner_id: null, enabled: false } as AgentSetup;

    expect(shouldPreselectRunner(true, null, one)).toBe("r1");
    expect(shouldPreselectRunner(true, null, two)).toBeNull();
    expect(shouldPreselectRunner(true, existing, one)).toBeNull();
    expect(shouldPreselectRunner(false, null, one)).toBeNull();
  });

  it("shows Not set up without a setup and Paused when disabled with a setup", () => {
    const notSetUp = deriveAgentStatus(
      makeNode({ has_setup: false, setup_enabled: false }),
      [],
      [],
      false,
    );
    expect(notSetUp.line).toBe("Not set up");

    const paused = deriveAgentStatus(
      makeNode({ has_setup: true, setup_enabled: false }),
      [],
      [],
      false,
    );
    expect(paused.line).toBe("Paused");
  });
});

describe("model picker helpers", () => {
  it("reports empty model list reasons", () => {
    expect(getModelListEmptyReason(undefined, "claude code")).toBe("noRunner");
    expect(getModelListEmptyReason(makeRunner({ programs: {} }), "codex")).toBe("notInstalled");
    expect(
      getModelListEmptyReason(
        makeRunner({ programs: { codex: { version: "0.180.0", signed_in: false, detail: "" } } }),
        "codex",
      ),
    ).toBe("signedOut");
    expect(
      getModelListEmptyReason(
        makeRunner({ programs: { codex: { version: "0.180.0", signed_in: true, detail: "" } } }),
        "codex",
      ),
    ).toBe("unavailable");
  });

  it("resolves default model and effort levels with fallback", () => {
    const models = [
      { id: "opus", label: "Opus 5.6", efforts: ["low", "high", "max"], default: true },
      { id: "haiku", label: "Haiku 4.5" },
    ];
    expect(getDefaultModel(models)?.id).toBe("opus");
    expect(getModelEfforts(models, "")).toEqual(["low", "high", "max"]);
    expect(getModelEfforts(models, "opus")).toEqual(["low", "high", "max"]);
    expect(getModelEfforts(models, "haiku")).toEqual(defaultEffortLevels);
    expect(getModelEfforts(models, "custom-model")).toEqual(defaultEffortLevels);
  });
});
