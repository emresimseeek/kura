import { useQuery } from "@tanstack/react-query";
import { useParams } from "@tanstack/react-router";
import { MessageSquarePlus, Plus, Sparkles, SquarePen, Trash2 } from "lucide-react";
import { accountQuery } from "@/api/account";
import { instanceQuery } from "@/api/instance";
import { projectsQuery } from "@/api/projects";
import { canManageWorkspace, canWriteWorkspace } from "@/api/workspaces";
import { ScrollArea } from "@/components/layout";
import { LogoMark } from "@/components/logo";
import { Allowed, Blank, Line, Loading, range, Waiting, widthOf } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { AuthShell } from "@/features/auth/shell";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import {
  MainNav,
  NavRowSkeleton,
  PinnedSkeleton,
  ProjectRows,
  ProjectRowsSkeleton,
  projectsHead,
  sidebarFoot,
  sidebarHead,
} from "./main-nav";
import { navItem } from "./nav-item";
import {
  projectDoneClass,
  projectDueClass,
  projectHandleClass,
  projectKeyClass,
  projectNameClass,
  projectRecentClass,
  projectRowClass,
} from "./projects-row";
import { useKnownWorkspace } from "./scope";
import { SidebarNav } from "./sidebar-nav";
import { TopBar } from "./top-bar";

/** The sidebar of a workspace while it is not known who sees it. */
export function SidebarSkeleton() {
  const { slug = "" } = useParams({ strict: false });
  const workspace = useKnownWorkspace();
  const showStar = useQuery({ ...accountQuery, enabled: false }).data?.show_github_star;
  const showReports = useQuery({ ...instanceQuery, enabled: false }).data?.reports_enabled;
  const projects = useQuery({
    ...projectsQuery(workspace?.id ?? ""),
    enabled: workspace !== undefined,
  }).data;

  return (
    <>
      <div className={sidebarHead}>
        <LogoMark />
        <Waiting className="flex h-8 min-w-0 flex-1 items-center gap-2 px-2">
          <Skeleton className="size-5 rounded-sm" />
          <Line width={96} />
        </Waiting>
        {(!workspace || canWriteWorkspace(workspace)) && (
          <Blank>
            <Button variant="outline" size="icon-sm">
              <SquarePen aria-hidden="true" />
            </Button>
          </Blank>
        )}
      </div>
      <SidebarNav label={t("common.nav.main")}>
        <MainNav
          slug={slug}
          wiki={workspace && canManageWorkspace(workspace) ? true : undefined}
          isPinOpen={false}
        />
        <PinnedSkeleton slug={slug} />
        <section className="mt-4">
          <div className={projectsHead}>
            <h2 className="font-medium text-muted-foreground text-xs">
              {t("common.nav.projects")}
            </h2>
          </div>
          {projects ? (
            <ProjectRows slug={slug} projects={projects} isPinOpen={false} />
          ) : (
            <ProjectRowsSkeleton />
          )}
        </section>
      </SidebarNav>
      <div className={sidebarFoot}>
        <span className={navItem}>
          <Sparkles aria-hidden="true" />
          {t("common.nav.whatsNew")}
        </span>
        {showReports && (
          <span className={navItem}>
            <MessageSquarePlus aria-hidden="true" />
            {t("common.nav.reportToKura")}
          </span>
        )}
        <span className={navItem}>
          <Trash2 aria-hidden="true" />
          {t("common.nav.trash")}
        </span>
        {showStar && <NavRowSkeleton width={112} />}
        <NavRowSkeleton width={96} />
      </div>
    </>
  );
}

/** All projects of a workspace. */
export function ProjectsScreenSkeleton() {
  const workspace = useKnownWorkspace();
  const manages = workspace && canManageWorkspace(workspace);
  // Members who see only some projects cannot make one. Who that is comes later.
  const canCreate = manages || (workspace && !canWriteWorkspace(workspace) ? false : undefined);
  // Those who can change the order have a handle before each project.
  const sortable = manages ?? true;
  return (
    <>
      <TopBar
        title={t("common.nav.projects")}
        actions={
          <Allowed when={canCreate}>
            <Button inert>
              <Plus aria-hidden="true" />
              {t("common.project.new")}
            </Button>
          </Allowed>
        }
      />
      <ScrollArea tabIndex={-1} className="pb-(--gutter)">
        <Loading className="divide-y border-b">
          {range(6).map((row) => (
            <div key={row} className="flex items-center">
              {sortable && <span className={projectHandleClass} />}
              <span className={cn(projectRowClass, sortable && "pl-1")}>
                <Skeleton className="size-4 shrink-0" />
                <span className={projectNameClass}>
                  <Line width={widthOf(row)} />
                  <Line small width="70%" className="@xl:hidden" />
                </span>
                <span className={projectKeyClass}>
                  <Line small width={36} />
                </span>
                <span className={projectDueClass}>
                  <Line small width={96} />
                </span>
                <span className={projectDoneClass}>
                  <Line small width={72} className="justify-end" />
                </span>
                <span className={projectRecentClass}>
                  <Line small width={72} className="justify-end" />
                </span>
              </span>
            </div>
          ))}
        </Loading>
      </ScrollArea>
    </>
  );
}

/** What a new version brought. */
export function WhatsNewScreenSkeleton() {
  return (
    <>
      <TopBar title={t("common.nav.whatsNew")} />
      <ScrollArea tabIndex={-1} className="pb-(--gutter)">
        <Loading className="max-w-3xl divide-y px-(--gutter) py-6">
          {range(3).map((row) => (
            <div key={row} className="space-y-3 py-6 first:pt-0">
              <div className="flex items-center justify-between gap-4">
                <Line width="45%" />
                <Line small width={112} />
              </div>
              <div className="space-y-2">
                <Line small width="92%" />
                <Line small width="84%" />
                <Line small width="76%" />
              </div>
            </div>
          ))}
        </Loading>
      </ScrollArea>
    </>
  );
}

/** Who a person or an agent is. */
export function UserScreenSkeleton() {
  return (
    <AuthShell
      picture={
        <Loading className="mx-auto">
          <Skeleton className="size-16 rounded-full" />
        </Loading>
      }
      title={
        <Waiting>
          <Line width={160} className="h-7 justify-center" />
        </Waiting>
      }
      description={
        <Waiting>
          <Line width={64} className="justify-center" />
        </Waiting>
      }
    >
      <Button variant="outline" inert>
        {t("common.notFound.home")}
      </Button>
    </AuthShell>
  );
}
