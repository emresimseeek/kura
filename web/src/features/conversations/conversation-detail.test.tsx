import { screen } from "@testing-library/react";
import { Suspense } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { MemberUser, Project, Question } from "@/api/types";
import { setLocale } from "@/i18n";
import { makeAccount, makeProject, makeUser } from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { renderWithClient } from "@/test/render";
import { ConversationDetailPane, questionDeliveryText } from "./conversation-detail";
import { formatReceiverNames } from "./conversation-list";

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
    setLocale("en");
  });

  it("formats receiver names with +N when there are more than two", () => {
    expect(formatReceiverNames([nora.id, mia.id], findUser)).toBe("Nora, Mia");
    expect(formatReceiverNames([nora.id, mia.id, alex.id, sam.id], findUser)).toBe("Nora, Mia +2");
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
});
