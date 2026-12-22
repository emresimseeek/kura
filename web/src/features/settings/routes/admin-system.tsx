import { RefreshCw } from "lucide-react";
import type { ReactNode } from "react";
import { useSystem, useTestEmail } from "@/api/admin";
import type { BackupPlace, System } from "@/api/types";
import { FormError } from "@/components/error-state";
import { Section } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { getLocale, t } from "@/i18n";
import { formatBytes, formatDateTime, formatNumber, formatRelative } from "@/lib/format";
import { Facts, Loaded } from "../components/layout";
import { SettingsPage } from "../settings-page";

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

function BackupState({ place }: { place: BackupPlace }) {
  return (
    <>
      {place.last_success_at ? formatDateTime(place.last_success_at) : t("settings.never")}
      {place.last_error_at !== null && (
        <span className="block text-destructive">
          {t("settings.system.backupFailed", {
            time: formatDateTime(place.last_error_at),
            error: place.last_error,
          })}
        </span>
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
      <Loaded query={system}>{(data) => <State system={data} />}</Loaded>
    </SettingsPage>
  );
}

function State({ system }: { system: System }) {
  const test = useTestEmail();
  const { database, storage, sign_in } = system;
  return (
    <>
      <p className="text-muted-foreground">
        {t("settings.system.checked", { time: formatRelative(system.checked_at) })}
      </p>
      <Section title={t("settings.system.instance")}>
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
            ...storage.backups.map((place): [string, ReactNode] => [
              place.place === "s3"
                ? t("settings.system.backupBucket", { name: place.name })
                : t("settings.system.backupFolder", { name: place.name }),
              <BackupState key={place.place} place={place} />,
            ]),
          ]}
        />
      </Section>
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
            [t("settings.system.registration"), yes(sign_in.registration === "open")],
          ]}
        />
      </Section>
    </>
  );
}
