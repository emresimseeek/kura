import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { Eye } from "lucide-react";
import { type ReactNode, useState } from "react";
import { useUpdateProject } from "@/api/projects";
import { publicPagesQuery, publicReleasesQuery } from "@/api/public";
import type { ProjectDetail } from "@/api/types";
import { useSetPublicWiki, useSpaces } from "@/api/wiki";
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
}: SwitchProps) {
  const [asking, setAsking] = useState(false);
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
          // The mutation reports its own failure.
          else set(false).catch(() => {});
        }}
      />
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
    </div>
  );
}

interface WikiSwitchProps {
  workspaceId: string;
  /** The wiki of this project, or of the workspace itself. */
  projectId: string | null;
  label: string;
}

/** It is there at once and cannot be used until it knows its wiki, so that nothing moves. */
export function PublicWikiSwitch({ workspaceId, projectId, label }: WikiSwitchProps) {
  const spaces = useSpaces(workspaceId);
  const space = spaces.data?.find((item) => item.project_id === projectId);
  const spaceId = space?.id ?? "";
  const tree = useQuery({ ...publicPagesQuery(spaceId, true), enabled: space !== undefined });
  const set = useSetPublicWiki(workspaceId, spaceId);
  const on = space?.public_wiki === true;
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
      pending={set.isPending || !space}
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
