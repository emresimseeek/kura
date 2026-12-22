import { useCallback, useEffect, useEffectEvent, useLayoutEffect, useRef, useState } from "react";
import type { Span } from "./scale";

/** The part of the days right of the names that lies before today when the view opens. */
const before = 0.25;
/** How long a smooth way to a place takes at most. */
const travelTime = 600;

export const smooth = (): ScrollBehavior =>
  window.matchMedia("(prefers-reduced-motion: reduce)").matches ? "auto" : "smooth";

interface Options {
  range: Span;
  today: number;
  dayWidth: number;
  onDayWidth: (width: number) => void;
  /** The width of the names, which lie over the days. */
  names: (box: number) => number;
}

/** Which days are in view. It keeps them in place while the zoom and the range change. */
export function useTimeView({ range, today, dayWidth, onDayWidth, names }: Options) {
  const scroller = useRef<HTMLDivElement>(null);
  const [view, setView] = useState({ left: 0, box: 0 });
  const [from] = range;
  const covered = names(view.box);
  const width = Math.max(0, view.box - covered);

  /** A day and its distance from the left end of the days, which both stay together. */
  const held = useRef<{ day: number; at: number } | null>(null);
  /** The day at the left end that a smooth way leads to, so that quick clicks add up. */
  const target = useRef<{ day: number; until: number } | null>(null);

  const place = useEffectEvent(() => {
    const box = scroller.current;
    if (!box) return;
    const room = Math.max(0, box.clientWidth - names(box.clientWidth));
    held.current ??= { day: today, at: Math.round(room * before) };
    box.scrollLeft = (held.current.day - from) * dayWidth - held.current.at;
    setView({ left: box.scrollLeft, box: box.clientWidth });
  });

  // biome-ignore lint/correctness/useExhaustiveDependencies: each of the two moves all days
  useLayoutEffect(() => place(), [dayWidth, from]);

  const onScroll = useCallback(() => {
    const box = scroller.current;
    if (!box) return;
    const left = Math.round(box.scrollLeft);
    held.current = { day: from + box.scrollLeft / dayWidth, at: 0 };
    setView((last) => (last.left === left ? last : { ...last, left }));
  }, [from, dayWidth]);

  useEffect(() => {
    const box = scroller.current;
    if (!box) return;
    const observer = new ResizeObserver(() =>
      setView((last) => (last.box === box.clientWidth ? last : { ...last, box: box.clientWidth })),
    );
    observer.observe(box);
    return () => observer.disconnect();
  }, []);

  /** Changes the zoom around a point, given from the left end of the days. */
  const zoomTo = (next: number, at?: number) => {
    const box = scroller.current;
    if (!box) return onDayWidth(next);
    const todayAt = (today + 0.5 - from) * dayWidth - box.scrollLeft;
    const fixed = at ?? (todayAt >= 0 && todayAt <= width ? todayAt : width / 2);
    held.current = { day: from + (box.scrollLeft + fixed) / dayWidth, at: fixed };
    target.current = null;
    onDayWidth(next);
  };

  /** Brings a day to a distance from the left end of the days. */
  const goTo = useCallback(
    (day: number, at = 0) => {
      const box = scroller.current;
      if (!box) return;
      target.current = { day: day - at / dayWidth, until: Date.now() + travelTime };
      box.scrollTo({ left: (day - from) * dayWidth - at, behavior: smooth() });
    },
    [from, dayWidth],
  );

  const first = from + view.left / dayWidth;
  /** The day at the left end, or the one it will be in a moment. */
  const leftDay = () =>
    target.current && Date.now() < target.current.until ? target.current.day : first;

  // Ctrl and the wheel, which is also what a trackpad sends for two fingers. Two fingers on a
  // screen do the same. The browser would enlarge the whole page.
  const zoomBy = useEffectEvent((factor: number, clientX: number) => {
    const box = scroller.current;
    if (box) zoomTo(dayWidth * factor, clientX - box.getBoundingClientRect().left - covered);
  });
  useEffect(() => {
    const box = scroller.current;
    if (!box) return;
    let apart = 0;
    const onWheel = (event: WheelEvent) => {
      if (!event.ctrlKey && !event.metaKey) return;
      event.preventDefault();
      // A wheel sends 100 and more at once, a trackpad a few in each step.
      const by = Math.max(-40, Math.min(40, event.deltaY));
      zoomBy(Math.exp(-by * 0.01), event.clientX);
    };
    const onTouch = (event: TouchEvent) => {
      const [one, two] = event.touches;
      if (!one || !two) {
        apart = 0;
        return;
      }
      if (event.cancelable) event.preventDefault();
      const now = Math.hypot(one.clientX - two.clientX, one.clientY - two.clientY);
      if (apart > 0) zoomBy(now / apart, (one.clientX + two.clientX) / 2);
      apart = now;
    };
    const touches = ["touchstart", "touchmove", "touchend", "touchcancel"] as const;
    box.addEventListener("wheel", onWheel, { passive: false });
    for (const name of touches) box.addEventListener(name, onTouch, { passive: false });
    return () => {
      box.removeEventListener("wheel", onWheel);
      for (const name of touches) box.removeEventListener(name, onTouch);
    };
  }, []);

  return {
    scroller,
    onScroll,
    /** Pixels between the first day of the range and the left end. */
    left: view.left,
    /** Pixels for the days, for the names, and for both. */
    width,
    names: covered,
    box: view.box,
    /** The days in view, the first and the last one often cut. */
    days: [Math.floor(first), Math.ceil(first + width / dayWidth)] as Span,
    leftDay,
    goTo,
    goToToday: () => goTo(today, width * before),
    zoomTo,
  };
}
