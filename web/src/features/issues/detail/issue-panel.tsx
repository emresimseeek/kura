import { Link } from "@tanstack/react-router";
import { Maximize2, X } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { useIssue } from "@/api/issues";
import { useProjectDetail } from "@/api/projects";
import { IconButton } from "@/components/icon-button";
import { Actions } from "@/components/layout";
import { ProjectIcon } from "@/components/project-icon";
import { Button } from "@/components/ui/button";
import { useWorkspace } from "@/features/shell";
import { useShortcut } from "@/hooks/use-shortcut";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { surfaceOf } from "../actions/current";
import { issuePanelClass, issuePanelHeadClass } from "../measures";
import { useIssuePanelMotion } from "../panel-motion";
import { focusIssue } from "../selection";
import { issuePanelEntry, panelWaited } from "../skeletons";
import { IssueActions } from "./issue-actions";
import { IssueView } from "./issue-view";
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
  const { data: issue, isPlaceholderData: partial } = useIssue(workspace.id, issueRef);
  const project = useProjectDetail(issue?.project_id).data;
  // It stands already, only grey, so it does not come in once more.
  const [waited] = useState(panelWaited);
  const panel = useRef<HTMLElement>(null);
  useIssuePanelMotion(panel);
  const opened = useRef<string>(undefined);
  useEffect(() => {
    opened.current = issue?.id;
  }, [issue?.id]);

  useEffect(() => {
    const before = document.activeElement;
    panel.current?.focus({ preventScroll: true });
    return () => {
      if (opened.current && focusIssue(opened.current, { preventScroll: true })) return;
      if (before instanceof HTMLElement && before.isConnected) before.focus();
    };
  }, []);

  useShortcut("close", onClose);

  return (
    <SurfaceContext value="panel">
      <aside
        ref={panel}
        {...surfaceOf(issue?.id)}
        tabIndex={-1}
        aria-label={t("issues.panel.label", { key: issue?.key ?? issueRef })}
        // From 1420 px on it takes a place of its own beside the screen, where it leaves that enough
        // for its medium layout. Below that it lies above it, and on a phone it fills the window.
        className={cn(issuePanelClass, !waited && issuePanelEntry)}
      >
        <div data-edges="" className={issuePanelHeadClass}>
          {project && <ProjectIcon project={project} />}
          <span className="truncate font-medium tabular-nums">
            {issue?.key ?? t("common.nav.issue")}
          </span>
          <Actions>
            {issue && (
              <>
                <IssueActions issue={issue} disabled={partial} />
                {/* What concerns the panel stands apart from what concerns the issue. */}
                <Button asChild variant="ghost" size="icon-sm" className="ml-3">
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
          </Actions>
        </div>
        <IssueView workspaceId={workspace.id} issueRef={issueRef} />
      </aside>
    </SurfaceContext>
  );
}
