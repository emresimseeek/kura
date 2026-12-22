import { Link } from "@tanstack/react-router";
import { Maximize2, X } from "lucide-react";
import { useEffect, useRef } from "react";
import { useIssue } from "@/api/issues";
import { useProjectDetail } from "@/api/projects";
import { IconButton } from "@/components/icon-button";
import { Actions } from "@/components/layout";
import { ProjectIcon } from "@/components/project-icon";
import { Button } from "@/components/ui/button";
import { useWorkspace } from "@/features/shell";
import { useShortcut } from "@/hooks/use-shortcut";
import { t } from "@/i18n";
import { surfaceOf } from "../actions/current";
import { focusIssue } from "../selection";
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
        {...surfaceOf(issue?.id)}
        tabIndex={-1}
        aria-label={t("issues.panel.label", { key: issue?.key ?? issueRef })}
        // As wide as its content needs for a gutter of 24 px, and its own line.
        // From 1400 px on it takes a place of its own beside the screen, below that it lies above it.
        className="content-area fixed inset-y-0 right-0 z-40 flex w-full flex-col border-l bg-background shadow-lg focus-visible:ring-0 md:w-[calc(36rem+1px)] min-[1400px]:static min-[1400px]:z-auto min-[1400px]:shrink-0 min-[1400px]:shadow-none"
      >
        <div data-edges="" className="flex h-11 shrink-0 items-center gap-2 border-b px-(--gutter)">
          {project && <ProjectIcon project={project} />}
          <span className="truncate font-medium tabular-nums">
            {issue?.key ?? t("common.nav.issue")}
          </span>
          <Actions>
            {issue && (
              <>
                <IssueActions issue={issue} />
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
        <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain pb-8">
          <IssueView workspaceId={workspace.id} issueRef={issueRef} />
        </div>
      </aside>
    </SurfaceContext>
  );
}
