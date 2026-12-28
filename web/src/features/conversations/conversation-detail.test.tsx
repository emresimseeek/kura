import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Suspense } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Conversation, MemberUser, Project, Question } from "@/api/types";
import { setLocale } from "@/i18n";
import { clearDrafts, writeDraft } from "@/lib/drafts";
import { instance, makeAccount, makeProject, makeUser, makeWorkspace } from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { renderApp, renderWithClient } from "@/test/render";
import { ConversationDetailPane, questionDeliveryText } from "./conversation-detail";
import { ConversationListPane } from "./conversation-list";

describe("questionDeliveryText", () => {
  const now = Date.UTC(2026, 11, 27, 12, 0, 0);

  afterEach(() => {
    setLocale("en");
  });

  it("formats hook-supported no_hook with active time and setup step", () => {
    expect(
      questionDeliveryText(
        {
          state: "no_session",
          reason: "no_hook",
          program: "Claude Code",
          last_used_at: now - 3 * 60_000,
          hook_supported: true,
        },
        now,
      ),
    ).toBe(
      "Claude Code was active 3 minutes ago but has no wake hook. It sees this at its next call. Its owner sets the hook up on Connect a program.",
    );
  });

  it("uses just now inside the first minute", () => {
    expect(
      questionDeliveryText(
        {
          state: "no_session",
          reason: "no_hook",
          program: "Claude Code",
          last_used_at: now - 15_000,
          hook_supported: true,
        },
        now,
      ),
    ).toBe(
      "Claude Code was active just now but has no wake hook. It sees this at its next call. Its owner sets the hook up on Connect a program.",
    );
  });

  it("does not advise setting up a hook for programs without one", () => {
    const text = questionDeliveryText(
      {
        state: "no_session",
        reason: "no_hook",
        program: "Antigravity",
        last_used_at: now - 3 * 60_000,
      },
      now,
    );
    expect(text).toBe(
      "Antigravity was active 3 minutes ago and has no wake hook. It sees this at its next call.",
    );
    expect(text).not.toContain("Connect a program");
  });

  it("handles asleep, no_connection, unused, unnamed, and unopened states", () => {
    expect(
      questionDeliveryText(
        {
          state: "no_session",
          reason: "asleep",
          program: "Codex",
          last_used_at: now - 2 * 60 * 60_000,
        },
        now,
      ),
    ).toBe(
      "Codex was active 2 hours ago and has a wake hook, but no session is open. It sees this at its next call, or when a session with the hook opens.",
    );
    expect(
      questionDeliveryText(
        { state: "no_session", reason: "no_hook", program: "Codex", hook_supported: true },
        now,
      ),
    ).toBe(
      "Codex has no wake hook. It sees this at its next call. Its owner sets the hook up on Connect a program.",
    );
    expect(questionDeliveryText({ state: "no_session", reason: "no_hook" }, now)).toBe(
      "The receiver's connection has no wake hook. It sees this at its next call.",
    );
    expect(questionDeliveryText({ state: "no_session", reason: "asleep" }, now)).toBe(
      "The receiver has a wake hook, but no session is open. It sees this at its next call, or when a session with the hook opens.",
    );
    expect(questionDeliveryText({ state: "no_session", reason: "no_connection" }, now)).toBe(
      "The receiver has no connection that can reach this project. They see this in Kura, or can connect a program for this project.",
    );
    expect(questionDeliveryText({ state: "unopened", tries: 1 }, now)).toBe(
      "Not opened after 1 try. It stays in the inbox.",
    );
    expect(questionDeliveryText({ state: "unopened", tries: 3 }, now)).toBe(
      "Not opened after 3 tries. It stays in the inbox.",
    );
  });

  it("translates delivery reasons into Turkish", () => {
    setLocale("tr");
    expect(
      questionDeliveryText(
        {
          state: "no_session",
          reason: "no_hook",
          program: "Claude Code",
          last_used_at: now - 3 * 60_000,
          hook_supported: true,
        },
        now,
      ),
    ).toBe(
      "Claude Code 3 dakika önce etkindi ama wake hook'u yok. Bunu bir sonraki çağrısında görür. Sahibi hook'u Program bağla sayfasında kurar.",
    );
    const anti = questionDeliveryText(
      {
        state: "no_session",
        reason: "no_hook",
        program: "Antigravity",
        last_used_at: now - 3 * 60_000,
      },
      now,
    );
    expect(anti).toBe(
      "Antigravity 3 dakika önce etkindi ve wake hook'u yok. Bunu bir sonraki çağrısında görür.",
    );
    expect(anti).not.toContain("Program bağla");
  });
});

