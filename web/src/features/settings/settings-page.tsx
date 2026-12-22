import { useLocation, useParams } from "@tanstack/react-router";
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
  /** For tables with more columns than fit beside each other in the usual width. */
  wide?: boolean;
  children: ReactNode;
}

/** One settings page. Its fields, rows and lines all end at the edges of one column. */
export function SettingsPage({ title, description, actions, wide, children }: SettingsPageProps) {
  const { slug } = useParams({ strict: false });
  const workspace = useWorkspaces().data?.find((item) => item.slug === slug);
  // Says whose settings these are, because several places have a page of the same name.
  const { pathname } = useLocation();
  const place =
    useOptionalProject()?.name ??
    workspace?.name ??
    (pathname.startsWith("/settings/admin") ? t("settings.group.admin") : undefined);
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
      <Column className={wide ? "max-w-[calc(54rem+2*var(--gutter))]" : undefined}>
        {description && (
          <p className="max-w-prose text-muted-foreground empty:hidden">{description}</p>
        )}
        {children}
      </Column>
    </>
  );
}
