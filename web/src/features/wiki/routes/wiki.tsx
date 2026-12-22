import { Navigate, useParams } from "@tanstack/react-router";
import { ListTree } from "lucide-react";
import { useState } from "react";
import { usePage, usePages, useSpaces } from "@/api/wiki";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { ListSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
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
import { wikiName } from "../page-bar";
import { PageTree } from "../page-tree";
import { PageView } from "../page-view";
import { usePageLink, useWiki, WikiContext, type WikiSpace } from "../space";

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
  const title = wikiName(project?.id);

  if (!spaceId) {
    return (
      <>
        <TopBar title={title} />
        {spaces.isPending && <ListSkeleton />}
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
      <div className="flex h-full min-h-0">
        <div
          className={
            pageId
              ? "flex w-[calc(14rem+2*var(--gutter))] shrink-0 flex-col border-r max-lg:hidden"
              : "flex w-[calc(14rem+2*var(--gutter))] shrink-0 flex-col border-r max-lg:w-full max-lg:border-r-0"
          }
        >
          <PageTree currentId={pageId} />
        </div>
        <div
          className={
            pageId
              ? "@container relative min-w-0 flex-1 overflow-y-auto"
              : "min-w-0 flex-1 max-lg:hidden"
          }
        >
          {pageId ? (
            <PageView
              pageId={pageId}
              treeButton={
                <Button
                  variant="ghost"
                  size="sm"
                  // Without its text it is as wide as the icons beside it.
                  className="lg:hidden @max-xl:w-7 @max-xl:px-0 @max-xl:[--pull:6px]"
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
          // Otherwise the first button is chosen and shows its tooltip.
          onOpenAutoFocus={(event) => {
            event.preventDefault();
            if (event.currentTarget instanceof HTMLElement) event.currentTarget.focus();
          }}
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
  if (page.isPending) return null;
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
