import { cleanup, screen } from "@testing-library/react";
import { Suspense } from "react";
import { afterEach, expect, it } from "vitest";
import type { Lookup } from "@/features/issues/lookup";
import { setLocale } from "@/i18n";
import { makeAccount, makeUser } from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { renderWithClient } from "@/test/render";
import { ForPersonLine } from "./question";

const nora = makeUser({ id: "u-nora", name: "Nora" });
const mia = makeUser({ id: "u-mia", name: "Mia" });
const lead = makeUser({ id: "u-lead", name: "Lead", kind: "agent" });

const users = new Map([
  [nora.id, nora],
  [mia.id, mia],
  [lead.id, lead],
]);

const lookup = {
  workspaceId: "ws-1",
  user: (id: string | null) => (id ? users.get(id) : undefined),
} as unknown as Lookup;

function show(
  meId: string,
  locale: "en" | "tr",
  question: { for_person?: boolean; passed_on_by?: string | null; to_user_id?: string | null },
) {
  cleanup();
  setLocale(locale);
  mockApi({ "GET /me": makeAccount({ id: meId, locale }) });
  renderWithClient(
    <Suspense>
      <ForPersonLine question={question} lookup={lookup} />
    </Suspense>,
  );
}

afterEach(() => {
  setLocale("en");
});

it("shows whom a question waits for in English and Turkish", async () => {
  show(mia.id, "en", { for_person: true, to_user_id: nora.id });
  expect(await screen.findByText("Waits for Nora")).toBeInTheDocument();

  show(mia.id, "tr", { for_person: true, to_user_id: nora.id });
  expect(await screen.findByText("Nora bekleniyor")).toBeInTheDocument();
});

it("says waits for you to the named person in English and Turkish", async () => {
  show(nora.id, "en", { for_person: true, to_user_id: nora.id });
  expect(await screen.findByText("Waits for you")).toBeInTheDocument();

  show(nora.id, "tr", { for_person: true, to_user_id: nora.id });
  expect(await screen.findByText("Seni bekliyor")).toBeInTheDocument();
});

it("combines passed on and named person on one line", async () => {
  show(mia.id, "en", { for_person: true, passed_on_by: lead.id, to_user_id: nora.id });
  expect(await screen.findByText("Waits for Nora, passed on by Lead")).toBeInTheDocument();
  show(nora.id, "en", { for_person: true, passed_on_by: lead.id, to_user_id: nora.id });
  expect(await screen.findByText("Waits for you, passed on by Lead")).toBeInTheDocument();

  show(mia.id, "tr", { for_person: true, passed_on_by: lead.id, to_user_id: nora.id });
  expect(await screen.findByText("Nora bekleniyor, Lead aktardı")).toBeInTheDocument();
  show(nora.id, "tr", { for_person: true, passed_on_by: lead.id, to_user_id: nora.id });
  expect(await screen.findByText("Seni bekliyor, Lead aktardı")).toBeInTheDocument();
});

it("keeps the generic text when nobody is named", async () => {
  show(mia.id, "en", { for_person: true, to_user_id: null });
  expect(await screen.findByText("Marked for a person only.")).toBeInTheDocument();
});
