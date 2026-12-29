import { act, cleanup, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Suspense } from "react";
import { afterEach, expect, it, vi } from "vitest";
import type { Question } from "@/api/types";
import type { Lookup } from "@/features/issues/lookup";
import { setLocale } from "@/i18n";
import { clearDrafts, writeDraft } from "@/lib/drafts";
import { makeAccount, makeUser } from "@/test/fixtures";
import { mockApi, problem } from "@/test/mock-api";
import { renderWithClient } from "@/test/render";
import {
  Answers,
  ForPersonLine,
  OpenQuestion,
  PastQuestion,
  QuestionStateLine,
  QuestionTexts,
  useQuestionSeen,
} from "./question";

const nora = makeUser({ id: "u-nora", name: "Nora" });
const mia = makeUser({ id: "u-mia", name: "Mia" });
const alex = makeUser({ id: "u-alex", name: "Alex" });
const lead = makeUser({ id: "u-lead", name: "Lead", kind: "agent" });
const noraAgent = makeUser({ id: "a-nora", name: "NoraBot", kind: "agent" });

const users = new Map([
  [nora.id, nora],
  [mia.id, mia],
  [alex.id, alex],
  [lead.id, lead],
  [noraAgent.id, noraAgent],
]);

const memberList = [
  {
    user: {
      ...nora,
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
    role: "owner" as const,
    limited: false,
    project_ids: [],
  },
  {
    user: {
      ...mia,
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
    role: "member" as const,
    limited: false,
    project_ids: [],
  },
  {
    user: {
      ...alex,
      owner_id: null,
      program_of: null,
      email: "alex@example.com",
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
  },
  {
    user: {
      ...lead,
      owner_id: alex.id,
      owner_name: alex.name,
      program_of: null,
      email: null,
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
  },
  {
    user: {
      ...noraAgent,
      owner_id: nora.id,
      owner_name: nora.name,
      program_of: null,
      email: null,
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
  },
];

const lookup = {
  workspaceId: "ws-1",
  user: (id: string | null) => (id ? users.get(id) : undefined),
} as unknown as Lookup;

function show(
  meId: string,
  locale: "en" | "tr",
  question: { for_person?: boolean; passed_on_by?: string | null; to_user_id?: string | null },
) {
  cleanup();
  setLocale(locale);
  mockApi({ "GET /me": makeAccount({ id: meId, locale }) });
  renderWithClient(
    <Suspense>
      <ForPersonLine question={question} lookup={lookup} />
    </Suspense>,
  );
}

afterEach(() => {
  clearDrafts();
  setLocale("en");
});

it("shows whom a question waits for", async () => {
  show(mia.id, "en", { for_person: true, to_user_id: nora.id });
  expect(await screen.findByText("Waits for Nora")).toBeInTheDocument();
});

it("says waits for you to the named person", async () => {
  show(nora.id, "en", { for_person: true, to_user_id: nora.id });
  expect(await screen.findByText("Waits for you")).toBeInTheDocument();
});

it("combines passed on and named person on one line", async () => {
  show(mia.id, "en", { for_person: true, passed_on_by: lead.id, to_user_id: nora.id });
  expect(await screen.findByText("Waits for Nora, passed on by Lead")).toBeInTheDocument();
  show(nora.id, "en", { for_person: true, passed_on_by: lead.id, to_user_id: nora.id });
  expect(await screen.findByText("Waits for you, passed on by Lead")).toBeInTheDocument();
});

it("keeps the generic text when nobody is named", async () => {
  show(mia.id, "en", { for_person: true, to_user_id: null });
  expect(await screen.findByText("Marked for a person only.")).toBeInTheDocument();
});

function makeQuestion(overrides: Partial<Question> = {}): Question {
  return {
    id: "q-1",
    issue_id: null,
    project_id: "project-1",
    kind: "question",
    asked_by: lead.id,
    imported_name: null,
    body: "Which region?",
    explanation: "",
    options: ["EU", "US"],
    state: "open",
    answer: null,
    approved: null,
    answered_by: null,
    answered_name: null,
    comment_id: null,
    for_person: true,
    to_user_id: nora.id,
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

it("renders sent, seen, asked-back, answered, withdrawn, and closed reasons", () => {
  const seenAt = Date.UTC(2026, 0, 15, 10);
  const perspective = { waitsForAsker: false, isOwnAgentToMe: false, isAskerSide: false };
  setLocale("en");
  renderWithClient(
    <div>
      <QuestionStateLine question={makeQuestion()} lookup={lookup} perspective={perspective} />
      <QuestionStateLine
        question={makeQuestion({ seen_at: seenAt, seen_by: nora.id })}
        lookup={lookup}
        perspective={perspective}
      />
      <QuestionStateLine
        question={makeQuestion({ waits_for_asker: true })}
        lookup={lookup}
        perspective={{ waitsForAsker: true, isOwnAgentToMe: false, isAskerSide: true }}
      />
      <QuestionStateLine
        question={makeQuestion({ state: "answered", answered_by: mia.id })}
        lookup={lookup}
        perspective={perspective}
      />
      <QuestionStateLine
        question={makeQuestion({ state: "withdrawn" })}
        lookup={lookup}
        perspective={perspective}
      />
      <QuestionStateLine
        question={makeQuestion({ state: "closed", closed_reason: "issue_finished" })}
        lookup={lookup}
        perspective={perspective}
      />
    </div>,
  );
  expect(screen.getByText("Sent")).toBeInTheDocument();
  expect(screen.getByText(/Seen by Nora/)).toBeInTheDocument();
  expect(screen.getByText("Asked back — waits for your reply")).toBeInTheDocument();
  expect(screen.getByText("Answered by Mia")).toBeInTheDocument();
  expect(screen.getByText("Withdrawn")).toBeInTheDocument();
  expect(screen.getByText("Closed — issue finished")).toBeInTheDocument();
});

it("renders follow-up texts in order and keeps draft on 409 wrong_state", async () => {
  setLocale("en");
  const q = makeQuestion({
    texts: [
      {
        id: "t1",
        question_id: "q-1",
        author_id: mia.id,
        imported_name: null,
        body: "First follow-up",
        created_at: 1_000,
      },
      {
        id: "t2",
        question_id: "q-1",
        author_id: nora.id,
        imported_name: null,
        body: "Second follow-up",
        created_at: 2_000,
      },
    ],
  });
  mockApi({
    "GET /me": makeAccount({ id: nora.id }),
    "POST /questions/q-1/answer": problem(409, "wrong_state"),
  });
  renderWithClient(
    <Suspense>
      <QuestionTexts texts={q.texts} workspaceId="ws-1" lookup={lookup} />
      <Answers question={q} canAskBack />
    </Suspense>,
  );

  expect(await screen.findByText("First follow-up")).toBeInTheDocument();
  expect(screen.getByText("Second follow-up")).toBeInTheDocument();

  const user = userEvent.setup();
  const input = await screen.findByLabelText("Or in your own words");
  await user.type(input, "My draft answer");
  await user.click(screen.getByRole("button", { name: "Answer" }));

  expect(
    await screen.findByText("This question already has an answer. Your text is kept."),
  ).toBeInTheDocument();
  expect(input).toHaveValue("My draft answer");
});

function SeenProbe() {
  const ref = useQuestionSeen(makeQuestion(), true);
  return <div ref={ref}>Question</div>;
}

it("calls POST /questions/{id}/seen only when visible and intersecting", async () => {
  const callbacks: IntersectionObserverCallback[] = [];
  class FakeObserver {
    constructor(cb: IntersectionObserverCallback) {
      callbacks.push(cb);
    }
    observe() {}
    unobserve() {}
    disconnect() {}
  }
  vi.stubGlobal("IntersectionObserver", FakeObserver);
  const calls = mockApi({
    "POST /questions/q-1/seen": makeQuestion({ seen_at: 5_000, seen_by: nora.id }),
  });

  renderWithClient(<SeenProbe />);
  expect(calls.some((call) => call.path === "/questions/q-1/seen")).toBe(false);

  for (const cb of callbacks) {
    cb([{ isIntersecting: true } as IntersectionObserverEntry], {} as IntersectionObserver);
  }
  await waitFor(() => {
    expect(
      calls.some((call) => call.method === "POST" && call.path === "/questions/q-1/seen"),
    ).toBe(true);
  });
});

it("renders an open question without options directly with the answer field and hides empty lists", async () => {
  setLocale("en");
  const q = makeQuestion({ id: "q-open", options: [] });
  const calls = mockApi({
    "GET /me": makeAccount({ id: nora.id }),
    "POST /questions/q-open/answer": makeQuestion({
      ...q,
      state: "answered",
      answer: "All good",
      answered_by: nora.id,
    }),
  });
  renderWithClient(
    <Suspense>
      <OpenQuestion question={q} lookup={lookup} writable />
    </Suspense>,
  );

  const input = await screen.findByLabelText("Your answer");
  expect(screen.queryByRole("list")).not.toBeInTheDocument();
  const user = userEvent.setup();
  await user.type(input, "All good");
  await user.click(screen.getByRole("button", { name: "Answer" }));

  await waitFor(() => {
    expect(calls.some((call) => call.path === "/questions/q-open/answer")).toBe(true);
  });

  cleanup();
  mockApi({ "GET /me": makeAccount({ id: mia.id }) });
  renderWithClient(
    <Suspense>
      <OpenQuestion question={q} lookup={lookup} writable={false} />
    </Suspense>,
  );
  await screen.findByText("Which region?");
  expect(screen.queryByRole("list")).not.toBeInTheDocument();
});

it("shows two receivers with wait_for one, marks seen for the second, and shows who answered what", async () => {
  setLocale("en");
  const seenAt = Date.UTC(2026, 0, 15, 10);
  const r0 = {
    user_id: nora.id,
    seen_at: seenAt - 60_000,
    seen_by: nora.id,
    answer: null,
    answered_by: null,
    answered_at: null,
    comment_id: null,
  };
  const r1 = {
    user_id: mia.id,
    seen_at: null,
    seen_by: null,
    answer: null,
    answered_by: null,
    answered_at: null,
    comment_id: null,
    delivery: { state: "no_session" as const, reason: "no_connection" as const },
  };
  const q = makeQuestion({
    id: "q-one-multi",
    to_user_id: nora.id,
    wait_for: "one",
    seen_at: seenAt - 60_000,
    seen_by: nora.id,
    receivers: [r0, r1],
  });

  const callbacks: IntersectionObserverCallback[] = [];
  class FakeObserver {
    constructor(cb: IntersectionObserverCallback) {
      callbacks.push(cb);
    }
    observe() {}
    unobserve() {}
    disconnect() {}
  }
  vi.stubGlobal("IntersectionObserver", FakeObserver);
  const calls = mockApi({
    "GET /me": makeAccount({ id: mia.id, name: mia.name }),
    "GET /workspaces/ws-1/members": memberList,
    "POST /questions/q-one-multi/seen": {
      ...q,
      receivers: [r0, { ...r1, seen_at: seenAt, seen_by: mia.id, delivery: null }],
    },
  });

  renderWithClient(
    <Suspense>
      <OpenQuestion question={q} lookup={lookup} writable />
    </Suspense>,
  );

  expect(
    await screen.findByText("First answer settles it for all 2 · Waits for you"),
  ).toBeInTheDocument();
  const list = screen.getByRole("list", { name: "Receivers" });
  expect(list).toBeInTheDocument();
  expect(
    screen.getByText(/The receiver has no connection that can reach this project/),
  ).toBeInTheDocument();
  // Second receiver can still answer and mark seen even though question.seen_at is already set.
  expect(screen.getByLabelText("Or in your own words")).toBeInTheDocument();

  for (const cb of callbacks) {
    cb([{ isIntersecting: true } as IntersectionObserverEntry], {} as IntersectionObserver);
  }
  await waitFor(() => {
    expect(
      calls.some((call) => call.method === "POST" && call.path === "/questions/q-one-multi/seen"),
    ).toBe(true);
  });

  cleanup();
  mockApi({
    "GET /me": makeAccount({ id: mia.id, name: mia.name }),
    "GET /workspaces/ws-1/members": memberList,
  });
  const settled = makeQuestion({
    ...q,
    state: "answered",
    answer: "Use EU",
    answered_by: nora.id,
    closed_at: seenAt + 60_000,
    receivers: [
      {
        user_id: nora.id,
        seen_at: seenAt - 60_000,
        seen_by: nora.id,
        answer: "Use EU",
        answered_by: nora.id,
        answered_at: seenAt + 60_000,
        comment_id: null,
      },
      {
        user_id: mia.id,
        seen_at: seenAt,
        seen_by: mia.id,
        answer: null,
        answered_by: null,
        answered_at: null,
        comment_id: null,
      },
    ],
  });
  const { PastQuestion } = await import("./question");
  renderWithClient(
    <Suspense>
      <PastQuestion question={settled} lookup={lookup} writable />
    </Suspense>,
  );

  const user = userEvent.setup();
  await user.click(await screen.findByRole("button", { name: "Answered by Nora" }));
  expect(screen.getByRole("list", { name: "Receivers" })).toBeInTheDocument();
  expect(screen.getAllByText("Use EU")).toHaveLength(1);
  expect(screen.getByText(/Not answered/)).toBeInTheDocument();
  expect(screen.getByText(/Seen by Mia/)).toBeInTheDocument();
});

it("handles three wait_for all receivers: one answered, own answered with note and agent correction, and not asked", async () => {
  setLocale("en");
  const at = Date.UTC(2026, 0, 15, 10);
  const r0 = {
    user_id: nora.id,
    seen_at: at - 60_000,
    seen_by: nora.id,
    answer: "EU works for me",
    answered_by: noraAgent.id,
    answered_at: at,
    comment_id: "c1",
  };
  const r1 = {
    user_id: mia.id,
    seen_at: at - 30_000,
    seen_by: mia.id,
    answer: null,
    answered_by: null,
    answered_at: null,
    comment_id: null,
  };
  const r2 = {
    user_id: alex.id,
    seen_at: null,
    seen_by: null,
    answer: null,
    answered_by: null,
    answered_at: null,
    comment_id: null,
  };
  const q = makeQuestion({
    id: "q-all-3",
    issue_id: "issue-1",
    to_user_id: nora.id,
    wait_for: "all",
    receivers: [r0, r1, r2],
  });

  // 1. Mia has not answered yet: sees progress, Nora's answer, and her own answer form + Ask back.
  mockApi({
    "GET /me": makeAccount({ id: mia.id, name: mia.name }),
    "GET /workspaces/ws-1/members": memberList,
  });
  renderWithClient(
    <Suspense>
      <OpenQuestion question={q} lookup={lookup} writable />
    </Suspense>,
  );
  expect(
    await screen.findByText("Waiting for everyone · 1 of 3 answered · Waits for you"),
  ).toBeInTheDocument();
  expect(screen.getByText("EU works for me")).toBeInTheDocument();
  expect(screen.getByText(/Answered by NoraBot/)).toBeInTheDocument();
  expect(screen.getByText(/Seen by Mia/)).toBeInTheDocument();
  expect(screen.getByLabelText("Or in your own words")).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Ask back" })).toBeInTheDocument();

  // 2. Nora already answered via her agent while others are missing: answer field gone, note form shown, correction allowed.
  cleanup();
  const calls = mockApi({
    "GET /me": makeAccount({ id: nora.id, name: nora.name }),
    "GET /workspaces/ws-1/people": [...users.values()],
    "GET /workspaces/ws-1/members": memberList,
    "POST /questions/q-all-3/answer": {
      ...q,
      receivers: [{ ...r0, answer: "US actually", answered_by: nora.id }, r1, r2],
    },
  });
  renderWithClient(
    <Suspense>
      <OpenQuestion question={q} lookup={lookup} writable />
    </Suspense>,
  );
  expect(
    await screen.findByText("Waiting for everyone · 1 of 3 answered · You answered"),
  ).toBeInTheDocument();
  expect(screen.queryByLabelText("Or in your own words")).not.toBeInTheDocument();
  expect(screen.getByLabelText("Add a message")).toBeInTheDocument();

  const user = userEvent.setup();
  await user.click(await screen.findByRole("button", { name: "Correct answer" }));
  const corrInput = screen.getByLabelText("Corrected answer");
  await user.type(corrInput, "US actually");
  await user.click(screen.getByRole("button", { name: "Save correction" }));
  await waitFor(() => {
    expect(
      calls.some(
        (c) =>
          c.method === "POST" &&
          c.path === "/questions/q-all-3/answer" &&
          (c.body as { answer?: string })?.answer === "US actually",
      ),
    ).toBe(true);
  });

  // 3. Unasked viewer on an issue sees no field and is pointed to comments.
  cleanup();
  const outsider = makeUser({ id: "u-out", name: "Sam" });
  mockApi({
    "GET /me": makeAccount({ id: outsider.id, name: outsider.name }),
    "GET /workspaces/ws-1/members": memberList,
  });
  renderWithClient(
    <Suspense>
      <OpenQuestion question={q} lookup={lookup} writable />
    </Suspense>,
  );
  expect(
    await screen.findByText(
      "Only the asked people can answer this question. Write a comment on the issue instead.",
    ),
  ).toBeInTheDocument();
  expect(screen.queryByLabelText("Or in your own words")).not.toBeInTheDocument();
  expect(screen.queryByLabelText("Add a message")).not.toBeInTheDocument();

  // 4. Unasked viewer on a standalone question in Turkish sees the standalone notice.
  cleanup();
  setLocale("tr");
  mockApi({
    "GET /me": makeAccount({ id: outsider.id, name: outsider.name, locale: "tr" }),
    "GET /workspaces/ws-1/members": memberList,
  });
  renderWithClient(
    <Suspense>
      <OpenQuestion question={{ ...q, issue_id: null }} lookup={lookup} writable />
    </Suspense>,
  );
  expect(
    await screen.findByText("Bu soruyu yalnızca sorulan kişiler yanıtlayabilir."),
  ).toBeInTheDocument();
  expect(screen.getByRole("list", { name: "Alıcılar" })).toBeInTheDocument();
});

it("keeps a draft visible on an open wait_for all question answered by self elsewhere without a correction button", async () => {
  setLocale("en");
  const at = Date.UTC(2026, 0, 15, 10);
  const q = makeQuestion({
    id: "q-all-self-answered",
    to_user_id: nora.id,
    wait_for: "all",
    receivers: [
      {
        user_id: nora.id,
        seen_at: at - 60_000,
        seen_by: nora.id,
        answer: "EU from phone",
        answered_by: nora.id,
        answered_at: at,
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
  writeDraft(`${nora.id}.answer.${q.id}`, "Desktop draft");
  mockApi({
    "GET /me": makeAccount({ id: nora.id, name: nora.name }),
    "GET /workspaces/ws-1/people": [...users.values()],
    "GET /workspaces/ws-1/members": memberList,
  });

  renderWithClient(
    <Suspense>
      <OpenQuestion question={q} lookup={lookup} writable />
    </Suspense>,
  );

  expect(await screen.findByText("EU from phone")).toBeInTheDocument();
  expect(screen.getByLabelText("Add a message")).toBeInTheDocument();
  expect(
    screen.getByText("This question changed while you were writing. Your text is kept:"),
  ).toBeInTheDocument();
  expect(screen.getByText("Desktop draft")).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Discard draft" })).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Use as correction" })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Correct answer" })).not.toBeInTheDocument();
});

it("preserves an in-progress wait_for all correction draft when the last receiver answers or closes", async () => {
  setLocale("en");
  const at = Date.UTC(2026, 0, 15, 10);
  const r0 = {
    user_id: nora.id,
    seen_at: at - 60_000,
    seen_by: nora.id,
    answer: "EU from bot",
    answered_by: noraAgent.id,
    answered_at: at,
    comment_id: null,
  };
  const openQ = makeQuestion({
    id: "q-all-corr-draft",
    issue_id: "issue-1",
    to_user_id: nora.id,
    wait_for: "all",
    receivers: [
      r0,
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
  const settledQ = makeQuestion({
    ...openQ,
    state: "answered",
    answer: "US",
    answered_by: mia.id,
    closed_at: at + 60_000,
    receivers: [
      r0,
      {
        user_id: mia.id,
        seen_at: at + 30_000,
        seen_by: mia.id,
        answer: "US",
        answered_by: mia.id,
        answered_at: at + 60_000,
        comment_id: null,
      },
    ],
  });
  mockApi({
    "GET /me": makeAccount({ id: nora.id, name: nora.name }),
    "GET /workspaces/ws-1/people": [...users.values()],
    "GET /workspaces/ws-1/members": memberList,
  });

  const user = userEvent.setup();
  renderWithClient(
    <Suspense>
      <OpenQuestion question={openQ} lookup={lookup} writable />
    </Suspense>,
  );
  await user.click(await screen.findByRole("button", { name: "Correct answer" }));
  await user.type(screen.getByLabelText("Corrected answer"), "Actually US");

  // Transition to PastQuestion once the last receiver answers.
  cleanup();
  mockApi({
    "GET /me": makeAccount({ id: nora.id, name: nora.name }),
    "GET /workspaces/ws-1/people": [...users.values()],
    "GET /workspaces/ws-1/members": memberList,
  });
  renderWithClient(
    <Suspense>
      <PastQuestion question={settledQ} lookup={lookup} writable />
    </Suspense>,
  );
  expect(await screen.findByLabelText("Corrected answer")).toHaveValue("Actually US");

  // Cancelling keeps the draft visible via KeptDraftNotice and lets the user resume it.
  await user.click(screen.getByRole("button", { name: "Cancel" }));
  expect(
    await screen.findByText("This question changed while you were writing. Your text is kept:"),
  ).toBeInTheDocument();
  expect(screen.getByText("Actually US")).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "Use as correction" }));
  expect(screen.getByLabelText("Corrected answer")).toHaveValue("Actually US");

  // If the question instead closed while writing, PastQuestion expands and shows discard only.
  cleanup();
  mockApi({
    "GET /me": makeAccount({ id: nora.id, name: nora.name }),
    "GET /workspaces/ws-1/people": [...users.values()],
    "GET /workspaces/ws-1/members": memberList,
  });
  renderWithClient(
    <Suspense>
      <PastQuestion
        question={{
          ...openQ,
          state: "closed",
          closed_reason: "issue_finished",
          closed_at: at + 60_000,
        }}
        lookup={lookup}
        writable
      />
    </Suspense>,
  );
  expect(await screen.findByText("Actually US")).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Discard draft" })).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Use as correction" })).not.toBeInTheDocument();
});

it("shows reply mode to the asking agent's owner on a wait_for one issue question with an unanswered ask-back", async () => {
  setLocale("en");
  const baseReceivers = [
    {
      user_id: nora.id,
      seen_at: 1_000,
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
  ];
  const askedBack = makeQuestion({
    id: "q-one-reply",
    issue_id: "issue-1",
    asked_by: lead.id,
    to_user_id: nora.id,
    wait_for: "one",
    waits_for_asker: false,
    receivers: baseReceivers,
    texts: [
      {
        id: "t-1",
        question_id: "q-one-reply",
        author_id: nora.id,
        imported_name: null,
        body: "Which region is cheaper?",
        created_at: 2_000,
      },
    ],
  });
  const calls = mockApi({
    "GET /me": makeAccount({ id: alex.id, name: alex.name }),
    "GET /workspaces/ws-1/people": [...users.values()],
    "GET /workspaces/ws-1/members": memberList,
    "POST /questions/q-one-reply/answer": askedBack,
  });

  const user = userEvent.setup();
  renderWithClient(
    <Suspense>
      <OpenQuestion question={askedBack} lookup={lookup} writable />
    </Suspense>,
  );

  const replyField = await screen.findByLabelText("Your reply");
  expect(screen.queryByRole("button", { name: "EU" })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "US" })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Answer" })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Ask back" })).not.toBeInTheDocument();

  await user.type(replyField, "EU is cheaper");
  await user.click(screen.getByRole("button", { name: "Reply" }));
  await waitFor(() => {
    expect(
      calls.some(
        (call) =>
          call.method === "POST" &&
          call.path === "/questions/q-one-reply/answer" &&
          JSON.stringify(call.body) === JSON.stringify({ answer: "EU is cheaper", ask_back: true }),
      ),
    ).toBe(true);
  });

  // Once the asking side has replied, normal answer mode returns for the owner on an issue.
  cleanup();
  mockApi({
    "GET /me": makeAccount({ id: alex.id, name: alex.name }),
    "GET /workspaces/ws-1/people": [...users.values()],
    "GET /workspaces/ws-1/members": memberList,
  });
  renderWithClient(
    <Suspense>
      <OpenQuestion
        question={{
          ...askedBack,
          texts: [
            ...(askedBack.texts ?? []),
            {
              id: "t-2",
              question_id: "q-one-reply",
              author_id: alex.id,
              imported_name: null,
              body: "EU is cheaper",
              created_at: 3_000,
            },
          ],
        }}
        lookup={lookup}
        writable
      />
    </Suspense>,
  );
  expect(await screen.findByRole("button", { name: "EU" })).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Answer" })).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Ask back" })).toBeInTheDocument();
});

