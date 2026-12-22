import { Link, Outlet, useLocation, useNavigate, useParams } from "@tanstack/react-router";
import { ArrowLeft, ChevronRight } from "lucide-react";
import { type ReactNode, useEffect, useId } from "react";
import { useAccount } from "@/api/account";
import { useProjects } from "@/api/projects";
import type { Workspace } from "@/api/types";
import { useWorkspaces } from "@/api/workspaces";
import { Choice } from "@/components/choice";
import { Frame } from "@/features/shell/frame";
import { navItem } from "@/features/shell/nav-item";
import { lastWorkspace } from "@/features/shell/scope";
import { SidebarNav } from "@/features/shell/sidebar-nav";
import { t } from "@/i18n";
import { persisted } from "@/lib/persisted";
import { cn } from "@/lib/utils";
import { accountPages, adminPages, projectPages, type SettingsPage, workspacePages } from "./nav";

type GroupId = "account" | "workspace" | "project" | "admin";

/** The groups that show their title only. The first two are what most people come for. */
const folded = persisted<GroupId[]>("settings.folded", ["project", "admin"]);

export default function SettingsLayout() {
  return (
    <Frame sidebar={<SettingsMenu />}>
      <Outlet />
    </Frame>
  );
}

/** The menu can be longer than the window. On a phone it is there twice, one of them hidden. */
function showOpenPage() {
  for (const link of document.querySelectorAll("[data-settings-menu] [data-status=active]")) {
    link.scrollIntoView({ block: "nearest" });
  }
}

function SettingsMenu() {
  const account = useAccount();
  const { slug } = useParams({ strict: false });
  const lastSlug = lastWorkspace.use();
  const workspaces = useWorkspaces().data ?? [];
  const { pathname } = useLocation();
  // biome-ignore lint/correctness/useExhaustiveDependencies: another page is another place in the menu
  useEffect(showOpenPage, [pathname]);
  const workspace =
    workspaces.find((item) => item.slug === slug) ??
    workspaces.find((item) => item.slug === lastSlug) ??
    workspaces[0];

  return (
    <>
      <div className="flex h-11 shrink-0 items-center px-3">
        <Link to="/" className={navItem}>
          <ArrowLeft aria-hidden="true" />
          {t("settings.back")}
        </Link>
      </div>
      <SidebarNav
        label={t("settings.menu")}
        className="grid grid-cols-1 content-start gap-3 [&_a]:scroll-my-2"
      >
        <div data-settings-menu="" className="contents">
          <Group id="account" pages={accountPages} />
          {workspace && <WorkspaceGroups workspace={workspace} workspaces={workspaces} />}
          {account.is_admin && <Group id="admin" pages={adminPages} />}
        </div>
      </SidebarNav>
    </>
  );
}

function WorkspaceGroups({
  workspace,
  workspaces,
}: {
  workspace: Workspace;
  workspaces: Workspace[];
}) {
  const navigate = useNavigate();
  const { projectKey } = useParams({ strict: false });
  const projects = useProjects(workspace.id, { archived: true }).data ?? [];
  const project = projects.find((item) => item.key === projectKey) ?? projects[0];
  // biome-ignore lint/correctness/useExhaustiveDependencies: the groups below move when it comes
  useEffect(showOpenPage, [project?.id]);
  const params = { slug: workspace.slug };

  return (
    <>
      <Group id="workspace" pages={workspacePages} params={params}>
        {workspaces.length > 1 && (
          <Choice
            // The box is as wide as the rows, its text stands on the edge of theirs.
            className="mb-1.5 w-full px-[7px]"
            label={t("settings.chooseWorkspace")}
            value={workspace.slug}
            options={workspaces.map((item) => ({ value: item.slug, label: item.name }))}
            onChange={(slug) =>
              void navigate({ to: "/settings/w/$slug/general", params: { slug } })
            }
          />
        )}
      </Group>
      {project && (
        <Group id="project" pages={projectPages} params={{ ...params, projectKey: project.key }}>
          <Choice
            // The box is as wide as the rows, its text stands on the edge of theirs.
            className="mb-1.5 w-full px-[7px]"
            label={t("settings.chooseProject")}
            value={project.key}
            options={projects.map((item) => ({ value: item.key, label: item.name }))}
            onChange={(key) =>
              void navigate({
                to: "/settings/w/$slug/p/$projectKey/general",
                params: { ...params, projectKey: key },
              })
            }
          />
        </Group>
      )}
    </>
  );
}

interface GroupProps {
  id: GroupId;
  pages: readonly SettingsPage[];
  params?: { slug?: string; projectKey?: string };
  children?: ReactNode;
}

/** The group of the open page is always open. The others fold and stay as they were left. */
function Group({ id, pages, params, children }: GroupProps) {
  const headingId = useId();
  const closed = folded.use();
  const { pathname } = useLocation();
  const { slug, projectKey } = useParams({ strict: false });
  const current = pathname.startsWith("/settings/admin")
    ? "admin"
    : projectKey
      ? "project"
      : slug
        ? "workspace"
        : "account";
  const open = id === current || !closed.includes(id);
  const title = t(`settings.group.${id}`);
  return (
    <section aria-labelledby={headingId}>
      <h2 id={headingId} className="mb-0.5 font-medium text-muted-foreground text-xs">
        {id === current ? (
          <span className="flex h-7 items-center px-2">{title}</span>
        ) : (
          <button
            type="button"
            aria-expanded={open}
            onClick={() => folded.set(open ? [...closed, id] : closed.filter((it) => it !== id))}
            className="flex h-7 w-full items-center justify-between rounded-md px-2 outline-none hover:bg-sidebar-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring"
          >
            {title}
            <ChevronRight
              aria-hidden="true"
              className={cn("size-4 transition-transform", open && "rotate-90")}
            />
          </button>
        )}
      </h2>
      {open && (
        <>
          {children}
          <ul className="grid gap-0.5">
            {pages.map((page) => (
              <li key={page.to}>
                <Link to={page.to} params={params} className={navItem}>
                  <page.icon aria-hidden="true" />
                  {t(page.label)}
                </Link>
              </li>
            ))}
          </ul>
        </>
      )}
    </section>
  );
}
