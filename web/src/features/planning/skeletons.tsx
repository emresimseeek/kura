import { Link, useParams, useSearch } from "@tanstack/react-router";
import {
  CalendarOff,
  CheckCheck,
  ChevronDown,
  ChevronRight,
  Download,
  Ellipsis,
  Link2,
  MailX,
  Plus,
  RotateCcw,
  Search,
  Settings2,
  Table2,
  Trash2,
  Upload,
} from "lucide-react";
import type { ComponentProps, ReactNode } from "react";
import { limits } from "@/api/limits";
import { useReleases } from "@/api/planning";
import { canWriteProject } from "@/api/projects";
import type { Release } from "@/api/types";
import { canWriteWorkspace, useWorkspaces } from "@/api/workspaces";
import { EmptyState } from "@/components/empty-state";
import {
  Actions,
  Column,
  GroupHeader,
  innerRowClass,
  rowClass,
  ScrollArea,
  Section,
  Toolbar,
  ViewLine,
} from "@/components/layout";
import { Logo } from "@/components/logo";
import { SearchField } from "@/components/search-field";
import {
  Allowed,
  Blank,
  ChoiceSkeleton,
  EntryRowsSkeleton,
  Line,
  Loading,
  range,
  TextSkeleton,
  Waiting,
  widthOf,
} from "@/components/skeletons";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Skeleton } from "@/components/ui/skeleton";
import { Toggle } from "@/components/ui/toggle";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { UserAvatar } from "@/components/user-avatar";
import { BoardSkeleton, IssueToolbarSkeleton } from "@/features/issues/skeletons";
import { useKnownProject, useKnownWorkspace } from "@/features/shell/scope";
import { TopBar } from "@/features/shell/top-bar";
import { useProbablyToday } from "@/hooks/use-today";
import { useWeekStart } from "@/hooks/use-week-start";
import { getLocale, t } from "@/i18n";
import { formatBytes, parseDay, toFieldTime } from "@/lib/format";
import { cn } from "@/lib/utils";
import { DayName } from "./calendar/day-number";
import {
  calendarEnd,
  calendarSideClass,
  chevronClass,
  dayLineClass,
  gridWidth,
  issueLineClass,
  storedSide,
  storedView,
} from "./calendar/layout";
import { PeriodTitle, periodButtonClass, type View, weeksOf } from "./calendar/period";
import { WeekdayNames } from "./calendar/weekday-names";
import { DateNav } from "./date-nav";
import { ownTitle } from "./release-code";
import { nextRelease } from "./release-data";
import {
  BlockHead,
  Head,
  issueCountClass,
  issueRowClass,
  mainAction,
  releaseBody,
  releasedRowClass,
  versionDayClass,
} from "./release-parts";
import type { ActivitySearch } from "./search";
import { TimeLead } from "./time-lead";

const nothing = () => {};

// Home

export const homeClass =
  "grid grid-cols-1 gap-8 p-(--gutter) *:[--gutter:0px] @4xl:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]";
export const homeColumnClass = "grid min-w-0 grid-cols-1 content-start gap-8";
export const homeLinkClass = "rounded-sm text-xs underline underline-offset-4";

export function HomeIssuesSkeleton() {
  return (
    <Loading className="divide-y border-b">
      {range(4).map((row) => (
        <div key={row}>
          <div className={innerRowClass}>
            <Skeleton className="size-4 shrink-0" />
            <Skeleton className="size-4 shrink-0 rounded-full" />
            <span className="min-w-16 shrink-0 @max-xl:hidden">
              <Line small width={44} />
            </span>
            <Line width={widthOf(row)} className="flex-1" />
            <Line small width={40} />
          </div>
        </div>
      ))}
    </Loading>
  );
}

export function HomeEntriesSkeleton({ picture = null }: { picture?: string | null }) {
  return <EntryRowsSkeleton rows={5} rowClass={innerRowClass} picture={picture} />;
}

export function HomeScreenSkeleton() {
  const { slug = "" } = useParams({ strict: false });
  const link = (
    to: "/w/$slug/my-issues" | "/w/$slug/inbox" | "/w/$slug/activity",
    text: string,
  ) => (
    <Link to={to} params={{ slug }} className={homeLinkClass}>
      {text}
    </Link>
  );
  return (
    <>
      <TopBar title={t("common.nav.home")} />
      <ScrollArea>
        <div className={homeClass}>
          <div className={homeColumnClass}>
            <Section title={t("planning.home.week")}>
              <HomeIssuesSkeleton />
            </Section>
            <Section
              title={t("planning.home.next")}
              actions={link("/w/$slug/my-issues", t("common.nav.myIssues"))}
            >
              <HomeIssuesSkeleton />
            </Section>
          </div>
          <div className={homeColumnClass}>
            <Section
              title={t("planning.home.unread")}
              actions={link("/w/$slug/inbox", t("common.nav.inbox"))}
            >
              <HomeEntriesSkeleton />
            </Section>
            <Section
              title={t("planning.home.activity")}
              actions={link("/w/$slug/activity", t("common.nav.activity"))}
            >
              <HomeEntriesSkeleton picture="size-5" />
            </Section>
          </div>
        </div>
      </ScrollArea>
    </>
  );
}

