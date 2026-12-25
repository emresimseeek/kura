import { QueryClientProvider } from "@tanstack/react-query";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { AgentJob, TalkMessage, TalkNoAnswerReason, TalkWaiter, TeamNode } from "@/api/types";
import { TooltipProvider } from "@/components/ui/tooltip";
import { setLocale, t } from "@/i18n";
import { mockApi } from "@/test/mock-api";
import { renderWithClient } from "@/test/render";
import { TalkView } from "./talk-view";

vi.mock(import("@tanstack/react-router"), async (importOriginal) => {
  const actual = await importOriginal();
  return {
    ...actual,
    Link: (({
      to,
      params,
      className,
      children,
    }: {
      to?: string;
      params?: Record<string, string>;
      className?: string;
      children?: React.ReactNode;
    }) => {
      const href =
        to && params ? to.replace(/\$(\w+)/g, (_, key: string) => params[key] ?? "") : (to ?? "");
      return (
        <a href={href} className={className}>
          {children}
        </a>
      );
    }) as typeof actual.Link,
  };
});

const leadNode: TeamNode = {
  id: "n-lead",
  project_id: "p1",
  role: "Lead",
  purpose: "",
  duty: "divides",
  effective_duty: "divides",
  has_children: true,
  agent_id: "lead",
  agent_name: "Lead · Emre",
  owner_id: "u1",
  team_of: "u1",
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
  effective_effort: "",
  effective_instructions: "",
  has_setup: true,
  setup_enabled: true,
  has_runner: true,
  tokens_today: 0,
};

function makeMessage(overrides: Partial<TalkMessage> & { id: string }): TalkMessage {
  return {
    job_id: "j1",
    kind: "message",
    author_id: null,
    body: "",
    created_at: 1_000,
    delivered_at: 1_000,
    ...overrides,
  };
}

function makeWaiter(overrides: Partial<TalkWaiter> & { id: string }): TalkWaiter {
  return {
    agent_id: "h1",
    agent_name: "Helium-1",
    issue_id: "i1",
    issue_key: "KUR-10",
    since: 1_000,
    ...overrides,
  };
}

function makeJob(overrides: Partial<AgentJob> = {}): AgentJob {
  return {
    id: "j1",
    agent_id: "lead",
    issue_id: null,
    talk_id: "t1",
    project_id: "p1",
    runner_id: "r1",
    program: "claude code",
    reason: "message",
    state: "running",
    attempt: 1,
    detail: "",
    not_before: null,
    created_at: 1_000,
    started_at: 1_000,
    ended_at: null,
    tokens_used: 0,
    cache_read_tokens: 0,
    runner_away: false,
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
    ...overrides,
  };
}

