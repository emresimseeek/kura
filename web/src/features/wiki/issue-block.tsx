import { Link } from "@tanstack/react-router";
import { ListFilter, MoreHorizontal, TextCursorInput, Trash2 } from "lucide-react";
import { type ReactNode, useMemo, useRef, useState } from "react";
import { isApiError } from "@/api/client";
import { useIssues } from "@/api/issues";
import type { Issue } from "@/api/types";
import type { LiveIssuesProps } from "@/components/editor";
import { IconButton } from "@/components/icon-button";
import { StatusIcon } from "@/components/issue-icons";
import { DialogPart } from "@/components/part-boundary";
import { Line, Loading, range, widthOf } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Skeleton } from "@/components/ui/skeleton";
import { UserAvatar } from "@/components/user-avatar";
import {
  type Lookup,
  PanelLink,
  useFilterWords,
  useLookup,
  useProjectDetails,
} from "@/features/issues";
import { filterText } from "@/features/issues/filter-values";
import { useNear } from "@/hooks/use-near";
import { t } from "@/i18n";
import { errorMessage } from "@/lib/errors";
import { formatDay } from "@/lib/format";
import { lazyPart } from "@/lib/lazy-part";
import { cn } from "@/lib/utils";
import { type IssueBlockQuery, onlyProject, readIssueBlock, writeIssueBlock } from "./issue-query";
import { useWiki } from "./space";

const IssueBlockDialog = lazyPart(() => import("./issue-block-dialog"));

/**
 * A block with the language "issues" in the text of a page. It shows what its text says, with the
 * rights of whoever reads it. What cannot be read of it is said, and never left out in silence.
 */
export function IssueBlock({ text, isLive, edit }: LiveIssuesProps) {
  const place = useRef<HTMLDivElement>(null);
  const isNear = useNear(place);
  const query = useMemo(() => readIssueBlock(text), [text]);

  let content: ReactNode;
  if ("line" in query) {
    content = (
      <>
        <Head menu={edit && <BlockMenu edit={edit} />}>
          <p className="py-2">{t(`wiki.issueBlock.wrong.${query.part}`, { line: query.line })}</p>
        </Head>
        <Source text={text} />
      </>
    );
  } else if (!isLive) {
    content = (
      <>
        <Head menu={edit && <BlockMenu edit={edit} query={query} />}>
          <p className="py-2">{t("wiki.issueBlock.tooMany")}</p>
        </Head>
        <Source text={text} />
      </>
    );
  } else if (isNear) {
    content = <LiveList query={query} edit={edit} />;
  } else {
    content = (
      <>
        <Head>
          <Line width="45%" />
        </Head>
        <RowsSkeleton limit={query.limit} />
      </>
    );
  }
  return (
    <div ref={place} className="@container leading-5">
      {content}
    </div>
  );
}

/** What the list is about, or why there is none, and its menu at the end. */
function Head({ menu, children }: { menu?: ReactNode; children: ReactNode }) {
  return (
    <div className="flex min-h-9 items-center gap-2 text-muted-foreground">
      <div className="min-w-0 flex-1">{children}</div>
      {menu}
    </div>
  );
}

function Source({ text }: { text: string }) {
  return (
    <pre>
      <code>{text}</code>
    </pre>
  );
}

function LiveList({
  query,
  edit,
}: {
  query: IssueBlockQuery;
  edit: LiveIssuesProps["edit"] | undefined;
}) {
  const { workspaceId, slug } = useWiki();
  const { filters, sort, order, limit } = query;
  const projectId = onlyProject(filters);
  const words = useFilterWords(workspaceId, projectId, filters);
  const issues = useIssues(workspaceId, { ...filters, sort, order, limit });
  const { data, error } = issues;
  const hidden = words.missing || isApiError(error, "not_found") || isApiError(error, "forbidden");
  const menu = edit && <BlockMenu edit={edit} query={query} />;

  if (hidden) {
    return (
      <Head menu={menu}>
        <p className="py-2">{t("wiki.issueBlock.hidden")}</p>
      </Head>
    );
  }
  const { project_id: _, ...inProject } = filters;
  return (
    <>
      <Head menu={menu}>
        {words.text === undefined ? (
          <Line width="45%" />
        ) : (
          <p className="truncate" title={words.text}>
            {words.text}
          </p>
        )}
      </Head>
      {data ? (
        <Rows issues={data.items} label={words.text} />
      ) : error ? (
        <div className="flex min-h-9 items-center gap-2 border-y py-1">
          <p role="alert" className="min-w-0 flex-1">
            {errorMessage(error)}
          </p>
          <Button
            variant="ghost"
            size="sm"
            edge="end"
            pending={issues.isFetching}
            onClick={() => void issues.refetch()}
          >
            {t("common.retry")}
          </Button>
        </div>
      ) : (
        <RowsSkeleton limit={limit} />
      )}
      {data && data.total > data.items.length && (projectId === undefined || words.key) && (
        <div className="flex">
          <Link
            {...(words.key
              ? {
                  to: "/w/$slug/p/$projectKey/list",
                  params: { slug, projectKey: words.key },
                  search: { filters: filterText(inProject) },
                }
              : {
                  to: "/w/$slug/issues",
                  params: { slug },
                  search: { filters: filterText(filters) },
                })}
            className="flex h-9 items-center rounded-sm text-muted-foreground no-underline pointer-coarse:h-11 outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring"
          >
            {t("wiki.issueBlock.showAll", { count: data.total })}
          </Link>
        </div>
      )}
    </>
  );
}

