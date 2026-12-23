import { useQuery } from "@tanstack/react-query";
import { AlarmClock } from "lucide-react";
import { useState } from "react";
import { toast } from "sonner";
import { accountQuery } from "@/api/account";
import { limits } from "@/api/limits";
import { type Reminded, useDropReminder, useReminders, useSetReminder } from "@/api/reminders";
import type { Reminder } from "@/api/types";
import { DatePicker } from "@/components/date-picker";
import { FormError } from "@/components/error-state";
import { useMinute } from "@/components/relative-time";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuPortal,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Field, FieldLabel } from "@/components/ui/field";
import { useProbablyToday } from "@/hooks/use-today";
import { t } from "@/i18n";
import { errorMessage } from "@/lib/errors";
import { cn } from "@/lib/utils";
import { clockIn, lastDay, quickDays, shortDay, usualTime, whenIn } from "./remind-time";

const useTimeZone = () =>
  useQuery(accountQuery).data?.time_zone || Intl.DateTimeFormat().resolvedOptions().timeZone;

/** The one that is still to come for an issue or page. */
export function useReminder({ kind, id }: Reminded): Reminder | undefined {
  return useReminders().data?.find(
    (item) => id === (kind === "issue" ? item.issue_id : item.page_id),
  );
}

/** Says when a reminder comes, where the person lives. */
function useWhen() {
  const timeZone = useTimeZone();
  const today = useProbablyToday();
  return (reminder: Reminder) =>
    t("planning.remind.for", { when: whenIn(reminder.remind_at, timeZone, today) });
}

function useSay() {
  const say = useWhen();
  return (reminder: Reminder) => void toast(say(reminder));
}

const useCancel = (about: Reminded) => {
  const drop = useDropReminder(about);
  return () =>
    drop.mutate(undefined, { onError: (error) => void toast.error(errorMessage(error)) });
};

interface RemindMenuProps {
  about: Reminded;
  /** Opens the RemindDialog, which stands outside of the menu because that goes away. */
  onOther: () => void;
  /** After a day of the menu was chosen and kept. */
  onSet?: () => void;
}

/** "Remind me" in the menu of an issue, a page or a notification, with the usual days behind it. */
export function RemindMenu({ about, onOther, onSet }: RemindMenuProps) {
  return (
    <DropdownMenuSub>
      <DropdownMenuSubTrigger>
        <AlarmClock aria-hidden="true" />
        {t("planning.remind.open")}
      </DropdownMenuSubTrigger>
      <DropdownMenuPortal>
        <DropdownMenuSubContent className="min-w-56">
          <RemindItems about={about} onOther={onOther} onSet={onSet} />
        </DropdownMenuSubContent>
      </DropdownMenuPortal>
    </DropdownMenuSub>
  );
}

/** The same choices for a menu that is about nothing else. */
export function RemindItems({ about, onOther, onSet }: RemindMenuProps) {
  const reminder = useReminder(about);
  const set = useSetReminder(about);
  const cancel = useCancel(about);
  const say = useSay();
  const days = quickDays(useProbablyToday());
  const choose = async (date: string) => {
    try {
      // The note stays when only the day changes.
      say(await set.mutateAsync({ date, time: usualTime, note: reminder?.note }));
      onSet?.();
    } catch (error) {
      toast.error(errorMessage(error));
    }
  };
  return (
    <>
      {(["tomorrow", "monday", "twoWeeks"] as const).map((name) => (
        <DropdownMenuItem key={name} onSelect={() => void choose(days[name])}>
          {t(`planning.remind.${name}`)}
          <span className="ml-auto pl-4 text-muted-foreground text-xs tabular-nums">
            {shortDay(days[name])}
          </span>
        </DropdownMenuItem>
      ))}
      <DropdownMenuSeparator />
      <DropdownMenuItem onSelect={onOther}>
        {t(reminder ? "planning.remind.change" : "planning.remind.other")}
      </DropdownMenuItem>
      {reminder && (
        <DropdownMenuItem onSelect={() => void cancel()}>
          {t("planning.remind.cancel")}
        </DropdownMenuItem>
      )}
    </>
  );
}

interface RemindDialogProps {
  about: Reminded;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onSet?: () => void;
}

