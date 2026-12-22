import { parseMarkdown, unfolded } from "@/components/editor/markdown/blocks";
import { plainText } from "@/components/editor/markdown/text";

export interface Heading {
  level: number;
  text: string;
  /** Which heading of the page it is, counted from the top. */
  index: number;
  /** What stands behind # in a link to it. */
  address: string;
}

/** Turkish has a large dotted letter that would become two signs. */
const small = (sign: string) => (sign === "\u0130" ? "i" : sign.toLowerCase());

/**
 * The part of an address that leads to a heading, as on GitHub: small letters, "-" for each space
 * and no other signs. The server has the same rule in internal/refs/address.go, and a table in
 * testdata there holds both to it.
 */
const addressOf = (text: string) =>
  [...text]
    .map((sign) => (sign === " " ? "-" : small(sign)))
    .join("")
    .replace(/[^\p{L}\p{M}\p{Nd}\p{Pc}-]/gu, "");

/**
 * All headings of a text. Those in quotes, lists and code do not count, and those in folded parts
 * do. One without text has a place in the page, but nothing to show in a list.
 */
export function headingsOf(markdown: string): Heading[] {
  const used = new Map<string, number>();
  /** Equal ones get a number. */
  const unique = (name: string) => {
    let address = name;
    while (used.has(address)) {
      const count = (used.get(name) ?? 0) + 1;
      used.set(name, count);
      address = `${name}-${count}`;
    }
    used.set(address, 0);
    return address;
  };
  return unfolded(parseMarkdown(markdown))
    .flatMap(({ block }) => (block.type === "heading" ? [block] : []))
    .map(({ level, children }, index) => {
      const text = plainText(children).replace(/\s+/g, " ").trim();
      const address = addressOf(text);
      return { level, text, index, address: unique(/[^-]/.test(address) ? address : "section") };
    });
}
