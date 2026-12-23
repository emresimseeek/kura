import {
  closeTag,
  decode,
  decodeEntities,
  entity,
  escapable,
  type Inline,
  openTag,
  type Reference,
  type References,
  referenceKey,
  urlAt,
} from "./syntax";

/** A run of *, _ or ~ that may open or close emphasis. */
interface Delimiter {
  type: "delimiter";
  char: string;
  /** How many characters are left. */
  count: number;
  length: number;
  opens: boolean;
  closes: boolean;
}

/** A [ or ![ that may start a link or an image. */
interface Bracket {
  type: "bracket";
  image: boolean;
  /** False after a link closed inside it, because links do not nest. */
  active: boolean;
  /** Where its text starts. */
  from: number;
}

type Piece = Inline | Delimiter | Bracket;

const plain = /[^\\`<&![\]*_~\nhw]+/iy;
const tag = new RegExp(
  `${openTag}|${closeTag}|<!--[\\s\\S]*?-->|<\\?[\\s\\S]*?\\?>|<![A-Za-z][^>]*>|<!\\[CDATA\\[[\\s\\S]*?\\]\\]>`,
  "y",
);
/** The start of what goes on to its end, however far that is. */
const longTag = /<(?:!--|\?|![A-Za-z]|!\[CDATA\[)/y;
const autolink = /<([A-Za-z][A-Za-z\d+.-]{1,31}:[^\s<>]*)>/y;
const emailLink = /<([\w.!#$%&'*+/=?^`{|}~-]+@[A-Za-z\d-]+(?:\.[A-Za-z\d-]+)*)>/y;
const entityHere = new RegExp(entity.source, "iy");
const label = /\[((?:\\[\s\S]|[^[\]\\])*)\]/y;
const angled = /<((?:\\.|[^<>\\\n])*)>/y;
const quoted = /"((?:\\[\s\S]|[^"\\])*)"|'((?:\\[\s\S]|[^'\\])*)'|\(((?:\\[\s\S]|[^()\\])*)\)/y;

function matchAt(pattern: RegExp, source: string, at: number): RegExpExecArray | null {
  pattern.lastIndex = at;
  return pattern.exec(source);
}

