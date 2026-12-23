import { shortened } from "./usage";

it("puts the smallest together only where a list would be too long", () => {
  const all = Array.from({ length: 10 }, (_, index) => index);
  expect(shortened(all.slice(0, 8))).toEqual({ rows: all.slice(0, 8) });
  expect(shortened(all.slice(0, 9))).toEqual({ rows: all.slice(0, 7), others: [7, 8] });
  expect(shortened(all).others).toEqual([7, 8, 9]);
});
