import { Link, useLocation, useSearch } from "@tanstack/react-router";
import { Bookmark, Pencil } from "lucide-react";
import { lazy, Suspense, useEffect, useState } from "react";
import { usePinnedFilters } from "@/api/issues";
import { useProjects } from "@/api/projects";
import type { PinnedFilter, Project } from "@/api/types";
import { IconButton } from "@/components/icon-button";
import { ProjectIcon } from "@/components/project-icon";
import { filterText, pinnedFilters } from "@/features/issues/filter-values";
import { t } from "@/i18n";
import { formatNumber } from "@/lib/format";
import { PinnedSkeleton, pinnedBefore, projectsHead } from "./main-nav";
import { navItem } from "./nav-item";
import { useWorkspace } from "./scope";

// Dragging is a large part of its code, and seldom needed here.
const PinnedDialog = lazy(() => import("./pinned-dialog"));

/** A pinned filter with its project, null for one that finds issues in all of them. */
export interface Pin {
  filter: PinnedFilter;
  project: Project | null;
}

/** The pinned filters whose project is known, in the order of the person. */
function usePins(): Pin[] {
  const { id } = useWorkspace();
  const filters = usePinnedFilters(id).data ?? [];
  const projects = useProjects(id).data ?? [];
  return filters.flatMap((filter) => {
    if (!filter.project_id) return { filter, project: null };
    const project = projects.find((item) => item.id === filter.project_id);
    return project ? { filter, project } : [];
  });
}

const textOf = (pin: Pin) => filterText(pinnedFilters(pin.filter));

/** Whether a pinned filter is what the screen shows. Its row is marked then, not the screen's. */
export function useIsPinOpen(): boolean {
  const { slug } = useWorkspace();
  const pins = usePins();
  const { filters } = useSearch({ strict: false });
  const path = useLocation({ select: ({ pathname }) => pathname });
  return pins.some((pin) => {
    const place = pin.project ? `/w/${slug}/p/${pin.project.key}/list` : `/w/${slug}/issues`;
    return path === place && filters === textOf(pin);
  });
}

/** Saved filters that the person keeps at hand, each with the number of issues it finds. */
export function PinnedList() {
  const { id, slug } = useWorkspace();
  const filters = usePinnedFilters(id);
  const projects = useProjects(id);
  const pins = usePins();
  const [editing, setEditing] = useState(false);
  const count = filters.data && projects.data ? pins.length : undefined;
  useEffect(() => {
    const before = pinnedBefore.get();
    if (count !== undefined && count !== (before[slug] ?? 0)) {
      pinnedBefore.set({ ...before, [slug]: count });
    }
  }, [slug, count]);
  if (filters.isPending || projects.isPending) return <PinnedSkeleton slug={slug} />;
  if (pins.length === 0 && !editing) return null;

  return (
    <section aria-label={t("common.nav.pinned")} className="mt-4">
      <div className={projectsHead}>
        <h2 className="font-medium text-muted-foreground text-xs">{t("common.nav.pinned")}</h2>
        <IconButton
          size="icon-xs"
          edge="end"
          className="ml-auto text-muted-foreground"
          label={t("common.nav.editPinned")}
          onClick={() => setEditing(true)}
        >
          <Pencil aria-hidden="true" />
        </IconButton>
      </div>
      <ul className="grid grid-cols-1 gap-0.5">
        {pins.map((pin) => (
          <li key={pin.filter.id}>
            <PinnedLink pin={pin} />
          </li>
        ))}
      </ul>
      {editing && (
        <Suspense>
          <PinnedDialog pins={pins} onClose={() => setEditing(false)} />
        </Suspense>
      )}
    </section>
  );
}

function PinnedLink({ pin }: { pin: Pin }) {
  const { slug } = useWorkspace();
  const { filter, project } = pin;
  const search = { filters: textOf(pin) };
  const content = (
    <>
      <PinIcon project={project} />
      <span className="truncate">{filter.name}</span>
      {filter.count !== null && (
        <span className="ml-auto text-xs tabular-nums">
          <span aria-hidden="true">{formatNumber(filter.count)}</span>
          <span className="sr-only">{t("common.nav.found", { count: filter.count })}</span>
        </span>
      )}
    </>
  );
  return project ? (
    <Link
      to="/w/$slug/p/$projectKey/list"
      params={{ slug, projectKey: project.key }}
      search={search}
      className={navItem}
    >
      {content}
    </Link>
  ) : (
    <Link to="/w/$slug/issues" params={{ slug }} search={search} className={navItem}>
      {content}
    </Link>
  );
}

/** Says where the filter looks: in one project, or in all of them. */
export function PinIcon({ project }: { project: Project | null }) {
  return project ? <ProjectIcon project={project} /> : <Bookmark aria-hidden="true" />;
}