const rowClass = "flex h-9 items-center gap-2 pointer-coarse:h-11";
const keyClass = "min-w-16 shrink-0 whitespace-nowrap @max-md:hidden";
const dueClass = "w-20 shrink-0 whitespace-nowrap text-right text-xs tabular-nums";

function Rows({ issues, label }: { issues: Issue[]; label: string | undefined }) {
  const { workspaceId } = useWiki();
  const projects = useProjectDetails(issues.map((issue) => issue.project_id));
  const lookup = useLookup(workspaceId, projects);
  if (issues.length === 0) {
    return (
      <p className="flex min-h-9 items-center border-y text-muted-foreground">
        {t("wiki.issueBlock.empty")}
      </p>
    );
  }
  return (
    <ul aria-label={label} className="list-none border-y pl-0">
      {issues.map((issue) => (
        <li key={issue.id} className="mt-0">
          <Row issue={issue} lookup={lookup} />
        </li>
      ))}
    </ul>
  );
}

function Row({ issue, lookup }: { issue: Issue; lookup: Lookup }) {
  const status = lookup.status(issue);
  const overdue = lookup.isOverdue(issue);
  return (
    <PanelLink
      issueKey={issue.key}
      // The text stands on the edge of the page, the fill 8 px outside.
      className={cn(
        rowClass,
        "-mx-2 rounded-md px-2 text-foreground no-underline outline-none hover:bg-muted/60 focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset active:bg-muted",
      )}
    >
      {status ? <StatusIcon status={status} /> : <span className="size-4 shrink-0" />}
      <span className={cn(keyClass, "text-muted-foreground text-xs tabular-nums")}>
        {issue.key}
      </span>
      <span className="min-w-0 flex-1 truncate" title={issue.title}>
        {issue.title}
      </span>
      <span className={cn(dueClass, overdue ? "text-destructive" : "text-muted-foreground")}>
        {issue.due_date && (
          <>
            <span className="sr-only">
              {t(overdue ? "issues.mark.overdue" : "issues.field.due")}{" "}
            </span>
            {formatDay(issue.due_date)}
          </>
        )}
      </span>
      <UserAvatar user={lookup.user(issue.assignee_id)} size="sm" />
    </PanelLink>
  );
}

function RowsSkeleton({ limit }: { limit: number }) {
  return (
    <Loading className="border-y">
      {range(Math.min(limit, 5)).map((row) => (
        <div key={row} className={rowClass}>
          <Skeleton className="size-4 shrink-0 rounded-full" />
          <Line small width={48} className={keyClass} />
          <Line width={widthOf(row)} className="flex-1" />
          <Line small width={40} className={cn(dueClass, "justify-end")} />
          <Skeleton className="size-5 shrink-0 rounded-full" />
        </div>
      ))}
    </Loading>
  );
}

interface BlockMenuProps {
  edit: NonNullable<LiveIssuesProps["edit"]>;
  /** Left out when the text cannot be read, because a choice would drop the wrong line. */
  query?: IssueBlockQuery;
}

function BlockMenu({ edit, query }: BlockMenuProps) {
  const [changing, setChanging] = useState(false);
  /** What waits until the menu is gone, because it puts the focus into the text. */
  const next = useRef<(() => void) | null>(null);
  const close = () => setChanging(false);
  return (
    <>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <IconButton edge="end" label={t("wiki.issueBlock.menu")}>
            <MoreHorizontal aria-hidden="true" />
          </IconButton>
        </DropdownMenuTrigger>
        <DropdownMenuContent
          align="end"
          className="w-60"
          onCloseAutoFocus={(event) => {
            const run = next.current;
            next.current = null;
            if (!run) return;
            event.preventDefault();
            run();
          }}
        >
          <DropdownMenuLabel className="font-normal">
            {t("wiki.issueBlock.everyone")}
          </DropdownMenuLabel>
          <DropdownMenuSeparator />
          {query && (
            <DropdownMenuItem onSelect={() => setChanging(true)}>
              <ListFilter aria-hidden="true" />
              {t("wiki.issueBlock.change")}
            </DropdownMenuItem>
          )}
          <DropdownMenuItem
            onSelect={() => {
              next.current = edit.asText;
            }}
          >
            <TextCursorInput aria-hidden="true" />
            {t("wiki.issueBlock.asText")}
          </DropdownMenuItem>
          <DropdownMenuSeparator />
          <DropdownMenuItem
            variant="destructive"
            onSelect={() => {
              next.current = edit.remove;
            }}
          >
            <Trash2 aria-hidden="true" />
            {t("common.delete")}
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
      {changing && query && (
        <DialogPart onClose={close}>
          <IssueBlockDialog
            query={query}
            onClose={close}
            onSave={(changed) => edit.change(writeIssueBlock(changed))}
          />
        </DialogPart>
      )}
    </>
  );
}
