import { Link, useParams } from "@tanstack/react-router";
import {
  BookOpen,
  ChevronRight,
  CircleUserRound,
  Hand,
  History,
  House,
  Inbox,
  ListTodo,
  Lock,
  MessagesSquare,
  Search,
  Settings,
} from "lucide-react";
import { useId } from "react";
import { canManageProject } from "@/api/projects";
import type { Project } from "@/api/types";
import { ProjectIcon } from "@/components/project-icon";
import { ShortcutKeys } from "@/components/shortcut-keys";
import { Line, range, Waiting } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { t } from "@/i18n";
import { persisted } from "@/lib/persisted";
import { ariaKeys } from "@/lib/shortcuts";
import { cn } from "@/lib/utils";
import { besidePin, navItem } from "./nav-item";
import { projectViews } from "./project-views";

/*
 * The parts of the sidebar that also stand while the workspace loads, see SidebarSkeleton. They ask
 * for nothing themselves and are told what is known.
 */

export const sidebarHead = "flex h-11 shrink-0 items-center gap-1 px-5";
/** Above the pinned filters and the projects. */
export const projectsHead = "mb-0.5 flex h-7 items-center px-2";
export const sidebarFoot = "mx-3 grid shrink-0 gap-0.5 border-t py-3";

/** Which projects were opened or closed by hand. The open project is expanded by itself. */
const expanded = persisted<Record<string, boolean>>("projects", {});

interface MainNavProps {
  slug: string;
  unread?: number;
  /** How many issues wait for the person. */
  waiting?: number;
  /** How many conversations wait for the person. */
  conversations?: number;
  /** Whether the shared wiki may be opened. Undefined until it is known, which keeps its place. */
  wiki: boolean | undefined;
  /** Whether a pinned filter is what the screen shows. */
  isPinOpen: boolean;
  onSearch?: () => void;
}

export function MainNav({
  slug,
  unread = 0,
  waiting = 0,
  conversations = 0,
  wiki,
  isPinOpen,
  onSearch,
}: MainNavProps) {
  const params = { slug };
  return (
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
          <NavCount count={unread} label={t("common.nav.unread", { count: unread })} />
        </Link>
      </li>
      <li>
        <Link to="/w/$slug/needs-you" params={params} className={navItem}>
          <Hand aria-hidden="true" />
          {t("common.nav.needsYou")}
          <NavCount count={waiting} label={t("common.nav.waiting", { count: waiting })} />
        </Link>
      </li>
      <li>
        <Link to="/w/$slug/conversations" params={params} className={navItem}>
          <MessagesSquare aria-hidden="true" />
          {t("common.nav.conversations")}
          <NavCount
            count={conversations}
            label={t("common.nav.conversationsWaiting", { count: conversations })}
          />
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
      {wiki === undefined && (
        <li>
          <NavRowSkeleton width={96} />
        </li>
      )}
      {wiki && (
        <li>
          <Link
            to="/w/$slug/wiki/{-$pageId}"
            params={{ ...params, pageId: undefined }}
            className={navItem}
          >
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
  );
}

/** Something is waiting there. The label says it in words. */
function NavCount({ count, label }: { count: number; label: string }) {
  if (count === 0) return null;
  return (
    <span className="ml-auto text-xs tabular-nums">
      <span aria-hidden="true">{count > 99 ? "99+" : count}</span>
      <span className="sr-only">{label}</span>
    </span>
  );
}

interface ProjectRowsProps {
  slug: string;
  projects: Project[];
  isPinOpen: boolean;
}

export function ProjectRows({ slug, projects, isPinOpen }: ProjectRowsProps) {
  return (
    <ul className="grid grid-cols-1 gap-0.5">
      {projects.map((project) => (
        <ProjectItem key={project.id} slug={slug} project={project} isPinOpen={isPinOpen} />
      ))}
    </ul>
  );
}

/** How many filters were pinned last time, by workspace. It keeps their place before they are known. */
export const pinnedBefore = persisted<Record<string, number>>("pinned", {});

export function PinnedSkeleton({ slug }: { slug: string }) {
  const count = pinnedBefore.use()[slug] ?? 0;
  if (count === 0) return null;
  return (
    <div className="mt-4">
      <div className={projectsHead}>
        <h2 className="font-medium text-muted-foreground text-xs">{t("common.nav.pinned")}</h2>
      </div>
      <div className="grid gap-0.5">
        {range(count).map((row) => (
          <NavRowSkeleton key={row} width={128 - (row % 3) * 24} />
        ))}
      </div>
    </div>
  );
}

/** One row of the sidebar whose name is not known yet. */
export function NavRowSkeleton({ width }: { width: number }) {
  return (
    <Waiting className="flex h-8 items-center gap-2 px-2">
      <Skeleton className="size-4" />
      <Line width={width} />
    </Waiting>
  );
}

export function ProjectRowsSkeleton() {
  return (
    <div className="grid gap-0.5">
      {range(3).map((row) => (
        <NavRowSkeleton key={row} width={112 - row * 24} />
      ))}
    </div>
  );
}

function ProjectItem({
  slug,
  project,
  isPinOpen,
}: {
  slug: string;
  project: Project;
  isPinOpen: boolean;
}) {
  const { projectKey } = useParams({ strict: false });
  const states = expanded.use();
  const current = projectKey === project.key;
  const open = states[project.id] ?? current;
  // The router fills a page that is not named here with the one that is open, which may be of another wiki.
  const params = { slug, projectKey: project.key, pageId: undefined };
  const listId = useId();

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
            className={cn(
              "transition-transform duration-(--motion-menu) ease-(--motion-ease)",
              open && "rotate-90",
            )}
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
