import { Link, useParams } from "@tanstack/react-router";
import { useIssue } from "@/api/issues";
import { useProjectDetail } from "@/api/projects";
import { ProjectIcon } from "@/components/project-icon";
import { TopBar, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { IssueActions } from "../detail/issue-actions";
import { IssueView } from "../detail/issue-view";
import { SurfaceContext } from "../detail/parts";
import { IssueActionsSkeleton } from "../skeletons";

export default function IssueRoute() {
  const workspace = useWorkspace();
  const { key = "" } = useParams({ strict: false });
  const { data: issue, isPlaceholderData: partial, isPending } = useIssue(workspace.id, key);
  const { data: project, isPending: searching } = useProjectDetail(issue?.project_id);

  const crumbs = [
    ...(project
      ? [
          {
            id: project.id,
            node: (
              <Link
                to="/w/$slug/p/$projectKey"
                params={{ slug: workspace.slug, projectKey: project.key }}
                className="flex items-center gap-1.5"
              >
                <ProjectIcon project={project} />
                <span className="truncate">{project.name}</span>
              </Link>
            ),
          },
        ]
      : []),
    ...(issue?.parent
      ? [
          {
            id: issue.parent.id,
            node: (
              <Link
                to="/w/$slug/issue/$key"
                params={{ slug: workspace.slug, key: issue.parent.key }}
                title={issue.parent.title}
              >
                {issue.parent.key}
              </Link>
            ),
          },
        ]
      : []),
  ];

  return (
    <SurfaceContext value="page">
      <TopBar
        title={issue?.key ?? t("common.nav.issue")}
        heading={false}
        crumbs={crumbs}
        unplaced={isPending || (issue !== undefined && searching)}
        actions={
          issue ? (
            <IssueActions issue={issue} disabled={partial} />
          ) : (
            isPending && <IssueActionsSkeleton />
          )
        }
      />
      <IssueView workspaceId={workspace.id} issueRef={key} />
    </SurfaceContext>
  );
}
