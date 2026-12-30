import { screen } from "@testing-library/react";
import { afterEach, expect, it } from "vitest";
import type { Automation, AutomationRun } from "@/api/types";
import { loadLocale, setLocale } from "@/i18n";
import { mockApi } from "@/test/mock-api";
import { renderWithClient } from "@/test/render";
import { RunsDialog } from "./runs-dialog";

afterEach(() => {
  setLocale("en");
});

const automation: Automation = {
  id: "rule-1",
  project_id: "project-1",
  name: "Chain rule",
  enabled: true,
  trigger: { on: "issue.created" },
  condition: {},
  actions: [{ do: "comment", text: "Hello" }],
  after_rules: true,
  max_per_hour: 60,
  runs_as: "user-1",
  created_by: "user-1",
  off_reason: null,
  failures: 0,
  next_run_at: null,
  last_run_at: null,
  revision: 1,
  created_at: 1,
  updated_at: 1,
};

function makeRun(id: string, depth: number, overrides: Partial<AutomationRun> = {}): AutomationRun {
  return {
    id,
    automation_id: automation.id,
    issue_id: null,
    state: "done",
    reason: "",
    steps: [],
    on: "issue.created",
    actor_id: null,
    depth,
    created_at: 1_700_000_000_000,
    ended_at: 1_700_000_000_000,
    ...overrides,
  };
}

const runs: AutomationRun[] = [
  makeRun("r1", 1),
  makeRun("r2", 2),
  makeRun("r3", 3),
  makeRun("r4", 4, {
    state: "skipped",
    reason: "Rules and the agents they start followed each other 3 times. The chain ends here",
  }),
];

it("shows chain step only for depths 2 and 3 in English", async () => {
  mockApi({
    "GET /projects/project-1/automations/rule-1/runs": runs,
  });
  renderWithClient(<RunsDialog automation={automation} onClose={() => {}} />);

  expect(await screen.findByText("Chain step 2 of 3")).toBeTruthy();
  expect(screen.getByText("Chain step 3 of 3")).toBeTruthy();
  expect(screen.queryByText(/Chain step 1 of 3/)).toBeNull();
  expect(screen.queryByText(/Chain step 4 of 3/)).toBeNull();
  expect(
    screen.getByText(
      "Rules and the agents they start followed each other 3 times. The chain ends here",
    ),
  ).toBeTruthy();
});

it("shows chain step only for depths 2 and 3 in Turkish", async () => {
  await loadLocale("tr");
  setLocale("tr");
  mockApi({
    "GET /projects/project-1/automations/rule-1/runs": runs,
  });
  renderWithClient(<RunsDialog automation={automation} onClose={() => {}} />);

  expect(await screen.findByText("Zincir adımı 2/3")).toBeTruthy();
  expect(screen.getByText("Zincir adımı 3/3")).toBeTruthy();
  expect(screen.queryByText(/Zincir adımı 1\/3/)).toBeNull();
  expect(screen.queryByText(/Zincir adımı 4\/3/)).toBeNull();
  expect(
    screen.getByText(
      "Otomasyonlar ve başlattıkları agent'lar 3 kez birbirini izledi. Zincir burada bitiyor",
    ),
  ).toBeTruthy();
});
