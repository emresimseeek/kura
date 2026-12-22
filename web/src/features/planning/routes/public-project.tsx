import { useNavigate, useParams, useSearch } from "@tanstack/react-router";
import { SquareKanban } from "lucide-react";
import type { ReactNode } from "react";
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
    <Page>
      {project.isPending ? (
        <BoardSkeleton />
      ) : isApiError(project.error, "not_found") ? (
        <NotFound
          heading
          title={t("planning.public.missingTitle")}
          description={t("planning.public.missingDescription")}
        />
      ) : (
        <ErrorState error={project.error} onRetry={() => void project.refetch()} />
      )}
    </Page>
  );
}

/** The same panel on the window as in the app, only without a sidebar. */
function Page({ children }: { children: ReactNode }) {
  return (
    <div className="flex h-full bg-sidebar p-(--frame)">
      <main className="panel content-area flex min-w-0 flex-1 flex-col">{children}</main>
    </div>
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
    <Page>
      <header className="grid shrink-0 grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-x-4 border-b px-(--gutter) py-3 @xl:gap-x-6">
        <Logo className="h-5 @xl:row-span-2" />
        <h1 className="flex min-w-0 items-center gap-2 font-semibold text-lg tracking-tight">
          <ProjectIcon project={project} className="size-5" />
          <span className="truncate">{project.name}</span>
        </h1>
        <ToggleGroup
          type="single"
          variant="outline"
          spacing={0}
          value={view ?? "board"}
          onValueChange={(next) => next && show({ view: next === "list" ? "list" : undefined })}
          aria-label={t("planning.public.view")}
          className="@xl:row-span-2"
        >
          <ToggleGroupItem value="board">{t("common.nav.board")}</ToggleGroupItem>
          <ToggleGroupItem value="list">{t("common.nav.list")}</ToggleGroupItem>
        </ToggleGroup>
        {project.description && (
          // Below the name, and with little room over the whole width.
          <p className="line-clamp-2 max-w-prose text-muted-foreground @max-xl:col-span-3 @max-xl:pt-2 @xl:col-start-2">
            {project.description}
          </p>
        )}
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
    </Page>
  );
}
