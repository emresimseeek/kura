import { ChevronDown, ChevronRight, Undo2, X } from "lucide-react";
import { type ReactNode, useMemo } from "react";
import type { Issue } from "@/api/types";
import { IconButton } from "@/components/icon-button";
import { StatusIcon } from "@/components/issue-icons";
import { Button } from "@/components/ui/button";
import { UserAvatar } from "@/components/user-avatar";
import { BlockedMark, DueMark, PanelLink, useLookup } from "@/features/issues";
import { useProject } from "@/features/shell";
import { t } from "@/i18n";
import { formatNumber } from "@/lib/format";
import { cn } from "@/lib/utils";
import { useKeptState } from "./kept";
import { BlockHead, issueRowClass, touchable } from "./release-parts";
import { issueLink, useFocusNext } from "./use-focus-next";

/**
 * When the button at the end of a row shows: with the pointer on the row, there and always on touch,
 * or always. Where it always shows it has a column of its own, after the marks. On the list of
 * releases touch has none, because the page of the release has it.
 */
const shows = {
  pointer: "opacity-0 focus-visible:opacity-100 group-hover/row:opacity-100 pointer-coarse:hidden",
  touch:
    "opacity-0 focus-visible:opacity-100 group-hover/row:opacity-100 pointer-coarse:order-1 pointer-coarse:opacity-100",
  always: "order-1",
};

interface IssueGroupProps {
  /** Under which it is remembered whether it is open. */
  name: string;
  title: string;
  /** The title has the number already. */
  counted?: boolean;
  issues: Issue[];
  /** Of more issues only the first are drawn, until the rest is wanted. */
  first?: number;
  /** Closed at first. */
  folded?: boolean;
  actions?: ReactNode;
  /** Stands there instead of issues. */
  empty?: string;
  /** Takes an issue out, or in again when it is among those left out. */
  onRemove?: (id: string) => void;
  removal?: keyof typeof shows;
  /** They keep their rows, so that they can come back. */
  leftOut?: ReadonlySet<string>;
}

/** Issues below a heading that folds them. */
export function IssueGroup({
  name,
  title,
  counted = false,
  issues,
  first = 50,
  folded = false,
  actions,
  empty,
  onRemove,
  removal = "touch",
  leftOut,
}: IssueGroupProps) {
  const project = useProject();
  const projects = useMemo(() => [project], [project]);
  const lookup = useLookup(project.workspace_id, projects);
  const [open, setOpen] = useKeptState(`${name}.open`, !folded);
  const [all, setAll] = useKeptState(`${name}.all`, false);
  const focusNext = useFocusNext();
  const Chevron = open ? ChevronDown : ChevronRight;
  // One or two more are no reason to ask.
  const cut = !all && issues.length > first + 2;
  const showAll = () => {
    setAll(true);
    const next = issues[first];
    if (next) focusNext(issueLink(next.id));
  };
  return (
    <section>
      <BlockHead
        title={
          <button
            type="button"
            data-issue-group=""
            aria-expanded={open}
            onClick={() => setOpen(!open)}
            className="flex min-h-8 min-w-0 items-center rounded-sm text-left outline-none focus-visible:ring-2 focus-visible:ring-ring pointer-coarse:min-h-11"
          >
            {/* What is seen of it stands on the edge, and the title where the keys below it do. */}
            <Chevron
              aria-hidden="true"
              className={cn(
                "size-4 shrink-0 text-muted-foreground",
                open ? "-ml-1 mr-3" : "-ml-1.5 mr-3.5",
              )}
            />
            <span className={cn("min-w-0", counted ? "py-1.5" : "truncate")}>{title}</span>
            {!counted && (
              <span className="ml-2 shrink-0 font-normal text-muted-foreground tabular-nums">
                {formatNumber(issues.length)}
              </span>
            )}
          </button>
        }
        actions={actions}
      />
      {open && issues.length === 0 && empty && (
        <p className="flex min-h-9 items-center pl-6 text-muted-foreground">{empty}</p>
      )}
      {open && issues.length > 0 && (
        <ul aria-label={title} className="pt-1">
          {(cut ? issues.slice(0, first) : issues).map((issue) => {
            const status = lookup.status(issue);
            const out = leftOut?.has(issue.id);
            return (
              <li key={issue.id} className={issueRowClass}>
                {status && <StatusIcon status={status} />}
                <span className="min-w-16 shrink-0 text-muted-foreground text-xs tabular-nums @max-xl:hidden">
                  {issue.key}
                </span>
                <PanelLink
                  issueKey={issue.key}
                  data-issue={issue.id}
                  className={cn(
                    "min-w-0 flex-1 truncate rounded-md outline-none after:absolute after:inset-0 after:rounded-md focus-visible:after:ring-2 focus-visible:after:ring-ring",
                    out && "text-muted-foreground line-through",
                  )}
                >
                  {issue.title}
                </PanelLink>
                {onRemove && (
                  <IconButton
                    size="icon-xs"
                    label={t(removeLabel(leftOut, out), { key: issue.key })}
                    className={cn(
                      "relative z-1 text-muted-foreground hover:text-foreground pointer-coarse:after:absolute pointer-coarse:after:-inset-2.75",
                      shows[removal],
                    )}
                    onClick={() => onRemove(issue.id)}
                  >
                    {out ? <Undo2 aria-hidden="true" /> : <X aria-hidden="true" />}
                  </IconButton>
                )}
                {/* Of the dates only one that has passed helps to decide. */}
                {lookup.isOverdue(issue) && <DueMark issue={issue} lookup={lookup} />}
                <BlockedMark issue={issue} />
                <span className="order-2 flex shrink-0">
                  <UserAvatar user={lookup.user(issue.assignee_id)} size="sm" />
                </span>
              </li>
            );
          })}
        </ul>
      )}
      {open && cut && <ShowAll count={issues.length} indented onShow={showAll} />}
    </section>
  );
}

function removeLabel(leftOut: ReadonlySet<string> | undefined, out: boolean | undefined) {
  if (!leftOut) return "planning.release.remove";
  return out ? "planning.release.takeIn" : "planning.release.leaveOut";
}

/** Ends a list of which only the first show. */
export function ShowAll({
  count,
  indented = false,
  onShow,
}: {
  count: number;
  /** Below the titles of issues. */
  indented?: boolean;
  onShow: () => void;
}) {
  return (
    <div className={cn("flex h-9 items-center pointer-coarse:h-11", touchable, indented && "pl-6")}>
      <Button
        variant="ghost"
        size="sm"
        edge="start"
        className="text-muted-foreground"
        onClick={onShow}
      >
        {t("planning.release.showAll", { count })}
      </Button>
    </div>
  );
}
