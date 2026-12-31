import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { Package } from "lucide-react";
import { type ReactNode, useMemo } from "react";
import { isApiError } from "@/api/client";
import { publicReleaseQuery, publicReleasesQuery } from "@/api/public";
import type { PublicRelease, PublicReleaseProject } from "@/api/types";
import { Markdown } from "@/components/editor";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { Column, ScrollArea } from "@/components/layout";
import { ProjectIcon } from "@/components/project-icon";
import { Button } from "@/components/ui/button";
import { PublicPage } from "@/features/planning/skeletons";
import { useDocumentTitle } from "@/hooks/use-document-title";
import { t } from "@/i18n";
import { formatDay } from "@/lib/format";
import { releaseShow } from "./address";
import { NotPublic, VisitorHeader } from "./frame";
import { VisitorScreenSkeleton } from "./skeletons";

/** The address of the list, or of one version, as a visitor has it. */
const addressOf = (projectId: string, releaseId?: string) =>
  `/public/${projectId}/releases${releaseId ? `/${releaseId}` : ""}`;

const link =
  "rounded-sm outline-none hover:underline hover:underline-offset-4 focus-visible:ring-2 focus-visible:ring-ring";

/** The notes of the released versions of a project, for reading without an account. */
export function VisitorReleases({ projectId, preview }: { projectId: string; preview: boolean }) {
  const list = useInfiniteQuery(publicReleasesQuery(projectId, preview));
  const project = list.data?.pages[0]?.project;
  useDocumentTitle(project ? `${project.name} · ${t("planning.public.releases.title")}` : "");
  // A version can move to the next part while older ones are asked for.
  const releases = useMemo(
    () => [
      ...new Map(
        list.data?.pages.flatMap((page) => page.items.map((item) => [item.id, item] as const)),
      ).values(),
    ],
    [list.data],
  );

  if (list.isPending) return <VisitorScreenSkeleton />;
  if (!project) return <Missing error={list.error} onRetry={() => void list.refetch()} />;
  return (
    <Frame project={project} back={addressOf(projectId)} heading preview={preview}>
      {releases.length === 0 && (
        <EmptyState
          icon={Package}
          title={t("planning.public.releases.emptyTitle")}
          description={t("planning.public.releases.emptyDescription")}
        />
      )}
      {releases.length > 0 && (
        <Column>
          {releases.map((release) => (
            <Notes
              key={release.id}
              projectId={projectId}
              release={release}
              preview={preview}
              back={addressOf(projectId)}
              linked={!preview}
            />
          ))}
          {list.hasNextPage && (
            <Button
              variant="outline"
              pending={list.isFetchingNextPage}
              onClick={() => void list.fetchNextPage()}
            >
              {t("planning.public.releases.older")}
            </Button>
          )}
          {list.isFetchNextPageError && <ErrorState error={list.error} />}
        </Column>
      )}
    </Frame>
  );
}

/** The notes of one version. */
export function VisitorRelease({ projectId, releaseId }: { projectId: string; releaseId: string }) {
  const release = useQuery(publicReleaseQuery(projectId, releaseId));
  useDocumentTitle(release.data ? `${release.data.name} · ${release.data.project.name}` : "");

  if (release.isPending) return <VisitorScreenSkeleton />;
  if (!release.data) {
    return <Missing error={release.error} onRetry={() => void release.refetch()} />;
  }
  return (
    <Frame project={release.data.project} back={addressOf(projectId, releaseId)}>
      <Column>
        <Link
          to="/public/$projectId/releases"
          params={{ projectId }}
          className={`justify-self-start text-muted-foreground ${link}`}
        >
          {t("planning.public.releases.all")}
        </Link>
        <Notes
          projectId={projectId}
          release={release.data}
          preview={false}
          back={addressOf(projectId, releaseId)}
          level={1}
        />
      </Column>
    </Frame>
  );
}

function Frame({
  project,
  back,
  heading,
  preview,
  children,
}: {
  project: PublicReleaseProject;
  /** Where the visitor is, to come back to after signing in. */
  back: string;
  heading?: boolean;
  preview?: boolean;
  children: ReactNode;
}) {
  return (
    <PublicPage>
      <VisitorHeader
        title={project.name}
        icon={<ProjectIcon project={project} className="size-4" />}
        detail={t("planning.public.releases.title")}
        back={back}
        heading={heading}
        preview={preview}
      />
      <ScrollArea>{children}</ScrollArea>
    </PublicPage>
  );
}

function Missing({ error, onRetry }: { error: unknown; onRetry: () => void }) {
  return (
    <PublicPage>
      <VisitorHeader />
      {isApiError(error, "not_found") ? (
        <NotPublic title={t("planning.public.releases.missingTitle")} />
      ) : (
        <ErrorState error={error} onRetry={onRetry} />
      )}
    </PublicPage>
  );
}

interface NotesProps {
  projectId: string;
  release: PublicRelease;
  preview: boolean;
  back: string;
  /** The name leads to the version alone. */
  linked?: boolean;
  /** 1 where the version is what the screen is about. */
  level?: 1 | 2;
}

function Notes({ projectId, release, preview, back, linked, level = 2 }: NotesProps) {
  const show = useMemo(() => releaseShow(projectId, preview, back), [projectId, preview, back]);
  const Heading = level === 1 ? "h1" : "h2";
  return (
    <article className="grid min-w-0 grid-cols-1 gap-2">
      <div className="flex flex-wrap items-baseline gap-x-4">
        <Heading className="min-w-0 break-words font-semibold text-lg">
          {linked ? (
            <Link
              to="/public/$projectId/releases/$releaseId"
              params={{ projectId, releaseId: release.id }}
              className={link}
            >
              {release.name}
            </Link>
          ) : (
            release.name
          )}
        </Heading>
        {release.release_date && (
          <span className="text-muted-foreground text-xs">{formatDay(release.release_date)}</span>
        )}
        {/* It answers only while the notes are public. */}
        {!preview && (
          <a
            href={release.markdown_url}
            target="_blank"
            rel="noopener"
            aria-label={t("planning.public.releases.markdownOf", { name: release.name })}
            className={`text-muted-foreground text-xs underline underline-offset-4 ${link}`}
          >
            {t("planning.public.releases.markdown")}
          </a>
        )}
      </div>
      {release.notes ? (
        <Markdown value={release.notes} show={show} />
      ) : (
        <p className="text-muted-foreground">{t("planning.public.releases.noNotes")}</p>
      )}
    </article>
  );
}
