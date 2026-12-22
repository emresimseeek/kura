import { expect, test } from "vitest";
import { visits } from "./visit";

const minute = 60_000;

test("tells at most every five minutes, and says when somebody was away", () => {
  let now = 1_000;
  const sent: [at: number, back: boolean][] = [];
  const note = visits(
    (back) => sent.push([(now - 1_000) / minute, back]),
    () => now,
  );
  const at = (minutes: number) => {
    now = 1_000 + minutes * minute;
    note();
  };

  // The first input counts at once, and it ends no absence: the page was opened just now.
  for (const minutes of [0, 1, 4.99, 5, 9.99, 10]) at(minutes);
  expect(sent).toEqual([
    [0, false],
    [5, false],
    [10, false],
  ]);

  sent.length = 0;
  for (const minutes of [10 + 239.99, 249.99 + 240, 490]) at(minutes);
  expect(sent).toEqual([
    [249.99, false],
    [489.99, true],
  ]);
});
