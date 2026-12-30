import { screen } from "@testing-library/react";
import { afterEach, expect, it } from "vitest";
import type { HistoryEvent, IssueDetail } from "@/api/types";
import { setLocale } from "@/i18n";
import { makeDetail, makeIssue, makeProjectDetail, makeUser } from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { renderWithClient } from "@/test/render";
import type { Lookup } from "../lookup";
import { History } from "./history";

afterEach(() => setLocale("en"));

const actor = makeUser({ id: "user-1", name: "Alice" });
const project = makeProjectDetail({ id: "proj-1", workspace_id: "ws-1", key: "NOVA" });

function makeLookup(): Lookup {
  return {
    workspaceId: "ws-1",
    today: "2026-12-30",
    project: () => project,
    status: () => project.statuses[0],
    type: () => project.types[0],
    labels: () => [],
    user: (id) => (id === actor.id ? actor : undefined),
    owner: () => undefined,
    sprint: () => undefined,
    parent: () => undefined,
    canWrite: () => true,
    isOverdue: () => false,
  };
}

function makeLinkEvent(values: Partial<HistoryEvent>): HistoryEvent {
  return {
    id: "evt-1",
    workspace_id: "ws-1",
    project_id: project.id,
    issue_id: "issue-1",
    page_id: null,
    actor_id: actor.id,
    via: "web",
    kind: "issue.updated",
    field: "links",
    old_value: null,
    new_value: null,
    created_at: Date.UTC(2026, 11, 30, 12),
    ...values,
  };
}

function mockHistory(events: HistoryEvent[], issue: IssueDetail = makeDetail({ id: "issue-1" })) {
  mockApi({
    "GET /issues/issue-1/history": events,
    "GET /workspaces/ws-1/labels": [],
    "GET /projects/proj-1/sprints": [],
    "GET /projects/proj-1/releases": [],
    "GET /workspaces/ws-1/projects": [project],
  });
  return renderWithClient(<History issue={issue} project={project} lookup={makeLookup()} />);
}

it("shows kind and resolved key for removed and earlier added relations", async () => {
  mockHistory([
    makeLinkEvent({ id: "e1", old_value: "blocks:other-1", old_key: "NOVA-2" }),
    makeLinkEvent({ id: "e2", old_value: "blocked_by:other-2", old_key: "NOVA-3" }),
    makeLinkEvent({ id: "e3", new_value: "other-1", new_key: "NOVA-2" }),
  ]);

  expect(await screen.findByText(/Alice removed the “Blocks” link to NOVA-2/)).toBeVisible();
  expect(screen.getByText(/Alice removed the “Blocked by” link to NOVA-3/)).toBeVisible();
  expect(screen.getByText(/Alice linked NOVA-2/)).toBeVisible();
});

it("keeps legacy plain-ID removal entries working with and without a resolved key", async () => {
  mockHistory([
    makeLinkEvent({ id: "e1", old_value: "legacy-1", old_key: "NOVA-4" }),
    makeLinkEvent({ id: "e2", old_value: "legacy-hidden" }),
  ]);

  expect(await screen.findByText(/Alice removed the link to NOVA-4/)).toBeVisible();
  expect(screen.getByText(/Alice removed the link to another issue/)).toBeVisible();
  expect(screen.queryByText(/legacy-hidden/)).toBeNull();
});

it("hides key and ID for hidden or trashed issues even if a stale link exists locally", async () => {
  const staleIssue = makeDetail({
    id: "issue-1",
    links: [
      {
        id: "rel-stale",
        kind: "blocks",
        issue: makeIssue({
          id: "hidden-1",
          key: "HID-9",
          title: "Secret",
          status_id: "st-1",
          project_id: "proj-hidden",
        }),
      },
    ],
  });
  mockHistory(
    [
      makeLinkEvent({ id: "e1", old_value: "blocks:hidden-1" }),
      makeLinkEvent({ id: "e2", new_value: "hidden-1" }),
    ],
    staleIssue,
  );

  expect(await screen.findByText(/Alice removed the “Blocks” link to another issue/)).toBeVisible();
  expect(screen.getByText(/Alice linked another issue/)).toBeVisible();
  expect(screen.queryByText(/HID-9/)).toBeNull();
  expect(screen.queryByText(/hidden-1/)).toBeNull();
});

it("renders removed relations with and without a visible key in Turkish", async () => {
  setLocale("tr");
  mockHistory([
    makeLinkEvent({ id: "e1", old_value: "blocks:other-1", old_key: "NOVA-2" }),
    makeLinkEvent({ id: "e2", old_value: "blocks:hidden-1" }),
  ]);

  expect(await screen.findByText(/Alice “Engelliyor” bağlantısını kaldırdı: NOVA-2/)).toBeVisible();
  expect(
    screen.getByText(/Alice “Engelliyor” bağlantısını kaldırdı: başka bir issue/),
  ).toBeVisible();
  expect(screen.queryByText(/hidden-1/)).toBeNull();
});
