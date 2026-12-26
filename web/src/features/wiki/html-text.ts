const skippedTags = new Set(["script", "style", "noscript", "template"]);
const blockTags = new Set([
  "address",
  "article",
  "aside",
  "blockquote",
  "br",
  "caption",
  "dd",
  "details",
  "dialog",
  "div",
  "dl",
  "dt",
  "fieldset",
  "figcaption",
  "figure",
  "footer",
  "form",
  "h1",
  "h2",
  "h3",
  "h4",
  "h5",
  "h6",
  "header",
  "hr",
  "li",
  "main",
  "nav",
  "ol",
  "p",
  "pre",
  "section",
  "summary",
  "table",
  "tbody",
  "td",
  "tfoot",
  "th",
  "thead",
  "title",
  "tr",
  "ul",
]);

const namedEntities: Record<string, string> = {
  amp: "&",
  lt: "<",
  gt: ">",
  quot: '"',
  apos: "'",
  nbsp: " ",
};

function decodeEntities(raw: string): string {
  return raw.replace(/&(#x[0-9a-fA-F]+|#[0-9]+|[a-zA-Z]+);/g, (whole, body: string) => {
    if (body.startsWith("#x") || body.startsWith("#X")) {
      const code = Number.parseInt(body.slice(2), 16);
      return Number.isFinite(code) && code > 0 && code <= 0x10ffff
        ? String.fromCodePoint(code)
        : whole;
    }
    if (body.startsWith("#")) {
      const code = Number.parseInt(body.slice(1), 10);
      return Number.isFinite(code) && code > 0 && code <= 0x10ffff
        ? String.fromCodePoint(code)
        : whole;
    }
    return namedEntities[body.toLowerCase()] ?? whole;
  });
}

function isTagNameChar(code: number): boolean {
  return (
    (code >= 97 && code <= 122) ||
    (code >= 65 && code <= 90) ||
    (code >= 48 && code <= 57) ||
    code === 45 ||
    code === 58
  );
}

function skipTagEnd(src: string, from: number): number {
  let quote = "";
  for (let i = from; i < src.length; i += 1) {
    const ch = src[i] ?? "";
    if (quote) {
      if (ch === quote) quote = "";
      continue;
    }
    if (ch === '"' || ch === "'") quote = ch;
    else if (ch === ">") return i;
  }
  return -1;
}

function findEndTag(src: string, from: number, tag: string): number {
  const lower = src.toLowerCase();
  const needle = `</${tag}`;
  let pos = from;
  while (pos < lower.length) {
    const idx = lower.indexOf(needle, pos);
    if (idx < 0) return -1;
    const after = idx + needle.length;
    const next = lower[after] ?? "";
    if (next === ">") return after + 1;
    if (
      next === " " ||
      next === "\t" ||
      next === "\n" ||
      next === "\r" ||
      next === "\f" ||
      next === "/"
    ) {
      const close = lower.indexOf(">", after);
      return close < 0 ? -1 : close + 1;
    }
    pos = after;
  }
  return -1;
}

/**
 * Extracts plain text from an HTML page for print output without invoking the browser's HTML parser
 * inside Kura's origin.
 */
export function htmlToText(src: string): string {
  let out = "";
  let inTag = false;
  let quote = "";
  let skipUntil = "";
  let spacePending = false;
  let newlinePending = false;

  const emitSpace = (newline: boolean) => {
    if (!out) return;
    if (newline) newlinePending = true;
    else spacePending = true;
  };
  const flushGap = () => {
    if (newlinePending) out += "\n";
    else if (spacePending) out += " ";
    newlinePending = false;
    spacePending = false;
  };
  const appendText = (raw: string) => {
    const text = decodeEntities(raw);
    let inSpace = false;
    for (const ch of text) {
      if (/\s/.test(ch)) {
        inSpace = true;
        continue;
      }
      if (inSpace && out) {
        flushGap();
        if (out && !out.endsWith("\n") && !out.endsWith(" ")) out += " ";
      } else if (out) {
        flushGap();
      }
      inSpace = false;
      out += ch;
    }
    if (inSpace && out) spacePending = true;
  };

  let i = 0;
  while (i < src.length) {
    if (skipUntil) {
      const end = findEndTag(src, i, skipUntil);
      if (end < 0) break;
      i = end;
      skipUntil = "";
      emitSpace(true);
      continue;
    }
    if (inTag) {
      const ch = src[i] ?? "";
      if (quote) {
        if (ch === quote) quote = "";
        i += 1;
        continue;
      }
      if (ch === '"' || ch === "'") quote = ch;
      else if (ch === ">") inTag = false;
      i += 1;
      continue;
    }
    const next = src.indexOf("<", i);
    if (next < 0) {
      appendText(src.slice(i));
      break;
    }
    if (next > i) appendText(src.slice(i, next));
    i = next;
    if (src.startsWith("<!--", i)) {
      const close = src.indexOf("-->", i + 4);
      if (close < 0) break;
      i = close + 3;
      continue;
    }
    if (i + 1 >= src.length) break;
    const afterLt = src[i + 1] ?? "";
    if (afterLt === "!" || afterLt === "?") {
      inTag = true;
      i += 2;
      continue;
    }
    const closing = afterLt === "/";
    const nameStart = i + (closing ? 2 : 1);
    let nameEnd = nameStart;
    while (nameEnd < src.length && isTagNameChar(src.charCodeAt(nameEnd))) nameEnd += 1;
    if (nameEnd === nameStart) {
      appendText("<");
      i += 1;
      continue;
    }
    const tag = src.slice(nameStart, nameEnd).toLowerCase();
    if (blockTags.has(tag)) emitSpace(tag !== "td" && tag !== "th");
    if (!closing && skippedTags.has(tag)) {
      const endPos = skipTagEnd(src, nameEnd);
      if (endPos < 0) break;
      const attrs = src.slice(nameEnd, endPos).trim();
      if (!attrs.endsWith("/")) skipUntil = tag;
      i = endPos + 1;
      continue;
    }
    inTag = true;
    i = nameEnd;
  }
  return out.trim();
}