describe("multi-receiver conversations", () => {
  const nora: MemberUser = {
    ...makeUser({ id: "u-nora", name: "Nora" }),
    owner_id: null,
    program_of: null,
    email: "nora@example.com",
    disabled_at: null,
    created_at: 1,
    updated_at: 1,
    paused_at: null,
    programs: [],
    suggested_name: null,
  };
  const mia: MemberUser = {
    ...nora,
    id: "u-mia",
    name: "Mia",
    email: "mia@example.com",
  };
  const alex: MemberUser = {
    ...nora,
    id: "u-alex",
    name: "Alex",
    email: "alex@example.com",
  };
  const sam: MemberUser = {
    ...nora,
    id: "u-sam",
    name: "Sam",
    email: "sam@example.com",
  };
  const bot: MemberUser = {
    ...nora,
    id: "a-bot",
    name: "Helper",
    kind: "agent",
    owner_id: alex.id,
    owner_name: alex.name,
    email: null,
  };
  const allUsers = [nora, mia, alex, sam, bot];
  const findUser = (id: string | null | undefined) =>
    id ? allUsers.find((u) => u.id === id) : undefined;
  const project: Project = makeProject({ id: "project-1", key: "NOVA", name: "Nova" });
  const projectsById = new Map([[project.id, project]]);
  const memberPayload = allUsers.map((user) => ({
    user,
    role: "member" as const,
    limited: false,
    project_ids: [],
  }));

  const makeMultiQuestion = (overrides: Partial<Question> = {}): Question => ({
    id: "q-multi",
    issue_id: null,
    project_id: project.id,
    kind: "question",
    asked_by: bot.id,
    imported_name: null,
    body: "Ship tonight?",
    explanation: "",
    options: ["Yes", "No"],
    state: "open",
    answer: null,
    approved: null,
    answered_by: null,
    answered_name: null,
    comment_id: null,
    for_person: true,
    to_user_id: nora.id,
    wait_for: "all",
    receivers: [
      {
        user_id: nora.id,
        seen_at: 1000,
        seen_by: nora.id,
        answer: null,
        answered_by: null,
        answered_at: null,
        comment_id: null,
      },
      {
        user_id: mia.id,
        seen_at: 2000,
        seen_by: mia.id,
        answer: "Yes",
        answered_by: mia.id,
        answered_at: 3000,
        comment_id: null,
      },
    ],
    holds: false,
    waits_for_asker: false,
    seen_at: 1000,
    seen_by: nora.id,
    closed_reason: null,
    texts: [],
    created_at: 500,
    closed_at: null,
    ...overrides,
  });

  afterEach(() => {
    clearDrafts();
    setLocale("en");
  });

  it("renders ConversationListPane rows with 2 and more than 2 to_ids", () => {
    const qTwo = makeMultiQuestion({ id: "q-two", body: "Two receivers?" });
    const qFour = makeMultiQuestion({ id: "q-four", body: "Four receivers?" });
    const items: Conversation[] = [
      {
        id: qTwo.id,
        type: "question",
        question: qTwo,
        issue: null,
        project_id: project.id,
        from_id: bot.id,
        to_id: nora.id,
        to_ids: [nora.id, mia.id],
        text: qTwo.body,
        waits_since: qTwo.created_at,
        last_at: qTwo.created_at,
      },
      {
        id: qFour.id,
        type: "question",
        question: qFour,
        issue: null,
        project_id: project.id,
        from_id: bot.id,
        to_id: nora.id,
        to_ids: [nora.id, mia.id, alex.id, sam.id],
        text: qFour.body,
        waits_since: qFour.created_at,
        last_at: qFour.created_at,
      },
    ];
    renderWithClient(
      <ConversationListPane
        tabs={["you", "others", "finished"]}
        tab="you"
        onTabChange={vi.fn()}
        counts={{ you: 2, others: 0 }}
        items={items}
        selectedId={undefined}
        onSelect={vi.fn()}
        findUser={findUser}
        projectsById={projectsById}
        filtered={false}
        onClearFilters={vi.fn()}
        isPending={false}
        isError={false}
        error={null}
        onRetry={vi.fn()}
        hasNextPage={false}
        isFetchingNextPage={false}
        onLoadMore={vi.fn()}
      />,
    );

    const rowTwo = screen.getByRole("button", { name: /Two receivers\?/ });
    expect(within(rowTwo).getByText("Helper · Alex → Nora, Mia")).toBeInTheDocument();
    expect(within(rowTwo).queryByText(/^\+\d+$/)).not.toBeInTheDocument();

    const rowFour = screen.getByRole("button", { name: /Four receivers\?/ });
    const names = within(rowFour).getByText("Helper · Alex → Nora, Mia");
    const overflow = within(rowFour).getByText("+2");
    expect(names).toHaveClass("truncate");
    expect(overflow).toHaveClass("shrink-0");
    expect(names).not.toContainElement(overflow);
  });

  it("stays on a multi-receiver question after ask-back and keeps a later draft if another receiver settles it", async () => {
    const q1 = makeMultiQuestion({
      id: "q-multi-1",
      body: "First multi question?",
      wait_for: "one",
      receivers: [
        {
          user_id: nora.id,
          seen_at: 1000,
          seen_by: nora.id,
          answer: null,
          answered_by: null,
          answered_at: null,
          comment_id: null,
        },
        {
          user_id: mia.id,
          seen_at: null,
          seen_by: null,
          answer: null,
          answered_by: null,
          answered_at: null,
          comment_id: null,
        },
      ],
    });
    const q2 = makeMultiQuestion({
      id: "q-multi-2",
      body: "Second multi question?",
      wait_for: "one",
    });
    const q1Settled: Question = {
      ...q1,
      state: "answered",
      answer: "Yes",
      answered_by: mia.id,
      closed_at: 4000,
      receivers: [
        q1.receivers?.[0] ?? {
          user_id: nora.id,
          seen_at: 1000,
          seen_by: nora.id,
          answer: null,
          answered_by: null,
          answered_at: null,
          comment_id: null,
        },
        {
          user_id: mia.id,
          seen_at: 3500,
          seen_by: mia.id,
          answer: "Yes",
          answered_by: mia.id,
          answered_at: 4000,
          comment_id: null,
        },
      ],
    };
    let q1Current = q1;
    let q1Open = true;
    const itemOf = (q: Question): Conversation => ({
      id: q.id,
      type: "question",
      question: q,
      issue: null,
      project_id: project.id,
      from_id: bot.id,
      to_id: nora.id,
      to_ids: [nora.id, mia.id],
      text: q.body,
      waits_since: q.created_at,
      last_at: q.created_at,
    });
    const calls = mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ id: nora.id, name: nora.name }),
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [project],
      "GET /workspaces/workspace-1/people": allUsers,
      "GET /workspaces/workspace-1/members": memberPayload,
      "GET /workspaces/workspace-1/conversations": () => ({
        items: q1Open ? [itemOf(q1Current), itemOf(q2)] : [itemOf(q2)],
        counts: { you: q1Open ? 2 : 1, others: 0 },
        next: null,
      }),
      "GET /questions/q-multi-1": () => q1Current,
      "GET /questions/q-multi-2": q2,
      "POST /questions/q-multi-1/answer": () => {
        q1Current = {
          ...q1Current,
          texts: [
            {
              id: "t-ask-back",
              question_id: q1.id,
              author_id: nora.id,
              imported_name: null,
              body: "Which environment?",
              created_at: 2000,
            },
          ],
        };
        return q1Current;
      },
    });

    const user = userEvent.setup();
    const { queryClient } = renderApp("/w/acme/conversations?id=q-multi-1");
    const input = await screen.findByLabelText("Or in your own words");
    await user.type(input, "Which environment?");
    await user.click(screen.getByRole("button", { name: "Ask back" }));

    await waitFor(() => {
      expect(
        calls.some(
          (call) =>
            call.method === "POST" &&
            call.path === "/questions/q-multi-1/answer" &&
            JSON.stringify(call.body) ===
              JSON.stringify({ answer: "Which environment?", ask_back: true }),
        ),
      ).toBe(true);
    });
    // Must stay on q-multi-1 instead of moving to q-multi-2.
    expect(await screen.findByText("Which environment?")).toBeInTheDocument();
    expect(screen.getByLabelText("Or in your own words")).toBeInTheDocument();
    expect(
      screen.queryByRole("heading", { name: "Second multi question?" }),
    ).not.toBeInTheDocument();
    expect(screen.queryByText("Second multi question?", { selector: "p" })).not.toBeInTheDocument();

    const nextInput = screen.getByLabelText("Or in your own words");
    await user.type(nextInput, "Use EU tonight");

    q1Open = false;
    q1Current = q1Settled;
    await queryClient.invalidateQueries({
      queryKey: ["workspace", "workspace-1", "conversations"],
    });
    await queryClient.invalidateQueries({ queryKey: ["question", "q-multi-1"] });

    expect(
      await screen.findByText("This question changed while you were writing. Your text is kept:"),
    ).toBeInTheDocument();
    expect(screen.getByText("Use EU tonight")).toBeInTheDocument();
    expect(screen.getByText("Yes")).toBeInTheDocument();
  });

  it("shows the note form (and no answer form) to a second receiver who already answered", async () => {
    const q = makeMultiQuestion();
    mockApi({
      "GET /me": makeAccount({ id: mia.id, name: mia.name }),
      "GET /workspaces/ws-1/members": memberPayload,
      "GET /questions/q-multi": q,
    });
    renderWithClient(
      <Suspense>
        <ConversationDetailPane
          workspaceId="ws-1"
          workspaceSlug="acme"
          tab="others"
          conversationId={q.id}
          item={{
            id: q.id,
            type: "question",
            question: q,
            issue: null,
            project_id: project.id,
            from_id: bot.id,
            to_id: nora.id,
            to_ids: [nora.id, mia.id],
            text: q.body,
            waits_since: q.created_at,
            last_at: q.created_at,
          }}
          findUser={findUser}
          allUsers={allUsers}
          projectsById={projectsById}
          onBeforeSettle={vi.fn()}
          onSettled={vi.fn()}
        />
      </Suspense>,
    );

    expect(
      await screen.findByText("Waiting for everyone · 1 of 2 answered · You answered"),
    ).toBeInTheDocument();
    expect(screen.getByRole("list", { name: "Receivers" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Answer" })).not.toBeInTheDocument();
    expect(screen.getByLabelText("Add a message")).toBeInTheDocument();
  });

  it("shows receivers and answer form on the you tab for a waiting receiver", async () => {
    const q = makeMultiQuestion();
    mockApi({
      "GET /me": makeAccount({ id: nora.id, name: nora.name }),
      "GET /workspaces/ws-1/members": memberPayload,
      "GET /questions/q-multi": q,
    });
    renderWithClient(
      <Suspense>
        <ConversationDetailPane
          workspaceId="ws-1"
          workspaceSlug="acme"
          tab="you"
          conversationId={q.id}
          item={{
            id: q.id,
            type: "question",
            question: q,
            issue: null,
            project_id: project.id,
            from_id: bot.id,
            to_id: nora.id,
            to_ids: [nora.id, mia.id],
            text: q.body,
            waits_since: q.created_at,
            last_at: q.created_at,
          }}
          findUser={findUser}
          allUsers={allUsers}
          projectsById={projectsById}
          onBeforeSettle={vi.fn()}
          onSettled={vi.fn()}
        />
      </Suspense>,
    );

    expect(
      await screen.findByText("Waiting for everyone · 1 of 2 answered · Waits for you"),
    ).toBeInTheDocument();
    expect(screen.getByRole("list", { name: "Receivers" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Answer" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Ask back" })).toBeInTheDocument();
  });

  it("does not carry a kept correction draft from a settled question onto a non-correctable question", async () => {
    const noraAgent: MemberUser = {
      ...nora,
      id: "a-nora",
      name: "NoraBot",
      kind: "agent",
      owner_id: nora.id,
      owner_name: nora.name,
      email: null,
    };
    const usersWithAgent = [...allUsers, noraAgent];
    const membersWithAgent = usersWithAgent.map((user) => ({
      user,
      role: "member" as const,
      limited: false,
      project_ids: [],
    }));
    const qA = makeMultiQuestion({
      id: "q-settled-a",
      body: "Settled multi A?",
      state: "answered",
      answer: "US",
      answered_by: mia.id,
      closed_at: 4000,
      receivers: [
        {
          user_id: nora.id,
          seen_at: 1000,
          seen_by: nora.id,
          answer: "EU from bot",
          answered_by: noraAgent.id,
          answered_at: 2000,
          comment_id: null,
        },
        {
          user_id: mia.id,
          seen_at: 2500,
          seen_by: mia.id,
          answer: "US",
          answered_by: mia.id,
          answered_at: 4000,
          comment_id: null,
        },
      ],
    });
    const qB: Question = {
      ...makeMultiQuestion({
        id: "q-settled-b",
        body: "Settled single B?",
        state: "answered",
        answer: "Human answer B",
        answered_by: mia.id,
        closed_at: 5000,
      }),
      receivers: undefined,
      wait_for: undefined,
    };
    const itemOf = (q: Question, toIds: string[]): Conversation => ({
      id: q.id,
      type: "question",
      question: q,
      issue: null,
      project_id: project.id,
      from_id: bot.id,
      to_id: nora.id,
      to_ids: toIds,
      text: q.body,
      waits_since: null,
      last_at: q.closed_at ?? q.created_at,
    });
    writeDraft(`${nora.id}.correction.${qA.id}`, "Draft for A");
    mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ id: nora.id, name: nora.name }),
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [project],
      "GET /workspaces/workspace-1/people": usersWithAgent,
      "GET /workspaces/workspace-1/members": membersWithAgent,
      "GET /workspaces/workspace-1/conversations": {
        items: [itemOf(qA, [nora.id, mia.id]), itemOf(qB, [nora.id])],
        counts: { you: 0, others: 0 },
        next: null,
      },
      "GET /questions/q-settled-a": qA,
      "GET /questions/q-settled-b": qB,
    });

    const user = userEvent.setup();
    renderApp("/w/acme/conversations?tab=finished&id=q-settled-a");
    expect(await screen.findByLabelText("Corrected answer")).toHaveValue("Draft for A");

    await user.click(screen.getByRole("button", { name: /Settled single B\?/ }));
    expect(await screen.findByText("Human answer B")).toBeInTheDocument();
    expect(screen.queryByLabelText("Corrected answer")).not.toBeInTheDocument();
    expect(screen.queryByDisplayValue("Draft for A")).not.toBeInTheDocument();
    expect(screen.queryByText("Draft for A")).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /Settled multi A\?/ }));
    expect(await screen.findByLabelText("Corrected answer")).toHaveValue("Draft for A");
  });

  it("does not carry an open Use as correction seed onto another open question", async () => {
    const noraAgent: MemberUser = {
      ...nora,
      id: "a-nora",
      name: "NoraBot",
      kind: "agent",
      owner_id: nora.id,
      owner_name: nora.name,
      email: null,
    };
    const usersWithAgent = [...allUsers, noraAgent];
    const membersWithAgent = usersWithAgent.map((user) => ({
      user,
      role: "member" as const,
      limited: false,
      project_ids: [],
    }));
    const openRow = (id: string, body: string, botAnswer: string) =>
      makeMultiQuestion({
        id,
        body,
        receivers: [
          {
            user_id: nora.id,
            seen_at: 1000,
            seen_by: nora.id,
            answer: botAnswer,
            answered_by: noraAgent.id,
            answered_at: 2000,
            comment_id: null,
          },
          {
            user_id: mia.id,
            seen_at: null,
            seen_by: null,
            answer: null,
            answered_by: null,
            answered_at: null,
            comment_id: null,
          },
        ],
      });
    const qA = openRow("q-open-a", "Open multi A?", "Bot answer A");
    const qB = openRow("q-open-b", "Open multi B?", "Bot answer B");
    const itemOf = (q: Question): Conversation => ({
      id: q.id,
      type: "question",
      question: q,
      issue: null,
      project_id: project.id,
      from_id: bot.id,
      to_id: nora.id,
      to_ids: [nora.id, mia.id],
      text: q.body,
      waits_since: q.created_at,
      last_at: q.created_at,
    });
    writeDraft(`${nora.id}.answer.${qA.id}`, "Text from A");
    mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ id: nora.id, name: nora.name }),
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [project],
      "GET /workspaces/workspace-1/people": usersWithAgent,
      "GET /workspaces/workspace-1/members": membersWithAgent,
      "GET /workspaces/workspace-1/conversations": {
        items: [itemOf(qA), itemOf(qB)],
        counts: { you: 0, others: 2 },
        next: null,
      },
      "GET /questions/q-open-a": qA,
      "GET /questions/q-open-b": qB,
    });

    const user = userEvent.setup();
    renderApp("/w/acme/conversations?tab=others&id=q-open-a");
    await user.click(await screen.findByRole("button", { name: "Use as correction" }));
    expect(screen.getByLabelText("Corrected answer")).toHaveValue("Text from A");

    await user.click(screen.getByRole("button", { name: /Open multi B\?/ }));
    expect(await screen.findByText("Bot answer B")).toBeInTheDocument();
    expect(screen.queryByLabelText("Corrected answer")).not.toBeInTheDocument();
    expect(screen.queryByDisplayValue("Text from A")).not.toBeInTheDocument();
    expect(screen.queryByText("Text from A")).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /Open multi A\?/ }));
    expect(await screen.findByText("Bot answer A")).toBeInTheDocument();
    expect(screen.getByText("Text from A")).toBeInTheDocument();
    expect(
      screen.getByText("This question changed while you were writing. Your text is kept:"),
    ).toBeInTheDocument();
  });

  it("shows a kept note draft on a withdrawn question and avoids duplicating it where NoteForm stays visible", async () => {
    const qWithdrawn = makeMultiQuestion({
      id: "q-note-withdrawn",
      state: "withdrawn",
      closed_at: 4000,
    });
    writeDraft(`${mia.id}.note.${qWithdrawn.id}`, "Note before withdraw");
    mockApi({
      "GET /me": makeAccount({ id: mia.id, name: mia.name }),
      "GET /workspaces/ws-1/members": memberPayload,
      "GET /questions/q-note-withdrawn": qWithdrawn,
    });
    const view = renderWithClient(
      <Suspense>
        <ConversationDetailPane
          workspaceId="ws-1"
          workspaceSlug="acme"
          tab="finished"
          conversationId={qWithdrawn.id}
          item={{
            id: qWithdrawn.id,
            type: "question",
            question: qWithdrawn,
            issue: null,
            project_id: project.id,
            from_id: bot.id,
            to_id: nora.id,
            to_ids: [nora.id, mia.id],
            text: qWithdrawn.body,
            waits_since: null,
            last_at: qWithdrawn.closed_at ?? qWithdrawn.created_at,
          }}
          findUser={findUser}
          allUsers={allUsers}
          projectsById={projectsById}
          onBeforeSettle={vi.fn()}
          onSettled={vi.fn()}
        />
      </Suspense>,
    );

    expect(await screen.findByText("Note before withdraw")).toBeInTheDocument();
    expect(
      screen.getByText("This question changed while you were writing. Your text is kept:"),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Discard draft" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Add as message" })).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Add a message")).not.toBeInTheDocument();

    view.unmount();
    const qAnswered = makeMultiQuestion({
      id: "q-note-answered",
      state: "answered",
      answer: "Yes",
      answered_by: nora.id,
      closed_at: 4000,
    });
    writeDraft(`${mia.id}.note.${qAnswered.id}`, "Still editable note");
    mockApi({
      "GET /me": makeAccount({ id: mia.id, name: mia.name }),
      "GET /workspaces/ws-1/members": memberPayload,
      "GET /questions/q-note-answered": qAnswered,
    });
    renderWithClient(
      <Suspense>
        <ConversationDetailPane
          workspaceId="ws-1"
          workspaceSlug="acme"
          tab="finished"
          conversationId={qAnswered.id}
          item={{
            id: qAnswered.id,
            type: "question",
            question: qAnswered,
            issue: null,
            project_id: project.id,
            from_id: bot.id,
            to_id: nora.id,
            to_ids: [nora.id, mia.id],
            text: qAnswered.body,
            waits_since: null,
            last_at: qAnswered.closed_at ?? qAnswered.created_at,
          }}
          findUser={findUser}
          allUsers={allUsers}
          projectsById={projectsById}
          onBeforeSettle={vi.fn()}
          onSettled={vi.fn()}
        />
      </Suspense>,
    );

    expect(await screen.findByLabelText("Add a message")).toHaveValue("Still editable note");
    expect(screen.getAllByText("Still editable note")).toHaveLength(1);
    expect(
      screen.queryByText("This question changed while you were writing. Your text is kept:"),
    ).not.toBeInTheDocument();
  });
});
