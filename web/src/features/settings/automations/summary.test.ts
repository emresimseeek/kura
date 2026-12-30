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
  sprints: [{ id: "sp_12", name: "Sprint 12" }],
  releases: [{ id: "rel_1", name: "v2.6.0" }],
  fields: [
    { id: "f_sev", name: "Severity", type: "select" as const },
    { id: "f_pts", name: "Points", type: "number" as const },
    { id: "f_flag", name: "Reviewed", type: "checkbox" as const },
  ],
  users: [
    { id: "u_helium", name: "Helium-1", kind: "agent" as const, owner_name: null },
    { id: "u_ada", name: "Ada", kind: "human" as const, owner_name: null },
  ],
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
    ).toBe("When Status becomes In Review (if Priority is Urgent), start Helium-1, comment");
  });

  it("formats schedule trigger with time, create_issue action, and date placeholder", () => {
    setLocale("en");
    expect(
      summarizeAutomation(
        {
          trigger: { on: "schedule", every: "1w:mon", time: "09:00" },
          condition: {},
          actions: [{ do: "create_issue", title: "Weekly triage {{date}}" }],
        },
        lookup,
      ),
    ).toBe('Every week: Mon, 09:00 — create "Weekly triage today\'s date"');

    setLocale("tr");
    expect(
      summarizeAutomation(
        {
          trigger: { on: "schedule", every: "1w:mon", time: "09:00" },
          condition: { status_id: "s_todo" },
          actions: [{ do: "create_issue", title: "Haftalık triage {{date}}" }],
        },
        lookup,
      ),
    ).toBe('Her hafta: Pzt, 09:00, eğer Durum = To Do → "Haftalık triage bugünün tarihi" oluştur');
  });

  it("formats custom field conditions and falls back without leaking IDs", () => {
    setLocale("en");
    expect(
      summarizeAutomation(
        {
          trigger: { on: "issue.changed", field: "field:f_sev", to: ["Critical"] },
          condition: {
            "field.f_sev": "Critical",
            "field_from.f_pts": "3",
            "field_empty.f_pts": "false",
            "field.f_flag": "true",
            "field.missing_uuid": "x",
          },
          actions: [{ do: "notify", to: ["managers"], text: "Check" }],
        },
        lookup,
      ),
    ).toBe(
      "When Severity becomes Critical (if Severity is Critical and Points at least 3 and Points is not empty and Reviewed is Checked and custom field is x), notify Project managers",
    );

    setLocale("tr");
    expect(
      summarizeAutomation(
        {
          trigger: { on: "issue.created" },
          condition: {
            "field.f_sev": "Critical",
            "field_to.f_pts": "8",
            "field.missing_uuid": "x",
          },
          actions: [{ do: "notify", to: ["managers"], text: "Kontrol" }],
        },
        lookup,
      ),
    ).toBe(
      "Issue oluşturulduğunda, eğer Severity = Critical ve Points en çok 8 ve özel alan = x → bildir: Proje yöneticileri",
    );
  });

  it("formats known filter conditions and handles negation without raw keys", () => {
    setLocale("en");
    expect(
      summarizeAutomation(
        {
          trigger: { on: "issue.created", by: "people" },
          condition: {
            category: "!done",
            blocked: "true",
            ready: "false",
            q: "crash",
            sprint_id: "active",
            release_id: "rel_1",
            reporter_id: "u_ada",
            assignee_id: "none",
            due_date: "none",
            due_from: "2026-01-01",
            standard: "incomplete",
            agent_state: "waiting",
          },
          actions: [{ do: "link", kind: "relates", issue_id: "APP-1" }],
        },
        lookup,
      ),
    ).toBe(
      "When an issue is created by people (if Category is not Done and Blocked and not ready to start and Search is crash and Sprint is Active sprint and Release is v2.6.0 and Reporter is Ada and Assignee is Unassigned and no due date and Due date from 2026-01-01 and Standard is Incomplete and Agent state is Waiting for an answer), link APP-1 (Relates to)",
    );
  });

  it("formats list trigger fields and set action details", () => {
    setLocale("en");
    expect(
      summarizeAutomation(
        {
          trigger: { on: "issue.changed", field: "label_ids", to: ["l_urg"] },
          condition: {},
          actions: [
            {
              do: "set",
              priority: "high",
              status_id: "s_todo",
              sprint_id: "sp_12",
              add_label_ids: ["l_urg"],
              due_in_days: 2,
            },
          ],
        },
        lookup,
      ),
    ).toBe(
      "When Labels adds urgent, set status to To Do, priority to High, sprint to Sprint 12, add label urgent, due in 2 days",
    );
  });

  it("formats natural Turkish sentences without repeated words or stacked punctuation", () => {
    setLocale("tr");
    expect(
      summarizeAutomation(
        {
          trigger: { on: "issue.changed", field: "status_id", from: ["s_todo"], to: ["s_review"] },
          condition: { priority: "urgent", category: "!done", blocked: "true" },
          actions: [
            { do: "start_agent", agent_id: "u_helium" },
            { do: "set", sprint_id: "sp_12", due_in_days: 2 },
            { do: "link", kind: "relates", issue_id: "APP-1" },
          ],
        },
        lookup,
      ),
    ).toBe(
      "Durum To Do iken In Review olduğunda, eğer Öncelik = Acil ve Kategori değil: Tamamlandı ve Engelli → Helium-1 agent'ını başlat, Sprint 12 olsun, bitişi +2 gün yap, APP-1 ile bağla (İlgili)",
    );

    expect(
      summarizeAutomation(
        {
          trigger: { on: "issue.created", by: "people" },
          condition: {},
          actions: [{ do: "start_agent", agent_id: "assignee" }],
        },
        lookup,
      ),
    ).toBe("Issue oluşturulduğunda (kişiler tarafından) → atanan agent'ı başlat");
  });
});
