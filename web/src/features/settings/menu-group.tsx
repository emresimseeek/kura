import { Link, useLocation, useParams } from "@tanstack/react-router";
import { ArrowLeft, ChevronRight } from "lucide-react";
import { type ReactNode, useId } from "react";
import type { Workspace } from "@/api/types";
import { ChoiceSkeleton, Line, Waiting } from "@/components/skeletons";
import { navItem } from "@/features/shell/nav-item";
import { t } from "@/i18n";
import { persisted } from "@/lib/persisted";
import { cn } from "@/lib/utils";
import { projectPages, type SettingsPage, workspacePages } from "./nav";

/* The parts of the settings menu that also stand while the settings load. */

export const settingsNav = "grid grid-cols-1 content-start gap-3 [&_a]:scroll-my-2";

/** The menu can be longer than the window. On a phone it is there twice, one of them hidden. */
export function showOpenPage() {
  for (const link of document.querySelectorAll("[data-settings-menu] [data-status=active]")) {
    link.scrollIntoView({ block: "nearest" });
  }
}

export function SettingsBack() {
  return (
    <div className="flex h-11 shrink-0 items-center px-3">
      <Link to="/" className={navItem}>
        <ArrowLeft aria-hidden="true" />
        {t("settings.back")}
      </Link>
    </div>
  );
}

/** The box is as wide as the rows, its text stands on the edge of theirs. */
export const menuChoiceClass = "mb-1.5 w-full px-[7px]";

/** The workspace whose settings the menu offers: the one in the address, or the last one. */
export function openWorkspace(workspaces: Workspace[], slug: string | undefined, last: string) {
  return (
    workspaces.find((item) => item.slug === slug) ??
    workspaces.find((item) => item.slug === last) ??
    workspaces[0]
  );
}

export function WorkspaceGroupSkeleton({ slug, children }: { slug: string; children?: ReactNode }) {
  return (
    <MenuGroup id="workspace" pages={workspacePages} params={{ slug }}>
      {children}
    </MenuGroup>
  );
}

/** Keeps the place of the project below the workspace, so that what follows does not move. */
export function ProjectGroupSkeleton({ slug, projectKey }: { slug: string; projectKey?: string }) {
  return (
    <MenuGroup
      id="project"
      // Without a project in the address nobody knows yet where they would lead.
      pages={projectKey ? projectPages : []}
      params={{ slug, projectKey }}
    >
      <ChoiceSkeleton className={menuChoiceClass}>
        <Waiting>
          <Line width={96} />
        </Waiting>
      </ChoiceSkeleton>
    </MenuGroup>
  );
}

type GroupId = "account" | "workspace" | "project" | "admin";

/** The groups that show their title only. The first two are what most people come for. */
const folded = persisted<GroupId[]>("settings.folded", ["project", "admin"]);

interface GroupProps {
  id: GroupId;
  pages: readonly SettingsPage[];
  params?: { slug?: string; projectKey?: string };
  children?: ReactNode;
}

/** The group of the open page is always open. The others fold and stay as they were left. */
export function MenuGroup({ id, pages, params, children }: GroupProps) {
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
            className="flex h-7 w-full items-center justify-between rounded-md px-2 outline-none hover:bg-sidebar-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset"
          >
            {title}
            <ChevronRight
              aria-hidden="true"
              className={cn(
                "size-4 transition-transform duration-(--motion-menu) ease-(--motion-ease)",
                open && "rotate-90",
              )}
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
