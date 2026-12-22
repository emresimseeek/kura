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
import { BoardSkeleton, ListSkeleton } from "@/components/skeletons";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { useDocumentTitle } from "@/hooks/use-document-title";
import { t } from "@/i18n";
import { PublicBoard } from "../public/board";
import { PublicIssuePanel } from "../public/issue-panel";
import { PublicList } from "../public/list";
import { publicLookup } from "../public/lookup";

const route = "/public/$projectId";

/** /public/$projectId?view=&issue=: a public project, read without a session. */
export default function PublicProjectRoute() {
  const { projectId } = useParams({ from: route });
  const project = usePublicProject(projectId);

  if (project.data) return <Project project={project.data} />;
  return (
    <main className="content-area h-full">
      {project.isPending ? (
        <BoardSkeleton />
      ) : isApiError(project.error, "not_found") ? (
        <NotFound
          title={t("planning.public.missingTitle")}
          description={t("planning.public.missingDescription")}
        />
      ) : (
        <ErrorState error={project.error} onRetry={() => void project.refetch()} />
      )}
    </main>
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
    <main className="content-area flex h-full flex-col">
      <header className="flex shrink-0 flex-wrap items-center gap-x-6 gap-y-2 border-b px-(--gutter) py-3">
        <Logo className="h-5" />
        <div className="min-w-0 max-w-prose flex-1">
          <h1 className="flex items-center gap-2 font-semibold text-lg tracking-tight">
            <ProjectIcon project={project} className="size-5" />
            <span className="truncate">{project.name}</span>
          </h1>
          {project.description && (
            <p className="line-clamp-2 text-muted-foreground">{project.description}</p>
          )}
        </div>
        <ToggleGroup
          type="single"
          variant="outline"
          spacing={0}
          value={view ?? "board"}
          onValueChange={(next) => next && show({ view: next === "list" ? "list" : undefined })}
          aria-label={t("planning.public.view")}
          className="ml-auto"
        >
          <ToggleGroupItem value="board">{t("common.nav.board")}</ToggleGroupItem>
          <ToggleGroupItem value="list">{t("common.nav.list")}</ToggleGroupItem>
        </ToggleGroup>
      </header>
      {issues.isPending && (view === "list" ? <ListSkeleton /> : <BoardSkeleton />)}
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
    </main>
  );
}
