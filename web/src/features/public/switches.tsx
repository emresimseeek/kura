import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { Link, useParams } from "@tanstack/react-router";
import { Eye } from "lucide-react";
import { type ReactNode, useState } from "react";
import { useUpdateProject } from "@/api/projects";
import { publicPagesQuery, publicReleasesQuery } from "@/api/public";
import type { ProjectDetail } from "@/api/types";
import { usePages, useSetPublicWiki, useSpaces } from "@/api/wiki";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { ErrorState } from "@/components/error-state";
import { Line, Loading } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { CopyField, SwitchRow } from "@/features/settings/components/form";
import { t } from "@/i18n";

// The switches that let people without an account read something. Show them only to those who may
// change them: the preview behind them refuses everybody else.

interface SwitchProps {
  label: string;
  /** What becomes readable. */
  description: string;
  on: boolean;
  /** How much that is, or undefined while it is not known. */
  amount: string | undefined;
  /** What stays hidden, and what does not. */
  hidden: string[];
  error: unknown;
  onRetry: () => void;
  pending: boolean;
  confirmTitle: string;
  confirmLabel: string;
  /** Turns it on or off. */
  set: (on: boolean) => Promise<unknown>;
  /** The link to the preview, once there is one to lead to. */
  preview: ReactNode;
  previewLabel: string;
  address: string;
  /** What is asked before it goes off, where going off does not end what it seems to. */
  offQuestion?: { title: string; description: string; confirmLabel: string };
  /** Said below the switch. */
  note?: ReactNode;
}

function PublicSwitch({
  label,
  description,
  on,
  amount,
  hidden,
  error,
  onRetry,
  pending,
  confirmTitle,
  confirmLabel,
  set,
  preview,
  previewLabel,
  address,
  offQuestion,
  note,
}: SwitchProps) {
  const [asking, setAsking] = useState(false);
  const [askingOff, setAskingOff] = useState(false);
  return (
    <div className="grid min-w-0 grid-cols-1 gap-2">
      <SwitchRow
        label={label}
        description={description}
        checked={on}
        // Nobody switches on what they were not told the size of. Off is always possible.
        disabled={pending || (!on && amount === undefined)}
        onChange={(next) => {
          if (next) setAsking(true);
          else if (offQuestion) setAskingOff(true);
          // The mutation reports its own failure.
          else set(false).catch(() => {});
        }}
      />
      {note}
      {amount !== undefined && <p className="font-medium">{amount}</p>}
      {amount === undefined && !error && (
        <Loading className="flex h-5 items-center">
          <Line width={220} />
        </Loading>
      )}
      {amount === undefined && Boolean(error) && (
        <ErrorState error={error} onRetry={onRetry} className="items-start px-0 py-2 text-left" />
      )}
      {hidden.map((sentence) => (
        <p key={sentence} className="text-muted-foreground">
          {sentence}
        </p>
      ))}
      {preview ? (
        <Button variant="outline" size="sm" asChild className="justify-self-start">
          {preview}
        </Button>
      ) : (
        <Button variant="outline" size="sm" disabled className="justify-self-start">
          <Eye aria-hidden="true" />
          {previewLabel}
        </Button>
      )}
      {on && <CopyField label={t("wiki.public.address")} value={address} />}
      <ConfirmDialog
        open={asking}
        onOpenChange={setAsking}
        title={confirmTitle}
        description={[amount, ...hidden].join(" ")}
        confirmLabel={confirmLabel}
        destructive={false}
        onConfirm={() => set(true)}
      />
      {offQuestion && (
        <ConfirmDialog
          open={askingOff}
          onOpenChange={setAskingOff}
          {...offQuestion}
          destructive={false}
          onConfirm={() => set(false)}
        />
      )}
    </div>
  );
}

interface WikiSwitchProps {
  workspaceId: string;
  /** The wiki of this project, or of the workspace itself. */
  projectId: string | null;
  label: string;
}

/** Pages that visitors read although the switch of their wiki is off, and the way to them. */
function StillPublic({ projectId, count }: { projectId: string | null; count: number }) {
  const { slug = "", projectKey = "" } = useParams({ strict: false });
  return (
    <p className="font-medium">
      {t("wiki.public.byThemselves", { count })}{" "}
      <Link
        {...(projectId
          ? ({
              to: "/w/$slug/p/$projectKey/wiki/{-$pageId}",
              params: { slug, projectKey },
            } as const)
          : ({ to: "/w/$slug/wiki/{-$pageId}", params: { slug } } as const))}
        className="rounded-sm underline underline-offset-4 outline-none focus-visible:ring-2 focus-visible:ring-ring"
      >
        {t("wiki.public.openWiki")}
      </Link>
    </p>
  );
}