// Inbox and activity

export const inboxViews = ["all", "unread", "mentions"] as const;
export const inboxChoiceClass = "@max-xl:flex-[1_1_8rem]";
export const inboxRowClass =
  "flex min-w-0 flex-1 items-center gap-2 px-(--gutter) py-2 text-left outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset @max-xl:pr-2 pointer-coarse:pr-2";

const rowsHeading = (
  <GroupHeader
    title={
      <Waiting>
        <Line width={72} />
      </Waiting>
    }
  />
);

/** As wide as the three buttons that take the place of the time. */
export const inboxTimeClass = "min-w-24";

export function InboxRowsSkeleton() {
  return (
    <div>
      {rowsHeading}
      <EntryRowsSkeleton
        rows={10}
        rowClass={inboxRowClass}
        inner={<span className="size-2 shrink-0 rounded-full border" />}
      />
    </div>
  );
}

/** An issue of the summary: two lines, also when nobody has written a comment. */
export const summaryRowClass = "relative flex min-h-13 items-center gap-2 px-(--gutter) py-2";

/** Rows of what happened, day by day. */
export function EntriesSkeleton() {
  return (
    <div>
      {rowsHeading}
      <EntryRowsSkeleton rows={10} rowClass={rowClass} />
    </div>
  );
}

