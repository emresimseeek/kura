import { Link, useNavigate } from "@tanstack/react-router";
import { Plus, Settings2 } from "lucide-react";
import { type ReactNode, useEffect, useRef, useState } from "react";
import { toast } from "sonner";
import { useReleaseRepo } from "@/api/git";
import { useIssues } from "@/api/issues";
import { usePlanRelease, useReleases } from "@/api/planning";
import { canWriteProject } from "@/api/projects";
import type { Issue, Release } from "@/api/types";
import { ErrorState } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { Column, ScrollArea } from "@/components/layout";
import { Allowed } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { TopBar, useProject, useWorkspace } from "@/features/shell";
import { releaseHead, useFocusNext, versionLink } from "@/hooks/use-focus-next";
import { t } from "@/i18n";
import { useUnsaved } from "@/lib/drafts";
import { formatDay } from "@/lib/format";
import { cn } from "@/lib/utils";
import { useKeptScroll, useKeptState } from "../kept";
import { gitPlace, ownTitle } from "../release-code";
import { CodeSince, useCode } from "../release-code-list";
import {
  finishedQuery,
  firstWords,
  nextRelease,
  releasesByYear,
  sortReleases,
} from "../release-data";
import { ReleaseDialog } from "../release-dialogs";
import { NewVersion, ReleaseHead, type VersionDraft } from "../release-head";
import { IssueGroup, ShowAll } from "../release-issue-group";
import { ReleaseIssues } from "../release-issues";
import {
  BlockHead,
  issueCountClass,
  releaseBody,
  releaseColumn,
  releasedRowClass,
  touchable,
  versionDayClass,
  versionRowClass,
} from "../release-parts";
import { ReleasesSkeleton } from "../skeletons";

/** Few enough of each group that the versions before still begin on the first screen. */
const first = 5;
/** So many versions that are out show until the others are wanted. */
const firstVersions = 10;

const nothingEntered: VersionDraft = { name: null, day: null, leftOut: new Set() };

export default function ReleasesRoute() {
  // What was entered for a version belongs to one project.
  const project = useProject();
  return <Releases key={project.id} />;
}

function Releases() {
  const workspace = useWorkspace();
  const project = useProject();
  const navigate = useNavigate();
  const releases = useReleases(project.id);
  const finished = useIssues(project.workspace_id, finishedQuery(project.id));
  const [creating, setCreating] = useState(false);
  const writable = canWriteProject(project);
  const params = { slug: workspace.slug, projectKey: project.key };

  const list = sortReleases(releases.data ?? []);
  const next = nextRelease(list);
  const later = list.filter((release) => release.state === "planned" && release !== next);
  const released = list.filter((release) => release.state === "released");
  const archived = list.filter((release) => release.state === "archived");
  const code = useCode(next, writable, releases.data !== undefined);
  const ready = releases.data !== undefined && finished.data !== undefined && !code.waiting;
  const area = useRef<HTMLDivElement>(null);
  useKeptScroll(`releases.${project.id}.scroll`, area, ready);
  const focusNext = useFocusNext();

  const [draft, setDraft] = useState(nothingEntered);
  useUnsaved(draft !== nothingEntered);
  const plan = usePlanRelease(project.workspace_id, project.id);
  // While none is planned the form stands there. A version of somebody else takes its place too.
  const formShown = useRef(false);
  useEffect(() => {
    if (!ready || plan.isPending) return;
    if (!next) {
      formShown.current = writable;
      return;
    }
    if (!formShown.current) return;
    formShown.current = false;
    if (plan.data?.id === next.id) focusNext(releaseHead);
    else if (plan.data || plan.error || draft !== nothingEntered) {
      toast.info(t("planning.release.plannedMeanwhile", { name: next.name }), {
        description: plan.data ? undefined : t("planning.release.notSaved"),
      });
    }
    setDraft(nothingEntered);
    plan.reset();
  }, [ready, writable, next, draft, plan, focusNext]);
  const failed = [releases, finished].find((query) => query.isError && !query.data);

  return (
    <>
      <TopBar
        title={t("planning.release.title")}
        actions={
          writable && (
            <>
              <IconButton
                label={t("planning.release.settings")}
                size="icon"
                onClick={() =>
                  void navigate({ to: "/settings/w/$slug/p/$projectKey/releases", params })
                }
              >
                <Settings2 aria-hidden="true" />
              </IconButton>
              <Allowed when={releases.isPending ? undefined : next !== undefined}>
                <Button variant="outline" onClick={() => setCreating(true)}>
                  <Plus aria-hidden="true" />
                  {t("planning.release.new")}
                </Button>
              </Allowed>
            </>
          )
        }
      />
      <ScrollArea ref={area} tabIndex={-1}>
        {failed && <ErrorState error={failed.error} onRetry={() => void failed.refetch()} />}
        {!failed && !ready && <ReleasesSkeleton writable={writable} />}
        {ready && releases.data && finished.data && (
          <Column className={releaseColumn}>
            {next ? (
              <div className={releaseBody}>
                <ReleaseHead
                  key={next.id}
                  release={next}
                  releases={releases.data}
                  onShipped={() => focusNext(releaseHead)}
                />
                <ReleaseIssues
                  key={`${next.id}.issues`}
                  release={next}
                  releases={releases.data}
                  writable={writable}
                  first={first}
                />
              </div>
            ) : (
              <NextUnplanned
                releases={releases.data}
                code={code}
                finished={finished.data.items}
                writable={writable}
                draft={draft}
                onChange={setDraft}
                plan={plan}
              />
            )}
            {later.length > 0 && (
              <section>
                <BlockHead title={t("planning.release.later")} count={later.length} />
                <Versions label={t("planning.release.later")} releases={later} />
              </section>
            )}
            {(released.length > 0 || archived.length > 0) && (
              <Released releases={released} archived={archived} />
            )}
          </Column>
        )}
      </ScrollArea>
      {creating && (
        <ReleaseDialog
          release={null}
          onSaved={(release) =>
            // Its page is where the next step is, to put issues into it.
            void navigate({
              to: "/w/$slug/p/$projectKey/releases/$releaseId",
              params: { ...params, releaseId: release.id },
            })
          }
          onClose={() => setCreating(false)}
        />
      )}
    </>
  );
}

