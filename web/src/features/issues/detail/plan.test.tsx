import { fireEvent, screen, waitFor } from "@testing-library/react";
import { Suspense } from "react";
import type { Question } from "@/api/types";
import { makeAccount } from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { renderWithClient } from "@/test/render";
import { PlanDecision } from "./plan";

/** Opens the field, writes and approves. Says what went to the server. */
async function approve(id: string, words: string, fold = false) {
  const plan = { id, kind: "plan", state: "open" } as Question;
  const calls = mockApi({ "GET /me": makeAccount(), [`POST /questions/${id}/approve`]: plan });
  renderWithClient(
    <Suspense>
      <PlanDecision plan={plan} />
    </Suspense>,
  );
  fireEvent.click(await screen.findByRole("button", { name: "Send back" }));
  fireEvent.change(screen.getByRole("textbox"), { target: { value: words } });
  if (fold) fireEvent.click(screen.getByRole("button", { name: "Send back" }));
  fireEvent.click(screen.getByRole("button", { name: "Approve" }));
  const sent = () => calls.find(({ method }) => method === "POST");
  await waitFor(() => expect(sent()).toBeDefined());
  return sent()?.body;
}

it("sends the words in the open field with an approval", async () => {
  expect(await approve("plan-1", "Fine, but keep the name.")).toEqual({
    text: "Fine, but keep the name.",
  });
});

it("approves without a text when the field is empty", async () => {
  expect(await approve("plan-2", "  ")).toEqual({});
});

it("does not send words that nobody sees any more", async () => {
  expect(await approve("plan-3", "Not like this.", true)).toEqual({});
});
