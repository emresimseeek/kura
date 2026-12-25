import { Check, Copy, Ellipsis, Pencil, Plus, Server, Trash2 } from "lucide-react";
import { useState } from "react";
import {
  type RunnerCode,
  useCreateRunnerCode,
  useDeleteRunner,
  useDiscardRunnerWorktree,
  usePushRunnerWorktree,
  useRunnerBuilds,
  useRunners,
  useRunnerWorktreeActions,
  useUpdateRunner,
} from "@/api/runners";
import type {
  QuietHours,
  QuietWeekday,
  Runner,
  RunnerWorktreeAction,
  UnpushedWorktree,
} from "@/api/types";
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
import { errorMessage } from "@/lib/errors";
import { formatBytes, formatClockTime, formatRelative } from "@/lib/format";
import { cn } from "@/lib/utils";
import { CopyField, DoneFooter, Form, Modal } from "../components/form";
import { Loaded } from "../components/layout";
import { SettingsPage } from "../settings-page";
import { RunnersScreenSkeleton } from "../skeletons";

const weekdays: readonly QuietWeekday[] = ["mon", "tue", "wed", "thu", "fri", "sat", "sun"];

/** Commands matching docs/runner.md ("Signing in without a browser"), typed inside the runner machine or container. */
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

function worktreeKey(wt: Pick<UnpushedWorktree, "issue_key" | "branch">): string {
  return `${wt.issue_key}::${wt.branch ?? ""}`;
}

function latestActionFor(
  actions: readonly RunnerWorktreeAction[],
  wt: UnpushedWorktree,
): RunnerWorktreeAction | undefined {
  return actions.find(
    (act) =>
      act.issue_key.toLowerCase() === wt.issue_key.toLowerCase() &&
      (act.branch || "") === (wt.branch || ""),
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
  const actionsQuery = useRunnerWorktreeActions(runner.id);
  const [from, setFrom] = useState(runner.quiet_hours.from ?? "01:00");
  const [to, setTo] = useState(runner.quiet_hours.to ?? "08:00");
  const [discardTarget, setDiscardTarget] = useState<UnpushedWorktree | null>(null);
  const [pushTarget, setPushTarget] = useState<UnpushedWorktree | null>(null);
  const isPaused = runner.paused_at !== null;
  const programEntries = Object.entries(runner.programs ?? {});
  const dotTone =
    runner.state === "online" ? "running" : runner.state === "quiet" ? "waiting" : "idle";
  const now = Date.now();
  const builds = buildsQuery.data ?? [];
  const actions = actionsQuery.data ?? [];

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
            {runner.restart_due && (
              <>
                {" · "}
                <span className="text-[var(--tag-amber)]">
                  {runner.restart_version
                    ? t("agents.runners.restartDue", { version: runner.restart_version })
                    : t("agents.runners.restartDuePlain")}
                </span>
              </>
            )}
            {runner.disk_used_bytes > 0 && (
              <>
                {" · "}
                <span className={runner.disk_low ? "text-[var(--tag-amber)]" : undefined}>
                  {t(runner.disk_low ? "agents.runners.diskWithLow" : "agents.runners.disk", {
                    size: formatBytes(runner.disk_used_bytes),
                  })}
                </span>
              </>
            )}
            {runner.disk_used_bytes === 0 && runner.disk_low && (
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
            const sandboxBroken = info.sandbox_ok === false;
            const statusText = isSignedOut
              ? info.signed_out_at && now - info.signed_out_at >= 60_000
                ? t("agents.runners.signedOutSince", { when: formatRelative(info.signed_out_at) })
                : t("agents.runners.signedOut")
              : isLimited && info.limit_until
                ? t("agents.runners.limitedUntil", { time: formatClockTime(info.limit_until, now) })
                : info.detail || t("agents.runners.signedIn");
            const showWarning =
              isSignedOut || isLimited || (!isSignedOut && !isLimited && Boolean(info.detail));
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
                      showWarning ? "text-foreground" : "text-muted-foreground",
                    )}
                  >
                    {showWarning && <StatusDot tone="waiting" />}
                    {statusText}
                  </span>
                </div>
                {sandboxBroken && (
                  <div className="mt-1.5 pl-11 text-[13px] max-sm:pl-0">
                    <span className="text-[var(--tag-amber)]">
                      {t("agents.runners.sandboxUnavailable")}
                    </span>
                    {info.sandbox_detail && (
                      <details className="mt-0.5 text-muted-foreground text-xs">
                        <summary className="cursor-pointer select-none hover:text-foreground">
                          {t("agents.runners.sandboxHelp")}
                        </summary>
                        <p className="mt-1 font-mono text-[12px] break-words">
                          {info.sandbox_detail}
                        </p>
                      </details>
                    )}
                  </div>
                )}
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

        <div className="flex items-start gap-6 max-sm:flex-col max-sm:items-start max-sm:gap-2">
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
            {runner.unpushed_worktrees.map((wt) => {
              const action = latestActionFor(actions, wt);
              const busy = action?.state === "queued" || action?.state === "sent";
              const commits = wt.commits ?? 0;
              return (
                <li key={worktreeKey(wt)} className="grid gap-1 py-2.5 text-[13px]">
                  <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                    <span className="shrink-0 font-medium tabular-nums">{wt.issue_key}</span>
                    {wt.branch && (
                      <code className="shrink-0 truncate rounded bg-muted px-1.5 py-0.5 font-mono text-xs">
                        {wt.branch}
                      </code>
                    )}
                    <span className="min-w-0 flex-1 truncate text-muted-foreground">
                      {commits > 0
                        ? t("agents.runners.unpushedCommits", { count: commits })
                        : !wt.reason || wt.reason.toLowerCase() === "local changes"
                          ? t("agents.runners.unpushedLocal")
                          : wt.reason}
                    </span>
                    <span className="shrink-0 text-muted-foreground tabular-nums">
                      {formatBytes(wt.bytes)}
                    </span>
                    <div className="flex shrink-0 items-center gap-1.5">
                      {commits > 0 && (
                        <Button
                          variant="outline"
                          size="xs"
                          disabled={busy}
                          onClick={() => setPushTarget(wt)}
                        >
                          {t("agents.runners.unpushedPush")}
                        </Button>
                      )}
                      <Button
                        variant="outline"
                        size="xs"
                        disabled={busy}
                        onClick={() => setDiscardTarget(wt)}
                      >
                        {t("agents.runners.unpushedRemove")}
                      </Button>
                    </div>
                  </div>
                  {action && (
                    <p
                      className={cn(
                        "text-xs",
                        action.state === "failed"
                          ? "text-[var(--tag-red)]"
                          : "text-muted-foreground",
                      )}
                    >
                      {t(`agents.runners.actionState.${action.state}`)}
                      {action.detail ? ` · ${action.detail}` : ""}
                    </p>
                  )}
                </li>
              );
            })}
          </ul>
        </div>
      )}

      {builds.length > 0 && (
        <div className="mt-5 border-t pt-4">
          <h3 className="mb-2 font-medium text-sm">{t("agents.runners.builds")}</h3>
          <BuildsList builds={builds} fold now={now} />
        </div>
      )}

      {discardTarget && (
        <DiscardWorktreeDialog
          runnerId={runner.id}
          worktree={discardTarget}
          onClose={() => setDiscardTarget(null)}
        />
      )}
      {pushTarget && (
        <PushWorktreeDialog
          runnerId={runner.id}
          worktree={pushTarget}
          onClose={() => setPushTarget(null)}
        />
      )}
    </section>
  );
}

