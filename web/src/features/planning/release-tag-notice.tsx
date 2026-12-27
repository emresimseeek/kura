import { AlertTriangle, Clock, Tag } from "lucide-react";
import { useState } from "react";
import { useStopReleaseTag, useTagReleaseNow } from "@/api/planning";
import { canManageProject, canWriteProject } from "@/api/projects";
import type { Release } from "@/api/types";
import { FormError } from "@/components/error-state";
import { RelativeTime } from "@/components/relative-time";
import { TextAreaField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { useProject, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { formatDateTime } from "@/lib/format";
import { cn } from "@/lib/utils";

function shortSha(sha: string): string {
  return sha.length > 7 ? sha.slice(0, 7) : sha;
}

/** Shows the active announcement or outcome of tagging a release through Kura. */
export function ReleaseTagNotice({ release }: { release: Release }) {
  const workspace = useWorkspace();
  const project = useProject();
  const tag = release.tag;
  const [stopping, setStopping] = useState(false);
  const tagNow = useTagReleaseNow(workspace.id, project.id);

  if (!tag || tag.state === "done") return null;

  const canStop =
    canWriteProject(project) && (tag.state === "announced" || tag.state === "waiting_ci");
  const canNow = canManageProject(project) && tag.state === "announced";
  const sha = shortSha(tag.commit_sha);

  if (tag.state === "waiting_ci") {
    return (
      <>
        <section
          aria-label={t("planning.release.tag.waitingCITitle", { tag: tag.tag_name })}
          className="flex flex-wrap items-center justify-between gap-4 rounded-lg border border-border bg-muted/40 p-4"
        >
          <div className="flex min-w-0 flex-1 items-start gap-3">
            <Clock aria-hidden="true" className="mt-0.5 size-4 shrink-0 text-muted-foreground" />
            <div className="min-w-0 flex-1 grid gap-1">
              <p className="font-medium break-words">
                {t("planning.release.tag.waitingCITitle", { tag: tag.tag_name })}
              </p>
              <p className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5 text-muted-foreground text-xs tabular-nums">
                <span className="truncate">{tag.repo_name}</span>
                <span aria-hidden="true">·</span>
                <code className="font-mono text-xs">{sha}</code>
              </p>
              <p className="text-muted-foreground text-sm break-words">
                {t("planning.release.tag.waitingCIHint", { branch: tag.default_branch })}
              </p>
            </div>
          </div>
          {canStop && (
            <div className="flex shrink-0 flex-wrap items-center gap-2">
              <Button variant="outline" size="sm" onClick={() => setStopping(true)}>
                {t("planning.release.tag.stop")}
              </Button>
            </div>
          )}
        </section>
        {stopping && (
          <StopReleaseTagDialog
            workspaceId={workspace.id}
            projectId={project.id}
            releaseId={release.id}
            tagName={tag.tag_name}
            commitSHA={tag.commit_sha}
            onClose={() => setStopping(false)}
          />
        )}
      </>
    );
  }

  if (tag.state === "announced") {
    return (
      <>
        <section
          aria-label={t("planning.release.tag.announcedTitle", { tag: tag.tag_name })}
          className="flex flex-wrap items-center justify-between gap-4 rounded-lg border border-border bg-muted/40 p-4"
        >
          <div className="flex min-w-0 flex-1 items-start gap-3">
            <Clock aria-hidden="true" className="mt-0.5 size-4 shrink-0 text-muted-foreground" />
            <div className="min-w-0 flex-1 grid gap-1">
              <p className="font-medium break-words">
                {t("planning.release.tag.announcedTitle", { tag: tag.tag_name })}
              </p>
              <p className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5 text-muted-foreground text-xs tabular-nums">
                <span className="truncate">{tag.repo_name}</span>
                <span aria-hidden="true">·</span>
                <code className="font-mono text-xs">{sha}</code>
                <span aria-hidden="true">·</span>
                <span>{formatDateTime(tag.tag_at)}</span>
                <span aria-hidden="true">·</span>
                <RelativeTime short value={tag.tag_at} />
              </p>
              {tagNow.error && <FormError error={tagNow.error} />}
            </div>
          </div>
          {(canStop || canNow) && (
            <div className="flex shrink-0 flex-wrap items-center gap-2">
              {canStop && (
                <Button variant="outline" size="sm" onClick={() => setStopping(true)}>
                  {t("planning.release.tag.stop")}
                </Button>
              )}
              {canNow && (
                <Button
                  variant="outline"
                  size="sm"
                  pending={tagNow.isPending}
                  onClick={() => tagNow.mutate(release.id)}
                >
                  {t("planning.release.tag.now")}
                </Button>
              )}
            </div>
          )}
        </section>
        {stopping && (
          <StopReleaseTagDialog
            workspaceId={workspace.id}
            projectId={project.id}
            releaseId={release.id}
            tagName={tag.tag_name}
            commitSHA={tag.commit_sha}
            onClose={() => setStopping(false)}
          />
        )}
      </>
    );
  }

  const isWarning = tag.state === "workflow_blocked" || tag.state === "refused";
  const Icon = isWarning ? AlertTriangle : Tag;
  const heading =
    tag.state === "tagging"
      ? t("planning.release.tag.taggingTitle", { tag: tag.tag_name })
      : tag.state === "workflow_blocked"
        ? t("planning.release.tag.workflowBlockedTitle", { tag: tag.tag_name })
        : tag.state === "stopped"
          ? t("planning.release.tag.stoppedTitle", { tag: tag.tag_name })
          : tag.state === "cancelled"
            ? t("planning.release.tag.cancelledTitle", { tag: tag.tag_name })
            : t("planning.release.tag.refusedTitle", { tag: tag.tag_name });
  const detail =
    tag.state === "workflow_blocked"
      ? t("planning.release.tag.workflowBlockedHint")
      : tag.end_note ||
        (tag.end_reason
          ? t(
              `planning.release.tag.reason.${tag.end_reason}` as "planning.release.tag.reason.stopped",
            )
          : "");

  return (
    <div
      role="status"
      className={cn(
        "flex items-start gap-3 rounded-lg border p-4",
        isWarning
          ? "border-[var(--tag-amber)]/40 bg-[var(--tag-amber)]/5"
          : "border-border bg-muted/30",
      )}
    >
      <Icon
        aria-hidden="true"
        className={cn(
          "mt-0.5 size-4 shrink-0",
          isWarning ? "text-[var(--tag-amber)]" : "text-muted-foreground",
        )}
      />
      <div className="min-w-0 flex-1 grid gap-1">
        <p className="font-medium break-words">{heading}</p>
        <p className="flex min-w-0 flex-wrap items-center gap-x-2 text-muted-foreground text-xs tabular-nums">
          <span className="truncate">{tag.repo_name}</span>
          <span aria-hidden="true">·</span>
          <code className="font-mono text-xs">{sha}</code>
        </p>
        {detail && <p className="text-muted-foreground text-sm break-words">{detail}</p>}
      </div>
    </div>
  );
}

/** Dialog to stop an announced release tag with an optional sentence for the lead. */
export function StopReleaseTagDialog({
  workspaceId,
  projectId,
  releaseId,
  tagName,
  commitSHA,
  onClose,
}: {
  workspaceId: string;
  projectId: string;
  releaseId: string;
  tagName: string;
  commitSHA: string;
  onClose: () => void;
}) {
  const stop = useStopReleaseTag(workspaceId, projectId);
  const [note, setNote] = useState("");
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent>
        <form
          className="contents"
          onSubmit={(event) => {
            event.preventDefault();
            stop.mutate({ id: releaseId, note }, { onSuccess: onClose });
          }}
        >
          <DialogHeader>
            <DialogTitle>{t("planning.release.tag.stopTitle", { tag: tagName })}</DialogTitle>
            <DialogDescription>
              {t("planning.release.tag.stopHint", { sha: shortSha(commitSHA) })}
            </DialogDescription>
          </DialogHeader>
          <DialogBody className="grid gap-3">
            <TextAreaField
              label={t("planning.release.tag.stopNoteLabel")}
              placeholder={t("planning.release.tag.stopNotePlaceholder")}
              maxLength={500}
              value={note}
              onChange={(event) => setNote(event.target.value)}
            />
            {stop.error && <FormError error={stop.error} />}
          </DialogBody>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose}>
              {t("common.cancel")}
            </Button>
            <Button type="submit" variant="destructive" pending={stop.isPending}>
              {t("planning.release.tag.stopConfirm")}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
