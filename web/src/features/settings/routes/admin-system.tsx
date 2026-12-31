import { RefreshCw } from "lucide-react";
import { useState } from "react";
import {
  useAllowAutoUpdate,
  useInstallAutoUpdateNow,
  useSaveAdminSettings,
  useSystem,
  useTestEmail,
} from "@/api/admin";
import { useProviderName } from "@/api/instance";
import type { AutoUpdateMode, AutoUpdateStatus, BackupPlace, System } from "@/api/types";
import { FormError } from "@/components/error-state";
import { Section } from "@/components/layout";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { FieldGroup } from "@/components/ui/field";
import { getLocale, t } from "@/i18n";
import { formatBytes, formatDateTime, formatNumber, formatRelative } from "@/lib/format";
import { cn } from "@/lib/utils";
import { Form, SelectField } from "../components/form";
import { Facts, Loaded, rowsClass } from "../components/layout";
import { SettingsPage } from "../settings-page";
import { SystemSkeleton } from "../skeletons";
import { VersionLine } from "../version-line";

const yes = (value: boolean) => (value ? t("settings.yes") : t("settings.no"));
const state = (ok: boolean) => (ok ? t("settings.system.healthy") : t("settings.system.failing"));
const pair = (value: { waiting: number; failed: number }) =>
  `${formatNumber(value.waiting)}, ${formatNumber(value.failed)}`;

function uptime(seconds: number) {
  const unit = seconds >= 86_400 ? "day" : seconds >= 3600 ? "hour" : "minute";
  const size = { day: 86_400, hour: 3600, minute: 60 }[unit];
  return new Intl.NumberFormat(getLocale(), {
    style: "unit",
    unit,
    unitDisplay: "long",
    maximumFractionDigits: 0,
  }).format(Math.floor(seconds / size));
}

const bad = "text-destructive";
const quiet = "text-muted-foreground";

/** One place of the nightly backups: when the last one was made, and what reading it back found. */
function Backup({ place }: { place: BackupPlace }) {
  return (
    <li className="grid gap-1 py-2">
      <div className="flex items-baseline justify-between gap-4">
        <span className="wrap-anywhere min-w-0 font-medium">
          {t(place.place === "s3" ? "settings.system.bucket" : "settings.system.backupFolder", {
            name: place.name,
          })}
        </span>
        <span className="shrink-0 tabular-nums">
          {place.last_success_at ? formatDateTime(place.last_success_at) : t("settings.never")}
        </span>
      </div>
      {place.last_error_at !== null && (
        <p className={cn("wrap-anywhere", bad)}>
          {t("settings.system.backupFailed", {
            time: formatDateTime(place.last_error_at),
            error: place.last_error,
          })}
        </p>
      )}
      {place.problem === "late" && <p className={bad}>{t("settings.system.backupLate")}</p>}
      <Check place={place} />
    </li>
  );
}

function Check({ place: { check, problem } }: { place: BackupPlace }) {
  if (!check) return <p className={quiet}>{t("settings.system.checkNever")}</p>;
  const time = formatDateTime(check.checked_at);
  if (check.state !== "good") {
    const key =
      check.state === "damaged" ? "settings.system.checkDamaged" : "settings.system.checkNot";
    return <p className={cn("wrap-anywhere", bad)}>{t(key, { time, error: check.error })}</p>;
  }
  const notLoaded = check.skipped.includes("load");
  return (
    <>
      <p className={quiet}>
        {t("settings.system.checkGood", {
          time,
          issues: t("settings.system.checkIssues", { count: check.issues }),
          pages: t("settings.system.checkPages", { count: check.pages }),
          files: t("settings.system.checkFiles", { count: check.files }),
        })}
      </p>
      {check.skipped.map((what) => {
        const waiting = what === "load" && problem === "";
        return (
          <p key={what} className={what === "load" && !waiting ? bad : quiet}>
            {t(waiting ? "settings.system.checkLoadWaiting" : `settings.system.skipped.${what}`)}
          </p>
        );
      })}
      {/* Good, but long ago. */}
      {problem === "unchecked" && !notLoaded && (
        <p className={bad}>{t("settings.system.checkLate")}</p>
      )}
    </>
  );
}

export default function AdminSystemRoute() {
  const system = useSystem();
  return (
    <SettingsPage
      title={t("settings.page.system")}
      actions={
        <Button variant="outline" pending={system.isFetching} onClick={() => void system.refetch()}>
          <RefreshCw aria-hidden="true" />
          {t("settings.refresh")}
        </Button>
      }
    >
      <Loaded query={system} skeleton={<SystemSkeleton />}>
        {(data) => <State system={data} />}
      </Loaded>
    </SettingsPage>
  );
}

