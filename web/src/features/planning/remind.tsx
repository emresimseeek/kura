import type { Reminded } from "@/api/reminders";

interface RemindDialogProps {
  about: Reminded;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

/** Another day than the quick choices, with a time and a note. */
export function RemindDialog(_: RemindDialogProps) {
  return null;
}

/** Says quietly when the person is reminded of the issue or page. Nothing without a reminder. */
export function ReminderLine(_: Reminded) {
  return null;
}
