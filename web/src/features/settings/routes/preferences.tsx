import { useAccount, useUpdateAccount } from "@/api/account";
import type { ProjectView, WeekStart } from "@/api/types";
import { FormError } from "@/components/error-state";
import { Section } from "@/components/layout";
import { FieldGroup } from "@/components/ui/field";
import { type Locale, locales, setLocale, t, useLocale } from "@/i18n";
import { AppearanceSection } from "../components/appearance";
import { SelectField, SwitchRow } from "../components/form";
import { SettingsPage } from "../settings-page";

// Each language is named in itself, so it can be found by someone who reads only that one.
const localeNames: Record<Locale, string> = { en: "English", tr: "Türkçe" };

const weekStarts: WeekStart[] = ["monday", "sunday", "saturday"];
const projectViewChoices: ProjectView[] = ["board", "list", "backlog", "calendar", "timeline"];

export default function PreferencesRoute() {
  const account = useAccount();
  const update = useUpdateAccount();
  const locale = useLocale();
  const zones = [...new Set(["UTC", account.time_zone, ...Intl.supportedValuesOf("timeZone")])];

  return (
    <SettingsPage title={t("settings.page.preferences")}>
      <AppearanceSection />
      <Section title={t("settings.preferences.general")}>
        <FieldGroup>
          <SelectField
            label={t("settings.preferences.language")}
            value={locale}
            options={locales.map((value) => ({ value, label: localeNames[value] }))}
            onChange={(value) => {
              setLocale(value);
              update.mutate({ locale: value });
            }}
          />
          <SelectField
            label={t("settings.preferences.timeZone")}
            description={t("settings.preferences.timeZoneHint")}
            value={account.time_zone}
            options={zones.map((value) => ({ value, label: value.replaceAll("_", " ") }))}
            onChange={(time_zone) => update.mutate({ time_zone })}
          />
          <SelectField
            label={t("settings.preferences.weekStart")}
            value={account.week_start}
            options={weekStarts.map((value) => ({
              value,
              label: t(`settings.preferences.weekStart.${value}`),
            }))}
            onChange={(value) => update.mutate({ week_start: value as WeekStart })}
          />
          <SelectField
            label={t("settings.preferences.projectView")}
            description={t("settings.preferences.projectViewHint")}
            value={account.project_view}
            options={projectViewChoices.map((value) => ({
              value,
              label: t(`common.nav.${value}`),
            }))}
            onChange={(value) => update.mutate({ project_view: value as ProjectView })}
          />
          <SwitchRow
            label={t("settings.preferences.showGitHubStar")}
            description={t("settings.preferences.showGitHubStarHint")}
            checked={account.show_github_star}
            disabled={update.isPending}
            onChange={(show_github_star) => update.mutate({ show_github_star })}
          />
          <FormError error={update.error} />
        </FieldGroup>
      </Section>
    </SettingsPage>
  );
}
