import { useParams } from "@tanstack/react-router";
import type { ReactNode } from "react";
import { useWorkspaces } from "@/api/workspaces";
import { Column } from "@/components/layout";
import { TopBar, useOptionalProject } from "@/features/shell";
import { t } from "@/i18n";

interface SettingsPageProps {
  title: string;
  description?: ReactNode;
  /** The main button of the page. It stands in the top bar, as on every screen. */
  actions?: ReactNode;
  children: ReactNode;
}

/** One settings page. Its fields, rows and lines all end at the edges of one column. */
export function SettingsPage({ title, description, actions, children }: SettingsPageProps) {
  const { slug } = useParams({ strict: false });
  const workspace = useWorkspaces().data?.find((item) => item.slug === slug);
  // Says whose settings these are, because several places have a page of the same name.
  const place = useOptionalProject()?.name ?? workspace?.name;
  return (
    <>
      <TopBar
        title={title}
        inProject={false}
        crumbs={[
          { id: "settings", node: t("common.nav.settings") },
          ...(place ? [{ id: "place", node: place }] : []),
        ]}
        actions={actions}
      />
      <Column>
        {description && <p className="max-w-prose text-muted-foreground">{description}</p>}
        {children}
      </Column>
    </>
  );
}
