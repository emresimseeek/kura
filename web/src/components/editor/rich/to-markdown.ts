import type { Mark, Node } from "@tiptap/pm/model";
import { TableMap } from "@tiptap/pm/tables";
import { closeTag, entity, escapable, openTag, urlAt } from "../markdown/syntax";
import { joinWidth } from "../references";

const space = /^\s?$/;
const word = /^[^\p{P}\p{S}\s]$/u;
const wholeTag = new RegExp(`^(?:${openTag}|${closeTag}|<!--[\\s\\S]*-->|<[!?][\\s\\S]*>)$`);
const entityStart = new RegExp(`^${entity.source}`, "i");

const firstChar = (text: string) => [...text.slice(0, 2)][0] ?? "";
const lastChar = (text: string) => [...text.slice(-2)].at(-1) ?? "";
const longestRun = (text: string, char: string) =>
  Math.max(0, ...(text.match(new RegExp(`${char}+`, "g")) ?? []).map((run) => run.length));

/** Escapes what a link address or title could be misread for. */
const escapeTarget = (text: string) =>
  text
    .replace(new RegExp(`\\\\(?=${escapable.source}|$)`, "g"), "\\\\")
    .replace(new RegExp(entity.source, "gi"), "\\$&");

function linkTarget(href: string, title: string | null): string {
  let target = escapeTarget(href);
  let depth = 0;
  for (const char of href) {
    if (char === "(") depth += 1;
    if (char === ")") depth -= 1;
    if (depth < 0) break;
  }
  if (!href || depth !== 0 || /[\s<>]/.test(href)) {
    target = `<${target.replace(/[<>]/g, "\\$&").replace(/\s*\n\s*/g, " ")}>`;
  }
  if (!title) return `(${target})`;
  const text = escapeTarget(title.replace(/\s*\n\s*/g, " ")).replace(/"/g, '\\"');
  return `(${target} "${text}")`;
}

const escapeLabel = (text: string) =>
  escapeText(text.replace(/\s+/g, " "), { lineStart: false, inLink: true, next: "" });

function codeSpan(text: string): string {
  let length = 1;
  const runs = new Set((text.match(/`+/g) ?? []).map((run) => run.length));
  while (runs.has(length)) length += 1;
  const marks = "`".repeat(length);
  const padded = /^`|`$/.test(text) || (/^ .* $/.test(text) && text.trim() !== "");
  return padded ? `${marks} ${text} ${marks}` : `${marks}${text}${marks}`;
}

/** Where a backslash keeps the start of a line from becoming a heading, a list and so on. */
function lineStartEscape(text: string): number {
  const number = /^(\d{1,9})[.)](?:[ \t]|$)/.exec(text);
  if (number) return number[1]?.length ?? -1;
  const special =
    /^(?:#{1,6}(?:[ \t]|$)|[-+](?:[ \t]|$)|>|=+[ \t]*$|-+[ \t]*$|\[[ xX]\](?:[ \t]|$)|:?-+:?[ \t]*\||\|[ \t]*:?-)/;
  return special.test(text) ? 0 : -1;
}

interface Surroundings {
  lineStart: boolean;
  /** Inside the text of a link. */
  inLink: boolean;
  /** The first character of what follows, or nothing at the end. */
  next: string;
}

/** Escapes only what would be read as formatting, so ordinary text stays as it was typed. */
function escapeText(text: string, { lineStart, inLink, next }: Surroundings): string {
  const forced = lineStart ? lineStartEscape(text) : -1;
  let out = "";
  let at = 0;

  const special = (char: string): boolean => {
    const rest = () => text.slice(at);
    switch (char) {
      case "`":
        return true;
      case "\\":
        return at + 1 === text.length || escapable.test(text[at + 1] ?? "");
      case "*":
      case "_": {
        let start = at;
        let end = at;
        while (text[start - 1] === char) start -= 1;
        while (text[end] === char) end += 1;
        const before = text[start - 1] ?? "";
        const after = text[end] ?? "";
        if (before && after && space.test(before) && space.test(after)) return false;
        return char === "*" || !(word.test(before) && word.test(after));
      }
      case "~":
        return text[at + 1] === "~" || text[at - 1] === "~";
      case "[":
        if (inLink) return true;
        if (next && !rest().includes("]")) return true;
        return /^\[(?:[^\]]*\](?:[([]|$)|[^\]^][^\]]*\]:)/.test(rest());
      case "]":
        return inLink;
      case "<":
        return /^<[A-Za-z/!?]/.test(rest());
      case "&":
        return entityStart.test(rest());
      case "!":
        return at + 1 === text.length && next === "[";
      default:
        return false;
    }
  };

  while (at < text.length) {
    const char = text[at] ?? "";
    const url = !inLink && /[hw]/i.test(char) ? urlAt(text, at) : null;
    if (url) {
      out += url;
      at += url.length;
      continue;
    }
    out += at === forced || special(char) ? `\\${char}` : char;
    at += 1;
  }
  return out;
}

interface Leaf {
  node: Node;
  /** Plain text. Null for code, tags, mentions, images and line breaks. */
  text: string | null;
  marks: Mark[];
}

const order = ["link", "underline", "bold", "italic", "strike"];
/** These begin and end with signs of their own, so spaces and letters around them do not matter. */
const bracketed = ["link", "underline"];
const delimiters: Record<string, string> = { bold: "**", italic: "*", strike: "~~" };

const isSpace = (leaf: Leaf | undefined) =>
  leaf !== undefined &&
  (leaf.node.type.name === "hardBreak" || (leaf.text !== null && !leaf.text.trim()));
const isUnderlined = (leaf: Leaf) => leaf.marks.some((mark) => mark.type.name === "underline");
const isLineBreak = (leaf: Leaf) =>
  leaf.node.type.name === "hardBreak" && String(leaf.node.attrs.markup).endsWith("\n");

function leavesOf(parent: Node): Leaf[] {
  const leaves: Leaf[] = [];
  parent.forEach((node) => {
    const names = new Set(node.marks.map((mark) => mark.type.name));
    const marks = node.marks
      .filter((mark) => order.includes(mark.type.name))
      .sort((a, b) => order.indexOf(a.type.name) - order.indexOf(b.type.name));
    if (!node.isText || names.has("code") || names.has("rawHtml")) {
      leaves.push({ node, text: null, marks });
      return;
    }
    // Emphasis cannot start or end with a space, so spaces at the edges stand on their own.
    const [, before = "", core = "", after = ""] =
      /^(\s*)([\s\S]*?)(\s*)$/.exec((node.text ?? "").replace(/\s*\n\s*/g, " ")) ?? [];
    for (const text of [before, core, after]) if (text) leaves.push({ node, text, marks });
  });

  // A space belongs to emphasis only when the words on both sides do.
  const words = leaves.map((leaf) => (isSpace(leaf) ? null : leaf));
  let previous: Leaf | null = null;
  const lefts = words.map((leaf) => {
    const left = previous;
    previous = leaf ?? previous;
    return left;
  });
  previous = null;
  const rights = [...words].reverse().map((leaf) => {
    const right = previous;
    previous = leaf ?? previous;
    return right;
  });
  rights.reverse();
  for (const [i, leaf] of leaves.entries()) {
    if (!isSpace(leaf)) continue;
    const sides = [lefts[i], rights[i]];
    leaf.marks = leaf.marks.filter(
      (mark) =>
        // The line below a space can be seen, as in a gap to fill in.
        (mark.type.name === "underline" && leaf.text !== null) ||
        sides.every((side) => side && mark.isInSet(side.marks)),
    );
  }

  const ends = (leaf: Leaf | undefined) =>
    leaf !== undefined &&
    (isLineBreak(leaf) ||
      (leaf.text !== null && /^[ \t]*$/.test(leaf.text) && !isUnderlined(leaf)));
  while (ends(leaves.at(-1))) leaves.pop();
  while (ends(leaves[0])) leaves.shift();
  return leaves;
}

/** What a leaf starts with once written, to judge what stands before it. */
function opening(leaf: Leaf | undefined, inLink: boolean): string {
  if (!leaf) return "";
  if (!inLink && leaf.marks.some((mark) => mark.type.name === "link")) return "[";
  if (leaf.text !== null) return firstChar(leaf.text);
  if (leaf.node.isText) return leaf.node.marks.some((m) => m.type.name === "code") ? "`" : "<";
  return { mention: "[", image: "!" }[leaf.node.type.name] ?? "\n";
}

/** A web address that needs no brackets, or one in angle brackets. */
function plainAddress(leaf: Leaf, link: Mark, next: Leaf | undefined): string | null {
  const text = leaf.text;
  const { href, title } = link.attrs;
  if (text === null || title) return null;
  if (href === `mailto:${text}` && /^[\w.+-]+@[A-Za-z\d-]+(?:\.[A-Za-z\d-]+)*$/.test(text)) {
    return `<${text}>`;
  }
  if (href !== text && !(href === `http://${text}` && /^www\./i.test(text))) return null;
  // Whatever follows directly must not be read as part of the address.
  let after = "";
  if (next) {
    const same = next.marks.length === leaf.marks.length - 1;
    after = (same ? "" : "**") + (next.text ?? (next.node.type.name === "hardBreak" ? "\n" : "`"));
  }
  if (!entity.test(text) && urlAt(text + after, 0) === text) return text;
  return href === text && /^[A-Za-z][A-Za-z\d+.-]{1,31}:[^\s<>]*$/.test(text) ? `<${text}>` : null;
}

/**
 * Writes the inline content of a paragraph, heading or cell. Where a new line would end the block,
 * breaks are written as <br>.
 */
export function inlineMarkdown(parent: Node, oneLine = false): string {
  const leaves = leavesOf(parent);
  const active: Mark[] = [];
  let out = "";
  /** The end of the last text, before any delimiters that follow it. */
  let edge = 0;

  const write = (text: string) => {
    out += text;
    edge = out.length;
  };
  const reach = (from: number, mark: Mark) => {
    let end = from;
    while (leaves[end] && mark.isInSet(leaves[end]?.marks ?? [])) end += 1;
    return end;
  };

  /** Ends the marks from the inside out. True when emphasis was the last thing to end. */
  const close = (keep: number): boolean => {
    let emphasis = false;
    while (active.length > keep) {
      const mark = active.pop();
      if (mark?.type.name === "link") {
        write(`]${linkTarget(String(mark.attrs.href ?? ""), mark.attrs.title)}`);
        emphasis = false;
      } else if (mark?.type.name === "underline") {
        write("</u>");
        emphasis = false;
      } else {
        out += delimiters[mark?.type.name ?? ""] ?? "";
        emphasis = true;
      }
    }
    return emphasis;
  };

  for (const [index, leaf] of leaves.entries()) {
    const next = leaves[index + 1];
    const link = leaf.marks.find((mark) => mark.type.name === "link");
    const alone =
      link && !link.isInSet(active) && reach(index, link) === index + 1
        ? plainAddress(leaf, link, next)
        : null;
    const before = lastChar(out.slice(0, edge));
    const address =
      alone?.startsWith("<") || urlAt(before + alone, before.length) === alone ? alone : null;
    const wanted = address === null ? leaf.marks : leaf.marks.filter((mark) => mark !== link);

    let keep = 0;
    while (keep < active.length && active[keep]?.isInSet(wanted)) keep += 1;
    const opened = wanted
      .filter((mark) => !mark.isInSet(active.slice(0, keep)))
      .sort((a, b) => reach(index, b) - reach(index, a));

    let first = address?.[0] ?? opening(leaf, true);
    const closedEmphasis = close(keep);
    let encodeFirst = false;
    // "**a.**b" would not end the emphasis. Written as an entity, the "b" counts as a sign.
    if (closedEmphasis && !word.test(lastChar(out.slice(0, edge))) && word.test(first)) {
      encodeFirst = leaf.text !== null && address === null;
      if (encodeFirst) first = "&";
    }
    for (const [i, mark] of opened.entries()) {
      if (mark.type.name === "link") {
        if (out.endsWith("!") && !out.endsWith("\\!")) out = `${out.slice(0, -1)}\\!`;
        write("[");
        continue;
      }
      if (mark.type.name === "underline") {
        write("<u>");
        continue;
      }
      const sign = opened.slice(i + 1).some((other) => bracketed.includes(other.type.name));
      const follows = sign ? "[" : first;
      const before = lastChar(out.slice(0, edge));
      // The same for the start: "a**(b)**" would not begin emphasis.
      if (follows && !word.test(follows) && word.test(before)) {
        const from = edge - before.length;
        const entity = `&#${before.codePointAt(0)};`;
        out = out.slice(0, from) + entity + out.slice(edge);
        edge = from + entity.length;
      }
      out += delimiters[mark.type.name] ?? "";
    }
    active.length = keep;
    active.push(...opened);

    if (address !== null) {
      write(address);
    } else if (leaf.text !== null) {
      const inLink = active.some((mark) => mark.type.name === "link");
      const lineStart = !oneLine && (out === "" || out.endsWith("\n"));
      let text = lineStart || out === "" ? leaf.text.replace(/^[ \t]+/, "") : leaf.text;
      let prefix = "";
      if (encodeFirst) {
        const char = firstChar(text);
        prefix = `&#${char.codePointAt(0)};`;
        text = text.slice(char.length);
      }
      write(prefix + escapeText(text, { lineStart, inLink, next: opening(next, inLink) }));
    } else if (leaf.node.type.name === "hardBreak") {
      const markup = String(leaf.node.attrs.markup);
      if (oneLine || !markup.endsWith("\n")) {
        write(markup.endsWith("\n") ? "<br>" : markup);
      } else {
        out = out.replace(/[ \t]+$/, "");
        // Two plain line ends in a row would start a new paragraph.
        write(out === "" || out.endsWith("\n") ? "\\\n" : markup);
      }
    } else {
      write(leafMarkdown(leaf.node, !oneLine && (out === "" || out.endsWith("\n"))));
    }
  }
  close(0);
  return out.replace(/[ \t]+$/, "");
}

function leafMarkdown(node: Node, lineStart: boolean): string {
  if (node.isText) {
    const text = node.text ?? "";
    if (node.marks.some((mark) => mark.type.name === "code")) return codeSpan(text);
    return wholeTag.test(text) ? text : escapeText(text, { lineStart, inLink: false, next: "" });
  }
  const { attrs } = node;
  if (node.type.name === "mention") return `[@${escapeLabel(attrs.label)}](/u/${attrs.id})`;
  if (node.type.name === "image") {
    const src = joinWidth(attrs.src ?? "", attrs.width);
    return `![${escapeLabel(attrs.alt ?? "")}]${linkTarget(src, attrs.title)}`;
  }
  return "";
}

const lists = ["bulletList", "orderedList", "taskList"];
const isBlank = (node: Node) =>
  node.type.name === "paragraph" && (node.childCount === 0 || !inlineMarkdown(node));

/** The character that marks the items of a list. Lists next to each other need different ones. */
export function listMarker(node: Node | null, avoid: string | null = null): string | null {
  if (!node || !lists.includes(node.type.name)) return null;
  const ordered = isOrdered(node);
  const marker = ordered ? (node.attrs.marker ?? ".") : (node.attrs.marker ?? "-");
  if (marker !== avoid) return marker;
  if (ordered) return marker === "." ? ")" : ".";
  return marker === "-" ? "*" : "-";
}

function isOrdered(node: Node): boolean {
  return node.type.name === "orderedList" || node.attrs.ordered === true;
}

/** Whether two blocks of a tight list item can stay together without a blank line. */
function joins(before: Node, after: Node): boolean {
  const name = after.type.name;
  if (before.type.name === "heading" || isFenced(before)) return true;
  if (before.type.name !== "paragraph") return false;
  if (["blockquote", "heading"].includes(name) || isFenced(after)) return true;
  if (!lists.includes(name)) return false;
  const first = after.firstChild?.firstChild;
  const starts = !isOrdered(after) || after.attrs.start === 1;
  return starts && first !== null && first !== undefined && !isBlank(first);
}

function joinBlocks(parent: Node, tight = false): string {
  let out = "";
  let previous: Node | null = null;
  let marker: string | null = null;
  parent.forEach((node) => {
    if (isBlank(node)) return;
    if (previous) out += tight && joins(previous, node) ? "\n" : "\n\n";
    out += blockMarkdown(node, marker);
    marker = listMarker(node, marker);
    previous = node;
  });
  return out;
}

const prefixLines = (text: string, prefix: string) =>
  text
    .split("\n")
    .map((line) => (line ? prefix + line : prefix.trimEnd()))
    .join("\n");

function listMarkdown(list: Node, avoid: string | null): string {
  const marker = listMarker(list, avoid) ?? "-";
  const ordered = isOrdered(list);
  const tight = list.attrs.tight !== false;
  const items: string[] = [];
  list.forEach((item, _offset, index) => {
    const mark = ordered ? `${(list.attrs.start ?? 1) + index}${marker}` : marker;
    const { checked } = item.attrs;
    const box = typeof checked === "boolean" ? (checked ? " [x]" : " [ ]") : "";
    const body = joinBlocks(item, tight);
    const first = item.firstChild;
    // An item that starts empty has its other blocks on the lines below.
    const below = item.childCount > 1 && first !== null && isBlank(first);
    const indented = body && prefixLines(body, " ".repeat(mark.length + 1));
    if (!body) items.push(mark + box);
    else if (below) items.push(`${mark}${box}\n${indented}`);
    // Dashes after a dash would make a line of their own.
    else if (first?.type.name === "horizontalRule") {
      items.push(`${mark}${box} ___${indented.slice(mark.length + 4)}`);
    } else items.push(`${mark}${box}${indented.slice(mark.length)}`);
  });
  return items.join(tight ? "\n" : "\n\n");
}

/** Blocks between two lines of signs. A list of issues holds its text as an attribute. */
export const isFenced = (node: Node | null | undefined) =>
  node?.type.name === "codeBlock" || node?.type.name === "issueList";

function codeMarkdown(node: Node): string {
  const text: string = node.attrs.text ?? node.textContent;
  const info = [node.attrs.language, node.attrs.meta].filter(Boolean).join(" ");
  const char = info.includes("`") ? "~" : "`";
  const marks = char.repeat(Math.max(3, longestRun(text, char) + 1));
  return `${marks}${info.replace(/[\\&]/g, "\\$&")}\n${text ? `${text}\n` : ""}${marks}`;
}

function tableMarkdown(table: Node): string {
  const map = TableMap.get(table);
  const written = new Set<number>();
  const lines: string[] = [];
  for (let y = 0; y < map.height; y += 1) {
    const cells: string[] = [];
    for (let x = 0; x < map.width; x += 1) {
      const position = map.map[y * map.width + x] ?? -1;
      // Zero marks a gap in an uneven table.
      const cell = position > 0 && !written.has(position) ? table.nodeAt(position) : null;
      written.add(position);
      const paragraphs: string[] = [];
      cell?.forEach((paragraph) => {
        paragraphs.push(inlineMarkdown(paragraph, true));
      });
      cells.push(paragraphs.join("<br>").replace(/\|/g, "\\|"));
    }
    lines.push(`| ${cells.join(" | ")} |`);
    if (y > 0) continue;
    const align = cells.map((_, x) => {
      const value = table.nodeAt(map.map[x] ?? -1)?.attrs.align;
      if (value === "center") return ":---:";
      return value === "right" ? "---:" : value === "left" ? ":---" : "---";
    });
    lines.push(`| ${align.join(" | ")} |`);
  }
  return lines.join("\n");
}

/** The label is no Markdown, only what would be read as HTML is written in another way. */
const foldLabel = (text: string) =>
  text
    .replace(/\s+/g, " ")
    .trim()
    .replace(new RegExp(`&(?=${entity.source.slice(1)})`, "gi"), "&amp;")
    .replace(/</g, "&lt;");

function quoteMarkdown(node: Node): string {
  const { kind } = node.attrs;
  const text = joinBlocks(node);
  if (!kind) return prefixLines(text, "> ");
  return `> [!${String(kind).toUpperCase()}]${text ? `\n${prefixLines(text, "> ")}` : ""}`;
}

function foldMarkdown(node: Node): string {
  const [label, content] = [node.firstChild, node.lastChild];
  const text = content ? joinBlocks(content) : "";
  const start = `<details${node.attrs.startsOpen ? " open" : ""}>`;
  const summary = `<summary>${foldLabel(label?.textContent ?? "")}</summary>`;
  return `${start}\n${summary}\n\n${text ? `${text}\n\n` : ""}</details>`;
}

/** Writes one block. A list does not use the marker of the list before it. */
export function blockMarkdown(node: Node, avoid: string | null = null): string {
  switch (node.type.name) {
    case "paragraph":
      return inlineMarkdown(node);
    case "heading": {
      // Closing # signs are decoration in Markdown, so real ones are escaped.
      const text = inlineMarkdown(node, true).replace(/(^|[ \t])(#+)$/, "$1\\$2");
      return `${"#".repeat(node.attrs.level)} ${text}`.trimEnd();
    }
    case "blockquote":
      return quoteMarkdown(node);
    case "details":
      return foldMarkdown(node);
    case "detailsContent":
      return joinBlocks(node);
    case "bulletList":
    case "orderedList":
    case "taskList":
      return listMarkdown(node, avoid);
    case "codeBlock":
    case "issueList":
      return codeMarkdown(node);
    case "table":
      return tableMarkdown(node);
    case "horizontalRule":
      return "---";
    default:
      return node.textContent;
  }
}

/** Writes the children of a document or another container. */
export const contentMarkdown = (parent: Node) => joinBlocks(parent);
