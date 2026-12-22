import { useNavigate } from "@tanstack/react-router";
import { useMarkRead } from "@/api/planning";
import type { Notification } from "@/api/types";
import { useWorkspaces } from "@/api/workspaces";
import { openIssue } from "@/features/issues";
import { useWorkspace } from "@/features/shell";
import { gitNotice } from "./notification-text";

/** Marks a notification as read and opens what it is about. */
export function useOpenNotification(): (item: Notification) => void {
  const here = useWorkspace();
  const { data: workspaces = [] } = useWorkspaces();
  const mark = useMarkRead();
  const navigate = useNavigate();
  return (item) => {
    if (item.read_at === null) mark.mutate({ ids: [item.id] });
    const git = gitNotice(item);
    if (git) {
      const place = workspaces.find((workspace) => workspace.id === git.workspace_id);
      if (place) void navigate({ to: "/settings/w/$slug/github", params: { slug: place.slug } });
      return;
    }
    if (item.details) {
      void navigate({ to: "/settings/admin/system" });
      return;
    }
    const { issue_id: issue, page_id: page, workspace_id: workspaceId } = item.event;
    if (issue && workspaceId === here.id) openIssue(issue);
    else if (issue) void navigate({ to: "/i/$ref", params: { ref: issue } });
    else if (page) void navigate({ to: "/p/$id", params: { id: page } });
  };
}
