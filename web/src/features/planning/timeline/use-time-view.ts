import {
  useCallback,
  useEffect,
  useEffectEvent,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { todayWidth } from "./layout";
import { openingDay, type Span, timeScale } from "./scale";

/** How long a smooth way to a place takes at most. */
const travelTime = 600;

export const smooth = (): ScrollBehavior =>
  window.matchMedia("(prefers-reduced-motion: reduce)").matches ? "auto" : "smooth";

interface Options {
  range: Span;
  today: number;
  dayWidth: number;
  weekStartsOn: number;
  onDayWidth: (width: number) => void;
  /** The width of the names, which lie over the days. */
  names: (box: number) => number;
}

/** Which days are in view. It keeps them in place while the zoom and the range change. */
export function useTimeView(options: Options) {
  const { range, today, dayWidth, weekStartsOn, onDayWidth, names } = options;
  const scroller = useRef<HTMLDivElement>(null);
  const [view, setView] = useState({ left: 0, box: 0 });
  const covered = names(view.box);
  const width = Math.max(0, view.box - covered);
  const wide = todayWidth(view.box);
  const scale = useMemo(
    () => timeScale(range, today, dayWidth, wide),
    [range, today, dayWidth, wide],
  );
  const { placeOf, dayAt } = scale;

  /** A day and its distance from the left end of the days, which both stay together. */
  const held = useRef<{ day: number; at: number } | null>(null);
  /** The day at the left end that a smooth way leads to, so that quick clicks add up. */
  const target = useRef<{ day: number; until: number } | null>(null);

  const place = useEffectEvent(() => {
    const box = scroller.current;
    if (!box) return;
    // How wide the days are depends on the box, so its size comes first.
    if (view.box === 0) return setView({ left: 0, box: box.clientWidth });
    held.current ??= { day: openingDay(scale, width, weekStartsOn), at: 0 };
    box.scrollLeft = placeOf(held.current.day) - held.current.at;
    setView((last) => ({ ...last, left: Math.round(box.scrollLeft) }));
  });

  // biome-ignore lint/correctness/useExhaustiveDependencies: a new scale moves all days
  useLayoutEffect(() => place(), [scale, view.box === 0]);

  const onScroll = useCallback(() => {
    const box = scroller.current;
    if (!box) return;
    const left = Math.round(box.scrollLeft);
    held.current = { day: dayAt(box.scrollLeft), at: 0 };
    setView((last) => (last.left === left ? last : { ...last, left }));
  }, [dayAt]);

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
    if (!box || next === dayWidth) return onDayWidth(next);
    const todayAt = placeOf(today + 0.5) - box.scrollLeft;
    const fixed = at ?? width / 2;
    // Without a point the present stays in view, and all of it, as when the timeline opens.
    held.current =
      at === undefined && todayAt >= 0 && todayAt <= width
        ? null
        : { day: dayAt(box.scrollLeft + fixed), at: fixed };
    target.current = null;
    onDayWidth(next);
  };

  /** Brings a day to a distance from the left end of the days. */
  const goTo = useCallback(
    (day: number, at = 0) => {
      const box = scroller.current;
      if (!box) return;
      const left = placeOf(day) - at;
      target.current = { day: dayAt(left), until: Date.now() + travelTime };
      box.scrollTo({ left, behavior: smooth() });
    },
    [placeOf, dayAt],
  );

  const first = dayAt(view.left);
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
    scale,
    onScroll,
    /** Pixels between the first day of the range and the left end. */
    left: view.left,
    /** Pixels for the days, for the names, and for both. */
    width,
    names: covered,
    box: view.box,
    /** The days in view, the first and the last one often cut. */
    days: [Math.floor(first), Math.ceil(dayAt(view.left + width))] as Span,
    leftDay,
    goTo,
    goToToday: () => goTo(openingDay(scale, width, weekStartsOn)),
    zoomTo,
  };
}
