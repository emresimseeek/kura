import { openFoldAround } from "./folds";

/** Those that lists of headings count: not the ones in quotes and lists, but those in folded parts. */
const counted =
  ".rich-text > [data-level], .rich-text > .fold [data-type='detailsContent'] > [data-level]";

/** Shows a heading, counted from the top of the text, and puts the focus on its link. */
export function showHeading(root: ParentNode | null, index: number) {
  const heading = root?.querySelectorAll(counted)[index];
  if (!heading) return;
  openFoldAround(heading);
  heading.scrollIntoView({ block: "start" });
  // Not into the text: the next key would write there.
  heading.querySelector<HTMLElement>(".heading-link")?.focus({ preventScroll: true });
}
