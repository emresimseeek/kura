import { parseInline } from "./inline";
import {
  type Align,
  type Block,
  type CalloutKind,
  closeTag,
  decode,
  decodeEntities,
  type Inline,
  type Item,
  openTag,
  type References,
  referenceKey,
} from "./syntax";

/** A block with the lines it covers. The end is the line after the last one. */
interface Placed {
  block: Block;
  start: number;
  end: number;
  /** The blocks in a folded part, with the lines of the whole text. */
  inside?: Placed[];
}

interface Context {
  references: References;
  /** Inline text is read last, when every link definition is known. */
  later: (() => void)[];
  depth: number;
  /** Which line of the whole text the first one here is. */
  first: number;
  /** The place in the whole text that has so many characters after it in its line. */
  placeOf: (line: number, after: number) => number;
  /** In lists and quotes a callout or a folded part stays the text that it is. */
  inner: boolean;
  /** Folded parts are not nested. */
  folded: boolean;
}

/** Deeper containers are read as text, so a hostile text cannot exhaust the stack. */
const deepest = 40;

const setext = /^ {0,3}(=+|-+)[ \t]*$/;
const heading = /^ {0,3}(#{1,6})(?:[ \t]+(.*))?$/;
const rule = /^ {0,3}([-*_])[ \t]*(?:\1[ \t]*){2,}$/;
// The first "`" after a run ends the try with fewer signs at once, without a look at the whole line.
const fence = /^( {0,3})(`{3,}(?!`|.*`)|~{3,})(.*)$/;
const quoteMark = /^ {0,3}>[ \t]?/;
const listMark = /^( {0,3})([-+*]|\d{1,9}[.)])(?=[ \t]|$)/;
const checkbox = /^\[([ xX])\](?:[ \t]+|$)/;
const callout = /^\[!(note|tip|important|warning|caution)\][ \t]*$/i;
const foldStart = /^<details( open)?>$/;
const foldLabel = /^<summary>([^<]*)<\/summary>$/;
const foldEnd = "</details>";
const delimiterRow = /^[ \t]*\|?[ \t]*:?-+:?[ \t]*(?:\|[ \t]*:?-+:?[ \t]*)*\|?[ \t]*$/;
const definition =
  /^ {0,3}\[((?:\\.|[^[\]\\^])(?:\\.|[^[\]\\])*)\]:[ \t]*(?:<([^<>]*)>|([^\s<]\S*))(?:[ \t]+(?:"((?:\\.|[^"\\])*)"|'((?:\\.|[^'\\])*)'|\(((?:\\.|[^()\\])*)\)))?[ \t]*$/;

const htmlBlocks =
  "address|article|aside|base|basefont|blockquote|body|caption|center|col|colgroup|dd|details|dialog|dir|div|dl|dt|fieldset|figcaption|figure|footer|form|frame|frameset|h[1-6]|head|header|hr|html|iframe|legend|li|link|main|menu|menuitem|nav|noframes|ol|optgroup|option|p|param|search|section|summary|table|tbody|td|tfoot|th|thead|title|tr|track|ul";

/** How an HTML block starts and ends. Without an end it goes on to the next blank line. */
interface HtmlKind {
  start: RegExp;
  end?: RegExp;
}

const htmlKinds: HtmlKind[] = [
  {
    start: /^<(?:script|pre|style|textarea)(?:\s|>|$)/i,
    end: /<\/(?:script|pre|style|textarea)>/i,
  },
  { start: /^<!--/, end: /-->/ },
  { start: /^<\?/, end: /\?>/ },
  { start: /^<![A-Za-z]/, end: />/ },
  { start: /^<!\[CDATA\[/, end: /\]\]>/ },
  { start: new RegExp(`^</?(?:${htmlBlocks})(?:\\s|/?>|$)`, "i") },
];
const loneTag: HtmlKind = { start: new RegExp(`^(?:${openTag}|${closeTag})\\s*$`) };

const blank = (line: string | undefined) => line === undefined || /^[ \t]*$/.test(line);

/** The width of the white space at the start, with tab stops every four columns. */
function indentOf(line: string, column = 0): number {
  let width = column;
  for (const char of line) {
    if (char === " ") width += 1;
    else if (char === "\t") width += 4 - (width % 4);
    else break;
  }
  return width - column;
}

function stripIndent(line: string, columns: number, column = 0): string {
  let width = 0;
  let at = 0;
  while (at < line.length && width < columns) {
    if (line[at] === " ") width += 1;
    else if (line[at] === "\t") width += 4 - ((column + width) % 4);
    else break;
    at += 1;
  }
  return " ".repeat(Math.max(0, width - columns)) + line.slice(at);
}

function htmlStart(line: string, interrupting: boolean) {
  const text = line.trimStart();
  if (text[0] !== "<") return undefined;
  const kind = htmlKinds.find(({ start }) => start.test(text));
  return kind ?? (!interrupting && loneTag.start.test(text) ? loneTag : undefined);
}

function splitCells(line: string): string[] {
  const text = line.trim();
  const cells: string[] = [];
  let cell = "";
  for (let at = text[0] === "|" ? 1 : 0; at < text.length; at += 1) {
    const char = text[at] ?? "";
    if (char === "\\" && text[at + 1] === "|") {
      cell += "|";
      at += 1;
    } else if (char === "|") {
      cells.push(cell.trim());
      cell = "";
    } else {
      cell += char;
    }
  }
  if (cell.trim()) cells.push(cell.trim());
  return cells;
}

function startsTable(lines: string[], at: number): boolean {
  const header = lines[at] ?? "";
  const divider = lines[at + 1] ?? "";
  return (
    header.includes("|") &&
    divider.includes("|") &&
    indentOf(divider) < 4 &&
    delimiterRow.test(divider) &&
    splitCells(header).length === splitCells(divider).length
  );
}

/** Whether a line ends the paragraph above it. */
function interrupts(lines: string[], at: number): boolean {
  const line = lines[at] ?? "";
  if (indentOf(line) >= 4) return false;
  if (rule.test(line) || heading.test(line) || fence.test(line) || quoteMark.test(line))
    return true;
  const mark = listMark.exec(line);
  if (mark && !blank(line.slice(mark[0].length))) {
    const number = Number.parseInt(mark[2] ?? "", 10);
    if (Number.isNaN(number) || number === 1) return true;
  }
  return htmlStart(line, true) !== undefined || startsTable(lines, at);
}

/** Whether a line without its container's mark would still belong to the last paragraph in it. */
function endsInParagraph(lines: string[], depth: number): boolean {
  if (blank(lines.at(-1))) return false;
  const context = { first: 0, placeOf: () => 0, inner: true, folded: false };
  let blocks = parseLines(lines, { ...context, references: new Map(), later: [], depth }).map(
    (p) => p.block,
  );
  for (;;) {
    const last = blocks.at(-1);
    if (last?.type === "quote") blocks = last.children;
    else if (last?.type === "list") blocks = last.items.at(-1)?.children ?? [];
    else return last?.type === "paragraph";
  }
}

/**
 * Whether a folded part can begin at a line. Only one form counts, so that the text reads the same
 * everywhere: tags and label on lines of their own, and a blank line on both sides of the content,
 * which starts three lines below. All other HTML stays text.
 */
const startsFold = (lines: string[], at: number) =>
  foldStart.test(lines[at] ?? "") && foldLabel.test(lines[at + 1] ?? "") && blank(lines[at + 2]);

/**
 * For each line the one that closes a folded part whose content goes on there outside of a code
 * block, or 0. It goes up from the last line and takes what it knows of those below, so that a text
 * with many beginnings is not read again for each of them.
 */
function foldEndsOf(lines: string[]): number[] {
  const ends = new Array<number>(lines.length + 2).fill(0);
  // The lines that can close a code block of each sign, the nearest one last. One that is no longer
  // than a nearer one is never needed.
  const closers = new Map<string, { at: number; length: number }[]>([
    ["`", []],
    ["~", []],
  ]);
  for (let at = lines.length - 1; at >= 0; at -= 1) {
    const line = lines[at] ?? "";
    const marks = fence.exec(line)?.[2];
    if (line === foldEnd) {
      if (blank(lines[at - 1]) && blank(lines[at + 1])) ends[at] = at;
    } else if (marks) {
      const close = closers.get(marks[0] ?? "")?.findLast(({ length }) => length >= marks.length);
      if (close) ends[at] = ends[close.at + 1] ?? 0;
    } else if (!/^ {0,3}<\/?details[\s>]/i.test(line)) {
      ends[at] = ends[at + 1] ?? 0;
    }
    const close = fenceMarks.exec(line)?.[1];
    const longer = close && closers.get(close[0] ?? "");
    if (longer) {
      while ((longer.at(-1)?.length ?? Number.POSITIVE_INFINITY) <= close.length) longer.pop();
      longer.push({ at, length: close.length });
    }
  }
  return ends;
}

