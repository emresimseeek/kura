import { useParams } from "@tanstack/react-router";
import { PanelLeft } from "lucide-react";
import { useState } from "react";
import { useSpaces } from "@/api/wiki";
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
import { PageTree } from "../page-tree";
import { PageView } from "../page-view";
import { WikiContext, type WikiSpace } from "../space";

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
  const title = t("common.nav.wiki");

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
      {/* A page has its own h1. */}
      <TopBar
        title={title}
        heading={!pageId}
        actions={
          pageId && (
            <Button
              variant="outline"
              size="sm"
              className="lg:hidden"
              onClick={() => setDrawer(here)}
            >
              <PanelLeft aria-hidden="true" />
              {t("wiki.tree.title")}
            </Button>
          )
        }
      />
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
            pageId ? "min-w-0 flex-1 overflow-y-auto pb-8" : "min-w-0 flex-1 max-lg:hidden"
          }
        >
          {pageId ? (
            <PageView pageId={pageId} />
          ) : (
            <EmptyState
              title={t("wiki.space.select")}
              description={t("wiki.space.selectDescription")}
            />
          )}
        </div>
      </div>
      <Sheet open={drawer === here} onOpenChange={(open) => setDrawer(open ? here : null)}>
        <SheetContent side="left" className="w-72 gap-0 p-0">
          <SheetHeader className="sr-only">
            <SheetTitle>{t("wiki.tree.title")}</SheetTitle>
            <SheetDescription>{t("wiki.tree.title")}</SheetDescription>
          </SheetHeader>
          <div className="flex min-h-0 flex-1 flex-col pt-10">
            <PageTree currentId={pageId} />
          </div>
        </SheetContent>
      </Sheet>
    </WikiContext>
  );
}
