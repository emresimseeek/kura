import { common, createLowlight } from "lowlight";

const lowlight = createLowlight(common);

type Root = ReturnType<typeof lowlight.highlight>;
export type HighlightNode = Root["children"][number];

/** Coloring very long code would block typing. */
const longest = 50_000;

function highlight(language: string, text: string): Root {
  if (text.length > longest || !lowlight.registered(language))
    return { type: "root", children: [] };
  return lowlight.highlight(language, text);
}

export const languages = [...lowlight.listLanguages()].sort();

/** The colored parts of the code, or nothing for a language that is not known. */
export function highlightCode(language: string, text: string): HighlightNode[] {
  return highlight(language, text).children;
}

/** For the editor. Code without a language stays plain, instead of being guessed at. */
export const highlighter = {
  ...lowlight,
  highlight,
  highlightAuto: (): Root => ({ type: "root", children: [] }),
};