/** No version is planned: the next one is a name away, with what is finished already. */
function NextUnplanned({
  releases,
  code,
  finished,
  writable,
  draft,
  onChange,
  plan,
}: {
  releases: Release[];
  code: ReturnType<typeof useCode>;
  finished: Issue[];
  writable: boolean;
  draft: VersionDraft;
  onChange: (draft: VersionDraft) => void;
  plan: ReturnType<typeof usePlanRelease>;
}) {
  const project = useProject();
  const { leftOut } = draft;
  const change = (id: string) => {
    const next = new Set(leftOut);
    if (!next.delete(id)) next.add(id);
    onChange({ ...draft, leftOut: next });
  };
  // Some can have gone into a release elsewhere in the meantime.
  const without = finished.filter((issue) => leftOut.has(issue.id)).map((issue) => issue.id);
  return (
    <div className={releaseBody}>
      {writable && (
        <NewVersion
          releases={releases}
          finished={finished.length}
          without={without}
          draft={draft}
          onChange={onChange}
          plan={plan}
        />
      )}
      {finished.length > 0 ? (
        <IssueGroup
          name={`releases.${project.id}.left-out`}
          title={t("planning.release.leftOut", { count: finished.length })}
          counted
          issues={finished}
          first={first}
          onRemove={writable ? change : undefined}
          removal="always"
          leftOut={leftOut}
        />
      ) : (
        (writable || releases.length === 0) && (
          <p className="text-muted-foreground">
            {t(
              releases.length > 0
                ? "planning.release.noneLeftOut"
                : writable
                  ? "planning.release.nothingDone"
                  : "planning.release.nothingReleased",
            )}
          </p>
        )
      )}
      <CodeSince loaded={code} first={first} writable={writable} />
    </div>
  );
}

