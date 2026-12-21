import mermaid from "mermaid";

export interface Drawing {
  /** The picture as a data address. */
  url: string;
  width: number;
  height: number;
  /** The title and description written in the diagram. */
  label: string;
}

export type Problem = { kind: "large" | "mistake" | "failed"; line: number | null };

export type Outcome = { drawing: Drawing } | { problem: Problem };

/** Fonts of the system, because a picture cannot use those of the page. */
const fontFamily = "ui-sans-serif, system-ui, sans-serif";

/** What a text cannot change about its own drawing. */
const secure = [
  "secure",
  "securityLevel",
  "startOnLoad",
  "suppressErrorRendering",
  "maxTextSize",
  "maxEdges",
  "htmlLabels",
  "dompurifyConfig",
  "arrowMarkerAbsolute",
  "logLevel",
  "layout",
  "theme",
  "themeVariables",
  "themeCSS",
  "darkMode",
  "fontFamily",
  "altFontFamily",
];

const outcomes = new Map<string, Outcome>();
let drawn = 0;
/** The settings are shared by all diagrams, so they are drawn one after the other. */
let queue: Promise<unknown> = Promise.resolve();

/** Draws a diagram. Null when it was no longer wanted once its turn came. */
export function drawDiagram(
  text: string,
  dark: boolean,
  signal: AbortSignal,
): Promise<Outcome | null> {
  const turn = queue.then(async () => {
    if (signal.aborted) return null;
    const key = `${dark} ${text}`;
    const known = outcomes.get(key);
    if (known) return known;
    const outcome = await draw(text, dark);
    if (outcomes.size >= 50) outcomes.clear();
    // Something that failed may work the next time, for example when the network is back.
    if ("drawing" in outcome || outcome.problem.kind !== "failed") outcomes.set(key, outcome);
    return outcome;
  });
  queue = turn;
  return turn;
}

async function draw(text: string, dark: boolean): Promise<Outcome> {
  // Texts are measured on the page, out of sight and without its styles.
  const stage = document.createElement("div");
  stage.style.cssText =
    "all: initial; position: fixed; top: 0; left: -10000px; width: 800px; visibility: hidden";
  stage.setAttribute("aria-hidden", "true");
  document.body.append(stage);
  try {
    mermaid.initialize({
      startOnLoad: false,
      securityLevel: "strict",
      suppressErrorRendering: true,
      maxTextSize: 20_000,
      maxEdges: 300,
      htmlLabels: false,
      layout: "dagre",
      // These two have a layout of their own.
      mindmap: { layout: "cose-bilkent" },
      swimlane: { layout: "swimlane" },
      look: "classic",
      theme: dark ? "dark" : "neutral",
      fontFamily,
      secure,
    });
    drawn += 1;
    const { svg } = await mermaid.render(`diagram-${drawn}`, text, stage);
    return { drawing: toDrawing(svg) };
  } catch (error) {
    return { problem: problemOf(error, text) };
  } finally {
    stage.remove();
  }
}

/** As a picture, the drawing can run no script, load nothing and not touch the page around it. */
function toDrawing(source: string): Drawing {
  const svg = new DOMParser().parseFromString(source, "text/html").querySelector("svg");
  if (!svg) throw new TypeError("The diagram is empty");
  const box = (svg.getAttribute("viewBox") ?? "").trim().split(/[\s,]+/);
  const width = Math.ceil(Number(box[2]) || Number.parseFloat(svg.getAttribute("width") ?? ""));
  const height = Math.ceil(Number(box[3]) || Number.parseFloat(svg.getAttribute("height") ?? ""));
  if (!(width > 0 && height > 0)) throw new TypeError("The diagram has no size");

  svg.setAttribute("width", String(width));
  svg.setAttribute("height", String(height));
  svg.style.maxWidth = "";
  // The serializer adds these itself, and twice would not be valid.
  for (const element of svg.querySelectorAll("foreignObject *")) element.removeAttribute("xmlns");
  const label = ["title", "desc"]
    .map((name) => svg.querySelector(`:scope > ${name}`)?.textContent?.trim())
    .filter(Boolean)
    .join(". ");
  const text = new XMLSerializer().serializeToString(svg);
  return { url: `data:image/svg+xml,${encodeURIComponent(text)}`, width, height, label };
}

function problemOf(error: unknown, text: string): Problem {
  // Also what a browser answers when a part of the library cannot be loaded.
  if (error instanceof TypeError) return { kind: "failed", line: null };
  const message = error instanceof Error ? error.message : String(error);
  if (/limit exceeded/i.test(message)) return { kind: "large", line: null };
  const line = /^(?:Parse|Lexical) error on line (\d+)/.exec(message)?.[1];
  // The settings, comments and empty lines at the start are not counted.
  const isCounted = !/^\s*(?:\n|---)|%%/.test(text);
  return { kind: "mistake", line: line && isCounted ? Number(line) : null };
}
