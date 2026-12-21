import { use, useMemo, useRef } from "react";
import { useIssue, useUpdateIssue } from "@/api/issues";
import { canWriteProject, useProjectDetail } from "@/api/projects";
import type { IssueDetail, ProjectDetail } from "@/api/types";
import { Comments } from "@/components/comments";
import { ErrorState } from "@/components/error-state";
import { TextSkeleton } from "@/components/skeletons";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { IssueUrls } from "@/features/issue-extras";
import { t } from "@/i18n";
import { formatDateTime, formatNumber } from "@/lib/format";
import { cn } from "@/lib/utils";
import { surfaceOf } from "../actions/current";
import { useLookup, useProjectDetails } from "../lookup";
import { History } from "./history";
import { Notices } from "./notices";
import { SurfaceContext } from "./parts";
import { Properties } from "./properties";
import { Files, LinkedIssues, LinkedPages, SubIssues } from "./sections";
import { StandardCheck } from "./standard-check";
import { DescriptionField, TitleField, useIssueTexts } from "./texts";
import { TimeSection } from "./time";

/** Whether the fields of an issue can be changed. In the trash and in an archive nothing can. */
function canEditIssue(issue: IssueDetail, project: ProjectDetail | undefined): boolean {
  return project !== undefined && canWriteProject(project) && issue.deleted_at === null;
}

interface IssueViewProps {
  workspaceId: string;
  /** An ID or a key. */
  issueRef: string;
}

/** Everything about one issue. The panel and the page put their own bar above it. */
export function IssueView({ workspaceId, issueRef }: IssueViewProps) {
  const issue = useIssue(workspaceId, issueRef);
  const project = useProjectDetail(issue.data?.project_id);

  if (issue.data && project.data) {
    return (
      <Loaded
        // Another issue starts with fresh fields.
        key={issue.data.id}
        workspaceId={workspaceId}
        issue={issue.data}
        project={project.data}
      />
    );
  }
  const failed = issue.isError ? issue : project.isError ? project : null;
  if (failed) {
    return (
      <ErrorState
        error={failed.error}
        onRetry={() => void failed.refetch()}
        messages={{ not_found: t("issues.notFound") }}
      />
    );
  }
  return <TextSkeleton className="p-4" />;
}

function Loaded({
  workspaceId,
  issue,
  project,
}: {
  workspaceId: string;
  issue: IssueDetail;
  project: ProjectDetail;
}) {
  const root = useRef<HTMLDivElement>(null);
  const update = useUpdateIssue();
  const texts = useIssueTexts(issue);
  // Linked issues can belong to other projects, with statuses of their own.
  const others = useProjectDetails(issue.links.map((link) => link.issue.project_id));
  const projects = useMemo(
    () => [project, ...others.filter((other) => other.id !== project.id)],
    [project, others],
  );
  const lookup = useLookup(workspaceId, projects);
  const editable = canEditIssue(issue, project);
  const section = { issue, lookup, editable };
  const page = use(SurfaceContext) === "page";

  return (
    <div
      ref={root}
      // The panel says so itself, around its bar too.
      {...surfaceOf(page ? issue.id : undefined)}
      className={cn(
        "mx-auto grid w-full grid-cols-1 gap-6 p-4",
        page &&
          "max-w-6xl sm:p-6 lg:grid-cols-[minmax(0,1fr)_18rem] lg:grid-rows-[auto_1fr] lg:gap-x-8",
      )}
    >
      <div className="grid min-w-0 grid-cols-1 content-start gap-3">
        <Notices issue={issue} project={project} lookup={lookup} />
        <TitleField issue={issue} texts={texts} editable={editable} />
        <StandardCheck
          issue={issue}
          project={project}
          texts={texts}
          editable={editable}
          root={root}
        />
      </div>
      {/* On a page the properties stand beside the text, on small screens above it. */}
      <Properties
        issue={issue}
        project={project}
        lookup={lookup}
        editable={editable}
        onUpdate={update.mutate}
        className={cn(page ? "lg:col-start-2 lg:row-span-2 lg:row-start-1" : "sm:grid-cols-2")}
      />
      <div className={cn("grid min-w-0 grid-cols-1 content-start gap-6", page && "lg:col-start-1")}>
        <DescriptionField
          issue={issue}
          texts={texts}
          editable={editable}
          workspaceId={workspaceId}
        />
        <SubIssues {...section} project={project} />
        <LinkedIssues {...section} />
        <LinkedPages {...section} />
        <IssueUrls issueId={issue.id} editable={editable} />
        <Files {...section} />
        <TimeSection {...section} />
        <Tabs defaultValue="comments" className="gap-3">
          <TabsList variant="line">
            <TabsTrigger value="comments">
              {t("issues.comments.title")}
              {issue.comment_count > 0 && (
                <span className="text-muted-foreground text-xs tabular-nums">
                  {formatNumber(issue.comment_count)}
                </span>
              )}
            </TabsTrigger>
            <TabsTrigger value="history">{t("issues.history.title")}</TabsTrigger>
          </TabsList>
          <TabsContent value="comments">
            <Comments
              owner={{ kind: "issue", id: issue.id }}
              workspaceId={workspaceId}
              editable={editable}
              canModerate={project.access === "manage"}
            />
          </TabsContent>
          <TabsContent value="history">
            <History issue={issue} project={project} lookup={lookup} />
          </TabsContent>
        </Tabs>
        <p className="text-muted-foreground text-xs tabular-nums">
          {t("issues.dates", {
            created: formatDateTime(issue.created_at),
            updated: formatDateTime(issue.updated_at),
          })}
        </p>
      </div>
    </div>
  );
}
