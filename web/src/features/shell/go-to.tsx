import { type LinkProps, useNavigate, useParams } from "@tanstack/react-router";
import { useWorkspaceAccess } from "@/api/members";
import { useProjects } from "@/api/projects";
import { useShortcut } from "@/hooks/use-shortcut";
import type { ShortcutId } from "@/lib/shortcuts";
import { projectViews } from "./project-views";
import { useWorkspace } from "./scope";

/** The sequences that start with G. Those for the views of a project need an open project. */
export function GoToShortcuts() {
  const workspace = useWorkspace();
  const access = useWorkspaceAccess(workspace);
  const { projectKey } = useParams({ strict: false });
  const project = useProjects(workspace.id).data?.find((item) => item.key === projectKey);
  // The router fills a page that is not named here with the one that is open, which may be of another wiki.
  const params = { slug: workspace.slug, pageId: undefined };

  return (
    <>
      <GoTo id="goHome" to="/w/$slug" params={params} />
      <GoTo id="goProjects" to="/w/$slug/projects" params={params} />
      <GoTo id="goInbox" to="/w/$slug/inbox" params={params} />
      <GoTo id="goNeedsYou" to="/w/$slug/needs-you" params={params} />
      <GoTo id="goConversations" to="/w/$slug/conversations" params={params} />
      <GoTo id="goMyIssues" to="/w/$slug/my-issues" params={params} />
      <GoTo id="goAllIssues" to="/w/$slug/issues" params={params} />
      <GoTo id="goActivity" to="/w/$slug/activity" params={params} />
      {!project && access.limited === false && (
        <GoTo id="goWiki" to="/w/$slug/wiki/{-$pageId}" params={params} />
      )}
      {project &&
        projectViews(project).map((view) => (
          <GoTo
            key={view.shortcut}
            id={view.shortcut}
            to={view.to}
            params={{ ...params, projectKey: project.key }}
          />
        ))}
    </>
  );
}

function GoTo({ id, to, params }: { id: ShortcutId } & Pick<LinkProps, "to" | "params">) {
  const navigate = useNavigate();
  useShortcut(id, () => void navigate({ to, params } as LinkProps));
  return null;
}