it("keeps a wait_for all correction form open after clearing a reopened draft", async () => {
  setLocale("en");
  const at = Date.UTC(2026, 0, 15, 10);
  const settledQ = makeQuestion({
    id: "q-all-clear-draft",
    issue_id: "issue-1",
    to_user_id: nora.id,
    wait_for: "all",
    state: "answered",
    answer: "US",
    answered_by: mia.id,
    closed_at: at + 60_000,
    receivers: [
      {
        user_id: nora.id,
        seen_at: at - 60_000,
        seen_by: nora.id,
        answer: "EU from bot",
        answered_by: noraAgent.id,
        answered_at: at,
        comment_id: null,
      },
      {
        user_id: mia.id,
        seen_at: at + 30_000,
        seen_by: mia.id,
        answer: "US",
        answered_by: mia.id,
        answered_at: at + 60_000,
        comment_id: null,
      },
    ],
  });
  writeDraft(`${nora.id}.correction.${settledQ.id}`, "Old correction");
  mockApi({
    "GET /me": makeAccount({ id: nora.id, name: nora.name }),
    "GET /workspaces/ws-1/people": [...users.values()],
    "GET /workspaces/ws-1/members": memberList,
  });

  const user = userEvent.setup();
  renderWithClient(
    <Suspense>
      <PastQuestion question={settledQ} lookup={lookup} writable />
    </Suspense>,
  );

  const corrInput = await screen.findByLabelText("Corrected answer");
  expect(corrInput).toHaveValue("Old correction");
  await user.clear(corrInput);
  expect(corrInput).toBeInTheDocument();
  await user.keyboard("New correction");
  expect(screen.getByLabelText("Corrected answer")).toHaveValue("New correction");

  // Also opens and stays latched when a correction draft appears after mounting.
  cleanup();
  clearDrafts();
  mockApi({
    "GET /me": makeAccount({ id: nora.id, name: nora.name }),
    "GET /workspaces/ws-1/people": [...users.values()],
    "GET /workspaces/ws-1/members": memberList,
  });
  renderWithClient(
    <Suspense>
      <PastQuestion question={settledQ} lookup={lookup} writable />
    </Suspense>,
  );
  await user.click(await screen.findByRole("button", { name: "Answered by all 2" }));
  expect(screen.queryByLabelText("Corrected answer")).not.toBeInTheDocument();

  act(() => {
    writeDraft(`${nora.id}.correction.${settledQ.id}`, "Late draft");
  });
  const lateInput = await screen.findByLabelText("Corrected answer");
  expect(lateInput).toHaveValue("Late draft");
  await user.clear(lateInput);
  await user.keyboard("Rewritten draft");
  expect(screen.getByLabelText("Corrected answer")).toHaveValue("Rewritten draft");
});

