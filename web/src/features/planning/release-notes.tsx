import { ListPlus, Pencil } from "lucide-react";
import { useState } from "react";
import { toast } from "sonner";
import { useDraftReleaseNotes, useSaveRelease } from "@/api/planning";
import type { Release } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Editor, Markdown } from "@/components/editor";
import { FormError } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { Button } from "@/components/ui/button";
import { useProject } from "@/features/shell";
import { useDraft } from "@/hooks/use-draft";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { CompareNotesDialog } from "./release-dialogs";
import { BlockHead, touchable } from "./release-parts";

/** Unsaved notes survive leaving the page. Null while nobody writes. */
const useNotesDraft = (release: Release) => useDraft<string>(`release.${release.id}`);

/** Opens the notes of a release for writing, from beside its name. */
export function EditNotes({ release }: { release: Release }) {
  const [draft, setDraft] = useNotesDraft(release);
  return (
    <IconButton
      label={t(release.notes ? "planning.release.notesEdit" : "planning.release.notesWrite")}
      disabled={draft !== null}
      onClick={() => setDraft(release.notes)}
    >
      <Pencil aria-hidden="true" />
    </IconButton>
  );
}

/** The notes of a release: written by hand, drafted from its issues, or left to releasing it. */
export function ReleaseNotes({ release, writable }: { release: Release; writable: boolean }) {
  const [draft, setDraft, sentDraft] = useNotesDraft(release);
  const [asking, setAsking] = useState(false);
  const project = useProject();
  const save = useSaveRelease(project.workspace_id, project.id);
  const suggest = useDraftReleaseNotes();
  const editing = writable && draft !== null;
  const planned = release.state === "planned";
  const text = draft ?? release.notes;

  const fill = async () => setDraft(await suggest.mutateAsync(release.id));
  const suggestion = writable && release.done_count > 0 && (
    <Button
      type="button"
      variant="outline"
      className="sm:ml-auto"
      pending={suggest.isPending}
      onClick={() => (text.trim() ? setAsking(true) : void fill().catch(() => {}))}
    >
      <ListPlus aria-hidden="true" />
      {t("planning.release.notesDraft")}
    </Button>
  );

  const content = (
    <div className="grid min-w-0 max-w-[72ch] grid-cols-1 gap-3">
      {writable && !editing && <OtherNotes release={release} />}
      {editing ? (
        <form
          className="grid grid-cols-1 gap-3"
          onSubmit={(event) => {
            event.preventDefault();
            save.mutate(
              { id: release.id, input: { notes: draft } },
              { onSuccess: () => sentDraft(draft) },
            );
          }}
        >
          <Editor
            value={draft}
            onChange={setDraft}
            placeholder={t("planning.release.notes")}
            workspaceId={project.workspace_id}
            autoFocus
            compact
          />
          {release.notes_from === "github" && (
            <p className="text-muted-foreground">{t("planning.release.notesFollow")}</p>
          )}
          <FormError error={save.error} />
          <div className="flex flex-wrap gap-2">
            <Button type="submit" pending={save.isPending}>
              {t("planning.release.notesSave")}
            </Button>
            <Button
              type="button"
              variant="outline"
              onClick={() => {
                setDraft(null);
                save.reset();
              }}
            >
              {t("common.cancel")}
            </Button>
            {suggestion}
          </div>
        </form>
      ) : release.notes ? (
        <div className="release-notes min-w-0">
          <Markdown value={release.notes} workspaceId={project.workspace_id} />
        </div>
      ) : (
        <p className="text-muted-foreground">
          {t(planned ? "planning.release.notesLater" : "planning.release.noNotes")}
        </p>
      )}
      {asking && (
        <ConfirmDialog
          open
          onOpenChange={setAsking}
          title={t("planning.release.notesReplace")}
          description={t("planning.release.notesReplaceDescription")}
          confirmLabel={t("planning.release.notesReplaceConfirm")}
          destructive={false}
          onConfirm={fill}
        />
      )}
    </div>
  );
  // What is out is its text. No heading says so.
  if (!planned) return <section aria-label={t("planning.release.notes")}>{content}</section>;
  return (
    <section className="grid grid-cols-1 gap-3">
      <BlockHead
        title={t("planning.release.notes")}
        actions={
          writable &&
          !editing && (
            <Button variant="ghost" size="sm" onClick={() => setDraft(release.notes)}>
              <Pencil aria-hidden="true" />
              {t(release.notes ? "planning.release.notesEdit" : "planning.release.notesWrite")}
            </Button>
          )
        }
      />
      {content}
    </section>
  );
}

/** Says that GitHub has other notes than those that somebody wrote here, which win until then. */
function OtherNotes({ release }: { release: Release }) {
  const project = useProject();
  const save = useSaveRelease(project.workspace_id, project.id);
  const [comparing, setComparing] = useState(false);
  const theirs = release.git?.other_notes;
  if (!theirs) return null;
  const own = release.notes;
  const use = () =>
    save.mutate(
      { id: release.id, input: { notes_from: "github" } },
      {
        onSuccess: () =>
          toast.success(t("planning.release.otherNotesUsed"), {
            action: {
              label: t("issues.action.undo"),
              onClick: () => save.mutate({ id: release.id, input: { notes: own } }),
            },
          }),
      },
    );
  return (
    <div
      className={cn("flex min-h-7 flex-wrap items-center gap-x-4 text-muted-foreground", touchable)}
    >
      <span>{t("planning.release.otherNotes")}</span>
      <Button
        variant="link"
        size="sm"
        className="px-0 text-foreground"
        onClick={() => setComparing(true)}
      >
        {t("planning.release.otherNotesCompare")}
      </Button>
      <Button
        variant="link"
        size="sm"
        className="px-0 text-foreground"
        pending={save.isPending}
        onClick={use}
      >
        {t("planning.release.otherNotesUse")}
      </Button>
      {comparing && (
        <CompareNotesDialog
          release={release}
          theirs={theirs}
          onUse={use}
          onClose={() => setComparing(false)}
        />
      )}
    </div>
  );
}
