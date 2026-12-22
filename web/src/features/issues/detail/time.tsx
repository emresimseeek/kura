import { Pencil, Play, Plus, Square, Trash2 } from "lucide-react";
import { type FormEvent, useEffect, useState } from "react";
import { useAccount } from "@/api/account";
import {
  useAddTime,
  useDeleteTime,
  useStopTime,
  useTimeEntries,
  useUpdateTime,
} from "@/api/issues";
import type { IssueDetail, TimeEntry } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { DatePicker } from "@/components/date-picker";
import { ErrorState, FormError } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { Actions, innerRowClass } from "@/components/layout";
import { ListSkeleton } from "@/components/skeletons";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { UserAvatar } from "@/components/user-avatar";
import { AddButton, type IssuePart } from "@/features/issue-extras";
import { t } from "@/i18n";
import { creditName } from "@/lib/credit";
import { useUnsaved } from "@/lib/drafts";
import { formatDay, parseDay, toDay } from "@/lib/format";
import { formatClock, formatDuration, parseDuration } from "../duration";
import type { Lookup } from "../lookup";
import { Section } from "./parts";

interface TimePartProps {
  issue: IssueDetail;
  lookup: Lookup;
  editable: boolean;
}

export function useTimePart({ issue, lookup, editable }: TimePartProps): IssuePart {
  const account = useAccount();
  const entries = useTimeEntries(issue.id);
  const add = useAddTime();
  const stop = useStopTime();
  const [form, setForm] = useState<TimeEntry | "new" | null>(null);
  const [deleting, setDeleting] = useState<TimeEntry | null>(null);
  const remove = useDeleteTime();
  const manage = lookup.project(issue)?.access === "manage";
  const running = entries.data?.find(
    (entry) => entry.ended_at === null && entry.user_id === account.id,
  );

  const start = {
    pending: add.isPending,
    disabled: entries.isPending,
    onClick: () => add.mutate({ issueId: issue.id, note: "", start: true }),
  };
  const none = entries.data ? entries.data.length === 0 : issue.seconds_spent === 0;
  if (none && form === null && !entries.isError) {
    const buttons = editable && (
      <>
        <AddButton onClick={() => setForm("new")}>{t("issues.time.add")}</AddButton>
        <AddButton {...start}>{t("issues.time.start")}</AddButton>
      </>
    );
    return { add: buttons, section: null };
  }
  const canChange = (entry: TimeEntry) => editable && (entry.user_id === account.id || manage);
  const anyChange = entries.data?.some(canChange);
  const section = (
    <Section
      title={t("issues.time.title")}
      detail={issue.seconds_spent > 0 ? formatDuration(issue.seconds_spent) : undefined}
      actions={
        editable && (
          <>
            {running ? (
              <Button
                variant="outline"
                size="sm"
                pending={stop.isPending}
                onClick={() => stop.mutate(running.id)}
              >
                <Square aria-hidden="true" />
                {t("issues.time.stop")}
              </Button>
            ) : (
              <Button variant="ghost" size="sm" {...start}>
                <Play aria-hidden="true" />
                {t("issues.time.start")}
              </Button>
            )}
            <IconButton label={t("issues.time.add")} onClick={() => setForm("new")}>
              <Plus aria-hidden="true" />
            </IconButton>
          </>
        )
      }
    >
      {form === "new" && <TimeForm issueId={issue.id} onDone={() => setForm(null)} />}
      {entries.isPending && <ListSkeleton rows={1} />}
      {entries.isError && (
        <ErrorState error={entries.error} onRetry={() => void entries.refetch()} className="py-4" />
      )}
      {entries.data && entries.data.length > 0 && (
        <ul>
          {entries.data.map((entry) =>
            form !== "new" && form?.id === entry.id ? (
              <li key={entry.id}>
                <TimeForm issueId={issue.id} entry={entry} onDone={() => setForm(null)} />
              </li>
            ) : (
              <li key={entry.id} className={innerRowClass}>
                <UserAvatar
                  user={lookup.user(entry.user_id)}
                  size="sm"
                  decorative={entry.imported_name !== null}
                />
                {entry.imported_name !== null && (
                  <span className="max-w-40 truncate text-muted-foreground">
                    {creditName(undefined, entry.imported_name)}
                  </span>
                )}
                <span className="min-w-0 flex-1 truncate" title={entry.note}>
                  {entry.note || (
                    <span className="text-muted-foreground">{t("issues.time.noNote")}</span>
                  )}
                </span>
                <span className="shrink-0 text-muted-foreground text-xs tabular-nums">
                  {formatDay(toDay(new Date(entry.started_at)))}
                </span>
                {entry.ended_at === null ? (
                  <Clock since={entry.started_at} />
                ) : (
                  <span className="w-20 shrink-0 text-right tabular-nums">
                    {formatDuration(entry.seconds)}
                  </span>
                )}
                {anyChange && !canChange(entry) && <span className="w-11 shrink-0" />}
                {canChange(entry) && (
                  <Actions className="w-11 justify-end gap-0 text-muted-foreground">
                    {entry.ended_at !== null && (
                      <IconButton
                        size="icon-xs"
                        label={t("issues.time.edit")}
                        onClick={() => setForm(entry)}
                      >
                        <Pencil aria-hidden="true" />
                      </IconButton>
                    )}
                    <IconButton
                      size="icon-xs"
                      label={t("issues.time.delete")}
                      onClick={() => setDeleting(entry)}
                    >
                      <Trash2 aria-hidden="true" />
                    </IconButton>
                  </Actions>
                )}
              </li>
            ),
          )}
        </ul>
      )}
      <ConfirmDialog
        open={deleting !== null}
        onOpenChange={(open) => !open && setDeleting(null)}
        title={t("issues.time.delete")}
        description={t("issues.time.deleteDescription")}
        confirmLabel={t("issues.time.delete")}
        onConfirm={() => deleting && remove.mutateAsync(deleting.id)}
      />
    </Section>
  );
  return { add: null, section };
}

