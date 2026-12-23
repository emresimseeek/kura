import {
  type ComponentProps,
  type KeyboardEvent,
  memo,
  useEffect,
  useEffectEvent,
  useMemo,
  useState,
} from "react";
import type { Issue, Status } from "@/api/types";
import { formatNumber } from "@/lib/format";
import { cn } from "@/lib/utils";
import type { Work } from "../work";
import { countText, WorkPopover, workTint } from "../work-parts";
import { barInset } from "./layout";
import { type Cell, cellsOf } from "./rows";
import { type Period, placeAt, placeText, type Span, type TimeScale } from "./scale";

type Kind = "done" | "planned";

interface NumbersProps {
  works: Work[];
  /** The epic they are below. */
  title: string;
  scale: TimeScale;
  weekStartsOn: number;
  /** The days whose numbers are drawn: those in view and some more. */
  near: Span;
  status: (issue: Issue) => Status | undefined;
  /** Without write access there is neither. */
  onEdit?: (issue: Issue) => void;
  onKeyDown?: (event: KeyboardEvent, issue: Issue) => void;
}

/** The work in one list, as it was when the list was opened. */
interface Opened {
  id: string;
  issues: string[];
}

/** How many issues were finished and are planned, for each day, week or month. */
export const Numbers = memo(function Numbers({
  works,
  title,
  scale,
  weekStartsOn,
  near,
  status,
  onEdit,
  onKeyDown,
}: NumbersProps) {
  const { zoom, today } = scale;
  const cells = useMemo(() => cellsOf(works, zoom, weekStartsOn), [works, zoom, weekStartsOn]);
  const [opened, setOpened] = useState<Opened | null>(null);
  const now = placeAt(zoom, today, weekStartsOn).start;

  const numbers = cells
    .filter(({ start, end }) => end > near[0] && start <= near[1])
    .flatMap((cell) =>
      (["done", "planned"] as const).map((kind) => ({
        cell,
        kind,
        id: `${kind}-${cell.start}`,
        own: cell[kind],
      })),
    );
  // A list does not lose an issue under the hand that moves its dates.
  if (opened && !numbers.some(({ id }) => id === opened.id)) {
    const [kind, start] = opened.id.split("-") as [Kind, string];
    const place = placeAt(zoom, Number(start), weekStartsOn);
    numbers.push({ cell: { ...place, done: [], planned: [] }, kind, id: opened.id, own: [] });
  }
  const shown = numbers
    .map((number) => ({
      ...number,
      own: opened?.id === number.id ? withOpened(opened.issues, number.own, works) : number.own,
    }))
    .filter(({ own }) => own.length > 0);

  // Tab stops at one of them, and the arrows go to the others.
  const distance = ({ cell }: { cell: Cell }) => Math.abs(cell.start - now);
  const stop = shown.reduce<(typeof shown)[number] | undefined>(
    (best, one) => (best && distance(best) <= distance(one) ? best : one),
    undefined,
  );

  return shown.map(({ cell, kind, id, own }) => {
    const place = placeText(cell, zoom, today);
    return (
      <WorkPopover
        key={id}
        title={`${place}, ${title}`}
        works={own}
        status={status}
        onEdit={onEdit}
        onKeyDown={onKeyDown}
      >
        <NumberButton
          count={own.length}
          kind={kind}
          {...halfOf(scale, cell, cell.start === now ? kind : null)}
          data-part={id}
          tabIndex={id === stop?.id ? 0 : -1}
          aria-label={`${countText(kind, own)}, ${place}, ${title}`}
          onToggle={(open) =>
            setOpened((last) => {
              if (open) return { id, issues: own.map(({ issue }) => issue.id) };
              return last?.id === id ? null : last;
            })
          }
        />
      </WorkPopover>
    );
  });
});

function withOpened(issues: string[], own: Work[], works: Work[]): Work[] {
  const all = new Map(works.map((work) => [work.issue.id, work]));
  const before = issues.flatMap((id) => all.get(id) ?? []);
  return [...before, ...own.filter(({ issue }) => !issues.includes(issue.id))];
}

/** The present has both numbers side by side, and each keeps its half when it is alone. */
function halfOf({ placeOf }: TimeScale, { start, end }: Period, half: Kind | null) {
  const left = placeOf(start);
  const right = placeOf(end);
  const middle = Math.round((left + right) / 2);
  return {
    left: half === "planned" ? middle + 1 : left + 3,
    right: half === "done" ? middle - 1 : right - 2,
  };
}

function NumberButton({
  count,
  kind,
  left,
  right,
  onToggle,
  ...props
}: Omit<ComponentProps<"button">, "onToggle"> & {
  count: number;
  kind: Kind;
  left: number;
  right: number;
  /** Its list was opened or closed. */
  onToggle: (open: boolean) => void;
}) {
  // The popover says it to its button.
  const open = props["aria-expanded"] === true;
  const toggled = useEffectEvent(onToggle);
  useEffect(() => toggled(open), [open]);
  return (
    <button
      {...props}
      type="button"
      className={cn(
        "absolute z-[2] flex scroll-ml-[calc(var(--names)+1rem)] items-center justify-center rounded text-xs tabular-nums outline-none focus-visible:ring-2 focus-visible:ring-ring",
        "bg-[color-mix(in_oklab,var(--tint)_var(--share),var(--background))] hover:bg-[color-mix(in_oklab,var(--tint)_calc(var(--share)+8%),var(--background))] aria-expanded:bg-[color-mix(in_oklab,var(--tint)_calc(var(--share)+8%),var(--background))]",
        kind === "planned" && "[--share:16%] dark:[--share:30%]",
      )}
      style={
        {
          left,
          width: right - left,
          top: barInset,
          bottom: barInset,
          ...workTint(kind),
          // Much finished work is worth seeing, much planned work is only a plan.
          ...(kind === "done" && { "--share": `${Math.min(14 + 3 * count, 40)}%` }),
        } as ComponentProps<"button">["style"]
      }
    >
      {formatNumber(count)}
    </button>
  );
}
