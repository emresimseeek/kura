import { Link, useNavigate } from "@tanstack/react-router";
import { Package, Plus } from "lucide-react";
import { useState } from "react";
import { useReleases } from "@/api/planning";
import { canWriteProject } from "@/api/projects";
import type { Release } from "@/api/types";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { Actions, ScrollArea } from "@/components/layout";
import { ListSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { Progress } from "@/components/ui/progress";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { TopBar, useProject, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { formatDay } from "@/lib/format";
import { cn } from "@/lib/utils";
import { nextRelease, sortReleases } from "../release-data";
import { ReleaseDialog } from "../release-dialogs";
import { ReleaseMenu } from "../release-menu";
import { ReleaseStateBadge } from "../release-state";
import { ReleaseWays } from "../release-ways";

export default function ReleasesRoute() {
  const workspace = useWorkspace();
  const project = useProject();
  const navigate = useNavigate();
  const releases = useReleases(project.id);
  const [creating, setCreating] = useState(false);
  const writable = canWriteProject(project);
  const list = releases.data ?? [];

  const create = writable && (
    <Button variant={list.length > 0 ? "default" : "outline"} onClick={() => setCreating(true)}>
      <Plus aria-hidden="true" />
      {t("planning.release.create")}
    </Button>
  );
  // Its page is where the next step is, to put issues into it.
  const show = (release: Release) =>
    void navigate({
      to: "/w/$slug/p/$projectKey/releases/$releaseId",
      params: { slug: workspace.slug, projectKey: project.key, releaseId: release.id },
    });

  return (
    <>
      <TopBar title={t("planning.release.title")} actions={list.length > 0 ? create : null} />
      <ScrollArea tabIndex={-1} className="pb-(--gutter)">
        {releases.isPending && <ListSkeleton rows={4} />}
        {releases.isError && !releases.data && (
          <ErrorState error={releases.error} onRetry={() => void releases.refetch()} />
        )}
        {releases.data?.length === 0 && (
          <EmptyState
            icon={Package}
            title={t("planning.release.emptyTitle")}
            description={t("planning.release.about")}
            action={create}
            className="mt-auto grow-0"
          />
        )}
        {list.length > 0 && (
          <>
            <p className="px-(--gutter) py-3 text-muted-foreground">
              {t("planning.release.about")}
            </p>
            <ReleaseTable releases={list} writable={writable} />
          </>
        )}
        {releases.data && (
          <div className={cn("px-(--gutter)", list.length > 0 ? "mt-8" : "mb-auto pt-8")}>
            <ReleaseWays wide />
          </div>
        )}
      </ScrollArea>
      {creating && (
        <ReleaseDialog release={null} onSaved={show} onClose={() => setCreating(false)} />
      )}
    </>
  );
}

const fromSmall = "@max-xl:hidden";
const fromMedium = "@max-2xl:hidden";

function ReleaseTable({ releases, writable }: { releases: Release[]; writable: boolean }) {
  const workspace = useWorkspace();
  const project = useProject();
  const next = project.release_auto ? nextRelease(releases)?.id : undefined;
  return (
    <Table
      // The page scrolls, not the table, and its head stays at the top of it.
      boxClassName="overflow-visible border-b"
      className="table-fixed [&_:is(th,td):first-child]:pl-(--gutter) [&_:is(th,td):last-child]:pr-(--gutter)"
    >
      <TableHeader className="z-10 [&_th]:h-9 [&_th]:border-t [&_th]:bg-muted [&_th]:font-normal [&_th]:text-muted-foreground">
        <TableRow className="hover:bg-transparent">
          <TableHead>{t("planning.name")}</TableHead>
          <TableHead className={cn("w-32", fromSmall)}>{t("planning.release.state")}</TableHead>
          <TableHead className={cn("w-32 text-right", fromSmall)}>
            {t("planning.release.date")}
          </TableHead>
          <TableHead className={cn("w-32 pl-6", fromMedium)}>
            {t("planning.release.progress")}
          </TableHead>
          <TableHead className={cn("w-44 text-right", fromSmall)}>
            {t("planning.release.issues")}
          </TableHead>
          {writable && (
            <TableHead className="w-16">
              <span className="sr-only">{t("common.actions")}</span>
            </TableHead>
          )}
        </TableRow>
      </TableHeader>
      <TableBody>
        {sortReleases(releases).map((release) => {
          const date = release.release_date
            ? formatDay(release.release_date)
            : t("planning.release.noDate");
          const issues = t("planning.progress", {
            done: release.done_count,
            total: release.issue_count,
          });
          return (
            <TableRow key={release.id} className="relative [&_td]:py-1">
              <TableCell>
                <div className="flex min-h-8 min-w-0 flex-col justify-center">
                  <span className="flex min-w-0 items-center gap-2">
                    <Package aria-hidden="true" className="size-4 shrink-0 text-muted-foreground" />
                    <Link
                      to="/w/$slug/p/$projectKey/releases/$releaseId"
                      params={{
                        slug: workspace.slug,
                        projectKey: project.key,
                        releaseId: release.id,
                      }}
                      // Covers the whole row, below the menu.
                      className="min-w-0 truncate font-medium outline-none after:absolute after:inset-0 focus-visible:after:ring-2 focus-visible:after:ring-ring focus-visible:after:ring-inset"
                    >
                      {release.name}
                    </Link>
                    {release.id === next && (
                      <span className="shrink-0 text-muted-foreground text-xs @max-4xl:hidden">
                        {t("planning.release.next")}
                      </span>
                    )}
                  </span>
                  <span className="truncate pl-6 text-muted-foreground text-xs tabular-nums @xl:hidden">
                    {[t(`planning.release.${release.state}`), date, issues].join(" · ")}
                  </span>
                </div>
              </TableCell>
              <TableCell className={fromSmall}>
                <ReleaseStateBadge state={release.state} />
              </TableCell>
              <TableCell
                className={cn(
                  "text-right tabular-nums",
                  !release.release_date && "text-muted-foreground",
                  fromSmall,
                )}
              >
                {date}
              </TableCell>
              <TableCell className={cn("pl-6", fromMedium)}>
                <Progress
                  aria-label={issues}
                  value={release.issue_count ? (release.done_count / release.issue_count) * 100 : 0}
                  className="w-24"
                />
              </TableCell>
              <TableCell className={cn("text-right tabular-nums", fromSmall)}>{issues}</TableCell>
              {writable && (
                <TableCell>
                  <Actions className="relative z-1 justify-end">
                    <ReleaseMenu release={release} releases={releases} />
                  </Actions>
                </TableCell>
              )}
            </TableRow>
          );
        })}
      </TableBody>
    </Table>
  );
}
