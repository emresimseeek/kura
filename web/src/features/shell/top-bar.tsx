import { Link } from "@tanstack/react-router";
import { ChevronRight } from "lucide-react";
import { createContext, type ReactNode, use } from "react";
import { createPortal } from "react-dom";
import { ProjectIcon } from "@/components/project-icon";
import { useDocumentTitle } from "@/hooks/use-document-title";
import { t } from "@/i18n";
import { useOptionalProject, useWorkspace } from "./scope";

export interface TopBarSlots {
  breadcrumb: HTMLElement | null;
  actions: HTMLElement | null;
}

export const TopBarContext = createContext<TopBarSlots>({ breadcrumb: null, actions: null });

interface TopBarProps {
  /** The current screen. It ends the breadcrumb and names the browser tab. */
  title: string;
  /** What lies between the project and the screen, usually links. */
  crumbs?: { id: string; node: ReactNode }[];
  /** Starts the path with the project in the address. */
  inProject?: boolean;
  /** The title is the h1 of the screen. Off when the screen has its own, such as an issue. */
  heading?: boolean;
  /** Buttons on the right. */
  actions?: ReactNode;
}

/** Fills the bar at the top of the window. Render it once, anywhere in a screen. */
export function TopBar({
  title,
  crumbs = [],
  inProject = true,
  heading = true,
  actions,
}: TopBarProps) {
  const slots = use(TopBarContext);
  const project = useOptionalProject();
  const Title = heading ? "h1" : "span";

  useDocumentTitle(title);

  return (
    <>
      {slots.breadcrumb &&
        createPortal(
          <nav aria-label={t("common.nav.breadcrumb")} className="min-w-0">
            <ol className="flex min-w-0 items-center gap-1 text-muted-foreground">
              {project && inProject && (
                <Crumb className="@max-xl:hidden">
                  <ProjectCrumb />
                </Crumb>
              )}
              {crumbs.map((crumb) => (
                <Crumb key={crumb.id} className="@max-xl:hidden">
                  {crumb.node}
                </Crumb>
              ))}
              <li aria-current="page" className="flex min-w-0 font-medium text-foreground">
                <Title className="truncate">{title}</Title>
              </li>
            </ol>
          </nav>,
          slots.breadcrumb,
        )}
      {slots.actions && actions && createPortal(actions, slots.actions)}
    </>
  );
}

/** Buttons of the bar that belong to a part of the screen, which knows when to offer them. */
export function TopBarActions({ children }: { children: ReactNode }) {
  const { actions } = use(TopBarContext);
  return actions && createPortal(children, actions);
}

function Crumb({ children, className }: { children: ReactNode; className?: string }) {
  return (
    <li className={className}>
      <span className="flex min-w-0 max-w-48 items-center gap-1 [&_a:hover]:text-foreground">
        <span className="min-w-0 truncate">{children}</span>
        <ChevronRight aria-hidden="true" className="size-3.5 shrink-0" />
      </span>
    </li>
  );
}

function ProjectCrumb() {
  const workspace = useWorkspace();
  const project = useOptionalProject();
  if (!project) return null;
  return (
    <Link
      to="/w/$slug/p/$projectKey"
      params={{ slug: workspace.slug, projectKey: project.key }}
      className="flex items-center gap-1.5"
    >
      <ProjectIcon project={project} />
      <span className="truncate">{project.name}</span>
    </Link>
  );
}
