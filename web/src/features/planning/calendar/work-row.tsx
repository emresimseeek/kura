import { useDraggable } from "@dnd-kit/core";
import { CalendarCog, ChevronDown, ChevronRight, Plus } from "lucide-react";
import type { ReactNode, RefObject } from "react";
import type { Issue, Person, Status } from "@/api/types";
import { IconButton } from "@/components/icon-button";
import { PersonName } from "@/components/person-name";
import { UserAvatar } from "@/components/user-avatar";
import { BlockedMark, openIssue } from "@/features/issues";
import { t } from "@/i18n";
import { formatDay } from "@/lib/format";
import { cn } from "@/lib/utils";
import type { Work } from "../work";
import { countText, WorkMark, WorkTime } from "../work-parts";
import { type EpicNames, epicText } from "./day-line";
import { type DragData, focusName, rangeText } from "./entry";
import { issueLineClass, plainLineClass } from "./layout";
import type { Section } from "./week-lines";

const button =
  "w-full rounded-none text-left outline-none hover:bg-muted/60 focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset";
const cut = "min-w-0 truncate";

export interface RowContext {
  writable: boolean;
  today: string;
  status: (issue: Issue) => Status | undefined;
  user: (id: string | null) => Person | undefined;
  /** The clock time of something, where the person is. */
  clock: (timestamp: number) => string;
  /** The ID of the text that explains the keys of an issue. */
  keysId: string;
  /** The issue that takes the focus when it appears, see focusName. */
  focus: RefObject<string | null>;
  onEdit: (issue: Issue) => void;
}

/** One issue below its day. Without write access and when it is finished it stays where it is. */
export function WorkRow({
  work,
  section,
  stop,
  current,
  narrow,
  wide,
  context,
}: {
  work: Work;
  section: Section;
  /** The one line that Tab reaches. */
  stop: boolean;
  /** It is the one that is open beside the calendar. */
  current: boolean;
  narrow: boolean;
  /** There is room for names. */
  wide: boolean;
  context: RowContext;
}) {
  const { issue, group } = work;
  const { focus } = context;
  const status = context.status(issue);
  const person = context.user(issue.assignee_id);
  const finished = group === "done";
  const movable = context.writable && !finished;
  const dragId = `${issue.id}:line`;
  const { setNodeRef, listeners, isDragging } = useDraggable({
    id: dragId,
    data: { issue, mode: "move", loose: true } satisfies DragData,
    disabled: !movable,
  });
  return (
    <div className="group/issue relative h-full">
      <button
        type="button"
        ref={(element) => {
          setNodeRef(element);
          if (element && focus.current === focusName(issue)) {
            focus.current = null;
            element.focus();
          }
        }}
        {...listeners}
        data-drag-id={dragId}
        data-start={issue.start_date ?? ""}
        data-due={issue.due_date ?? ""}
        data-line={`issue:${issue.id}`}
        data-stop={stop || undefined}
        tabIndex={stop ? 0 : -1}
        aria-describedby={movable ? context.keysId : undefined}
        title={`${issue.key} ${issue.title}`}
        onClick={() => openIssue(issue.key)}
        className={cn(
          button,
          issueLineClass,
          finished && "text-muted-foreground",
          current && "bg-muted hover:bg-muted",
          movable && "touch-manipulation active:cursor-grabbing",
          isDragging && "opacity-40",
        )}
      >
        <span className="@max-xl:hidden" />
        <WorkMark work={work} status={status} />
        <span
          className={cn(cut, "pr-2 text-muted-foreground text-xs tabular-nums @max-xl:sr-only")}
        >
          {issue.key}
        </span>
        {/* What does not fit behind the title falls into a second line, which is cut off. */}
        <span className="flex h-5 min-w-0 flex-1 flex-wrap items-center gap-x-3 overflow-hidden @xl:pr-4">
          <span className="max-w-full truncate leading-5">{issue.title}</span>
          {!narrow && <Behind work={work} today={context.today} />}
        </span>
        <span className="flex min-w-0 items-center gap-2 @max-xl:order-last">
          {person && (
            <>
              <UserAvatar user={person} size="sm" decorative={wide} />
              {wide && <PersonName user={person} className="text-muted-foreground text-xs" />}
            </>
          )}
        </span>
        <span
          className={cn(
            cut,
            "text-right text-muted-foreground text-xs tabular-nums @max-xl:shrink-0",
            section.id === "earlier" && "text-destructive",
            group === "waiting" && issue.waits_for_you && !narrow && "text-foreground",
            movable &&
              !narrow &&
              "pointer-fine:group-focus-within/issue:opacity-0 pointer-fine:group-hover/issue:opacity-0",
          )}
        >
          <TimeOf work={work} section={section} narrow={narrow} wide={wide} context={context} />
        </span>
      </button>
      {movable && !narrow && (
        // Takes the place of the time.
        <span className="absolute inset-y-0 right-(--gutter) flex items-center opacity-0 focus-within:opacity-100 group-focus-within/issue:opacity-100 group-hover/issue:opacity-100 pointer-coarse:hidden">
          <IconButton
            label={t("planning.dates.title", { key: issue.key })}
            edge="end"
            tabIndex={stop ? 0 : -1}
            className="text-muted-foreground"
            onClick={() => context.onEdit(issue)}
          >
            <CalendarCog aria-hidden="true" />
          </IconButton>
        </span>
      )}
    </div>
  );
}

