import { Ellipsis, Pencil, Plus, Server, Trash2 } from "lucide-react";
import { useState } from "react";
import {
  type RunnerCode,
  useCreateRunnerCode,
  useDeleteRunner,
  useRunners,
  useUpdateRunner,
} from "@/api/runners";
import type { QuietHours, QuietWeekday, Runner } from "@/api/types";
import { Choice } from "@/components/choice";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { EmptyState } from "@/components/empty-state";
import { IconButton } from "@/components/icon-button";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { ProgramTile, programDisplayName, StatusDot } from "@/features/agents/status";
import { t } from "@/i18n";
import { formatBytes, formatClockTime, formatRelative } from "@/lib/format";
import { cn } from "@/lib/utils";
import { CopyField, DoneFooter, Form, Modal } from "../components/form";
import { Loaded } from "../components/layout";
import { SettingsPage } from "../settings-page";
import { RunnersScreenSkeleton } from "../skeletons";

const weekdays: readonly QuietWeekday[] = ["mon", "tue", "wed", "thu", "fri", "sat", "sun"];

/** Runners in personal settings, matching D-runner-dark.png / D-runner-light.png. */
export default function RunnersRoute() {
  const runners = useRunners();
  const [connecting, setConnecting] = useState(false);
  const [renaming, setRenaming] = useState<Runner | null>(null);
  const [removing, setRemoving] = useState<Runner | null>(null);
  const remove = useDeleteRunner();

  const connectButton = (
    <Button variant="outline" size="sm" onClick={() => setConnecting(true)}>
      <Plus aria-hidden="true" />
      {t("agents.runners.connect")}
    </Button>
  );

  return (
    <SettingsPage wide title={t("agents.runners.title")} actions={connectButton}>
      <Loaded query={runners} skeleton={<RunnersScreenSkeleton inline />}>
        {(list) =>
          list.length === 0 ? (
            <EmptyState
              icon={Server}
              title={t("agents.runners.empty")}
              action={
                <Button onClick={() => setConnecting(true)}>{t("agents.runners.connect")}</Button>
              }
            />
          ) : (
            <div className="mx-auto w-full max-w-[760px] divide-y">
              {list.map((runner) => (
                <RunnerSection
                  key={runner.id}
                  runner={runner}
                  onRename={() => setRenaming(runner)}
                  onRemove={() => setRemoving(runner)}
                />
              ))}
            </div>
          )
        }
      </Loaded>

      {connecting && <ConnectRunnerDialog onClose={() => setConnecting(false)} />}
      {renaming && <RenameRunnerDialog runner={renaming} onClose={() => setRenaming(null)} />}
      <ConfirmDialog
        open={removing !== null}
        onOpenChange={(open) => !open && setRemoving(null)}
        title={t("agents.runners.removeTitle", { name: removing?.name ?? "" })}
        description={t("agents.runners.removeDescription")}
        confirmLabel={t("agents.runners.remove")}
        onConfirm={() => remove.mutateAsync(removing?.id ?? "")}
      />
    </SettingsPage>
  );
}