describe("TalkView waiters and agent messages", () => {
  beforeEach(() => {
    setLocale("en");
  });

  it("shows waiting for one or several agents without an open job and lets the person write", async () => {
    const sentJob = makeJob({ id: "j2", state: "queued" });
    const calls = mockApi({
      "GET /projects/p1/talks/lead/messages": [
        makeMessage({
          id: "m2",
          kind: "answer",
          author_id: null,
          body: "Asked Helium-1 for status.",
          created_at: 2_000,
        }),
        makeMessage({
          id: "m1",
          kind: "message",
          author_id: "u1",
          body: "What is the status?",
          created_at: 1_000,
        }),
      ],
      "POST /projects/p1/talks/lead/messages": sentJob,
    });

    const view = renderWithClient(
      <TalkView
        workspaceId="w1"
        slug="acme"
        projectId="p1"
        node={leadNode}
        talkJob={null}
        waitingFor={[makeWaiter({ id: "w1", agent_id: "h1", agent_name: "Helium-1" })]}
        canWrite
        canManage
        proposals={[]}
        onOpenRun={vi.fn()}
      />,
    );

    expect(await screen.findByText("Waiting for Helium-1")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: t("agents.composer.stop") })).toBeNull();

    // Person can still write while waiting.
    const user = userEvent.setup();
    const box = screen.getByPlaceholderText("Write to Lead…");
    expect(box).toBeEnabled();
    await user.type(box, "Also check tests");
    await user.click(screen.getByRole("button", { name: t("agents.composer.send") }));
    await waitFor(() => {
      expect(
        calls.some((c) => c.method === "POST" && c.path === "/projects/p1/talks/lead/messages"),
      ).toBe(true);
    });

    // Multiple agents (with duplicate agent ID for a second issue) show each name once.
    const wrap = (node: React.ReactNode) => (
      <QueryClientProvider client={view.queryClient}>
        <TooltipProvider>{node}</TooltipProvider>
      </QueryClientProvider>
    );
    view.rerender(
      wrap(
        <TalkView
          workspaceId="w1"
          slug="acme"
          projectId="p1"
          node={leadNode}
          talkJob={null}
          waitingFor={[
            makeWaiter({ id: "w1", agent_id: "h1", agent_name: "Helium-1", issue_key: "KUR-10" }),
            makeWaiter({ id: "w2", agent_id: "h2", agent_name: "Helium-2", issue_key: "KUR-11" }),
            makeWaiter({ id: "w3", agent_id: "h1", agent_name: "Helium-1", issue_key: "KUR-12" }),
          ]}
          canWrite
          canManage
          proposals={[]}
          onOpenRun={vi.fn()}
        />,
      ),
    );
    expect(screen.getByText("Waiting for Helium-1 and Helium-2")).toBeInTheDocument();

    // Waiting stays visible alongside an open job.
    view.rerender(
      wrap(
        <TalkView
          workspaceId="w1"
          slug="acme"
          projectId="p1"
          node={leadNode}
          talkJob={makeJob({ id: "j1", state: "running" })}
          waitingFor={[makeWaiter({ id: "w1", agent_id: "h1", agent_name: "Helium-1" })]}
          canWrite
          canManage
          proposals={[]}
          onOpenRun={vi.fn()}
        />,
      ),
    );
    expect(screen.getByText("Waiting for Helium-1")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: t("agents.composer.stop") })).toBeInTheDocument();

    // Waiting disappears once cleared.
    view.rerender(
      wrap(
        <TalkView
          workspaceId="w1"
          slug="acme"
          projectId="p1"
          node={leadNode}
          talkJob={null}
          waitingFor={[]}
          canWrite
          canManage
          proposals={[]}
          onOpenRun={vi.fn()}
        />,
      ),
    );
    expect(screen.queryByText(/Waiting for/)).toBeNull();
  });

  it("renders agent answers under the agent name with issue links, multiple replies, and late replies", async () => {
    // API returns newest first.
    mockApi({
      "GET /projects/p1/talks/lead/messages": [
        makeMessage({
          id: "m5",
          kind: "agent_answer",
          author_id: null,
          agent_id: "h2",
          agent_name: "Helium-2 · Emre",
          issue_id: "i2",
          issue_key: "KUR-11",
          late: true,
          body: "Back online: tests pass.",
          created_at: 5_000,
        }),
        makeMessage({
          id: "m4",
          kind: "no_answer",
          author_id: null,
          agent_id: "h2",
          agent_name: "Helium-2 · Emre",
          issue_id: "i2",
          issue_key: "KUR-11",
          reason: "runner_away",
          body: "No answer from Helium-2 · Emre on KUR-11: runner is away.",
          created_at: 4_000,
        }),
        makeMessage({
          id: "m3",
          kind: "agent_answer",
          author_id: null,
          agent_id: "h1",
          agent_name: "Helium-1 · Emre",
          issue_id: "i1",
          issue_key: "KUR-10",
          body: "Build is green.",
          created_at: 3_000,
        }),
        makeMessage({
          id: "m2",
          kind: "agent_answer",
          author_id: null,
          agent_id: "h1",
          agent_name: "Helium-1 · Emre",
          issue_id: "i1",
          issue_key: "KUR-10",
          body: "Looking into it now.",
          created_at: 2_000,
        }),
        makeMessage({
          id: "m1",
          kind: "message",
          author_id: "u1",
          body: "Status please",
          created_at: 1_000,
        }),
      ],
    });

    const { container } = renderWithClient(
      <TalkView
        workspaceId="w1"
        slug="acme"
        projectId="p1"
        node={leadNode}
        talkJob={null}
        waitingFor={[]}
        canWrite
        canManage
        proposals={[]}
        onOpenRun={vi.fn()}
      />,
    );

    expect(await screen.findByText("Build is green.")).toBeInTheDocument();
    expect(screen.getByText("Looking into it now.")).toBeInTheDocument();
    expect(screen.getByText("Back online: tests pass.")).toBeInTheDocument();
    expect(screen.getByText("Helium-2 · Emre did not answer: runner away")).toBeInTheDocument();
    expect(screen.getByText("Late answer")).toBeInTheDocument();

    // Only the human message uses the person bubble; answers and no_answer never do.
    const kinds = [...container.querySelectorAll("[data-talk-message-kind]")].map((el) =>
      el.getAttribute("data-talk-message-kind"),
    );
    expect(kinds).toEqual(["message", "agent_answer", "agent_answer", "no_answer", "agent_answer"]);

    const issueLinks = screen.getAllByRole("link", { name: "KUR-10" });
    expect(issueLinks).toHaveLength(2);
    expect(issueLinks[0]).toHaveAttribute("href", "/w/acme/issue/KUR-10");
    const lateLinks = screen.getAllByRole("link", { name: "KUR-11" });
    expect(lateLinks).toHaveLength(2);
    expect(lateLinks[0]).toHaveAttribute("href", "/w/acme/issue/KUR-11");
  });

  it("renders all five no_answer reasons from reason in Turkish instead of English body", async () => {
    setLocale("tr");
    const reasons: [TalkNoAnswerReason, string][] = [
      ["paused", "duraklatıldı"],
      ["no_runner", "etkin runner yok"],
      ["runner_away", "runner'a ulaşılamıyor"],
      ["job_ended", "yanıt vermeden bitti"],
      ["timeout", "süre doldu"],
    ];
    mockApi({
      "GET /projects/p1/talks/lead/messages": reasons.map(([reason], index) =>
        makeMessage({
          id: `na-${reason}`,
          kind: "no_answer",
          author_id: null,
          agent_id: `a-${index}`,
          agent_name: `Helium-${index}`,
          issue_id: `i-${index}`,
          issue_key: `KUR-${index}`,
          reason,
          body: "English fallback text that must not be shown.",
          created_at: 10_000 - index * 100,
        }),
      ),
    });

    renderWithClient(
      <TalkView
        workspaceId="w1"
        slug="acme"
        projectId="p1"
        node={leadNode}
        talkJob={null}
        waitingFor={[]}
        canWrite
        canManage
        proposals={[]}
        onOpenRun={vi.fn()}
      />,
    );

    for (const [index, [, expected]] of reasons.entries()) {
      expect(
        await screen.findByText(`Helium-${index} yanıt vermedi: ${expected}`),
      ).toBeInTheDocument();
    }
    expect(screen.queryByText(/English fallback text/)).toBeNull();
    setLocale("en");
  });
});
