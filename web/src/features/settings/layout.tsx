import { Outlet, useLocation, useNavigate, useParams } from "@tanstack/react-router";
import { useEffect } from "react";
import { useAccount } from "@/api/account";
import { useProjects } from "@/api/projects";
import type { Workspace } from "@/api/types";
import { useWorkspaces } from "@/api/workspaces";
import { Choice } from "@/components/choice";
import { Frame } from "@/features/shell/frame";
import { lastWorkspace } from "@/features/shell/scope";
import { SidebarNav } from "@/features/shell/sidebar-nav";
import { t } from "@/i18n";
import {
  MenuGroup,
  menuChoiceClass,
  openWorkspace,
  ProjectGroupSkeleton,
  SettingsBack,
  settingsNav,
  WorkspaceGroupSkeleton,
} from "./menu-group";
import { accountPages, adminPages, projectPages, workspacePages } from "./nav";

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
  const { slug, projectKey } = useParams({ strict: false });
  const lastSlug = lastWorkspace.use();
  const { data: workspaces = [], isPending } = useWorkspaces();
  const { pathname } = useLocation();
  // biome-ignore lint/correctness/useExhaustiveDependencies: another page is another place in the menu
  useEffect(showOpenPage, [pathname]);
  const workspace = openWorkspace(workspaces, slug, lastSlug);

  return (
    <>
      <SettingsBack />
      <SidebarNav label={t("settings.menu")} className={settingsNav}>
        <div data-settings-menu="" className="contents">
          <MenuGroup id="account" pages={accountPages} />
          {isPending && (
            <>
              <WorkspaceGroupSkeleton slug={slug ?? lastSlug} />
              <ProjectGroupSkeleton slug={slug ?? lastSlug} projectKey={projectKey} />
            </>
          )}
          {workspace && <WorkspaceGroups workspace={workspace} workspaces={workspaces} />}
          {account.is_admin && <MenuGroup id="admin" pages={adminPages} />}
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
  const known = useProjects(workspace.id, { archived: true });
  const projects = known.data ?? [];
  const project = projects.find((item) => item.key === projectKey) ?? projects[0];
  // biome-ignore lint/correctness/useExhaustiveDependencies: the groups below move when it comes
  useEffect(showOpenPage, [project?.id]);
  const params = { slug: workspace.slug };

  return (
    <>
      <MenuGroup id="workspace" pages={workspacePages} params={params}>
        {workspaces.length > 1 && (
          <Choice
            className={menuChoiceClass}
            label={t("settings.chooseWorkspace")}
            value={workspace.slug}
            options={workspaces.map((item) => ({ value: item.slug, label: item.name }))}
            onChange={(slug) =>
              void navigate({ to: "/settings/w/$slug/general", params: { slug } })
            }
          />
        )}
      </MenuGroup>
      {known.isPending && <ProjectGroupSkeleton slug={params.slug} projectKey={projectKey} />}
      {project && (
        <MenuGroup
          id="project"
          pages={projectPages}
          params={{ ...params, projectKey: project.key }}
        >
          <Choice
            className={menuChoiceClass}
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
        </MenuGroup>
      )}
    </>
  );
}
