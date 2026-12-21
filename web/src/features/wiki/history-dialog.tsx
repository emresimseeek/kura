import { useState } from "react";
import { useFindUser } from "@/api/members";
import type { Page, Revision } from "@/api/types";
import { useRestorePage, useRevision, useRevisions } from "@/api/wiki";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { ErrorState } from "@/components/error-state";
import { ListSkeleton, TextSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { t } from "@/i18n";
import { formatDateTime } from "@/lib/format";
import { cn } from "@/lib/utils";
import { collapseDiff, diffLines } from "./diff";
import { useWiki } from "./space";

interface HistoryDialogProps {
  page: Page;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

export function HistoryDialog({ page, open, onOpenChange }: HistoryDialogProps) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="flex max-h-[85vh] flex-col sm:max-w-4xl">
        <DialogHeader>
          <DialogTitle>{t("wiki.history.title")}</DialogTitle>
          <DialogDescription>{t("wiki.history.description")}</DialogDescription>
        </DialogHeader>
        {open && <History page={page} onDone={() => onOpenChange(false)} />}
      </DialogContent>
    </Dialog>
  );
}

function History({ page, onDone }: { page: Page; onDone: () => void }) {
  const wiki = useWiki();
  const revisions = useRevisions(page.id);
  const findUser = useFindUser(wiki.workspaceId);
  const [chosen, setChosen] = useState<number>();
  const selected = chosen ?? revisions.data?.[0]?.revision;

  if (revisions.isPending) return <ListSkeleton rows={4} />;
  if (revisions.isError) {
    return <ErrorState error={revisions.error} onRetry={() => void revisions.refetch()} />;
  }
  const index = revisions.data.findIndex((item) => item.revision === selected);

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-4 sm:flex-row">
      <ul className="max-h-40 shrink-0 overflow-y-auto sm:max-h-none sm:w-56">
        {revisions.data.map((item) => (
          <li key={item.revision}>
            <button
              type="button"
              aria-current={item.revision === selected}
              onClick={() => setChosen(item.revision)}
              className="grid w-full rounded-md px-2 py-1 text-left outline-none hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring aria-current:bg-muted aria-current:font-medium"
            >
              <span className="tabular-nums">{formatDateTime(item.created_at)}</span>
              <span className="truncate font-normal text-muted-foreground text-xs">
                {t("wiki.history.version", { number: item.revision })} ·{" "}
                {findUser(item.author_id)?.name ?? t("common.unknownUser")}
              </span>
              {item.note && (
                <span className="truncate font-normal text-muted-foreground text-xs">
                  {item.note}
                </span>
              )}
            </button>
          </li>
        ))}
      </ul>
      {index >= 0 && (
        <Comparison
          key={selected}
          page={page}
          revision={revisions.data[index] as Revision}
          previous={revisions.data[index + 1]?.revision}
          onDone={onDone}
        />
      )}
    </div>
  );
}

interface ComparisonProps {
  page: Page;
  revision: Revision;
  previous: number | undefined;
  onDone: () => void;
}

function Comparison({ page, revision, previous, onDone }: ComparisonProps) {
  const wiki = useWiki();
  const current = revision.revision === page.revision;
  const [mode, setMode] = useState<"previous" | "current">("previous");
  const [confirming, setConfirming] = useState(false);
  const version = useRevision(page.id, revision.revision);
  const before = useRevision(page.id, mode === "previous" ? previous : undefined);
  const restore = useRestorePage(page.id);

  const failed = version.isError ? version : before.isError ? before : null;
  const loading =
    version.isPending || (mode === "previous" && previous !== undefined && before.isPending);
  // Against the version before: what this one changed. Against now: what happened since.
  const from =
    mode === "previous"
      ? { title: before.data?.title ?? "", body: before.data?.body ?? "" }
      : { title: version.data?.title ?? "", body: version.data?.body ?? "" };
  const to =
    mode === "previous"
      ? { title: version.data?.title ?? "", body: version.data?.body ?? "" }
      : { title: page.title, body: page.body };

  return (
    <div className="flex min-h-0 min-w-0 flex-1 flex-col gap-2">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <ToggleGroup
          type="single"
          variant="outline"
          size="sm"
          value={mode}
          onValueChange={(value) => value && setMode(value as "previous" | "current")}
          aria-label={t("wiki.history.compare")}
        >
          <ToggleGroupItem value="previous">{t("wiki.history.changes")}</ToggleGroupItem>
          <ToggleGroupItem value="current">{t("wiki.history.sinceThen")}</ToggleGroupItem>
        </ToggleGroup>
        {wiki.canWrite && !current && (
          <Button variant="outline" size="sm" onClick={() => setConfirming(true)}>
            {t("wiki.history.restore")}
          </Button>
        )}
      </div>
      {failed ? (
        <ErrorState error={failed.error} onRetry={() => void failed.refetch()} />
      ) : loading ? (
        <TextSkeleton lines={8} />
      ) : (
        <Diff from={from} to={to} />
      )}
      <ConfirmDialog
        open={confirming}
        onOpenChange={setConfirming}
        destructive={false}
        title={t("wiki.history.restoreTitle", { number: revision.revision })}
        description={t("wiki.history.restoreDescription")}
        confirmLabel={t("wiki.history.restore")}
        onConfirm={async () => {
          await restore.mutateAsync(revision.revision);
          onDone();
        }}
      />
    </div>
  );
}

type Text = { title: string; body: string };

function Diff({ from, to }: { from: Text; to: Text }) {
  const lines = diffLines(from.body, to.body);
  const titleChanged = from.title !== to.title;
  if (!titleChanged && lines.every((line) => line.kind === "same")) {
    return <p className="py-6 text-muted-foreground">{t("wiki.history.same")}</p>;
  }
  return (
    <div className="min-h-0 flex-1 overflow-auto rounded-lg border py-1 font-mono text-xs">
      {titleChanged && (
        <div className="mb-1 border-b pb-1 font-sans text-sm">
          {from.title && <DiffRow kind="removed" text={from.title} />}
          <DiffRow kind="added" text={to.title} />
        </div>
      )}
      {collapseDiff(lines).map((block) =>
        block.kind === "skipped" ? (
          <p key={block.index} className="px-3 py-1 font-sans text-muted-foreground">
            {t("wiki.history.unchanged", { count: block.count })}
          </p>
        ) : (
          <DiffRow key={block.index} kind={block.kind} text={block.text} />
        ),
      )}
    </div>
  );
}

function DiffRow({ kind, text }: { kind: "same" | "added" | "removed"; text: string }) {
  return (
    <div
      className={cn(
        "flex gap-2 px-3 leading-5",
        kind === "added" && "bg-[color-mix(in_oklch,var(--primary)_12%,transparent)]",
        kind === "removed" && "bg-destructive/10",
      )}
    >
      <span aria-hidden="true" className="w-2 shrink-0 select-none">
        {kind === "added" ? "+" : kind === "removed" ? "−" : ""}
      </span>
      {kind !== "same" && (
        <span className="sr-only">
          {t(kind === "added" ? "wiki.history.added" : "wiki.history.removed")}
        </span>
      )}
      <span className="min-w-0 whitespace-pre-wrap break-words">{text}</span>
    </div>
  );
}