it("keeps a wait_for all note draft visible and sendable when the last receiver answers or the question closes", async () => {
  setLocale("en");
  const at = Date.UTC(2026, 0, 15, 10);
  const r0 = {
    user_id: nora.id,
    seen_at: at - 60_000,
    seen_by: nora.id,
    answer: "EU works",
    answered_by: nora.id,
    answered_at: at,
    comment_id: null,
  };
  const openQ = makeQuestion({
    id: "q-all-note-draft",
    issue_id: "issue-1",
    to_user_id: nora.id,
    wait_for: "all",
    receivers: [
      r0,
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
  const settledQ = makeQuestion({
    ...openQ,
    state: "answered",
    answer: "US works",
    answered_by: mia.id,
    closed_at: at + 60_000,
    receivers: [
      r0,
      {
        user_id: mia.id,
        seen_at: at + 30_000,
        seen_by: mia.id,
        answer: "US works",
        answered_by: mia.id,
        answered_at: at + 60_000,
        comment_id: null,
      },
    ],
  });
  const calls = mockApi({
    "GET /me": makeAccount({ id: nora.id, name: nora.name }),
    "GET /workspaces/ws-1/people": [...users.values()],
    "GET /workspaces/ws-1/members": memberList,
    "POST /questions/q-all-note-draft/note": {
      ...settledQ,
      texts: [
        {
          id: "t-note",
          question_id: settledQ.id,
          author_id: nora.id,
          imported_name: null,
          body: "Also check EU latency",
          created_at: at + 90_000,
        },
      ],
    },
  });

  const user = userEvent.setup();
  renderWithClient(
    <Suspense>
      <OpenQuestion question={openQ} lookup={lookup} writable />
    </Suspense>,
  );
  await user.type(await screen.findByLabelText("Add a message"), "Also check EU latency");

  // Once the last receiver answers, PastQuestion expands and keeps the note visible and sendable.
  cleanup();
  renderWithClient(
    <Suspense>
      <PastQuestion question={settledQ} lookup={lookup} writable />
    </Suspense>,
  );
  expect(
    await screen.findByText("This question changed while you were writing. Your text is kept:"),
  ).toBeInTheDocument();
  expect(screen.getByText("Also check EU latency")).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "Add as message" }));
  await waitFor(() => {
    expect(
      calls.some(
        (c) =>
          c.method === "POST" &&
          c.path === "/questions/q-all-note-draft/note" &&
          JSON.stringify(c.body) === JSON.stringify({ text: "Also check EU latency" }),
      ),
    ).toBe(true);
  });
  await waitFor(() => {
    expect(screen.queryByText("Also check EU latency")).not.toBeInTheDocument();
  });

  // Closed questions also expand PastQuestion and keep the note sendable.
  cleanup();
  const closedQ = makeQuestion({
    ...openQ,
    id: "q-all-note-closed",
    state: "closed",
    closed_reason: "issue_finished",
    closed_at: at + 60_000,
  });
  writeDraft(`${nora.id}.note.${closedQ.id}`, "Closed note draft");
  renderWithClient(
    <Suspense>
      <PastQuestion question={closedQ} lookup={lookup} writable />
    </Suspense>,
  );
  expect(await screen.findByText("Closed note draft")).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Add as message" })).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Discard draft" })).toBeInTheDocument();
});

