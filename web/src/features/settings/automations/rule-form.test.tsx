import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import type { Automation } from "@/api/types";
import { Dialog, DialogContent, DialogTitle } from "@/components/ui/dialog";
import { loadLocale, setLocale } from "@/i18n";
import { makeProjectDetail, makeWorkspace } from "@/test/fixtures";
import { mockApi, problem } from "@/test/mock-api";
import { renderWithClient } from "@/test/render";
import { AutomationRuleForm } from "./rule-form";

afterEach(() => {
  setLocale("en");
});

vi.mock("@/features/shell", async (original) => ({
  ...(await original<typeof import("@/features/shell")>()),
  useProject: () => makeProjectDetail(),
  useWorkspace: () => makeWorkspace(),
}));

const lists = {
  "GET /workspaces/workspace-1/labels": [],
  "GET /workspaces/workspace-1/members": [],
  "GET /projects/project-1/sprints": [],
  "GET /projects/project-1/releases": [],
};

const rule: Automation = {
  id: "rule-1",
  project_id: "project-1",
  name: "Rule",
  enabled: true,
  trigger: { on: "issue.changed", field: "field:f1", from: ["1,5"] },
  condition: {},
  actions: [{ do: "comment", text: "Hello" }],
  after_rules: false,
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

const show = (given: Automation | null) =>
  renderWithClient(
    <Dialog open>
      <DialogContent aria-describedby={undefined}>
        <DialogTitle>Automation</DialogTitle>
        <AutomationRuleForm rule={given} onDone={() => {}} onReplaceRule={() => {}} />
      </DialogContent>
    </Dialog>,
  );

it("sends the values as they were typed", async () => {
  const calls = mockApi({ ...lists, "PATCH /projects/project-1/automations/rule-1": rule });
  show(rule);
  await userEvent.type(screen.getByLabelText("To"), "Very big, 8");
  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(calls.some((c) => c.method === "PATCH")).toBe(true));
  expect(calls.find((c) => c.method === "PATCH")?.body).toMatchObject({
    trigger: { from: ["1,5"], to: ["Very big", "8"] },
  });
});

it("says why a rule cannot be created", async () => {
  mockApi({
    ...lists,
    "POST /projects/project-1/automations": problem(409, "limit_reached", "At most 50 automations"),
  });
  show(null);
  await userEvent.type(screen.getByLabelText("Name"), "New");
  await userEvent.type(screen.getByLabelText("Comment text"), "Hello");
  await userEvent.click(screen.getByRole("button", { name: "Create" }));
  expect(await screen.findByText(/at most 50/i)).toBeTruthy();
  expect(screen.queryByText(/Someone else changed/)).toBeNull();
});

it("shows translated refusals once in Turkish without raw English", async () => {
  await loadLocale("tr");
  setLocale("tr");
  mockApi({
    ...lists,
    "POST /projects/project-1/automations": problem(
      400,
      "invalid",
      "Action 1: There is no issue to act on: a schedule needs a condition that finds some, and a release has none. Use create_issue or notify",
    ),
  });
  show(null);
  await userEvent.type(screen.getByLabelText("Ad"), "Yeni");
  await userEvent.type(screen.getByLabelText("Yorum metni"), "Merhaba");
  await userEvent.click(screen.getByRole("button", { name: "Oluştur" }));
  const alert = await screen.findByRole("alert");
  expect(alert.textContent).toBe(
    "Girdiklerini kontrol et: 1. işlem: Üzerinde çalışılacak issue yok: zamanlama için bir koşul gerekir, release'in ise issue'su yoktur. Issue oluştur ya da bildir",
  );
  expect(alert.textContent).not.toContain("There is no issue");
});

it("shows translated limit_reached refusal once in Turkish", async () => {
  await loadLocale("tr");
  setLocale("tr");
  mockApi({
    ...lists,
    "POST /projects/project-1/automations": problem(
      409,
      "limit_reached",
      "A project can have at most 50 automations. Change or delete one that is off",
    ),
  });
  show(null);
  await userEvent.type(screen.getByLabelText("Ad"), "Yeni");
  await userEvent.type(screen.getByLabelText("Yorum metni"), "Merhaba");
  await userEvent.click(screen.getByRole("button", { name: "Oluştur" }));
  const alert = await screen.findByRole("alert");
  expect(alert.textContent).toBe(
    "Bir projede en fazla 50 otomasyon olabilir. Kapalı olanlardan birini değiştir ya da sil",
  );
  expect(alert.textContent).not.toContain("A project can have");
});

