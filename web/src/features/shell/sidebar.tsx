import { Link } from "@tanstack/react-router";
import { Plus, SquarePen, Trash2 } from "lucide-react";
import { useState } from "react";
import { useWorkspaceAccess } from "@/api/members";
import { useNeedsYouCount } from "@/api/needs-you";
import { useUnreadHereCount } from "@/api/notifications";
import { useProjects } from "@/api/projects";
import { ErrorState } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { LogoMark } from "@/components/logo";
import { t } from "@/i18n";
import { CreateProjectDialog } from "./create-dialogs";
import {
  MainNav,
  ProjectRows,
  ProjectRowsSkeleton,
  projectsHead,
  sidebarFoot,
  sidebarHead,
} from "./main-nav";
import { navItem } from "./nav-item";
import { PinnedList, useIsPinOpen } from "./pinned";
import { useWorkspace } from "./scope";
import { SidebarNav } from "./sidebar-nav";
import { UserMenu } from "./user-menu";
import { WorkspaceSwitcher } from "./workspace-switcher";

interface SidebarProps {
  onSearch: () => void;
  onNewIssue: () => void;
}

export function Sidebar({ onSearch, onNewIssue }: SidebarProps) {
  const workspace = useWorkspace();
  const access = useWorkspaceAccess(workspace);
  const params = { slug: workspace.slug };
  const unread = useUnreadHereCount(workspace.id);
  const waiting = useNeedsYouCount(workspace.id);
  const isPinOpen = useIsPinOpen();

  return (
    <>
      <div className={sidebarHead}>
        <LogoMark />
        <div className="min-w-0 flex-1">
          <WorkspaceSwitcher />
        </div>
        {access.write && (
          <IconButton
            variant="outline"
            label={t("common.palette.newIssue")}
            shortcut="newIssue"
            onClick={onNewIssue}
          >
            <SquarePen aria-hidden="true" />
          </IconButton>
        )}
      </div>
      <SidebarNav label={t("common.nav.main")}>
        <MainNav
          slug={workspace.slug}
          unread={unread}
          waiting={waiting}
          wiki={access.limited === undefined ? undefined : !access.limited}
          isPinOpen={isPinOpen}
          onSearch={onSearch}
        />
        <PinnedList />
        <ProjectList isPinOpen={isPinOpen} />
      </SidebarNav>
      <div className={sidebarFoot}>
        <Link to="/w/$slug/trash" params={params} className={navItem}>
          <Trash2 aria-hidden="true" />
          {t("common.nav.trash")}
        </Link>
        <UserMenu />
      </div>
    </>
  );
}

function ProjectList({ isPinOpen }: { isPinOpen: boolean }) {
  const workspace = useWorkspace();
  const access = useWorkspaceAccess(workspace);
  const projects = useProjects(workspace.id);
  const [creating, setCreating] = useState(false);

  return (
    <section className="mt-4">
      <div className={projectsHead}>
        <h2 className="font-medium text-muted-foreground text-xs">
          <Link
            to="/w/$slug/projects"
            params={{ slug: workspace.slug }}
            className="rounded-sm outline-none hover:text-foreground hover:underline focus-visible:ring-2 focus-visible:ring-ring data-[status=active]:text-foreground"
          >
            {t("common.nav.projects")}
          </Link>
        </h2>
        {access.writeShared && (
          <IconButton
            size="icon-xs"
            edge="end"
            className="ml-auto text-muted-foreground"
            label={t("common.project.new")}
            onClick={() => setCreating(true)}
          >
            <Plus aria-hidden="true" />
          </IconButton>
        )}
      </div>
      {projects.isPending && <ProjectRowsSkeleton />}
      {projects.isError && (
        <ErrorState
          error={projects.error}
          onRetry={() => void projects.refetch()}
          className="py-4"
        />
      )}
      {projects.data?.length === 0 && (
        <p className="px-2 py-1 text-muted-foreground text-xs">{t("common.project.emptyTitle")}</p>
      )}
      {projects.data && (
        <ProjectRows slug={workspace.slug} projects={projects.data} isPinOpen={isPinOpen} />
      )}
      <CreateProjectDialog open={creating} onOpenChange={setCreating} />
    </section>
  );
}
