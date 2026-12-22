import { fireEvent, screen, waitFor } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { renderWithClient } from "@/test/render";
import { useAnswerQuestion } from "./issues";
import { keys } from "./keys";

function Answer() {
  const answer = useAnswerQuestion();
  return (
    <button type="button" onClick={() => answer.mutate({ id: "q", answer: "Yes" })}>
      Yes
    </button>
  );
}

it("loads the list again when somebody else has answered first", async () => {
  const refused = {
    status: 409,
    code: "wrong_state",
    detail: "The question has an answer already",
  };
  vi.stubGlobal("fetch", async () => new Response(JSON.stringify(refused), { status: 409 }));
  const { queryClient } = renderWithClient(<Answer />);
  queryClient.setQueryData(keys.needsYou("w"), { total: 1, items: [] });
  fireEvent.click(screen.getByRole("button", { name: "Yes" }));
  await waitFor(() =>
    expect(queryClient.getQueryState(keys.needsYou("w"))?.isInvalidated).toBe(true),
  );
});
