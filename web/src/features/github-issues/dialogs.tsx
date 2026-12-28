import { useEffect, useId, useState } from "react";
import { useDecideGitHubComment, useGitHubText, useTakeGitHubText } from "@/api/github-issues";
import type { GitComment, GitHubText, IssueDetail, IssueGitHub } from "@/api/types";
import { Markdown } from "@/components/editor";
import { ErrorState, FormError } from "@/components/error-state";
import { TextSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { MoreComments, Notice, OutsideComment, OutsideText } from "./parts";
import { sameComment, useSeen, useSettled } from "./reading";

const sameRevision = (a: GitHubText, b: GitHubText) => a.revision === b.revision;

/** Title and text of both sides beside each other, or below each other where there is little room. */
export function CompareDialog({
  issue,
  github,
  onClose,
}: {
  issue: IssueDetail;
  github: IssueGitHub;
  onClose: () => void;
}) {
  const there = useGitHubText(issue.id);
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent aria-describedby={undefined} className="sm:max-w-5xl">
        <DialogHeader>
          <DialogTitle>{t("git.issue.compareAll")}</DialogTitle>
        </DialogHeader>
        {there.data ? (
          <Comparison issue={issue} github={github} there={there.data} onClose={onClose} />
        ) : (
          <DialogBody>
            {there.isError ? (
              <ErrorState error={there.error} onRetry={() => void there.refetch()} />
            ) : (
              <TextSkeleton lines={8} />
            )}
          </DialogBody>
        )}
      </DialogContent>
    </Dialog>
  );
}

function Comparison({
  issue,
  github,
  there: live,
  onClose,
}: {
  issue: IssueDetail;
  github: IssueGitHub;
  there: GitHubText;
  onClose: () => void;
}) {
  const { seen: there, newer, show } = useSeen(live, sameRevision);
  const take = useTakeGitHubText(issue.project_id, issue.id);
  const id = useId();
  const workspace = useWorkspace();
  const title = there.title !== issue.title;
  const body = there.body.trim() !== issue.description.trim();
  const both = title && body;
  // What somebody wrote here stays unless they say otherwise, as long as something else differs.
  const [chosen, setChosen] = useState({
    title: github.title_from === "github" || github.text_from === "own",
    body: github.text_from === "github" || github.title_from === "own",
  });
  const takes = {
    title: title && (!both || chosen.title),
    body: body && (!both || chosen.body),
  };
  const offered = github.differs || there.waits;
  const send = (choice: { title: boolean; body: boolean }) =>
    take.mutate(
      {
        revision: there.revision,
        ...(choice.title && { title: true }),
        ...(choice.body && { body: true }),
      },
      { onSuccess: onClose },
    );
  const sides = [
    { name: t("git.issue.here"), title: issue.title, body: issue.description, own: true },
    { name: t("git.issue.there"), title: there.title, body: there.body, own: false },
  ];

  if (!title && !body && !offered) {
    return (
      <>
        <DialogBody>
          <p>{t("git.issue.same")}</p>
        </DialogBody>
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>
            {t("common.close")}
          </Button>
        </DialogFooter>
      </>
    );
  }
  return (
    <>
      <DialogBody>
        <div className="grid grid-cols-1 gap-8 @2xl:grid-cols-2">
          {sides.map((side) => (
            <section key={side.name} className="grid min-w-0 grid-cols-1 content-start gap-3">
              <h3 className="flex h-9 items-center border-b font-medium">{side.name}</h3>
              <p className="break-words font-semibold text-lg tracking-tight">{side.title}</p>
              {side.own && side.body.trim() ? (
                <Markdown value={side.body} workspaceId={workspace.id} />
              ) : (
                <OutsideText value={side.body} />
              )}
            </section>
          ))}
        </div>
      </DialogBody>
      {newer && !take.isPending ? (
        <Notice
          text={t("git.box.newer")}
          action={t("git.box.show")}
          onAction={() => {
            take.reset();
            show();
          }}
        />
      ) : (
        <FormError error={take.error} messages={{ stale: t("git.box.newer") }} />
      )}
      <DialogFooter>
        {both && (
          <fieldset className="flex items-center gap-4 sm:mr-auto">
            <legend className="sr-only">{t("git.issue.use")}</legend>
            {(["title", "body"] as const).map((part) => (
              <div key={part} className="flex min-h-8 items-center gap-2">
                <Checkbox
                  id={`${id}-${part}`}
                  checked={chosen[part]}
                  onCheckedChange={(on) =>
                    setChosen((before) => ({ ...before, [part]: on === true }))
                  }
                />
                <label htmlFor={`${id}-${part}`}>
                  {t(part === "title" ? "git.issue.takeTitle" : "git.issue.takeText")}
                </label>
              </div>
            ))}
          </fieldset>
        )}
        <Button
          variant="outline"
          pending={take.isPending && !take.variables.title && !take.variables.body}
          disabled={take.isPending || newer}
          onClick={() => (offered ? send({ title: false, body: false }) : onClose())}
        >
          {t("git.issue.keep")}
        </Button>
        <Button
          pending={take.isPending && Boolean(take.variables.title || take.variables.body)}
          disabled={take.isPending || newer || (!takes.title && !takes.body)}
          onClick={() => send(takes)}
        >
          {t("git.issue.use")}
        </Button>
      </DialogFooter>
    </>
  );
}

