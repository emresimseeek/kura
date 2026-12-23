import { t } from "@/i18n";

/*
 * What a table needs around it, the same while reading and while editing:
 *
 *   .table-box       as wide as the table, up to the room there is (content.css)
 *     .tableWrapper  scrolls where that is not enough
 *       table
 *     .table-bar     its scroll bar, which stays in view as long as the table is
 *       div          as wide as the table
 *
 * CSS does the sizes. Only whether something is cut off has to be measured.
 */

/** From this many characters in a line on, a column may wrap and says how wide it wants to be. */
const longFrom = 20;

/** From here on a longer text no longer makes a column wider. See --chars in content.css. */
const longest = 43;

/** For the first cell of a column with so many characters in its longest line. */
export const columnAttributes = (characters: number) =>
  characters < longFrom ? null : { "data-long": "", chars: Math.min(characters, longest) };

interface Parts {
  box: HTMLElement;
  scroller: HTMLElement;
  table: HTMLTableElement;
  bar: HTMLElement;
  /** What takes the focus and has a name. */
  focusable: HTMLElement;
}

const watched = new WeakMap<Element, Parts>();

/** Shared by all tables, so that it reads all of them before it changes one. */
const sizes = new ResizeObserver((entries) => {
  const changed = new Set(entries.map(({ target }) => watched.get(target)));
  const measured = [...changed].flatMap((parts) => {
    // Without a size in a folded part. It is told again when that opens.
    if (!parts?.scroller.clientWidth) return [];
    const { box, scroller, table } = parts;
    const end = box.parentElement?.getBoundingClientRect().right ?? Number.POSITIVE_INFINITY;
    const width = table.offsetWidth;
    return [
      {
        parts,
        width,
        scrolls: width > scroller.clientWidth + 1,
        more: isMore(parts),
        beyond: box.getBoundingClientRect().right > end + 1,
        first: table.rows[0]?.cells[0]?.offsetWidth ?? 0,
      },
    ];
  });
  for (const { parts, width, scrolls, more, beyond, first } of measured) {
    const { box, scroller, bar, focusable } = parts;
    box.toggleAttribute("data-fits", !scrolls);
    box.toggleAttribute("data-scrolls", scrolls);
    box.toggleAttribute("data-more", more);
    box.toggleAttribute("data-beyond", beyond);
    if (bar.firstElementChild instanceof HTMLElement) {
      bar.firstElementChild.style.width = `${width}px`;
    }
    // What is scrolled into view stands beside the first column and not below it.
    scroller.style.scrollPaddingLeft = scrolls ? `${first}px` : "";
    if (scrolls) {
      focusable.tabIndex = 0;
      focusable.setAttribute("role", "region");
      focusable.setAttribute("aria-label", t("editor.tableScrolls"));
    } else {
      for (const name of ["tabindex", "role", "aria-label"]) focusable.removeAttribute(name);
    }
  }
});

/** Whether the table goes on at the right. */
const isMore = ({ scroller, table }: Parts) =>
  table.offsetWidth - scroller.clientWidth - scroller.scrollLeft > 1;

/**
 * Keeps the marks and the scroll bar of a table right, until the function it returns is called.
 * While editing the bar takes the focus, because the text keeps it everywhere else.
 */
export function watchTable(box: HTMLElement, focus: "table" | "bar" = "table"): () => void {
  const scroller = box.querySelector<HTMLElement>(":scope > .tableWrapper");
  const table = scroller?.querySelector("table");
  const bar = box.querySelector<HTMLElement>(":scope > .table-bar");
  if (!scroller || !table || !bar) return () => {};
  const parts = { box, scroller, table, bar, focusable: focus === "bar" ? bar : scroller };

  const listening = new AbortController();
  const options = { signal: listening.signal, passive: true };
  // Setting the place of one tells its own listener too, which must not answer: by then the other
  // one can be further, in the middle of a smooth movement.
  const set = new Map([
    [scroller, 0],
    [bar, 0],
  ]);
  const follow = (from: HTMLElement, to: HTMLElement) => {
    from.addEventListener(
      "scroll",
      () => {
        if (from === scroller) box.toggleAttribute("data-more", isMore(parts));
        if (set.get(from) === from.scrollLeft) return;
        set.set(from, from.scrollLeft);
        to.scrollLeft = from.scrollLeft;
        set.set(to, to.scrollLeft);
      },
      options,
    );
  };
  follow(scroller, bar);
  follow(bar, scroller);

  for (const element of [scroller, table]) {
    watched.set(element, parts);
    sizes.observe(element);
  }
  return () => {
    listening.abort();
    for (const element of [scroller, table]) sizes.unobserve(element);
  };
}
