/*
 * Folded parts on the screen, the same for reading and for editing. While reading they are <details>,
 * and in the editor a box with a button, because there the label can be edited. Whether one is open
 * is never part of the text.
 */

const openClass = "is-open";

const isOpen = (fold: Element) =>
  fold instanceof HTMLDetailsElement ? fold.open : fold.classList.contains(openClass);

export function setFold(fold: Element, open: boolean) {
  if (fold instanceof HTMLDetailsElement) {
    fold.open = open;
    return;
  }
  fold.classList.toggle(openClass, open);
  fold.querySelector(":scope > button")?.setAttribute("aria-expanded", String(open));
}

export const toggleFold = (fold: Element) => setFold(fold, !isOpen(fold));

/** For places in the page that may be hidden in one. */
export function openFoldAround(element: Element) {
  const fold = element.closest(".fold");
  if (fold) setFold(fold, true);
}

// Paper cannot be opened, so everything is.
let forPrint: Element[] = [];
window.addEventListener("beforeprint", () => {
  forPrint = [...document.querySelectorAll(".fold")].filter((fold) => !isOpen(fold));
  for (const fold of forPrint) setFold(fold, true);
});
window.addEventListener("afterprint", () => {
  for (const fold of forPrint) setFold(fold, false);
  forPrint = [];
});