function versionPrefix(version: string): { major: string; minor: string } {
  const match = version.replace(/^v/, "").match(/^(\d+)\.(\d+)\./);
  return match ? { major: match[1] ?? "x", minor: match[2] ?? "x" } : { major: "x", minor: "x" };
}

function parseRelease(raw: string): [number, number, number] | null {
  const cleaned = raw
    .trim()
    .replace(/(-[0-9]+-g[0-9a-f]+)?(-dirty)?$/, "")
    .replace(/^v/, "");
  const match = /^(\d+)\.(\d+)\.(\d+)$/.exec(cleaned);
  return match ? [Number(match[1]), Number(match[2]), Number(match[3])] : null;
}

function isNewerRelease(candidate: string, running: string): boolean {
  const c = parseRelease(candidate);
  const r = parseRelease(running);
  if (!c || !r) return false;
  for (let i = 0; i < 3; i++) {
    if (c[i] !== r[i]) return (c[i] ?? 0) > (r[i] ?? 0);
  }
  return false;
}

function autoUpdateReasonText(auto: AutoUpdateStatus): string {
  if (!auto.last_action) return t("settings.autoUpdate.neverChecked");
  if (auto.last_action === "install") {
    return t("settings.autoUpdate.action.install", { version: auto.last_candidate });
  }
  if (auto.last_action === "installing") {
    return t("settings.autoUpdate.action.installing", { version: auto.last_candidate });
  }
  if (auto.last_action === "watching") {
    return t("settings.autoUpdate.action.watching", { version: auto.last_candidate });
  }
  if (auto.last_action === "bad_signature") {
    return t("settings.autoUpdate.action.badSignature", { version: auto.last_candidate });
  }
  if (auto.last_action === "nothing") {
    return t("settings.autoUpdate.action.nothing");
  }
  const reasonMap = {
    off: "settings.autoUpdate.reason.off",
    paused: "settings.autoUpdate.reason.paused",
    needs_approval: "settings.autoUpdate.reason.needsApproval",
    waiting_time: "settings.autoUpdate.reason.waitingTime",
    out_of_range: "settings.autoUpdate.reason.outOfRange",
    rolled_back: "settings.autoUpdate.reason.rolledBack",
    failed_before: "settings.autoUpdate.reason.failedBefore",
    changeover_not_allowed: "settings.autoUpdate.reason.changeoverNotAllowed",
    quiet_hours: "settings.autoUpdate.reason.quietHours",
    no_manifest: "settings.autoUpdate.reason.noManifest",
  } as const;
  const key = reasonMap[auto.last_reason as keyof typeof reasonMap];
  const base = key ? t(key, { version: auto.last_candidate }) : auto.last_reason;
  if (auto.wait_until) {
    return t("settings.autoUpdate.waitUntil", {
      reason: base,
      time: formatDateTime(auto.wait_until),
    });
  }
  return base;
}

