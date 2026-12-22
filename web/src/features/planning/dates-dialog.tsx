import { useState } from "react";
import type { IssueUpdate } from "@/api/issues";
import type { Issue } from "@/api/types";
import { DatePicker } from "@/components/date-picker";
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
import { t } from "@/i18n";

export type DateChange = Pick<IssueUpdate, "id" | "start_date" | "due_date">;

interface DatesDialogProps {
  issue: Issue | null;
  onClose: () => void;
  onSave: (change: DateChange) => void;
}

export function DatesDialog({ issue, onClose, onSave }: DatesDialogProps) {
  return (
    <Dialog open={issue !== null} onOpenChange={(open) => !open && onClose()}>
      <DialogContent>
        {issue && <DatesForm key={issue.id} issue={issue} onClose={onClose} onSave={onSave} />}
      </DialogContent>
    </Dialog>
  );
}

function DatesForm({ issue, onClose, onSave }: DatesDialogProps & { issue: Issue }) {
  const [start, setStart] = useState(issue.start_date);
  const [due, setDue] = useState(issue.due_date);
  const invalid = start !== null && due !== null && start > due;
  return (
    <form
      className="contents"
      onSubmit={(event) => {
        event.preventDefault();
        onSave({ id: issue.id, start_date: start ?? "", due_date: due ?? "" });
        onClose();
      }}
    >
      <DialogHeader>
        <DialogTitle>{t("planning.dates.title", { key: issue.key })}</DialogTitle>
        <DialogDescription>{issue.title}</DialogDescription>
      </DialogHeader>
      <DialogBody>
        <div className="flex flex-wrap gap-4">
          <div className="grid gap-1.5">
            <span aria-hidden="true">{t("planning.startDate")}</span>
            <DatePicker value={start} onChange={setStart} label={t("planning.startDate")} />
          </div>
          <div className="grid gap-1.5">
            <span aria-hidden="true">{t("planning.dates.due")}</span>
            <DatePicker value={due} onChange={setDue} label={t("planning.dates.due")} />
          </div>
        </div>
        {invalid && (
          <p role="alert" className="text-destructive">
            {t("planning.dates.order")}
          </p>
        )}
      </DialogBody>
      <DialogFooter>
        <Button type="button" variant="outline" onClick={onClose}>
          {t("common.cancel")}
        </Button>
        <Button type="submit" disabled={invalid}>
          {t("planning.dates.save")}
        </Button>
      </DialogFooter>
    </form>
  );
}
