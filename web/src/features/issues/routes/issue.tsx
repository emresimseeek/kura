import { Link, useParams } from "@tanstack/react-router";
import { useIssue } from "@/api/issues";
import { useProjectDetail } from "@/api/projects";
import { ProjectIcon } from "@/components/project-icon";
import { TopBar, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { IssueActions } from "../detail/issue-actions";
import { canEditIssue, IssueView } from "../detail/issue-view";
import { SurfaceContext } from "../detail/parts";

export default function IssueRoute() {
  const workspace = useWorkspace();
  const { key = "" } = useParams({ strict: false });
  const issue = useIssue(workspace.id, key).data;
  const project = useProjectDetail(issue?.project_id).data;

  const crumbs = [
    ...(project
      ? [
          {
            id: project.id,
            node: (
              <Link
                to="/w/$slug/p/$projectKey/board"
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
        actions={issue && <IssueActions issue={issue} editable={canEditIssue(issue, project)} />}
      />
      <IssueView workspaceId={workspace.id} issueRef={key} />
    </SurfaceContext>
  );
}
