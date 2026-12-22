import { Copy, ExternalLink } from "lucide-react";
import { useState } from "react";
import { toast } from "sonner";
import { useReleaseRepo } from "@/api/git";
import {
  useDeleteRelease,
  useDraftReleaseNotes,
  useReleases,
  useSaveRelease,
  useShipRelease,
} from "@/api/planning";
import type { Release } from "@/api/types";
import { LabeledChoice } from "@/components/choice";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Markdown } from "@/components/editor";
import { FormError } from "@/components/error-state";
import { TextField } from "@/components/text-field";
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
import { useProject } from "@/features/shell";
import { useToday } from "@/hooks/use-today";
import { t } from "@/i18n";
import { copyText } from "@/lib/clipboard";
import { formatDay } from "@/lib/format";
import { DateField } from "./date-field";
import { nextName, sortReleases } from "./release-data";

interface ReleaseDialogProps {
  /** Null for a new one. */
  release: Release | null;
  onSaved?: (release: Release) => void;
  onClose: () => void;
}

/** The name and the date of a release. Everything else is on its page. */
export function ReleaseDialog(props: ReleaseDialogProps) {
  return (
    <Dialog open onOpenChange={(open) => !open && props.onClose()}>
      <DialogContent aria-describedby={undefined}>
        <ReleaseForm {...props} />
      </DialogContent>
    </Dialog>
  );
}

function ReleaseForm({ release, onSaved, onClose }: ReleaseDialogProps) {
  const project = useProject();
  const save = useSaveRelease(project.workspace_id, project.id);
  const today = useToday();
  const names = useReleases(project.id).data?.map((item) => item.name) ?? [];
  const [name, setName] = useState(release?.name ?? nextName(names, Number(today.slice(0, 4))));
  const [date, setDate] = useState(release?.release_date ?? null);
  // Once it is out there, the day is the one from there.
  const { git } = release ?? { git: null };
  const fixed = release?.state !== "planned" && git?.published_at && !git.draft && !git.gone;
  const submit = release ? t("planning.release.save") : t("planning.release.create");
  return (
    <form
      className="contents"
      onSubmit={(event) => {
        event.preventDefault();
        save.mutate(
          {
            id: release?.id,
            input: { name: name.trim(), ...(!fixed && { release_date: date ?? "" }) },
          },
          {
            onSuccess: (saved) => {
              onClose();
              onSaved?.(saved);
            },
          },
        );
      }}
    >
      <DialogHeader>
        <DialogTitle>{release ? t("planning.release.editTitle") : submit}</DialogTitle>
      </DialogHeader>
      <DialogBody>
        <TextField
          label={t("planning.name")}
          value={name}
          maxLength={80}
          required
          onChange={(event) => setName(event.target.value)}
        />
        {fixed ? (
          <TextField
            label={t("planning.release.date")}
            description={t("planning.release.gitHubDate")}
            value={date ? formatDay(date) : ""}
            disabled
          />
        ) : (
          <DateField label={t("planning.release.date")} value={date} onChange={setDate} />
        )}
      </DialogBody>
      <FormError error={save.error} messages={{ exists: t("planning.release.nameTaken") }} />
      <DialogFooter>
        <Button type="button" variant="outline" onClick={onClose}>
          {t("common.cancel")}
        </Button>
        <Button type="submit" pending={save.isPending} disabled={!name.trim()}>
          {submit}
        </Button>
      </DialogFooter>
    </form>
  );
}

