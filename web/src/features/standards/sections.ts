import type { Standard, StandardMissing, StandardSection } from "@/api/types";
import { parseMarkdown, type SourceBlock } from "@/components/editor/markdown/blocks";
import type { Block, Inline } from "@/components/editor/markdown/syntax";
import { fold } from "@/lib/text";

// What a standard asks for, worked out in the browser while someone types. The rules are those of
// docs/api.md, and the server has the last word.

export const noStandard: Standard = {
  body: "",
  sections: [],
  fields: [],
  done: [],
  asks_from: null,
};

/** Headings are compared without case, accents and punctuation. */
export function sectionKey(heading: string): string {
  return fold(heading.normalize("NFKD"))
    .replace(/[^\p{L}\p{Nd}]+/gu, " ")
    .trim();
}

function plainText(nodes: Inline[]): string {
  return nodes
    .map((node) => {
      if ("children" in node) return plainText(node.children);
      if (node.type === "image") return node.alt;
      return node.type === "break" ? " " : node.type === "html" ? "" : node.text;
    })
    .join("")
    .trim();
}

interface Heading {
  text: string;
  key: string;
  level: number;
  /** Where it starts and ends in the source. */
  from: number;
  to: number;
}

/** Headings in code, lists and quotes do not count. */
function headingsOf(blocks: SourceBlock[]): Heading[] {
  return blocks.flatMap(({ block, from, to }) => {
    if (block.type !== "heading") return [];
    const text = plainText(block.children);
    return [{ text, key: sectionKey(text), level: block.level, from, to }];
  });
}

interface Section extends Heading {
  /** Where the text below the heading ends. */
  end: number;
  /** The headings inside, which are no sections themselves. */
  inner: Heading[];
}

/**
 * The parts of a text that begin with one of these headings. A part ends at the next heading of
 * the same or a higher level, or where another part begins.
 */
function readSections(markdown: string, wanted: ReadonlySet<string>): Section[] {
  const headings = headingsOf(parseMarkdown(markdown));
  return headings.flatMap((heading, index) => {
    if (!wanted.has(heading.key)) return [];
    const rest = headings.slice(index + 1);
    const next = rest.findIndex((item) => item.level <= heading.level || wanted.has(item.key));
    const inner = next < 0 ? rest : rest.slice(0, next);
    return [{ ...heading, inner, end: rest[next]?.from ?? markdown.length }];
  });
}

const keysOf = (sections: StandardSection[]) =>
  new Set(sections.map((section) => sectionKey(section.heading)));

/**
 * A line in the form in which it is compared with the guidance: without list marks, checkboxes,
 * spaces, signs of formatting, which the editor may write in another way, and the ID of a file,
 * which copies change. Empty when no letter or digit is left.
 */
