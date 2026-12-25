import { Check, Copy, Ellipsis, Pencil, Plus, Server, Trash2 } from "lucide-react";
import { useState } from "react";
import {
  type RunnerCode,
  useCreateRunnerCode,
  useDeleteRunner,
  useRunnerBuilds,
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
import { BuildsList } from "@/features/agents/builds-list";
import { ProgramTile, programDisplayName, StatusDot } from "@/features/agents/status";
import { t } from "@/i18n";
import { copyText } from "@/lib/clipboard";
import { formatBytes, formatClockTime, formatRelative } from "@/lib/format";
import { cn } from "@/lib/utils";
import { CopyField, DoneFooter, Form, Modal } from "../components/form";
import { Loaded } from "../components/layout";
import { SettingsPage } from "../settings-page";
import { RunnersScreenSkeleton } from "../skeletons";

const weekdays: readonly QuietWeekday[] = ["mon", "tue", "wed", "thu", "fri", "sat", "sun"];

const signInCommands: Record<string, string> = {
  "claude code": "claude auth login",
  codex: "codex login --device-auth",
  antigravity: "agy login --no-browser",
  opencode: "opencode auth login",
};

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
  const buildsQuery = useRunnerBuilds(runner.id);
  const [from, setFrom] = useState(runner.quiet_hours.from ?? "01:00");
  const [to, setTo] = useState(runner.quiet_hours.to ?? "08:00");
  const isPaused = runner.paused_at !== null;
  const programEntries = Object.entries(runner.programs ?? {});
  const dotTone =
    runner.state === "online" ? "running" : runner.state === "quiet" ? "waiting" : "idle";
  const now = Date.now();
  const builds = buildsQuery.data ?? [];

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
            {runner.disk_low && (
              <>
                {" · "}
                <span className="text-[var(--tag-amber)]">{t("agents.runners.diskLow")}</span>
              </>
            )}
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
          {programEntries.map(([name, info]) => {
            const isSignedOut = info.signed_out || !info.signed_in;
            const isLimited = Boolean(info.limit_until && info.limit_until > now);
            const repairCmd = isSignedOut ? signInCommands[name.toLowerCase()] : undefined;
            return (
              <li key={name} className="border-t py-2.5 text-sm">
                <div className="flex min-h-9 items-center gap-3">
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
                      info.detail || isSignedOut || isLimited
                        ? "text-foreground"
                        : "text-muted-foreground",
                    )}
                  >
                    {(info.detail || isSignedOut || isLimited) && <StatusDot tone="waiting" />}
                    {info.detail ||
                      (isLimited && info.limit_until
                        ? formatClockTime(info.limit_until, now)
                        : t(
                            info.signed_in && !info.signed_out
                              ? "agents.runners.signedIn"
                              : "agents.runners.signedOut",
                          ))}
                  </span>
                </div>
                {repairCmd && <RepairCommandRow command={repairCmd} />}
              </li>
            );
          })}
        </ul>
      )}

      <div className="mt-2 grid gap-4 border-t pt-5">
        <div className="flex items-center gap-6 max-sm:flex-col max-sm:items-start max-sm:gap-2">
          <span className="w-[168px] shrink-0 text-muted-foreground text-sm max-sm:w-auto">
            {t("agents.runners.maxJobs")}
          </span>
          <Choice
            label={t("agents.runners.maxJobs")}
            className="h-[34px] w-40 data-[size=default]:h-[34px]"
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

        <div className="flex items-start gap-6 max-sm:flex-col max-sm:items-start max-sm:gap-2">
          <span className="w-[168px] shrink-0 pt-1.5 text-muted-foreground text-sm max-sm:w-auto max-sm:pt-0">
            {t("agents.runners.buildPlaces")}
          </span>
          <div className="grid gap-1">
            <Choice
              label={t("agents.runners.buildPlaces")}
              className="h-[34px] w-40 data-[size=default]:h-[34px]"
              value={String(runner.build_places || 1)}
              options={[1, 2, 3, 4, 5, 6, 7, 8].map((n) => ({
                value: String(n),
                label: String(n),
              }))}
              onChange={(value) =>
                update.mutate({ id: runner.id, input: { build_places: Number(value) } })
              }
            />
            <span className="text-muted-foreground text-xs">
              {t(runner.build_ready ? "agents.runners.buildReady" : "agents.runners.buildNotReady")}
            </span>
          </div>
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

      {runner.unpushed_worktrees.length > 0 && (
        <div className="mt-5 border-t pt-4">
          <h3 className="mb-2 font-medium text-sm">{t("agents.runners.unpushed")}</h3>
          <ul className="divide-y border-t">
            {runner.unpushed_worktrees.map((wt) => (
              <li
                key={wt.issue_key}
                className="flex min-h-10 items-center gap-3 py-2 text-[13px] max-sm:flex-wrap max-sm:gap-y-0.5"
              >
                <span className="shrink-0 font-medium tabular-nums">{wt.issue_key}</span>
                <span className="min-w-0 flex-1 truncate text-muted-foreground">
                  {wt.reason || "—"}
                </span>
                <span className="shrink-0 text-muted-foreground tabular-nums">
                  {formatBytes(wt.bytes)}
                </span>
              </li>
            ))}
          </ul>
        </div>
      )}

      {builds.length > 0 && (
        <div className="mt-5 border-t pt-4">
          <h3 className="mb-2 font-medium text-sm">{t("agents.runners.builds")}</h3>
          <BuildsList builds={builds} now={now} />
        </div>
      )}
    </section>
  );
}

function RepairCommandRow({ command }: { command: string }) {
  const [copied, setCopied] = useState(false);
  return (
    <div className="mt-1.5 flex items-center gap-2 pl-11 max-sm:pl-0">
      <span className="text-muted-foreground text-xs">{t("agents.runners.repairCommand")}</span>
      <code className="truncate rounded bg-muted px-1.5 py-0.5 font-mono text-xs">{command}</code>
      <IconButton
        label={copied ? t("agents.run.copied") : t("agents.run.copy")}
        className="size-7"
        onClick={() => void copyText(command).then(setCopied)}
      >
        {copied ? <Check aria-hidden="true" /> : <Copy aria-hidden="true" />}
      </IconButton>
    </div>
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
