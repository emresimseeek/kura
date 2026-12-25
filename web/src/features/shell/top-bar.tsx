import { Link, useParams } from "@tanstack/react-router";
import { ChevronLeft, ChevronRight } from "lucide-react";
import { createContext, type ReactNode, use } from "react";
import { createPortal } from "react-dom";
import type { Project } from "@/api/types";
import { HowToButton, HowToPanel, type HowToTopic, useHowTo } from "@/components/how-to";
import { Actions } from "@/components/layout";
import { ProjectIcon } from "@/components/project-icon";
import { Line, Waiting } from "@/components/skeletons";
import { useDocumentTitle } from "@/hooks/use-document-title";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { useKnownProject, useOptionalProject } from "./scope";

export interface TopBarSlots {
  breadcrumb: HTMLElement | null;
  actions: HTMLElement | null;
  howTo: HTMLElement | null;
}

/** What a screen without the frame finds, such as a link that has yet to find its workspace. */
export const noTopBar: TopBarSlots = { breadcrumb: null, actions: null, howTo: null };

export const TopBarContext = createContext(noTopBar);

/** True in a skeleton: the bar is only a picture, and may not know all names yet. */
export const LoadingContext = createContext(false);

interface Crumb {
  id: string;
  node: ReactNode;
  /** Says at which width it shows, such as "@max-4xl:hidden", or that it is never cut. */
  className?: string;
}

interface TopBarProps {
  /** The current screen. It ends the breadcrumb and names the browser tab. */
  title: string;
  /** What lies between the project and the screen, usually links. */
  crumbs?: Crumb[];
  /** Starts the path with the project in the address. */
  inProject?: boolean;
  /** The title is the h1 of the screen. Off when the screen has its own, such as an issue. */
  heading?: boolean;
  /** Narrow, the last crumb takes the place of the title, which the content starts with. */
  back?: boolean;
  /** Optional quiet control shown beside the screen title. */
  beside?: ReactNode;
  /** Buttons on the right. */
  actions?: ReactNode;
  /** Optional short guide opened from the quiet "How it works" link beside actions. */
  howTo?: HowToTopic;
  /** What is open has a name that is not known yet. The title says what kind of thing it is. */
  unnamed?: boolean;
  /** Not all of the path is known yet. The title waits with it, so that it does not move. */
  unplaced?: boolean;
}

/** Fills the bar at the top of the window. Render it once, anywhere in a screen. */
export function TopBar({
  title,
  crumbs = [],
  inProject = true,
  heading = true,
  back = false,
  beside,
  actions,
  howTo,
  unnamed = false,
  unplaced = false,
}: TopBarProps) {
  const slots = use(TopBarContext);
  const loading = use(LoadingContext);
  const guide = useHowTo(howTo);
  const { projectKey } = useParams({ strict: false });
  const open = useOptionalProject();
  const known = useKnownProject();
  const project = loading && projectKey ? known : open;
  const waits = unplaced || (loading && inProject && projectKey !== undefined && !project);
  const Title = heading ? "h1" : "span";

  useDocumentTitle(title);

  return (
    <>
      {slots.breadcrumb &&
        createPortal(
          <>
            <nav
              aria-label={t("common.nav.breadcrumb")}
              className={cn("min-w-0", (unnamed || waits) && "flex-1")}
              // A picture of the bar is nothing to read or to use.
              inert={loading}
              aria-hidden={loading || undefined}
            >
              <ol className="flex min-w-0 items-center gap-1 text-muted-foreground">
                {waits && (
                  <li aria-hidden="true" className="@max-xl:hidden">
                    <GreyName width={208} />
                  </li>
                )}
                {project && inProject && !waits && (
                  <Step>
                    <ProjectCrumb project={project} />
                  </Step>
                )}
                {(waits ? crumbs.slice(back ? -1 : crumbs.length) : crumbs).map((crumb) => (
                  <Step
                    key={crumb.id}
                    // Narrow, the way back does not depend on what waits.
                    className={cn(crumb.className, waits && "@xl:hidden")}
                    back={back && crumb === crumbs.at(-1)}
                  >
                    {crumb.node}
                  </Step>
                ))}
                <li
                  aria-current="page"
                  className={cn(
                    "flex min-w-0 font-medium text-foreground",
                    waits && "@xl:sr-only",
                    back && "@max-xl:hidden",
                  )}
                >
                  <Title className={unnamed ? "sr-only" : "truncate"}>{title}</Title>
                  {unnamed && <GreyName width={128} />}
                </li>
              </ol>
            </nav>
            {beside}
          </>,
          slots.breadcrumb,
        )}
      {slots.actions &&
        (guide || actions) &&
        createPortal(
          loading ? (
            // Outside of the screen that waits, so it does not get this from there.
            <Actions inert aria-hidden="true">
              {guide && <HowToButton controller={guide} />}
              {actions}
            </Actions>
          ) : (
            <>
              {guide && <HowToButton controller={guide} />}
              {actions}
            </>
          ),
          slots.actions,
        )}
      {slots.howTo &&
        guide &&
        !loading &&
        createPortal(<HowToPanel controller={guide} />, slots.howTo)}
    </>
  );
}

function GreyName({ width }: { width: number }) {
  return (
    <Waiting>
      <Line width={width} />
    </Waiting>
  );
}

/** Buttons of the bar that belong to a part of the screen, which knows when to offer them. */
export function TopBarActions({ children }: { children: ReactNode }) {
  const { actions } = use(TopBarContext);
  return actions && createPortal(children, actions);
}

/** Only the screen itself is named where the content is narrow. Long names give way together. */
function Step({
  children,
  className,
  back = false,
}: {
  children: ReactNode;
  className?: string;
  /** Also there where the content is narrow, as the way back. */
  back?: boolean;
}) {
  return (
    <li className={cn("min-w-8 shrink-4", !back && "@max-xl:hidden", className)}>
      <span className="flex min-w-0 max-w-48 items-center gap-1 [&_a:hover]:text-foreground">
        {back && <ChevronLeft aria-hidden="true" className="size-3.5 shrink-0 @xl:hidden" />}
        <span
          className={cn(
            // Room for the ring of the link, which is cut off here.
            "-m-1 min-w-0 truncate p-1",
            // As high as the bar for a finger.
            back && "pointer-coarse:@max-xl:[&_a]:block pointer-coarse:@max-xl:[&_a]:py-3",
          )}
        >
          {children}
        </span>
        <ChevronRight
          aria-hidden="true"
          className={cn("size-3.5 shrink-0", back && "@max-xl:hidden")}
        />
      </span>
    </li>
  );
}

function ProjectCrumb({ project }: { project: Project }) {
  const { slug = "" } = useParams({ strict: false });
  return (
    <Link
      to="/w/$slug/p/$projectKey"
      params={{ slug, projectKey: project.key }}
      className="flex items-center gap-1.5"
    >
      <ProjectIcon project={project} />
      <span className="truncate">{project.name}</span>
    </Link>
  );
}
