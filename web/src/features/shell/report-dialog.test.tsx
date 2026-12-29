import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { UserReport } from "@/api/types";
import { clearDrafts } from "@/lib/drafts";
import { instance, makeAccount, makeProject, makeWorkspace } from "@/test/fixtures";
import { mockApi, problem } from "@/test/mock-api";
import { renderApp } from "@/test/render";

const sampleReports: UserReport[] = [
  {
    number: 3,
    code: "R-3",
    kind: "missing",
    title: "Add CSV export",
    state: "released",
    reason: "",
    version: "2.5.8",
    open_question: "",
    created_at: Date.UTC(2026, 0, 14, 10),
    updated_at: Date.UTC(2026, 0, 15, 10),
  },
  {
    number: 2,
    code: "R-2",
    kind: "missing",
    title: "Sync with another app",
    state: "declined",
    reason: "Belongs in that other app.",
    version: "",
    open_question: "",
    created_at: Date.UTC(2026, 0, 13, 10),
    updated_at: Date.UTC(2026, 0, 14, 10),
  },
  {
    number: 1,
    code: "R-1",
    kind: "broken",
    title: "Filter resets on reload",
    state: "in_progress",
    reason: "",
    version: "",
    open_question: "Which filter was selected?",
    created_at: Date.UTC(2026, 0, 12, 10),
    updated_at: Date.UTC(2026, 0, 12, 10),
  },
];

function setup(reportsEnabled: boolean, initialReports: UserReport[] = sampleReports) {
  let reports = [...initialReports];
  const calls = mockApi({
    "GET /instance": { ...instance, reports_enabled: reportsEnabled },
    "GET /me": makeAccount(),
    "GET /me/notifications": { unread: 0, items: [] },
    "GET /workspaces": [makeWorkspace()],
    "GET /workspaces/workspace-1/projects": [makeProject()],
    "GET /reports": () => reports,
    "POST /reports": ({ body }: { body: { kind: "missing" | "broken"; title: string } }) => {
      const next: UserReport = {
        number: reports.length + 1,
        code: `R-${reports.length + 1}`,
        kind: body.kind,
        title: body.title,
        state: "received",
        reason: "",
        version: "",
        open_question: "",
        created_at: Date.UTC(2026, 0, 15, 12),
        updated_at: Date.UTC(2026, 0, 15, 12),
      };
      reports = [next, ...reports];
      return next;
    },
  });
  return calls;
}

async function questionRow(dialog: ReturnType<typeof within>, question: string) {
  const el = await dialog.findByText(question);
  const li = el.closest("li");
  if (!li) throw new Error(`missing list item for question ${question}`);
  return within(li);
}

afterEach(() => {
  clearDrafts();
});

