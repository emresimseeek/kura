import { Link, useMatchRoute } from "@tanstack/react-router";
import { MessageSquarePlus, Plus, Sparkles, SquarePen, Star, Trash2, XIcon } from "lucide-react";
import { Suspense, useRef, useState } from "react";
import { useAccount, useUpdateAccount } from "@/api/account";
import { useConversationsCount } from "@/api/conversations";
import { useInstance } from "@/api/instance";
import { useWorkspaceAccess } from "@/api/members";
import { useNeedsYouCount } from "@/api/needs-you";
import { useUnreadHereCount } from "@/api/notifications";
import { useProjects } from "@/api/projects";
import { ErrorState } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { LogoMark } from "@/components/logo";
import { PartBoundary } from "@/components/part-boundary";
import { t } from "@/i18n";
import { lazyPart } from "@/lib/lazy-part";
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
  onReport: () => void;
}

const githubRepoUrl = "https://github.com/emresimseeek/kura";
const WhatsNewPopover = lazyPart(() => import("./whats-new-popover"));

export function Sidebar({ onSearch, onNewIssue, onReport }: SidebarProps) {
  const account = useAccount();
  const reportsEnabled = useInstance().data?.reports_enabled === true;
  const workspace = useWorkspace();
  const access = useWorkspaceAccess(workspace);
  const params = { slug: workspace.slug };
  const unread = useUnreadHereCount(workspace.id);
  const waiting = useNeedsYouCount(workspace.id);
  const conversations = useConversationsCount(workspace.id);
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
          conversations={conversations}
          wiki={access.limited === undefined ? undefined : !access.limited}
          isPinOpen={isPinOpen}
          onSearch={onSearch}
        />
        <PinnedList />
        <ProjectList isPinOpen={isPinOpen} />
      </SidebarNav>
      <div className={sidebarFoot}>
        <WhatsNewEntry slug={workspace.slug} hasUnseen={account.has_unseen_news} />
        {reportsEnabled && (
          <button type="button" aria-haspopup="dialog" className={navItem} onClick={onReport}>
            <MessageSquarePlus aria-hidden="true" />
            <span className="truncate">{t("common.nav.reportToKura")}</span>
          </button>
        )}
        <Link to="/w/$slug/trash" params={params} className={navItem}>
          <Trash2 aria-hidden="true" />
          {t("common.nav.trash")}
        </Link>
        {account.show_github_star && <GitHubStarRow />}
        <UserMenu />
      </div>
    </>
  );
}

function WhatsNewEntry({ slug, hasUnseen }: { slug: string; hasUnseen: boolean }) {
  const matchRoute = useMatchRoute();
  const active = Boolean(matchRoute({ to: "/w/$slug/whats-new", params: { slug } }));
  const [loaded, setLoaded] = useState(false);
  const [open, setOpen] = useState(false);
  const buttonRef = useRef<HTMLButtonElement>(null);

  return (
    <>
      <button
        ref={buttonRef}
        type="button"
        data-status={active ? "active" : undefined}
        aria-expanded={open}
        aria-haspopup="dialog"
        className={navItem}
        onClick={() => {
          setLoaded(true);
          setOpen((current) => !current);
        }}
      >
        <Sparkles aria-hidden="true" />
        <span className="truncate">{t("common.nav.whatsNew")}</span>
        {hasUnseen && (
          <>
            <span
              aria-hidden="true"
              className="ml-auto size-1.5 shrink-0 rounded-full bg-primary"
            />
            <span className="sr-only">{t("common.nav.whatsNewUnseen")}</span>
          </>
        )}
      </button>
      {loaded && (
        <PartBoundary failed={() => null}>
          <Suspense>
            <WhatsNewPopover open={open} onOpenChange={setOpen} slug={slug} anchorRef={buttonRef} />
          </Suspense>
        </PartBoundary>
      )}
    </>
  );
}

function GitHubStarRow() {
  const update = useUpdateAccount();
  return (
    <div className="flex h-8 min-w-0 items-center gap-0.5 rounded-md transition-colors hover:bg-sidebar-accent">
      <a
        href={githubRepoUrl}
        target="_blank"
        rel="noopener noreferrer"
        className="flex h-full min-w-0 flex-1 items-center gap-2 rounded-md px-2 text-muted-foreground outline-none transition-colors hover:text-foreground active:bg-foreground/10 focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset [&>svg]:size-4 [&>svg]:shrink-0"
      >
        <Star aria-hidden="true" />
        <span className="truncate">{t("common.nav.starOnGitHub")}</span>
      </a>
      <IconButton
        size="icon-xs"
        className="mr-1 text-muted-foreground/70 hover:bg-foreground/10 hover:text-foreground"
        label={t("common.nav.hideStarOnGitHub")}
        onClick={() => update.mutate({ show_github_star: false })}
      >
        <XIcon aria-hidden="true" className="size-3.5" />
      </IconButton>
    </div>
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
