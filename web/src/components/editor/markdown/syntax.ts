/** The parts of a Markdown text. The editor and the read-only view both work from these. */

export type Inline =
  | { type: "text"; text: string }
  | { type: "code"; text: string }
  /** A tag or comment. It is kept as written and never becomes real HTML. */
  | { type: "html"; text: string }
  /** The markup tells how the line ends in the source, so it can be written back the same way. */
  | { type: "break"; markup: string }
  | { type: "image"; src: string; alt: string; title: string | null }
  | { type: "strong" | "em" | "strike" | "underline"; children: Inline[] }
  | { type: "link"; href: string; title: string | null; children: Inline[] };

export type Align = "left" | "center" | "right" | null;

/** The kinds of callouts, as they stand in [!NOTE] at the start of a quote. */
export const calloutKinds = ["note", "tip", "important", "warning", "caution"] as const;
export type CalloutKind = (typeof calloutKinds)[number];

export interface Item {
  /** Null for an item without a checkbox. */
  checked: boolean | null;
  /** Where the sign between the brackets of the checkbox stands in the source. */
  box: number | null;
  children: Block[];
}

export type Block =
  | { type: "paragraph"; children: Inline[] }
  | { type: "heading"; level: number; children: Inline[] }
  /** A quote with a kind is a callout. */
  | { type: "quote"; kind: CalloutKind | null; children: Block[] }
  /** A part with a label that opens and closes, written as <details> in exactly one form. */
  | { type: "fold"; open: boolean; label: string; children: Block[] }
  | { type: "list"; ordered: boolean; start: number; marker: string; tight: boolean; items: Item[] }
  | { type: "code"; language: string | null; meta: string; text: string }
  /** The first row is the header. Every row has as many cells as align has entries. */
  | { type: "table"; align: Align[]; rows: Inline[][][] }
  | { type: "rule" }
  /** Source without a visual form: HTML blocks and link definitions. */
  | { type: "raw"; kind: "html" | "definition"; text: string };

export interface Reference {
  href: string;
  title: string | null;
}

export type References = Map<string, Reference>;

const attribute = "\\s+[A-Za-z_:][\\w.:-]*(?:\\s*=\\s*(?:[^\\s\"'=<>`]+|'[^']*'|\"[^\"]*\"))?";
export const openTag = `<[A-Za-z][A-Za-z0-9-]*(?:${attribute})*\\s*/?>`;
export const closeTag = "</[A-Za-z][A-Za-z0-9-]*\\s*>";

const comment = /<!--[\s\S]*?-->/g;
/** Nothing closes a comment behind it, and each one there would be searched to the end of the text. */
const lastComment = (text: string) => text.lastIndexOf("-->") + 3;

/** The comments in a text of HTML. */
export const commentsIn = (text: string) => text.slice(0, lastComment(text)).matchAll(comment);

/** The pieces of a text of HTML around its comments. */
export function outsideComments(text: string): string[] {
  const last = lastComment(text);
  return [...text.slice(0, last).split(comment), text.slice(last)];
}

export const escapable = /[!-/:-@[-`{-~]/;
export const entity = /&(?:#\d{1,7}|#x[\da-f]{1,6}|[a-z][a-z\d]{1,31});/i;

const named = new Map<string, string>();

function decodeEntity(source: string): string {
  if (source[1] === "#") {
    const hex = source[2]?.toLowerCase() === "x";
    const code = Number.parseInt(source.slice(hex ? 3 : 2, -1), hex ? 16 : 10);
    const valid = code > 0 && code <= 0x10ffff && !(code >= 0xd800 && code <= 0xdfff);
    return valid ? String.fromCodePoint(code) : "\ufffd";
  }
  let text = named.get(source);
  if (text === undefined) {
    // The source is one entity name, so there is no markup in it.
    text = new DOMParser().parseFromString(source, "text/html").body.textContent ?? "";
    // The browser also reads the start of an unknown name, such as "&copyx;".
    if (!text || (text.length > 1 && text.endsWith(";"))) text = source;
    named.set(source, text);
  }
  return text;
}

const encoded = new RegExp(`\\\\(${escapable.source})|${entity.source}`, "gi");

/** Resolves backslash escapes and entities. */
export function decode(source: string): string {
  return source.replace(encoded, (whole, escaped?: string) => escaped ?? decodeEntity(whole));
}

/** Resolves entities only, for places where a backslash is an ordinary character. */
export function decodeEntities(source: string): string {
  return source.replace(new RegExp(entity.source, "gi"), decodeEntity);
}

export function referenceKey(label: string): string {
  return label.trim().replace(/\s+/g, " ").toLowerCase();
}

const url = /(?:https?:\/\/|www\.)[^\s<]+/iy;

/**
 * The web address that starts at a position, without the punctuation that ends a sentence. Null
 * when there is none, or when it is the middle of a longer word.
 */
export function urlAt(text: string, at: number): string | null {
  if (at > 0 && /[\p{L}\p{N}/@.=&-]/u.test(text[at - 1] ?? "")) return null;
  url.lastIndex = at;
  const found = url.exec(text)?.[0];
  if (!found) return null;

  let end = found.length;
  let unmatched = 0;
  for (const char of found) unmatched += char === ")" ? 1 : char === "(" ? -1 : 0;
  for (;;) {
    const last = found[end - 1] ?? "";
    if (last === ")" && unmatched > 0) {
      unmatched -= 1;
      end -= 1;
    } else if (last && "?!.,:*_~'\"".includes(last)) {
      end -= 1;
    } else if (last === ";") {
      const tail = /&[a-z\d]+;$/i.exec(found.slice(Math.max(0, end - 34), end));
      if (!tail) break;
      end -= tail[0].length;
    } else {
      break;
    }
  }
  const trimmed = found.slice(0, end);
  return /^(?:https?:\/\/[^\s/?#]|www\.[^\s/?#.]+\.[^\s/?#.])/i.test(trimmed) ? trimmed : null;
}
