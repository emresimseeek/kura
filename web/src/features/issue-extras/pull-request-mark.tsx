import { GitMerge, GitPullRequest, GitPullRequestClosed, GitPullRequestDraft } from "lucide-react";
import type { Issue, PullRequestState } from "@/api/types";
import { t } from "@/i18n";
import { colorValue } from "@/lib/colors";
import { cn } from "@/lib/utils";

const states = {
  open: { icon: GitPullRequest, color: "green" },
  draft: { icon: GitPullRequestDraft, color: "gray" },
  merged: { icon: GitMerge, color: "purple" },
  closed: { icon: GitPullRequestClosed, color: "red" },
};

/** The state of a pull request as icon and word. */
export function PullRequestStateMark({
  state,
  className,
}: {
  state: PullRequestState;
  className?: string;
}) {
  const { icon: Icon, color } = states[state];
  return (
    <span
      className={cn(
        "inline-flex h-5 shrink-0 items-center gap-1 text-muted-foreground text-xs",
        className,
      )}
    >
      <Icon aria-hidden="true" className="size-3.5" style={{ color: colorValue(color) }} />
      {t(`extras.pr.${state}`)}
    </span>
  );
}

/** For cards and rows. Renders nothing without a pull request. */
export function PullRequestMark({ issue }: { issue: Pick<Issue, "pull_request_state"> }) {
  if (!issue.pull_request_state) return null;
  return (
    <span className="inline-flex shrink-0 items-center" title={t("extras.pr.label")}>
      <span className="sr-only">{t("extras.pr.label")}: </span>
      <PullRequestStateMark state={issue.pull_request_state} />
    </span>
  );
}
