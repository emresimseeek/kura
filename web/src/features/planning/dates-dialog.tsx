import { useState } from "react";
import type { IssueUpdate } from "@/api/issues";
import type { Issue } from "@/api/types";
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
import { isSameWhen, WhenField, whenOf } from "@/features/issues";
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
  const [when, setWhen] = useState(() => whenOf(issue));
  return (
    <form
      className="contents"
      onSubmit={(event) => {
        event.preventDefault();
        onSave({ id: issue.id, start_date: when.start ?? "", due_date: when.due ?? "" });
        onClose();
      }}
    >
      <DialogHeader>
        <DialogTitle>{t("planning.dates.title", { key: issue.key })}</DialogTitle>
        <DialogDescription>{issue.title}</DialogDescription>
      </DialogHeader>
      <DialogBody>
        <WhenField value={when} onChange={setWhen} />
      </DialogBody>
      <DialogFooter>
        <Button type="button" variant="outline" onClick={onClose}>
          {t("common.cancel")}
        </Button>
        <Button type="submit" disabled={isSameWhen(when, whenOf(issue))}>
          {t("planning.dates.save")}
        </Button>
      </DialogFooter>
    </form>
  );
}
