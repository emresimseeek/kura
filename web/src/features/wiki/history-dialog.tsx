import { useState } from "react";
import { usePageHistory } from "@/api/activity";
import { byteLength } from "@/api/limits";
import { useFindUser } from "@/api/members";
import type { Page, Revision } from "@/api/types";
import { useRestorePage, useRevision, useRevisions } from "@/api/wiki";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { ErrorState } from "@/components/error-state";
import { RelativeTime } from "@/components/relative-time";
import { ListSkeleton, TextSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { UserAvatar } from "@/components/user-avatar";
import { useActivityText } from "@/features/planning";
import { t } from "@/i18n";
import { creditName } from "@/lib/credit";
import { formatBytes, formatDateTime } from "@/lib/format";
import { cn } from "@/lib/utils";
import { collapseDiff, diffLines } from "./diff";
import { useCanEdit, useWiki } from "./space";

interface HistoryDialogProps {
  page: Page;
  /** Opens with what has changed since this version. */
  since?: number;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

export function HistoryDialog({ page, since, open, onOpenChange }: HistoryDialogProps) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-4xl">
        <DialogHeader>
          <DialogTitle>{t("wiki.history.title")}</DialogTitle>
          <DialogDescription>{t("wiki.history.description")}</DialogDescription>
        </DialogHeader>
        {open && (
          <Tabs
            defaultValue="versions"
            className="flex min-h-0 flex-1 flex-col gap-4 [--gutter:0px]"
          >
            <TabsList>
              <TabsTrigger value="versions">{t("wiki.history.versions")}</TabsTrigger>
              <TabsTrigger value="events">{t("wiki.history.events")}</TabsTrigger>
            </TabsList>
            <TabsContent value="versions" className="flex min-h-0 flex-col">
              <History page={page} since={since} onDone={() => onOpenChange(false)} />
            </TabsContent>
            <TabsContent value="events" className="min-h-0 overflow-y-auto">
              <Events page={page} />
            </TabsContent>
          </Tabs>
        )}
      </DialogContent>
    </Dialog>
  );
}

function History({
  page,
  since,
  onDone,
}: Pick<HistoryDialogProps, "page" | "since"> & { onDone: () => void }) {
  const wiki = useWiki();
  const revisions = useRevisions(page.id);
  const findUser = useFindUser(wiki.workspaceId);
  const [chosen, setChosen] = useState(since);
  const selected = chosen ?? revisions.data?.[0]?.revision;

  if (revisions.isPending) return <ListSkeleton rows={4} />;
  if (revisions.isError) {
    return <ErrorState error={revisions.error} onRetry={() => void revisions.refetch()} />;
  }
  const index = revisions.data.findIndex((item) => item.revision === selected);

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-4 sm:flex-row">
      {/* The text stands on the edge of the dialog, the fill of the chosen version 8 px outside. */}
      <ul className="-mx-2 max-h-40 shrink-0 overflow-y-auto sm:max-h-none sm:w-60">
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
                {creditName(findUser(item.author_id), item.imported_name)}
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
          against={selected === since ? "current" : "previous"}
          onDone={onDone}
        />
      )}
    </div>
  );
}

/** Everything that happened to the page, such as moves, labels and files. */
function Events({ page }: { page: Page }) {
  const wiki = useWiki();
  const history = usePageHistory(page.id);
  const findUser = useFindUser(wiki.workspaceId);
  const describe = useActivityText(wiki.workspaceId);

  if (history.isPending) return <ListSkeleton rows={4} />;
  if (history.isError) {
    return <ErrorState error={history.error} onRetry={() => void history.refetch()} />;
  }
  return (
    <>
      <ol className="divide-y border-y">
        {history.data.pages.flat().map((event) => (
          <li key={event.id} className="flex min-h-9 items-center gap-2 py-1">
            <UserAvatar user={findUser(event.actor_id)} size="sm" decorative />
            <span className="min-w-0 flex-1 break-words">{describe({ event: event })}</span>
            <RelativeTime
              value={event.created_at}
              className="shrink-0 text-muted-foreground text-xs"
            />
          </li>
        ))}
      </ol>
      {history.hasNextPage && (
        <Button
          variant="outline"
          className="mt-3"
          pending={history.isFetchingNextPage}
          onClick={() => void history.fetchNextPage()}
        >
          {t("planning.inbox.more")}
        </Button>
      )}
    </>
  );
}

interface ComparisonProps {
  page: Page;
  revision: Revision;
  previous: number | undefined;
  /** What it is compared with at first. */
  against: "previous" | "current";
  onDone: () => void;
}

function Comparison({ page, revision, previous, against, onDone }: ComparisonProps) {
  const editable = useCanEdit(page);
  const current = revision.revision === page.revision;
  const [mode, setMode] = useState(against);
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
          spacing={0}
          value={mode}
          onValueChange={(value) => value && setMode(value as "previous" | "current")}
          aria-label={t("wiki.history.compare")}
        >
          <ToggleGroupItem value="previous">{t("wiki.history.changes")}</ToggleGroupItem>
          <ToggleGroupItem value="current">{t("wiki.history.sinceThen")}</ToggleGroupItem>
        </ToggleGroup>
        {editable && !current && (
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
        <Diff from={from} to={to} html={page.kind === "html"} />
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

const maxHtmlDiffChars = 200_000;

function Diff({ from, to, html }: { from: Text; to: Text; html?: boolean }) {
  const titleChanged = from.title !== to.title;
  if (from.body === to.body && !titleChanged) {
    return <p className="py-6 text-muted-foreground">{t("wiki.history.same")}</p>;
  }
  if (html && from.body.length + to.body.length > maxHtmlDiffChars) {
    return (
      <div className="min-h-0 flex-1 overflow-auto rounded-lg border py-2">
        {titleChanged && (
          <div className="mb-2 border-b pb-1 text-sm">
            {from.title && <DiffRow kind="removed" text={from.title} />}
            <DiffRow kind="added" text={to.title} />
          </div>
        )}
        <p className="px-3 text-muted-foreground text-sm">
          {from.body === to.body
            ? t("wiki.history.same")
            : t("wiki.html.diffTooLarge", {
                from: formatBytes(byteLength(from.body)),
                to: formatBytes(byteLength(to.body)),
              })}
        </p>
      </div>
    );
  }
  const lines = diffLines(from.body, to.body);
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
