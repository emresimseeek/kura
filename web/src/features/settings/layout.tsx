import { Link, Outlet, useNavigate, useParams } from "@tanstack/react-router";
import { ArrowLeft } from "lucide-react";
import { type ReactNode, useId } from "react";
import { useAccount } from "@/api/account";
import { useProjects } from "@/api/projects";
import type { Workspace } from "@/api/types";
import { useWorkspaces } from "@/api/workspaces";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Frame } from "@/features/shell/frame";
import { navItem } from "@/features/shell/nav-item";
import { lastWorkspace } from "@/features/shell/scope";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { accountPages, adminPages, projectPages, type SettingsPage, workspacePages } from "./nav";

export default function SettingsLayout() {
  return (
    <Frame sidebar={<SettingsMenu />}>
      <div className="mx-auto w-full max-w-3xl px-4 py-8 sm:px-8">
        <Outlet />
      </div>
    </Frame>
  );
}

function SettingsMenu() {
  const account = useAccount();
  const { slug } = useParams({ strict: false });
  const lastSlug = lastWorkspace.use();
  const workspaces = useWorkspaces().data ?? [];
  const workspace =
    workspaces.find((item) => item.slug === slug) ??
    workspaces.find((item) => item.slug === lastSlug) ??
    workspaces[0];

  return (
    <>
      <div className="flex h-11 shrink-0 items-center px-2">
        <Link to="/" className={cn(navItem, "h-8")}>
          <ArrowLeft aria-hidden="true" />
          {t("settings.back")}
        </Link>
      </div>
      <nav
        aria-label={t("settings.menu")}
        className="grid min-h-0 flex-1 content-start gap-5 overflow-y-auto p-2"
      >
        <Group title={t("settings.group.account")} pages={accountPages} />
        {workspace && <WorkspaceGroups workspace={workspace} workspaces={workspaces} />}
        {account.is_admin && <Group title={t("settings.group.admin")} pages={adminPages} />}
      </nav>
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
  const params = { slug: workspace.slug };

  return (
    <>
      <Group title={t("settings.group.workspace")} pages={workspacePages} params={params}>
        {workspaces.length > 1 && (
          <Picker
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
        <Group
          title={t("settings.group.project")}
          pages={projectPages}
          params={{ ...params, projectKey: project.key }}
        >
          <Picker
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
  title: string;
  pages: readonly SettingsPage[];
  params?: { slug?: string; projectKey?: string };
  children?: ReactNode;
}

function Group({ title, pages, params, children }: GroupProps) {
  const id = useId();
  return (
    <section aria-labelledby={id}>
      <h2 id={id} className="mb-1 px-2 font-medium text-muted-foreground text-xs">
        {title}
      </h2>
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
    </section>
  );
}

interface PickerProps {
  label: string;
  value: string;
  options: { value: string; label: string }[];
  onChange: (value: string) => void;
}

function Picker({ label, value, options, onChange }: PickerProps) {
  return (
    <Select value={value} onValueChange={onChange}>
      <SelectTrigger aria-label={label} size="sm" className="mb-1.5 w-full">
        <SelectValue />
      </SelectTrigger>
      <SelectContent>
        {options.map((option) => (
          <SelectItem key={option.value} value={option.value}>
            {option.label}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
}
