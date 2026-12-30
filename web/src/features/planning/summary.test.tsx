import { screen } from "@testing-library/react";
import { afterEach, expect, it } from "vitest";
import { loadLocale, setLocale } from "@/i18n";
import { instance, makeAccount, makeProject, makeUser, makeWorkspace } from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { renderApp } from "@/test/render";

const now = Date.UTC(2026, 0, 15, 9);

function setupSummaryRoutes(locale: "en" | "tr") {
  mockApi({
    "GET /instance": instance,
    "GET /me": makeAccount({ locale }),
    "GET /me/notifications": { unread: 0, items: [] },
    "GET /workspaces": [makeWorkspace()],
    "GET /workspaces/workspace-1/projects": [makeProject()],
    "GET /workspaces/workspace-1/people": [makeUser({ id: "user-1", name: "Ada Lovelace" })],
    "GET /workspaces/workspace-1/report": {
      since: now - 3600_000,
      until: now,
      agents: [],
      projects: [
        {
          project_id: "project-1",
          released: [],
          counts: { review: 1, stuck: 0, finished: 0, new: 0 },
          groups: {
            review: [
              {
                id: "issue-1",
                key: "WEB-1",
                title: "Check login",
                status_id: "status-1",
                assignee_id: null,
                reason: "",
                by: "user-1",
                at: now,
                github: false,
                comment: {
                  author_id: "user-1",
                  imported_name: null,
                  text: "Moved to review",
                  created_at: now,
                  github: false,
                  automation: "Triage",
                },
              },
            ],
            stuck: [],
            finished: [],
            new: [],
          },
        },
      ],
    },
  });
}

afterEach(() => {
  setLocale("en");
});

it("shows when an automation wrote the last comment in activity summary (EN and TR)", async () => {
  setupSummaryRoutes("en");
  const en = renderApp("/w/acme/activity");
  expect(await screen.findByText('Automation "Triage": Moved to review')).toBeInTheDocument();
  en.unmount();

  await loadLocale("tr");
  setLocale("tr");
  setupSummaryRoutes("tr");
  renderApp("/w/acme/activity");
  expect(await screen.findByText('"Triage" otomasyonu: Moved to review')).toBeInTheDocument();
});
