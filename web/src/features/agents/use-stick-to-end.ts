import { type RefObject, useEffect, useRef } from "react";

/**
 * Keeps a scroll area at its end while content is added or loads late, unless somebody
 * scrolled up. Another key begins at the end again.
 */
export function useStickToEnd(
  scrollRef: RefObject<HTMLDivElement | null>,
  contentRef: RefObject<HTMLDivElement | null>,
  key: string,
  shown: boolean,
) {
  const stick = useRef(true);

  // biome-ignore lint/correctness/useExhaustiveDependencies: another key begins at the end again
  useEffect(() => {
    const el = scrollRef.current;
    const content = contentRef.current;
    if (!shown || !el || !content) return;
    stick.current = true;
    el.scrollTop = el.scrollHeight;
    const onScroll = () => {
      stick.current = el.scrollHeight - el.scrollTop - el.clientHeight <= 48;
    };
    el.addEventListener("scroll", onScroll, { passive: true });
    const observer =
      typeof ResizeObserver === "undefined"
        ? null
        : new ResizeObserver(() => {
            if (stick.current) el.scrollTop = el.scrollHeight;
          });
    observer?.observe(content);
    return () => {
      el.removeEventListener("scroll", onScroll);
      observer?.disconnect();
    };
  }, [scrollRef, contentRef, key, shown]);
}
