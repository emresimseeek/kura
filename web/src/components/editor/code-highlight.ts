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

/** The languages to choose from. Mermaid is drawn instead of colored. */
export const languages = [...lowlight.listLanguages(), "mermaid"].sort();

/** The languages worth guessing at. The others look too much like one of these, or like prose. */
const guessable =
  "javascript typescript json bash python go java c cpp csharp rust kotlin swift php ruby sql css xml yaml diff";
const subset = guessable.split(" ");

/** Below this, a few common words of a log or a sentence would be enough for a match. */
const certain = 5;
/** The start of the code tells its language, and is quick to look at. */
const sampleLength = 2_000;

const guesses = new Map<string, string | null>();

/** The language that code looks like, or null when nothing fits well. For display only. */
export function guessLanguage(text: string): string | null {
  if (!text.trim() || text.length > longest) return null;
  if (isJson(text)) return "json";
  const sample = text.slice(0, sampleLength);
  let guess = guesses.get(sample);
  if (guess === undefined) {
    const { language, relevance = 0 } = lowlight.highlightAuto(sample, { subset }).data ?? {};
    guess = relevance >= certain ? (language ?? null) : null;
    if (guesses.size >= 100) guesses.clear();
    guesses.set(sample, guess);
  }
  return guess;
}

function isJson(text: string): boolean {
  if (!/^\s*[[{]/.test(text)) return false;
  try {
    JSON.parse(text);
    return true;
  } catch {
    return false;
  }
}

/** The colored parts of the code and its language, guessed when it is not given. */
export function highlightCode(given: string | null, text: string) {
  const language = given ?? guessLanguage(text);
  return { language, nodes: language ? highlight(language, text).children : [] };
}

/** For the editor, which asks for a guess only when no language is given. */
export const highlighter = {
  ...lowlight,
  registered: () => true,
  highlight,
  highlightAuto: (text: string) => highlight(guessLanguage(text) ?? "", text),
};
