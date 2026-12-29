import { useQueryClient } from "@tanstack/react-query";
import { Link, useSearch } from "@tanstack/react-router";
import { Check, Copy, Ellipsis, Pencil, Plus, Server, Trash2 } from "lucide-react";
import { useEffect, useId, useState } from "react";
import { keys } from "@/api/keys";
import {
  type RunnerCode,
  useCheckRunner,
  useCleanRunner,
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
  RunnerDiskInput,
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
import { Progress } from "@/components/ui/progress";
import { Switch } from "@/components/ui/switch";
import { BuildsList } from "@/features/agents/builds-list";
import { ProgramTile, programDisplayName, StatusDot } from "@/features/agents/status";
import { t } from "@/i18n";
import { copyText } from "@/lib/clipboard";
import { errorMessage } from "@/lib/errors";
import { formatBytes, formatClockTime, formatDateTime, formatRelative } from "@/lib/format";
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

function safeBackPath(back: string | undefined): string | null {
  if (!back?.startsWith("/w/")) return null;
  if (back.includes("//") || back.includes("\\") || back.includes(":")) return null;
  return back;
}

/** Runners in personal settings, matching D-runner-dark.png / D-runner-light.png. */
export default function RunnersRoute() {
  const runners = useRunners();
  const search = useSearch({ strict: false }) as {
    signIn?: string;
    runner?: string;
    back?: string;
  };
  const backPath = safeBackPath(search.back);
  const signInProgram = search.signIn?.toLowerCase();
  const signInRunnerId = search.runner;
  const [connecting, setConnecting] = useState(false);
  const [renaming, setRenaming] = useState<Runner | null>(null);
  const [removing, setRemoving] = useState<Runner | null>(null);
  const remove = useDeleteRunner();

  useEffect(() => {
    const hash = window.location.hash.replace(/^#/, "");
    if (!hash || !runners.data) return;
    document.getElementById(hash)?.scrollIntoView({ block: "center" });
  }, [runners.data]);

  const targetRunner = signInRunnerId
    ? runners.data?.find((r) => r.id === signInRunnerId)
    : runners.data?.[0];
  const targetProgramInfo =
    signInProgram && targetRunner ? targetRunner.programs[signInProgram] : undefined;
  const signInDone = Boolean(targetProgramInfo?.signed_in && !targetProgramInfo.signed_out);

  const connectButton = (
    <Button variant="outline" size="sm" onClick={() => setConnecting(true)}>
      <Plus aria-hidden="true" />
      {t("agents.runners.connect")}
    </Button>
  );

  return (
    <SettingsPage title={t("agents.runners.title")} howTo="runners" actions={connectButton}>
      {backPath && signInDone && (
        <div className="mb-4 flex items-center justify-between gap-3 rounded-lg border px-4 py-2.5 text-sm">
          <span>
            {t("agents.runners.signedIn")}
            {signInProgram ? ` · ${programDisplayName(signInProgram)}` : ""}
          </span>
          <Button asChild variant="outline" size="sm">
            <Link to={backPath as never}>{t("agents.runners.backToAgents")}</Link>
          </Button>
        </div>
      )}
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
            <div className="w-full divide-y">
              {list.map((runner) => (
                <RunnerSection
                  key={runner.id}
                  runner={runner}
                  signInProgram={
                    !signInRunnerId || signInRunnerId === runner.id ? signInProgram : undefined
                  }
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
  signInProgram,
  onRename,
  onRemove,
}: {
  runner: Runner;
  signInProgram?: string;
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

  const whereLabel =
    runner.in_container === true
      ? t("agents.runners.kind.container")
      : runner.in_container === false
        ? t("agents.runners.kind.home")
        : "";
  const baseParts = [
    runner.platform || "—",
    runner.version ? `Kura ${runner.version}` : "",
    whereLabel,
  ].filter(Boolean);
  const metaLine = runner.online
    ? t("agents.runners.meta", {
        details: baseParts.join(", "),
        state: t(`agents.runners.state.${runner.state}`),
        running: runner.running_jobs,
        max: runner.max_jobs,
      })
    : runner.last_seen_at
      ? t("agents.runners.metaOffline", {
          details: baseParts.join(", "),
          state: t(`agents.runners.state.${runner.state}`),
          when: formatRelative(runner.last_seen_at),
        })
      : `${baseParts.join(", ")}, ${t(`agents.runners.state.${runner.state}`)}`;
  const noOuterWallKey = runner.platform.startsWith("windows")
    ? "agents.runners.noOuterWall.windows"
    : runner.platform.startsWith("darwin")
      ? "agents.runners.noOuterWall.darwin"
      : null;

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
    <section id={`runner-${runner.id}`} className="scroll-mt-6 py-7 first:pt-2">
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
          {noOuterWallKey && (
            <p className="mt-0.5 text-muted-foreground text-xs">{t(noOuterWallKey)}</p>
          )}
          {runner.finishing && (
            <p className="mt-1 flex items-center gap-2 text-foreground text-[13px] tabular-nums">
              <StatusDot tone="waiting" />
              <span>
                {runner.finishing.version
                  ? t("agents.runners.finishing", {
                      version: runner.finishing.version,
                      count: runner.finishing.running_jobs,
                    })
                  : t("agents.runners.finishingNoVersion", {
                      count: runner.finishing.running_jobs,
                    })}
              </span>
            </p>
          )}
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

      <RunnerProgramsHeader runner={runner} now={now} />

      {programEntries.length > 0 && (
        <ul className="mt-2">
          {programEntries.map(([name, info]) => {
            const isSignedOut = info.signed_out || !info.signed_in;
            const isLimited = Boolean(info.limit_until && info.limit_until > now);
            const isRequestedSignIn = Boolean(
              signInProgram && name.toLowerCase() === signInProgram,
            );
            const repairCmd =
              isSignedOut || isRequestedSignIn ? signInCommands[name.toLowerCase()] : undefined;
            const sandboxBroken = info.sandbox_ok === false;
            const statusText = isSignedOut
              ? info.signed_out_at
                ? now - info.signed_out_at < 60_000
                  ? t("agents.runners.signedOutJustNow")
                  : t("agents.runners.signedOutSince", { when: formatRelative(info.signed_out_at) })
                : t("agents.runners.signedOut")
              : isLimited && info.limit_until
                ? t("agents.runners.limitedUntil", { time: formatClockTime(info.limit_until, now) })
                : info.detail || t("agents.runners.signedIn");
            const showWarning =
              isSignedOut || isLimited || (!isSignedOut && !isLimited && Boolean(info.detail));
            return (
              <li
                key={name}
                id={`runner-${runner.id}-program-${name.toLowerCase().replaceAll(" ", "-")}`}
                className={cn(
                  "scroll-mt-6 border-t py-2.5 text-sm",
                  isRequestedSignIn &&
                    isSignedOut &&
                    "-mx-3 rounded-lg border-transparent bg-muted/50 px-3",
                )}
              >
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
                {repairCmd && isSignedOut && (
                  <RepairCommandRow
                    command={repairCmd}
                    label={isRequestedSignIn ? t("agents.runners.signInNow") : undefined}
                  />
                )}
              </li>
            );
          })}
        </ul>
      )}

      <div className="mt-2 grid gap-4 border-t pt-5">
        <div
          id={`runner-${runner.id}-max-jobs`}
          className="flex scroll-mt-6 items-center gap-6 max-sm:flex-col max-sm:items-start max-sm:gap-2"
        >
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

        <div
          id={`runner-${runner.id}-build-places`}
          className="flex scroll-mt-6 items-start gap-6 max-sm:flex-col max-sm:items-start max-sm:gap-2"
        >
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

        <div
          id={`runner-${runner.id}-quiet-hours`}
          className="flex scroll-mt-6 items-start gap-6 max-sm:flex-col max-sm:items-start max-sm:gap-2"
        >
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
                className="h-[34px] w-auto shrink-0 tabular-nums"
              />
              <span className="text-muted-foreground text-sm">{t("agents.runners.to")}</span>
              <Input
                type="time"
                value={to}
                disabled={!runner.quiet_hours.enabled}
                onChange={(event) => setTo(event.target.value)}
                onBlur={() => saveQuiet({ to })}
                className="h-[34px] w-auto shrink-0 tabular-nums"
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

      <RunnerDiskSection runner={runner} />

      {runner.unpushed_worktrees.length > 0 && (
        <div className="mt-5 border-t pt-4">
          <h3 className="mb-2 font-medium text-sm">{t("agents.runners.unpushed")}</h3>
          <ul className="divide-y border-t">
            {runner.unpushed_worktrees.map((wt) => {
              const action = latestActionFor(actions, wt);
              const busy = action?.state === "queued" || action?.state === "sent";
              const commits = wt.commits ?? 0;
              return (
                <li
                  key={worktreeKey(wt)}
                  className="flex min-h-11 flex-wrap items-center gap-x-3 gap-y-1 py-2 text-[13px]"
                >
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
                  {wt.removes_at !== undefined && (
                    <span
                      title={formatDateTime(wt.removes_at)}
                      className="text-muted-foreground text-xs"
                    >
                      {t("agents.runners.unpushedRemovesItself", {
                        when: formatRelative(Math.max(wt.removes_at, Date.now())),
                      })}
                    </span>
                  )}
                  {action && (
                    <span
                      title={action.detail || undefined}
                      className={cn(
                        "shrink-0 text-xs",
                        action.state === "failed"
                          ? "text-[var(--tag-red)]"
                          : "text-muted-foreground",
                      )}
                    >
                      {t(`agents.runners.actionState.${action.state}`)}
                    </span>
                  )}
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

const diskGib = 1024 * 1024 * 1024;

type DiskFieldKey = keyof RunnerDiskInput;

const diskSettingFields = [
  {
    key: "disk_limit_gb",
    labelKey: "agents.runners.diskLimit",
    hintKey: "agents.runners.diskLimitHint",
    unitKey: "agents.runners.unitGB",
    max: 1000,
  },
  {
    key: "worktree_days",
    labelKey: "agents.runners.worktreeDays",
    hintKey: "agents.runners.worktreeDaysHint",
    unitKey: "agents.runners.unitDays",
    max: 365,
  },
  {
    key: "build_disk_limit_gb",
    labelKey: "agents.runners.buildDiskLimit",
    hintKey: "agents.runners.buildDiskLimitHint",
    unitKey: "agents.runners.unitGB",
    max: 1000,
  },
  {
    key: "build_copy_hours",
    labelKey: "agents.runners.buildCopyHours",
    hintKey: "agents.runners.buildCopyHoursHint",
    unitKey: "agents.runners.unitHours",
    max: 8760,
  },
  {
    key: "min_free_gb",
    labelKey: "agents.runners.minFree",
    hintKey: "agents.runners.minFreeHint",
    unitKey: "agents.runners.unitGB",
    max: 500,
  },
] as const;

function RunnerProgramsHeader({ runner, now }: { runner: Runner; now: number }) {
  const queryClient = useQueryClient();
  const check = useCheckRunner();
  const [checkRequestedAt, setCheckRequestedAt] = useState<number | null>(null);
  const [checkError, setCheckError] = useState<string | null>(null);
  const checkedAt = runner.programs_checked_at;
  const waitingForCheck =
    checkRequestedAt !== null && (checkedAt === undefined || checkedAt <= checkRequestedAt);

  useEffect(() => {
    if (!waitingForCheck || !runner.online) return;
    let tries = 0;
    const id = window.setInterval(() => {
      tries += 1;
      void queryClient.invalidateQueries({ queryKey: keys.runners });
      if (tries >= 8) {
        window.clearInterval(id);
      }
    }, 2000);
    return () => window.clearInterval(id);
  }, [waitingForCheck, runner.online, queryClient]);

  const handleCheck = async () => {
    setCheckError(null);
    const before = runner.programs_checked_at ?? 0;
    try {
      await check.mutateAsync(runner.id);
      setCheckRequestedAt(before);
    } catch (err) {
      setCheckError(
        errorMessage(err, {
          rate_limited: t("agents.runners.checkCooldown"),
        }),
      );
    }
  };

  return (
    <div className="mt-4 border-t pt-4">
      <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-2">
        <div className="flex min-w-0 flex-wrap items-baseline gap-x-2.5 gap-y-0.5">
          <h3 className="font-medium text-sm">{t("agents.runners.programs")}</h3>
          {checkedAt !== undefined && (
            <span
              className="text-muted-foreground text-xs tabular-nums"
              title={formatDateTime(checkedAt)}
            >
              {now - checkedAt < 60_000
                ? t("agents.runners.lastCheckedJustNow")
                : t("agents.runners.lastChecked", { when: formatRelative(checkedAt, now) })}
            </span>
          )}
        </div>
        <Button
          variant="outline"
          size="sm"
          disabled={!runner.online || check.isPending}
          pending={check.isPending}
          onClick={() => void handleCheck()}
        >
          {t("agents.runners.checkAgain")}
        </Button>
      </div>
      {checkError ? (
        <p className="mt-1.5 text-[var(--tag-red)] text-xs">{checkError}</p>
      ) : !runner.online ? (
        <p className="mt-1.5 text-muted-foreground text-xs">{t("agents.runners.checkOffline")}</p>
      ) : (
        waitingForCheck && (
          <p className="mt-1.5 text-muted-foreground text-xs">
            {t("agents.runners.checkRequested")}
          </p>
        )
      )}
    </div>
  );
}

function RunnerDiskSection({ runner }: { runner: Runner }) {
  const clean = useCleanRunner();
  const [confirmClean, setConfirmClean] = useState(false);
  const [cleanRequested, setCleanRequested] = useState(false);

  const hasRunnerBytes = runner.disk_runner_bytes !== undefined;
  const hasBuildBytes = runner.disk_build_bytes !== undefined;
  const hasFreeBytes =
    runner.disk_free_bytes !== undefined &&
    runner.disk_total_bytes !== undefined &&
    runner.disk_total_bytes > 0;
  const hasUsage = hasRunnerBytes || hasBuildBytes || hasFreeBytes;

  const runnerLimitGB = runner.disk.disk_limit_gb ?? runner.disk.defaults.disk_limit_gb;
  const buildLimitGB = runner.disk.build_disk_limit_gb ?? runner.disk.defaults.build_disk_limit_gb;
  const keptCount = runner.unpushed_worktrees.length;
  const keptBytes = runner.unpushed_worktrees.reduce((sum, wt) => sum + wt.bytes, 0);
  const keptCapped = keptCount >= 50;

  return (
    <div className="mt-5 border-t pt-5">
      <div className="flex items-center justify-between gap-3">
        <h3 className="font-medium text-sm">{t("agents.runners.diskSection")}</h3>
        <Button
          variant="outline"
          size="sm"
          disabled={!runner.online || clean.isPending}
          pending={clean.isPending}
          onClick={() => setConfirmClean(true)}
        >
          {t("agents.runners.cleanNow")}
        </Button>
      </div>

      {runner.disk_low && (
        <p className="mt-2 text-[var(--tag-amber)] text-[13px]">
          {t("agents.runners.diskLowPause")}
        </p>
      )}
      {!runner.online && (
        <p className="mt-2 text-muted-foreground text-xs">{t("agents.runners.cleanOffline")}</p>
      )}
      {runner.online && cleanRequested && (
        <p className="mt-2 text-muted-foreground text-xs">{t("agents.runners.cleanRequested")}</p>
      )}

      {hasUsage && (
        <div className="mt-4 grid gap-3">
          {hasRunnerBytes && runner.disk_runner_bytes !== undefined && (
            <div className="grid gap-1">
              <DiskUsageBar
                label={t("agents.runners.diskWork")}
                used={runner.disk_runner_bytes}
                limit={runnerLimitGB * diskGib}
              />
              {keptCount > 0 && (
                <p className="text-muted-foreground text-xs tabular-nums">
                  {t(keptCapped ? "agents.runners.diskKeptCapped" : "agents.runners.diskKept", {
                    count: keptCount,
                    size: formatBytes(keptBytes),
                  })}
                </p>
              )}
            </div>
          )}
          {hasBuildBytes && runner.disk_build_bytes !== undefined && (
            <DiskUsageBar
              label={t("agents.runners.diskBuilds")}
              used={runner.disk_build_bytes}
              limit={buildLimitGB * diskGib}
            />
          )}
          {hasFreeBytes &&
            runner.disk_free_bytes !== undefined &&
            runner.disk_total_bytes !== undefined && (
              <div className="flex items-baseline justify-between gap-3 text-[13px]">
                <span className="text-muted-foreground">{t("agents.runners.diskFree")}</span>
                <span
                  className={cn(
                    "tabular-nums",
                    runner.disk_low ? "text-[var(--tag-amber)]" : "text-muted-foreground",
                  )}
                >
                  {t("agents.runners.diskFreeValue", {
                    free: formatBytes(runner.disk_free_bytes),
                    total: formatBytes(runner.disk_total_bytes),
                  })}
                </span>
              </div>
            )}
        </div>
      )}

      <div className="mt-5 grid gap-4">
        {diskSettingFields.map((field) => (
          <DiskSettingRow
            key={field.key}
            runnerId={runner.id}
            fieldKey={field.key}
            label={t(field.labelKey)}
            hint={t(field.hintKey)}
            unit={t(field.unitKey)}
            max={field.max}
            current={runner.disk[field.key]}
            defaultValue={runner.disk.defaults[field.key]}
          />
        ))}
      </div>

      <ConfirmDialog
        open={confirmClean}
        onOpenChange={setConfirmClean}
        title={t("agents.runners.cleanTitle", { name: runner.name })}
        description={t("agents.runners.cleanDescription")}
        confirmLabel={t("agents.runners.cleanConfirm")}
        destructive={false}
        onConfirm={async () => {
          await clean.mutateAsync(runner.id);
          setCleanRequested(true);
        }}
      />
    </div>
  );
}

function DiskUsageBar({ label, used, limit }: { label: string; used: number; limit: number }) {
  const over = limit > 0 && used > limit;
  const pct = limit > 0 ? Math.min(100, Math.max(0, Math.round((used / limit) * 100))) : 0;
  return (
    <div className="grid gap-1.5">
      <div className="flex items-baseline justify-between gap-3 text-[13px]">
        <span className="truncate">{label}</span>
        <span
          className={cn(
            "shrink-0 tabular-nums",
            over ? "text-[var(--tag-amber)]" : "text-muted-foreground",
          )}
        >
          {t("agents.runners.diskUsage", {
            used: formatBytes(used),
            limit: formatBytes(limit),
          })}
          {over ? ` ${t("agents.runners.diskOverLimit")}` : ""}
        </span>
      </div>
      <Progress
        value={pct}
        aria-label={label}
        className="h-1.5"
        indicatorClassName={over ? "bg-[var(--tag-amber)]" : undefined}
      />
    </div>
  );
}

function DiskSettingRow({
  runnerId,
  fieldKey,
  label,
  hint,
  unit,
  max,
  current,
  defaultValue,
}: {
  runnerId: string;
  fieldKey: DiskFieldKey;
  label: string;
  hint: string;
  unit: string;
  max: number;
  current: number | null;
  defaultValue: number;
}) {
  const inputId = useId();
  const update = useUpdateRunner();
  const [typed, setTyped] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const value = typed ?? (current !== null ? String(current) : "");

  const commit = async () => {
    if (typed === null) return;
    const raw = typed.trim();
    if (raw === "") {
      if (current === null) {
        setTyped(null);
        setError(null);
        return;
      }
      setError(null);
      try {
        await update.mutateAsync({ id: runnerId, input: { disk: { [fieldKey]: null } } });
        setTyped(null);
      } catch (err) {
        setError(errorMessage(err));
      }
      return;
    }
    if (!/^\d+$/.test(raw)) {
      setError(t("agents.runners.diskRangeError", { min: 1, max }));
      return;
    }
    const parsed = Number(raw);
    if (!Number.isSafeInteger(parsed) || parsed < 1 || parsed > max) {
      setError(t("agents.runners.diskRangeError", { min: 1, max }));
      return;
    }
    if (parsed === current) {
      setTyped(null);
      setError(null);
      return;
    }
    setError(null);
    try {
      await update.mutateAsync({ id: runnerId, input: { disk: { [fieldKey]: parsed } } });
      setTyped(null);
    } catch (err) {
      setError(errorMessage(err));
    }
  };

  return (
    <div className="flex items-start gap-6 max-sm:flex-col max-sm:items-start max-sm:gap-2">
      <label
        htmlFor={inputId}
        className="w-[168px] shrink-0 pt-1.5 text-muted-foreground text-sm max-sm:w-auto max-sm:pt-0"
      >
        {label}
      </label>
      <div className="grid min-w-0 flex-1 gap-1 max-sm:w-full">
        <div className="flex items-center gap-2">
          <Input
            id={inputId}
            inputMode="numeric"
            placeholder={String(defaultValue)}
            value={value}
            aria-invalid={Boolean(error)}
            disabled={update.isPending}
            onChange={(event) => {
              setTyped(event.target.value);
              if (error) setError(null);
            }}
            onBlur={() => void commit()}
            onKeyDown={(event) => {
              if (event.key === "Enter") {
                event.preventDefault();
                event.currentTarget.blur();
              }
            }}
            className="h-[34px] w-40 tabular-nums max-sm:min-w-0 max-sm:flex-1"
          />
          <span className="w-12 shrink-0 text-muted-foreground text-[13px]">{unit}</span>
        </div>
        <span className="text-muted-foreground text-xs">{hint}</span>
        {error && <span className="text-[var(--tag-red)] text-xs">{error}</span>}
      </div>
    </div>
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

function RepairCommandRow({ command, label }: { command: string; label?: string }) {
  const [copied, setCopied] = useState(false);
  return (
    <div className="mt-1.5 grid gap-1 pl-11 max-sm:pl-0">
      <div className="flex flex-wrap items-center gap-2">
        <span className="text-muted-foreground text-xs">
          {label ?? t("agents.runners.repairCommand")}
        </span>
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
