import { QueryObserver, queryOptions } from "@tanstack/react-query";
import { expect, it } from "vitest";
import { atHand, createQueryClient } from "./query-client";

// The first sign-in with a new browser failed this way: its form closed while the next page waited
// for the same answer.
it("still gets an answer when a screen that waits for it too closes", async () => {
  const client = createQueryClient();
  const answers: ((value: string) => void)[] = [];
  const query = queryOptions({
    queryKey: ["instance"],
    queryFn: ({ signal }) =>
      new Promise<string>((resolve, reject) => {
        signal.addEventListener("abort", () => reject(signal.reason));
        answers.push(resolve);
      }),
  });
  const close = new QueryObserver(client, query).subscribe(() => {});
  const waiting = atHand(client, query);
  close();
  await expect.poll(() => answers.length).toBe(2);
  answers[1]?.("here");
  await expect(waiting).resolves.toBe("here");
});
