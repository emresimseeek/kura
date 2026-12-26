import { cleanup, screen } from "@testing-library/react";
import { Suspense } from "react";
import { afterEach, expect, it } from "vitest";
import type { Conversation, MemberUser, Question } from "@/api/types";
import { setLocale } from "@/i18n";
import { makeAccount, makeUser } from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { renderWithClient } from "@/test/render";
import { ConversationDetailPane } from "./conversation-detail";

const toMember = (user: ReturnType<typeof makeUser>): MemberUser => ({
  ...user,
  paused_at: null,
  programs: [],
  suggested_name: null,
});

const alice = toMember(makeUser({ id: "u-alice", name: "Alice" }));
const bob = toMember(makeUser({ id: "u-bob", name: "Bob" }));
const bot = toMember(makeUser({ id: "u-bot", name: "Bot", kind: "agent", owner_id: alice.id }));
const users = [alice, bob, bot];

function makeQuestion(overrides: Partial<Question> = {}): Question {
  return {
    id: "q-deliv",
    issue_id: null,
    project_id: "p-1",
    kind: "question",
    asked_by: bot.id,
    imported_name: null,
    body: "Proceed?",
    explanation: "",
    options: ["Yes", "No"],
    state: "open",
    answer: null,
    approved: null,
    answered_by: null,
    answered_name: null,
    comment_id: null,
    to_user_id: bob.id,
    created_at: 1_700_000_000_000,
    closed_at: null,
    texts: [],
    ...overrides,
  };
}

function renderQuestion(locale: "en" | "tr", question: Question) {
  cleanup();
  setLocale(locale);
  mockApi({ "GET /me": makeAccount({ id: alice.id, locale }) });
  const item: Conversation = {
    id: question.id,
    type: "question",
    question,
    issue: null,
    project_id: "p-1",
    from_id: bot.id,
    to_id: bob.id,
    text: question.body,
    waits_since: question.created_at,
    last_at: question.created_at,
  };
  renderWithClient(
    <Suspense>
      <ConversationDetailPane
        workspaceId="ws-1"
        workspaceSlug="ws"
        tab="others"
        conversationId={question.id}
        item={item}
        findUser={(id) => users.find((u) => u.id === id)}
        allUsers={users}
        projectsById={new Map()}
        onSettled={() => undefined}
        onBeforeSettle={() => undefined}
      />
    </Suspense>,
  );
}

afterEach(() => {
  setLocale("en");
});

it("shows delivery states in English and Turkish and omits them when absent or closed", async () => {
  renderQuestion("en", makeQuestion({ delivery: { state: "no_session" } }));
  expect(await screen.findByText("No open session of the receiver yet.")).toBeInTheDocument();

  renderQuestion("tr", makeQuestion({ delivery: { state: "unopened", tries: 3 } }));
  expect(await screen.findByText("3 denemeden sonra açılmadı.")).toBeInTheDocument();

  renderQuestion(
    "en",
    makeQuestion({ state: "answered", delivery: { state: "unopened", tries: 3 } }),
  );
  expect(await screen.findByText("Proceed?")).toBeInTheDocument();
  expect(screen.queryByText("Not opened after 3 tries.")).not.toBeInTheDocument();
});
