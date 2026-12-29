import { Outlet, useParams } from "@tanstack/react-router";
import { useEffect, useState } from "react";
import { useProjects } from "@/api/projects";
import { canWriteWorkspace } from "@/api/workspaces";
import { DialogPart } from "@/components/part-boundary";
import { IssuePanelHost, openNewIssue, UndoHost } from "@/features/issues";
import { CompletionHost } from "@/features/standards";
import { useShortcut } from "@/hooks/use-shortcut";
import { lazyPart } from "@/lib/lazy-part";
import { CommandPalette } from "./command-palette";
import { Frame } from "./frame";
import { GoToShortcuts } from "./go-to";
import { serveOpenReportDialog } from "./open-report";
import { useWorkspace, WorkspaceScope } from "./scope";
import { Sidebar } from "./sidebar";
import { useVisits } from "./visit";

const ReportDialog = lazyPart(() => import("./report-dialog"));

export default function WorkspaceLayout() {
  return (
    <WorkspaceScope>
      <WorkspaceShell />
    </WorkspaceScope>
  );
}

function WorkspaceShell() {
  const workspace = useWorkspace();
  const { projectKey } = useParams({ strict: false });
  const projects = useProjects(workspace.id);
  const [paletteOpen, setPaletteOpen] = useState(false);
  const [reportLoaded, setReportLoaded] = useState(false);
  const [reportOpen, setReportOpen] = useState(false);
  const canWrite = canWriteWorkspace(workspace);
  useVisits(workspace.id);

  const openReport = () => {
    setReportLoaded(true);
    setReportOpen(true);
  };

  useEffect(
    () =>
      serveOpenReportDialog(() => {
        setReportLoaded(true);
        setReportOpen(true);
      }),
    [],
  );

  const newIssue = (title?: string) => {
    const project = projects.data?.find((item) => item.key === projectKey);
    void openNewIssue({ projectId: project?.id, title });
  };

  useShortcut("palette", () => setPaletteOpen((open) => !open));
  useShortcut("newIssue", () => newIssue(), { enabled: canWrite });

  return (
    <>
      <Frame
        sidebar={
          <Sidebar
            onSearch={() => setPaletteOpen(true)}
            onNewIssue={() => newIssue()}
            onReport={openReport}
          />
        }
        onNewIssue={canWrite ? () => newIssue() : undefined}
        aside={<IssuePanelHost />}
      >
        {/* Another workspace starts with fresh screens. */}
        <Outlet key={workspace.id} />
      </Frame>
      <GoToShortcuts />
      <CompletionHost />
      <UndoHost />
      <CommandPalette open={paletteOpen} onOpenChange={setPaletteOpen} onNewIssue={newIssue} />
      {reportLoaded && (
        <DialogPart
          onClose={() => {
            setReportOpen(false);
            setReportLoaded(false);
          }}
        >
          <ReportDialog open={reportOpen} onOpenChange={setReportOpen} />
        </DialogPart>
      )}
    </>
  );
}
