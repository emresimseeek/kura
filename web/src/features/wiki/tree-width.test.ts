import { treeWidth, widestTree } from "./tree-width";

it.each([
  { room: 1120, widest: 640 },
  { room: 1000, widest: 584 },
  { room: 771.5, widest: 355 },
  { room: 500, widest: 208 },
])("leaves the page enough of $room px", ({ room, widest }) => {
  expect(widestTree(room)).toBe(widest);
});

it("goes back to the usual width when the browser kept something else", () => {
  for (const kept of ["wide", {}, Number.NaN])
    expect(treeWidth(kept as number)).toBe(treeWidth(null));
});