export function InboxScreenSkeleton() {
  const workspaces = useWorkspaces().data;
  return (
    <>
      <TopBar
        title={t("common.nav.inbox")}
        actions={
          <>
            <Button variant="ghost" size="icon-sm">
              <CheckCheck aria-hidden="true" />
            </Button>
            <Button className="@max-xl:hidden" variant="ghost" size="icon-sm">
              <MailX aria-hidden="true" />
            </Button>
            <Button className="pull-end @max-xl:hidden" variant="ghost" size="icon-sm">
              <Trash2 aria-hidden="true" />
            </Button>
            <Button className="@xl:hidden" variant="ghost" size="icon-sm">
              <Ellipsis aria-hidden="true" />
            </Button>
          </>
        }
      />
      <Toolbar>
        <ToggleGroup type="single" variant="outline" spacing={0} value="all">
          {inboxViews.map((item) => (
            <ToggleGroupItem key={item} value={item}>
              {t(`planning.inbox.${item}`)}
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
        {(!workspaces || workspaces.length > 1) && (
          <ChoiceSkeleton className={inboxChoiceClass}>
            {t("planning.inbox.allWorkspaces")}
          </ChoiceSkeleton>
        )}
      </Toolbar>
      <ScrollArea tabIndex={-1} className="pb-(--gutter)">
        <InboxRowsSkeleton />
      </ScrollArea>
    </>
  );
}

// Where there is little room the view and the person stand in the first line, the project and the
// period share the second one, and a chosen time has a third.
export const activityBarClass = "grid w-full grid-cols-2 gap-2 @3xl:flex @3xl:flex-wrap";
export const activityProjectClass = "@max-3xl:order-1 @max-3xl:w-full";
export const activityPersonClass =
  "min-w-0 max-w-48 justify-start border-input font-normal text-foreground @max-3xl:ml-auto";
export const activityPeriodClass = "@max-3xl:order-1 @max-3xl:w-full";
export const activitySpanClass = "contents @3xl:ml-auto @3xl:flex @3xl:items-center @3xl:gap-2";
export const activityTimeClass = "w-auto @max-3xl:order-2 @max-3xl:col-span-2 @max-3xl:w-full";

/** The projects of the summary, with what happened in them. */
export function SummarySkeleton() {
  return (
    <div>
      {rowsHeading}
      <EntryRowsSkeleton rows={10} rowClass={summaryRowClass} picture={null} />
    </div>
  );
}

export function ActivityScreenSkeleton() {
  const { view, project, person, since } = useSearch({ strict: false }) as ActivitySearch;
  return (
    <>
      <TopBar title={t("common.nav.activity")} />
      <Toolbar>
        <div className={activityBarClass}>
          <ToggleGroup
            type="single"
            variant="outline"
            spacing={0}
            value={view ?? "summary"}
            aria-label={t("planning.activity.view")}
          >
            <ToggleGroupItem value="summary">{t("planning.activity.summary")}</ToggleGroupItem>
            <ToggleGroupItem value="all">{t("planning.activity.all")}</ToggleGroupItem>
          </ToggleGroup>
          <ChoiceSkeleton className={activityProjectClass}>
            {project ? undefined : t("planning.search.allProjects")}
          </ChoiceSkeleton>
          <Button variant="outline" className={activityPersonClass}>
            <UserAvatar user={null} size="sm" decorative />
            <span className="truncate">
              {person ? <Line width={64} /> : t("planning.activity.everybody")}
            </span>
          </Button>
          {!view && (
            <div className={activitySpanClass}>
              {typeof since === "number" && (
                <Input
                  type="datetime-local"
                  readOnly
                  tabIndex={-1}
                  aria-label={t("planning.report.time")}
                  className={activityTimeClass}
                  value={toFieldTime(since)}
                  // Without a last day a browser leaves room for a year of six digits.
                  max={toFieldTime(since)}
                />
              )}
              <ChoiceSkeleton className={activityPeriodClass}>
                {typeof since === "number"
                  ? t("planning.report.sinceTime")
                  : since
                    ? undefined
                    : t("planning.report.sinceVisit")}
              </ChoiceSkeleton>
            </div>
          )}
        </div>
      </Toolbar>
      <ScrollArea tabIndex={-1} className="pb-(--gutter)">
        {view ? <EntriesSkeleton /> : <SummarySkeleton />}
      </ScrollArea>
    </>
  );
}

// Search

export const searchFieldClass = "w-auto min-w-0 flex-1 basis-56 @max-xl:basis-full";
/** What stands beside the title is on its line, also when a passage is below it. */
export const resultClass = cn(rowClass, "items-start py-2");

export function SearchStart() {
  return (
    <EmptyState
      icon={Search}
      title={t("planning.search.startTitle")}
      description={t("planning.search.startDescription")}
    />
  );
}

export function ResultsSkeleton() {
  return (
    <Loading className="divide-y border-b">
      {range(10).map((row) => (
        <div key={row}>
          <div className={resultClass}>
            <Skeleton className="mt-0.5 size-4 shrink-0" />
            <span className="min-w-16 shrink-0 @max-xl:hidden">
              <Line small width={44} className="h-5" />
            </span>
            <Skeleton className="mt-0.5 size-4 shrink-0 rounded-full" />
            <span className="min-w-0 flex-1">
              <Line width={widthOf(row)} />
              <Line small width={widthOf(row, 15, 35)} className="@xl:hidden" />
              <Line small width={widthOf(row, 45, 90)} />
            </span>
            <Line small width={64} className="h-5 @max-xl:hidden" />
          </div>
        </div>
      ))}
    </Loading>
  );
}

export function SearchScreenSkeleton() {
  const { q, kind, project } = useSearch({ strict: false }) as {
    q?: string;
    kind?: string;
    project?: string;
  };
  return (
    <>
      <TopBar title={t("common.nav.search")} />
      <Toolbar>
        <SearchField
          className={searchFieldClass}
          label={t("common.search")}
          placeholder={t("planning.search.placeholder")}
          value={q ?? ""}
          onChange={nothing}
        />
        <ChoiceSkeleton>{kind ? undefined : t("planning.search.allKinds")}</ChoiceSkeleton>
        <ChoiceSkeleton>{project ? undefined : t("planning.search.allProjects")}</ChoiceSkeleton>
      </Toolbar>
      {q && (
        <ViewLine>
          <Waiting>
            <Line small width={88} />
          </Waiting>
        </ViewLine>
      )}
      <ScrollArea tabIndex={-1} className="pb-(--gutter)">
        {q ? <ResultsSkeleton /> : <SearchStart />}
      </ScrollArea>
    </>
  );
}

// Trash

export const trashRowClass = "flex min-h-9 items-center gap-2 px-(--gutter) py-1 @max-xl:py-2";

export function TrashRowsSkeleton() {
  return (
    <div>
      {rowsHeading}
      <Loading className="divide-y border-b">
        {range(6).map((row) => (
          <div key={row} className={trashRowClass}>
            <Skeleton className="size-4 shrink-0" />
            <span className="min-w-16 shrink-0 @max-xl:hidden">
              <Line small width={44} />
            </span>
            <span className="min-w-0 flex-1">
              <Line width={widthOf(row)} />
              <Line small width={widthOf(row, 25, 45)} className="@xl:hidden" />
            </span>
            <Line small width={72} className="@max-xl:hidden" />
            <Actions>
              <Blank>
                <Button variant="outline" size="sm">
                  <RotateCcw aria-hidden="true" />
                  {t("planning.trash.restore")}
                </Button>
              </Blank>
              <span className="size-7 [--pull:6px]" />
            </Actions>
          </div>
        ))}
      </Loading>
    </div>
  );
}

export function TrashScreenSkeleton() {
  return (
    <>
      <TopBar title={t("common.nav.trash")} />
      <ScrollArea tabIndex={-1} className="pb-(--gutter)">
        <TrashRowsSkeleton />
      </ScrollArea>
    </>
  );
}

// Sprints

/** The columns keep their place in rows that have nothing to do in them. */
export const sprintRowClass = (writable: boolean) =>
  `grid grid-cols-[minmax(0,1fr)_auto_auto] items-center gap-x-3 gap-y-2 px-(--gutter) py-2 @xl:gap-x-4 ${
    writable
      ? "@xl:grid-cols-[minmax(0,1fr)_auto_8rem_1.75rem]"
      : "@xl:grid-cols-[minmax(0,1fr)_auto]"
  }`;

export function SprintRowsSkeleton({ writable }: { writable: boolean }) {
  return (
    <div>
      {rowsHeading}
      <Loading className="divide-y border-b">
        {range(4).map((row) => (
          <div key={row} className={sprintRowClass(writable)}>
            <span className="flex min-w-0 items-center gap-2 @max-xl:col-span-2">
              <Skeleton className="size-4 shrink-0" />
              <span className="min-w-0 flex-1">
                <Line width={112} />
                <Line small width={176} />
              </span>
            </span>
            <span className="flex h-4 items-center gap-2 @max-xl:row-start-2 @max-xl:pl-6">
              <Skeleton className="h-1 w-20 @xl:w-24" />
              <span className="@xl:w-28">
                <Line small width={72} className="@xl:justify-end" />
              </span>
            </span>
            {writable && (
              <>
                <Skeleton className="h-7 w-24 justify-self-end rounded-lg @max-xl:col-span-2 @max-xl:row-start-2" />
                <span className="size-7 @max-xl:col-start-3 @max-xl:row-start-1" />
              </>
            )}
          </div>
        ))}
      </Loading>
    </div>
  );
}

export function SprintsScreenSkeleton() {
  const project = useKnownProject();
  const writable = project && canWriteProject(project);
  return (
    <>
      <TopBar
        title={t("common.nav.sprints")}
        actions={
          (writable ?? true) && (
            // Without any sprint it stands in the middle of the screen instead.
            <Blank>
              <Button>
                <Plus aria-hidden="true" />
                {t("planning.sprint.create")}
              </Button>
            </Blank>
          )
        }
      />
      <ScrollArea tabIndex={-1} className="pb-(--gutter)">
        <SprintRowsSkeleton writable={writable ?? true} />
      </ScrollArea>
    </>
  );
}

// Releases

/** Compare Head as ReleaseHead fills it. What is known of the release stands at once. */
function ReleaseHeadSkeleton({
  release,
  canWrite,
}: {
  release?: Release;
  canWrite: boolean | undefined;
}) {
  const planned = !release || release.state === "planned";
  const title = release && ownTitle(release);
  const menu = (
    <Blank className={cn("[--pull:6px]", planned && "@max-xl:pull-end")}>
      <Button size="icon-sm" />
    </Blank>
  );
  return (
    <Head
      stacked={planned && canWrite !== false}
      name={
        release ? (
          <span className="min-w-0">
            <span className="block break-words py-1 font-semibold text-lg">{release.name}</span>
            {title && <span className="block break-words text-muted-foreground">{title}</span>}
          </span>
        ) : (
          <Waiting>
            <Line width={56} className="h-7" />
          </Waiting>
        )
      }
      facts={
        <Waiting className="flex flex-wrap gap-x-6">
          <Line width={planned ? 178 : 108} />
          <Line width={planned ? 168 : 56} className={cn(planned && "@max-xl:*:max-w-20")} />
          {release?.git && <Line width={84} />}
        </Waiting>
      }
      actions={
        canWrite !== false && (
          <>
            {menu}
            {planned ? (
              <Blank className={mainAction}>
                <Button className="w-full">
                  {t("planning.release.shipNamed", { name: "v1.0.0" })}
                </Button>
              </Blank>
            ) : (
              menu
            )}
          </>
        )
      }
    />
  );
}

/** The open issues of a release. Its other groups are lines, and nobody knows yet which there are. */
export function ReleaseIssuesSkeleton() {
  return (
    <Loading>
      <BlockHead title={<Line width={88} className="h-8 pointer-coarse:h-11" />} />
      <div className="pt-1">
        {range(5).map((row) => (
          <div key={row} className={issueRowClass}>
            <Skeleton className="size-4 shrink-0 rounded-full" />
            <span className="min-w-16 shrink-0 @max-xl:hidden">
              <Line small width={44} />
            </span>
            <Line width={widthOf(row)} className="flex-1" />
            <Skeleton className="size-5 shrink-0 rounded-full" />
          </div>
        ))}
      </div>
    </Loading>
  );
}

/** The next version and what was before it. */
export function ReleasesSkeleton({ writable }: { writable: boolean | undefined }) {
  return (
    <Column>
      <div className={releaseBody}>
        <ReleaseHeadSkeleton canWrite={writable} />
        <ReleaseIssuesSkeleton />
      </div>
      <Waiting>
        <BlockHead title={<Line width={80} className="h-8" />} />
        <div className="pt-1">
          {range(4).map((row) => (
            <div key={row} className={releasedRowClass}>
              <span className="min-w-0 flex-1">
                <Line width={48} />
                <Line width={widthOf(row, 60, 95)} />
              </span>
              <Line width={56} className={cn(issueCountClass, "justify-end")} />
              <Line width={44} className={cn(versionDayClass, "justify-end")} />
            </div>
          ))}
        </div>
      </Waiting>
    </Column>
  );
}

export function ReleasesScreenSkeleton() {
  const project = useKnownProject();
  const writable = project && canWriteProject(project);
  const releases = useReleases(project?.id).data;
  return (
    <>
      <TopBar
        title={t("planning.release.title")}
        actions={
          <>
            <Allowed when={writable}>
              <Button variant="ghost" size="icon">
                <Settings2 aria-hidden="true" />
              </Button>
            </Allowed>
            {/* Without a planned version the screen starts with the form for one. */}
            <Allowed when={writable && releases && nextRelease(releases) !== undefined}>
              <Button variant="outline">
                <Plus aria-hidden="true" />
                {t("planning.release.new")}
              </Button>
            </Allowed>
          </>
        }
      />
      <ScrollArea tabIndex={-1}>
        <ReleasesSkeleton writable={writable} />
      </ScrollArea>
    </>
  );
}

/** Compare ReleasePage. On the way from the list the release is known, and only the rest is grey. */
export function ReleasePageSkeleton({
  release,
  canWrite,
}: {
  release?: Release;
  canWrite: boolean | undefined;
}) {
  const { slug = "", projectKey = "" } = useParams({ strict: false });
  const planned = !release || release.state === "planned";
  return (
    <>
      <TopBar
        title={release?.name ?? t("planning.release.title")}
        heading={false}
        unnamed={!release}
        back
        crumbs={[
          {
            id: "releases",
            node: (
              <Link to="/w/$slug/p/$projectKey/releases" params={{ slug, projectKey }}>
                {t("planning.release.title")}
              </Link>
            ),
          },
        ]}
        actions={
          <Button variant="ghost" size="icon-sm" inert>
            <Link2 aria-hidden="true" />
          </Button>
        }
      />
      <ScrollArea>
        <Column>
          <div className={releaseBody}>
            <ReleaseHeadSkeleton release={release} canWrite={canWrite} />
            {planned ? <ReleaseIssuesSkeleton /> : <TextSkeleton lines={10} />}
          </div>
        </Column>
      </ScrollArea>
    </>
  );
}

export function ReleaseScreenSkeleton() {
  const project = useKnownProject();
  const { releaseId } = useParams({ strict: false });
  const release = useReleases(project?.id).data?.find((item) => item.id === releaseId);
  return <ReleasePageSkeleton release={release} canWrite={project && canWriteProject(project)} />;
}

// Reports

export const chartHeight = 240;
export const legendClass =
  "flex min-h-5 flex-wrap items-center justify-between gap-x-4 gap-y-1 text-xs";
/** The parts of the reports, and two charts side by side where there is room. */
export const reportsClass = "grid grid-cols-1 gap-8 p-(--gutter) *:[--gutter:0px]";
export const chartsClass = "grid grid-cols-1 items-start gap-8 @4xl:grid-cols-2";
/** A status, how long issues usually stand in it, and how many did. */
export const waitRowClass =
  "grid min-h-9 grid-cols-[minmax(0,1fr)_auto] items-center gap-x-4 gap-y-1 @max-xl:py-2 @xl:grid-cols-[minmax(0,14rem)_minmax(0,1fr)_6rem_9rem]";
export const waitBarClass = "@max-xl:order-last @max-xl:col-span-2";
export const waitCountClass =
  "text-right text-muted-foreground text-xs tabular-nums @max-xl:hidden";
export const waitTimeClass = "text-right tabular-nums";
/** Something that agents used tokens for: its share, its runs and its tokens. Narrow, the first two change places. */
export const usageRowClass =
  "grid min-h-9 grid-cols-[minmax(0,1fr)_6rem] items-center gap-x-4 gap-y-1 @max-sm:py-2 @sm:grid-cols-[minmax(0,1fr)_minmax(2rem,6rem)_6.5rem_4.5rem]";
/** Leaves room for the title and the button beside it, one or two charts in a line. */
export const sprintChoiceClass = "max-w-36 @xl:max-w-64 @4xl:max-w-36 @6xl:max-w-64";

/** The legend of a chart and the chart itself. */
export function ChartAreaSkeleton() {
  return (
    <Loading className="grid gap-2">
      <div className={legendClass}>
        <span className="flex gap-4">
          <Line small width={80} />
          <Line small width={64} />
        </span>
      </div>
      <Skeleton style={{ height: chartHeight }} className="rounded-lg" />
    </Loading>
  );
}

const tableButton = () => (
  <Button variant="outline">
    <Table2 aria-hidden="true" />
    <span className="@max-xl:sr-only">{t("planning.report.showTable")}</span>
  </Button>
);

/** Burndown and velocity. */
export function SprintReportsSkeleton() {
  return (
    <div inert className={chartsClass}>
      <Section
        title={t("planning.report.burndown")}
        actions={
          <div className="flex items-center gap-2">
            <ChoiceSkeleton className={sprintChoiceClass} />
            {tableButton()}
          </div>
        }
      >
        <ChartAreaSkeleton />
      </Section>
      <Section title={t("planning.report.velocity")} actions={tableButton()}>
        <ChartAreaSkeleton />
      </Section>
    </div>
  );
}

export function ReportsSkeleton() {
  const withSprints = useKnownProject()?.sprints_enabled;
  return (
    <div className={reportsClass}>
      <Loading>
        <Line width="60%" />
      </Loading>
      <div inert className={chartsClass}>
        <Section title={t("planning.flow.perWeek")} actions={tableButton()}>
          <ChartAreaSkeleton />
        </Section>
        <Section title={t("planning.flow.usualPerWeek")} actions={tableButton()}>
          <ChartAreaSkeleton />
        </Section>
      </div>
      <Section title={t("planning.flow.waits")}>
        <Loading className="divide-y border-b">
          {range(3).map((row) => (
            <div key={row} className={waitRowClass}>
              <span className="flex items-center gap-2">
                <Skeleton className="size-4 shrink-0 rounded-full" />
                <Line width={96 - row * 16} />
              </span>
              <span className={waitBarClass}>
                <Skeleton className="h-2" style={{ width: `${90 - row * 30}%` }} />
              </span>
              <span className={waitCountClass}>
                <Line small width={48} className="justify-end" />
              </span>
              <span className={waitTimeClass}>
                <Line width={72} className="justify-end" />
              </span>
            </div>
          ))}
        </Loading>
      </Section>
      {withSprints && <SprintReportsSkeleton />}
    </div>
  );
}

export function ReportsScreenSkeleton() {
  return (
    <>
      <TopBar title={t("common.nav.reports")} />
      <ScrollArea>
        <ReportsSkeleton />
      </ScrollArea>
    </>
  );
}

// Calendar

/** Shows the issues without a date. The surface is that of the search and the filter in use. */
export function UndatedToggle({ children, ...props }: ComponentProps<typeof Toggle>) {
  return (
    <Toggle
      className="gap-1.5 border-0 px-2 focus-visible:ring-2 data-[state=off]:text-foreground data-[state=on]:bg-foreground/10 dark:data-[state=on]:bg-foreground/20"
      aria-label={t("planning.calendar.showUndated")}
      {...props}
    >
      <CalendarOff aria-hidden="true" />
      {children}
    </Toggle>
  );
}

/** A few entries, each with its column and the free room above it in lines. */
const entries = [
  [1, 1],
  [3, 0],
  [4, 2],
  [5, 0],
  [1, 3],
  [2, 1],
] as const;

/** The lines between seven days, over the whole height. */
function DayLines({ children }: { children?: (column: number) => ReactNode }) {
  return (
    <div className="grid min-w-0 flex-1 grid-cols-7 border-x">
      {range(7).map((column) => (
        <div key={column} className={cn("min-w-0", column < 6 && "border-r")}>
          {children?.(column)}
        </div>
      ))}
    </div>
  );
}

/** The columns stand, but not the lines between the weeks: each is as high as what is in it. */
export function MonthSkeleton({ day }: { day: string }) {
  const today = useProbablyToday();
  const week = weeksOf(day, "month", useWeekStart())[0] ?? [];
  const marked = day.slice(0, 7) === today.slice(0, 7) ? parseDay(today).getDay() : undefined;
  return (
    <div className="flex min-h-full flex-col">
      <WeekdayNames days={week} marked={marked} />
      <Loading className="flex flex-1 pr-(--end) pl-[calc(var(--gutter)-1px)]">
        <DayLines>
          {(column) => (
            <div className="grid gap-10 px-1 py-2">
              {entries.map(
                ([at, above], index) =>
                  at === column && (
                    <Skeleton
                      // biome-ignore lint/suspicious/noArrayIndexKey: they never change places
                      key={index}
                      className="h-5"
                      style={{ marginTop: 32 + above * 48 }}
                    />
                  ),
              )}
            </div>
          )}
        </DayLines>
      </Loading>
    </div>
  );
}

const dayLineHeight = "h-10 pointer-coarse:h-11 @max-xl:h-12";
const issueLineHeight = "h-8 pointer-coarse:h-11 @max-xl:h-11";

/** A day that is known, with what is in it still to come. */
function DaySkeleton({ day, today, open }: { day: string; today: string; open: boolean }) {
  const Chevron = open ? ChevronDown : ChevronRight;
  return (
    <>
      <div className={dayLineHeight}>
        <div className={cn(dayLineClass, day === today && "bg-muted/45")}>
          <Chevron aria-hidden="true" className={chevronClass} />
          <DayName day={day} today={day === today} />
          <Waiting className="flex flex-1 items-center @max-xl:mr-2 @max-xl:justify-end">
            {!open && (
              <Skeleton
                className="h-3 @max-xl:hidden"
                style={{ width: widthOf(parseDay(day).getDate(), 35, 80) }}
              />
            )}
            <Skeleton className="h-3 w-16 @xl:hidden" />
          </Waiting>
          <Waiting className="flex items-center justify-end @max-xl:hidden @4xl:col-start-8">
            <Skeleton className="h-3 w-16" />
          </Waiting>
        </div>
      </div>
      {open &&
        range(4).map((row) => (
          <Waiting key={row} className={issueLineHeight}>
            <div className={issueLineClass}>
              <span className="@max-xl:hidden" />
              <Skeleton className="size-4 shrink-0 rounded-full" />
              <Skeleton className="h-3 w-14 @max-xl:hidden" />
              <span className="min-w-0 flex-1">
                <Skeleton className="h-3" style={{ width: widthOf(row, 35, 70) }} />
              </span>
              <Skeleton className="size-5 shrink-0" />
            </div>
          </Waiting>
        ))}
    </>
  );
}

/** Today is open and all other days are closed, as in the week. */
export function WeekSkeleton({ day }: { day: string }) {
  const today = useProbablyToday();
  const days = weeksOf(day, "week", useWeekStart())[0] ?? [];
  return (
    <ScrollArea tabIndex={-1}>
      {days.map((date) => (
        <DaySkeleton key={date} day={date} today={today} open={date === today} />
      ))}
    </ScrollArea>
  );
}

/** The month on a phone: a small month, and below it one day. */
export function PhoneMonthSkeleton({ day }: { day: string }) {
  const today = useProbablyToday();
  const weeks = weeksOf(day, "month", useWeekStart());
  const month = day.slice(0, 7);
  return (
    <ScrollArea tabIndex={-1}>
      <div className="border-b px-(--gutter) pt-2 pb-3 text-center">
        <WeekdayLine days={weeks[0] ?? []} />
        {weeks.map((days) => (
          <div key={days[0]} className="mt-0.5 flex h-11 items-center">
            {days.map((date) => (
              <span
                key={date}
                className={cn(
                  "flex h-9 flex-1 items-center justify-center",
                  !date.startsWith(month) && "text-muted-foreground",
                )}
              >
                <span
                  className={cn(
                    "flex size-9 items-center justify-center rounded-full",
                    date === today && "bg-primary text-primary-foreground",
                  )}
                >
                  {parseDay(date).getDate()}
                </span>
              </span>
            ))}
          </div>
        ))}
      </div>
      <DaySkeleton day={day} today={today} open />
    </ScrollArea>
  );
}

function WeekdayLine({ days }: { days: string[] }) {
  return (
    <div className="flex">
      {days.map((date) => (
        <span key={date} className="h-8 flex-1 text-muted-foreground text-xs leading-8">
          {parseDay(date).toLocaleDateString(getLocale(), { weekday: "short" })}
        </span>
      ))}
    </div>
  );
}

/** The list of issues without a date beside the calendar. */
export function CalendarSideSkeleton() {
  return (
    <div>
      <h2 className="flex h-9 items-center font-medium">{t("planning.calendar.undated")}</h2>
      <Loading>
        <Line small width="80%" className="mb-2" />
        {range(6).map((row) => (
          <div key={row} className="flex h-8 items-center gap-2">
            <Skeleton className="size-4 shrink-0 rounded-full" />
            <Line width={widthOf(row, 45, 90)} className="flex-1" />
          </div>
        ))}
      </Loading>
    </div>
  );
}

export function CalendarScreenSkeleton() {
  const project = useKnownProject();
  const today = useProbablyToday();
  const weekStartsOn = useWeekStart();
  const side = storedSide.use();
  const view: View = storedView.use() === "month" ? "month" : "week";
  const days = weeksOf(today, "week", weekStartsOn).flat();
  const [from = today, to = today] = view === "month" ? [today, today] : [days[0], days.at(-1)];
  return (
    <>
      <TopBar title={t("common.nav.calendar")} />
      <IssueToolbarSkeleton
        project={project}
        lead={
          <TimeLead
            title={
              <Button variant="ghost" edge="start" className={periodButtonClass}>
                <span className="min-w-0 truncate">
                  <PeriodTitle from={from} to={to} short={from.slice(0, 7) !== to.slice(0, 7)} />
                </span>
                <ChevronDown aria-hidden="true" className="text-muted-foreground" />
              </Button>
            }
            nav={<NavSkeleton />}
            view={view}
            views={[
              { value: "month", label: t("planning.calendar.month") },
              { value: "week", label: t("planning.calendar.week") },
            ]}
            label={t("planning.calendar.view")}
            onView={nothing}
          />
        }
        beside={
          <span className="flex">
            <UndatedToggle pressed={side && window.innerWidth >= gridWidth} />
          </span>
        }
      />
      <div className="flex min-h-0 flex-1">
        {view === "week" ? (
          <div className="flex min-w-0 flex-1 flex-col">
            <WeekSkeleton day={today} />
          </div>
        ) : (
          <>
            <div
              className={cn(
                "min-w-0 flex-1 overflow-hidden @max-xl:hidden",
                calendarEnd(false),
                side && "@4xl:[--end:0px]",
              )}
            >
              <MonthSkeleton day={today} />
            </div>
            <div className="flex min-w-0 flex-1 flex-col @xl:hidden">
              <PhoneMonthSkeleton day={today} />
            </div>
          </>
        )}
        {side && (
          <div className={cn(calendarSideClass, "@max-4xl:hidden")}>
            <CalendarSideSkeleton />
          </div>
        )}
      </div>
    </>
  );
}

function NavSkeleton() {
  return (
    <DateNav
      labels={{ group: "", previous: "", next: "" }}
      todayInView
      onPrevious={nothing}
      onToday={nothing}
      onNext={nothing}
    />
  );
}

// A public project

export const publicHeaderClass =
  "grid shrink-0 grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-x-4 border-b px-(--gutter) py-3 @xl:gap-x-6";
export const publicRowClass = `${rowClass} border-b`;

/** The same panel on the window as in the app, only without a sidebar. */
export function PublicPage({ children }: { children: ReactNode }) {
  return (
    <div className="flex h-full bg-sidebar p-(--frame) pb-(--frame-end)">
      <main className="panel content-area flex min-w-0 flex-1 flex-col">{children}</main>
    </div>
  );
}

/** The two views of a public project. */
export function PublicViews(props: { value: "board" | "list"; onChange?: (next: string) => void }) {
  return (
    <ToggleGroup
      type="single"
      variant="outline"
      spacing={0}
      value={props.value}
      onValueChange={props.onChange}
      aria-label={t("planning.public.view")}
      className="@xl:row-span-2"
    >
      <ToggleGroupItem value="board">{t("common.nav.board")}</ToggleGroupItem>
      <ToggleGroupItem value="list">{t("common.nav.list")}</ToggleGroupItem>
    </ToggleGroup>
  );
}

export function PublicRowsSkeleton() {
  return (
    <div>
      {rowsHeading}
      <Loading>
        {range(12).map((row) => (
          <div key={row} className={publicRowClass}>
            <Skeleton className="size-4 shrink-0" />
            <span className="min-w-16 shrink-0 @max-xl:hidden">
              <Line small width={44} />
            </span>
            <Skeleton className="size-4 shrink-0 @max-xl:hidden" />
            <Line width={widthOf(row)} className="flex-1" />
            <span className="w-24 shrink-0 @max-xl:hidden">
              <Line small width={48} className="justify-end" />
            </span>
          </div>
        ))}
      </Loading>
    </div>
  );
}

export function PublicProjectScreenSkeleton() {
  const { view } = useSearch({ strict: false }) as { view?: "list" };
  return (
    <PublicPage>
      <header className={publicHeaderClass}>
        <Logo className="h-5 @xl:row-span-2" />
        <Waiting className="flex h-7 items-center gap-2">
          <Skeleton className="size-5" />
          <Skeleton className="h-4 w-40 max-w-full" />
        </Waiting>
        <PublicViews value={view ?? "board"} />
      </header>
      {view === "list" ? <PublicRowsSkeleton /> : <BoardSkeleton laneBy="none" />}
    </PublicPage>
  );
}

export const transferFormats = ["json", "csv", "markdown"] as const;

/** Export and import. Compare TransferPanel. */
export function TransferSkeleton() {
  const workspace = useKnownWorkspace();
  const canWrite = !workspace || canWriteWorkspace(workspace);
  const download = (format: (typeof transferFormats)[number]) => (
    <Button key={format} variant="outline" inert>
      <Download aria-hidden="true" />
      {t(`planning.transfer.${format}`)}
    </Button>
  );
  return (
    <div className="grid gap-8">
      <Section title={t("planning.transfer.export")}>
        <div className="grid grid-cols-1 gap-4">
          <div className="grid gap-2">
            <Label>{t("planning.project")}</Label>
            <ChoiceSkeleton className="w-full">
              <Waiting>
                <Line width={160} />
              </Waiting>
            </ChoiceSkeleton>
          </div>
          <div className="flex flex-wrap gap-2">{transferFormats.map(download)}</div>
        </div>
      </Section>
      <Section title={t("common.nav.workspaceWiki")}>{download("markdown")}</Section>
      {canWrite && (
        <Section title={t("planning.transfer.import")}>
          <div className="grid gap-4" inert>
            <TextField
              type="file"
              label={t("planning.transfer.file")}
              description={t("planning.transfer.fileHint", {
                size: formatBytes(limits.importBytes),
              })}
            />
            <Button className="justify-self-start" disabled>
              {t("planning.transfer.submit")}
            </Button>
          </div>
        </Section>
      )}
      {canWrite && (
        <Section title={t("imports.jira.section")} description={t("imports.jira.sectionHint")}>
          <Button variant="outline" inert>
            {t("imports.jira.open")}
          </Button>
        </Section>
      )}
      {canWrite && (
        <Section title={t("imports.section")} description={t("imports.hint")}>
          <Button variant="outline" inert>
            <Upload aria-hidden="true" />
            {t("imports.title")}
          </Button>
        </Section>
      )}
    </div>
  );
}
