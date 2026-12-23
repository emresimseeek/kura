import type { StandardMissing } from "@/api/types";
import { openFoldAround } from "@/components/editor/folds";
import { sectionKey } from "./sections";

const headings = ".rich-text :is(h1, h2, h3, h4, h5, h6)";

/** The place of a field on screen. Property puts it on the box around the control. */
export const fieldPlace = (name: string) => ({ "data-field": name });

/** Shows the place of what is missing and puts the cursor there. False when it is not on screen. */
export function jumpTo(root: ParentNode | null, item: StandardMissing): boolean {
  if (!root) return false;
  if (item.kind === "field") {
    const place = root.querySelector<HTMLElement>(`[data-field="${CSS.escape(item.name)}"]`);
    place?.scrollIntoView({ block: "center" });
    place?.querySelector<HTMLElement>("button, input")?.focus({ preventScroll: true });
    return place !== null;
  }
  const key = sectionKey(item.name);
  const heading = [...root.querySelectorAll<HTMLElement>(headings)].find(
    (element) => sectionKey(element.textContent) === key,
  );
  if (!heading) return false;
  openFoldAround(heading);
  heading.scrollIntoView({ block: "center" });
  const editor = heading.closest<HTMLElement>("[contenteditable='true']");
  if (editor) {
    editor.focus({ preventScroll: true });
    const below = heading.nextElementSibling;
    const place = below && !below.matches("h1, h2, h3, h4, h5, h6") ? below : heading;
    // Guidance in one paragraph is selected, so that typing replaces it.
    getSelection()?.selectAllChildren(place);
    if (place.tagName !== "P") getSelection()?.collapseToEnd();
  }
  return true;
}

/** For a place that was added just now. The editor shows it a moment later. */
export function jumpSoon(root: () => ParentNode | null, item: StandardMissing) {
  requestAnimationFrame(() => requestAnimationFrame(() => jumpTo(root(), item)));
}
