import { treeLimits, treeWidth, widestTree } from "./tree-width";

it.each([
  { room: 1660, widest: 640 },
  { room: 1120, widest: 640 },
  { room: 1000, widest: 584 },
  { room: 771.5, widest: 355 },
  { room: 500, widest: 208 },
])("leaves the page enough of $room px", ({ room, widest }) => {
  expect(widestTree(room)).toBe(widest);
});

it("draws what was chosen within the same limits", () => {
  const { min, max, page } = treeLimits;
  const ends = `min(${max}px, 100% - ${page}px))`;
  expect(treeWidth(400)).toBe(`clamp(${min}px, 400px, ${ends}`);
  expect(treeWidth(null)).toBe(
    `clamp(${min}px, min(14rem + 2 * var(--gutter) + max(0px, (100vw - 90rem) / 14), 24rem), ${ends}`,
  );
});

it("goes back to the usual width when the browser kept something else", () => {
  for (const kept of ["wide", {}, Number.NaN])
    expect(treeWidth(kept as number)).toBe(treeWidth(null));
});
