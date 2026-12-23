import { Link } from "@tanstack/react-router";
import { ChevronRight } from "lucide-react";
import { useWaitingCounts } from "@/api/github-issues";
import { canWriteProject } from "@/api/projects";
import { useProject, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";

/** Says above the lists of a project that something from GitHub waits, and leads there. */
export function GitHubWaiting() {
  const workspace = useWorkspace();
  const project = useProject();
  const { issues, later } = useWaitingCounts(project.id, canWriteProject(project));
  if (issues + later === 0) return null;
  return (
    <Link
      to="/w/$slug/p/$projectKey/from-github"
      params={{ slug: workspace.slug, projectKey: project.key }}
      search={{ show: issues === 0 ? "later" : undefined }}
      className="flex min-h-9 shrink-0 items-center gap-2 border-b px-(--gutter) py-1.5 outline-none hover:bg-muted/60 focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset active:bg-muted pointer-coarse:min-h-11"
    >
      <span className="min-w-0">{waitingText(issues, later)}</span>
      <ChevronRight aria-hidden="true" className="ml-auto size-4 shrink-0 text-muted-foreground" />
    </Link>
  );
}

/** The issues first. What waits on others is seen in the box. */
export function waitingText(issues: number, later: number): string {
  return issues > 0
    ? t("git.wait.issues", { count: issues })
    : t("git.wait.later", { count: later });
}