export function parseInline(source: string, references: References): Inline[] {
  const pieces: Piece[] = [];
  /** Positions in pieces of the brackets that are still open. */
  const brackets: number[] = [];
  /** Lengths of backtick runs that do not appear again, so they are not searched twice. */
  const unclosed = new Set<number>();
  /** The same for the starts of comments and the like. */
  const endless = new Set<string>();
  let at = 0;

  const addText = (text: string) => {
    const last = pieces.at(-1);
    if (last?.type === "text") last.text += text;
    else pieces.push({ type: "text", text });
  };

  const skipIndent = () => {
    while (source[at] === " " || source[at] === "\t") at += 1;
  };

  const lineEnd = () => {
    const last = pieces.at(-1);
    let spaces = 0;
    if (last?.type === "text") {
      while (last.text[last.text.length - 1 - spaces] === " ") spaces += 1;
      last.text = last.text.slice(0, last.text.length - spaces);
    }
    pieces.push({ type: "break", markup: spaces >= 2 ? "  \n" : "\n" });
    at += 1;
    skipIndent();
  };

  const codeSpan = () => {
    let end = at;
    while (source[end] === "`") end += 1;
    const length = end - at;
    if (!unclosed.has(length)) {
      const run = /`+/g;
      run.lastIndex = end;
      for (let match = run.exec(source); match; match = run.exec(source)) {
        if (match[0].length !== length) continue;
        let text = source.slice(end, match.index).replace(/\n/g, " ");
        if (/^ .* $/.test(text) && text.trim()) text = text.slice(1, -1);
        pieces.push({ type: "code", text });
        at = run.lastIndex;
        return;
      }
      unclosed.add(length);
    }
    addText(source.slice(at, end));
    at = end;
  };

  const angle = () => {
    const link = matchAt(autolink, source, at);
    const email = link ? null : matchAt(emailLink, source, at);
    const start = matchAt(longTag, source, at)?.[0];
    const known = start !== undefined && endless.has(start);
    const found = link ?? email ?? (known ? null : matchAt(tag, source, at));
    if (!found) {
      if (start) endless.add(start);
      addText("<");
      at += 1;
      return;
    }
    at += found[0].length;
    if (link || email) {
      const text = found[1] ?? "";
      const href = email ? `mailto:${text}` : text;
      pieces.push({ type: "link", href, title: null, children: [{ type: "text", text }] });
    } else if (/^<br\s*\/?>$/i.test(found[0])) {
      pieces.push({ type: "break", markup: found[0] });
    } else {
      pieces.push({ type: "html", text: found[0] });
    }
  };

  const closeBracket = () => {
    at += 1;
    const index = brackets.pop();
    const opener = index === undefined ? undefined : pieces[index];
    if (index === undefined || opener?.type !== "bracket") {
      addText("]");
      return;
    }
    const target =
      opener.active || opener.image
        ? linkTarget(source, at, source.slice(opener.from, at - 1), references)
        : null;
    if (!target) {
      pieces[index] = { type: "text", text: opener.image ? "![" : "[" };
      addText("]");
      return;
    }
    const children = resolveEmphasis(pieces.splice(index).slice(1));
    const { href, title } = target;
    if (opener.image) {
      pieces.push({ type: "image", src: href, alt: plainText(children), title });
    } else {
      pieces.push({ type: "link", href, title, children: withoutLinks(children) });
      for (let i = brackets.length - 1; i >= 0; i -= 1) {
        const outer = pieces[brackets[i] ?? -1];
        if (outer?.type !== "bracket" || outer.image) continue;
        if (!outer.active) break;
        outer.active = false;
      }
    }
    at = target.end;
  };

  while (at < source.length) {
    const run = matchAt(plain, source, at);
    if (run) {
      addText(run[0]);
      at += run[0].length;
      continue;
    }
    const char = source[at] ?? "";
    const next = source[at + 1] ?? "";
    switch (char) {
      case "\\":
        if (next === "\n") {
          pieces.push({ type: "break", markup: "\\\n" });
          at += 2;
          skipIndent();
        } else if (escapable.test(next)) {
          addText(next);
          at += 2;
        } else {
          addText("\\");
          at += 1;
        }
        break;
      case "`":
        codeSpan();
        break;
      case "<":
        angle();
        break;
      case "&": {
        const found = matchAt(entityHere, source, at)?.[0] ?? "&";
        addText(decodeEntities(found));
        at += found.length;
        break;
      }
      case "!":
      case "[": {
        const image = char === "!";
        if (image && next !== "[") {
          addText("!");
          at += 1;
          break;
        }
        at += image ? 2 : 1;
        brackets.push(pieces.length);
        pieces.push({ type: "bracket", image, active: true, from: at });
        break;
      }
      case "]":
        closeBracket();
        break;
      case "*":
      case "_":
      case "~": {
        const delimiter = delimiterAt(source, at);
        if (char === "~" && delimiter.length !== 2) addText(char.repeat(delimiter.length));
        else pieces.push(delimiter);
        at += delimiter.length;
        break;
      }
      case "\n":
        lineEnd();
        break;
      default: {
        // An address inside brackets is the text of a link.
        const url = brackets.length === 0 ? urlAt(source, at) : null;
        if (url) {
          const text = decodeEntities(url);
          const href = /^www\./i.test(text) ? `http://${text}` : text;
          pieces.push({ type: "link", href, title: null, children: [{ type: "text", text }] });
        } else {
          addText(char);
        }
        at += url?.length ?? 1;
      }
    }
  }
  return resolveEmphasis(pieces);
}

/** The text without any formatting, for example for the description of an image. */
export function plainText(nodes: Inline[]): string {
  return nodes
    .map((node) => {
      if (node.type === "underline") return `<u>${plainText(node.children)}</u>`;
      if ("children" in node) return plainText(node.children);
      if (node.type === "image") return node.alt;
      return node.type === "break" ? " " : node.text;
    })
    .join("");
}

function withoutLinks(nodes: Inline[]): Inline[] {
  return nodes.flatMap((node): Inline[] => {
    if (node.type === "link") return withoutLinks(node.children);
    return "children" in node ? [{ ...node, children: withoutLinks(node.children) }] : [node];
  });
}

function skipSpace(source: string, at: number): number {
  let end = at;
  while (/[ \t\n]/.test(source[end] ?? "")) end += 1;
  return end;
}

type Target = Reference & { end: number };

/** What follows the text of a link: (address "title"), [label] or nothing. */
function linkTarget(
  source: string,
  at: number,
  text: string,
  references: References,
): Target | null {
  if (source[at] === "(") {
    const target = parenthesis(source, at + 1);
    if (target) return target;
  }
  if (references.size === 0) return null;
  const named = matchAt(label, source, at);
  const reference = references.get(referenceKey(named?.[1]?.trim() ? named[1] : text));
  return reference ? { ...reference, end: at + (named?.[0].length ?? 0) } : null;
}

