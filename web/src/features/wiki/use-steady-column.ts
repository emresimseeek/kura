import { useLayoutEffect, useRef } from "react";

/**
 * Keeps the left edge of a page where it is while somebody writes. A page is as wide as its widest
 * table and in the middle, so without this each letter in such a table would move all of it. From
 * the first change on the page grows to the right only. Saved or discarded, it is in the middle again.
 */
export function useSteadyColumn(writing: boolean) {
  const column = useRef<HTMLDivElement>(null);
  const width = useRef(0);

  useLayoutEffect(() => {
    const element = column.current;
    if (!element) return;
    let held = false;
    const hold = () => {
      held = true;
      element.style.marginLeft = `max(0px, (100% - ${width.current}px) / 2)`;
    };
    // The first change is in the page already, but the width was last measured before it.
    if (writing && width.current) hold();
    const observer = new ResizeObserver(() => {
      if (held) return;
      width.current = element.offsetWidth;
      // A text that waited unsaved from an earlier visit.
      if (writing) hold();
    });
    observer.observe(element);
    return () => {
      observer.disconnect();
      element.style.marginLeft = "";
    };
  }, [writing]);

  return column;
}