/** Counts up once a second while a timer runs. */
function Clock({ since }: { since: number }) {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, []);
  return (
    <span
      role="timer"
      aria-label={t("issues.time.running")}
      className="w-20 shrink-0 text-right font-medium tabular-nums"
    >
      {formatClock((now - since) / 1000)}
    </span>
  );
}

function TimeForm({
  issueId,
  entry,
  onDone,
}: {
  issueId: string;
  entry?: TimeEntry;
  onDone: () => void;
}) {
  const add = useAddTime();
  const update = useUpdateTime();
  const [duration, setDuration] = useState(entry ? formatDuration(entry.seconds) : "");
  const [note, setNote] = useState(entry?.note ?? "");
  const [day, setDay] = useState(toDay(new Date()));
  const [invalid, setInvalid] = useState(false);
  useUnsaved(
    entry
      ? note !== entry.note || duration !== formatDuration(entry.seconds)
      : `${duration}${note}` !== "",
  );

  const submit = (event: FormEvent) => {
    event.preventDefault();
    // An unchanged duration keeps its seconds, which the text has rounded away.
    const unchanged = entry && duration === formatDuration(entry.seconds);
    const seconds = unchanged ? entry.seconds : parseDuration(duration);
    if (!seconds) {
      setInvalid(true);
      return;
    }
    if (entry) {
      update.mutate({ id: entry.id, note: note.trim(), seconds }, { onSuccess: onDone });
      return;
    }
    const today = day === toDay(new Date());
    const started_at = today ? Date.now() - seconds * 1000 : parseDay(day).getTime() + 9 * 3600_000;
    add.mutate({ issueId, note: note.trim(), started_at, seconds }, { onSuccess: onDone });
  };

  return (
    <form onSubmit={submit} className="grid gap-3 rounded-lg border p-3">
      <div className="grid gap-3 @lg:grid-cols-2">
        <TextField
          autoFocus
          label={t("issues.time.duration")}
          placeholder={t("issues.time.durationExample")}
          value={duration}
          error={invalid && !parseDuration(duration) ? t("issues.time.invalid") : undefined}
          onChange={(event) => setDuration(event.target.value)}
        />
        <TextField
          label={t("issues.time.note")}
          value={note}
          onChange={(event) => setNote(event.target.value)}
        />
      </div>
      <FormError error={add.error ?? update.error} />
      <div className="flex flex-wrap items-center gap-2">
        {!entry && (
          <DatePicker
            label={t("issues.time.day")}
            value={day}
            clearable={false}
            onChange={(next) => next && setDay(next)}
          />
        )}
        <Button type="button" variant="ghost" className="ml-auto" onClick={onDone}>
          {t("common.cancel")}
        </Button>
        <Button type="submit" variant="outline" pending={add.isPending || update.isPending}>
          {t(entry ? "issues.time.save" : "issues.time.add")}
        </Button>
      </div>
    </form>
  );
}