it("shows archived refusal once in Turkish without raw English", async () => {
  await loadLocale("tr");
  setLocale("tr");
  mockApi({
    ...lists,
    "POST /projects/project-1/automations": problem(409, "archived", "The project is archived"),
  });
  show(null);
  await userEvent.type(screen.getByLabelText("Ad"), "Yeni");
  await userEvent.type(screen.getByLabelText("Yorum metni"), "Merhaba");
  await userEvent.click(screen.getByRole("button", { name: "Oluştur" }));
  const alert = await screen.findByRole("alert");
  expect(alert.textContent).toBe("Proje arşivlenmiş. Değiştirmek için arşivden çıkar.");
  expect(alert.textContent).not.toContain("The project is archived");
});

it("falls back to raw English only when a refusal has no Turkish translation", async () => {
  await loadLocale("tr");
  setLocale("tr");
  mockApi({
    ...lists,
    "POST /projects/project-1/automations": problem(
      400,
      "invalid",
      "Some brand new server message",
    ),
  });
  show(null);
  await userEvent.type(screen.getByLabelText("Ad"), "Yeni");
  await userEvent.type(screen.getByLabelText("Yorum metni"), "Merhaba");
  await userEvent.click(screen.getByRole("button", { name: "Oluştur" }));
  const alert = await screen.findByRole("alert");
  expect(alert.textContent).toContain("Girdiğin bir değer geçerli değil.");
  expect(alert.textContent).toContain("Some brand new server message");
});

it.each([
  {
    locale: "en",
    code: "not_found",
    status: 404,
    detail: "Action 1: Not found, or you do not have access to it",
    expected: "Action 1: Not found, or you do not have access to it",
    nameLabel: "Name",
    textLabel: "Comment text",
    submitLabel: "Create",
  },
  {
    locale: "tr",
    code: "not_found",
    status: 404,
    detail: "Action 1: Not found, or you do not have access to it",
    expected: "1. işlem: Bulunamadı ya da erişim yetkin yok",
    nameLabel: "Ad",
    textLabel: "Yorum metni",
    submitLabel: "Oluştur",
  },
  {
    locale: "en",
    code: "forbidden",
    status: 403,
    detail: "Action 1: You are not allowed to start this agent",
    expected: "Action 1: You are not allowed to start this agent",
    nameLabel: "Name",
    textLabel: "Comment text",
    submitLabel: "Create",
  },
  {
    locale: "tr",
    code: "forbidden",
    status: 403,
    detail: "Action 1: You are not allowed to start this agent",
    expected: "1. işlem: Bu agent'ı başlatma yetkin yok",
    nameLabel: "Ad",
    textLabel: "Yorum metni",
    submitLabel: "Oluştur",
  },
  {
    locale: "en",
    code: "forbidden",
    status: 403,
    detail: "Action 2: You do not have permission to do this",
    expected: "Action 2: You do not have permission to do this",
    nameLabel: "Name",
    textLabel: "Comment text",
    submitLabel: "Create",
  },
  {
    locale: "tr",
    code: "forbidden",
    status: 403,
    detail: "Action 2: You do not have permission to do this",
    expected: "2. işlem: Bunu yapmak için yetkin yok",
    nameLabel: "Ad",
    textLabel: "Yorum metni",
    submitLabel: "Oluştur",
  },
] as const)(
  "shows $code refusal with action prefix once in $locale",
  async ({ locale, code, status, detail, expected, nameLabel, textLabel, submitLabel }) => {
    await loadLocale(locale);
    setLocale(locale);
    mockApi({
      ...lists,
      "POST /projects/project-1/automations": problem(status, code, detail),
    });
    show(null);
    await userEvent.type(screen.getByLabelText(nameLabel), "New");
    await userEvent.type(screen.getByLabelText(textLabel), "Hello");
    await userEvent.click(screen.getByRole("button", { name: submitLabel }));
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toBe(expected);
  },
);
