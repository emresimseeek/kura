import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { NeedQuestion, NeedsYou, Question } from "@/api/types";
import { setLocale } from "@/i18n";
import { clearDrafts, readDraft, writeDraft } from "@/lib/drafts";
import {
  instance,
  makeAccount,
  makeIssue,
  makeProject,
  makeProjectDetail,
  makeUser,
  makeWorkspace,
} from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { renderApp } from "@/test/render";

const owner = makeUser({ id: "u-owner", name: "Nora" });
const other = makeUser({ id: "u-other", name: "Mia" });
const otherAgent = makeUser({ id: "a-mia", name: "Helper", kind: "agent" });
const ownAgent = makeUser({ id: "a-nora", name: "Lead", kind: "agent" });

function makeStandaloneQuestion(overrides: Partial<NeedQuestion> = {}): NeedQuestion {
  return {
    id: "q-standalone",
    issue_id: null,
    project_id: "project-1",
    kind: "question",
    asked_by: otherAgent.id,
    imported_name: null,
    body: "Which region should host the archive?",
    explanation: "Only one bucket is needed.",
    options: ["EU", "US"],
    state: "open",
    answer: null,
    approved: null,
    answered_by: null,
    answered_name: null,
    comment_id: null,
    for_person: true,
    to_user_id: owner.id,
    holds: false,
    waits_for_asker: false,
    seen_at: null,
    seen_by: null,
    closed_reason: null,
    texts: [],
    created_at: Date.UTC(2026, 0, 15, 9),
    closed_at: null,
    ...overrides,
  };
}

function setup(needs: NeedsYou, extra: Record<string, unknown> = {}) {
  return mockApi({
    "GET /instance": instance,
    "GET /me": makeAccount({ id: owner.id, name: owner.name }),
    "GET /workspaces": [makeWorkspace()],
    "GET /workspaces/workspace-1/projects": [
      makeProject({ id: "project-1", key: "NOVA", name: "Nova" }),
    ],
    "GET /workspaces/workspace-1/people": [owner, other, otherAgent, ownAgent],
    "GET /workspaces/workspace-1/members": [
      {
        user: {
          ...owner,
          owner_id: null,
          program_of: null,
          email: "nora@example.com",
          disabled_at: null,
          created_at: 1,
          updated_at: 1,
          paused_at: null,
          programs: [],
          suggested_name: null,
        },
        role: "owner",
        limited: false,
        project_ids: [],
      },
      {
        user: {
          ...other,
          owner_id: null,
          program_of: null,
          email: "mia@example.com",
          disabled_at: null,
          created_at: 1,
          updated_at: 1,
          paused_at: null,
          programs: [],
          suggested_name: null,
        },
        role: "member",
        limited: false,
        project_ids: [],
      },
      {
        user: {
          ...otherAgent,
          owner_id: other.id,
          owner_name: other.name,
          program_of: null,
          email: null,
          disabled_at: null,
          created_at: 1,
          updated_at: 1,
          paused_at: null,
          programs: [],
          suggested_name: null,
        },
        role: "member",
        limited: false,
        project_ids: [],
      },
      {
        user: {
          ...ownAgent,
          owner_id: owner.id,
          owner_name: owner.name,
          program_of: null,
          email: null,
          disabled_at: null,
          created_at: 1,
          updated_at: 1,
          paused_at: null,
          programs: [],
          suggested_name: null,
        },
        role: "member",
        limited: false,
        project_ids: [],
      },
    ],
    "GET /workspaces/workspace-1/needs-you": needs,
    "GET /projects/project-1": makeProjectDetail({ id: "project-1", key: "NOVA", name: "Nova" }),
    ...extra,
  });
}

afterEach(() => {
  clearDrafts();
  setLocale("en");
});

