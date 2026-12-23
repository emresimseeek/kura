import { parseMarkdown } from "@/components/editor/markdown/blocks";
import type { Block } from "@/components/editor/markdown/syntax";

/** The same for one block, with what is inside of it. */
export function boxesIn(block: Block): number[] {
  if (block.type === "quote" || block.type === "fold") return block.children.flatMap(boxesIn);
  if (block.type !== "list") return [];
  return block.items.flatMap(({ box, children }) => [
    ...(box === null ? [] : [box]),
    ...children.flatMap(boxesIn),
  ]);
}

/** Where the signs of all checkboxes stand in a text, in its order. */
export const boxesOf = (markdown: string) =>
  parseMarkdown(markdown).flatMap(({ block }) => boxesIn(block));

/** The boxes in which two texts differ. Null when anything else is different, or nothing is. */
function changedBoxes(before: string, after: string): number[] | null {
  if (before.length !== after.length || before === after) return null;
  const places: number[] = [];
  for (let at = 0; at < before.length; at += 1) if (before[at] !== after[at]) places.push(at);
  if (!places.every((at) => " xX".includes(after[at] ?? "") && before[at - 1] === "[")) return null;
  const boxes = new Set(boxesOf(before));
  return places.every((at) => boxes.has(at)) ? places : null;
}

/**
 * Whether two texts are the same but for boxes that were ticked or cleared. The server has the same
 * rule in internal/refs/ticks.go, and a table in testdata there holds both to it.
 */
export const onlyBoxesDiffer = (before: string, after: string) =>
  changedBoxes(before, after) !== null;

function lineAround(text: string, at: number) {
  const from = Math.max(text.lastIndexOf("\n", at), text.lastIndexOf("\r", at)) + 1;
  const length = text.slice(from).search(/[\r\n]/);
  return { from, line: length < 0 ? text.slice(from) : text.slice(from, from + length) };
}

/**
 * Sets the boxes that somebody ticked in a text again in a newer version of it. A box is known by
 * its line, which must stand in both exactly once. Lost says that one was not found.
 */
export function moveTicks(before: string, ticked: string, newer: string) {
  const old = boxesOf(before).map((at) => lineAround(before, at).line);
  const now = boxesOf(newer).map((at) => ({ at, line: lineAround(newer, at).line }));
  let text = newer;
  let lost = false;
  for (const place of changedBoxes(before, ticked) ?? []) {
    const { from, line } = lineAround(before, place);
    const sign = ticked[place] ?? " ";
    const done = ticked.slice(from, from + line.length);
    const found = now.filter((box) => box.line === line);
    const already = now.filter((box) => box.line === done);
    const known = old.filter((other) => other === line).length === 1;
    const box = found[0];
    if (known && box && found.length === 1) {
      text = text.slice(0, box.at) + sign + text.slice(box.at + 1);
    } else if (!known || found.length > 0 || already.length !== 1) {
      lost = true;
    }
  }
  return { text, lost };
}

/** What was edited and is not saved, and the revision it started from. */
interface Unsaved {
  title?: string;
  text?: string;
  revision: number;
}

interface Version {
  text: string;
  revision: number;
}

interface TickPlace {
  read: () => Unsaved | null;
  write: (change: Unsaved | null) => void;
  save: (change: Version) => Promise<{ revision: number }>;
  /** Says whether a save was refused because somebody else saved first. */
  isStale: (error: unknown) => boolean;
  /** Loads what the others saved. */
  load: () => Promise<Version>;
  /** Puts the unsaved text on top of what the others saved. Lost says that a tick has no place there. */
  move: (change: Unsaved | null, lost: boolean) => void;
  /** Called with the version that the unsaved text is compared with. */
  onBase: (base: Version) => void;
}

/** Somebody who keeps saving at the same moment is not fought for ever. */
const mostMoves = 5;

/**
 * Saves ticked boxes, one request after the other: what is ticked while one is on its way goes
 * together after it. Once words were typed too it stops, and the text waits to be saved by hand.
 */
export async function saveTicks(start: Version, place: TickPlace): Promise<void> {
  let base = start;
  /** The unsaved text while it has nothing but ticks in it. */
  const ticked = () => {
    const change = place.read();
    if (change?.title !== undefined || change?.text === undefined) return null;
    return onlyBoxesDiffer(base.text, change.text) ? change.text : null;
  };
  for (let moves = 0; ; ) {
    place.onBase(base);
    const text = ticked();
    if (text === null) return;
    try {
      const { revision } = await place.save({ text, revision: base.revision });
      base = { text, revision };
      const latest = place.read();
      if (latest) {
        const same = latest.title === undefined && (latest.text ?? text) === text;
        place.write(same ? null : { ...latest, revision });
      }
    } catch (error) {
      if (!place.isStale(error) || moves === mostMoves) throw error;
      moves += 1;
      const newer = await place.load();
      const latest = ticked();
      if (latest === null) {
        // Taken back meanwhile, or words or a title were typed, about which the person is asked.
        const left = place.read();
        if (left?.title === undefined && left?.text === base.text) place.move(null, false);
        return;
      }
      const { text: moved, lost } = moveTicks(base.text, latest, newer.text);
      base = newer;
      place.move(moved === newer.text ? null : { text: moved, revision: newer.revision }, lost);
    }
  }
}
