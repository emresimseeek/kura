import { ChevronDown, ChevronRight, Package, Pencil, Plus, Trash2 } from "lucide-react";
import { useState } from "react";
import { useIssues } from "@/api/issues";
import { useDeleteRelease, useReleases, useReorder, useSaveRelease } from "@/api/planning";
import { canWriteProject } from "@/api/projects";
import type { Release, ReleaseState } from "@/api/types";
import { Choice } from "@/components/choice";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { DatePicker } from "@/components/date-picker";
import { Editor, Markdown } from "@/components/editor";
import { EmptyState } from "@/components/empty-state";
import { ErrorState, FormError } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { StatusIcon } from "@/components/issue-icons";
import { Actions } from "@/components/layout";
import { ListSkeleton } from "@/components/skeletons";
import { SortableList } from "@/components/sortable-list";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { CutOffNotice, openIssue } from "@/features/issues";
import { TopBar, useProject, useWorkspace } from "@/features/shell";
import { useDraft } from "@/hooks/use-draft";
import { t } from "@/i18n";
import { formatDay } from "@/lib/format";
import { IssueProgress } from "../progress";

const states: ReleaseState[] = ["planned", "released", "archived"];

type Open = { kind: "edit"; release: Release | null } | { kind: "delete"; release: Release } | null;

export default function ReleasesRoute() {
  const workspace = useWorkspace();
  const project = useProject();
  const releases = useReleases(project.id);
  const remove = useDeleteRelease(workspace.id, project.id);
  const reorder = useReorder(workspace.id, project.id, "releases");
  const [open, setOpen] = useState<Open>(null);
  const [expanded, setExpanded] = useState<string | null>(null);
  const writable = canWriteProject(project);
  const close = () => setOpen(null);

  const create = writable && (
    <Button onClick={() => setOpen({ kind: "edit", release: null })}>
      <Plus aria-hidden="true" />
      {t("planning.release.create")}
    </Button>
  );

  return (
    <>
      <TopBar title={t("planning.release.title")} actions={releases.data?.length ? create : null} />
      {releases.isPending && <ListSkeleton rows={4} />}
      {releases.isError && (
        <ErrorState error={releases.error} onRetry={() => void releases.refetch()} />
      )}
      {releases.data?.length === 0 && (
        <EmptyState
          icon={Package}
          title={t("planning.release.emptyTitle")}
          description={t("planning.release.emptyDescription")}
          action={create}
        />
      )}
      <SortableList
        items={releases.data ?? []}
        disabled={!writable || (releases.data?.length ?? 0) < 2}
        onMove={(id, afterId) => reorder.mutateAsync({ id, afterId })}
        className="divide-y"
        rowClassName="px-(--gutter) py-2"
      >
        {(release, handle) => {
          const shown = expanded === release.id;
          return (
            <>
              <div className="flex flex-wrap items-center gap-3">
                {handle}
                <button
                  type="button"
                  aria-expanded={shown}
                  onClick={() => setExpanded(shown ? null : release.id)}
                  className="flex min-w-0 flex-1 basis-56 items-center gap-2 rounded-sm text-left outline-none focus-visible:ring-2 focus-visible:ring-ring"
                >
                  {shown ? (
                    <ChevronDown aria-hidden="true" className="size-4 shrink-0" />
                  ) : (
                    <ChevronRight aria-hidden="true" className="size-4 shrink-0" />
                  )}
                  <span className="truncate font-medium">{release.name}</span>
                  <span className="shrink-0 rounded-md border px-1.5 text-muted-foreground text-xs">
                    {t(`planning.release.${release.state}`)}
                  </span>
                  {release.release_date && (
                    <span className="shrink-0 text-muted-foreground text-xs tabular-nums">
                      {formatDay(release.release_date)}
                    </span>
                  )}
                </button>
                <IssueProgress done={release.done_count} total={release.issue_count} />
                {writable && (
                  <Actions>
                    <IconButton
                      label={t("planning.editNamed", { name: release.name })}
                      onClick={() => setOpen({ kind: "edit", release })}
                    >
                      <Pencil aria-hidden="true" />
                    </IconButton>
                    <IconButton
                      label={t("planning.deleteNamed", { name: release.name })}
                      onClick={() => setOpen({ kind: "delete", release })}
                    >
                      <Trash2 aria-hidden="true" />
                    </IconButton>
                  </Actions>
                )}
              </div>
              {shown && <ReleaseDetail release={release} />}
            </>
          );
        }}
      </SortableList>
      {open?.kind === "edit" && <ReleaseDialog release={open.release} onClose={close} />}
      {open?.kind === "delete" && (
        <ConfirmDialog
          open
          onOpenChange={(next) => !next && close()}
          title={t("planning.deleteNamed", { name: open.release.name })}
          description={t("planning.release.deleteDescription")}
          confirmLabel={t("common.delete")}
          onConfirm={() => remove.mutateAsync(open.release.id)}
        />
      )}
    </>
  );
}

