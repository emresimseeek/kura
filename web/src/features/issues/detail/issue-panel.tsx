import { Link } from "@tanstack/react-router";
import { Maximize2, X } from "lucide-react";
import { useEffect, useRef } from "react";
import { useIssue } from "@/api/issues";
import { useProjectDetail } from "@/api/projects";
import { IconButton } from "@/components/icon-button";
import { ProjectIcon } from "@/components/project-icon";
import { Button } from "@/components/ui/button";
import { useWorkspace } from "@/features/shell";
import { useShortcut } from "@/hooks/use-shortcut";
import { t } from "@/i18n";
import { focusIssue } from "../selection";
import { IssueActions } from "./issue-actions";
import { canEditIssue, IssueView } from "./issue-view";
import { SurfaceContext } from "./parts";

/**
 * An issue beside the current screen. The screen stays usable, so this is no dialog. The focus
 * comes here when the panel opens and goes back to the list when it closes.
 */
export default function IssuePanel({
  issueRef,
  onClose,
}: {
  issueRef: string;
  onClose: () => void;
}) {
  const workspace = useWorkspace();
  const issue = useIssue(workspace.id, issueRef).data;
  const project = useProjectDetail(issue?.project_id).data;
  const panel = useRef<HTMLElement>(null);
  const opened = useRef<string>(undefined);
  useEffect(() => {
    opened.current = issue?.id;
  }, [issue?.id]);

  useEffect(() => {
    const before = document.activeElement;
    panel.current?.focus({ preventScroll: true });
    return () => {
      if (opened.current && focusIssue(opened.current)) return;
      if (before instanceof HTMLElement && before.isConnected) before.focus();
    };
  }, []);

  useShortcut("close", onClose);

  return (
    <SurfaceContext value="panel">
      <aside
        ref={panel}
        tabIndex={-1}
        aria-label={t("issues.panel.label", { key: issue?.key ?? issueRef })}
        className="fixed inset-y-0 right-0 z-40 flex w-full max-w-2xl flex-col border-l bg-background shadow-lg outline-none"
      >
        <div className="flex h-11 shrink-0 items-center gap-1 border-b px-3">
          {project && <ProjectIcon project={project} />}
          <span className="mr-auto truncate pl-1 font-medium tabular-nums">
            {issue?.key ?? t("common.nav.issue")}
          </span>
          {issue && (
            <>
              <IssueActions
                issue={issue}
                editable={canEditIssue(issue, project)}
                onTrashed={onClose}
              />
              <Button asChild variant="ghost" size="icon-sm">
                <Link
                  to="/w/$slug/issue/$key"
                  params={{ slug: workspace.slug, key: issue.key }}
                  aria-label={t("issues.panel.openPage")}
                  title={t("issues.panel.openPage")}
                >
                  <Maximize2 aria-hidden="true" />
                </Link>
              </Button>
            </>
          )}
          <IconButton label={t("common.close")} shortcut="close" onClick={onClose}>
            <X aria-hidden="true" />
          </IconButton>
        </div>
        <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain">
          <IssueView workspaceId={workspace.id} issueRef={issueRef} />
        </div>
      </aside>
    </SurfaceContext>
  );
}