function statement(line: string): string {
  if (/^\s*(?:(?:[-+*]|\d{1,9}[.)])\s+)*(?:`{3,}[^`]*|~{3,}.*)$/.test(line)) return "";
  const text = line
    .trim()
    .replace(/^(?:(?:[-+*]|\d{1,9}[.)])(?:[ \t]+|$))*(?:\[[ xX]?\](?:[ \t]+|$))?/, "")
    .replace(/\/api\/v1\/files\/[A-Za-z0-9-]+/g, "/files");
  return /[\p{L}\p{Nd}]/u.test(text) ? text.replace(/[\s\\*_`]+/g, "") : "";
}

const statements = (source: string) =>
  source
    .split(/\r\n?|\n/)
    .map(statement)
    .filter(Boolean);

function hasOwnText(source: string, guidance: string): boolean {
  const known = new Set(statements(guidance));
  return statements(source).some((line) => !known.has(line));
}

/** The text of a section without any heading in it. */
function textOf(markdown: string, section: Section): string {
  const from = [section, ...section.inner];
  return from
    .map((heading, index) => markdown.slice(heading.to, from[index + 1]?.from ?? section.end))
    .join("\n");
}

/** The required sections that a text lacks, in the order of the standard. */
export function missingSections(
  markdown: string,
  sections: StandardSection[],
  onlyRequired = true,
): StandardMissing[] {
  const found = readSections(markdown, keysOf(sections));
  return sections
    .filter((section) => section.required || !onlyRequired)
    .filter((section) => {
      const key = sectionKey(section.heading);
      return !found.some(
        (item) => item.key === key && hasOwnText(textOf(markdown, item), section.guidance),
      );
    })
    .map((section) => ({ kind: "section", name: section.heading }));
}

/** Whether a text has a heading for every section. They may still be empty. */
export function hasHeadings(markdown: string, sections: StandardSection[]): boolean {
  const keys = new Set(headingsOf(parseMarkdown(markdown)).map((heading) => heading.key));
  return sections.every((section) => keys.has(sectionKey(section.heading)));
}

/** All headings of a body with the text below each one, for the form that edits a standard. */
export function sectionsOfBody(
  body: string,
  isRequired: (key: string) => boolean,
): StandardSection[] {
  const headings = headingsOf(parseMarkdown(body));
  return headings.map((heading, index) => ({
    heading: heading.text,
    required: isRequired(heading.key),
    guidance: body.slice(heading.to, headings[index + 1]?.from).trim(),
  }));
}

/** Joins parts of a text with one empty line between them. */
function join(...parts: string[]): string {
  const filled = parts
    .map((part) => part.replace(/^(?:[ \t]*(?:\r\n?|\n))+|\s+$/g, ""))
    .filter(Boolean);
  return filled.length > 0 ? `${filled.join("\n\n")}\n` : "";
}

/**
 * Puts a text into a section and replaces the guidance there. A section that the text lacks is
 * added at the place it has in the standard.
 */
export function fillSection(
  markdown: string,
  standard: Pick<Standard, "body" | "sections">,
  heading: string,
  text: string,
): string {
  const key = sectionKey(heading);
  const found = readSections(markdown, keysOf(standard.sections));
  const existing = found.find((section) => section.key === key);
  if (existing) {
    const guidance =
      standard.sections.find((section) => sectionKey(section.heading) === key)?.guidance ?? "";
    const to = existing.inner[0]?.from ?? existing.end;
    const own = markdown.slice(existing.to, to);
    return join(
      markdown.slice(0, existing.to),
      hasOwnText(own, guidance) ? own : "",
      text,
      markdown.slice(to),
    );
  }
  const order = standard.sections.map((section) => sectionKey(section.heading));
  const later = order.slice(order.indexOf(key) + 1);
  const next = found.find((section) => later.includes(section.key));
  const at = next?.from ?? markdown.length;
  const level =
    headingsOf(parseMarkdown(standard.body)).find((item) => item.key === key)?.level ?? 2;
  return join(
    markdown.slice(0, at),
    `${"#".repeat(level)} ${heading}\n\n${text}`,
    markdown.slice(at),
  );
}

/** Adds a section with its guidance, so that there is a place to write. */
export function addSection(
  markdown: string,
  standard: Pick<Standard, "body" | "sections">,
  heading: string,
): string {
  const key = sectionKey(heading);
  if (readSections(markdown, new Set([key])).length > 0) return markdown;
  const section = standard.sections.find((item) => sectionKey(item.heading) === key);
  return fillSection(markdown, standard, heading, section?.guidance ?? "");
}

/**
 * Brings a text into the form of a standard and keeps every word of it. What was written under a
 * heading that the standard has goes there, and other headings follow at the end. Guidance of the
 * standard it had before is left out.
 */
export function intoStandard(markdown: string, next: Standard, before = noStandard): string {
  const nextKeys = keysOf(next.sections);
  const keys = new Set([...nextKeys, ...keysOf(before.sections)]);
  const guidance = (key: string) =>
    [...before.sections, ...next.sections]
      .filter((section) => sectionKey(section.heading) === key)
      .map((section) => section.guidance)
      .join("\n");

  let body = next.body;
  let position = 0;
  const loose: string[] = [];
  const kept: string[] = [];
  const used = new Set<string>();
  for (const section of readSections(markdown, keys)) {
    loose.push(markdown.slice(position, section.from));
    position = section.end;
    if (!hasOwnText(textOf(markdown, section), guidance(section.key))) continue;
    if (nextKeys.has(section.key) && !used.has(section.key)) {
      used.add(section.key);
      body = fillSection(body, next, section.text, markdown.slice(section.to, section.end));
    } else {
      kept.push(markdown.slice(section.from, section.end));
    }
  }
  loose.push(markdown.slice(position));
  return join(...loose, body, ...kept);
}

const checkedKeys = ["How it was checked", "Nasıl kontrol edildi"].map(sectionKey);

/**
 * The section that says how the work was checked: the one of the standard or of the text, or else a
 * new one with this heading. The standard comes back with it, because it may only ask for it at the end.
 */
export function checkedSection(
  markdown: string,
  standard: Standard,
  heading: string,
): { heading: string; standard: Standard } {
  const isOne = (text: string) => checkedKeys.includes(sectionKey(text));
  const own = standard.sections.find((section) => isOne(section.heading));
  if (own) return { heading: own.heading, standard };
  const written = headingsOf(parseMarkdown(markdown)).find((item) => isOne(item.text));
  const section = { heading: written?.text ?? heading, required: true, guidance: "" };
  return {
    heading: section.heading,
    standard: { ...standard, sections: [...standard.sections, section] },
  };
}

/** How many boxes of a text are not ticked. */
export function openBoxes(markdown: string): number {
  const count = (blocks: Block[]): number =>
    blocks.reduce((sum, block) => {
      if (block.type === "quote") return sum + count(block.children);
      if (block.type !== "list") return sum;
      return block.items.reduce(
        (open, item) => open + (item.checked === false ? 1 : 0) + count(item.children),
        sum,
      );
    }, 0);
  return count(parseMarkdown(markdown).map((part) => part.block));
}
