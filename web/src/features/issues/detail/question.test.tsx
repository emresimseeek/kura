import { cleanup, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Suspense } from "react";
import { afterEach, expect, it, vi } from "vitest";
import type { Question } from "@/api/types";
import type { Lookup } from "@/features/issues/lookup";
import { setLocale } from "@/i18n";
import { makeAccount, makeUser } from "@/test/fixtures";
import { mockApi, problem } from "@/test/mock-api";
import { renderWithClient } from "@/test/render";
import {
  Answers,
  ForPersonLine,
  OpenQuestion,
  QuestionStateLine,
  QuestionTexts,
  useQuestionSeen,
} from "./question";

const nora = makeUser({ id: "u-nora", name: "Nora" });
const mia = makeUser({ id: "u-mia", name: "Mia" });
const lead = makeUser({ id: "u-lead", name: "Lead", kind: "agent" });

const users = new Map([
  [nora.id, nora],
  [mia.id, mia],
  [lead.id, lead],
]);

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
