import { Link, useNavigate, useParams } from "@tanstack/react-router";
import { Package } from "lucide-react";
import { type ReactNode, useState } from "react";
import { useReleases, useSaveRelease } from "@/api/planning";
import { canWriteProject } from "@/api/projects";
import type { Release } from "@/api/types";
import { DatePicker } from "@/components/date-picker";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { ScrollArea, SplitPage } from "@/components/layout";
import { TextSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { Progress } from "@/components/ui/progress";
import { TopBar, useProject, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { formatDay } from "@/lib/format";
import { ShipReleaseDialog } from "../release-dialogs";
import { ReleaseIssues } from "../release-issues";
import { ReleaseMenu } from "../release-menu";
import { ReleaseNotes } from "../release-notes";
import { ReleaseStateBadge } from "../release-state";
import { ReleaseWays } from "../release-ways";

export default function ReleaseRoute() {
  const project = useProject();
  const { releaseId } = useParams({ strict: false });
  const releases = useReleases(project.id);
  const release = releases.data?.find((item) => item.id === releaseId);
  if (release && releases.data) {
    return <ReleasePage key={release.id} release={release} releases={releases.data} />;
  }
  return (
    <>
      <TopBar title={t("planning.release.title")} />
      <ScrollArea>
        {releases.isPending && (
          <div className="p-(--gutter)">
            <TextSkeleton />
          </div>
        )}
        {releases.isError && !releases.data && (
          <ErrorState error={releases.error} onRetry={() => void releases.refetch()} />
        )}
        {releases.data && (
          <EmptyState
            icon={Package}
            title={t("planning.release.missingTitle")}
            description={t("planning.release.missing")}
            action={
              <Button variant="outline" asChild>
                <AllReleases>{t("planning.release.all")}</AllReleases>
              </Button>
            }
          />
        )}
      </ScrollArea>
    </>
  );
}

function AllReleases({ children, ...props }: { children: ReactNode }) {
  const workspace = useWorkspace();
  const project = useProject();
  return (
    <Link
      to="/w/$slug/p/$projectKey/releases"
      params={{ slug: workspace.slug, projectKey: project.key }}
      {...props}
    >
      {children}
    </Link>
  );
}

function ReleasePage({ release, releases }: { release: Release; releases: Release[] }) {
  const workspace = useWorkspace();
  const project = useProject();
  const navigate = useNavigate();
  const [shipping, setShipping] = useState(false);
  const writable = canWriteProject(project);
  const planned = release.state === "planned";
  const leave = () =>
    navigate({
      to: "/w/$slug/p/$projectKey/releases",
      params: { slug: workspace.slug, projectKey: project.key },
    });

  return (
    <>
      <TopBar
        title={release.name}
        crumbs={[
          { id: "releases", node: <AllReleases>{t("planning.release.title")}</AllReleases> },
        ]}
        actions={
          writable && (
            <>
              <ReleaseMenu release={release} releases={releases} onDeleted={leave} />
              {planned && (
                <Button onClick={() => setShipping(true)}>{t("planning.release.ship")}</Button>
              )}
            </>
          )
        }
      />
      <SplitPage
        side={
          <div className="grid grid-cols-1 gap-6">
            <ReleaseFacts release={release} writable={writable} />
            {planned && (
              <div className="border-t pt-4 @max-4xl:hidden">
                <ReleaseWays inside />
              </div>
            )}
          </div>
        }
      >
        <ReleaseNotes release={release} writable={writable} />
        <ReleaseIssues release={release} writable={writable} />
        {planned && (
          <div className="border-t pt-4 @4xl:hidden">
            <ReleaseWays inside wide />
          </div>
        )}
      </SplitPage>
      {shipping && (
        <ShipReleaseDialog
          release={release}
          releases={releases}
          onClose={() => setShipping(false)}
        />
      )}
    </>
  );
}

function ReleaseFacts({ release, writable }: { release: Release; writable: boolean }) {
  const project = useProject();
  const save = useSaveRelease(project.workspace_id, project.id);
  const issues = t("planning.progress", { done: release.done_count, total: release.issue_count });
  const label = t("planning.release.date");
  const day = release.release_date ? formatDay(release.release_date) : null;
  return (
    <div className="grid grid-cols-1 gap-4">
      <dl className="grid grid-cols-1 gap-y-0.5">
        <Fact label={t("planning.release.state")}>
          <ReleaseStateBadge state={release.state} />
        </Fact>
        <Fact label={label}>
          {writable ? (
            <DatePicker
              label={label}
              value={release.release_date}
              onChange={(date) =>
                save.mutate({ id: release.id, input: { release_date: date ?? "" } })
              }
              trigger={
                <Button
                  variant="ghost"
                  edge="start"
                  aria-label={`${label}: ${day ?? t("planning.release.noDate")}`}
                  className={day ? "font-normal" : "font-normal text-muted-foreground"}
                >
                  {day ?? t("planning.release.noDate")}
                </Button>
              }
            />
          ) : (
            (day ?? t("planning.release.noDate"))
          )}
        </Fact>
        <Fact label={t("planning.release.progress")}>
          <Progress
            aria-label={issues}
            value={release.issue_count ? (release.done_count / release.issue_count) * 100 : 0}
            className="min-w-0 flex-1"
          />
          <span className="shrink-0 text-muted-foreground text-xs tabular-nums">{issues}</span>
        </Fact>
      </dl>
      <div className="grid gap-2 text-muted-foreground empty:hidden">
        {release.state === "planned" && <p>{t("planning.release.about")}</p>}
        {/* Says what one can do, so it is not for someone who may only read. */}
        {writable && (
          <p>
            {t(
              release.state === "planned"
                ? "planning.release.shipPlanned"
                : release.state === "released"
                  ? "planning.release.shipDone"
                  : "planning.release.shipArchived",
            )}
          </p>
        )}
      </div>
    </div>
  );
}

function Fact({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex min-h-8 items-center gap-2">
      <dt className="w-28 shrink-0 truncate text-muted-foreground">{label}</dt>
      <dd className="flex min-w-0 flex-1 items-center gap-2">{children}</dd>
    </div>
  );
}
