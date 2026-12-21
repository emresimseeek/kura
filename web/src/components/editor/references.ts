import type { Inline } from "./markdown/syntax";

const issueKey = /[A-Z][A-Z0-9]{1,9}-[1-9][0-9]*/g;
const address = /(?:\b[a-z][a-z\d+.-]*:\/\/|\bwww\.|\bmailto:)[^\s<>[\]()]*/gi;
const wordEnd = /[\p{L}\p{N}_]/u;

export interface KeyMatch {
  key: string;
  from: number;
  to: number;
}

/**
 * Finds issue keys the way the server does: whole words only, so not in NOVA-12-rc, in a path or in
 * a web address.
 */
export function findIssueKeys(text: string): KeyMatch[] {
  const found: KeyMatch[] = [];
  let addresses: [number, number][] | undefined;
  for (const match of text.matchAll(issueKey)) {
    const from = match.index;
    const to = from + match[0].length;
    const before = text[from - 1] ?? "";
    const after = text[to] ?? "";
    if (wordEnd.test(before) || (before && "-/\\".includes(before)) || wordEnd.test(after))
      continue;
    if ((after === "-" || after === "/") && wordEnd.test(text[to + 1] ?? "")) continue;
    addresses ??= [...text.matchAll(address)].map((m) => [m.index, m.index + m[0].length]);
    if (addresses.some(([start, end]) => from >= start && to <= end)) continue;
    found.push({ key: match[0], from, to });
  }
  return found;
}

/** The person behind a mention, [@Name](/u/ID). Null for every other link. */
export function userLink(
  link: Extract<Inline, { type: "link" }>,
): { id: string; label: string } | null {
  const id = /^\/u\/([\w-]+)$/.exec(link.href)?.[1];
  const [name, ...rest] = link.children;
  if (!id || link.title !== null || rest.length > 0 || name?.type !== "text") return null;
  return name.text.length > 1 && name.text.startsWith("@")
    ? { id, label: name.text.slice(1) }
    : null;
}

/**
 * A path on this site. "//host" and "/\host" lead somewhere else, and so does "/", a tab and
 * "/host", because browsers drop tabs and line breaks from an address.
 */
export function isOwnPath(href: string): boolean {
  return /^\/(?![/\\])[^\t\n\r]*$/.test(href);
}

/** Only addresses that cannot run code. Everything else is shown as text. */
export function isSafeHref(href: string): boolean {
  return isOwnPath(href) || /^(?:https?:\/\/|mailto:)[^\s]/i.test(href);
}

/** A path that a screen of this app answers, and not the server with a file. */
export function isScreenPath(href: string): boolean {
  return isOwnPath(href) && !href.startsWith("/api/");
}

const widthMark = /^([^#]+)#width=([1-9]\d{1,3})$/;

/**
 * The width chosen for a picture stands behind its address, as in /api/v1/files/ID#width=320. There
 * it changes nothing for other programs, which show the picture in its own size.
 */
export function splitWidth(address: string): { src: string; width: number | null } {
  const [, src, width] = (isOwnPath(address) && widthMark.exec(address)) || [];
  return src ? { src, width: Number(width) } : { src: address, width: null };
}

export function joinWidth(src: string, width: number | null): string {
  return width ? `${src.replace(/#.*$/, "")}#width=${width}` : src;
}