/** Comments of strangers on an issue that is here. Each is let in or declined by itself. */
export function CommentsDialog({ issue, onClose }: { issue: IssueDetail; onClose: () => void }) {
  const there = useGitHubText(issue.id);
  const waiting = there.data?.comments.filter((comment) => comment.place === "waiting");
  // When one leaves, the next one moves up to where its buttons were.
  const settled = useSettled(String(waiting?.length));
  // After the last one there is nothing left to read, whoever decided about it.
  const isDone = waiting?.length === 0;
  useEffect(() => {
    if (isDone) onClose();
  }, [isDone, onClose]);
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>{t("git.issue.commentsTitle")}</DialogTitle>
          <DialogDescription>{t("git.issue.commentsHint")}</DialogDescription>
        </DialogHeader>
        <DialogBody>
          {waiting ? (
            <ul className={cn("grid grid-cols-1 gap-6", !settled && "pointer-events-none")}>
              {waiting.map((comment) => (
                <Waiting key={comment.id} projectId={issue.project_id} comment={comment} />
              ))}
              {there.data?.more_comments && <MoreComments />}
            </ul>
          ) : there.isError ? (
            <ErrorState error={there.error} onRetry={() => void there.refetch()} />
          ) : (
            <TextSkeleton lines={4} />
          )}
        </DialogBody>
      </DialogContent>
    </Dialog>
  );
}

function Waiting({ projectId, comment: live }: { projectId: string; comment: GitComment }) {
  const { seen: comment, newer, show } = useSeen(live, sameComment);
  const decide = useDecideGitHubComment(projectId);
  const send = (accept: boolean) =>
    decide.mutate({ id: comment.id, revision: comment.revision, accept });
  const sent = decide.isPending ? decide.variables.accept : undefined;
  return (
    <OutsideComment comment={comment}>
      {newer && !decide.isPending ? (
        <Notice
          text={t("git.box.newer")}
          action={t("git.box.show")}
          onAction={() => {
            decide.reset();
            show();
          }}
        />
      ) : (
        <FormError error={decide.error} messages={{ stale: t("git.box.newer") }} />
      )}
      <div className="mt-2 flex gap-2">
        <Button
          variant="outline"
          size="sm"
          pending={sent === true}
          disabled={decide.isPending || newer}
          onClick={() => send(true)}
        >
          {t("git.box.accept")}
        </Button>
        <Button
          variant="outline"
          size="sm"
          pending={sent === false}
          disabled={decide.isPending}
          onClick={() => send(false)}
        >
          {t("git.box.decline")}
        </Button>
      </div>
    </OutsideComment>
  );
}
