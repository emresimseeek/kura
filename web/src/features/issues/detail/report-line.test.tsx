import { QueryClientProvider } from "@tanstack/react-query";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import { keys } from "@/api/keys";
import { createQueryClient } from "@/api/query-client";
import { clearDrafts } from "@/lib/drafts";
import { makeAccount, makeDetail, makeUser } from "@/test/fixtures";
import { mockApi, problem } from "@/test/mock-api";
import type { Lookup } from "../lookup";
import { ReportLine } from "./report-line";

const me = makeUser({ id: "user-1", name: "Ada Owner" });
const other = makeUser({ id: "user-2", name: "Ben Member" });
const lookup = {
  user: (id: string | null) => (id === me.id ? me : id === other.id ? other : undefined),
} as Lookup;

function renderWithClient(children: ReactNode) {
  const queryClient = createQueryClient();
  queryClient.setDefaultOptions({ queries: { retry: false } });
  queryClient.setQueryData(keys.account, makeAccount({ id: me.id, name: me.name }));
  const wrap = (node: ReactNode) => (
    <QueryClientProvider client={queryClient}>{node}</QueryClientProvider>
  );
  const view = render(wrap(children));
  return { ...view, rerender: (next: ReactNode) => view.rerender(wrap(next)) };
}

function setupAccount() {
  return mockApi({
    "GET /me": makeAccount({ id: me.id, name: me.name }),
  });
}

afterEach(() => {
  clearDrafts();
});

describe("ReportLine", () => {
  it("renders nothing when the issue is not a report", () => {
    setupAccount();
    const { container } = renderWithClient(<ReportLine issue={makeDetail()} />);
    expect(container).toBeEmptyDOMElement();
  });

  it("shows sender name, kind, and time on one line", () => {
    setupAccount();
    const issue = makeDetail({
      report: {
        sender_id: "sender-1",
        sender_name: "Sam Sender",
        kind: "broken",
        created_at: Date.UTC(2026, 0, 15, 8, 30),
      },
    });
    renderWithClient(<ReportLine issue={issue} />);

    expect(screen.getByText("Reported by Sam Sender")).toBeInTheDocument();
    expect(screen.getByText("Broken")).toBeInTheDocument();
    expect(
      screen.getByText("Reported by Sam Sender").closest("div")?.querySelector("time"),
    ).not.toBeNull();
    expect(screen.queryByRole("button", { name: "Write to sender" })).toBeNull();
  });

  it("falls back to Deleted user when the sender account is gone", () => {
    setupAccount();
    const issue = makeDetail({
      report: {
        sender_id: null,
        sender_name: "",
        kind: "missing",
        created_at: Date.UTC(2026, 0, 15, 8, 30),
      },
    });
    renderWithClient(<ReportLine issue={issue} />);

    expect(screen.getByText("Reported by Deleted user")).toBeInTheDocument();
    expect(screen.getByText("Missing")).toBeInTheDocument();
  });

  it("hides Write to sender on finished or archived issues", () => {
    setupAccount();
    const baseReport = {
      sender_id: "sender-1",
      sender_name: "Sam Sender",
      kind: "broken" as const,
      created_at: Date.UTC(2026, 0, 15, 8, 30),
    };
    const { rerender } = renderWithClient(
      <ReportLine
        issue={makeDetail({ report: baseReport, resolved_at: Date.UTC(2026, 0, 16) })}
        lookup={lookup}
        editable
      />,
    );
    expect(screen.queryByRole("button", { name: "Write to sender" })).toBeNull();

    rerender(
      <ReportLine
        issue={makeDetail({ report: baseReport, archived_at: Date.UTC(2026, 0, 16) })}
        lookup={lookup}
        editable
      />,
    );
    expect(screen.queryByRole("button", { name: "Write to sender" })).toBeNull();
  });

  it("keeps typed text on failure, submits to the sender, and shows withdraw only for own open questions", async () => {
    let fail = true;
    const issue = makeDetail({
      id: "issue-rep-1",
      report: {
        sender_id: "sender-1",
        sender_name: "Sam Sender",
        kind: "broken",
        created_at: Date.UTC(2026, 0, 15, 8, 30),
        open_questions: [
          {
            id: "q-mine",
            asked_by: me.id,
            body: "My open question",
            created_at: Date.UTC(2026, 0, 15, 9),
          },
          {
            id: "q-other",
            asked_by: other.id,
            body: "Other open question",
            created_at: Date.UTC(2026, 0, 15, 9, 5),
          },
        ],
      },
    });
    const calls = mockApi({
      "GET /me": makeAccount({ id: me.id, name: me.name }),
      "POST /issues/issue-rep-1/report/question": ({ body }: { body: { body: string } }) => {
        if (fail) return problem(500, "internal", "Temporary error");
        return {
          id: "q-new",
          kind: "question",
          issue_id: issue.id,
          project_id: null,
          asked_by: me.id,
          body: body.body,
          state: "open",
          holds: false,
        };
      },
      "POST /questions/q-mine/withdraw": () => ({ id: "q-mine", state: "withdrawn" }),
    });
    const actor = userEvent.setup();
    renderWithClient(<ReportLine issue={issue} lookup={lookup} editable />);

    // Own open question has Withdraw; another member's open question does not.
    const mineItem = screen.getByText("My open question").closest("li");
    const otherItem = screen.getByText("Other open question").closest("li");
    expect(mineItem && within(mineItem).getByRole("button", { name: "Withdraw" })).toBeTruthy();
    expect(otherItem && within(otherItem).queryByRole("button", { name: "Withdraw" })).toBeNull();

    await actor.click(screen.getByRole("button", { name: "Write to sender" }));
    const field = screen.getByLabelText("Message to the sender");
    await actor.click(screen.getByRole("button", { name: "Send" }));
    expect(screen.getByText("This field is required")).toBeInTheDocument();

    await actor.type(field, "Which filter fails?");
    await actor.click(screen.getByRole("button", { name: "Send" }));
    expect(await screen.findByRole("alert")).toBeInTheDocument();
    expect(field).toHaveValue("Which filter fails?");

    // Cancel keeps the draft when reopened.
    await actor.click(screen.getByRole("button", { name: "Cancel" }));
    await actor.click(screen.getByRole("button", { name: "Write to sender" }));
    expect(screen.getByLabelText("Message to the sender")).toHaveValue("Which filter fails?");

    fail = false;
    await actor.click(screen.getByRole("button", { name: "Send" }));
    expect(calls).toContainEqual(
      expect.objectContaining({
        method: "POST",
        path: "/issues/issue-rep-1/report/question",
        body: { body: "Which filter fails?" },
      }),
    );
    expect(screen.queryByLabelText("Message to the sender")).toBeNull();

    // Withdraw sends POST /questions/{id}/withdraw.
    if (!mineItem) throw new Error("missing own question row");
    await actor.click(within(mineItem).getByRole("button", { name: "Withdraw" }));
    expect(calls).toContainEqual(
      expect.objectContaining({
        method: "POST",
        path: "/questions/q-mine/withdraw",
      }),
    );
  });
});