function AutoUpdateSection({ system }: { system: System }) {
  const auto = system.auto_update;
  const save = useSaveAdminSettings();
  const allow = useAllowAutoUpdate();
  const installNow = useInstallAutoUpdateNow();
  const { major, minor } = versionPrefix(system.version);
  const [draft, setDraft] = useState({
    mode: auto.mode,
    wait_hours: String(auto.wait_hours),
    quiet_start: auto.quiet_start,
    quiet_end: auto.quiet_end,
    quiet_tz: auto.quiet_tz,
  });

  const canAllow =
    auto.last_action === "wait" &&
    auto.last_reason === "needs_approval" &&
    Boolean(auto.last_candidate) &&
    isNewerRelease(auto.last_candidate, system.version) &&
    auto.approved_version !== auto.last_candidate;
  const installCandidate =
    (auto.last_action === "install" || auto.last_action === "wait") &&
    auto.last_candidate &&
    isNewerRelease(auto.last_candidate, system.version) &&
    auto.last_reason !== "needs_approval" &&
    auto.last_reason !== "out_of_range" &&
    auto.last_reason !== "changeover_not_allowed" &&
    auto.last_reason !== "bad_signature" &&
    auto.last_reason !== "no_manifest"
      ? auto.last_candidate
      : "";
  const canInstallNow =
    auto.mode !== "off" &&
    !auto.paused &&
    Boolean(installCandidate) &&
    auto.install_now_version !== installCandidate;

  // While it is off there is nothing to report and nothing to pause.
  const on = auto.mode !== "off";

  return (
    <Section title={t("settings.autoUpdate.title")}>
      {auto.bad_signature && (
        <p className={cn("wrap-anywhere mb-3", bad)}>
          {t("settings.autoUpdate.badSignatureAlert", {
            version: auto.bad_signature.version,
            time: formatDateTime(auto.bad_signature.at),
            error: auto.bad_signature.error,
          })}
        </p>
      )}
      {on && (
        <>
          <Facts
            items={[
              [
                t("settings.autoUpdate.lastServiceCheck"),
                auto.last_next_at ? formatDateTime(auto.last_next_at) : t("settings.never"),
              ],
              [t("settings.autoUpdate.status"), autoUpdateReasonText(auto)],
            ]}
          />
          <div className="mt-3 flex flex-wrap items-center gap-3">
            <Button
              variant="outline"
              pending={save.isPending && save.variables.auto_update_paused !== undefined}
              disabled={save.isPending}
              onClick={() => save.mutate({ auto_update_paused: !auto.paused })}
            >
              {auto.paused ? t("settings.autoUpdate.resume") : t("settings.autoUpdate.pause")}
            </Button>
            {canAllow && (
              <Button
                variant="outline"
                pending={allow.isPending}
                onClick={() => allow.mutate(auto.last_candidate)}
              >
                {t("settings.autoUpdate.allow", { version: auto.last_candidate })}
              </Button>
            )}
            {canInstallNow && (
              <Button
                variant="outline"
                pending={installNow.isPending}
                onClick={() => installNow.mutate(installCandidate)}
              >
                {t("settings.autoUpdate.installNow", { version: installCandidate })}
              </Button>
            )}
          </div>
        </>
      )}
      <FormError error={allow.error ?? installNow.error} />
      <div className="mt-4">
        <Form
          inline
          submitLabel={t("settings.instance.save")}
          pending={save.isPending && save.variables.auto_update_paused === undefined}
          disabled={save.isPending}
          error={save.error}
          onSubmit={() => {
            const parsedHours = Number.parseInt(draft.wait_hours, 10);
            return save.mutateAsync({
              auto_update_mode: draft.mode,
              auto_update_wait_hours: Number.isNaN(parsedHours) ? 24 : parsedHours,
              auto_update_quiet_start: draft.quiet_start.trim(),
              auto_update_quiet_end: draft.quiet_end.trim(),
              auto_update_quiet_tz: draft.quiet_tz.trim() || "UTC",
            });
          }}
        >
          <FieldGroup>
            <SelectField
              label={t("settings.autoUpdate.mode")}
              description={t("settings.autoUpdate.modeHint")}
              value={draft.mode}
              options={[
                { value: "off", label: t("settings.autoUpdate.mode.off") },
                {
                  value: "minor",
                  label: t("settings.autoUpdate.mode.minor", { major, minor }),
                },
                {
                  value: "major",
                  label: t("settings.autoUpdate.mode.major", { major }),
                },
              ]}
              onChange={(value) => {
                save.reset();
                setDraft({ ...draft, mode: value as AutoUpdateMode });
              }}
            />
            {draft.mode !== "off" && (
              <>
                <TextField
                  label={t("settings.autoUpdate.waitHours")}
                  description={t("settings.autoUpdate.waitHoursHint")}
                  type="number"
                  min={0}
                  max={720}
                  value={draft.wait_hours}
                  onChange={(event) => {
                    save.reset();
                    setDraft({ ...draft, wait_hours: event.target.value });
                  }}
                />
                <div className="grid gap-3 sm:grid-cols-3">
                  <TextField
                    label={t("settings.autoUpdate.quietStart")}
                    placeholder="09:00"
                    value={draft.quiet_start}
                    onChange={(event) => {
                      save.reset();
                      setDraft({ ...draft, quiet_start: event.target.value });
                    }}
                  />
                  <TextField
                    label={t("settings.autoUpdate.quietEnd")}
                    placeholder="17:00"
                    value={draft.quiet_end}
                    onChange={(event) => {
                      save.reset();
                      setDraft({ ...draft, quiet_end: event.target.value });
                    }}
                  />
                  <TextField
                    label={t("settings.autoUpdate.quietTZ")}
                    placeholder="UTC"
                    value={draft.quiet_tz}
                    onChange={(event) => {
                      save.reset();
                      setDraft({ ...draft, quiet_tz: event.target.value });
                    }}
                  />
                </div>
              </>
            )}
          </FieldGroup>
          {save.isSuccess && <p role="status">{t("settings.saved")}</p>}
        </Form>
      </div>
      {auto.reports.length > 0 && (
        <ul className={cn(rowsClass, "mt-4")}>
          {auto.reports.map((rep) => (
            <li
              key={`${rep.at}-${rep.state}-${rep.version}-${rep.detail}`}
              className="grid gap-1 py-2"
            >
              <div className="flex items-baseline justify-between gap-4">
                <span className="font-medium">
                  {t(`settings.autoUpdate.report.${rep.state}`, { version: rep.version })}
                </span>
                <span className="shrink-0 tabular-nums">{formatDateTime(rep.at)}</span>
              </div>
              {rep.detail && (
                <p
                  className={cn(
                    "wrap-anywhere",
                    rep.state === "failed" || rep.state === "rolled-back" ? bad : quiet,
                  )}
                >
                  {rep.detail}
                </p>
              )}
            </li>
          ))}
        </ul>
      )}
    </Section>
  );
}

