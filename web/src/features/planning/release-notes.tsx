import { ChevronDown, ChevronUp, ListPlus, Pencil } from "lucide-react";
import { useState } from "react";
import { useDraftReleaseNotes, useSaveRelease } from "@/api/planning";
import type { Release } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Editor, Markdown } from "@/components/editor";
import { FormError } from "@/components/error-state";
import { Section } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { useProject } from "@/features/shell";
import { useDraft } from "@/hooks/use-draft";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";

/** Longer notes are cut off, so that the issues below them stay near. */
const longText = 1_200;
const longLines = 14;

/** The notes of a release: written by hand, drafted from its issues, or left to releasing it. */
export function ReleaseNotes({ release, writable }: { release: Release; writable: boolean }) {
  // Survives leaving the page. Null while nobody writes.
  const [draft, setDraft, sentDraft] = useDraft<string>(`release.${release.id}`);
  const [unfolded, setUnfolded] = useState(false);
  const [asking, setAsking] = useState(false);
  const project = useProject();
  const save = useSaveRelease(project.workspace_id, project.id);
  const suggest = useDraftReleaseNotes();
  const editing = writable && draft !== null;
  const text = draft ?? release.notes;
  const long = release.notes.length > longText || release.notes.split("\n").length > longLines;

  const fill = async () => setDraft(await suggest.mutateAsync(release.id));
  const suggestion = writable && release.done_count > 0 && (
    <Button
      type="button"
      variant="outline"
      className={cn(editing && "sm:ml-auto")}
      size={editing ? "default" : "sm"}
      pending={suggest.isPending}
      onClick={() => (text.trim() ? setAsking(true) : void fill().catch(() => {}))}
    >
      <ListPlus aria-hidden="true" />
      {t("planning.release.notesDraft")}
    </Button>
  );

  return (
    <Section
      title={t("planning.release.notes")}
      actions={
        writable &&
        !editing && (
          <Button variant="outline" size="sm" onClick={() => setDraft(release.notes)}>
            <Pencil aria-hidden="true" />
            {t(release.notes ? "planning.release.notesEdit" : "planning.release.notesWrite")}
          </Button>
        )
      }
    >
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
        <>
          <div className={cn(long && !unfolded && "max-h-72 overflow-hidden border-b")}>
            <Markdown value={release.notes} workspaceId={project.workspace_id} />
          </div>
          {long && (
            <Button
              variant="ghost"
              size="sm"
              edge="start"
              className="text-muted-foreground"
              aria-expanded={unfolded}
              onClick={() => setUnfolded(!unfolded)}
            >
              {unfolded ? <ChevronUp aria-hidden="true" /> : <ChevronDown aria-hidden="true" />}
              {t(unfolded ? "planning.release.notesLess" : "planning.release.notesMore")}
            </Button>
          )}
        </>
      ) : (
        <>
          <p className="text-muted-foreground">
            {t(
              release.state === "planned"
                ? "planning.release.notesLater"
                : "planning.release.noNotes",
            )}
          </p>
          {suggestion}
        </>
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
    </Section>
  );
}