/** What is out, by its year once there are several, and what was put away when it is wanted. */
function Released({ releases, archived }: { releases: Release[]; archived: Release[] }) {
  const project = useProject();
  const [all, setAll] = useKeptState(`releases.${project.id}.all`, false);
  const [showsArchived, setShowsArchived] = useKeptState(`releases.${project.id}.archived`, false);
  const focusNext = useFocusNext();
  const title = t("planning.release.released");
  // One or two more are no reason to ask.
  const cut = !all && releases.length > firstVersions + 2;
  const years = releasesByYear(cut ? releases.slice(0, firstVersions) : releases);
  const several = releasesByYear(releases).length > 1;
  return (
    <section>
      <BlockHead title={title} count={releases.length} />
      {!several && releases.length > 0 && (
        <Versions label={title} releases={years.flatMap((part) => part.releases)} />
      )}
      {several &&
        years.map(({ year, releases }) => (
          <Part key={year} title={String(year)}>
            <Versions label={`${title} ${year}`} releases={releases} year={year} />
          </Part>
        ))}
      {cut && (
        <ShowAll
          count={releases.length}
          onShow={() => {
            setAll(true);
            const next = releases[firstVersions];
            if (next) focusNext(versionLink(next.id));
          }}
        />
      )}
      {showsArchived && (
        <Part title={t("planning.release.archived")}>
          <Versions label={t("planning.release.archived")} releases={archived} />
        </Part>
      )}
      {archived.length > 0 && !showsArchived && !cut && (
        <div className={cn("flex h-9 items-center pointer-coarse:h-11", touchable)}>
          <Button
            variant="ghost"
            size="sm"
            edge="start"
            className="text-muted-foreground"
            onClick={() => {
              setShowsArchived(true);
              const [next] = archived;
              if (next) focusNext(versionLink(next.id));
            }}
          >
            {t("planning.release.showArchived", { count: archived.length })}
          </Button>
        </div>
      )}
    </section>
  );
}

/** A quiet heading within the versions that are out. */
function Part({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="pt-3">
      <h3 className="flex h-5 items-center text-muted-foreground text-xs tabular-nums">{title}</h3>
      {children}
    </section>
  );
}

function Versions({
  label,
  releases,
  year,
}: {
  label: string;
  releases: Release[];
  /** Stands above them. */
  year?: number;
}) {
  return (
    <ul aria-label={label} className="pt-1">
      {releases.map((release) => (
        <Version key={release.id} release={release} year={year} />
      ))}
    </ul>
  );
}

function Fact({ children, className }: { children: ReactNode; className?: string }) {
  return <span className={cn("text-muted-foreground tabular-nums", className)}>{children}</span>;
}

/** What is unusual about a version at GitHub, for its line. The page of the version has the rest. */
function useGitMark(release: Release): string | undefined {
  const repo = useReleaseRepo(release.project_id);
  // Whatever came out before the project was connected needs no word on every line.
  switch (gitPlace(release, repo && { ...repo, past: "off" })) {
    case "draft":
      return t("planning.release.gitHubDraft");
    case "gone":
      return t("planning.release.gitHubGone");
    case "missing":
      return t("planning.release.gitHubNotYet");
    default:
      return release.git?.prerelease ? t("planning.release.prerelease") : undefined;
  }
}

/** One version as a line: its name, what it brought, and when. */
function Version({ release, year }: { release: Release; year?: number }) {
  const workspace = useWorkspace();
  const project = useProject();
  const planned = release.state === "planned";
  const quiet = release.state === "archived";
  const words = [ownTitle(release), planned ? "" : firstWords(release.notes)]
    .filter(Boolean)
    .join(". ");
  const mark = useGitMark(release);
  return (
    <li className={planned ? versionRowClass : releasedRowClass}>
      <span className="flex min-w-0 flex-1 flex-col">
        <Link
          to="/w/$slug/p/$projectKey/releases/$releaseId"
          params={{ slug: workspace.slug, projectKey: project.key, releaseId: release.id }}
          data-version={release.id}
          className={cn(
            "truncate outline-none after:absolute after:inset-0 after:rounded-md focus-visible:ring-0 focus-visible:after:ring-2 focus-visible:after:ring-ring",
            quiet ? "text-muted-foreground" : "font-medium",
          )}
        >
          {release.name}
          {quiet && <span className="sr-only">, {t("planning.release.archived")}</span>}
          {mark && <span className="ml-3 font-normal text-muted-foreground">{mark}</span>}
        </Link>
        {words && <span className="truncate text-muted-foreground">{words}</span>}
      </span>
      <Fact className={issueCountClass}>
        {t("planning.release.issueCount", { count: release.issue_count })}
      </Fact>
      <Fact className={versionDayClass}>
        {release.release_date
          ? formatDay(release.release_date, year)
          : t("planning.release.noDate")}
      </Fact>
    </li>
  );
}
