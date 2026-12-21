export interface DiffLine {
  kind: "same" | "added" | "removed";
  text: string;
  /** Position in the combined list, stable for rendering. */
  index: number;
}

/** Above this many cells the middle part is shown as replaced, to keep the tab responsive. */
const maxCells = 4_000_000;

/** A line diff by longest common subsequence. */
export function diffLines(before: string, after: string): DiffLine[] {
  const a = before === "" ? [] : before.split("\n");
  const b = after === "" ? [] : after.split("\n");
  let start = 0;
  while (start < a.length && start < b.length && a[start] === b[start]) start += 1;
  let end = 0;
  while (
    end < a.length - start &&
    end < b.length - start &&
    a[a.length - 1 - end] === b[b.length - 1 - end]
  ) {
    end += 1;
  }

  const lines: DiffLine[] = [];
  const push = (kind: DiffLine["kind"], text = "") => {
    lines.push({ kind, text, index: lines.length });
  };
  for (const text of a.slice(0, start)) push("same", text);

  const x = a.slice(start, a.length - end);
  const y = b.slice(start, b.length - end);
  if (x.length * y.length > maxCells) {
    for (const text of x) push("removed", text);
    for (const text of y) push("added", text);
  } else {
    const width = y.length + 1;
    const common = new Uint32Array((x.length + 1) * width);
    const at = (i: number, j: number) => common[i * width + j] ?? 0;
    for (let i = x.length - 1; i >= 0; i -= 1) {
      for (let j = y.length - 1; j >= 0; j -= 1) {
        common[i * width + j] =
          x[i] === y[j] ? at(i + 1, j + 1) + 1 : Math.max(at(i + 1, j), at(i, j + 1));
      }
    }
    let i = 0;
    let j = 0;
    while (i < x.length || j < y.length) {
      if (i < x.length && j < y.length && x[i] === y[j]) {
        push("same", x[i]);
        i += 1;
        j += 1;
      } else if (i < x.length && (j >= y.length || at(i + 1, j) >= at(i, j + 1))) {
        push("removed", x[i]);
        i += 1;
      } else {
        push("added", y[j]);
        j += 1;
      }
    }
  }

  for (const text of a.slice(a.length - end)) push("same", text);
  return lines;
}

export type DiffBlock = DiffLine | { kind: "skipped"; count: number; index: number };

/** Leaves three unchanged lines around each change and counts the rest. */
export function collapseDiff(lines: DiffLine[], context = 3): DiffBlock[] {
  const shown = new Set<number>();
  for (const line of lines) {
    if (line.kind === "same") continue;
    for (let i = line.index - context; i <= line.index + context; i += 1) shown.add(i);
  }
  const blocks: DiffBlock[] = [];
  for (const line of lines) {
    if (shown.has(line.index)) {
      blocks.push(line);
      continue;
    }
    const last = blocks.at(-1);
    if (last?.kind === "skipped") last.count += 1;
    else blocks.push({ kind: "skipped", count: 1, index: line.index });
  }
  return blocks;
}
