import type { VersionUpdate } from "@/api/types";
import { t } from "@/i18n";
import { formatDay, formatRelative, toDay } from "@/lib/format";

const link =
  "rounded-sm underline underline-offset-3 outline-none focus-visible:ring-2 focus-visible:ring-ring";

/** Whether there is a newer Kura, in one line above the version that runs. */
export function VersionLine({ update }: { update: VersionUpdate }) {
  const { state, version, checked_at: checked, released_at: released } = update;
  if (state === "off") return null;
  if (state === "current" && checked !== null) {
    return t("settings.version.current", { time: formatRelative(checked) });
  }
  if (state !== "available") {
    return checked === null
      ? t("settings.version.never")
      : t("settings.version.unknown", { date: formatDay(toDay(new Date(checked))) });
  }
  return (
    <span className="text-foreground">
      {update.security && (
        <strong className="font-medium">{t("settings.version.security")} </strong>
      )}
      {released === null
        ? t("settings.version.available", { version })
        : t("settings.version.availableSince", {
            version,
            date: formatDay(toDay(new Date(released))),
          })}{" "}
      <span className="whitespace-nowrap">
        {" "}
        <a href={update.url} target="_blank" rel="noreferrer" className={link}>
          {t("settings.version.news")}
        </a>
        {" · "}
        <a
          href={`https://github.com/emresimseeek/kura/blob/v${version}/docs/install.md#upgrading`}
          target="_blank"
          rel="noreferrer"
          className={link}
        >
          {t("settings.version.howTo")}
        </a>
      </span>
    </span>
  );
}