/** It is there at once and cannot be used until it knows its wiki, so that nothing moves. */
export function PublicWikiSwitch({ workspaceId, projectId, label }: WikiSwitchProps) {
  const spaces = useSpaces(workspaceId);
  const space = spaces.data?.find((item) => item.project_id === projectId);
  const spaceId = space?.id ?? "";
  const tree = useQuery({ ...publicPagesQuery(spaceId, true), enabled: space !== undefined });
  const set = useSetPublicWiki(workspaceId, spaceId);
  const on = space?.public_wiki === true;
  // Switching the wiki off leaves the switches of single pages, so say how many pages they keep open.
  const listed = usePages(space?.id, true);
  const byThemselves = listed.data?.filter((page) => page.public_by_switch).length ?? 0;
  const pages = tree.data?.items;
  const html = pages?.filter((page) => page.kind === "html").length ?? 0;
  const count = pages
    ? t(on ? "wiki.public.readable" : "wiki.public.becomes", { count: pages.length })
    : undefined;
  return (
    <PublicSwitch
      label={label}
      description={`${t("wiki.public.switchDescription")} ${t("wiki.public.singlePages")}`}
      on={on}
      amount={html > 0 ? `${count} ${t("wiki.public.htmlCount", { count: html })}` : count}
      hidden={[t("wiki.public.hidden"), t("wiki.public.unfiltered")]}
      error={spaces.error ?? tree.error}
      onRetry={() => void (space ? tree.refetch() : spaces.refetch())}
      // Not off before it is known what stays. When that cannot be read, off is still possible.
      pending={set.isPending || !space || (on && listed.isPending)}
      offQuestion={
        byThemselves > 0
          ? {
              title: t("wiki.public.offTitle"),
              description: t("wiki.public.offDescription", { count: byThemselves }),
              confirmLabel: t("wiki.public.offConfirm"),
            }
          : undefined
      }
      note={
        <>
          {!on && byThemselves > 0 && <StillPublic projectId={projectId} count={byThemselves} />}
          {listed.error && (
            <ErrorState
              error={listed.error}
              onRetry={() => void listed.refetch()}
              className="items-start px-0 py-2 text-left"
            />
          )}
        </>
      }
      confirmTitle={t("wiki.public.confirmTitle")}
      confirmLabel={t("wiki.public.confirm")}
      set={set.mutateAsync}
      address={`${window.location.origin}/public/spaces/${spaceId}`}
      preview={
        space && (
          <Link to="/preview/wiki/$spaceId" params={{ spaceId }}>
            <Eye aria-hidden="true" />
            {t("wiki.public.previewOpen")}
          </Link>
        )
      }
      previewLabel={t("wiki.public.previewOpen")}
    />
  );
}

export function PublicReleasesSwitch({ project }: { project: ProjectDetail }) {
  const list = useInfiniteQuery(publicReleasesQuery(project.id, true));
  const update = useUpdateProject(project.id);
  const on = project.public_release_notes === true;
  const total = list.data?.pages[0]?.total;
  return (
    <PublicSwitch
      label={t("planning.public.releases.switch")}
      description={t("planning.public.releases.switchDescription")}
      on={on}
      amount={
        total === undefined
          ? undefined
          : t(on ? "planning.public.releases.readable" : "planning.public.releases.becomes", {
              count: total,
            })
      }
      hidden={[t("planning.public.releases.draftsEmpty")]}
      error={list.error}
      onRetry={() => void list.refetch()}
      pending={update.isPending}
      confirmTitle={t("planning.public.releases.confirmTitle")}
      confirmLabel={t("planning.public.releases.confirm")}
      set={(public_release_notes) => update.mutateAsync({ public_release_notes })}
      address={`${window.location.origin}/public/${project.id}/releases`}
      preview={
        <Link to="/preview/releases/$projectId" params={{ projectId: project.id }}>
          <Eye aria-hidden="true" />
          {t("planning.public.releases.previewOpen")}
        </Link>
      }
      previewLabel={t("planning.public.releases.previewOpen")}
    />
  );
}