describe("Needs you questions", () => {
  it("lists standalone and non-holding issue questions and allows answering or asking back", async () => {
    const standalone = makeStandaloneQuestion();
    const onIssue = makeStandaloneQuestion({
      id: "q-issue",
      issue_id: "issue-12",
      project_id: null,
      issue_key: "NOVA-12",
      issue_title: "Export schedule",
      body: "Include weekends?",
      options: ["Yes", "No"],
    });
    const calls = setup(
      { total: 2, items: [], questions: [standalone, onIssue], github: [], agents: [] },
      {
        "POST /questions/q-standalone/answer": {
          ...standalone,
          waits_for_asker: true,
        },
        "POST /questions/q-issue/answer": {
          ...onIssue,
          state: "answered",
          answer: "Yes",
        },
      },
    );

    renderApp("/w/acme/needs-you");

    expect(await screen.findByText("Which region should host the archive?")).toBeInTheDocument();
    expect(screen.getByText("Include weekends?")).toBeInTheDocument();
    expect(screen.getByText("Export schedule")).toBeInTheDocument();
    expect(screen.getByText(/NOVA-12/)).toBeInTheDocument();

    const user = userEvent.setup();
    const inputs = screen.getAllByLabelText("Or in your own words");
    const firstInput = inputs[0];
    if (!firstInput) throw new Error("expected standalone answer textarea");
    await user.type(firstInput, "Is Frankfurt okay?");
    const askBackButtons = screen.getAllByRole("button", { name: "Ask back" });
    const firstAskBack = askBackButtons[0];
    if (!firstAskBack) throw new Error("expected ask back button");
    await user.click(firstAskBack);

    await waitFor(() => {
      expect(
        calls.some(
          (call) =>
            call.method === "POST" &&
            call.path === "/questions/q-standalone/answer" &&
            JSON.stringify(call.body) ===
              JSON.stringify({ answer: "Is Frankfurt okay?", ask_back: true }),
        ),
      ).toBe(true);
    });

    await user.click(screen.getByRole("button", { name: "Yes" }));
    await waitFor(() => {
      expect(
        calls.some(
          (call) =>
            call.method === "POST" &&
            call.path === "/questions/q-issue/answer" &&
            JSON.stringify(call.body) === JSON.stringify({ answer: "Yes" }),
        ),
      ).toBe(true);
    });
  });

  it("hides the answer field when asked back to someone else, and keeps it for own agent", async () => {
    const waitingOther = makeStandaloneQuestion({
      id: "q-other",
      asked_by: otherAgent.id,
      waits_for_asker: true,
      body: "Waiting on Mia side",
    });
    const waitingOwn = makeStandaloneQuestion({
      id: "q-own",
      asked_by: ownAgent.id,
      waits_for_asker: true,
      body: "Waiting on own agent",
    });
    setup({ total: 2, items: [], questions: [waitingOther, waitingOwn], github: [], agents: [] });

    renderApp("/w/acme/needs-you");

    expect(await screen.findByText("Waiting on Mia side")).toBeInTheDocument();
    expect(screen.getByText("Asked back — waits for the asker to reply")).toBeInTheDocument();
    expect(
      screen.getByText("Asked back — waits for your agent to reply. You can still answer."),
    ).toBeInTheDocument();
    // Only the own-agent question renders an answer textarea.
    expect(screen.getAllByLabelText("Or in your own words")).toHaveLength(1);
  });

  it("marks a visible question seen only when intersecting and visible", async () => {
    const listeners: IntersectionObserverCallback[] = [];
    class FakeObserver {
      constructor(cb: IntersectionObserverCallback) {
        listeners.push(cb);
      }
      observe() {}
      unobserve() {}
      disconnect() {}
    }
    vi.stubGlobal("IntersectionObserver", FakeObserver);
    const q = makeStandaloneQuestion({ id: "q-seen" });
    const calls = setup(
      { total: 1, items: [], questions: [q], github: [], agents: [] },
      {
        "POST /questions/q-seen/seen": {
          ...q,
          seen_at: Date.UTC(2026, 0, 15, 10),
          seen_by: owner.id,
        },
      },
    );

    renderApp("/w/acme/needs-you");
    expect(await screen.findByText("Which region should host the archive?")).toBeInTheDocument();
    expect(calls.some((call) => call.path === "/questions/q-seen/seen")).toBe(false);

    for (const cb of listeners) {
      cb([{ isIntersecting: true } as IntersectionObserverEntry], {} as IntersectionObserver);
    }
    await waitFor(() => {
      expect(
        calls.some((call) => call.method === "POST" && call.path === "/questions/q-seen/seen"),
      ).toBe(true);
    });
  });

  it("keeps the user's draft and shows the external answer when a question disappears", async () => {
    const q = makeStandaloneQuestion({ id: "q-race" });
    const answered: Question = {
      ...q,
      state: "answered",
      answer: "Use Frankfurt",
      answered_by: other.id,
      closed_at: Date.UTC(2026, 0, 15, 10),
    };
    let gone = false;
    mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ id: owner.id, name: owner.name }),
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [
        makeProject({ id: "project-1", key: "NOVA", name: "Nova" }),
      ],
      "GET /workspaces/workspace-1/people": [owner, other, otherAgent, ownAgent],
      "GET /workspaces/workspace-1/needs-you": () =>
        gone
          ? { total: 0, items: [], questions: [], github: [], agents: [] }
          : { total: 1, items: [], questions: [q], github: [], agents: [] },
      "GET /questions/q-race": answered,
    });

    const user = userEvent.setup();
    const { queryClient } = renderApp("/w/acme/needs-you");
    const input = await screen.findByLabelText("Or in your own words");
    await user.type(input, "Maybe Paris");

    gone = true;
    await queryClient.invalidateQueries({ queryKey: ["workspace", "workspace-1", "needs-you"] });

    expect(await screen.findByText("Use Frankfurt")).toBeInTheDocument();
    expect(screen.getByText("Maybe Paris")).toBeInTheDocument();
    expect(
      screen.getByText("This question changed while you were writing. Your text is kept:"),
    ).toBeInTheDocument();
  });

  it("shows all receivers and prior answers on a wait_for all question in Needs you", async () => {
    const at = Date.UTC(2026, 0, 15, 10);
    const r0 = {
      user_id: other.id,
      seen_at: at - 60_000,
      seen_by: other.id,
      answer: "EU looks right",
      answered_by: other.id,
      answered_at: at,
      comment_id: null,
    };
    const r1 = {
      user_id: owner.id,
      seen_at: null,
      seen_by: null,
      answer: null,
      answered_by: null,
      answered_at: null,
      comment_id: null,
    };
    const q = makeStandaloneQuestion({
      id: "q-multi-need",
      to_user_id: other.id,
      wait_for: "all",
      receivers: [r0, r1],
    });
    const calls = setup(
      { total: 1, items: [], questions: [q], github: [], agents: [] },
      {
        "POST /questions/q-multi-need/answer": {
          ...q,
          state: "answered",
          answer: "US",
          answered_by: owner.id,
          receivers: [
            r0,
            {
              ...r1,
              answer: "US",
              answered_by: owner.id,
              answered_at: at + 60_000,
            },
          ],
        },
      },
    );

    renderApp("/w/acme/needs-you");
    expect(
      await screen.findByText("Waiting for everyone · 1 of 2 answered · Waits for you"),
    ).toBeInTheDocument();
    expect(screen.getByRole("list", { name: "Receivers" })).toBeInTheDocument();
    expect(screen.getByText("EU looks right")).toBeInTheDocument();

    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "US" }));
    await waitFor(() => {
      expect(
        calls.some(
          (call) =>
            call.method === "POST" &&
            call.path === "/questions/q-multi-need/answer" &&
            JSON.stringify(call.body) === JSON.stringify({ answer: "US" }),
        ),
      ).toBe(true);
    });
  });

  it("keeps a draft when another receiver answers a wait_for one question after asking back", async () => {
    const r0 = {
      user_id: owner.id,
      seen_at: null,
      seen_by: null,
      answer: null,
      answered_by: null,
      answered_at: null,
      comment_id: null,
    };
    const r1 = {
      user_id: other.id,
      seen_at: null,
      seen_by: null,
      answer: null,
      answered_by: null,
      answered_at: null,
      comment_id: null,
    };
    const q = makeStandaloneQuestion({
      id: "q-multi-askback",
      to_user_id: owner.id,
      wait_for: "one",
      receivers: [r0, r1],
    });
    const afterAskBack: NeedQuestion = {
      ...q,
      texts: [
        {
          id: "t-ab",
          question_id: q.id,
          author_id: owner.id,
          imported_name: null,
          body: "Which region has capacity?",
          created_at: Date.UTC(2026, 0, 15, 9, 30),
        },
      ],
    };
    const settled: Question = {
      ...afterAskBack,
      state: "answered",
      answer: "Use EU",
      answered_by: other.id,
      closed_at: Date.UTC(2026, 0, 15, 10),
      receivers: [
        r0,
        {
          ...r1,
          answer: "Use EU",
          answered_by: other.id,
          answered_at: Date.UTC(2026, 0, 15, 10),
        },
      ],
    };
    let current: NeedQuestion = q;
    let gone = false;
    const calls = setup(
      { total: 1, items: [], questions: [q], github: [], agents: [] },
      {
        "GET /workspaces/workspace-1/needs-you": () =>
          gone
            ? { total: 0, items: [], questions: [], github: [], agents: [] }
            : { total: 1, items: [], questions: [current], github: [], agents: [] },
        "POST /questions/q-multi-askback/answer": () => {
          current = afterAskBack;
          return afterAskBack;
        },
        "GET /questions/q-multi-askback": settled,
      },
    );

    const user = userEvent.setup();
    const { queryClient } = renderApp("/w/acme/needs-you");
    const input = await screen.findByLabelText("Or in your own words");
    await user.type(input, "Which region has capacity?");
    await user.click(screen.getByRole("button", { name: "Ask back" }));

    await waitFor(() => {
      expect(
        calls.some(
          (call) =>
            call.method === "POST" &&
            call.path === "/questions/q-multi-askback/answer" &&
            JSON.stringify(call.body) ===
              JSON.stringify({ answer: "Which region has capacity?", ask_back: true }),
        ),
      ).toBe(true);
    });
    expect(await screen.findByText("Which region has capacity?")).toBeInTheDocument();

    const draftInput = screen.getByLabelText("Or in your own words");
    await user.type(draftInput, "Prefer US");

    gone = true;
    await queryClient.invalidateQueries({ queryKey: ["workspace", "workspace-1", "needs-you"] });

    expect(await screen.findByText("Use EU")).toBeInTheDocument();
    expect(screen.getByText("Prefer US")).toBeInTheDocument();
    expect(
      screen.getByText("This question changed while you were writing. Your text is kept:"),
    ).toBeInTheDocument();
  });

  it("offers Use as correction in KeptQuestionRow when own agent answers a wait_for all question", async () => {
    const at = Date.UTC(2026, 0, 15, 10);
    const r0 = {
      user_id: owner.id,
      seen_at: at - 60_000,
      seen_by: owner.id,
      answer: null,
      answered_by: null,
      answered_at: null,
      comment_id: null,
    };
    const r1 = {
      user_id: other.id,
      seen_at: null,
      seen_by: null,
      answer: null,
      answered_by: null,
      answered_at: null,
      comment_id: null,
    };
    const q = makeStandaloneQuestion({
      id: "q-all-kept",
      to_user_id: owner.id,
      wait_for: "all",
      receivers: [r0, r1],
    });
    const ownAgentAnswered: Question = {
      ...q,
      state: "open",
      receivers: [
        {
          ...r0,
          answer: "EU from Lead",
          answered_by: ownAgent.id,
          answered_at: at,
        },
        r1,
      ],
    };
    let gone = false;
    const calls = setup(
      { total: 1, items: [], questions: [q], github: [], agents: [] },
      {
        "GET /workspaces/workspace-1/needs-you": () =>
          gone
            ? { total: 0, items: [], questions: [], github: [], agents: [] }
            : { total: 1, items: [], questions: [q], github: [], agents: [] },
        "GET /questions/q-all-kept": ownAgentAnswered,
        "POST /questions/q-all-kept/answer": {
          ...ownAgentAnswered,
          receivers: [
            {
              ...r0,
              answer: "Maybe Paris",
              answered_by: owner.id,
              answered_at: at + 60_000,
            },
            r1,
          ],
        },
      },
    );

    const user = userEvent.setup();
    const { queryClient } = renderApp("/w/acme/needs-you");
    const input = await screen.findByLabelText("Or in your own words");
    await user.type(input, "Maybe Paris");

    gone = true;
    await queryClient.invalidateQueries({ queryKey: ["workspace", "workspace-1", "needs-you"] });

    expect(await screen.findByText("EU from Lead")).toBeInTheDocument();
    expect(
      screen.getAllByText("This question changed while you were writing. Your text is kept:"),
    ).toHaveLength(1);
    expect(screen.getByText("Maybe Paris")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Use as correction" }));
    expect(screen.getByLabelText("Corrected answer")).toHaveValue("Maybe Paris");
    await user.click(screen.getByRole("button", { name: "Save correction" }));
    await waitFor(() => {
      expect(
        calls.some(
          (call) =>
            call.method === "POST" &&
            call.path === "/questions/q-all-kept/answer" &&
            JSON.stringify(call.body) === JSON.stringify({ answer: "Maybe Paris" }),
        ),
      ).toBe(true);
    });
  });

  it("resets open correction state when another question replaces the open question on the same issue", async () => {
    const at = Date.UTC(2026, 0, 15, 10);
    const makeNeedQuestion = (id: string, body: string, botAnswer: string): Question => ({
      ...makeStandaloneQuestion({
        id,
        issue_id: "issue-1",
        project_id: "project-1",
        body,
        to_user_id: owner.id,
        wait_for: "all",
        receivers: [
          {
            user_id: owner.id,
            seen_at: at - 60_000,
            seen_by: owner.id,
            answer: botAnswer,
            answered_by: ownAgent.id,
            answered_at: at,
            comment_id: null,
          },
          {
            user_id: other.id,
            seen_at: null,
            seen_by: null,
            answer: null,
            answered_by: null,
            answered_at: null,
            comment_id: null,
          },
        ],
      }),
    });
    const qA = makeNeedQuestion("q-ny-a", "Need question A?", "Bot answer A");
    const qB = makeNeedQuestion("q-ny-b", "Need question B?", "Bot answer B");
    const issue = {
      id: "issue-1",
      project_id: "project-1",
      key: "NOVA-1",
      number: 1,
      title: "Shared issue",
      priority: "medium" as const,
      status_id: "status-1",
      type_id: "type-1",
      assignee_id: ownAgent.id,
      reporter_id: owner.id,
      parent_id: null,
      epic_id: null,
      sprint_id: null,
      rank: "a0",
      estimate: null,
      start_date: null,
      due_date: null,
      label_ids: [],
      release_ids: [],
      agent_state: "waiting" as const,
      agent_seen_at: at,
      created_at: at - 120_000,
      updated_at: at,
      archived_at: null,
      deleted_at: null,
    };
    let currentQ = qA;
    writeDraft(`${owner.id}.answer.${qA.id}`, "Correction for A");
    setup(
      { total: 1, items: [], questions: [], github: [], agents: [] },
      {
        "GET /workspaces/workspace-1/needs-you": () => ({
          total: 1,
          items: [
            {
              reason: "question" as const,
              issue,
              question: currentQ,
              since: currentQ.created_at,
            },
          ],
          questions: [],
          github: [],
          agents: [],
        }),
      },
    );

    const user = userEvent.setup();
    const { queryClient } = renderApp("/w/acme/needs-you");
    await user.click(await screen.findByRole("button", { name: "Use as correction" }));
    expect(screen.getByLabelText("Corrected answer")).toHaveValue("Correction for A");

    currentQ = qB;
    await queryClient.invalidateQueries({ queryKey: ["workspace", "workspace-1", "needs-you"] });

    const answerB = await screen.findByText("Bot answer B");
    const rowB = answerB.closest("[data-issue-item]");
    if (!(rowB instanceof HTMLElement)) throw new Error("expected NeedRow for question B");
    expect(within(rowB).queryByLabelText("Corrected answer")).not.toBeInTheDocument();
    expect(within(rowB).queryByDisplayValue("Correction for A")).not.toBeInTheDocument();
    expect(within(rowB).queryByText("Correction for A")).not.toBeInTheDocument();
  });

  it("keeps an unsent note and offers to add it as a message when the question ends", async () => {
    const at = Date.UTC(2026, 0, 15, 10);
    const r0 = {
      user_id: owner.id,
      seen_at: at - 60_000,
      seen_by: owner.id,
      answer: "EU looks right",
      answered_by: owner.id,
      answered_at: at,
      comment_id: null,
    };
    const r1 = {
      user_id: other.id,
      seen_at: null,
      seen_by: null,
      answer: null,
      answered_by: null,
      answered_at: null,
      comment_id: null,
    };
    const q = makeStandaloneQuestion({
      id: "q-note-kept",
      to_user_id: owner.id,
      wait_for: "all",
      receivers: [r0, r1],
    });
    const answered: Question = {
      ...q,
      state: "answered",
      answer: "US",
      answered_by: other.id,
      closed_at: at + 60_000,
      receivers: [
        r0,
        {
          ...r1,
          answer: "US",
          answered_by: other.id,
          answered_at: at + 60_000,
        },
      ],
    };
    let gone = false;
    const calls = setup(
      { total: 1, items: [], questions: [q], github: [], agents: [] },
      {
        "GET /workspaces/workspace-1/needs-you": () =>
          gone
            ? { total: 0, items: [], questions: [], github: [], agents: [] }
            : { total: 1, items: [], questions: [q], github: [], agents: [] },
        "GET /questions/q-note-kept": answered,
        "POST /questions/q-note-kept/note": {
          ...answered,
          texts: [
            {
              id: "t-note",
              question_id: q.id,
              author_id: owner.id,
              imported_name: null,
              body: "Also check EU latency",
              created_at: at + 120_000,
            },
          ],
        },
      },
    );

    const user = userEvent.setup();
    const { queryClient } = renderApp("/w/acme/needs-you");
    const input = await screen.findByLabelText("Add a message");
    await user.type(input, "Also check EU latency");

    gone = true;
    await queryClient.invalidateQueries({ queryKey: ["workspace", "workspace-1", "needs-you"] });

    expect(
      await screen.findByText("This question changed while you were writing. Your text is kept:"),
    ).toBeInTheDocument();
    expect(screen.getAllByText("Also check EU latency")).toHaveLength(1);
    expect(screen.getByRole("button", { name: "Discard draft" })).toBeInTheDocument();

    await user.click(await screen.findByRole("button", { name: "Add as message" }));
    await waitFor(() => {
      expect(
        calls.some(
          (call) =>
            call.method === "POST" &&
            call.path === "/questions/q-note-kept/note" &&
            JSON.stringify(call.body) === JSON.stringify({ text: "Also check EU latency" }),
        ),
      ).toBe(true);
    });
    await waitFor(() => {
      expect(screen.queryByText("Also check EU latency")).not.toBeInTheDocument();
    });
  });

  it("does not keep a question when its note was sent, but keeps a later unsent note", async () => {
    const at = Date.UTC(2026, 0, 15, 10);
    const rOwner = {
      user_id: owner.id,
      seen_at: at - 60_000,
      seen_by: owner.id,
      answer: "EU works",
      answered_by: owner.id,
      answered_at: at,
      comment_id: null,
    };
    const rOther = {
      user_id: other.id,
      seen_at: null,
      seen_by: null,
      answer: null,
      answered_by: null,
      answered_at: null,
      comment_id: null,
    };
    const makeAnsweredAllQuestion = (id: string, body: string): Question => ({
      ...makeStandaloneQuestion({
        id,
        body,
        to_user_id: owner.id,
        wait_for: "all",
        receivers: [rOwner, rOther],
      }),
    });
    const qSent = makeAnsweredAllQuestion("q-note-sent", "Question whose note is sent?");
    const qIssue = {
      ...makeAnsweredAllQuestion("q-note-second", "Issue question with second note?"),
      issue_id: "issue-note-1",
    };
    const issue = {
      id: "issue-note-1",
      project_id: "project-1",
      key: "NOVA-9",
      number: 9,
      title: "Archive latency",
      priority: "medium" as const,
      status_id: "status-1",
      type_id: "type-1",
      assignee_id: ownAgent.id,
      reporter_id: owner.id,
      parent_id: null,
      epic_id: null,
      sprint_id: null,
      rank: "a0",
      estimate: null,
      start_date: null,
      due_date: null,
      label_ids: [],
      release_ids: [],
      agent_state: "waiting" as const,
      agent_seen_at: at,
      created_at: at - 120_000,
      updated_at: at,
      archived_at: null,
      deleted_at: null,
    };
    let sentGone = false;
    let issueGone = false;
    let releasePeople: (() => void) | undefined;
    let holdPeopleRefresh = false;
    const basePeople = [owner, other, otherAgent, ownAgent];
    const calls = setup(
      { total: 2, items: [], questions: [], github: [], agents: [] },
      {
        "GET /workspaces/workspace-1/people": () => {
          if (!holdPeopleRefresh) return basePeople;
          holdPeopleRefresh = false;
          return new Promise<typeof basePeople>((resolve) => {
            releasePeople = () => resolve(basePeople);
          });
        },
        "GET /workspaces/workspace-1/needs-you": () => ({
          total: (sentGone ? 0 : 1) + (issueGone ? 0 : 1),
          items: issueGone
            ? []
            : [
                {
                  reason: "question" as const,
                  issue,
                  question: qIssue,
                  since: qIssue.created_at,
                },
              ],
          questions: sentGone ? [] : [qSent],
          github: [],
          agents: [],
        }),
        "POST /questions/q-note-sent/note": () => {
          sentGone = true;
          holdPeopleRefresh = true;
          return {
            ...qSent,
            texts: [
              {
                id: "t-sent",
                question_id: qSent.id,
                author_id: owner.id,
                imported_name: null,
                body: "Already sent note",
                created_at: at + 30_000,
              },
            ],
          };
        },
        "POST /questions/q-note-second/note": {
          ...qIssue,
          texts: [
            {
              id: "t-first",
              question_id: qIssue.id,
              author_id: owner.id,
              imported_name: null,
              body: "First note",
              created_at: at + 30_000,
            },
          ],
        },
        "GET /questions/q-note-second": {
          ...qIssue,
          state: "answered",
          answer: "US",
          answered_by: other.id,
          closed_at: at + 60_000,
          receivers: [
            rOwner,
            {
              ...rOther,
              answer: "US",
              answered_by: other.id,
              answered_at: at + 60_000,
            },
          ],
        },
      },
    );

    const user = userEvent.setup();
    const { queryClient } = renderApp("/w/acme/needs-you");
    expect(await screen.findByText("Question whose note is sent?")).toBeInTheDocument();

    const sentRow = screen
      .getByText("Question whose note is sent?")
      .closest("[data-need-question-id]");
    if (!(sentRow instanceof HTMLElement)) throw new Error("expected row for q-note-sent");
    await user.type(within(sentRow).getByLabelText("Add a message"), "Already sent note");
    await user.click(within(sentRow).getByRole("button", { name: "Add" }));

    await waitFor(() => {
      expect(
        calls.some(
          (call) =>
            call.method === "POST" &&
            call.path === "/questions/q-note-sent/note" &&
            JSON.stringify(call.body) === JSON.stringify({ text: "Already sent note" }),
        ),
      ).toBe(true);
    });
    await waitFor(() => {
      expect(screen.queryByText("Question whose note is sent?")).not.toBeInTheDocument();
    });
    expect(screen.queryByText("Already sent note")).not.toBeInTheDocument();
    expect(
      screen.queryByText("This question changed while you were writing. Your text is kept:"),
    ).not.toBeInTheDocument();
    releasePeople?.();

    // Sending an earlier note must not hide a newer unsent note if the question ends later.
    const issueRow = screen
      .getByText("Issue question with second note?")
      .closest("[data-issue-item]");
    if (!(issueRow instanceof HTMLElement)) throw new Error("expected row for q-note-second");
    await user.type(within(issueRow).getByLabelText("Add a message"), "First note");
    await user.click(within(issueRow).getByRole("button", { name: "Add" }));
    await waitFor(() => {
      expect(
        calls.some(
          (call) =>
            call.method === "POST" &&
            call.path === "/questions/q-note-second/note" &&
            JSON.stringify(call.body) === JSON.stringify({ text: "First note" }),
        ),
      ).toBe(true);
    });
    await waitFor(() => {
      expect(within(issueRow).getByLabelText("Add a message")).toHaveValue("");
    });

    await user.type(within(issueRow).getByLabelText("Add a message"), "Second unsent note");
    issueGone = true;
    await queryClient.invalidateQueries({ queryKey: ["workspace", "workspace-1", "needs-you"] });

    expect(
      await screen.findByText("This question changed while you were writing. Your text is kept:"),
    ).toBeInTheDocument();
    expect(screen.getByText("Second unsent note")).toBeInTheDocument();
  });

  it("keeps an unsent note when a wait_for all question ends after answering it on this page", async () => {
    const at = Date.UTC(2026, 0, 15, 10);
    const rOwnerOpen = {
      user_id: owner.id,
      seen_at: at - 60_000,
      seen_by: owner.id,
      answer: null,
      answered_by: null,
      answered_at: null,
      comment_id: null,
    };
    const rOwnerAnswered = {
      ...rOwnerOpen,
      answer: "EU works",
      answered_by: owner.id,
      answered_at: at,
    };
    const rOtherOpen = {
      user_id: other.id,
      seen_at: null,
      seen_by: null,
      answer: null,
      answered_by: null,
      answered_at: null,
      comment_id: null,
    };
    const qOpen = makeStandaloneQuestion({
      id: "q-note-after-answer",
      issue_id: "issue-note-after",
      to_user_id: owner.id,
      wait_for: "all",
      holds: true,
      receivers: [rOwnerOpen, rOtherOpen],
    });
    const qAfterOwnAnswer: Question = {
      ...qOpen,
      receivers: [rOwnerAnswered, rOtherOpen],
    };
    const qSettled: Question = {
      ...qOpen,
      state: "answered",
      answer: "US",
      answered_by: other.id,
      closed_at: at + 60_000,
      receivers: [
        rOwnerAnswered,
        {
          ...rOtherOpen,
          answer: "US",
          answered_by: other.id,
          answered_at: at + 60_000,
        },
      ],
    };
    const issue = {
      id: "issue-note-after",
      project_id: "project-1",
      key: "NOVA-10",
      number: 10,
      title: "Region failover",
      priority: "medium" as const,
      status_id: "status-1",
      type_id: "type-1",
      assignee_id: ownAgent.id,
      reporter_id: owner.id,
      parent_id: null,
      epic_id: null,
      sprint_id: null,
      rank: "a0",
      estimate: null,
      start_date: null,
      due_date: null,
      label_ids: [],
      release_ids: [],
      agent_state: "waiting" as const,
      agent_seen_at: at,
      created_at: at - 120_000,
      updated_at: at,
      archived_at: null,
      deleted_at: null,
    };
    let currentQ: Question = qOpen;
    let gone = false;
    const calls = setup(
      { total: 1, items: [], questions: [], github: [], agents: [] },
      {
        "GET /workspaces/workspace-1/needs-you": () =>
          gone
            ? { total: 0, items: [], questions: [], github: [], agents: [] }
            : {
                total: 1,
                items: [
                  {
                    reason: "question" as const,
                    issue,
                    question: currentQ,
                    since: currentQ.created_at,
                  },
                ],
                questions: [],
                github: [],
                agents: [],
              },
        "POST /questions/q-note-after-answer/answer": () => {
          currentQ = qAfterOwnAnswer;
          return qAfterOwnAnswer;
        },
        "GET /questions/q-note-after-answer": qSettled,
      },
    );

    const user = userEvent.setup();
    const { queryClient } = renderApp("/w/acme/needs-you");
    await user.type(await screen.findByLabelText("Or in your own words"), "EU works");
    await user.click(screen.getByRole("button", { name: "Answer" }));

    await waitFor(() => {
      expect(
        calls.some(
          (call) =>
            call.method === "POST" &&
            call.path === "/questions/q-note-after-answer/answer" &&
            JSON.stringify(call.body) === JSON.stringify({ answer: "EU works" }),
        ),
      ).toBe(true);
    });
    // Waiting for the answer draft to clear guarantees Answers' .then() ran onAnswered too.
    await waitFor(() => {
      expect(readDraft<string>(`${owner.id}.answer.q-note-after-answer`)).toBeNull();
    });

    const noteInput = await screen.findByLabelText("Add a message");
    await user.type(noteInput, "Unsent note after answering");

    gone = true;
    await queryClient.invalidateQueries({ queryKey: ["workspace", "workspace-1", "needs-you"] });

    expect(
      await screen.findByText("This question changed while you were writing. Your text is kept:"),
    ).toBeInTheDocument();
    expect(screen.getByText("Unsent note after answering")).toBeInTheDocument();
    expect(await screen.findByRole("button", { name: "Add as message" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Discard draft" })).toBeInTheDocument();
  });

  it("translates review limit detail and next step in Turkish", async () => {
    setLocale("tr");
    const at = Date.UTC(2026, 0, 15, 10);
    const issue = makeIssue({
      id: "issue-review-limit",
      project_id: "project-1",
      key: "NOVA-11",
      number: 11,
      title: "Review limit issue",
      priority: "medium",
      status_id: "status-1",
      type_id: "type-1",
      assignee_id: ownAgent.id,
      reporter_id: owner.id,
      agent_state: "waiting",
      agent_seen_at: at,
      created_at: at - 120_000,
      updated_at: at,
    });
    setup(
      {
        total: 1,
        items: [
          {
            reason: "waiting",
            issue,
            question: null,
            since: at,
            detail:
              "Review limit reached (3/3 reviews requesting changes); a manager can raise review rounds in project settings, or a person can reassign the issue or retry a waiting, failed, stopped, or canceled job",
            next_step: "Review the issue and decide how to continue",
          },
        ],
        questions: [],
        github: [],
        agents: [],
      },
      { "GET /me": makeAccount({ id: owner.id, name: owner.name, locale: "tr" }) },
    );

    renderApp("/w/acme/needs-you");
    expect(
      await screen.findByText(
        "Review sınırına ulaşıldı (3/3 değişiklik isteyen review); bir yönetici proje ayarlarında review turunu artırabilir ya da bir kişi issue'yu yeniden atayabilir veya bekleyen, fail olan, durdurulmuş ya da iptal edilmiş bir job'ı yeniden deneyebilir · Issue'yu inceleyip nasıl devam edileceğine karar ver",
      ),
    ).toBeInTheDocument();
  });

  it("shows a team_idle row on the Needs you screen linking to project agents", async () => {
    const at = Date.UTC(2026, 11, 30, 18, 30);
    setup({
      total: 0,
      items: [],
      questions: [],
      github: [],
      agents: [
        {
          kind: "team_idle",
          id: "project-1:u-owner",
          project_id: "project-1",
          agent_id: ownAgent.id,
          issue_id: "issue-4",
          issue_key: "NOVA-4",
          title: "NOVA",
          reason:
            "Free: Coder-1. NOVA-4 holds 3 issues; nothing works on it until 2026-12-31 14:00 UTC",
          next_step: "Remove order blockers, plan backlog work, or set team_idle_hold",
          since: at,
        },
      ],
    });

    renderApp("/w/acme/needs-you");

    const link = await screen.findByRole("link", { name: "Working agents idle in NOVA" });
    expect(link).toHaveAttribute("href", "/w/acme/p/NOVA/agents?view=list");
    expect(
      screen.getByText(
        "Free: Coder-1. NOVA-4 holds 3 issues; nothing works on it until 2026-12-31 14:00 UTC",
      ),
    ).toBeInTheDocument();
  });
});
