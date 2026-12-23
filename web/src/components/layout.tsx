import { ChevronDown, ChevronRight } from "lucide-react";
import { type ComponentProps, type ReactNode, type Ref, useId } from "react";
import { cn } from "@/lib/utils";

/*
 * The edges of every screen. All content keeps the same distance from the left and the right edge of
 * its area: px-(--gutter), which is 16, 24 or 32 px. What follows a leading icon starts 24 px further
 * in. Screens put these parts together and set no side padding of their own.
 *
 * Widths belong to the content area, not to the window: narrow below @xl (576 px), wide from @4xl
 * (896 px). Frame and the issue panel are such areas (content-area in index.css). Inside a page with
 * a column of its own the gutter is used up and therefore 0.
 *
 * Height: neither the window nor main ever scrolls. main is a column. A screen puts its fixed parts
 * into it, such as Toolbar and ViewLine, and then one ScrollArea, which takes the rest of the height.
 * SplitPage and SettingsPage bring theirs along. At most one area scrolls where they would lie above
 * each other, and content has the gutter above and below it too.
 *
 * e2e/look.ts measures all of this on every screen. An element with data-edges sets the edges with
 * its padding.
 */

interface ScrollAreaProps {
  /** The box that scrolls, for a virtual list. */
  ref?: Ref<HTMLDivElement>;
  /** Of the content, for example its padding. */
  className?: string;
  /**
   * The area takes the focus, so that the keys for a page and an arrow scroll it. Give -1 where it
   * is full of links or buttons that take the focus themselves.
   */
  tabIndex?: number;
  /** Leaves room for the bar of selected issues above the end of a list. Narrow, it has two lines. */
  belowBar?: boolean;
  children?: ReactNode;
}

/**
 * The part of a screen, a column or a panel that scrolls. It takes the height that is left beside
 * its siblings in a column. A scroll bar never moves the content. Inside, 100cqw and 100cqh are the
 * size of the area.
 */
export function ScrollArea({ ref, className, tabIndex = 0, belowBar, children }: ScrollAreaProps) {
  return (
    <div className="flex min-h-0 min-w-0 flex-1 flex-col [container-type:size] print:block print:[container-type:normal]">
      {/* Relative, so that hidden texts scroll along. */}
      <div
        ref={ref}
        data-slot="scroll-area"
        tabIndex={tabIndex}
        className={cn(
          "relative flex min-h-0 flex-1 flex-col overflow-y-auto overflow-x-hidden overscroll-y-contain rounded-none focus-visible:ring-inset",
          belowBar && "scroll-pb-16 @max-3xl:scroll-pb-27",
        )}
      >
        {/* At least as high as the area, so that an empty state stands in its middle. */}
        <div
          className={cn(
            "beside-scrollbar flex shrink-0 grow flex-col",
            belowBar && "pb-16 @max-3xl:pb-27",
            className,
          )}
        >
          {children}
        </div>
      </div>
    </div>
  );
}

/** Buttons at the right end of a line. The last one meets the edge with what is seen of it. */
export function Actions({ className, ...props }: ComponentProps<"div">) {
  return (
    <div
      className={cn(
        "ml-auto flex shrink-0 items-center gap-1 *:last:pull-end print:hidden",
        className,
      )}
      {...props}
    />
  );
}

/** The bar below the header: on the left which items are shown, at the end how. */
export function Toolbar({ children, end }: { children?: ReactNode; end?: ReactNode }) {
  return (
    <div className="flex shrink-0 flex-wrap items-start gap-2 border-b px-(--gutter) py-2">
      {children}
      {end && <Actions>{end}</Actions>}
    </div>
  );
}

/** One line below the toolbar for what belongs to this view alone, such as its month. */
export function ViewLine({ children, end }: { children?: ReactNode; end?: ReactNode }) {
  return (
    <div className="flex min-h-9 shrink-0 flex-wrap items-center gap-x-3 border-b px-(--gutter) py-0.5">
      {children}
      {end && <Actions>{end}</Actions>}
    </div>
  );
}

interface GroupHeaderProps {
  title: ReactNode;
  icon?: ReactNode;
  /** Quiet facts behind the title, such as how many items there are. */
  facts?: ReactNode;
  actions?: ReactNode;
  /** With onToggle the title folds what is below it. */
  open?: boolean;
  onToggle?: () => void;
  className?: string;
}

/** The heading of a group in a list. Rows follow without a gap. */
export function GroupHeader({
  title,
  icon,
  facts,
  actions,
  open,
  onToggle,
  className,
}: GroupHeaderProps) {
  const Chevron = open ? ChevronDown : ChevronRight;
  const name = (
    <>
      {icon}
      <span className="truncate">{title}</span>
    </>
  );
  return (
    <div
      className={cn(
        "flex h-9 items-center gap-3 border-b bg-muted px-(--gutter)",
        // Its ground is that of a skeleton, which would not be seen on it.
        "[&_[data-slot=skeleton]]:bg-foreground/10",
        className,
      )}
    >
      <h2 className="flex h-full min-w-0 font-medium">
        {onToggle ? (
          <button
            type="button"
            aria-expanded={open}
            onClick={onToggle}
            className="flex min-w-0 items-center gap-2 rounded-sm outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset"
          >
            <Chevron aria-hidden="true" className="size-4 shrink-0 text-muted-foreground" />
            {name}
          </button>
        ) : (
          <span className="flex min-w-0 items-center gap-2">{name}</span>
        )}
      </h2>
      {facts && (
        <p className="flex shrink-0 gap-3 text-muted-foreground text-xs tabular-nums">{facts}</p>
      )}
      {actions && <Actions className="text-muted-foreground">{actions}</Actions>}
    </div>
  );
}