/** What stands behind a title: why it cannot go on, when it is due, and what its agent does. */
function Behind({ work, today }: { work: Work; today: string }) {
  const { issue, group, span, long, overdue } = work;
  const goesOn = group === "waiting" || group === "running";
  const due = goesOn && !long && issue.due_date !== today ? issue.due_date : null;
  const line = group === "running" ? issue.run_line : "";
  return (
    <>
      <BlockedMark issue={issue} />
      {due && (
        <span
          className={cn(
            "shrink-0 text-xs tabular-nums",
            overdue ? "text-destructive" : "text-muted-foreground",
          )}
        >
          {t("planning.calendar.due", { date: formatDay(due) })}
        </span>
      )}
      {group === "planned" && span && span[0] !== span[1] && !long && (
        <span className="shrink-0 text-muted-foreground text-xs tabular-nums">
          {rangeText(span[0], span[1])}
        </span>
      )}
      {line && (
        <span className="min-w-24 flex-1 truncate text-muted-foreground leading-5">{line}</span>
      )}
    </>
  );
}

function TimeOf({
  work,
  section,
  narrow,
  wide,
  context,
}: {
  work: Work;
  section: Section;
  narrow: boolean;
  wide: boolean;
  context: RowContext;
}): ReactNode {
  const { issue, group, span } = work;
  if (group === "done") return issue.resolved_at !== null && context.clock(issue.resolved_at);
  if (section.id === "long") return span && rangeText(span[0], span[1]);
  if (section.id === "earlier") return issue.due_date && formatDay(issue.due_date);
  return <WorkTime work={work} status={context.status(issue)} short={!wide} bare={narrow} />;
}

/** All finished issues of a day in one line, which opens like the day itself. */
export function DoneRow({
  id,
  section,
  open,
  stop,
  narrow,
  epics,
  onToggle,
}: {
  id: string;
  section: Section;
  open: boolean;
  stop: boolean;
  narrow: boolean;
  epics: EpicNames;
  onToggle: (id: string, open: boolean) => void;
}) {
  const Chevron = open ? ChevronDown : ChevronRight;
  return (
    <button
      type="button"
      data-line={id}
      data-stop={stop || undefined}
      tabIndex={stop ? 0 : -1}
      aria-expanded={open}
      onClick={() => onToggle(id, !open)}
      className={cn(button, plainLineClass)}
    >
      <Chevron aria-hidden="true" className="size-4 shrink-0" />
      <span className="min-w-18 shrink-0 whitespace-nowrap tabular-nums">
        {countText("done", section.done)}
      </span>
      {!narrow && <span className={cn(cut, "text-xs")}>{epicText(section.done, epics)}</span>}
    </button>
  );
}

/** The last line of an open day, where there is no pointer to rest on the day. */
export function CreateRow({
  id,
  stop,
  onCreate,
}: {
  id: string;
  stop: boolean;
  onCreate: () => void;
}) {
  return (
    <button
      type="button"
      data-line={id}
      data-stop={stop || undefined}
      tabIndex={stop ? 0 : -1}
      onClick={onCreate}
      className={cn(button, plainLineClass)}
    >
      <Plus aria-hidden="true" className="size-4 shrink-0" />
      <span className={cut}>{t("planning.calendar.create")}</span>
    </button>
  );
}
