import { useState } from "react";
import { useGitHubText, useUnfollowGitHub } from "@/api/github-issues";
import type { IssueDetail, IssueGitHub } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Actions } from "@/components/layout";
import { RowMenu } from "@/components/row-menu";
import { Line, Waiting } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { DropdownMenuItem } from "@/components/ui/dropdown-menu";
import { t, translateDetail } from "@/i18n";
import { cn } from "@/lib/utils";
import { CommentsDialog, CompareDialog } from "./dialogs";
import { IssueAddress } from "./parts";
import { lineState, refusal } from "./states";

type Dialog = "compare" | "comments" | "takeOver";

/** Where an issue from GitHub came from, and what is to be said about that. Others have no line. */
export function GitHubLine({ issue, editable }: { issue: IssueDetail; editable: boolean }) {
  return issue.github && <Shown issue={issue} github={issue.github} editable={editable} />;
}

function Shown({
  issue,
  github,
  editable,
}: {
  issue: IssueDetail;
  github: IssueGitHub;
  editable: boolean;
}) {
  const [open, setOpen] = useState<Dialog | null>(null);
  const close = () => setOpen(null);
  const unfollow = useUnfollowGitHub(issue.project_id);
  const done = issue.resolved_at !== null;
  const state = lineState(github, done);
  const refused = refusal(github, done);
  const waits = editable && (github.differs || github.waiting > 0);
  const name = `${github.repo} #${github.number}`;

  return (
    <div className="grid grid-cols-1 gap-1 text-muted-foreground">
      <div className="flex min-h-7 items-center gap-2">
        <div className="flex min-w-0 flex-wrap gap-x-4">
          <IssueAddress issue={github} />
          {github.author && <span>{t("git.issue.openedBy", { name: github.author })}</span>}
          {state && <span>{t(`git.issue.${state}`)}</span>}
        </div>
        {editable && github.follows && (
          <Actions>
            <RowMenu label={t("git.issue.menu", { name })}>
              <DropdownMenuItem onSelect={() => setOpen("compare")}>
                {t("git.issue.compareAll")}
              </DropdownMenuItem>
              <DropdownMenuItem onSelect={() => setOpen("takeOver")}>
                {t("git.issue.takeOver")}
              </DropdownMenuItem>
            </RowMenu>
          </Actions>
        )}
      </div>
      {refused && (
        <p className="break-words">
          {t("git.issue.refused", { reason: translateDetail(refused) ?? refused })}
        </p>
      )}
      {waits && <News issue={issue} github={github} onOpen={setOpen} />}
      {open === "compare" && <CompareDialog issue={issue} github={github} onClose={close} />}
      {open === "comments" && <CommentsDialog issue={issue} onClose={close} />}
      <ConfirmDialog
        open={open === "takeOver"}
        onOpenChange={close}
        title={t("git.issue.takeOver")}
        description={t("git.issue.takeOverHint", { key: issue.key })}
        confirmLabel={t("git.issue.takeOver")}
        destructive={false}
        onConfirm={() => unfollow.mutateAsync(issue.id)}
      />
    </div>
  );
}

/** A text that was not taken, and comments that nobody let in yet. */
function News({
  issue,
  github,
  onOpen,
}: {
  issue: IssueDetail;
  github: IssueGitHub;
  onOpen: (dialog: Dialog) => void;
}) {
  const there = useGitHubText(issue.id).data;
  if (!there) {
    return (
      <Waiting className="flex min-h-7 items-center">
        <Line width={224} />
      </Waiting>
    );
  }
  const comments = there.comments.filter((comment) => comment.place === "waiting").length;
  return (
    <>
      {(github.differs || there.waits) && (
        <Sentence
          text={t(there.waits ? "git.issue.newerOutside" : "git.issue.newer")}
          action={t("git.issue.compare")}
          onClick={() => onOpen("compare")}
        />
      )}
      {comments > 0 && (
        <Sentence
          text={t("git.issue.comments", { count: comments })}
          action={t("git.issue.read")}
          onClick={() => onOpen("comments")}
        />
      )}
    </>
  );
}

function Sentence({
  text,
  action,
  onClick,
}: {
  text: string;
  action: string;
  onClick: () => void;
}) {
  return (
    <div
      className={cn(
        "flex min-h-7 flex-wrap items-center gap-x-4",
        "pointer-coarse:[&>button]:relative pointer-coarse:[&>button]:after:absolute pointer-coarse:[&>button]:after:inset-x-0 pointer-coarse:[&>button]:after:-inset-y-2",
      )}
    >
      <span className="text-foreground">{text}</span>
      <Button variant="link" size="sm" className="px-0 text-foreground" onClick={onClick}>
        {action}
      </Button>
    </div>
  );
}