function parenthesis(source: string, from: number): Target | null {
  let at = skipSpace(source, from);
  let href: string;
  const bracketed = matchAt(angled, source, at);
  if (bracketed) {
    href = bracketed[1] ?? "";
    at += bracketed[0].length;
  } else {
    if (source[at] === "<") return null;
    const start = at;
    let depth = 0;
    for (; at < source.length; at += 1) {
      const char = source[at] ?? "";
      if (char === "\\" && escapable.test(source[at + 1] ?? "")) at += 1;
      else if (char <= " ") break;
      else if (char === "(") depth += 1;
      else if (char === ")") {
        if (depth === 0) break;
        depth -= 1;
      }
      if (depth > 32) return null;
    }
    if (depth > 0) return null;
    href = source.slice(start, at);
  }

  let title: string | null = null;
  const next = skipSpace(source, at);
  if (next > at) {
    const found = matchAt(quoted, source, next);
    if (found) {
      title = decode(found[1] ?? found[2] ?? found[3] ?? "");
      at = next + found[0].length;
    }
  }
  at = skipSpace(source, at);
  return source[at] === ")" ? { href: decode(href), title, end: at + 1 } : null;
}

const space = /^\s?$/;
const punctuation = /[\p{P}\p{S}]/u;

function delimiterAt(source: string, at: number): Delimiter {
  const char = source[at] ?? "";
  let end = at;
  while (source[end] === char) end += 1;
  const before = [...source.slice(Math.max(0, at - 2), at)].at(-1) ?? "";
  const after = [...source.slice(end, end + 2)][0] ?? "";
  const left =
    !space.test(after) &&
    (!punctuation.test(after) || space.test(before) || punctuation.test(before));
  const right =
    !space.test(before) &&
    (!punctuation.test(before) || space.test(after) || punctuation.test(after));
  // An underscore inside a word is part of the word, as in snake_case.
  const word = char === "_";
  return {
    type: "delimiter",
    char,
    count: end - at,
    length: end - at,
    opens: left && (!word || !right || punctuation.test(before)),
    closes: right && (!word || !left || punctuation.test(after)),
  };
}

function matches(opener: Delimiter, closer: Delimiter): boolean {
  if (opener.char !== closer.char || !opener.opens) return false;
  if (!opener.closes && !closer.opens) return true;
  if ((opener.length + closer.length) % 3 !== 0) return true;
  return opener.length % 3 === 0 && closer.length % 3 === 0;
}

/** Pairs the delimiters, following the algorithm of the CommonMark specification. */
function resolveEmphasis(pieces: Piece[]): Inline[] {
  /** Where the search for an opener can stop, because everything before was tried. */
  const bottom = new Map<string, number>();
  let at = 0;
  while (at < pieces.length) {
    const closer = pieces[at];
    if (closer?.type !== "delimiter" || !closer.closes) {
      at += 1;
      continue;
    }
    const key = `${closer.char}${closer.opens}${closer.length % 3}`;
    const stop = bottom.get(key) ?? 0;
    let from = at - 1;
    let opener: Delimiter | undefined;
    for (; from >= stop; from -= 1) {
      const piece = pieces[from];
      if (piece?.type === "delimiter" && matches(piece, closer)) {
        opener = piece;
        break;
      }
    }
    if (!opener) {
      bottom.set(key, at);
      at += 1;
      continue;
    }

    const used = opener.count >= 2 && closer.count >= 2 ? 2 : 1;
    const type = closer.char === "~" ? "strike" : used === 2 ? "strong" : "em";
    const children = settle(pieces.slice(from + 1, at));
    pieces.splice(from + 1, at - from - 1, { type, children });
    for (const [other, position] of bottom) if (position > from) bottom.set(other, from);
    at = from + 2;
    opener.count -= used;
    closer.count -= used;
    if (closer.count === 0) pieces.splice(at, 1);
    if (opener.count === 0) {
      pieces.splice(from, 1);
      at -= 1;
    }
  }
  return settle(pieces);
}

/** What did not find a partner is text. */
function settle(pieces: Piece[]): Inline[] {
  const settled: Inline[] = [];
  for (const piece of pieces) {
    let text: string;
    if (piece.type === "delimiter") text = piece.char.repeat(piece.count);
    else if (piece.type === "bracket") text = piece.image ? "![" : "[";
    else if (piece.type === "text") text = piece.text;
    else {
      settled.push(piece);
      continue;
    }
    if (!text) continue;
    const last = settled.at(-1);
    if (last?.type === "text") last.text += text;
    else settled.push({ type: "text", text });
  }
  return pairUnderlines(settled);
}

/**
 * Markdown has no sign for underlined text, so the tags <u> and </u> stand for it when both are at
 * the same level. Written in any other way, for example with an attribute, they stay plain tags.
 */
function pairUnderlines(nodes: Inline[]): Inline[] {
  const paired: Inline[] = [];
  /** Where the last <u> stands. An underline has no other one inside it. */
  let open = -1;
  for (const node of nodes) {
    const tag = node.type === "html" ? node.text : "";
    if (tag === "</u>" && open >= 0 && open < paired.length - 1) {
      paired.push({ type: "underline", children: paired.splice(open).slice(1) });
      open = -1;
      continue;
    }
    if (tag === "<u>") open = paired.length;
    paired.push(node);
  }
  return paired;
}
