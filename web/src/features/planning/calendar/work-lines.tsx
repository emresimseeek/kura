import { useSearch } from "@tanstack/react-router";
import { defaultRangeExtractor, useVirtualizer, type VirtualItem } from "@tanstack/react-virtual";
import {
  type KeyboardEvent,
  type ReactNode,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import type { Release, Sprint } from "@/api/types";
import { ScrollArea } from "@/components/layout";
import { useWidth } from "@/hooks/use-width";
import type { Work } from "../work";
import { DayLine, type EpicNames, sectionName } from "./day-line";
import { coarse, gridWidth, lineHeights, sideWidth } from "./layout";
import { issueLine, type Line, linesOf, type Section, stepFrom } from "./week-lines";
import { CreateRow, DoneRow, type RowContext, WorkRow } from "./work-row";

interface WorkLinesProps {
  sections: Section[];
  /** What people opened and closed themselves. */
  opened: ReadonlyMap<string, boolean>;
  /** What is open before that. */
  first: (section: Section) => boolean;
  onToggle: (id: string, open: boolean) => void;
  /** The day the keyboard is at, unless it is at another line. */
  cursor: string;
  line: string | null;
  /** The focus is on a line, or should go there. */
  onLine: (id: string, day: string | null) => void;
  /** The day the dragged issue would be due on, and the issue itself. */
  target: string | undefined;
  dragged: string | undefined;
  /** The names that stand on a day. */
  sprintsOf: (day: string) => Sprint[];
  releasesOf: (day: string) => Release[];
  epics: EpicNames;
  onCreate: ((day: string) => void) | undefined;
  /** True when the key changed dates. */
  onDates: (event: KeyboardEvent, work: Work, section: Section) => boolean;
  row: RowContext;
  above?: ReactNode;
  below?: ReactNode;
}

/**
 * Days as lines that open in place. Lines and issues are one virtual list, so a day with hundreds of
 * issues costs no more than what is in view.
 */
export function WorkLines(props: WorkLinesProps) {
  const { sections, opened, first, onToggle, cursor, line, onLine, target, dragged } = props;
  const { sprintsOf, releasesOf, epics, onCreate, onDates, row, above, below } = props;
  const { issue: openRef } = useSearch({ strict: false });
  // Its own width: a list beside the days takes from it.
  const scroller = useRef<HTMLDivElement>(null);
  const width = useWidth(scroller);
  const narrow = width < gridWidth;
  const wide = width >= sideWidth;
  const { today } = row;
  const create = onCreate !== undefined && (coarse || narrow);
  const lines = useMemo(
    () => linesOf(sections, opened, { first, today, create }),
    [sections, opened, first, today, create],
  );
  const at = new Map(lines.map(({ id }, index) => [id, index]));
  const stop = line !== null && at.has(line) ? line : cursor;
  const kept = [stop, ...(dragged ? [issueLine({ id: dragged })] : [])].flatMap(
    (id) => at.get(id) ?? [],
  );

  const list = useRef<HTMLDivElement>(null);
  // What stands above the days can change its height, such as a month with six weeks.
  const [margin, setMargin] = useState(0);
  useLayoutEffect(() => {
    setMargin(list.current?.offsetTop ?? 0);
  });
  const heights = lineHeights(narrow);
  const virtual = useVirtualizer({
    count: lines.length,
    getScrollElement: () => scroller.current,
    estimateSize: (index) => (lines[index]?.kind === "head" ? heights.day : heights.row),
    getItemKey: (index) => lines[index]?.id ?? index,
    scrollMargin: margin,
    overscan: 12,
    // The line with the focus and a dragged one stay, however far away they are.
    rangeExtractor: (range) =>
      [...new Set([...defaultRangeExtractor(range), ...kept])].sort((a, b) => a - b),
  });

  // The focus goes to a line as soon as it is there, which can be after the week has turned.
  const wanted = useRef<string | null>(null);
  useEffect(() => {
    const id = wanted.current;
    if (id === null) return;
    const element = list.current?.querySelector<HTMLElement>(`[data-line="${CSS.escape(id)}"]`);
    if (!element) return;
    wanted.current = null;
    element.focus({ preventScroll: true });
    element.scrollIntoView({ block: "nearest" });
  });
  const goTo = (id: string, day: string | null) => {
    wanted.current = id;
    onLine(id, day);
  };

  const onKeyDown = (event: KeyboardEvent) => {
    const id = (event.target as Element).closest("[data-line]")?.getAttribute("data-line");
    const from = id ? lines[at.get(id) ?? -1] : undefined;
    if (!from) return;
    if (from.kind === "issue" && onDates(event, from.work, from.section)) {
      event.preventDefault();
      return;
    }
    if (event.shiftKey || event.metaKey || event.ctrlKey || event.altKey) return;
    const step = stepFrom(lines, from.id, event.key);
    if (!step) return;
    event.preventDefault();
    if ("set" in step) onToggle(step.set, step.open);
    else if ("day" in step) goTo(step.day, step.day);
    else goTo(step.to, lines[at.get(step.to) ?? -1]?.section.day ?? null);
  };

  const items = new Map<Section, VirtualItem[]>();
  for (const item of virtual.getVirtualItems()) {
    const section = lines[item.index]?.section;
    if (section) items.set(section, [...(items.get(section) ?? []), item]);
  }
  const place = ({ start, size }: VirtualItem) => ({
    height: size,
    transform: `translateY(${start - margin}px)`,
  });
  const draw = (own: Line) => {
    const { id, section } = own;
    switch (own.kind) {
      case "head":
        return (
          <DayLine
            section={section}
            open={own.open}
            finished={own.finished}
            stop={id === stop}
            today={today}
            narrow={narrow}
            target={section.day !== null && section.day === target}
            epics={epics}
            sprints={section.day ? sprintsOf(section.day) : []}
            releases={section.day ? releasesOf(section.day) : []}
            onToggle={onToggle}
            onCreate={onCreate}
          />
        );
      case "issue":
        return (
          <WorkRow
            work={own.work}
            section={section}
            stop={id === stop}
            current={openRef === own.work.issue.key || openRef === own.work.issue.id}
            narrow={narrow}
            wide={wide}
            context={row}
          />
        );
      case "done":
        return (
          <DoneRow
            id={id}
            section={section}
            open={own.open}
            stop={id === stop}
            narrow={narrow}
            epics={epics}
            onToggle={onToggle}
          />
        );
      case "create":
        return (
          <CreateRow
            id={id}
            stop={id === stop}
            onCreate={() => section.day && onCreate?.(section.day)}
          />
        );
    }
  };
  return (
    <ScrollArea ref={scroller} tabIndex={-1} className="pb-(--gutter)">
      {above}
      {/* biome-ignore lint/a11y/noStaticElementInteractions: the keys belong to the buttons in it */}
      <div
        ref={list}
        className="relative shrink-0"
        style={{ height: virtual.getTotalSize() }}
        onKeyDown={onKeyDown}
        onFocus={({ target }) => {
          const id = target.closest("[data-line]")?.getAttribute("data-line");
          const focused = id ? lines[at.get(id) ?? -1] : undefined;
          if (focused) onLine(focused.id, focused.section.day);
        }}
      >
        {[...items].map(([section, own]) => {
          const head = at.get(section.id) ?? 0;
          const rows = own.filter(({ index }) => index !== head);
          const count = lines.filter((other) => other.section === section).length - 1;
          return (
            <section key={section.id} aria-label={sectionName(section)}>
              {own
                .filter(({ index }) => index === head)
                .map((item) => (
                  <div key={item.key} className="absolute inset-x-0 top-0" style={place(item)}>
                    {draw(lines[item.index] as Line)}
                  </div>
                ))}
              {rows.length > 0 && (
                <ul aria-label={sectionName(section)}>
                  {rows.map((item) => (
                    <li
                      key={item.key}
                      aria-setsize={count}
                      aria-posinset={item.index - head}
                      className="absolute inset-x-0 top-0"
                      style={place(item)}
                    >
                      {draw(lines[item.index] as Line)}
                    </li>
                  ))}
                </ul>
              )}
            </section>
          );
        })}
      </div>
      {below}
    </ScrollArea>
  );
}
