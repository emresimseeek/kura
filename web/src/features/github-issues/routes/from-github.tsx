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
import { personName } from "@/lib/person";
import { cn } from "@/lib/utils";
import { boxColumn } from "../measures";
import { IssueAddress, MoreComments, Notice, OutsideComment, OutsideText } from "../parts";
import {
  follow,
  placeOf,
  type Reading,
  read,
  sameComment,
  sameTexts,
  useSeen,
  useSettled,
} from "../reading";
import { BoxIssueSkeleton, PagerSkeleton } from "../skeletons";

type View = "waiting" | "later" | "declined";

/** What strangers wrote on a public repository, one issue at a time, until somebody decides. */
export default function FromGitHubRoute() {
  const project = useProject();
  const navigate = useNavigate();
  const shown: View = useSearch({ strict: false }).show ?? "waiting";
  const place = shown === "declined" ? "declined" : "waiting";
  const box = useGitHubBox(project.id, place);
  const waiting = useGitHubBox(project.id, "waiting").data?.pages[0];
  const later = waiting?.later ?? [];
  const issues = box.data?.pages.flatMap((page) => page.issues) ?? [];
  const { total = 0, more = 0 } = box.data?.pages.at(-1) ?? {};

  const view = `${project.id} ${place}`;
  const [before, setBefore] = useState<Reading>();
  const reading = follow(before, view, issues);
  if (reading !== before) setBefore(reading);
  const issue = reading?.issue;
  const index = reading ? placeOf(reading, issues) : 0;
  const there = issues[index]?.id === issue?.id;
  const previous = issues[index - 1];
  const next = issues[there ? index + 1 : index];
  const show = (other: GitBoxIssue | undefined) => other && setBefore(read(view, other, issues));
  const { hasNextPage, isFetchingNextPage, fetchNextPage } = box;
  // It can also have moved on to a page that is not loaded yet.
  const gone = !there && (next !== undefined || !hasNextPage);
  const nearEnd = index >= issues.length - 5;
  useEffect(() => {
    if (nearEnd && hasNextPage && !isFetchingNextPage) void fetchNextPage();
  }, [nearEnd, hasNextPage, isFetchingNextPage, fetchNextPage]);

  const views: View[] = [
    "waiting",
    // Only there while it holds something.
    ...(later.length > 0 || shown === "later" ? (["later"] as const) : []),
    "declined",
  ];

  return (
    <>
      <TopBar title={t("git.box.title")} />
      <Toolbar
        end={
          shown !== "later" &&
          (box.isPending ? (
            <PagerSkeleton />
          ) : (
            issue && (
              <>
                <span className="mr-2 text-muted-foreground tabular-nums @max-xl:sr-only">
                  {total > 0 && t("git.box.position", { index: Math.min(index + 1, total), total })}
                </span>
                <IconButton
                  size="icon"
                  label={t("git.box.previous")}
                  disabled={!previous}
                  onClick={() => show(previous)}
                >
                  <ChevronLeft aria-hidden="true" />
                </IconButton>
                <IconButton
                  size="icon"
                  label={t("git.box.next")}
                  disabled={!next}
                  onClick={() => show(next)}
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
          value={shown}
          onValueChange={(value) => {
            const chosen = views.find((item) => item === value);
            if (!chosen) return;
            void navigate({
              to: ".",
              search: (all) => ({ ...all, show: chosen === "waiting" ? undefined : chosen }),
              replace: true,
            });
          }}
          aria-label={t("git.box.views")}
        >
          {views.map((item) => (
            <ToggleGroupItem key={item} value={item}>
              {t(`git.box.${item}`)}
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
      </Toolbar>
      {box.isError && !box.data ? (
        <ErrorState error={box.error} onRetry={() => void box.refetch()} />
      ) : shown === "later" ? (
        <Later items={waiting?.later} />
      ) : box.isPending ? (
        <BoxIssueSkeleton />
      ) : issue ? (
        <BoxIssue
          key={issue.id}
          issue={issue}
          gone={gone}
          more={place === "waiting" ? more : 0}
          onDone={() => setBefore((now) => now && { ...now, done: true })}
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
  issue: live,
  gone,
  more,
  onDone,
}: {
  issue: GitBoxIssue;
  /** It left the list while it was read. */
  gone: boolean;
  /** How many are only at GitHub until some of these are decided. */
  more: number;
  /** The next one follows. */
  onDone: () => void;
}) {
  const workspace = useWorkspace();
  const project = useProject();
  const findUser = useFindUser(workspace.id);
  const accept = useAcceptGitHubIssue(project.id);
  const decline = useDeclineGitHubIssue(project.id);
  const duplicate = useDuplicateGitHubIssue(project.id);
  const busy = accept.isPending || decline.isPending || duplicate.isPending;
  const { seen: issue, newer, show } = useSeen(live, sameTexts);
  const settled = useSettled(live.id);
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
  // What came while the rest was read is not taken along before somebody ticks it.
  const onShow = () => {
    const unread = live.comments.filter(
      (comment) => !issue.comments.some((other) => sameComment(other, comment)),
    );
    setChanged((all) => new Map([...all, ...unread.map(({ id }) => [id, false] as const)]));
    show();
    accept.reset();
    heading.current?.focus();
  };
  const decider = findUser(issue.decided_by);
  const decidedBy = decider ? personName(decider) : undefined;
  const opened = formatRelative(issue.created_at);

  // At the bottom it would cover the buttons for the next one.
  const open = (key: string) => ({
    position: "top-center" as const,
    action: { label: t("issues.create.open"), onClick: () => openIssue(key) },
  });
  const onAccept = () => {
    decline.reset();
    duplicate.reset();
    const input = {
      id: issue.id,
      revision: issue.revision,
      ...(chosen.length > 0 && {
        comments: chosen.map(({ id, revision }) => ({ id, revision })),
      }),
    };
    told(accept.mutateAsync(input), ({ key }) => {
      onDone();
      toast.success(t("git.box.accepted", { key }), open(key));
    });
  };
  const onDuplicate = (key: string) => {
    accept.reset();
    decline.reset();
    told(duplicate.mutateAsync({ id: issue.id, issue: key }), () => {
      onDone();
      toast.success(t("git.box.duplicated", { key }), open(key));
    });
  };
  const onDecline = () => {
    accept.reset();
    duplicate.reset();
    told(decline.mutateAsync(issue.id), onDone);
  };
  const error = accept.error ?? decline.error ?? duplicate.error;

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
          {/* While a decision is on its way, it is what takes the issue out of the list. */}
          {busy ? null : gone ? (
            <Notice text={t("git.box.gone")} action={t("git.box.goOn")} onAction={onDone} />
          ) : newer ? (
            <Notice text={t("git.box.newer")} action={t("git.box.show")} onAction={onShow} />
          ) : (
            <FormError error={error} messages={{ stale: t("git.box.newer") }} />
          )}
          <div
            className={cn(
              "flex flex-wrap items-center justify-end gap-2",
              !settled && "pointer-events-none",
            )}
          >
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
                disabled={busy || gone}
                onClick={onDecline}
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
                <Button variant="outline" pending={duplicate.isPending} disabled={busy || gone}>
                  {t("git.box.duplicate")}
                </Button>
              }
            />
            <Button pending={accept.isPending} disabled={busy || gone || newer} onClick={onAccept}>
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
