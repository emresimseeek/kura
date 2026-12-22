import { Check, CircleX, GitCommitHorizontal, LoaderCircle } from "lucide-react";
import type { BuildState, Change, Issue } from "@/api/types";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { PullRequestIcon } from "./pull-request-mark";

/** #128 for a pull request, and the start of its ID for a commit. */
export function changeName({ number, sha }: Pick<Change, "number" | "sha">): string {
  return number === null ? (sha ?? "").slice(0, 7) : `#${number}`;
}

/** What it is, and for a pull request its state. Without color among many that are all merged. */
export function ChangeIcon({ change, plain }: { change: Change; plain?: boolean }) {
  if (change.number === null) return <GitCommitHorizontal aria-hidden="true" />;
  return <PullRequestIcon state={change.state} plain={plain} />;
}

const builds = {
  running: { icon: LoaderCircle, className: undefined },
  passed: { icon: Check, className: undefined },
  failed: { icon: CircleX, className: "font-medium text-destructive" },
};

/** How the last build ended, as icon and word. Leads to it where there is an address. */
export function BuildMark({
  state,
  url,
  compact,
  className,
}: {
  state: BuildState | null;
  url?: string | null;
  /** Where there is little room only the icon is seen. */
  compact?: boolean;
  className?: string;
}) {
  if (!state) return null;
  const { icon: Icon, className: look } = builds[state];
  const content = (
    <>
      <Icon aria-hidden="true" className="size-3.5 shrink-0" />
      <span className={cn(compact && "@max-xl:sr-only")}>{t(`extras.build.${state}`)}</span>
    </>
  );
  const shared = cn(
    "inline-flex h-5 shrink-0 items-center gap-1 text-muted-foreground text-xs",
    look,
    className,
  );
  if (!url) return <span className={shared}>{content}</span>;
  return (
    <a
      href={url}
      target="_blank"
      rel="noreferrer"
      className={cn(
        shared,
        "relative z-1 rounded-sm underline-offset-4 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring",
      )}
    >
      {content}
    </a>
  );
}

/** For cards and rows, where only a failure is worth the place. */
export function FailedBuildMark({ issue }: { issue: Pick<Issue, "build_state"> }) {
  return issue.build_state === "failed" ? <BuildMark state="failed" /> : null;
}