const row =
  "flex min-h-9 min-w-0 items-center gap-2 text-left outline-none hover:bg-muted/60 focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset active:bg-muted";

/** A line of a list over the whole width of the screen. Give the list divide-y or the row border-b. */
export const rowClass = `${row} w-full rounded-none px-(--gutter)`;

/** A line of a list inside a section. Its text stands on the edge, its fill 8 px outside. */
export const innerRowClass = `${row} -mx-2 w-[calc(100%+1rem)] rounded-md px-2 print:mx-0 print:w-full print:px-0`;

interface SectionProps {
  title: ReactNode;
  /** Quiet text next to the title, such as how many files there are. */
  detail?: ReactNode;
  description?: ReactNode;
  actions?: ReactNode;
  /** The rank of the heading. A part of a part is quieter, so that it does not look like the next. */
  level?: 2 | 3;
  children?: ReactNode;
}

/** A titled part of a page. The page keeps the parts 32 px apart, without lines between them. */
export function Section({
  title,
  detail,
  description,
  actions,
  level = 2,
  children,
}: SectionProps) {
  const id = useId();
  const Heading = level === 2 ? "h2" : "h3";
  return (
    <section
      aria-labelledby={id}
      className="grid min-w-0 grid-cols-1 gap-2 *:data-[slot=button]:justify-self-start"
    >
      <div>
        <div className="flex min-h-8 items-center gap-2">
          <Heading
            id={id}
            className={cn("min-w-0 truncate font-medium", level === 3 && "text-muted-foreground")}
          >
            {title}
          </Heading>
          {detail !== undefined && (
            <span className="shrink-0 text-muted-foreground text-xs tabular-nums">{detail}</span>
          )}
          {actions && <Actions>{actions}</Actions>}
        </div>
        {description && (
          <p className="max-w-prose text-muted-foreground empty:hidden">{description}</p>
        )}
      </div>
      {children}
    </section>
  );
}

/** A page to read or to fill in: one centered column whose parts share both edges. */
export function Column({ className, ...props }: ComponentProps<"div">) {
  return (
    <div
      data-edges=""
      className={cn(
        "mx-auto grid w-full max-w-[calc(48rem+2*var(--gutter))] grid-cols-1 content-start gap-8 p-(--gutter) *:[--gutter:0px] *:data-[slot=button]:justify-self-start",
        className,
      )}
      {...props}
    />
  );
}

interface SplitPageProps extends ComponentProps<"div"> {
  /** What stays above the facts where they have no column of their own, such as the title. */
  head?: ReactNode;
  /** Without it the text stands alone in the middle. */
  side?: ReactNode;
  /** The side only helps beside the text, such as its outline, and is left out below that. */
  sideWhenWide?: boolean;
  /**
   * The text may be wider than it is good to read, for its tables. Whatever in it does not take the
   * room says so with contain-inline-size.
   */
  grows?: boolean;
}

/**
 * Text with a column of facts beside it. Where there is no room for both, the facts stand between
 * the head and the text. It scrolls by itself, and the facts beside the text stay in place.
 *
 * --readable is the width of a text. A page that grows is as wide as what is in it, from there up to
 * all the room there is, and always in the middle. The side gives up some of its width before a table
 * has to scroll.
 */
export function SplitPage({ head, side, sideWhenWide, grows, children, ...props }: SplitPageProps) {
  return (
    <ScrollArea>
      <div
        data-grows={grows || undefined}
        data-split-page=""
        className={cn(
          "mx-auto grid grid-cols-1 gap-x-8 gap-y-6 p-(--gutter) [--page:calc(var(--readable)+2*var(--gutter))] [--readable:72ch] *:[--gutter:0px]",
          grows ? "w-fit min-w-[min(100%,var(--page))] max-w-full" : "w-full max-w-(--page)",
          side &&
            "@4xl:grid-rows-[auto_1fr] @4xl:[--page:calc(var(--readable)+20rem+2*var(--gutter))]",
          side &&
            (grows
              ? "@4xl:grid-cols-[1fr_minmax(11rem,18rem)]"
              : "@4xl:grid-cols-[minmax(0,1fr)_18rem]"),
        )}
        {...props}
      >
        {head && (
          <div data-edges="" className="grid grid-cols-1 content-start gap-3">
            {head}
          </div>
        )}
        {side && (
          <div
            className={cn(
              // As high as the area less the gutter above and below. Facts that do not fit scroll,
              // with 12 px around them for what reaches over their edges and for the scroll bar.
              "@4xl:sticky @4xl:top-5 @4xl:col-start-2 @4xl:row-span-2 @4xl:row-start-1 @4xl:-m-3 @4xl:max-h-[calc(100cqh-2.5rem)] @4xl:self-start @4xl:overflow-y-auto @4xl:overflow-x-hidden @4xl:overscroll-contain @4xl:p-3",
              sideWhenWide && "@max-4xl:hidden",
            )}
          >
            <div data-edges="" className={cn(!grows && "@4xl:w-72")}>
              {side}
            </div>
          </div>
        )}
        <div
          data-edges=""
          className={cn(
            "@4xl:col-start-1",
            // Never wider than the room beside the narrowest side: 2 gutters of 2rem, a gap and 11rem.
            grows
              ? side && "@4xl:max-w-[calc(100cqw-17rem)]"
              : "grid grid-cols-1 content-start gap-8",
          )}
        >
          {children}
        </div>
      </div>
    </ScrollArea>
  );
}