/** Another day than the quick choices, with a time and a note. */
export function RemindDialog({ about, open, onOpenChange, onSet }: RemindDialogProps) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent aria-describedby={undefined}>
        <RemindForm
          about={about}
          onClose={() => onOpenChange(false)}
          onSet={() => {
            onOpenChange(false);
            onSet?.();
          }}
        />
      </DialogContent>
    </Dialog>
  );
}

function RemindForm({
  about,
  onClose,
  onSet,
}: {
  about: Reminded;
  onClose: () => void;
  onSet: () => void;
}) {
  const before = useReminder(about);
  const timeZone = useTimeZone();
  const today = useProbablyToday();
  const [when, setWhen] = useState(() =>
    before
      ? clockIn(before.remind_at, timeZone)
      : { date: quickDays(today).tomorrow, time: usualTime },
  );
  const [note, setNote] = useState(before?.note ?? "");
  const set = useSetReminder(about);
  const say = useSay();
  const possible = when.time !== "" && when.date >= today && when.date <= lastDay(today);

  return (
    <form
      className="contents"
      onSubmit={(event) => {
        event.preventDefault();
        // The dialog can stand in the page of another form.
        event.stopPropagation();
        set.mutate(
          { ...when, note: note.trim() },
          {
            onSuccess: (kept) => {
              say(kept);
              onSet();
            },
          },
        );
      }}
    >
      <DialogHeader>
        <DialogTitle>{t(before ? "planning.remind.change" : "planning.remind.open")}</DialogTitle>
      </DialogHeader>
      <DialogBody>
        <div className="grid grid-cols-2 gap-4">
          <Field>
            <FieldLabel asChild>
              <span aria-hidden="true">{t("planning.remind.day")}</span>
            </FieldLabel>
            <DatePicker
              label={t("planning.remind.day")}
              value={when.date}
              clearable={false}
              onChange={(date) => date && setWhen({ ...when, date })}
              className="w-full border-input"
            />
          </Field>
          <TextField
            type="time"
            label={t("planning.remind.time")}
            value={when.time}
            required
            onChange={(event) => setWhen({ ...when, time: event.target.value })}
          />
        </div>
        <TextField
          label={t("planning.remind.note")}
          value={note}
          maxLength={limits.reminderNote}
          onChange={(event) => setNote(event.target.value)}
        />
      </DialogBody>
      <FormError error={set.error} />
      <DialogFooter>
        <Button type="button" variant="outline" onClick={onClose}>
          {t("common.cancel")}
        </Button>
        <Button type="submit" pending={set.isPending} disabled={!possible}>
          {t("planning.remind.set")}
        </Button>
      </DialogFooter>
    </form>
  );
}

/** Says quietly when the person is reminded of the issue or page. Nothing without a reminder. */
export function ReminderLine(about: Reminded) {
  const reminder = useReminder(about);
  const [changing, setChanging] = useState(false);
  return (
    <>
      {reminder && (
        <LineMenu about={about} reminder={reminder} onChange={() => setChanging(true)} />
      )}
      <RemindDialog about={about} open={changing} onOpenChange={setChanging} />
    </>
  );
}

function LineMenu({
  about,
  reminder,
  onChange,
}: {
  about: Reminded;
  reminder: Reminder;
  onChange: () => void;
}) {
  const cancel = useCancel(about);
  const say = useWhen();
  // Tomorrow it is another day of the week, or no day at all.
  useMinute();
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <button
          type="button"
          title={reminder.note || undefined}
          className={cn(
            "flex min-w-0 items-center gap-1.5 justify-self-start rounded-sm text-muted-foreground text-xs outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring data-open:text-foreground",
            // A finger needs more room than the line has. The look does not change.
            "relative pointer-coarse:after:absolute pointer-coarse:after:-inset-3",
          )}
        >
          <AlarmClock aria-hidden="true" className="size-3.5 shrink-0" />
          <span className="truncate tabular-nums">{say(reminder)}</span>
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start" className="w-auto min-w-44">
        <DropdownMenuItem onSelect={onChange}>{t("planning.remind.change")}</DropdownMenuItem>
        <DropdownMenuItem onSelect={() => void cancel()}>
          {t("planning.remind.cancel")}
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