function DiscardWorktreeDialog({
  runnerId,
  worktree,
  onClose,
}: {
  runnerId: string;
  worktree: UnpushedWorktree;
  onClose: () => void;
}) {
  const discard = useDiscardRunnerWorktree(runnerId);
  const [confirmKey, setConfirmKey] = useState("");
  const [error, setError] = useState<string | null>(null);
  const commits = worktree.commits ?? 0;
  const branchLabel = worktree.branch || `kura/${worktree.issue_key.toLowerCase()}`;
  const matches = confirmKey.trim().toLowerCase() === worktree.issue_key.toLowerCase();

  return (
    <Modal
      open
      onOpenChange={(open) => !open && onClose()}
      title={t("agents.runners.unpushedRemoveTitle", { key: worktree.issue_key })}
    >
      <Form
        submitLabel={t("agents.runners.unpushedRemove")}
        pending={discard.isPending}
        disabled={!matches}
        onSubmit={async () => {
          setError(null);
          try {
            await discard.mutateAsync({
              issueKey: worktree.issue_key,
              confirmIssueKey: confirmKey.trim(),
              confirmCommits: commits,
              branch: worktree.branch,
            });
            onClose();
          } catch (err) {
            setError(errorMessage(err));
          }
        }}
      >
        <p className="text-muted-foreground text-sm">
          {t("agents.runners.unpushedRemoveDescription", {
            key: worktree.issue_key,
            branch: branchLabel,
            count: commits,
          })}
        </p>
        <TextField
          label={t("agents.runners.unpushedConfirmKey", { key: worktree.issue_key })}
          value={confirmKey}
          placeholder={worktree.issue_key}
          onChange={(event) => setConfirmKey(event.target.value)}
        />
        {error && <p className="text-[var(--tag-red)] text-xs">{error}</p>}
      </Form>
    </Modal>
  );
}

function PushWorktreeDialog({
  runnerId,
  worktree,
  onClose,
}: {
  runnerId: string;
  worktree: UnpushedWorktree;
  onClose: () => void;
}) {
  const push = usePushRunnerWorktree(runnerId);
  const [error, setError] = useState<string | null>(null);
  const commits = worktree.commits ?? 0;
  const branchLabel = worktree.branch || `kura/${worktree.issue_key.toLowerCase()}`;

  return (
    <Modal
      open
      onOpenChange={(open) => !open && onClose()}
      title={t("agents.runners.unpushedPushTitle", {
        key: worktree.issue_key,
        branch: branchLabel,
      })}
    >
      <Form
        submitLabel={t("agents.runners.unpushedPush")}
        pending={push.isPending}
        onSubmit={async () => {
          setError(null);
          try {
            await push.mutateAsync({
              issueKey: worktree.issue_key,
              branch: worktree.branch,
            });
            onClose();
          } catch (err) {
            setError(errorMessage(err));
          }
        }}
      >
        <p className="text-muted-foreground text-sm">
          {t("agents.runners.unpushedPushDescription", {
            branch: branchLabel,
            count: commits,
          })}
        </p>
        {error && <p className="text-[var(--tag-red)] text-xs">{error}</p>}
      </Form>
    </Modal>
  );
}

function RepairCommandRow({ command }: { command: string }) {
  const [copied, setCopied] = useState(false);
  return (
    <div className="mt-1.5 grid gap-1 pl-11 max-sm:pl-0">
      <div className="flex flex-wrap items-center gap-2">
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
      <p className="text-muted-foreground text-xs">{t("agents.runners.repairWhere")}</p>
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
