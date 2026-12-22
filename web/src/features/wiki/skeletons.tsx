import { useParams } from "@tanstack/react-router";
import { Bell, Ellipsis, History, ListTree, Plus } from "lucide-react";
import { canWriteProject } from "@/api/projects";
import { canWriteWorkspace } from "@/api/workspaces";
import { ScrollArea, Section, SplitPage } from "@/components/layout";
import {
  Allowed,
  Line,
  Loading,
  range,
  TextSkeleton,
  Waiting,
  widthOf,
} from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { useKnownProject, useKnownWorkspace } from "@/features/shell/scope";
import { TopBar } from "@/features/shell/top-bar";
import { t } from "@/i18n";
import {
  pageColumnClass,
  statusLineClass,
  statusTextClass,
  treeButtonClass,
  treeColumnClass,
  treeHeadClass,
  treeListClass,
  treeNameClass,
  treeNavClass,
  treeRowClass,
  wikiName,
} from "./measures";

/** Whether the wiki in the address can be changed. Undefined as long as that is not known. */
function useCanWrite(): boolean | undefined {
  const { projectKey } = useParams({ strict: false });
  const workspace = useKnownWorkspace();
  const project = useKnownProject();
  if (projectKey) return project && canWriteProject(project);
  return workspace && canWriteWorkspace(workspace);
}

/** The pages in the list. Compare TreeItem. */
export function TreeRowsSkeleton() {
  return (
    <Loading className={treeListClass}>
      {range(7).map((row) => (
        <div key={row} className={treeRowClass}>
          <span className="size-6 shrink-0" />
          <span className={treeNameClass}>
            <Skeleton className="size-4" />
            <Line width={widthOf(row, 35, 75)} className="flex-1" />
          </span>
        </div>
      ))}
    </Loading>
  );
}

/** Compare PageTree. */
function TreeSkeleton() {
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div data-edges="" className={treeHeadClass}>
        <h2 className="min-w-0 flex-1 truncate font-medium">{t("wiki.tree.title")}</h2>
        <Allowed when={useCanWrite()}>
          <Button variant="ghost" size="icon-sm" edge="end">
            <Plus aria-hidden="true" />
          </Button>
        </Allowed>
      </div>
      <ScrollArea tabIndex={-1}>
        <div data-edges="" className={treeNavClass}>
          <TreeRowsSkeleton />
        </div>
      </ScrollArea>
    </div>
  );
}

/** The buttons of an open page, after the one for the list. Compare PageBar. */
export function PageActionsSkeleton() {
  const canWrite = useCanWrite();
  return (
    <>
      {[Bell, History].map((Icon) => (
        <Button key={Icon.displayName} variant="ghost" size="icon-sm" inert>
          <Icon aria-hidden="true" />
        </Button>
      ))}
      <Allowed when={canWrite}>
        <Button variant="ghost" size="icon-sm" inert>
          <Ellipsis aria-hidden="true" />
        </Button>
      </Allowed>
    </>
  );
}

/** An open page: its icon and title, who changed it, its text and the outline. Compare PageView. */
export function PageSkeleton() {
  return (
    <SplitPage sideWhenWide side={<OutlineSkeleton />}>
      <div className="min-w-0">
        <Loading className="flex items-start">
          <Skeleton className="mt-2 mr-2 size-4 shrink-0" />
          <span className="flex h-8 min-w-0 flex-1 items-center">
            <Skeleton className="h-5 w-2/5" />
          </span>
        </Loading>
        <div className={statusLineClass}>
          <Waiting className={statusTextClass}>
            <Line small width={200} />
          </Waiting>
        </div>
        <TextSkeleton lines={10} />
      </div>
    </SplitPage>
  );
}

function OutlineSkeleton() {
  return (
    <Section title={t("wiki.outline.title")}>
      <Waiting>
        {range(5).map((row) => (
          <Line key={row} width={widthOf(row)} className="h-7" />
        ))}
      </Waiting>
    </Section>
  );
}

/** The wiki of the workspace or a project: the list of pages, with a page or without. */
export function WikiScreenSkeleton() {
  const { pageId, projectKey } = useParams({ strict: false });
  return <WikiPicture withPage={pageId !== undefined} inProject={projectKey !== undefined} />;
}

/** Where a link leads that names a page but not its wiki. */
export function PageLinkScreenSkeleton() {
  return <WikiPicture withPage inProject />;
}

function WikiPicture({ withPage, inProject }: { withPage: boolean; inProject: boolean }) {
  return (
    <>
      <TopBar
        title={wikiName(inProject)}
        heading={!withPage}
        unplaced={withPage}
        actions={
          withPage && (
            <>
              <Button variant="ghost" size="sm" className={treeButtonClass} inert>
                <ListTree aria-hidden="true" />
                <span className="@max-xl:sr-only">{t("wiki.tree.title")}</span>
              </Button>
              <PageActionsSkeleton />
            </>
          )
        }
      />
      <div className="flex min-h-0 flex-1">
        <div className={treeColumnClass(withPage)}>
          <TreeSkeleton />
        </div>
        <div className={pageColumnClass(withPage)}>{withPage && <PageSkeleton />}</div>
      </div>
    </>
  );
}