it("keeps a note draft visible on a withdrawn PastQuestion without offering to send it", async () => {
  setLocale("en");
  const at = Date.UTC(2026, 0, 15, 10);
  const withdrawnQ = makeQuestion({
    id: "q-all-note-withdrawn",
    issue_id: "issue-1",
    to_user_id: nora.id,
    wait_for: "all",
    state: "withdrawn",
    closed_at: at + 60_000,
    receivers: [
      {
        user_id: nora.id,
        seen_at: at - 60_000,
        seen_by: nora.id,
        answer: "EU works",
        answered_by: nora.id,
        answered_at: at,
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
  writeDraft(`${nora.id}.note.${withdrawnQ.id}`, "Draft lost on withdraw");
  mockApi({
    "GET /me": makeAccount({ id: nora.id, name: nora.name }),
    "GET /workspaces/ws-1/people": [...users.values()],
    "GET /workspaces/ws-1/members": memberList,
  });

  renderWithClient(
    <Suspense>
      <PastQuestion question={withdrawnQ} lookup={lookup} writable />
    </Suspense>,
  );
  expect(
    await screen.findByText("This question changed while you were writing. Your text is kept:"),
  ).toBeInTheDocument();
  expect(screen.getByText("Draft lost on withdraw")).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Discard draft" })).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Add as message" })).not.toBeInTheDocument();
});

it("offers no answer, ask-back, or note form on a person report question", async () => {
  setLocale("en");
  const reportQ = makeQuestion({
    id: "q-person-report",
    issue_id: "issue-1",
    asked_by: mia.id,
    body: "Which browser?",
    options: [],
    for_person: false,
    to_user_id: null,
    holds: false,
    receivers: [],
  });
  mockApi({
    "GET /me": makeAccount({ id: nora.id, name: nora.name }),
    "GET /workspaces/ws-1/people": [...users.values()],
    "GET /workspaces/ws-1/members": memberList,
  });

  renderWithClient(
    <Suspense>
      <OpenQuestion question={reportQ} lookup={lookup} writable />
    </Suspense>,
  );
  await screen.findByText("Which browser?");
  expect(screen.queryByLabelText("Your answer")).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Ask back" })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Add as message" })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Send answer" })).not.toBeInTheDocument();
});
