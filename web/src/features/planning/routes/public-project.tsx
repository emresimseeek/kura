import { useNavigate, useParams, useSearch } from "@tanstack/react-router";
import { SquareKanban } from "lucide-react";
import { isApiError } from "@/api/client";
import { usePublicIssues, usePublicProject } from "@/api/public";
import type { PublicProject } from "@/api/types";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { Logo } from "@/components/logo";
import { NotFound } from "@/components/not-found";
import { ProjectIcon } from "@/components/project-icon";
import { BoardSkeleton } from "@/features/issues/skeletons";
import { useDocumentTitle } from "@/hooks/use-document-title";
import { t } from "@/i18n";
import { PublicBoard } from "../public/board";
import { PublicIssuePanel } from "../public/issue-panel";
import { PublicList } from "../public/list";
import { publicLookup } from "../public/lookup";
import {
  PublicPage,
  PublicProjectScreenSkeleton,
  PublicRowsSkeleton,
  PublicViews,
  publicHeaderClass,
} from "../skeletons";

const route = "/public/$projectId";

/** /public/$projectId?view=&issue=: a public project, read without a session. */
export default function PublicProjectRoute() {
  const { projectId } = useParams({ from: route });
  const project = usePublicProject(projectId);

  if (project.data) return <Project project={project.data} />;
  if (project.isPending) return <PublicProjectScreenSkeleton />;
  return (
    <PublicPage>
      {isApiError(project.error, "not_found") ? (
        <NotFound
          heading
          title={t("planning.public.missingTitle")}
          description={t("planning.public.missingDescription")}
        />
      ) : (
        <ErrorState error={project.error} onRetry={() => void project.refetch()} />
      )}
    </PublicPage>
  );
}

function Project({ project }: { project: PublicProject }) {
  const { view, issue } = useSearch({ from: route });
  const navigate = useNavigate();
  const issues = usePublicIssues(project.id);
  const lookup = publicLookup(project);
  const View = view === "list" ? PublicList : PublicBoard;
  const open = issues.data?.find((item) => item.key === issue || item.id === issue);
  useDocumentTitle(open ? `${open.key} ${open.title}` : project.name);

  const show = (search: { view?: "list"; issue?: string }) =>
    void navigate({ to: route, params: { projectId: project.id }, search });

  return (
    <PublicPage>
      <header className={publicHeaderClass}>
        <Logo className="h-5 @xl:row-span-2" />
        <h1 className="flex min-w-0 items-center gap-2 font-semibold text-lg tracking-tight">
          <ProjectIcon project={project} className="size-5" />
          <span className="truncate">{project.name}</span>
        </h1>
        <PublicViews
          value={view ?? "board"}
          onChange={(next) => next && show({ view: next === "list" ? "list" : undefined })}
        />
        {project.description && (
          // Below the name, and with little room over the whole width.
          <p className="line-clamp-2 max-w-prose text-muted-foreground @max-xl:col-span-3 @max-xl:pt-2 @xl:col-start-2">
            {project.description}
          </p>
        )}
      </header>
      {issues.isPending &&
        (view === "list" ? (
          <PublicRowsSkeleton />
        ) : (
          <BoardSkeleton statuses={project.statuses} columns="all" laneBy="none" />
        ))}
      {issues.isError && <ErrorState error={issues.error} onRetry={() => void issues.refetch()} />}
      {issues.data?.length === 0 && (
        <EmptyState
          icon={SquareKanban}
          title={t("planning.public.emptyTitle")}
          description={t("planning.public.emptyDescription")}
        />
      )}
      {issues.data && issues.data.length > 0 && (
        <View project={project} issues={issues.data} lookup={lookup} />
      )}
      {issue && (
        <PublicIssuePanel
          project={project}
          issueRef={issue}
          issues={issues.data ?? []}
          lookup={lookup}
          onClose={() => show({ view })}
        />
      )}
    </PublicPage>
  );
}
