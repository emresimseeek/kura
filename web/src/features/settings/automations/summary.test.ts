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
    { id: "f_owner", name: "Owner", type: "user" as const },
    { id: "f_note", name: "Note", type: "text" as const },
  ],
  users: [
    { id: "u_helium", name: "Helium-1", kind: "agent" as const, owner_name: null },
    { id: "u_ada", name: "Ada", kind: "human" as const, owner_name: null },
  ],
  issues: [{ id: "i_parent", key: "APP-42" }],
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
      "When an issue is created by people (if Category is not Done and Blocked and Search is crash and Sprint is Active sprint and Release is v2.6.0 and Reporter is Ada and Assignee is Unassigned and no due date and Due date from 2026-01-01 and Standard is Incomplete and Agent state is Waiting for an answer), link APP-1 (Relates to)",
    );

    expect(
      summarizeAutomation(
        {
          trigger: { on: "issue.created" },
          condition: { ready: "true" },
          actions: [{ do: "comment", text: "Go" }],
        },
        lookup,
      ),
    ).toBe("When an issue is created (if Ready to start), comment");

    expect(
      summarizeAutomation(
        {
          trigger: { on: "issue.created" },
          condition: { ready: "false" },
          actions: [{ do: "comment", text: "Go" }],
        },
        lookup,
      ),
    ).toBe("When an issue is created, comment");
  });

  it("shows search text q literally without splitting commas or negating", () => {
    setLocale("en");
    expect(
      summarizeAutomation(
        {
          trigger: { on: "issue.created" },
          condition: { q: "crash, login" },
          actions: [{ do: "comment", text: "Check" }],
        },
        lookup,
      ),
    ).toBe("When an issue is created (if Search is crash, login), comment");

    expect(
      summarizeAutomation(
        {
          trigger: { on: "issue.created" },
          condition: { q: "!important" },
          actions: [{ do: "comment", text: "Check" }],
        },
        lookup,
      ),
    ).toBe("When an issue is created (if Search is !important), comment");
  });

  it("formats parent_id conditions and triggers without leaking IDs", () => {
    setLocale("en");
    expect(
      summarizeAutomation(
        {
          trigger: { on: "issue.changed", field: "parent_id", from: ["none"], to: ["i_parent"] },
          condition: { parent_id: "i_parent" },
          actions: [{ do: "comment", text: "Check" }],
        },
        lookup,
      ),
    ).toBe("When Parent changes from Empty to APP-42 (if Parent is APP-42), comment");

    expect(
      summarizeAutomation(
        {
          trigger: { on: "issue.created" },
          condition: { parent_id: "none" },
          actions: [{ do: "comment", text: "Check" }],
        },
        lookup,
      ),
    ).toBe("When an issue is created (if Parent is Empty), comment");

    expect(
      summarizeAutomation(
        {
          trigger: { on: "issue.created" },
          condition: { parent_id: "!i_parent" },
          actions: [{ do: "comment", text: "Check" }],
        },
        lookup,
      ),
    ).toBe("When an issue is created (if Parent is not APP-42), comment");

    expect(
      summarizeAutomation(
        {
          trigger: { on: "issue.changed", field: "parent_id", to: ["01a2-missing-parent"] },
          condition: { parent_id: "!01a2-missing-parent" },
          actions: [{ do: "comment", text: "Check" }],
        },
        {},
      ),
    ).toBe("When Parent becomes unknown (if Parent is not unknown), comment");
  });

  it("formats user and checkbox custom fields in both conditions and triggers", () => {
    setLocale("en");
    expect(
      summarizeAutomation(
        {
          trigger: { on: "issue.changed", field: "field:f_flag", from: ["false"], to: ["true"] },
          condition: {
            "field.f_flag": "false",
            "field.f_owner": "me",
            "field.f_note": "none",
          },
          actions: [{ do: "comment", text: "Check" }],
        },
        lookup,
      ),
    ).toBe(
      "When Reviewed changes from Not checked to Checked (if Reviewed is Not checked and Owner is Whoever it acts for and Note is none), comment",
    );

    expect(
      summarizeAutomation(
        {
          trigger: { on: "issue.changed", field: "field:f_owner", from: ["none"], to: ["u_ada"] },
          condition: { "field.f_owner": "none" },
          actions: [{ do: "comment", text: "Check" }],
        },
        lookup,
      ),
    ).toBe("When Owner changes from Empty to Ada (if Owner is none), comment");

    setLocale("tr");
    expect(
      summarizeAutomation(
        {
          trigger: { on: "issue.changed", field: "field:f_flag", from: ["none"], to: ["true"] },
          condition: { "field.f_owner": "u_ada" },
          actions: [{ do: "comment", text: "Kontrol" }],
        },
        lookup,
      ),
    ).toBe("Reviewed Boş iken İşaretli olduğunda, eğer Owner = Ada → yorum ekle");
  });

  it("uses neutral fallbacks instead of raw IDs when the lookup is empty", () => {
    setLocale("en");
    const summary = summarizeAutomation(
      {
        trigger: {
          on: "issue.changed",
          field: "status_id",
          from: ["s_missing"],
          to: ["s_other"],
        },
        condition: {
          type_id: "t_missing",
          label_id: "l_missing",
          sprint_id: "sp_missing",
          release_id: "rel_missing",
          parent_id: "i_missing",
          assignee_id: "u_missing",
          reporter_id: "r_missing",
          "field.f_missing": "x",
        },
        actions: [
          {
            do: "set",
            status_id: "s_set",
            type_id: "t_set",
            sprint_id: "sp_set",
            assignee_id: "u_set",
            add_label_ids: ["l_add"],
            remove_label_ids: ["l_rem"],
          },
          { do: "notify", to: ["u_notify"], text: "Hi" },
          { do: "start_agent", agent_id: "u_agent" },
        ],
      },
      {},
    );
    expect(summary).toBe(
      "When Status changes from unknown to unknown (if Type is unknown and Label is unknown and Sprint is unknown and Release is unknown and Parent is unknown and Assignee is Deleted user and Reporter is Deleted user and custom field is x), set status to unknown, type to unknown, assignee to Deleted user, sprint to unknown, add label unknown, remove label unknown, notify Deleted user, start Deleted user",
    );
    expect(summary).not.toMatch(/_missing|_set|_add|_rem|_notify|_agent|s_other/);
  });

  it("uses consistent Turkish wording for issue reporter in condition and notify", () => {
    setLocale("tr");
    expect(
      summarizeAutomation(
        {
          trigger: { on: "issue.created" },
          condition: { reporter_id: "u_ada" },
          actions: [{ do: "notify", to: ["reporter"], text: "Merhaba" }],
        },
        lookup,
      ),
    ).toBe("Issue oluşturulduğunda, eğer Açan = Ada → bildir: Açan");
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
      "When Labels adds urgent, set status to To Do, priority to High, due in 2 days, move to Sprint 12, add label urgent",
    );
  });

  it("reads naturally for label-only, sprint, due-date, and mixed set actions in English", () => {
    setLocale("en");
    const cases: { actions: Parameters<typeof summarizeAutomation>[0]["actions"]; want: string }[] =
      [
        {
          actions: [{ do: "set", add_label_ids: ["l_urg"] }],
          want: "When an issue is created, add label urgent",
        },
        {
          actions: [{ do: "set", remove_label_ids: ["l_urg"] }],
          want: "When an issue is created, remove label urgent",
        },
        {
          actions: [{ do: "set", add_label_ids: ["l_urg"], remove_label_ids: ["l_urg"] }],
          want: "When an issue is created, add label urgent, remove label urgent",
        },
        {
          actions: [{ do: "set", status_id: "s_review", add_label_ids: ["l_urg"] }],
          want: "When an issue is created, set status to In Review, add label urgent",
        },
        {
          actions: [
            { do: "set", add_label_ids: ["l_urg"] },
            { do: "set", status_id: "s_review" },
          ],
          want: "When an issue is created, add label urgent, set status to In Review",
        },
        {
          actions: [
            { do: "set", status_id: "s_review" },
            { do: "set", add_label_ids: ["l_urg"] },
          ],
          want: "When an issue is created, set status to In Review, add label urgent",
        },
        {
          actions: [{ do: "set", due_in_days: 2 }],
          want: "When an issue is created, set due in 2 days",
        },
        {
          actions: [{ do: "set", sprint_id: "sp_12" }],
          want: "When an issue is created, move to Sprint 12",
        },
        {
          actions: [{ do: "set", sprint_id: "sp_12", due_in_days: 2 }],
          want: "When an issue is created, set due in 2 days, move to Sprint 12",
        },
      ];
    for (const { actions, want } of cases) {
      expect(
        summarizeAutomation({ trigger: { on: "issue.created" }, condition: {}, actions }, lookup),
      ).toBe(want);
    }
  });

  it("formats Turkish issue key placeholders naturally in every position of a title", () => {
    setLocale("tr");
    expect(
      summarizeAutomation(
        {
          trigger: { on: "issue.created" },
          condition: {},
          actions: [
            { do: "create_issue", title: "{{key}} için takip" },
            { do: "create_issue", title: "Follow-up for {{key}}: {{title}}" },
            { do: "create_issue", title: "Customer note for {{key}}" },
          ],
        },
        lookup,
      ),
    ).toBe(
      'Issue oluşturulduğunda → "issue key için takip" oluştur, "Follow-up for issue key: issue başlığı" oluştur, "Customer note for issue key" oluştur',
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
      "Durum To Do iken In Review olduğunda, eğer Öncelik = Acil ve Kategori değil: Tamamlandı ve Engelli → Helium-1 agent'ını başlat, bitişi +2 gün yap, Sprint 12 olsun, APP-1 ile bağla (İlgili)",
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