/** Asks before a release goes out: its date, and where its open issues go. */
export function ShipReleaseDialog({
  release,
  releases,
  onShipped,
  onClose,
}: {
  release: Release;
  /** All of the project. The open issues can go to another planned one. */
  releases: Release[];
  onShipped?: () => unknown;
  onClose: () => void;
}) {
  const project = useProject();
  const today = useToday();
  const others = sortReleases(releases).filter(
    (item) => item.state === "planned" && item.id !== release.id,
  );
  const [date, setDate] = useState<string | null>(today);
  const [target, setTarget] = useState(others[0]?.id ?? "none");
  const ship = useShipRelease(project.workspace_id, project.id);
  const repo = useReleaseRepo(project.id);
  const open = release.issue_count - release.done_count;
  const notes = release.notes
    ? t("planning.release.shipKeepNotes")
    : release.done_count > 0
      ? t("planning.release.shipNotes", { count: release.done_count })
      : t("planning.release.shipNoNotes");
  return (
    <ConfirmDialog
      open
      onOpenChange={(next) => !next && onClose()}
      title={t("planning.release.shipTitle", { name: release.name })}
      description={
        <>
          {t("planning.release.shipDescription")} {notes} {t("planning.release.shipWebhooks")}
          {repo && ` ${t("planning.release.shipGitHub")}`}
        </>
      }
      confirmLabel={t("planning.release.ship")}
      destructive={false}
      onConfirm={async () => {
        const day = date ?? today;
        await ship.mutateAsync({
          id: release.id,
          date: day === release.release_date ? undefined : day,
          moveOpenTo: open > 0 && target !== "stay" ? target : undefined,
        });
        toast.success(t("planning.release.shipped", { name: release.name }));
        onShipped?.();
      }}
    >
      <DateField label={t("planning.release.date")} value={date} onChange={setDate} />
      {open > 0 && (
        <LabeledChoice
          label={t("planning.release.shipOpen", { count: open })}
          value={target}
          onChange={setTarget}
          options={[
            ...others.map((item) => ({ value: item.id, label: item.name })),
            { value: "none", label: t("planning.release.shipOpenOut") },
            { value: "stay", label: t("planning.release.shipOpenStay", { name: release.name }) },
          ]}
        />
      )}
    </ConfirmDialog>
  );
}

export function DeleteReleaseDialog({
  release,
  onDeleted,
  onClose,
}: {
  release: Release;
  onDeleted?: () => unknown;
  onClose: () => void;
}) {
  const project = useProject();
  const remove = useDeleteRelease(project.workspace_id, project.id);
  return (
    <ConfirmDialog
      open
      onOpenChange={(next) => !next && onClose()}
      title={t("planning.deleteNamed", { name: release.name })}
      description={t("planning.release.deleteDescription")}
      confirmLabel={t("common.delete")}
      onConfirm={async () => {
        await remove.mutateAsync(release.id);
        await onDeleted?.();
      }}
    />
  );
}

/** An address holds only so much. Longer notes go to the form by hand. */
export function FormNotesDialog({
  release,
  address,
  onClose,
}: {
  release: Release;
  address: string;
  onClose: () => void;
}) {
  const draft = useDraftReleaseNotes();
  const copy = async () => {
    const copied = await copyText(release.notes || draft.mutateAsync(release.id));
    if (copied) toast.success(t("planning.release.formCopied"));
  };
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("planning.release.formNotes")}</DialogTitle>
          <DialogDescription>{t("planning.release.formNotesHint")}</DialogDescription>
        </DialogHeader>
        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            pending={draft.isPending}
            onClick={() => void copy().catch(() => {})}
          >
            <Copy aria-hidden="true" />
            {t("planning.release.formCopy")}
          </Button>
          <Button asChild>
            <a href={address} target="_blank" rel="noreferrer" onClick={onClose}>
              <ExternalLink aria-hidden="true" />
              {t("planning.release.formOpen")}
            </a>
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/** The notes of both sides beside each other, or below each other where there is little room. */
export function CompareNotesDialog({
  release,
  theirs,
  onUse,
  onClose,
}: {
  release: Release;
  theirs: string;
  onUse: () => void;
  onClose: () => void;
}) {
  const project = useProject();
  const sides = [
    { title: t("planning.release.otherNotesHere"), notes: release.notes },
    { title: t("planning.release.gitHub"), notes: theirs },
  ];
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent aria-describedby={undefined} className="sm:max-w-5xl">
        <DialogHeader>
          <DialogTitle>{t("planning.release.notes")}</DialogTitle>
        </DialogHeader>
        <DialogBody>
          <div className="grid grid-cols-1 gap-8 @2xl:grid-cols-2">
            {sides.map(({ title, notes }) => (
              <section key={title} className="grid min-w-0 grid-cols-1 content-start gap-3">
                <h3 className="flex h-9 items-center border-b font-medium">{title}</h3>
                <div className="release-notes min-w-0">
                  <Markdown value={notes} workspaceId={project.workspace_id} />
                </div>
              </section>
            ))}
          </div>
        </DialogBody>
        <DialogFooter>
          <Button type="button" variant="outline" onClick={onClose}>
            {t("planning.release.otherNotesKeep")}
          </Button>
          <Button
            type="button"
            onClick={() => {
              onClose();
              onUse();
            }}
          >
            {t("planning.release.otherNotesUseThose")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
