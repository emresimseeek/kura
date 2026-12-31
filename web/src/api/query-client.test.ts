import { QueryObserver, queryOptions } from "@tanstack/react-query";
import { afterEach, expect, it, vi } from "vitest";
import { atHand, createQueryClient, patchQueryData } from "./query-client";

afterEach(() => {
  vi.useRealTimers();
});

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

it("patchQueryData keeps invalidation mark and dataUpdatedAt and skips no-op writes", async () => {
  vi.useFakeTimers();
  vi.setSystemTime(1_000);
  const client = createQueryClient();
  const key = ["issues", "w", { project_id: "p" }];
  client.setQueryData(key, { items: ["a"], total: 1 });
  await client.invalidateQueries({ queryKey: key, exact: true, refetchType: "none" });
  expect(client.getQueryState(key)?.isInvalidated).toBe(true);
  expect(client.getQueryState(key)?.dataUpdatedAt).toBe(1_000);
  const updatesBefore = client.getQueryState(key)?.dataUpdateCount ?? 0;

  vi.setSystemTime(5_000);
  // Same reference and undefined both leave the query completely untouched.
  expect(patchQueryData<{ items: string[]; total: number }>(client, key, (old) => old)).toEqual({
    items: ["a"],
    total: 1,
  });
  expect(
    patchQueryData<{ items: string[]; total: number }>(client, key, () => undefined),
  ).toBeUndefined();
  expect(client.getQueryState(key)?.dataUpdateCount).toBe(updatesBefore);
  expect(client.getQueryState(key)?.isInvalidated).toBe(true);
  expect(client.getQueryState(key)?.dataUpdatedAt).toBe(1_000);

  // Real update writes data while preserving isInvalidated and dataUpdatedAt.
  patchQueryData<{ items: string[]; total: number }>(client, key, (old) =>
    old ? { items: [...old.items, "b"], total: 2 } : old,
  );
  expect(client.getQueryData(key)).toEqual({ items: ["a", "b"], total: 2 });
  expect(client.getQueryState(key)?.isInvalidated).toBe(true);
  expect(client.getQueryState(key)?.dataUpdatedAt).toBe(1_000);
});
