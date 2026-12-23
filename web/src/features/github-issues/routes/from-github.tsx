import { useNavigate, useSearch } from "@tanstack/react-router";
import { ChevronLeft, ChevronRight, Inbox } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { toast } from "sonner";
import {
  useAcceptGitHubIssue,
  useDeclineGitHubIssue,
  useDuplicateGitHubIssue,
  useGitHubBox,
} from "@/api/github-issues";
import { useFindUser } from "@/api/members";
import type { GitBox, GitBoxIssue } from "@/api/types";
import { EmptyState } from "@/components/empty-state";
import { ErrorState, FormError } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { rowClass, ScrollArea, Section, Toolbar } from "@/components/layout";
import { ListSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { IssuePicker, openIssue, PanelLink } from "@/features/issues";
import { TopBar, useProject, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { formatRelative } from "@/lib/format";
import { cn } from "@/lib/utils";
import { boxColumn } from "../measures";
import { IssueAddress, MoreComments, OutsideComment, OutsideText } from "../parts";
import { BoxIssueSkeleton, PagerSkeleton } from "../skeletons";

type View = "waiting" | "later" | "declined";

/** What strangers wrote on a public repository, one issue at a time, until somebody decides. */
export default function FromGitHubRoute() {
  const project = useProject();
  const navigate = useNavigate();
  const show: View = useSearch({ strict: false }).show ?? "waiting";
  const place = show === "declined" ? "declined" : "waiting";
  const box = useGitHubBox(project.id, place);
  const waiting = useGitHubBox(project.id, "waiting").data?.pages[0];
  const later = waiting?.later ?? [];
  const issues = box.data?.pages.flatMap((page) => page.issues) ?? [];
  const { total = 0, more = 0 } = box.data?.pages.at(-1) ?? {};

  const [shown, setShown] = useState<{ id: string; index: number }>();
  const found = issues.findIndex((issue) => issue.id === shown?.id);
  // When one is decided, the one after it takes its place.
  const index = found >= 0 ? found : Math.min(shown?.index ?? 0, Math.max(0, issues.length - 1));
  const issue = issues[index];
  const step = (by: number) => {
    const next = issues[index + by];
    if (next) setShown({ id: next.id, index: index + by });
  };
  const { hasNextPage, isFetchingNextPage, fetchNextPage } = box;
  const nearEnd = index >= issues.length - 5;
  useEffect(() => {
    if (nearEnd && hasNextPage && !isFetchingNextPage) void fetchNextPage();
  }, [nearEnd, hasNextPage, isFetchingNextPage, fetchNextPage]);

  const views: View[] = [
    "waiting",
    // Only there while it holds something.
    ...(later.length > 0 || show === "later" ? (["later"] as const) : []),
    "declined",
  ];

  return (
    <>
      <TopBar title={t("git.box.title")} />
      <Toolbar
        end={
          show !== "later" &&
          (box.isPending ? (
            <PagerSkeleton />
          ) : (
            issue && (
              <>
                <span className="mr-2 text-muted-foreground tabular-nums @max-xl:sr-only">
                  {t("git.box.position", { index: index + 1, total })}
                </span>
                <IconButton
                  size="icon"
                  label={t("git.box.previous")}
                  disabled={index === 0}
                  onClick={() => step(-1)}
                >
                  <ChevronLeft aria-hidden="true" />
                </IconButton>
                <IconButton
                  size="icon"
                  label={t("git.box.next")}
                  disabled={index >= issues.length - 1}
                  onClick={() => step(1)}
                >
                  <ChevronRight aria-hidden="true" />
                </IconButton>
              </>
            )
          ))
        }
      >
        <ToggleGroup
          type="single"
          variant="outline"
          spacing={0}
          value={show}
          onValueChange={(value) => {
            const next = views.find((view) => view === value);
            if (!next) return;
            setShown(undefined);
            void navigate({
              to: ".",
              search: (before) => ({ ...before, show: next === "waiting" ? undefined : next }),
              replace: true,
            });
          }}
          aria-label={t("git.box.views")}
        >
          {views.map((view) => (
            <ToggleGroupItem key={view} value={view}>
              {t(`git.box.${view}`)}
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
      </Toolbar>
      {box.isError && !box.data ? (
        <ErrorState error={box.error} onRetry={() => void box.refetch()} />
      ) : show === "later" ? (
        <Later items={waiting?.later} />
      ) : box.isPending ? (
        <BoxIssueSkeleton />
      ) : issue ? (
        <BoxIssue
          key={issue.id}
          issue={issue}
          more={place === "waiting" ? more : 0}
          onDecide={() => setShown({ id: issue.id, index })}
        />
      ) : (
        <ScrollArea>
          <EmptyState
            icon={Inbox}
            title={t(place === "waiting" ? "git.box.empty" : "git.box.noDeclined")}
            description={place === "waiting" && t("git.box.emptyHint")}
          />
        </ScrollArea>
      )}
    </>
  );
}

function BoxIssue({
  issue,
  more,
  onDecide,
}: {
  issue: GitBoxIssue;
  /** How many are only at GitHub until some of these are decided. */
  more: number;
  /** Remembers the place, so that the next one stands there afterwards. */
  onDecide: () => void;
}) {
  const workspace = useWorkspace();
  const project = useProject();
  const findUser = useFindUser(workspace.id);
  const accept = useAcceptGitHubIssue(project.id);
  const decline = useDeclineGitHubIssue(project.id);
  const duplicate = useDuplicateGitHubIssue(project.id);
  const busy = accept.isPending || decline.isPending || duplicate.isPending;
  const declined = issue.place === "declined";
  // Comments that were declined on their own stay out unless somebody ticks them.
  const [changed, setChanged] = useState<ReadonlyMap<string, boolean>>(new Map());
  const isChosen = (comment: GitBoxIssue["comments"][number]) =>
    changed.get(comment.id) ?? (declined || comment.place === "waiting");
  const chosen = issue.comments.filter(isChosen);
  const heading = useRef<HTMLHeadingElement>(null);
  // The button that was pressed went with its issue, so this one takes the focus.
  useEffect(() => {
    if (document.activeElement === document.body) heading.current?.focus({ preventScroll: true });
  }, []);
  const decidedBy = findUser(issue.decided_by)?.name;
  const opened = formatRelative(issue.created_at);

  // At the bottom it would cover the buttons for the next one.
  const open = (key: string) => ({
    position: "top-center" as const,
    action: { label: t("issues.create.open"), onClick: () => openIssue(key) },
  });
  const onAccept = () => {
    onDecide();
    decline.reset();
    duplicate.reset();
    const input = {
      id: issue.id,
      revision: issue.revision,
      ...(chosen.length > 0 && {
        comments: chosen.map(({ id, revision }) => ({ id, revision })),
      }),
    };
    told(accept.mutateAsync(input), ({ key }) =>
      toast.success(t("git.box.accepted", { key }), open(key)),
    );
  };
  const onDuplicate = (key: string) => {
    onDecide();
    accept.reset();
    decline.reset();
    told(duplicate.mutateAsync({ id: issue.id, issue: key }), () =>
      toast.success(t("git.box.duplicated", { key }), open(key)),
    );
  };

  return (
    <>
      <ScrollArea>
        <article
          data-edges=""
          className={cn(boxColumn, "grid grid-cols-1 content-start gap-8 py-(--gutter)")}
        >
          <div className="grid grid-cols-1 gap-4">
            <header className="grid grid-cols-1 gap-1">
              <h2
                ref={heading}
                tabIndex={-1}
                className="break-words font-semibold text-lg tracking-tight outline-none focus-visible:ring-0"
              >
                {issue.title}
              </h2>
              <div className="flex flex-wrap gap-x-4 gap-y-1 text-muted-foreground">
                <IssueAddress issue={issue} />
                <span>
                  {issue.author
                    ? t("git.box.openedBy", { name: issue.author, when: opened })
                    : t("git.box.opened", { when: opened })}
                </span>
                {issue.bot && <span>{t("git.box.bot")}</span>}
                {issue.state === "closed" && <span>{t("git.issue.closed")}</span>}
                {issue.labels.length > 0 && (
                  <span className="min-w-0 break-words">{issue.labels.join(", ")}</span>
                )}
                {declined && decidedBy && issue.decided_at !== null && (
                  <span>
                    {t("git.box.declinedBy", {
                      name: decidedBy,
                      when: formatRelative(issue.decided_at),
                    })}
                  </span>
                )}
              </div>
            </header>
            <OutsideText value={issue.body} />
          </div>
          {issue.comments.length > 0 && (
            <Section title={t("issues.comments.title")}>
              <ul className="grid grid-cols-1 gap-6">
                {issue.comments.map((comment) => (
                  <OutsideComment
                    key={comment.id}
                    comment={comment}
                    lead={
                      <Checkbox
                        aria-label={t("git.box.take")}
                        title={t("git.box.take")}
                        checked={isChosen(comment)}
                        onCheckedChange={(on) =>
                          setChanged((all) => new Map(all).set(comment.id, on === true))
                        }
                      />
                    }
                  />
                ))}
                {issue.more_comments && <MoreComments />}
              </ul>
            </Section>
          )}
        </article>
      </ScrollArea>
      <div className="shrink-0 border-t">
        <div className={cn(boxColumn, "grid grid-cols-1 gap-2 py-2")}>
          <FormError
            error={accept.error ?? decline.error ?? duplicate.error}
            messages={{ stale: t("git.box.stale") }}
          />
          <div className="flex flex-wrap items-center justify-end gap-2">
            {(issue.comments.length > 0 || more > 0) && (
              <div className="mr-auto min-w-0 text-muted-foreground @max-xl:w-full">
                {issue.comments.length > 0 && (
                  <p>
                    {t("git.box.chosen", { chosen: chosen.length, count: issue.comments.length })}
                  </p>
                )}
                {more > 0 && <p>{t("git.box.more", { count: more })}</p>}
              </div>
            )}
            {!declined && (
              <Button
                variant="outline"
                pending={decline.isPending}
                disabled={busy}
                onClick={() => {
                  onDecide();
                  accept.reset();
                  duplicate.reset();
                  decline.mutate(issue.id);
                }}
              >
                {t("git.box.decline")}
              </Button>
            )}
            <IssuePicker
              label={t("git.box.duplicate")}
              align="end"
              query={{ project_id: project.id }}
              onSelect={(picked) => picked && onDuplicate(picked.key)}
              trigger={
                <Button variant="outline" pending={duplicate.isPending} disabled={busy}>
                  {t("git.box.duplicate")}
                </Button>
              }
            />
            <Button pending={accept.isPending} disabled={busy} onClick={onAccept}>
              {t("git.box.accept")}
            </Button>
          </div>
        </div>
      </div>
    </>
  );
}

/** Issues that are here, where a comment or a later text waits. They are decided there. */
function Later({ items }: { items: GitBox["later"] | undefined }) {
  if (!items) return <ListSkeleton rows={4} />;
  if (items.length === 0) {
    return (
      <ScrollArea>
        <EmptyState icon={Inbox} title={t("git.box.empty")} />
      </ScrollArea>
    );
  }
  return (
    <ScrollArea tabIndex={-1} className="pb-(--gutter)">
      <ul className="divide-y border-b">
        {items.map(({ issue_id: id, key, title, text, comments }) => (
          <li key={id} className={cn(rowClass, "relative pointer-coarse:min-h-11")}>
            <span className="w-16 shrink-0 text-muted-foreground text-xs tabular-nums">{key}</span>
            <PanelLink
              issueKey={key}
              className="min-w-0 flex-1 truncate outline-none after:absolute after:inset-0"
            >
              {title}
            </PanelLink>
            <span className="shrink-0 text-muted-foreground text-xs tabular-nums">
              {[
                text && t("git.box.newText"),
                comments > 0 && t("git.box.newComments", { count: comments }),
              ]
                .filter(Boolean)
                .join(", ")}
            </span>
          </li>
        ))}
      </ul>
    </ScrollArea>
  );
}

/**
 * Says that something is done, also when its issue has left the screen by then, which ends the
 * callbacks of a mutation. A failure is shown beside the buttons.
 */
function told<Result>(decision: Promise<Result>, tell: (result: Result) => void) {
  decision.then(tell, () => undefined);
}
