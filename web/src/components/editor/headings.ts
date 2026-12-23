import { openFoldAround } from "./folds";

/** Those that lists of headings count: not the ones in quotes and lists, but those in folded parts. */
const counted =
  ".rich-text > [data-level], .rich-text > .fold [data-type='detailsContent'] > [data-level]";

const byPerson = ["wheel", "touchstart", "pointerdown", "keydown"] as const;

let letGo = () => {};

/**
 * Keeps a heading at the top while what stands around it still loads, such as pictures and lists of
 * issues, until the person does anything.
 */
function hold(heading: Element, around: Element) {
  const observer = new ResizeObserver(() => {
    if (heading.isConnected) heading.scrollIntoView({ block: "start" });
    else letGo();
  });
  const stop = () => {
    observer.disconnect();
    for (const name of byPerson) window.removeEventListener(name, stop, { capture: true });
  };
  for (const name of byPerson) {
    window.addEventListener(name, stop, { capture: true, passive: true });
  }
  letGo = stop;
  observer.observe(around);
}

/** Shows a heading, counted from the top of the text, and puts the focus on its link. */
export function showHeading(root: Element | null, index: number) {
  const heading = root?.querySelectorAll(counted)[index];
  if (!root || !heading) return;
  letGo();
  openFoldAround(heading);
  heading.scrollIntoView({ block: "start" });
  // What stands above and below the text counts too: a short page cannot scroll far enough.
  hold(heading, root.parentElement ?? root);
  // Not into the text: the next key would write there.
  heading.querySelector<HTMLElement>(".heading-link")?.focus({ preventScroll: true });
}