function State({ system }: { system: System }) {
  const test = useTestEmail();
  const oidc = useProviderName()("oidc");
  const { database, storage, sign_in } = system;
  return (
    <>
      <p className="text-muted-foreground">
        {t("settings.system.checked", { time: formatRelative(system.checked_at) })}
      </p>
      <Section
        title={t("settings.system.instance")}
        description={<VersionLine update={system.update} />}
      >
        <Facts
          items={[
            [t("settings.system.version"), system.version],
            [t("settings.system.goVersion"), system.go_version],
            [t("settings.system.uptime"), uptime(system.uptime_seconds)],
            [t("settings.system.memory"), formatBytes(system.memory_bytes)],
            [t("settings.system.connections"), formatNumber(system.live_connections)],
          ]}
        />
      </Section>
      <AutoUpdateSection system={system} />
      <Section title={t("settings.system.database")}>
        <Facts
          items={[
            [t("settings.system.state"), state(database.ok)],
            [
              t("settings.system.engine"),
              `${database.engine === "sqlite" ? "SQLite" : "PostgreSQL"} ${database.version}`,
            ],
            [t("settings.system.migrations"), formatNumber(database.migrations)],
            [t("settings.system.size"), formatBytes(database.size_bytes)],
            [t("settings.system.latency"), `${formatNumber(database.latency_ms)} ms`],
          ]}
        />
      </Section>
      <Section title={t("settings.system.storage")}>
        <Facts
          items={[
            [
              t("settings.system.files"),
              storage.backend === "s3"
                ? t("settings.system.bucket", { name: storage.bucket })
                : t("settings.system.folder"),
            ],
            [t("settings.system.writable"), yes(storage.ok)],
            [t("settings.system.used"), formatBytes(storage.files_bytes)],
            [t("settings.system.free"), formatBytes(storage.free_bytes)],
            [
              t("settings.system.backup"),
              storage.last_backup_at ? formatDateTime(storage.last_backup_at) : t("settings.never"),
            ],
          ]}
        />
      </Section>
      {storage.backups.length > 0 && (
        <Section title={t("settings.system.nightly")}>
          <ul className={rowsClass}>
            {storage.backups.map((place) => (
              <Backup key={place.place} place={place} />
            ))}
          </ul>
        </Section>
      )}
      <Section title={t("settings.system.background")}>
        <Facts
          items={[
            [t("settings.system.jobs"), pair(system.jobs)],
            [t("settings.system.deliveries"), pair(system.webhooks)],
          ]}
        />
      </Section>
      <Section title={t("settings.system.email")}>
        <Facts items={[[t("settings.system.smtp"), yes(system.email.configured)]]} />
        {system.email.configured && (
          <div className="mt-3 flex flex-wrap items-center gap-3">
            <Button variant="outline" pending={test.isPending} onClick={() => test.mutate()}>
              {t("settings.system.testEmail")}
            </Button>
            {test.isSuccess && <span role="status">{t("settings.system.testSent")}</span>}
            <FormError error={test.error} />
          </div>
        )}
      </Section>
      <Section title={t("settings.system.signIn")}>
        <Facts
          items={[
            [t("settings.system.passwordSignIn"), yes(sign_in.password)],
            ["Google", yes(sign_in.google)],
            ["GitHub", yes(sign_in.github)],
            [oidc, yes(sign_in.oidc)],
            [t("settings.system.registration"), yes(sign_in.registration === "open")],
          ]}
        />
      </Section>
    </>
  );
}
