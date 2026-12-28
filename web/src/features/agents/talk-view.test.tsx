import { QueryClientProvider } from "@tanstack/react-query";
import { cleanup, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type {
  AgentJob,
  Question,
  TalkMessage,
  TalkNoAnswerReason,
  TalkWaiter,
  TeamNode,
} from "@/api/types";
import { TooltipProvider } from "@/components/ui/tooltip";
import { setLocale, t } from "@/i18n";
import { clearDrafts, writeDraft } from "@/lib/drafts";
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
  const origGetClientRects = Range.prototype.getClientRects;

  beforeEach(() => {
    setLocale("en");
  });

  afterEach(() => {
    clearDrafts();
    Range.prototype.getClientRects = origGetClientRects;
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

  it("renders open and answered questions, answers two apart, approves/sends back plans, and marks read", async () => {
    Range.prototype.getClientRects = () => Object.assign([] as DOMRect[], { item: () => null });
    const q1: Question = {
      id: "q1",
      kind: "question",
      issue_id: "i1",
      asked_by: "h1",
      imported_name: null,
      body: "Which database?\n\n![schema](/api/v1/files/img-1)",
      explanation: "Both are supported.",
      options: ["PostgreSQL", "SQLite"],
      state: "open",
      answer: null,
      approved: null,
      answered_by: null,
      answered_name: null,
      comment_id: null,
      for_person: true,
      passed_on_by: null,
      created_at: 2_000,
      closed_at: null,
    };
    const q2: Question = {
      ...q1,
      id: "q2",
      issue_id: "i2",
      asked_by: "h2",
      body: "Which theme?",
      explanation: "",
      options: ["Light", "Dark"],
      created_at: 3_000,
    };
    const qDone: Question = {
      ...q1,
      id: "q3",
      issue_id: "i3",
      body: "Old question?",
      state: "answered",
      answer: "Use SQLite",
      answered_by: "u1",
      closed_at: 4_000,
    };
    const pOpen: Question = {
      ...q1,
      id: "p1",
      kind: "plan",
      issue_id: "i4",
      body: "Step 1: migrate table.",
      explanation: "",
      options: [],
      created_at: 5_000,
    };
    const pDone: Question = {
      ...pOpen,
      id: "p2",
      issue_id: "i5",
      body: "Step 1: shipped.",
      state: "answered",
      approved: true,
      answer: "Looks solid",
      answered_by: "u1",
      closed_at: 6_000,
    };

    const calls = mockApi({
      "GET /me": { id: "u1", name: "Emre", email: "emre@example.com", kind: "human" },
      "GET /workspaces/w1/people": [
        { id: "u1", name: "Emre", kind: "human" },
        { id: "h1", name: "Helium-1", kind: "agent", owner_id: "u1" },
        { id: "h2", name: "Helium-2", kind: "agent", owner_id: "u1" },
      ],
      "GET /projects/p1/talks/lead/messages": [
        makeMessage({
          id: "q-p2",
          job_id: "",
          kind: "plan",
          agent_id: "h1",
          agent_name: "Helium-1",
          issue_id: "i5",
          issue_key: "KUR-15",
          question: pDone,
          created_at: 6_000,
        }),
        makeMessage({
          id: "q-p1",
          job_id: "",
          kind: "plan",
          agent_id: "h1",
          agent_name: "Helium-1",
          issue_id: "i4",
          issue_key: "KUR-14",
          question: pOpen,
          created_at: 5_000,
        }),
        makeMessage({
          id: "q-q3",
          job_id: "",
          kind: "question",
          agent_id: "h1",
          agent_name: "Helium-1",
          issue_id: "i3",
          issue_key: "KUR-13",
          question: qDone,
          created_at: 4_000,
        }),
        makeMessage({
          id: "q-q2",
          job_id: "",
          kind: "question",
          agent_id: "h2",
          agent_name: "Helium-2",
          issue_id: "i2",
          issue_key: "KUR-12",
          question: q2,
          created_at: 3_000,
        }),
        makeMessage({
          id: "q-q1",
          job_id: "",
          kind: "question",
          agent_id: "h1",
          agent_name: "Helium-1",
          issue_id: "i1",
          issue_key: "KUR-11",
          question: q1,
          created_at: 2_000,
        }),
      ],
      "POST /projects/p1/talks/lead/read": undefined,
      "POST /questions/q1/answer": { ...q1, state: "answered", answer: "PostgreSQL" },
      "POST /questions/q2/answer": { ...q2, state: "answered", answer: "Darkness" },
      "POST /questions/p1/approve": { ...pOpen, state: "answered", approved: true },
    });

    renderWithClient(
      <TalkView
        workspaceId="w1"
        slug="acme"
        projectId="p1"
        node={leadNode}
        talkJob={null}
        unread
        talkUpdatedAt={6_000}
        highlightQuestionId="q2"
        canWrite
        canManage
        proposals={[]}
        onOpenRun={vi.fn()}
      />,
    );

    expect(await screen.findByText("Which database?")).toBeInTheDocument();
    expect(screen.getByText("Which theme?")).toBeInTheDocument();
    expect(screen.getByText("Both are supported.")).toBeInTheDocument();
    expect(screen.getByAltText("schema")).toHaveAttribute("src", "/api/v1/files/img-1");
    expect(screen.getByText("Use SQLite")).toBeInTheDocument();
    expect(await screen.findByText("Answered by Emre")).toBeInTheDocument();
    expect(screen.getByText("Helium-1 asked")).toBeInTheDocument();
    expect(screen.getByText("Looks solid")).toBeInTheDocument();
    expect(screen.getByText("Plan, approved by Emre")).toBeInTheDocument();

    // Unread talk is marked read on view.
    await waitFor(() => {
      expect(
        calls.some((c) => c.method === "POST" && c.path === "/projects/p1/talks/lead/read"),
      ).toBe(true);
    });

    const user = userEvent.setup();
    // Answer q1 with a choice button.
    await user.click(screen.getByRole("button", { name: "PostgreSQL" }));
    await waitFor(() => {
      expect(
        calls.some(
          (c) =>
            c.method === "POST" &&
            c.path === "/questions/q1/answer" &&
            (c.body as { answer?: string })?.answer === "PostgreSQL",
        ),
      ).toBe(true);
    });

    // Answer q2 with own words.
    const ownInputs = screen.getAllByLabelText("Or in your own words");
    const q2Input = ownInputs[1];
    if (!q2Input) throw new Error("expected second question input");
    await user.type(q2Input, "Darkness");
    const answerButtons = screen.getAllByRole("button", { name: "Answer" });
    const q2Submit = answerButtons[1];
    if (!q2Submit) throw new Error("expected second question submit");
    await user.click(q2Submit);
    await waitFor(() => {
      expect(
        calls.some(
          (c) =>
            c.method === "POST" &&
            c.path === "/questions/q2/answer" &&
            (c.body as { answer?: string })?.answer === "Darkness",
        ),
      ).toBe(true);
    });

    // Approve open plan.
    await user.click(screen.getByRole("button", { name: "Approve" }));
    await waitFor(() => {
      expect(calls.some((c) => c.method === "POST" && c.path === "/questions/p1/approve")).toBe(
        true,
      );
    });
  });

  it("hides the composer without a runner setup while keeping open questions answerable and using ForPersonLine", async () => {
    const qNamed: Question = {
      id: "q-named",
      kind: "question",
      issue_id: "i1",
      asked_by: "solo",
      imported_name: null,
      body: "Ship now?",
      explanation: "",
      options: ["Yes", "No"],
      state: "open",
      answer: null,
      approved: null,
      answered_by: null,
      answered_name: null,
      comment_id: null,
      for_person: true,
      passed_on_by: "lead",
      to_user_id: "u1",
      created_at: 2_000,
      closed_at: null,
    };
    const calls = mockApi({
      "GET /me": { id: "u1", name: "Emre", email: "emre@example.com", kind: "human" },
      "GET /workspaces/w1/people": [
        { id: "u1", name: "Emre", kind: "human" },
        { id: "lead", name: "Lead", kind: "agent", owner_id: "u1" },
        { id: "solo", name: "Solo", kind: "agent", owner_id: "u1" },
      ],
      "GET /projects/p1/talks/solo/messages": [
        makeMessage({
          id: "q-q-named",
          job_id: "",
          kind: "question",
          agent_id: "solo",
          agent_name: "Solo",
          issue_id: "i1",
          issue_key: "PRJ-4",
          question: qNamed,
          created_at: 2_000,
        }),
      ],
      "POST /questions/q-named/answer": { ...qNamed, state: "answered", answer: "Yes" },
    });

    renderWithClient(
      <TalkView
        workspaceId="w1"
        slug="acme"
        projectId="p1"
        node={{ ...leadNode, agent_id: "solo", role: "Solo", has_setup: false }}
        talkJob={null}
        canWrite
        canManage
        proposals={[]}
        onOpenRun={vi.fn()}
      />,
    );

    expect(await screen.findByText("Ship now?")).toBeInTheDocument();
    expect(await screen.findByText("Waits for you, passed on by Lead")).toBeInTheDocument();
    expect(screen.queryByPlaceholderText("Write to Solo…")).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: t("agents.composer.send") }),
    ).not.toBeInTheDocument();

    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "Yes" }));
    await waitFor(() => {
      expect(
        calls.some(
          (c) =>
            c.method === "POST" &&
            c.path === "/questions/q-named/answer" &&
            (c.body as { answer?: string })?.answer === "Yes",
        ),
      ).toBe(true);
    });
  });

  it("renders standalone questions without an issue, follow-up texts, closed reason, and agent answer correction", async () => {
    const qAnswered: Question = {
      id: "q-standalone-done",
      kind: "question",
      issue_id: null,
      project_id: "p1",
      asked_by: "solo",
      imported_name: null,
      body: "Which format should exports use?",
      explanation: "",
      options: ["CSV", "JSON"],
      state: "answered",
      answer: "CSV",
      approved: null,
      answered_by: "lead",
      answered_name: null,
      comment_id: null,
      for_person: true,
      to_user_id: "u1",
      texts: [
        {
          id: "t1",
          question_id: "q-standalone-done",
          author_id: "u1",
          imported_name: null,
          body: "Does it need Excel support?",
          created_at: 2_500,
        },
      ],
      created_at: 2_000,
      closed_at: 3_000,
    };
    const qClosed: Question = {
      ...qAnswered,
      id: "q-standalone-closed",
      body: "Include archived items in export?",
      state: "closed",
      answer: null,
      answered_by: null,
      closed_reason: "issue_taken",
      texts: [],
      created_at: 1_000,
      closed_at: 1_500,
    };
    const calls = mockApi({
      "GET /me": { id: "u1", name: "Emre", email: "emre@example.com", kind: "human" },
      "GET /workspaces/w1/people": [
        { id: "u1", name: "Emre", kind: "human" },
        { id: "lead", name: "Lead", kind: "agent" },
        { id: "solo", name: "Solo", kind: "agent" },
      ],
      "GET /projects/p1/talks/solo/messages": [
        makeMessage({
          id: "q-q-standalone-done",
          job_id: "",
          kind: "question",
          agent_id: "solo",
          agent_name: "Solo",
          question: qAnswered,
          created_at: 2_000,
        }),
        makeMessage({
          id: "q-q-standalone-closed",
          job_id: "",
          kind: "question",
          agent_id: "solo",
          agent_name: "Solo",
          question: qClosed,
          created_at: 1_000,
        }),
      ],
      "POST /questions/q-standalone-done/answer": {
        ...qAnswered,
        answer: "JSON",
        answered_by: "u1",
      },
    });

    renderWithClient(
      <TalkView
        workspaceId="w1"
        slug="acme"
        projectId="p1"
        node={{ ...leadNode, agent_id: "solo", role: "Solo", has_setup: false }}
        talkJob={null}
        canWrite
        canManage
        proposals={[]}
        onOpenRun={vi.fn()}
      />,
    );

    expect(await screen.findByText("Which format should exports use?")).toBeInTheDocument();
    expect(screen.getByText("Include archived items in export?")).toBeInTheDocument();
    expect(screen.getByText("Does it need Excel support?")).toBeInTheDocument();
    expect(screen.getByText("Closed — issue taken by someone else")).toBeInTheDocument();

    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Correct answer" }));
    await user.type(screen.getByLabelText("Corrected answer"), "JSON");
    await user.click(screen.getByRole("button", { name: "Save correction" }));

    await waitFor(() => {
      expect(
        calls.some(
          (c) =>
            c.method === "POST" &&
            c.path === "/questions/q-standalone-done/answer" &&
            JSON.stringify(c.body) === JSON.stringify({ answer: "JSON" }),
        ),
      ).toBe(true);
    });
  });

  it("renders a wait_for all question in project chat for waiting, answered, and unasked viewers", async () => {
    const people = [
      { id: "u1", name: "Emre", kind: "human" as const, owner_id: null, program_of: null },
      { id: "u2", name: "Mia", kind: "human" as const, owner_id: null, program_of: null },
      { id: "u3", name: "Alex", kind: "human" as const, owner_id: null, program_of: null },
      { id: "u-out", name: "Sam", kind: "human" as const, owner_id: null, program_of: null },
      { id: "solo", name: "Solo", kind: "agent" as const, owner_id: "u1", program_of: null },
    ];
    const members = people.map((user) => ({
      user: {
        ...user,
        email: user.kind === "human" ? `${user.id}@example.com` : null,
        disabled_at: null,
        created_at: 1,
        updated_at: 1,
        paused_at: null,
        programs: [],
        suggested_name: null,
      },
      role: "member" as const,
      limited: false,
      project_ids: [],
    }));
    const question: Question = {
      id: "q-talk-all",
      kind: "question",
      issue_id: "i1",
      project_id: "p1",
      asked_by: "solo",
      imported_name: null,
      body: "Which region should we launch first?",
      explanation: "",
      options: ["EU", "US"],
      state: "open",
      answer: null,
      approved: null,
      answered_by: null,
      answered_name: null,
      comment_id: null,
      for_person: true,
      to_user_id: "u1",
      wait_for: "all",
      receivers: [
        {
          user_id: "u1",
          seen_at: 2_000,
          seen_by: "u1",
          answer: null,
          answered_by: null,
          answered_at: null,
          comment_id: null,
        },
        {
          user_id: "u2",
          seen_at: 2_000,
          seen_by: "u2",
          answer: "EU works for me",
          answered_by: "u2",
          answered_at: 2_500,
          comment_id: null,
        },
        {
          user_id: "u3",
          seen_at: null,
          seen_by: null,
          answer: null,
          answered_by: null,
          answered_at: null,
          comment_id: null,
        },
      ],
      created_at: 2_000,
      closed_at: null,
    };

    const renderAs = (id: string, name: string) => {
      mockApi({
        "GET /me": { id, name, email: `${id}@example.com`, kind: "human" },
        "GET /workspaces/w1/people": people,
        "GET /workspaces/w1/members": members,
        "GET /projects/p1/talks/solo/messages": [
          makeMessage({
            id: "q-q-talk-all",
            job_id: "",
            kind: "question",
            agent_id: "solo",
            agent_name: "Solo",
            issue_id: "i1",
            issue_key: "PRJ-7",
            question,
            created_at: 2_000,
          }),
        ],
      });
      renderWithClient(
        <TalkView
          workspaceId="w1"
          slug="acme"
          projectId="p1"
          node={{ ...leadNode, agent_id: "solo", role: "Solo", has_setup: false }}
          talkJob={null}
          canWrite
          canManage
          proposals={[]}
          onOpenRun={vi.fn()}
        />,
      );
    };

    // 1. Waiting receiver sees receiver list, other answer, answer field, and Ask back.
    renderAs("u1", "Emre");
    expect(await screen.findByRole("list", { name: "Receivers" })).toBeInTheDocument();
    expect(screen.getByText("EU works for me")).toBeInTheDocument();
    expect(screen.getByLabelText("Or in your own words")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Ask back" })).toBeInTheDocument();
    expect(screen.queryByLabelText("Add a message")).not.toBeInTheDocument();

    // 2. Receiver who already answered sees note field and no answer field.
    cleanup();
    renderAs("u2", "Mia");
    expect(await screen.findByRole("list", { name: "Receivers" })).toBeInTheDocument();
    expect(screen.getByLabelText("Add a message")).toBeInTheDocument();
    expect(screen.queryByLabelText("Or in your own words")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Ask back" })).not.toBeInTheDocument();

    // 3. Viewer who was not asked sees the notice and no field.
    cleanup();
    renderAs("u-out", "Sam");
    expect(await screen.findByRole("list", { name: "Receivers" })).toBeInTheDocument();
    expect(
      screen.getByText(
        "Only the asked people can answer this question. Write a comment on the issue instead.",
      ),
    ).toBeInTheDocument();
    expect(screen.queryByLabelText("Or in your own words")).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Add a message")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Ask back" })).not.toBeInTheDocument();
  });

  it("keeps a wait_for all note draft visible in project chat when the last receiver answers or the question is withdrawn", async () => {
    const people = [
      { id: "u1", name: "Emre", kind: "human" as const, owner_id: null, program_of: null },
      { id: "u2", name: "Mia", kind: "human" as const, owner_id: null, program_of: null },
      { id: "solo", name: "Solo", kind: "agent" as const, owner_id: "u1", program_of: null },
    ];
    const members = people.map((user) => ({
      user: {
        ...user,
        email: user.kind === "human" ? `${user.id}@example.com` : null,
        disabled_at: null,
        created_at: 1,
        updated_at: 1,
        paused_at: null,
        programs: [],
        suggested_name: null,
      },
      role: "member" as const,
      limited: false,
      project_ids: [],
    }));
    const r0 = {
      user_id: "u1",
      seen_at: 2_000,
      seen_by: "u1",
      answer: "EU works for me",
      answered_by: "u1",
      answered_at: 2_500,
      comment_id: null,
    };
    const openQ: Question = {
      id: "q-talk-note",
      kind: "question",
      issue_id: "i1",
      project_id: "p1",
      asked_by: "solo",
      imported_name: null,
      body: "Ship EU first?",
      explanation: "",
      options: ["Yes", "No"],
      state: "open",
      answer: null,
      approved: null,
      answered_by: null,
      answered_name: null,
      comment_id: null,
      for_person: true,
      to_user_id: "u1",
      wait_for: "all",
      receivers: [
        r0,
        {
          user_id: "u2",
          seen_at: null,
          seen_by: null,
          answer: null,
          answered_by: null,
          answered_at: null,
          comment_id: null,
        },
      ],
      created_at: 2_000,
      closed_at: null,
    };
    const settledQ: Question = {
      ...openQ,
      state: "answered",
      answer: "Yes",
      answered_by: "u2",
      closed_at: 3_000,
      receivers: [
        r0,
        {
          user_id: "u2",
          seen_at: 2_800,
          seen_by: "u2",
          answer: "Yes",
          answered_by: "u2",
          answered_at: 3_000,
          comment_id: null,
        },
      ],
    };
    let currentQ = openQ;
    const calls = mockApi({
      "GET /me": { id: "u1", name: "Emre", email: "u1@example.com", kind: "human" },
      "GET /workspaces/w1/people": people,
      "GET /workspaces/w1/members": members,
      "GET /projects/p1/talks/solo/messages": () => [
        makeMessage({
          id: `q-${currentQ.id}`,
          job_id: "",
          kind: "question",
          agent_id: "solo",
          agent_name: "Solo",
          issue_id: "i1",
          issue_key: "PRJ-7",
          question: currentQ,
          created_at: 2_000,
        }),
      ],
      "POST /questions/q-talk-note/note": {
        ...settledQ,
        texts: [
          {
            id: "t-talk-note",
            question_id: settledQ.id,
            author_id: "u1",
            imported_name: null,
            body: "Extra deploy note",
            created_at: 3_500,
          },
        ],
      },
    });

    const user = userEvent.setup();
    renderWithClient(
      <TalkView
        workspaceId="w1"
        slug="acme"
        projectId="p1"
        node={{ ...leadNode, agent_id: "solo", role: "Solo", has_setup: false }}
        talkJob={null}
        canWrite
        canManage
        proposals={[]}
        onOpenRun={vi.fn()}
      />,
    );

    await user.type(await screen.findByLabelText("Add a message"), "Extra deploy note");

    cleanup();
    currentQ = settledQ;
    renderWithClient(
      <TalkView
        workspaceId="w1"
        slug="acme"
        projectId="p1"
        node={{ ...leadNode, agent_id: "solo", role: "Solo", has_setup: false }}
        talkJob={null}
        canWrite
        canManage
        proposals={[]}
        onOpenRun={vi.fn()}
      />,
    );

    expect(
      await screen.findByText("This question changed while you were writing. Your text is kept:"),
    ).toBeInTheDocument();
    expect(screen.getByText("Extra deploy note")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Add as message" }));
    await waitFor(() => {
      expect(
        calls.some(
          (c) =>
            c.method === "POST" &&
            c.path === "/questions/q-talk-note/note" &&
            JSON.stringify(c.body) === JSON.stringify({ text: "Extra deploy note" }),
        ),
      ).toBe(true);
    });
    await waitFor(() => {
      expect(screen.queryByText("Extra deploy note")).not.toBeInTheDocument();
    });

    cleanup();
    currentQ = {
      ...openQ,
      id: "q-talk-note-wd",
      state: "withdrawn",
      closed_at: 3_000,
    };
    writeDraft(`u1.note.${currentQ.id}`, "Withdrawn chat note");
    renderWithClient(
      <TalkView
        workspaceId="w1"
        slug="acme"
        projectId="p1"
        node={{ ...leadNode, agent_id: "solo", role: "Solo", has_setup: false }}
        talkJob={null}
        canWrite
        canManage
        proposals={[]}
        onOpenRun={vi.fn()}
      />,
    );

    expect(await screen.findByText("Withdrawn chat note")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Discard draft" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Add as message" })).not.toBeInTheDocument();
  });
});
