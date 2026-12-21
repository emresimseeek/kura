import type { ReactNode } from "react";
import { PageHeader } from "@/components/page-header";
import { TopBar } from "@/features/shell";
import { t } from "@/i18n";

interface SettingsPageProps {
  title: string;
  description?: ReactNode;
  actions?: ReactNode;
  children: ReactNode;
}

/** The heading of one settings page, in the page and in the bar at the top. */
export function SettingsPage({ title, description, actions, children }: SettingsPageProps) {
  return (
    <>
      <TopBar
        title={title}
        heading={false}
        crumbs={[{ id: "settings", node: t("common.nav.settings") }]}
      />
      <PageHeader title={title} description={description} actions={actions} />
      {children}
    </>
  );
}
