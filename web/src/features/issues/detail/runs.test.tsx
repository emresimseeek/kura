import { screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import type { AgentJob, AgentRun, IssueDetail, ProjectDetail } from "@/api/types";
import { setLocale } from "@/i18n";
import { renderWithClient } from "@/test/render";
import { Runs } from "./runs";

let mockRuns: AgentRun[] = [];
let mockJobs: AgentJob[] = [];

vi.mock(import("@tanstack/react-router"), async (importOriginal) => {
  const actual = await importOriginal();
  return {
    ...actual,
    Link: (({ children }: { children?: React.ReactNode }) => (
      <span>{children}</span>
    )) as typeof actual.Link,
  };
});

vi.mock("@/features/shell", () => ({
  useWorkspace: () => ({ id: "ws", slug: "hq" }),
}));

vi.mock("@/api/agents", () => ({
  useRuns: () => ({ isPending: false, isError: false, data: mockRuns, refetch: vi.fn() }),
}));

vi.mock("@/api/runners", () => ({
  useIssueJobs: () => ({ isPending: false, isError: false, data: mockJobs }),
}));

it("shows a runner job once and keeps connected program runs", () => {
  setLocale("en");
  mockJobs = [
    {
      id: "j1",
      agent_id: "runner-1",
      issue_id: "i1",
      talk_id: null,
      project_id: "p1",
      runner_id: "r1",
      program: "claude code",
      model: "Opus 4.6",
      effort: "",
      fallback_reason: "",
      choice_reason: "",
      reason: "assigned",
      state: "done",
      attempt: 1,
      detail: "",
      wait_cause: "",
      not_before: null,
      created_at: 1000,
      started_at: 2000,
      ended_at: 5000,
      runner_away: false,
      tokens_used: 1200,
      cache_read_tokens: 0,
      brain: {
        role_bytes: 0,
        common_bytes: 0,
        project_bytes: 0,
        task_bytes: 0,
        skills_bytes: 0,
        total_bytes: 0,
        new_session: false,
        outside: false,
        turn_ran: false,
        turn_input: 0,
        turn_cache_write: 0,
        turn_cache_read: 0,
        turn_output: 0,
        turn_tokens: 0,
      },
    },
  ];
  mockRuns = [
    {
      id: "run-job",
      issue_id: "i1",
      agent_id: "runner-1",
      program: "claude-code 2.1",
      started_at: 2000,
      last_seen_at: 5000,
      ended_at: 5000,
      result: "done",
      line: "",
      line_at: null,
      url: "",
      from_job: true,
      usage: null,
    },
    {
      id: "run-prog",
      issue_id: "i1",
      agent_id: "prog-1",
      program: "codex 1.0",
      started_at: 6000,
      last_seen_at: 9000,
      ended_at: 9000,
      result: "done",
      line: "",
      line_at: null,
      url: "",
      from_job: false,
      usage: null,
    },
  ];
  const lookup = {
    workspaceId: "ws",
    user: (id: string | null) =>
      id === "runner-1"
        ? {
            id: "runner-1",
            kind: "agent" as const,
            agent_type: "runner" as const,
            name: "Kura Agent",
            owner_name: "Nora",
            avatar_file_id: null,
            program: "claude code",
          }
        : id === "prog-1"
          ? {
              id: "prog-1",
              kind: "agent" as const,
              agent_type: "program" as const,
              name: "Codex",
              owner_name: "Nora",
              avatar_file_id: null,
              program: "codex",
            }
          : undefined,
  };
  renderWithClient(
    <Runs
      issue={{ id: "i1", agent_state: "none", open_question: null } as unknown as IssueDetail}
      project={{ id: "p1", key: "KUR", access: "write" } as unknown as ProjectDetail}
      lookup={lookup as unknown as Parameters<typeof Runs>[0]["lookup"]}
    />,
  );
  expect(screen.getAllByText(/Kura Agent/)).toHaveLength(1);
  expect(screen.getAllByText(/Codex/)).toHaveLength(1);
});

it("shows the model, effort, and reason for a job choice", () => {
  setLocale("en");
  const baseJob = mockJobs[0];
  if (!baseJob) throw new Error("missing baseJob");
  mockJobs = [
    {
      ...baseJob,
      id: "j-cheap",
      model: "gpt-5-mini",
      effort: "low",
      choice_reason: "repair",
    },
    {
      ...baseJob,
      id: "j-escalated",
      model: "gpt-5",
      effort: "xhigh",
      choice_reason: "repair_after_fail",
    },
  ];
  mockRuns = [];
  const lookup = {
    workspaceId: "ws",
    user: () => ({
      id: "runner-1",
      kind: "agent" as const,
      agent_type: "runner" as const,
      name: "Kura Agent",
      owner_name: "Nora",
      avatar_file_id: null,
      program: "claude code",
    }),
  };
  renderWithClient(
    <Runs
      issue={{ id: "i1", agent_state: "none", open_question: null } as unknown as IssueDetail}
      project={{ id: "p1", key: "KUR", access: "write" } as unknown as ProjectDetail}
      lookup={lookup as unknown as Parameters<typeof Runs>[0]["lookup"]}
    />,
  );
  expect(screen.getByText(/gpt-5-mini · Low · for conflict\/CI/)).toBeTruthy();
  expect(screen.getByText(/gpt-5 · Extra high · after cheap try/)).toBeTruthy();
});
