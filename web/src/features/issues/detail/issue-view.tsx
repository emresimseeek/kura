import { Fragment, use, useMemo, useRef } from "react";
import { useIssue, useUpdateIssue } from "@/api/issues";
import { canWriteProject, useProjectDetail } from "@/api/projects";
import type { IssueDetail, ProjectDetail } from "@/api/types";
import { Comments } from "@/components/comments";
import { ErrorState } from "@/components/error-state";
import { SplitPage } from "@/components/layout";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { GitHubLine } from "@/features/github-issues/issue-line";
import { AddLine, useUrlsPart } from "@/features/issue-extras";
import { t } from "@/i18n";
import { formatNumber } from "@/lib/format";
import { cn } from "@/lib/utils";
import { surfaceOf } from "../actions/current";
import { type Lookup, useLookup, useProjectDetails } from "../lookup";
import { IssueRestSkeleton, IssueSkeleton } from "../skeletons";
import { useHandoverPart } from "./handover";
import { History } from "./history";
import { Notices } from "./notices";
import { SurfaceContext } from "./parts";
import { DecidedPlan } from "./plan";
import { Properties } from "./properties";
import { PastQuestion } from "./question";
import { ReportLine } from "./report-line";
import { Runs } from "./runs";
import {
  useFilesPart,
  useLinkedIssuesPart,
  useLinkedPagesPart,
  useSubIssuesPart,
} from "./sections";
import { StandardCheck } from "./standard-check";
import { DescriptionField, TitleField, useIssueTexts } from "./texts";
import { useTimePart } from "./time";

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
        complete={!issue.isPlaceholderData}
      />
    );
  }
  const failed = issue.isError ? issue : project.isError ? project : null;
  if (failed) {
    return (
      <ErrorState
        error={failed.error}
        onRetry={() => void failed.refetch()}
        missing={t("issues.notFoundTitle")}
        messages={{ not_found: t("issues.notFound") }}
      />
    );
  }
  return <IssueSkeleton />;
}

function Loaded({
  workspaceId,
  issue,
  project,
  complete,
}: {
  workspaceId: string;
  issue: IssueDetail;
  project: ProjectDetail;
  /** False for the moment in which only the title and the facts are known, from a list. */
  complete: boolean;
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
  const page = use(SurfaceContext) === "page";

  return (
    <SplitPage
      ref={root}
      // Looks as it will, so that nothing moves, but nobody can change what is not all there.
      inert={!complete}
      // The panel says so itself, around its bar too.
      {...surfaceOf(page ? issue.id : undefined)}
      head={
        <>
          <Notices issue={issue} project={project} lookup={lookup} complete={complete} />
          {/* On the screen it stands in the bar above. */}
          <p className="hidden text-muted-foreground print:block">{issue.key}</p>
          <TitleField issue={issue} texts={texts} editable={editable} />
          <StandardCheck
            issue={issue}
            project={project}
            texts={texts}
            editable={editable}
            root={root}
          />
        </>
      }
      side={
        <Properties
          issue={issue}
          project={project}
          lookup={lookup}
          editable={editable}
          onUpdate={update.mutate}
        />
      }
    >
      {complete ? (
        <Rest
          workspaceId={workspaceId}
          issue={issue}
          project={project}
          lookup={lookup}
          texts={texts}
          editable={editable}
        />
      ) : (
        <IssueRestSkeleton />
      )}
    </SplitPage>
  );
}

/** What only the issue itself holds. The lists know nothing of it. */
function Rest({
  workspaceId,
  issue,
  project,
  lookup,
  texts,
  editable,
}: {
  workspaceId: string;
  issue: IssueDetail;
  project: ProjectDetail;
  lookup: Lookup;
  texts: ReturnType<typeof useIssueTexts>;
  editable: boolean;
}) {
  return (
    <>
      <div data-print-block="" className="grid grid-cols-1 gap-3">
        <ReportLine issue={issue} lookup={lookup} editable={editable} />
        <GitHubLine issue={issue} editable={editable} />
        <DescriptionField
          issue={issue}
          texts={texts}
          editable={editable}
          workspaceId={workspaceId}
        />
      </div>
      <Parts issue={issue} project={project} lookup={lookup} editable={editable} />
      {issue.plan?.state === "answered" && (
        // A newer plan starts folded.
        <DecidedPlan key={issue.plan.id} plan={issue.plan} lookup={lookup} />
      )}
      {issue.question && issue.question.state !== "open" && (
        <PastQuestion
          key={issue.question.id}
          question={issue.question}
          lookup={lookup}
          writable={editable}
        />
      )}
      <Tabs defaultValue="comments" className="gap-3 print:mt-6">
        {/* Stays in view above a long discussion. */}
        <div className="sticky top-0 z-10 bg-background print:hidden">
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
            {(issue.run_count > 0 || issue.job != null) && (
              <TabsTrigger value="runs">
                {t("issues.runs.title")}
                {issue.run_count > 0 && (
                  <span className="text-muted-foreground text-xs tabular-nums">
                    {formatNumber(issue.run_count)}
                  </span>
                )}
              </TabsTrigger>
            )}
          </TabsList>
        </div>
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
        <TabsContent value="runs">
          <Runs issue={issue} project={project} lookup={lookup} />
        </TabsContent>
      </Tabs>
    </>
  );
}

/** What belongs to the issue. Buttons in one line stand for all that it does not have yet. */
function Parts({
  project,
  ...props
}: {
  issue: IssueDetail;
  project: ProjectDetail;
  lookup: Lookup;
  editable: boolean;
}) {
  const files = useFilesPart(props);
  const parts = [
    { name: "children", ...useSubIssuesPart(props, project) },
    { name: "links", ...useLinkedIssuesPart(props) },
    { name: "pages", ...useLinkedPagesPart(props) },
    { name: "urls", ...useUrlsPart(props.issue.id, props.issue.code, props.editable) },
    { name: "files", ...files },
    { name: "time", ...useTimePart(props) },
    { name: "handover", ...useHandoverPart(props) },
  ];
  const some = parts.some((part) => part.add);
  if (!some && !parts.some((part) => part.section)) return files.extra;
  return (
    <div
      {...files.zone}
      className={cn(
        "grid grid-cols-1 gap-8 print:mt-6 print:gap-6",
        // The buttons belong close to the description.
        some && "-mt-4",
        files.zone.className,
      )}
    >
      {files.extra}
      {some && (
        <AddLine>
          {parts.map((part) => (
            <Fragment key={part.name}>{part.add}</Fragment>
          ))}
        </AddLine>
      )}
      {parts.map((part) => (
        <Fragment key={part.name}>{part.section}</Fragment>
      ))}
    </div>
  );
}