function ReleaseDetail({ release }: { release: Release }) {
  const workspace = useWorkspace();
  const project = useProject();
  const issues = useIssues(workspace.id, {
    project_id: project.id,
    release_id: [release.id],
  });
  return (
    <div className="grid grid-cols-1 gap-3 py-3 pl-6 [--gutter:0px]">
      {release.notes ? (
        <div className="max-w-prose">
          <Markdown value={release.notes} workspaceId={workspace.id} />
        </div>
      ) : (
        <p className="text-muted-foreground">{t("planning.release.noNotes")}</p>
      )}
      <h2 className="font-medium">{t("planning.release.issues")}</h2>
      <CutOffNotice list={issues.data} />
      {issues.isPending && <ListSkeleton rows={3} />}
      {issues.isError && <ErrorState error={issues.error} onRetry={() => void issues.refetch()} />}
      {issues.data?.items.length === 0 && (
        <p className="text-muted-foreground">{t("planning.release.noIssues")}</p>
      )}
      <ul>
        {issues.data?.items.map((issue) => {
          const status = project.statuses.find((item) => item.id === issue.status_id);
          return (
            <li key={issue.id}>
              <button
                type="button"
                onClick={() => openIssue(issue.key)}
                className="flex h-8 w-full items-center gap-2 rounded-md px-1 text-left outline-none hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring"
              >
                {status && <StatusIcon status={status} />}
                <span className="shrink-0 text-muted-foreground tabular-nums">{issue.key}</span>
                <span className="truncate">{issue.title}</span>
              </button>
            </li>
          );
        })}
      </ul>
    </div>
  );
}

function ReleaseDialog({ release, onClose }: { release: Release | null; onClose: () => void }) {
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent aria-describedby={undefined}>
        <ReleaseForm release={release} onClose={onClose} />
      </DialogContent>
    </Dialog>
  );
}

function ReleaseForm({ release, onClose }: { release: Release | null; onClose: () => void }) {
  const workspace = useWorkspace();
  const project = useProject();
  const save = useSaveRelease(workspace.id, project.id);
  const [name, setName] = useState(release?.name ?? "");
  // The long part survives closing the dialog.
  const [draft, setDraft] = useDraft<string>(`release.${release?.id ?? project.id}`);
  const notes = draft ?? release?.notes ?? "";
  const [date, setDate] = useState(release?.release_date ?? null);
  const [state, setState] = useState<ReleaseState>(release?.state ?? "planned");
  const discard = () => {
    setDraft(null);
    onClose();
  };
  const submit = release ? t("planning.release.save") : t("planning.release.create");
  return (
    <form
      className="grid min-w-0 gap-4"
      onSubmit={(event) => {
        event.preventDefault();
        const input = { name: name.trim(), notes, release_date: date ?? "" };
        save.mutate(
          { id: release?.id, input: release ? { ...input, state } : input },
          { onSuccess: discard },
        );
      }}
    >
      <DialogHeader>
        <DialogTitle>{release ? t("planning.release.editTitle") : submit}</DialogTitle>
      </DialogHeader>
      <TextField
        label={t("planning.name")}
        value={name}
        maxLength={80}
        required
        onChange={(event) => setName(event.target.value)}
      />
      <div className="flex flex-wrap gap-4">
        <div className="grid gap-2">
          <span aria-hidden="true">{t("planning.release.date")}</span>
          <DatePicker value={date} onChange={setDate} label={t("planning.release.date")} />
        </div>
        {release && (
          <div className="grid gap-2">
            <span aria-hidden="true">{t("planning.release.state")}</span>
            <Choice
              label={t("planning.release.state")}
              value={state}
              onChange={setState}
              options={states.map((value) => ({ value, label: t(`planning.release.${value}`) }))}
            />
          </div>
        )}
      </div>
      <Editor
        value={notes}
        onChange={setDraft}
        placeholder={t("planning.release.notes")}
        workspaceId={workspace.id}
        compact
      />
      <FormError error={save.error} />
      <DialogFooter>
        <Button type="button" variant="outline" onClick={discard}>
          {t("common.cancel")}
        </Button>
        <Button type="submit" pending={save.isPending} disabled={!name.trim()}>
          {submit}
        </Button>
      </DialogFooter>
    </form>
  );
}
