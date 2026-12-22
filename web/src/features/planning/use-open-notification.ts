import { useNavigate } from "@tanstack/react-router";
import { useMarkRead } from "@/api/planning";
import type { Notification } from "@/api/types";
import { openIssue } from "@/features/issues";
import { useWorkspace } from "@/features/shell";

/** Marks a notification as read and opens what it is about. */
export function useOpenNotification(): (item: Notification) => void {
  const here = useWorkspace();
  const mark = useMarkRead();
  const navigate = useNavigate();
  return (item) => {
    if (item.read_at === null) mark.mutate({ ids: [item.id] });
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
