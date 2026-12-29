import { afterEach, describe, expect, it } from "vitest";
import { setLocale } from "@/i18n";
import { summarizeAutomation } from "./summary";

const lookup = {
  statuses: [
    { id: "s_todo", name: "To Do" },
    { id: "s_review", name: "In Review" },
  ],
  types: [{ id: "t_bug", name: "Bug" }],
  labels: [{ id: "l_urg", name: "urgent" }],
  users: [{ id: "u_helium", name: "Helium-1", kind: "agent" as const, owner_name: null }],
};

describe("summarizeAutomation", () => {
  afterEach(() => {
    setLocale("en");
  });

  it("formats status transition with condition and multiple actions in English", () => {
    setLocale("en");
    expect(
      summarizeAutomation(
        {
          trigger: { on: "issue.changed", field: "status_id", to: ["s_review"] },
          condition: { priority: "urgent" },
          actions: [
            { do: "start_agent", agent_id: "u_helium" },
            { do: "comment", text: "Please review" },
          ],
        },
        lookup,
      ),
    ).toBe("When Status becomes In Review and Priority is Urgent: start Helium-1, comment");
  });

  it("formats schedule trigger with time and create_issue action", () => {
    setLocale("en");
    expect(
      summarizeAutomation(
        {
          trigger: { on: "schedule", every: "1w:mon", time: "09:00" },
          condition: {},
          actions: [{ do: "create_issue", title: "Weekly triage" }],
        },
        lookup,
      ),
    ).toBe('Every week: Mon at 09:00: create "Weekly triage"');
  });

  it("preserves unknown condition keys and handles negation", () => {
    setLocale("en");
    expect(
      summarizeAutomation(
        {
          trigger: { on: "issue.created", by: "people" },
          condition: { category: "!done", blocked: "true" },
          actions: [{ do: "notify", to: ["managers"], text: "Check" }],
        },
        lookup,
      ),
    ).toBe(
      "When an issue is created by people and Category is not Done and blocked is true: notify Project managers",
    );
  });

  it("formats list trigger fields and set action details", () => {
    setLocale("en");
    expect(
      summarizeAutomation(
        {
          trigger: { on: "issue.changed", field: "label_ids", to: ["l_urg"] },
          condition: {},
          actions: [{ do: "set", priority: "high", status_id: "s_todo", due_in_days: 2 }],
        },
        lookup,
      ),
    ).toBe("When Labels adds urgent: set status to To Do, priority to High, due in 2 days");
  });

  it("formats sentences in Turkish", () => {
    setLocale("tr");
    expect(
      summarizeAutomation(
        {
          trigger: { on: "issue.changed", field: "status_id", to: ["s_review"] },
          condition: { priority: "urgent" },
          actions: [{ do: "start_agent", agent_id: "u_helium" }],
        },
        lookup,
      ),
    ).toBe("Durum In Review olduğunda ve Öncelik: Acil: Helium-1 başlat");
  });
});
