export interface Edges {
  top: number;
  bottom: number;
}

/** The greatest height up to the limit that cuts through no line of text. */
export function foldHeight(lines: readonly Edges[], limit: number): number {
  const cut = lines.filter(({ top, bottom }) => top > 0 && top < limit && bottom > limit);
  if (cut.length === 0) return limit;
  // Beside the line that is cut another one can stand a little higher, as in the cells of a table.
  return foldHeight(lines, Math.floor(Math.min(...cut.map(({ top }) => top))));
}
