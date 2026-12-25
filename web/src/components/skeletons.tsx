import { ChevronDownIcon } from "lucide-react";
import { type ComponentProps, type ReactNode, useEffect, useState } from "react";
import { selectTriggerClass } from "@/components/ui/select-class";
import { Skeleton } from "@/components/ui/skeleton";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";

/*
 * While a screen loads it already looks like itself: what is known stands in its place, such as the
 * title, the tools and the headings of columns, and only what is not known yet is grey.
 *
 * Every screen has two of these, in the skeletons.tsx of its feature:
 *
 * - NameSkeleton is the part that waits for data. The screen shows it while its query is pending.
 * - NameScreenSkeleton is the whole screen: its TopBar, its tools and the part. src/router.tsx hands
 *   it to screen(), which does not work without one. It shows while the code of the screen, the
 *   workspace or the project load, so all the way through nothing changes its form.
 *
 * They are built from the parts of the real screen (Toolbar, GroupHeader, ScrollArea, SplitPage) and
 * share its classes and heights, so that nothing moves when the data is there. They belong to the
 * first file that the browser loads: import no pickers, menus or dialogs into them.
 *
 * Skeleton is a grey box, Line a line of text, Blank something known that only some people get, and
 * Loading holds what is grey: it says that something loads, and keeps out of sight for a moment.
 */

export const range = (count: number) => Array.from({ length: count }, (_, index) => index);

/** Texts of different lengths, the same ones each time. */
export const widthOf = (index: number, least = 30, most = 65) =>
  `${least + ((index * 17) % (most - least))}%`;

/** Nobody sees that something loads when it takes no longer than this, in milliseconds. */
const patience = 200;
/** One round of animate-pulse. */
const pulse = 2_000;

// A skeleton often takes the place of another one, for example when the project is known but not its
// issues. It goes on where that one was, so that nothing vanishes and comes again.
let standing = 0;
let since = 0;
let left = Number.NEGATIVE_INFINITY;

function startLoading() {
  const now = performance.now();
  if (standing === 0 && now - left > 100) since = now;
  return {
    animationDelay: `${Math.round(patience - (now - since))}ms`,
    "--pulse": `${-Math.round(now % pulse)}ms`,
  };
}

/** Grey parts without a word for screen readers. For what stands beside a Loading. */
export function Waiting({ className, style, ...props }: ComponentProps<"div">) {
  const [timing] = useState(startLoading);
  useEffect(() => {
    standing += 1;
    return () => {
      standing -= 1;
      left = performance.now();
    };
  }, []);
  return (
    <div
      // The duration is meant for coming in. Alone it would also let every change of size take time.
      className={cn(
        "fade-in animate-in fill-mode-both transition-none duration-(--motion-menu) ease-(--motion-ease)",
        className,
      )}
      style={{ ...timing, ...style }}
      {...props}
    />
  );
}

/** Holds grey parts and says that something loads. */
export function Loading(props: ComponentProps<"div">) {
  return <Waiting role="status" aria-label={t("common.loading")} {...props} />;
}

/** A line of text as high as the text it stands for: 20 px, or 16 px for the small one. */
export function Line({
  width,
  small,
  className,
}: {
  width: number | string;
  small?: boolean;
  className?: string;
}) {
  return (
    <span className={cn("flex min-w-0 items-center", small ? "h-4" : "h-5", className)}>
      <Skeleton className={small ? "h-2.5" : "h-3"} style={{ width }} />
    </span>
  );
}

/** Two lines, a name and what is said about it. */
export function TwoLines({ index = 0, className }: { index?: number; className?: string }) {
  return (
    <span className={cn("block min-w-0 flex-1", className)}>
      <Line width={widthOf(index)} />
      <Line small width={widthOf(index + 1, 15, 40)} />
    </span>
  );
}

/** Something whose size is known but not whether it will be there, such as a button for some. */
export function Blank({ children, className }: { children: ReactNode; className?: string }) {
  return (
    <Waiting aria-hidden="true" inert className={cn("relative inline-flex shrink-0", className)}>
      <span className="invisible contents">{children}</span>
      <Skeleton className="absolute inset-0 rounded-lg" />
    </Waiting>
  );
}

/** A button or the like that only some people get. Undefined while it is not known who does. */
export function Allowed({ when, children }: { when: boolean | undefined; children: ReactNode }) {
  if (when === undefined) return <Blank>{children}</Blank>;
  return when ? children : null;
}

/** A Choice that is only drawn. Without children nobody knows yet what is chosen. */
export function ChoiceSkeleton({
  className,
  children = <Line width={88} />,
}: {
  className?: string;
  children?: ReactNode;
}) {
  return (
    <span data-size="default" className={cn(selectTriggerClass, "min-w-0 max-w-full", className)}>
      <span className="truncate">{children}</span>
      <ChevronDownIcon aria-hidden="true" className="size-4 text-muted-foreground" />
    </span>
  );
}

/** Rows over the whole width. In a column or a dialog they end where its other content ends. */
export function ListSkeleton({ rows = 8, className }: { rows?: number; className?: string }) {
  return (
    <Loading className={cn("divide-y", className)}>
      {range(rows).map((row) => (
        <div key={row} className="flex h-9 items-center gap-2 px-(--gutter)">
          <Skeleton className="size-4 rounded-full" />
          <Skeleton className="h-3" style={{ width: widthOf(row) }} />
          <Skeleton className="ml-auto h-3 w-16" />
        </div>
      ))}
    </Loading>
  );
}

export function FormSkeleton({ fields = 4 }: { fields?: number }) {
  return (
    <Loading className="flex flex-col gap-4">
      {range(fields).map((field) => (
        <div key={field} className="flex flex-col gap-2">
          <Line width={96} className="h-3.5" />
          <Skeleton className="h-8 w-full rounded-lg" />
        </div>
      ))}
    </Loading>
  );
}

/** The lines of a text. */
export function TextSkeleton({ lines = 6, className }: { lines?: number; className?: string }) {
  return (
    <Loading className={cn("grid gap-1", className)}>
      {range(lines).map((line) => (
        <Line key={line} width={widthOf(line, 70, 100)} />
      ))}
    </Loading>
  );
}

/** Rows of two lines behind a picture, with a time at their end. rowClass is that of the real ones. */
export function EntryRowsSkeleton({
  rows = 8,
  picture = "size-5",
  rowClass,
  inner,
}: {
  rows?: number;
  picture?: string | null;
  rowClass: string;
  /** Before the picture, such as the dot of what is unread. */
  inner?: ReactNode;
}) {
  return (
    <Loading className="divide-y border-b">
      {range(rows).map((row) => (
        <div key={row} className={cn(rowClass, "py-2")}>
          {inner}
          {picture && <Skeleton className={cn("shrink-0 rounded-full", picture)} />}
          <TwoLines index={row} />
          <Line small width={48} className="shrink-0" />
        </div>
      ))}
    </Loading>
  );
}

/** The first comments below an issue or a page. */
export function CommentsSkeleton() {
  return (
    <Loading className="grid grid-cols-1 gap-6">
      {range(2).map((comment) => (
        <div key={comment} className="grid grid-cols-1 gap-1">
          <div className="flex min-h-6 items-center gap-2">
            <Skeleton className="size-5 rounded-full" />
            <Line width={120} />
          </div>
          <Line width={widthOf(comment, 50, 80)} className="pl-7" />
        </div>
      ))}
    </Loading>
  );
}
