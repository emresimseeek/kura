import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "@/api/client";
import type { AgentSetup, Member, Runner, TeamNode } from "@/api/types";
import { setLocale, t } from "@/i18n";
import { renderWithClient } from "@/test/render";
import { AgentSettingsView } from "./settings-view";

const saveSetupMutate = vi.fn();
const saveSetupReset = vi.fn();
const updateNodeMutate = vi.fn();

const runnerA = {
  id: "run-a",
  name: "Box A",
  platform: "linux/amd64",
  version: "2.2.0",
  online: true,
  last_seen_at: 1,
  max_jobs: 2,
  build_places: 1,
  build_ready: false,
  running: 0,
  disk_used_bytes: 0,
  disk_runner_bytes: 0,
  disk_build_bytes: 0,
  disk_free_bytes: 0,
  disk_total_bytes: 0,
  memory_bytes: 0,
  quiet_hours: { enabled: false, days: [], from: "22:00", to: "08:00" },
  programs: {
    "claude code": {
      version: "1.0.0",
      signed_in: true,
      detail: "ok",
      sandbox_ok: true,
      models: [
        { id: "m1", label: "M1", efforts: ["low", "medium", "high", "xhigh"], default: true },
      ],
    },
  },
  unpushed_worktrees: [],
  created_at: 1,
} as unknown as Runner;

const setupData: AgentSetup = {
  agent_id: "a-1",
  runner_id: "run-a",
  program: "claude code",
  model: "m1",
  effort: "medium",
  fallback_program: "",
  fallback_model: "",
  fallback_effort: "",
  fallback_signed_out: false,
  repair_model: "",
  repair_effort: "",
  instructions: "",
  wakes: { assigned: true, answered: true, comment: false, mentioned: true, ci: true },
  works_for: "owner",
  works_for_agents: [],
  own_programs: false,
  at_once: 1,
  max_minutes: 60,
  max_day_tokens: 1_000_000,
  max_job_tokens: 500_000,
  day_tokens_used: 0,
  git_name: "Bot",
  git_email: "bot@example.com",
  brain_after_web: false,
  enabled: true,
};

vi.mock(import("@tanstack/react-router"), async (importOriginal) => {
  const actual = await importOriginal();
  return {
    ...actual,
    Link: (({ children }: { children?: React.ReactNode }) => (
      <span>{children}</span>
    )) as typeof actual.Link,
  };
});

vi.mock("@/api/agents", () => ({
  usePauseAgent: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useResumeAgent: () => ({ mutateAsync: vi.fn(), isPending: false }),
}));

vi.mock("@/api/runners", () => ({
  useAgentSetup: () => ({ data: setupData, isLoading: false }),
  useRunners: () => ({ data: [runnerA], isLoading: false }),
  useSaveAgentSetup: () => ({
    mutateAsync: saveSetupMutate,
    reset: saveSetupReset,
    isPending: false,
    error: null,
  }),
  useUpdateTeamNode: () => ({
    mutateAsync: updateNodeMutate,
    isPending: false,
    error: null,
  }),
}));

const node = {
  id: "n-1",
  project_id: "p-1",
  parent_id: null,
  agent_id: "a-1",
  owner_id: "u-1",
  agent_name: "Bot",
  role: "Backend",
  purpose: "API",
  duty: "auto",
  effective_duty: "auto",
  has_children: false,
  has_setup: true,
  position: 0,
  program: "claude code",
  model: "m1",
  effort: "medium",
  instructions: "",
  effective_program: "claude code",
  effective_model: "m1",
  effective_effort: "medium",
  effective_instructions: "",
  created_at: 1,
  updated_at: 1,
} as unknown as TeamNode;

const members = [
  {
    user: {
      id: "u-1",
      email: "owner@example.com",
      name: "Owner",
      kind: "human",
      paused_at: null,
    },
    role: "admin",
  },
  {
    user: {
      id: "a-1",
      email: "bot@example.com",
      name: "Bot",
      kind: "agent",
      paused_at: null,
    },
    role: "member",
  },
] as unknown as Member[];

describe("AgentSettingsView move confirmation", () => {
  beforeEach(() => {
    setLocale("en");
    saveSetupMutate.mockReset();
    saveSetupReset.mockReset();
    updateNodeMutate.mockReset();
  });

  it("asks before moving when server returns 409 job_running even if active_job is null", async () => {
    saveSetupMutate
      .mockRejectedValueOnce(
        new ApiError(409, "job_running", "A job is running on the current runner"),
      )
      .mockResolvedValueOnce(setupData);
    updateNodeMutate.mockResolvedValueOnce(node);

    const user = userEvent.setup();
    renderWithClient(
      <AgentSettingsView
        projectId="p-1"
        node={node}
        nodes={[node]}
        members={members}
        perms={{
          isOwner: true,
          canManage: true,
          canReadSetup: true,
          canEditPlace: true,
          canEditSetup: true,
          canEditOverrides: true,
          canReadOverrides: true,
          canPause: true,
          canRemove: false,
          canReadCommonBrain: false,
          canReadProjectBrain: false,
          canEditBrain: false,
        }}
        onRemove={vi.fn()}
      />,
    );

    await user.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(saveSetupMutate).toHaveBeenCalledTimes(1);
    });
    expect(saveSetupMutate).toHaveBeenNthCalledWith(
      1,
      expect.objectContaining({ stop_running: false }),
    );
    expect(updateNodeMutate).not.toHaveBeenCalled();
    expect(saveSetupReset).toHaveBeenCalledTimes(1);

    const confirm = await screen.findByRole("button", { name: t("agents.settings.moveConfirm") });
    await user.click(confirm);

    await waitFor(() => {
      expect(saveSetupMutate).toHaveBeenCalledTimes(2);
    });
    expect(saveSetupMutate).toHaveBeenNthCalledWith(
      2,
      expect.objectContaining({ stop_running: true }),
    );
    await waitFor(() => {
      expect(updateNodeMutate).toHaveBeenCalledTimes(1);
    });
  });

  it("saves repair_model and repair_effort for conflicts and red checks", async () => {
    saveSetupMutate.mockResolvedValueOnce(setupData);
    updateNodeMutate.mockResolvedValueOnce(node);

    const user = userEvent.setup();
    renderWithClient(
      <AgentSettingsView
        projectId="p-1"
        node={node}
        nodes={[node]}
        members={members}
        perms={{
          isOwner: true,
          canManage: true,
          canReadSetup: true,
          canEditPlace: true,
          canEditSetup: true,
          canEditOverrides: true,
          canReadOverrides: true,
          canPause: true,
          canRemove: false,
          canReadCommonBrain: false,
          canReadProjectBrain: false,
          canEditBrain: false,
        }}
        onRemove={vi.fn()}
      />,
    );

    await user.click(screen.getByRole("combobox", { name: t("agents.settings.repairEffort") }));
    await user.click(await screen.findByRole("option", { name: t("agents.settings.effort.low") }));
    await user.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(saveSetupMutate).toHaveBeenCalledTimes(1);
    });
    expect(saveSetupMutate).toHaveBeenCalledWith(
      expect.objectContaining({
        repair_model: "",
        repair_effort: "low",
      }),
    );
  });
});
