import { useState } from "react";
import { useIssueCount } from "@/api/issues";
import { useCloseSprint, useSaveSprint, useStartSprint } from "@/api/planning";
import { useProjectDetail } from "@/api/projects";
import type { Sprint } from "@/api/types";
import { Choice } from "@/components/choice";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { DatePicker } from "@/components/date-picker";
import { FormError } from "@/components/error-state";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";

interface Scope {
  workspaceId: string;
  projectId: string;
  onClose: () => void;
}

/** Creates a sprint, edits one, or starts it, which needs both dates. */
export function SprintDialog({
  sprint,
  start,
  ...scope
}: Scope & { sprint: Sprint | null; start?: boolean }) {
  return (
    <Dialog open onOpenChange={(open) => !open && scope.onClose()}>
      <DialogContent aria-describedby={undefined}>
        <SprintForm sprint={sprint} start={start} {...scope} />
      </DialogContent>
    </Dialog>
  );
}

function SprintForm({
  sprint,
  start = false,
  workspaceId,
  projectId,
  onClose,
}: Scope & { sprint: Sprint | null; start?: boolean }) {
  const [name, setName] = useState(sprint?.name ?? "");
  const [goal, setGoal] = useState(sprint?.goal ?? "");
  const [from, setFrom] = useState(sprint?.start_date ?? null);
  const [to, setTo] = useState(sprint?.end_date ?? null);
  const save = useSaveSprint(workspaceId, projectId);
  const begin = useStartSprint(workspaceId, projectId);
  // Starting is free. Incomplete issues are held back later, when their status changes.
  const standardsOn = useProjectDetail(projectId).data?.standards_enabled ?? false;
  const incomplete = useIssueCount(
    workspaceId,
    { project_id: projectId, sprint_id: sprint ? [sprint.id] : undefined, standard: "incomplete" },
    start && standardsOn,
  ).data;
  const invalid = from !== null && to !== null && from > to;
  const title = start
    ? t("planning.sprint.startTitle", { name: sprint?.name ?? "" })
    : sprint
      ? t("planning.sprint.editTitle")
      : t("planning.sprint.create");

  return (
    <form
      className="grid gap-4"
      onSubmit={(event) => {
        event.preventDefault();
        const done = { onSuccess: onClose };
        if (start && sprint) {
          begin.mutate({ id: sprint.id, start_date: from ?? "", end_date: to ?? "" }, done);
        } else {
          const input = { name: name.trim(), goal, start_date: from ?? "", end_date: to ?? "" };
          save.mutate({ id: sprint?.id, input }, done);
        }
      }}
    >
      <DialogHeader>
        <DialogTitle>{title}</DialogTitle>
      </DialogHeader>
      {!start && (
        <>
          <TextField
            label={t("planning.name")}
            value={name}
            maxLength={80}
            required
            onChange={(event) => setName(event.target.value)}
          />
          <Label className="grid gap-2">
            {t("planning.sprint.goal")}
            <Textarea value={goal} onChange={(event) => setGoal(event.target.value)} />
          </Label>
        </>
      )}
      <div className="flex flex-wrap gap-4">
        <div className="grid gap-2">
          <span aria-hidden="true">{t("planning.startDate")}</span>
          <DatePicker value={from} onChange={setFrom} label={t("planning.startDate")} />
        </div>
        <div className="grid gap-2">
          <span aria-hidden="true">{t("planning.endDate")}</span>
          <DatePicker value={to} onChange={setTo} label={t("planning.endDate")} />
        </div>
      </div>
      {invalid && (
        <p role="alert" className="text-destructive">
          {t("planning.dates.order")}
        </p>
      )}
      {start && standardsOn && Boolean(incomplete) && (
        <p className="text-muted-foreground">
          {t("standards.sprint.incomplete", { count: incomplete ?? 0 })}
        </p>
      )}
      <FormError error={start ? begin.error : save.error} />
      <DialogFooter>
        <Button type="button" variant="outline" onClick={onClose}>
          {t("common.cancel")}
        </Button>
        <Button
          type="submit"
          pending={save.isPending || begin.isPending}
          disabled={invalid || (start ? !from || !to : !name.trim())}
        >
          {start
            ? t("planning.sprint.start")
            : sprint
              ? t("planning.sprint.save")
              : t("planning.sprint.create")}
        </Button>
      </DialogFooter>
    </form>
  );
}

export function CloseSprintDialog({
  sprint,
  planned,
  workspaceId,
  projectId,
  onClose,
}: Scope & { sprint: Sprint; planned: Sprint[] }) {
  const [target, setTarget] = useState("none");
  const close = useCloseSprint(workspaceId, projectId);
  const open = sprint.issue_count - sprint.done_count;
  return (
    <ConfirmDialog
      open
      onOpenChange={(next) => !next && onClose()}
      title={t("planning.sprint.closeTitle", { name: sprint.name })}
      description={
        open > 0
          ? t("planning.sprint.closeDescription", { count: open })
          : t("planning.sprint.closeDone")
      }
      confirmLabel={t("planning.sprint.close")}
      destructive={false}
      onConfirm={() =>
        close.mutateAsync({ id: sprint.id, moveOpenTo: target === "none" ? "" : target })
      }
    >
      {open > 0 && (
        <div className="grid gap-2">
          <span aria-hidden="true">{t("planning.sprint.moveOpen")}</span>
          <Choice
            label={t("planning.sprint.moveOpen")}
            value={target}
            onChange={setTarget}
            options={[
              { value: "none", label: t("planning.sprint.noSprint") },
              ...planned.map((item) => ({ value: item.id, label: item.name })),
            ]}
          />
        </div>
      )}
    </ConfirmDialog>
  );
}
