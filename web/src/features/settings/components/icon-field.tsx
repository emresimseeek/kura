import type { LucideIcon } from "lucide-react";
import { t } from "@/i18n";
import { SelectField } from "./form";

const names = {
  book: "settings.iconName.book",
  box: "settings.iconName.box",
  bug: "settings.iconName.bug",
  cloud: "settings.iconName.cloud",
  code: "settings.iconName.code",
  database: "settings.iconName.database",
  folder: "settings.iconName.folder",
  globe: "settings.iconName.globe",
  megaphone: "settings.iconName.megaphone",
  palette: "settings.iconName.palette",
  rocket: "settings.iconName.rocket",
  server: "settings.iconName.server",
  shield: "settings.iconName.shield",
  smartphone: "settings.iconName.smartphone",
  wrench: "settings.iconName.wrench",
  zap: "settings.iconName.zap",
  bookmark: "settings.iconName.bookmark",
  "square-check": "settings.iconName.squareCheck",
  "list-tree": "settings.iconName.listTree",
  sparkles: "settings.iconName.sparkles",
  lightbulb: "settings.iconName.lightbulb",
  "message-circle-question": "settings.iconName.question",
  "flask-conical": "settings.iconName.flask",
} as const;

export function IconField({
  value,
  onChange,
  icons,
}: {
  value: string;
  onChange: (value: string) => void;
  icons: Record<string, LucideIcon>;
}) {
  return (
    <SelectField
      label={t("settings.icon")}
      value={value}
      onChange={onChange}
      options={[
        { value: "", label: t("settings.iconName.default") },
        ...Object.entries(icons).map(([name, Icon]) => ({
          value: name,
          label: (
            <>
              <Icon aria-hidden="true" />
              {name in names ? t(names[name as keyof typeof names]) : name}
            </>
          ),
        })),
      ]}
    />
  );
}
