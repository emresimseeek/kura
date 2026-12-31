import { Navigate, useParams } from "@tanstack/react-router";
import { ListTree } from "lucide-react";
import { useState } from "react";
import { usePage, usePages, useSpaces } from "@/api/wiki";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { Button } from "@/components/ui/button";
import { focusContent } from "@/components/ui/return-focus";
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from "@/components/ui/sheet";
import { TopBar, useOptionalProject, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { useLastPage } from "../last-page";
import { pageColumnClass, treeButtonClass, wikiName } from "../measures";
import { PageTree } from "../page-tree";
import { PageView } from "../page-view";
import { WikiScreenSkeleton } from "../skeletons";
import { usePageLink, useWiki, WikiContext, type WikiSpace } from "../space";
import { TreeColumn } from "../tree-column";

export default function WikiRoute() {
  const workspace = useWorkspace();
  const project = useOptionalProject();
  const { pageId } = useParams({ strict: false });
  const spaces = useSpaces(workspace.id);
  // The drawer belongs to the page it was opened on, so following a link closes it.
  const [drawer, setDrawer] = useState<string | null>(null);
  const here = pageId ?? "";

  const shared = spaces.data?.find((space) => space.project_id === null);
  const spaceId = project ? project.space_id : shared?.id;
  const title = wikiName(project !== null);

  if (!spaceId && spaces.isPending) return <WikiScreenSkeleton />;
  if (!spaceId) {
    return (
      <>
        <TopBar title={title} />
        {spaces.isError && (
          <ErrorState error={spaces.error} onRetry={() => void spaces.refetch()} />
        )}
        {spaces.data && (
          <EmptyState
            title={t("wiki.space.none")}
            description={project ? undefined : t("wiki.space.noneShared")}
          />
        )}
      </>
    );
  }

  const value: WikiSpace = {
    spaceId,
    workspaceId: workspace.id,
    slug: workspace.slug,
    projectId: project?.id,
    projectKey: project?.key,
    // Visitors get nothing of an archived project, whatever its switch says.
    isPublic:
      (!project || project.archived_at === null) &&
      spaces.data?.find((space) => space.id === spaceId)?.public_wiki,
    canWrite: project
      ? project.access !== "read" && project.archived_at === null
      : workspace.role !== "viewer",
    canManage: project
      ? project.access === "manage"
      : workspace.role === "owner" || workspace.role === "admin",
    standardsOn: (project ?? workspace).standards_enabled,
  };

  return (
    <WikiContext value={value}>
      {!pageId && <TopBar title={title} />}
      <div className="flex min-h-0 flex-1 print:block">
        <TreeColumn withPage={pageId !== undefined}>
          <PageTree currentId={pageId} />
        </TreeColumn>
        <div className={pageColumnClass(pageId !== undefined)}>
          {pageId ? (
            <PageView
              pageId={pageId}
              treeButton={
                <Button
                  variant="ghost"
                  size="sm"
                  className={treeButtonClass}
                  onClick={() => setDrawer(here)}
                >
                  <ListTree aria-hidden="true" />
                  <span className="@max-xl:sr-only">{t("wiki.tree.title")}</span>
                </Button>
              }
            />
          ) : (
            <Start />
          )}
        </div>
      </div>
      <Sheet open={drawer === here} onOpenChange={(open) => setDrawer(open ? here : null)}>
        <SheetContent
          side="left"
          showCloseButton={false}
          className="w-72 gap-0 p-0"
          onOpenAutoFocus={focusContent}
        >
          <SheetHeader className="sr-only">
            <SheetTitle>{t("wiki.tree.title")}</SheetTitle>
            <SheetDescription>{t("wiki.tree.title")}</SheetDescription>
          </SheetHeader>
          <PageTree currentId={pageId} />
        </SheetContent>
      </Sheet>
    </WikiContext>
  );
}

/** Beside the list a wiki goes on with the page read last. On a phone the list is the start. */
function Start() {
  const wiki = useWiki();
  const last = useLastPage(wiki.spaceId);
  const beside = window.matchMedia("(min-width: 64rem)").matches;
  return last && beside ? <LastPage id={last} /> : <Welcome />;
}

/** Asks for the page first, because it may be gone or no longer open to this person. */
function LastPage({ id }: { id: string }) {
  const wiki = useWiki();
  const link = usePageLink();
  const page = usePage(id);
  // What the browser kept may be from before the page went to the trash.
  if (page.isPending || page.isFetching) return null;
  const there = page.data?.space_id === wiki.spaceId && page.data.deleted_at === null;
  return there ? <Navigate {...link(id)} replace /> : <Welcome />;
}

function Welcome() {
  const wiki = useWiki();
  const pages = usePages(wiki.spaceId, true);
  // An empty wiki says so in the list, with the button for the first page.
  if (pages.data?.length === 0) return null;
  return (
    <EmptyState title={t("wiki.space.select")} description={t("wiki.space.selectDescription")} />
  );
}
