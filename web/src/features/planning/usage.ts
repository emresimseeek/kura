/** How many rows a list has at most. */
const mostRows = 8;

/** What stands in a list by itself, and what is one row together. A single one is never hidden so. */
export function shortened<Share>(shares: Share[]): { rows: Share[]; others?: Share[] } {
  if (shares.length <= mostRows) return { rows: shares };
  return { rows: shares.slice(0, mostRows - 1), others: shares.slice(mostRows - 1) };
}
