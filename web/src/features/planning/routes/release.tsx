import { Link, useNavigate, useParams } from "@tanstack/react-router";
import { Package } from "lucide-react";
import type { ReactNode } from "react";
import { useReleases } from "@/api/planning";
import { canWriteProject } from "@/api/projects";
import type { Release } from "@/api/types";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { Column, ScrollArea } from "@/components/layout";
import { ShareButton } from "@/components/share-button";
import { Button } from "@/components/ui/button";
import { TopBar, useProject, useWorkspace } from "@/features/shell";
import { releaseHead, useFocusNext } from "@/hooks/use-focus-next";
import { t } from "@/i18n";
import { ReleaseHead } from "../release-head";
import { ReleaseIssues } from "../release-issues";
import { ReleaseNotes } from "../release-notes";
import { releaseBody } from "../release-parts";
import { ReleaseTagNotice } from "../release-tag-notice";
import { ReleasePageSkeleton } from "../skeletons";

export default function ReleaseRoute() {
  const project = useProject();
  const { releaseId } = useParams({ strict: false });
  const releases = useReleases(project.id);
  const release = releases.data?.find((item) => item.id === releaseId);
  if (release && releases.data) {
    return <ReleasePage key={release.id} release={release} releases={releases.data} />;
  }
  if (releases.isPending) return <ReleasePageSkeleton canWrite={canWriteProject(project)} />;
  return (
    <>
      <TopBar title={t("planning.release.title")} />
      <ScrollArea>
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
  const writable = canWriteProject(project);
  const planned = release.state === "planned";
  const focusNext = useFocusNext();
  const leave = () =>
    navigate({
      to: "/w/$slug/p/$projectKey/releases",
      params: { slug: workspace.slug, projectKey: project.key },
    });
  const notes = <ReleaseNotes release={release} writable={writable} />;

  return (
    <>
      <TopBar
        title={release.name}
        heading={false}
        back
        crumbs={[
          { id: "releases", node: <AllReleases>{t("planning.release.title")}</AllReleases> },
        ]}
        actions={
          <ShareButton path={`/w/${workspace.slug}/p/${project.key}/releases/${release.id}`} />
        }
      />
      <ScrollArea>
        <Column>
          <div className={releaseBody}>
            <ReleaseHead
              release={release}
              releases={releases}
              page
              onShipped={() => focusNext(releaseHead)}
              onDeleted={leave}
            />
            <ReleaseTagNotice release={release} />
            {/* Before it is out the issues are the question, afterwards what it brought. */}
            {!planned && notes}
            {planned && <ReleaseIssues release={release} releases={releases} writable={writable} />}
          </div>
          {planned ? (
            notes
          ) : (
            <ReleaseIssues release={release} releases={releases} writable={writable} />
          )}
        </Column>
      </ScrollArea>
    </>
  );
}
