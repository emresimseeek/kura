import { type RefObject, useEffect, useRef, useState } from "react";
import { t } from "@/i18n";
import { useDark } from "@/lib/theme";
import type { Drawing, Problem } from "./draw-diagram";

/** Longer texts are not drawn, because the page stands still while a diagram is laid out. */
const longest = 20_000;

export const isDiagram = (language: string | null) => language?.toLowerCase() === "mermaid";

interface Diagram {
  /** The text that this is about. It is behind while the next drawing is on its way. */
  text: string;
  /** The last drawing that worked. */
  drawing: Drawing | null;
  problem: Problem | null;
}

/** Draws a text once its element comes near the screen, and not before. */
export function useDiagram(
  text: string,
  place: RefObject<HTMLElement | null>,
  delay = 0,
): Diagram | null {
  const dark = useDark();
  const [isNear, setIsNear] = useState(false);
  const [diagram, setDiagram] = useState<Diagram | null>(null);
  const isLarge = text.length > longest;
  const isEmpty = !text.trim();

  useEffect(() => {
    const element = place.current;
    if (!element || isNear) return;
    const observer = new IntersectionObserver(
      (entries) => {
        if (entries.some((entry) => entry.isIntersecting)) setIsNear(true);
      },
      { rootMargin: "200px" },
    );
    observer.observe(element);
    return () => observer.disconnect();
  }, [place, isNear]);

  useEffect(() => {
    if (!isNear || isLarge || isEmpty) return;
    const wanted = new AbortController();
    const show = (drawing: Drawing | null, problem: Problem | null) => {
      if (wanted.signal.aborted) return;
      setDiagram((before) => ({ text, drawing: drawing ?? before?.drawing ?? null, problem }));
    };
    const draw = async () => {
      try {
        const { drawDiagram } = await import("./draw-diagram");
        const outcome = await drawDiagram(text, dark, wanted.signal);
        if (!outcome) return;
        if ("drawing" in outcome) show(outcome.drawing, null);
        else show(null, outcome.problem);
      } catch {
        show(null, { kind: "failed", line: null });
      }
    };
    const timer = setTimeout(draw, delay);
    return () => {
      clearTimeout(timer);
      wanted.abort();
    };
  }, [text, dark, delay, isNear, isLarge, isEmpty]);

  if (isEmpty) return null;
  return isLarge ? { text, drawing: null, problem: { kind: "large", line: null } } : diagram;
}

export function DiagramPicture({ drawing, isOld }: { drawing: Drawing; isOld?: boolean }) {
  const { url, width, height, label } = drawing;
  return (
    <div className="diagram" data-old={isOld || undefined}>
      <img
        src={url}
        width={width}
        height={height}
        alt={label || t("editor.diagram")}
        // A wide diagram scrolls before its text gets too small to read.
        style={{ minWidth: `min(${width}px, 36rem)` }}
      />
    </div>
  );
}

const problems = {
  large: "editor.diagramLarge",
  mistake: "editor.diagramMistake",
  failed: "editor.diagramFailed",
} as const satisfies Record<Problem["kind"], string>;

export function DiagramProblem({ problem: { kind, line } }: { problem: Problem }) {
  return (
    <p className="diagram-problem" role="status">
      {line ? t("editor.diagramMistakeLine", { line }) : t(problems[kind])}
    </p>
  );
}

/** Below the code in the editor. While there is a mistake, the last drawing stays, but faded. */
export function DiagramPreview({ text }: { text: string }) {
  const place = useRef<HTMLDivElement>(null);
  const diagram = useDiagram(text, place, 400);
  return (
    <div ref={place}>
      {diagram?.drawing && (
        <DiagramPicture drawing={diagram.drawing} isOld={diagram.problem !== null} />
      )}
      {diagram?.problem && <DiagramProblem problem={diagram.problem} />}
    </div>
  );
}
