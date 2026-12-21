export interface Heading {
  level: number;
  text: string;
  /** Which heading of the page it is, counted from the top. */
  index: number;
}

/** The "#" headings of a Markdown text, leaving out code blocks. */
export function outline(markdown: string): Heading[] {
  const headings: Heading[] = [];
  let fence = "";
  for (const line of markdown.split("\n")) {
    const mark = /^ {0,3}(```|~~~)/.exec(line)?.[1];
    if (mark) {
      if (!fence) fence = mark;
      else if (mark === fence) fence = "";
      continue;
    }
    const match = fence ? null : /^ {0,3}(#{1,6})\s+(.*?)\s*#*\s*$/.exec(line);
    if (!match?.[1] || !match[2]) continue;
    const text = match[2].replace(/\[([^\]]*)\]\([^)]*\)/g, "$1").replace(/[*_`~]/g, "");
    headings.push({ level: match[1].length, text, index: headings.length });
  }
  return headings;
}
