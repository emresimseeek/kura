import { useAccount, useUpdateAccount } from "@/api/account";
import { FormError } from "@/components/error-state";
import { FieldGroup } from "@/components/ui/field";
import { type Locale, locales, setLocale, t, useLocale } from "@/i18n";
import { setTheme, type Theme, themes, useTheme } from "@/lib/theme";
import { SelectField } from "../components/form";
import { SettingsPage } from "../settings-page";

// Each language is named in itself, so it can be found by someone who reads only that one.
const localeNames: Record<Locale, string> = { en: "English", tr: "Türkçe" };

export default function PreferencesRoute() {
  const account = useAccount();
  const update = useUpdateAccount();
  const locale = useLocale();
  const theme = useTheme();
  const zones = [...new Set(["UTC", account.time_zone, ...Intl.supportedValuesOf("timeZone")])];

  return (
    <SettingsPage title={t("settings.page.preferences")}>
      <FieldGroup className="max-w-md">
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
          label={t("settings.preferences.theme")}
          value={theme}
          options={themes.map((value) => ({ value, label: t(`common.theme.${value}`) }))}
          onChange={(value) => setTheme(value as Theme)}
        />
        <SelectField
          label={t("settings.preferences.timeZone")}
          description={t("settings.preferences.timeZoneHint")}
          value={account.time_zone}
          options={zones.map((value) => ({ value, label: value.replaceAll("_", " ") }))}
          onChange={(time_zone) => update.mutate({ time_zone })}
        />
        <FormError error={update.error} />
      </FieldGroup>
    </SettingsPage>
  );
}
