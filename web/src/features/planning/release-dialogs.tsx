import { useState } from "react";
import { toast } from "sonner";
import {
  useChangeReleaseIssues,
  useDeleteRelease,
  useSaveRelease,
  useShipRelease,
} from "@/api/planning";
import type { Release } from "@/api/types";
import { LabeledChoice } from "@/components/choice";
import { ConfirmDialog } from "@/components/confirm-dialog";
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
import { DateField } from "./date-field";
import { sortReleases } from "./release-data";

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
      <DialogContent {...(props.release ? { "aria-describedby": undefined } : {})}>
        <ReleaseForm {...props} />
      </DialogContent>
    </Dialog>
  );
}

function ReleaseForm({ release, onSaved, onClose }: ReleaseDialogProps) {
  const project = useProject();
  const save = useSaveRelease(project.workspace_id, project.id);
  const [name, setName] = useState(release?.name ?? "");
  const [date, setDate] = useState(release?.release_date ?? null);
  const submit = release ? t("planning.release.save") : t("planning.release.create");
  return (
    <form
      className="contents"
      onSubmit={(event) => {
        event.preventDefault();
        save.mutate(
          { id: release?.id, input: { name: name.trim(), release_date: date ?? "" } },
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
        {!release && <DialogDescription>{t("planning.release.about")}</DialogDescription>}
      </DialogHeader>
      <DialogBody>
        <TextField
          label={t("planning.name")}
          description={release ? undefined : t("planning.release.nameHint")}
          value={name}
          maxLength={80}
          required
          onChange={(event) => setName(event.target.value)}
        />
        <div className="grid gap-2">
          <DateField label={t("planning.release.date")} value={date} onChange={setDate} />
          {!release && <p className="text-muted-foreground">{t("planning.release.dateHint")}</p>}
        </div>
      </DialogBody>
      <FormError error={save.error} />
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
  onClose,
}: {
  release: Release;
  /** All of the project. The open issues can go to another planned one. */
  releases: Release[];
  onClose: () => void;
}) {
  const project = useProject();
  const today = useToday();
  const others = sortReleases(releases).filter(
    (item) => item.state === "planned" && item.id !== release.id,
  );
  const [date, setDate] = useState<string | null>(today);
  const [target, setTarget] = useState(others[0]?.id ?? "none");
  const save = useSaveRelease(project.workspace_id, project.id);
  const ship = useShipRelease(project.workspace_id, project.id);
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
        </>
      }
      confirmLabel={t("planning.release.ship")}
      destructive={false}
      onConfirm={async () => {
        const day = date ?? today;
        if (day !== release.release_date) {
          await save.mutateAsync({ id: release.id, input: { release_date: day } });
        }
        await ship.mutateAsync({
          id: release.id,
          moveOpenTo: open > 0 && target !== "stay" ? target : undefined,
        });
        toast.success(t("planning.release.shipped", { name: release.name }));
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

/** Puts every finished issue that is in no release into this one, however many there are. */
export function AddFinishedDialog({
  release,
  count,
  onClose,
}: {
  release: Release;
  count: number;
  onClose: () => void;
}) {
  const project = useProject();
  const change = useChangeReleaseIssues(project.workspace_id, project.id);
  return (
    <ConfirmDialog
      open
      onOpenChange={(next) => !next && onClose()}
      title={t("planning.release.addFinishedTitle", { count, name: release.name })}
      description={t("planning.release.addFinishedDescription")}
      confirmLabel={t("planning.release.addCount", { count })}
      destructive={false}
      onConfirm={async () => {
        const changed = await change.mutateAsync({ id: release.id, add_done: true });
        const added = changed.issue_count - release.issue_count;
        toast.success(t("planning.release.added", { count: added }));
      }}
    />
  );
}
