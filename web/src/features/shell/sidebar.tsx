import { Link, useParams } from "@tanstack/react-router";
import {
  BookOpen,
  ChevronRight,
  CircleUserRound,
  History,
  House,
  Inbox,
  ListTodo,
  Lock,
  Plus,
  Search,
  Settings,
  SquarePen,
  Trash2,
} from "lucide-react";
import { useId, useState } from "react";
import { useWorkspaceAccess } from "@/api/members";
import { useUnreadCount } from "@/api/notifications";
import { canManageProject, useProjects } from "@/api/projects";
import type { Project } from "@/api/types";
import { ErrorState } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { LogoMark } from "@/components/logo";
import { ProjectIcon } from "@/components/project-icon";
import { ShortcutKeys } from "@/components/shortcut-keys";
import { ListSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { persisted } from "@/lib/persisted";
import { ariaKeys } from "@/lib/shortcuts";
import { cn } from "@/lib/utils";
import { CreateProjectDialog } from "./create-dialogs";
import { navItem } from "./nav-item";
import { besidePin, PinnedList, useIsPinOpen } from "./pinned";
import { projectViews } from "./project-views";
import { useWorkspace } from "./scope";
import { SidebarNav } from "./sidebar-nav";
import { UserMenu } from "./user-menu";
import { WorkspaceSwitcher } from "./workspace-switcher";

/** Which projects were opened or closed by hand. The open project is expanded by itself. */
const expanded = persisted<Record<string, boolean>>("projects", {});

interface SidebarProps {
  onSearch: () => void;
  onNewIssue: () => void;
}

export function Sidebar({ onSearch, onNewIssue }: SidebarProps) {
  const workspace = useWorkspace();
  const access = useWorkspaceAccess(workspace);
  const params = { slug: workspace.slug };
  const unread = useUnreadCount();
  const isPinOpen = useIsPinOpen();

  return (
    <>
      <div className="flex h-11 shrink-0 items-center gap-1 px-5">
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
        <ul className="grid gap-0.5">
          <li>
            <button
              type="button"
              aria-keyshortcuts={ariaKeys("palette")}
              className={navItem}
              onClick={onSearch}
            >
              <Search aria-hidden="true" />
              {t("common.nav.search")}
              <ShortcutKeys id="palette" decorative className="ml-auto" />
            </button>
          </li>
          <li>
            <Link
              to="/w/$slug"
              params={params}
              activeOptions={{ exact: true, includeSearch: false }}
              className={navItem}
            >
              <House aria-hidden="true" />
              {t("common.nav.home")}
            </Link>
          </li>
          <li>
            <Link to="/w/$slug/inbox" params={params} className={navItem}>
              <Inbox aria-hidden="true" />
              {t("common.nav.inbox")}
              {unread > 0 && (
                <span className="ml-auto text-xs tabular-nums">
                  <span aria-hidden="true">{unread > 99 ? "99+" : unread}</span>
                  <span className="sr-only">{t("common.nav.unread", { count: unread })}</span>
                </span>
              )}
            </Link>
          </li>
          <li>
            <Link to="/w/$slug/my-issues" params={params} className={navItem}>
              <CircleUserRound aria-hidden="true" />
              {t("common.nav.myIssues")}
            </Link>
          </li>
          <li>
            <Link to="/w/$slug/issues" params={params} className={besidePin(isPinOpen)}>
              <ListTodo aria-hidden="true" />
              {t("common.nav.allIssues")}
            </Link>
          </li>
          {access.limited === false && (
            <li>
              <Link to="/w/$slug/wiki/{-$pageId}" params={params} className={navItem}>
                <BookOpen aria-hidden="true" />
                {t("common.nav.workspaceWiki")}
              </Link>
            </li>
          )}
          <li>
            <Link to="/w/$slug/activity" params={params} className={navItem}>
              <History aria-hidden="true" />
              {t("common.nav.activity")}
            </Link>
          </li>
        </ul>
        <PinnedList />
        <ProjectList />
      </SidebarNav>
      <div className="mx-3 grid shrink-0 gap-0.5 border-t py-3">
        <Link to="/w/$slug/trash" params={params} className={navItem}>
          <Trash2 aria-hidden="true" />
          {t("common.nav.trash")}
        </Link>
        <UserMenu />
      </div>
    </>
  );
}

function ProjectList() {
  const workspace = useWorkspace();
  const access = useWorkspaceAccess(workspace);
  const projects = useProjects(workspace.id);
  const [creating, setCreating] = useState(false);

  return (
    <section className="mt-4">
      <div className="mb-0.5 flex h-7 items-center px-2">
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
      {projects.isPending && <ListSkeleton rows={3} className="divide-y-0" />}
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
      <ul className="grid grid-cols-1 gap-0.5">
        {projects.data?.map((project) => (
          <ProjectItem key={project.id} project={project} />
        ))}
      </ul>
      <CreateProjectDialog open={creating} onOpenChange={setCreating} />
    </section>
  );
}

function ProjectItem({ project }: { project: Project }) {
  const workspace = useWorkspace();
  const { projectKey } = useParams({ strict: false });
  const states = expanded.use();
  const current = projectKey === project.key;
  const open = states[project.id] ?? current;
  const params = { slug: workspace.slug, projectKey: project.key };
  const listId = useId();
  const isPinOpen = useIsPinOpen();

  return (
    <li>
      <div className="flex items-center gap-1 pr-2">
        <Link
          to="/w/$slug/p/$projectKey"
          params={params}
          // The view below is the open page. The project itself is only marked while closed.
          className={cn(
            navItem,
            open && "data-[status=active]:bg-transparent",
            current && "font-medium text-foreground",
          )}
        >
          <ProjectIcon project={project} />
          <span className="truncate">{project.name}</span>
          {project.visibility === "private" && (
            <Lock aria-label={t("common.project.private")} className="size-3!" />
          )}
        </Link>
        <Button
          variant="ghost"
          size="icon-xs"
          edge="end"
          className="text-muted-foreground"
          aria-expanded={open}
          aria-controls={open ? listId : undefined}
          aria-label={t("common.nav.expand", { name: project.name })}
          onClick={() => expanded.set({ ...states, [project.id]: !open })}
        >
          <ChevronRight
            aria-hidden="true"
            className={cn("transition-transform", open && "rotate-90")}
          />
        </Button>
      </div>
      {open && (
        <ul id={listId} className="mt-0.5 mb-1 ml-4 grid gap-0.5 border-l pl-2">
          {projectViews(project).map((view) => (
            <li key={view.to}>
              <Link to={view.to} params={params} className={besidePin(isPinOpen)}>
                <view.icon aria-hidden="true" />
                {t(view.label)}
              </Link>
            </li>
          ))}
          {canManageProject(project) && (
            <li>
              <Link
                to="/settings/w/$slug/p/$projectKey/general"
                params={params}
                className={navItem}
              >
                <Settings aria-hidden="true" />
                {t("common.nav.settings")}
              </Link>
            </li>
          )}
        </ul>
      )}
    </li>
  );
}