const fenceMarks = /^ {0,3}(`{3,}|~{3,})[ \t]*$/;
const fenceClose = (marks: string) => new RegExp(`^ {0,3}${marks[0]}{${marks.length},}[ \\t]*$`);

/** A paragraph line taken into a container must not turn into an underline there. */
const continued = (line: string) => (setext.test(line) ? `\\${line.trimStart()}` : line);

function parseLines(lines: string[], context: Context): Placed[] {
  const placed: Placed[] = [];
  const nested: Context = { ...context, depth: context.depth + 1, inner: true };
  let at = 0;
  let foldEnds: number[] | undefined;

  const add = (block: Block, start: number, end: number) => {
    placed.push({ block, start, end });
    at = end;
  };

  const inline = (source: string): Inline[] => {
    const children: Inline[] = [];
    if (source) {
      context.later.push(() => {
        for (const node of parseInline(source, context.references)) children.push(node);
      });
    }
    return children;
  };

  const text = (start: number, end: number) =>
    inline(
      lines
        .slice(start, end)
        .map((line) => line.replace(/^[ \t]+/, ""))
        .join("\n")
        .replace(/[ \t]+$/, ""),
    );

  const paragraph = () => {
    const start = at;
    let end = at + 1;
    for (; end < lines.length; end += 1) {
      const line = lines[end];
      if (blank(line)) break;
      const underline = setext.exec(line ?? "");
      if (underline) {
        const level = underline[1]?.[0] === "=" ? 1 : 2;
        add({ type: "heading", level, children: text(start, end) }, start, end + 1);
        return;
      }
      if (interrupts(lines, end)) break;
    }
    add({ type: "paragraph", children: text(start, end) }, start, end);
  };

  const indentedCode = () => {
    const start = at;
    let end = at + 1;
    for (let next = end; next < lines.length; next += 1) {
      const line = lines[next] ?? "";
      if (blank(line)) continue;
      if (indentOf(line) < 4) break;
      end = next + 1;
    }
    const code = lines.slice(start, end).map((line) => stripIndent(line, 4));
    add({ type: "code", language: null, meta: "", text: code.join("\n") }, start, end);
  };

  const fencedCode = (match: RegExpExecArray) => {
    const [, indent = "", marks = "", info = ""] = match;
    const close = fenceClose(marks);
    const start = at;
    let end = start + 1;
    while (end < lines.length && !close.test(lines[end] ?? "")) end += 1;
    const code = lines.slice(start + 1, end).map((line) => stripIndent(line, indent.length));
    const [, language = "", meta = ""] = /^(\S*)\s*(.*)$/.exec(decode(info.trim())) ?? [];
    add(
      { type: "code", language: language || null, meta, text: code.join("\n") },
      start,
      Math.min(end + 1, lines.length),
    );
  };

  const quote = () => {
    const start = at;
    const inner: string[] = [];
    let open: boolean | undefined;
    let end = start;
    for (; end < lines.length; end += 1) {
      const line = lines[end] ?? "";
      const mark = quoteMark.exec(line);
      if (mark) {
        inner.push(line.slice(mark[0].length));
        open = undefined;
        continue;
      }
      if (blank(line) || interrupts(lines, end)) break;
      open ??= endsInParagraph(inner, nested.depth);
      if (!open) break;
      inner.push(continued(line));
    }
    const name = context.inner ? undefined : callout.exec(inner[0] ?? "")?.[1];
    const kind = (name?.toLowerCase() as CalloutKind | undefined) ?? null;
    const own = { ...nested, first: context.first + start + (kind ? 1 : 0) };
    const children = parseLines(kind ? inner.slice(1) : inner, own).map((p) => p.block);
    add({ type: "quote", kind, children }, start, end);
  };

  const fold = (end: number) => {
    const start = at;
    const from = start + 3;
    const place = { depth: context.depth + 1, first: context.first + from, folded: true };
    const inside = parseLines(lines.slice(from, end), { ...context, ...place });
    const label = decodeEntities(foldLabel.exec(lines[start + 1] ?? "")?.[1]?.trim() ?? "");
    const open = lines[start] !== "<details>";
    const children = inside.map((p) => p.block);
    placed.push({ block: { type: "fold", open, label, children }, start, end: end + 1, inside });
    at = end + 1;
  };

  const list = (first: RegExpExecArray) => {
    const start = at;
    const marker = first[2]?.at(-1) ?? "-";
    const items: Item[] = [];
    let tight = true;
    let end = start;
    let next = start;
    while (next < lines.length) {
      const line = lines[next] ?? "";
      const mark = listMark.exec(line);
      if (mark?.[2]?.at(-1) !== marker || rule.test(line)) break;
      if (items.length > 0 && next > end) tight = false;

      const itemStart = next;
      const width = mark[0].length;
      const after = line.slice(width);
      const gap = indentOf(after, width);
      const empty = blank(after);
      const content = width + (empty || gap > 4 ? 1 : gap);
      const own = [empty ? "" : stripIndent(after, content - width, width)];
      let open: boolean | undefined;
      for (next += 1; next < lines.length; next += 1) {
        const line = lines[next] ?? "";
        if (blank(line)) {
          if (own.length === 1 && empty) break;
          own.push("");
        } else if (indentOf(line) >= content) {
          own.push(stripIndent(line, content));
          open = undefined;
        } else {
          if (own.at(-1) === "" || listMark.test(line) || interrupts(lines, next)) break;
          open ??= endsInParagraph(own, nested.depth);
          if (!open) break;
          own.push(continued(line));
        }
      }
      while (own.length > 1 && own.at(-1) === "") own.pop();
      end = itemStart + own.length;

      const box = checkbox.exec(own[0] ?? "");
      const row = context.first + itemStart;
      const sign = box && context.placeOf(row, (own[0]?.length ?? 0) - 1);
      if (box) own[0] = own[0]?.slice(box[0].length) ?? "";
      const children = parseLines(own, { ...nested, first: row });
      if (children.some((child, i) => i > 0 && child.start > (children[i - 1]?.end ?? 0))) {
        tight = false;
      }
      items.push({
        checked: box ? box[1] !== " " : null,
        box: sign,
        children: children.map((child) => child.block),
      });
      next = Math.max(next, end);
      while (next < lines.length && blank(lines[next])) next += 1;
    }
    const number = Number.parseInt(first[2] ?? "", 10);
    const ordered = !Number.isNaN(number);
    add({ type: "list", ordered, start: ordered ? number : 1, marker, tight, items }, start, end);
  };

  const table = () => {
    const start = at;
    const align = splitCells(lines[start + 1] ?? "").map((cell): Align => {
      const left = cell.startsWith(":");
      const right = cell.endsWith(":");
      if (left && right) return "center";
      return right ? "right" : left ? "left" : null;
    });
    const rows = [splitCells(lines[start] ?? "")];
    let end = start + 2;
    for (; end < lines.length; end += 1) {
      const line = lines[end] ?? "";
      if (blank(line) || (!startsTable(lines, end) && interrupts(lines, end))) break;
      rows.push(splitCells(line));
    }
    // A row may be longer than the header. Its cells are kept, so that saving loses nothing.
    const width = Math.max(...rows.map((row) => row.length));
    while (align.length < width) align.push(null);
    add(
      { type: "table", align, rows: rows.map((row) => align.map((_, i) => inline(row[i] ?? ""))) },
      start,
      end,
    );
  };

  const html = (end: RegExp | undefined) => {
    const start = at;
    let last = start;
    if (end) while (last < lines.length - 1 && !end.test(lines[last] ?? "")) last += 1;
    else while (last < lines.length - 1 && !blank(lines[last + 1])) last += 1;
    const source = lines.slice(start, last + 1).join("\n");
    add({ type: "raw", kind: "html", text: source }, start, last + 1);
  };

  const definitions = () => {
    const start = at;
    let end = start;
    for (; end < lines.length; end += 1) {
      const match = definition.exec(lines[end] ?? "");
      if (!match) break;
      const key = referenceKey(match[1] ?? "");
      if (!context.references.has(key)) {
        const title = match[4] ?? match[5] ?? match[6];
        context.references.set(key, {
          href: decode(match[2] ?? match[3] ?? ""),
          title: title === undefined ? null : decode(title),
        });
      }
    }
    add({ type: "raw", kind: "definition", text: lines.slice(start, end).join("\n") }, start, end);
  };

  while (at < lines.length) {
    const line = lines[at] ?? "";
    if (blank(line)) {
      at += 1;
      continue;
    }
    if (indentOf(line) >= 4) {
      indentedCode();
      continue;
    }
    const title = heading.exec(line);
    if (title) {
      const content = (title[2] ?? "").trim().replace(/(^|[ \t]+)#+$/, "");
      const level = title[1]?.length ?? 1;
      add({ type: "heading", level, children: inline(content) }, at, at + 1);
      continue;
    }
    const code = fence.exec(line);
    if (code) {
      fencedCode(code);
      continue;
    }
    if (rule.test(line)) {
      add({ type: "rule" }, at, at + 1);
      continue;
    }
    if (context.depth < deepest) {
      if (quoteMark.test(line)) {
        quote();
        continue;
      }
      const mark = listMark.exec(line);
      if (mark) {
        list(mark);
        continue;
      }
    }
    let last = 0;
    if (!context.inner && !context.folded && startsFold(lines, at)) {
      foldEnds ??= foldEndsOf(lines);
      last = foldEnds[at + 3] ?? 0;
    }
    const markup = htmlStart(line, false);
    if (last) fold(last);
    else if (markup) html(markup.end);
    else if (startsTable(lines, at)) table();
    else if (definition.test(line)) definitions();
    else paragraph();
  }
  return placed;
}

/** A top-level block and where its source starts and ends. */
export interface SourceBlock {
  block: Block;
  from: number;
  to: number;
  /** The blocks in a folded part. */
  inside?: SourceBlock[];
}

/** The blocks of a text in their order, with those in folded parts in place of the part. */
export const unfolded = (blocks: SourceBlock[]): SourceBlock[] =>
  blocks.flatMap((block) => block.inside ?? [block]);

/** Reads CommonMark with tables, task lists, strikethrough and plain web addresses. */
export function parseMarkdown(source: string): SourceBlock[] {
  const lines: string[] = [];
  const starts: number[] = [];
  const lineEnd = /\r\n?|\n/g;
  let start = 0;
  for (;;) {
    const match = lineEnd.exec(source);
    starts.push(start);
    lines.push(source.slice(start, match?.index));
    if (!match) break;
    start = lineEnd.lastIndex;
  }

  const lineEndOf = (line: number) => (starts[line] ?? 0) + (lines[line]?.length ?? 0);
  const context: Context = {
    references: new Map(),
    later: [],
    depth: 0,
    first: 0,
    placeOf: (line, after) => lineEndOf(line) - after,
    inner: false,
    folded: false,
  };
  const placed = parseLines(lines, context);
  for (const read of context.later) read();
  const locate = ({ block, start, end, inside }: Placed, first: number): SourceBlock => ({
    block,
    from: starts[first + start] ?? 0,
    to: lineEndOf(first + end - 1),
    ...(inside && { inside: inside.map((item) => locate(item, first + start + 3)) }),
  });
  return placed.map((item) => locate(item, 0));
}
