import { Link } from "@tanstack/react-router";
import { Eye } from "lucide-react";
import type { CustomField, Project, Standard } from "@/api/types";
import { IconButton } from "@/components/icon-button";
import { Section } from "@/components/layout";
import { useWorkspace } from "@/features/shell";
import { t } from "@/i18n";

import { fieldLabel } from "./standard-form";

/** What a standard requires, in one line. */
export function standardSummary(standard: Standard, customFields?: CustomField[]): string {
  const sections = standard.sections.filter((section) => section.required).length;
  const names = standard.fields.map((name) => fieldLabel(name, customFields)).join(", ");
  const parts = [
    ...(sections > 0 ? [t("standards.list.sections", { count: sections })] : []),
    ...(names ? [t("standards.list.fields", { names })] : []),
  ];
  if (parts.length > 0 && standard.asks_from !== null) parts.push(t("standards.list.newOnly"));
  return parts.join(" · ") || t("standards.list.nothing");
}

/** What the list of standards says while they are off. */
export const offNote = ({ dates_from }: Pick<Project, "dates_from">) =>
  t(dates_from === null ? "standards.switch.offNote" : "standards.switch.offNoteDates");

/** Shows a standard to those who cannot change it. */
export function PreviewButton({ name, onClick }: { name: string; onClick: () => void }) {
  return (
    <IconButton
      edge="end"
      className="text-muted-foreground"
      label={t("standards.form.previewItem", { name })}
      onClick={onClick}
    >
      <Eye aria-hidden="true" />
    </IconButton>
  );
}

/** Pages have their standards in the templates. */
export function TemplatesHint() {
  const workspace = useWorkspace();
  return (
    <Section title={t("settings.page.templates")} description={t("standards.list.templates")}>
      <Link
        to="/settings/w/$slug/templates"
        params={{ slug: workspace.slug }}
        className="rounded-sm underline underline-offset-2 outline-none focus-visible:ring-2 focus-visible:ring-ring"
      >
        {t("standards.list.openTemplates")}
      </Link>
    </Section>
  );
}