function RunnerSection({
  runner,
  onRename,
  onRemove,
}: {
  runner: Runner;
  onRename: () => void;
  onRemove: () => void;
}) {
  const update = useUpdateRunner();
  const [from, setFrom] = useState(runner.quiet_hours.from ?? "01:00");
  const [to, setTo] = useState(runner.quiet_hours.to ?? "08:00");
  const isPaused = runner.paused_at !== null;
  const programEntries = Object.entries(runner.programs ?? {});
  const dotTone =
    runner.state === "online" ? "running" : runner.state === "quiet" ? "waiting" : "idle";

  const metaLine = runner.online
    ? t("agents.runners.meta", {
        platform: runner.platform || "—",
        version: runner.version || "—",
        running: runner.running_jobs,
        max: runner.max_jobs,
      })
    : runner.last_seen_at
      ? t("agents.runners.metaOffline", { when: formatRelative(runner.last_seen_at) })
      : t(`agents.runners.state.${runner.state}`);

  const saveQuiet = (patch: Partial<QuietHours>) => {
    update.mutate({
      id: runner.id,
      input: {
        quiet_hours: {
          enabled: runner.quiet_hours.enabled,
          days: runner.quiet_hours.days ?? [...weekdays],
          from,
          to,
          ...patch,
        },
      },
    });
  };

  const toggleDay = (day: QuietWeekday) => {
    const current = new Set(runner.quiet_hours.days ?? []);
    if (current.has(day)) current.delete(day);
    else current.add(day);
    saveQuiet({ days: weekdays.filter((d) => current.has(d)) });
  };

  return (
    <section className="py-7 first:pt-2">
      <div className="flex items-start gap-3">
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-2.5">
            <h2 className="truncate font-semibold text-lg leading-[26px]">{runner.name}</h2>
            <StatusDot tone={dotTone} />
          </div>
          <p className="text-muted-foreground text-[13px] tabular-nums">
            {metaLine}
            {runner.disk_used_bytes > 0
              ? ` · ${t("agents.runners.disk", { size: formatBytes(runner.disk_used_bytes) })}`
              : ""}
            {runner.memory_bytes > 0
              ? ` · ${t("agents.runners.memory", { size: formatBytes(runner.memory_bytes) })}`
              : ""}
          </p>
        </div>
        <Button
          variant="outline"
          size="sm"
          pending={update.isPending}
          onClick={() => update.mutate({ id: runner.id, input: { paused: !isPaused } })}
        >
          {t(isPaused ? "agents.runners.resume" : "agents.runners.pause")}
        </Button>
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <IconButton label={t("common.actionsFor", { name: runner.name })} className="-mr-2">
              <Ellipsis aria-hidden="true" />
            </IconButton>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end">
            <DropdownMenuItem onSelect={onRename}>
              <Pencil aria-hidden="true" />
              {t("agents.runners.rename")}
            </DropdownMenuItem>
            <DropdownMenuSeparator />
            <DropdownMenuItem variant="destructive" onSelect={onRemove}>
              <Trash2 aria-hidden="true" />
              {t("agents.runners.remove")}
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>

      {programEntries.length > 0 && (
        <ul className="mt-4">
          {programEntries.map(([name, info]) => (
            <li key={name} className="flex h-14 items-center gap-3 border-t text-sm">
              <ProgramTile program={name} size={32} />
              <div className="min-w-0 flex-1">
                <div className="truncate font-medium">{programDisplayName(name)}</div>
                <div className="truncate text-muted-foreground text-[13px] tabular-nums">
                  {info.version || "—"}
                </div>
              </div>
              <span
                className={cn(
                  "flex shrink-0 items-center gap-2 text-[13px]",
                  info.detail ? "text-foreground" : "text-muted-foreground",
                )}
              >
                {info.detail && <StatusDot tone="waiting" />}
                {info.detail ||
                  t(info.signed_in ? "agents.runners.signedIn" : "agents.runners.signedOut")}
              </span>
            </li>
          ))}
        </ul>
      )}

      <div className="mt-2 grid gap-4 border-t pt-5">
        <div className="flex items-center gap-6 max-sm:flex-col max-sm:items-start max-sm:gap-2">
          <span className="w-[168px] shrink-0 text-muted-foreground text-sm max-sm:w-auto">
            {t("agents.runners.maxJobs")}
          </span>
          <Choice
            label={t("agents.runners.maxJobs")}
            className="h-[34px] w-40"
            value={String(runner.max_jobs)}
            options={[1, 2, 3, 4, 6, 8, 12, 16, 32].map((n) => ({
              value: String(n),
              label: String(n),
            }))}
            onChange={(value) =>
              update.mutate({ id: runner.id, input: { max_jobs: Number(value) } })
            }
          />
        </div>

        <div className="flex items-start gap-6 max-sm:flex-col max-sm:gap-2">
          <span className="w-[168px] shrink-0 pt-1 text-muted-foreground text-sm max-sm:w-auto max-sm:pt-0">
            {t("agents.runners.quietHours")}
          </span>
          <div className="grid gap-3">
            <div className="flex flex-wrap items-center gap-2.5">
              <Switch
                checked={runner.quiet_hours.enabled}
                aria-label={t("agents.runners.quietEnabled")}
                onCheckedChange={(enabled) => saveQuiet({ enabled })}
              />
              <Input
                type="time"
                value={from}
                disabled={!runner.quiet_hours.enabled}
                onChange={(event) => setFrom(event.target.value)}
                onBlur={() => saveQuiet({ from })}
                className="h-[34px] w-28 tabular-nums"
              />
              <span className="text-muted-foreground text-sm">{t("agents.runners.to")}</span>
              <Input
                type="time"
                value={to}
                disabled={!runner.quiet_hours.enabled}
                onChange={(event) => setTo(event.target.value)}
                onBlur={() => saveQuiet({ to })}
                className="h-[34px] w-28 tabular-nums"
              />
            </div>
            {runner.quiet_hours.enabled && (
              <div className="flex flex-wrap gap-1.5">
                {weekdays.map((day) => {
                  const active = (runner.quiet_hours.days ?? []).includes(day);
                  return (
                    <button
                      key={day}
                      type="button"
                      aria-pressed={active}
                      onClick={() => toggleDay(day)}
                      className={cn(
                        "h-7 rounded-md border px-2.5 text-xs transition-colors",
                        active
                          ? "border-foreground bg-foreground text-background"
                          : "text-muted-foreground hover:text-foreground",
                      )}
                    >
                      {t(`agents.runners.day.${day}`)}
                    </button>
                  );
                })}
              </div>
            )}
          </div>
        </div>
      </div>
    </section>
  );
}