describe("Report to Kura", () => {
  it("hides the sidebar entry when reporting is off", async () => {
    setup(false);
    renderApp("/w/acme/inbox");

    await screen.findByRole("button", { name: "What's new" });
    expect(screen.queryByRole("button", { name: "Report to Kura" })).toBeNull();
  });

  it("keeps the draft when closed accidentally, submits it, and lists own reports", async () => {
    const calls = setup(true);
    const actor = userEvent.setup();
    renderApp("/w/acme/inbox");

    const trigger = await screen.findByRole("button", { name: "Report to Kura" });
    await actor.click(trigger);

    const dialog = within(await screen.findByRole("dialog", { name: "Report to Kura" }));
    expect(
      dialog.getByText(/people and agents who maintain Kura here, and only you see your own/i),
    ).toBeInTheDocument();

    // Lists existing reports with state, version, reason, and open question.
    expect(await dialog.findByText("Released in 2.5.8")).toBeInTheDocument();
    expect(dialog.getByText("Reason: Belongs in that other app.")).toBeInTheDocument();
    expect(dialog.getByText("Which filter was selected?")).toBeInTheDocument();

    // Fill the form and close with Escape; reopening restores the text and kind.
    await actor.click(dialog.getByRole("radio", { name: "Something is broken" }));
    await actor.type(dialog.getByLabelText("Title"), "Search crash");
    await actor.type(dialog.getByLabelText("What happened"), "I searched and it failed.");
    await actor.keyboard("{Escape}");
    expect(screen.queryByRole("dialog", { name: "Report to Kura" })).toBeNull();

    await actor.click(trigger);
    const reopened = within(await screen.findByRole("dialog", { name: "Report to Kura" }));
    expect(reopened.getByRole("radio", { name: "Something is broken" })).toBeChecked();
    expect(reopened.getByLabelText("Title")).toHaveValue("Search crash");
    expect(reopened.getByLabelText("What happened")).toHaveValue("I searched and it failed.");

    // Submitting sends workspace_id, clears the draft, and shows the new report code.
    await actor.click(reopened.getByRole("button", { name: "Send report" }));
    expect(await reopened.findByText("Report R-4 sent.")).toBeInTheDocument();
    expect(reopened.getByLabelText("Title")).toHaveValue("");
    expect(reopened.getByLabelText("What happened")).toHaveValue("");
    expect(calls).toContainEqual(
      expect.objectContaining({
        method: "POST",
        path: "/reports",
        body: {
          kind: "broken",
          title: "Search crash",
          body: "I searched and it failed.",
          workspace_id: "workspace-1",
        },
      }),
    );
  });

  it("shows when the daily limit opens again on rate_limited", async () => {
    mockApi({
      "GET /instance": { ...instance, reports_enabled: true },
      "GET /me": makeAccount(),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /reports": [],
      "POST /reports": () =>
        problem(
          429,
          "rate_limited",
          "You have sent 20 reports in the last 24 hours. Try again after 2026-12-29T12:00:00Z",
        ),
    });
    const actor = userEvent.setup();
    renderApp("/w/acme/inbox");

    await actor.click(await screen.findByRole("button", { name: "Report to Kura" }));
    const dialog = within(await screen.findByRole("dialog", { name: "Report to Kura" }));
    await actor.type(dialog.getByLabelText("Title"), "Limit test");
    await actor.click(dialog.getByRole("button", { name: "Send report" }));

    expect(await dialog.findByRole("alert")).toHaveTextContent(/daily limit/i);
    expect(dialog.getByLabelText("Title")).toHaveValue("Limit test");
  });

  it("keeps an answer draft on close, sends it, and refreshes own reports", async () => {
    let reports = [...sampleReports];
    let listCalls = 0;
    const calls = mockApi({
      "GET /instance": { ...instance, reports_enabled: true },
      "GET /me": makeAccount(),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /reports": () => {
        listCalls += 1;
        return reports;
      },
      "POST /reports/1/answer": ({ body }: { body: { answer: string } }) => {
        expect(body).toEqual({ answer: "The assignee filter." });
        let updated: UserReport | undefined;
        reports = reports.map((item) => {
          if (item.number !== 1) return item;
          updated = { ...item, open_question: "" };
          return updated;
        });
        return updated;
      },
    });
    const actor = userEvent.setup();
    renderApp("/w/acme/inbox");

    const trigger = await screen.findByRole("button", { name: "Report to Kura" });
    await actor.click(trigger);

    const dialog = within(await screen.findByRole("dialog", { name: "Report to Kura" }));
    const row = await questionRow(dialog, "Which filter was selected?");

    // Empty submit shows a field error and does not send a request.
    await actor.click(row.getByRole("button", { name: "Send answer" }));
    expect(row.getByText("This field is required")).toBeInTheDocument();
    expect(calls.some((call) => call.path === "/reports/1/answer")).toBe(false);

    // Typed answer persists when the dialog closes by accident.
    await actor.type(row.getByLabelText("Your answer"), "The assignee filter.");
    await actor.keyboard("{Escape}");
    expect(screen.queryByRole("dialog", { name: "Report to Kura" })).toBeNull();

    await actor.click(trigger);
    const reopened = within(await screen.findByRole("dialog", { name: "Report to Kura" }));
    const reopenedRow = await questionRow(reopened, "Which filter was selected?");
    expect(reopenedRow.getByLabelText("Your answer")).toHaveValue("The assignee filter.");

    const listsBefore = listCalls;
    await actor.click(reopenedRow.getByRole("button", { name: "Send answer" }));
    expect(await reopenedRow.findByText("Answer sent.")).toBeInTheDocument();
    expect(reopenedRow.queryByText("Which filter was selected?")).toBeNull();
    expect(listCalls).toBeGreaterThan(listsBefore);
    expect(calls).toContainEqual(
      expect.objectContaining({
        method: "POST",
        path: "/reports/1/answer",
        body: { answer: "The assignee filter." },
      }),
    );

    // Reopening after a sent answer does not resurrect the old draft.
    await actor.keyboard("{Escape}");
    await actor.click(trigger);
    const afterDialog = within(await screen.findByRole("dialog", { name: "Report to Kura" }));
    expect(await afterDialog.findByText("Filter resets on reload")).toBeInTheDocument();
    expect(afterDialog.queryByLabelText("Your answer")).toBeNull();
  });

  it("shows wrong_state in place and keeps the typed answer when the question closed", async () => {
    mockApi({
      "GET /instance": { ...instance, reports_enabled: true },
      "GET /me": makeAccount(),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /reports": sampleReports,
      "POST /reports/1/answer": () =>
        problem(409, "wrong_state", "This report has no open question"),
    });
    const actor = userEvent.setup();
    renderApp("/w/acme/inbox");

    await actor.click(await screen.findByRole("button", { name: "Report to Kura" }));
    const dialog = within(await screen.findByRole("dialog", { name: "Report to Kura" }));
    const row = await questionRow(dialog, "Which filter was selected?");

    await actor.type(row.getByLabelText("Your answer"), "My answer");
    await actor.click(row.getByRole("button", { name: "Send answer" }));

    expect(await row.findByRole("alert")).toHaveTextContent(
      "This report no longer has an open question.",
    );
    expect(row.getByLabelText("Your answer")).toHaveValue("My answer");

    // Editing clears the stale error while preserving the text.
    await actor.type(row.getByLabelText("Your answer"), " updated");
    expect(row.queryByRole("alert")).toBeNull();
    expect(row.getByLabelText("Your answer")).toHaveValue("My answer updated");
  });

  it("shows multiple open questions with separate drafts and sends question_id", async () => {
    let reports: UserReport[] = [
      {
        number: 1,
        code: "R-1",
        kind: "broken",
        title: "Export stalls",
        state: "in_progress",
        reason: "",
        version: "",
        open_question: "Agent question?",
        open_questions: [
          { id: "q-person", body: "Person question?", created_at: Date.UTC(2026, 0, 12, 10) },
          { id: "q-agent", body: "Agent question?", created_at: Date.UTC(2026, 0, 12, 11) },
        ],
        created_at: Date.UTC(2026, 0, 12, 9),
        updated_at: Date.UTC(2026, 0, 12, 11),
      },
    ];
    const calls = mockApi({
      "GET /instance": { ...instance, reports_enabled: true },
      "GET /me": makeAccount(),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /reports": () => reports,
      "POST /reports/1/answer": ({ body }: { body: { answer: string; question_id?: string } }) => {
        const next = (reports[0]?.open_questions ?? []).filter((q) => q.id !== body.question_id);
        const updated: UserReport = {
          ...(reports[0] as UserReport),
          open_questions: next,
          open_question: next[0]?.body ?? "",
        };
        reports = [updated];
        return updated;
      },
    });
    const actor = userEvent.setup();
    renderApp("/w/acme/inbox");

    await actor.click(await screen.findByRole("button", { name: "Report to Kura" }));
    const dialog = within(await screen.findByRole("dialog", { name: "Report to Kura" }));
    const personCard = within(
      (await dialog.findByText("Person question?")).closest(
        "[data-report-question]",
      ) as HTMLElement,
    );
    const agentCard = within(
      dialog.getByText("Agent question?").closest("[data-report-question]") as HTMLElement,
    );

    await actor.type(personCard.getByLabelText("Your answer"), "Last week");
    await actor.type(agentCard.getByLabelText("Your answer"), "CSV export");
    await actor.click(personCard.getByRole("button", { name: "Send answer" }));

    expect(await dialog.findByText("Answer sent.")).toBeInTheDocument();
    expect(dialog.queryByText("Person question?")).toBeNull();
    expect(agentCard.getByLabelText("Your answer")).toHaveValue("CSV export");
    expect(calls).toContainEqual(
      expect.objectContaining({
        method: "POST",
        path: "/reports/1/answer",
        body: { answer: "Last week", question_id: "q-person" },
      }),
    );
  });
});