function ConnectRunnerDialog({ onClose }: { onClose: () => void }) {
  const create = useCreateRunnerCode();
  const [issued, setIssued] = useState<RunnerCode | null>(null);

  return (
    <Modal
      open
      stays
      onOpenChange={(open) => !open && onClose()}
      title={t("agents.runners.connectTitle")}
    >
      {issued ? (
        <div className="grid gap-4 p-6 pt-2">
          <CopyField label={t("agents.runners.connectCode")} value={issued.code} once />
          <CopyField label={t("agents.runners.connectCommand")} value={issued.command} />
          <p className="text-muted-foreground text-xs tabular-nums">
            {t("agents.runners.connectExpires", { when: formatClockTime(issued.expires_at) })}
          </p>
          <DoneFooter onDone={onClose} />
        </div>
      ) : (
        <Form
          submitLabel={t("agents.runners.connect")}
          pending={create.isPending}
          error={create.error}
          onSubmit={async () => {
            setIssued(await create.mutateAsync());
          }}
        >
          <p className="text-muted-foreground text-sm">{t("agents.runners.empty")}</p>
        </Form>
      )}
    </Modal>
  );
}

function RenameRunnerDialog({ runner, onClose }: { runner: Runner; onClose: () => void }) {
  const update = useUpdateRunner();
  const [name, setName] = useState(runner.name);

  return (
    <Modal open onOpenChange={(open) => !open && onClose()} title={t("agents.runners.renameTitle")}>
      <Form
        submitLabel={t("settings.save")}
        pending={update.isPending}
        error={update.error}
        disabled={!name.trim()}
        onSubmit={async () => {
          await update.mutateAsync({ id: runner.id, input: { name: name.trim() } });
          onClose();
        }}
      >
        <TextField
          label={t("agents.settings.name")}
          value={name}
          onChange={(event) => setName(event.target.value)}
        />
      </Form>
    </Modal>
  );
}
