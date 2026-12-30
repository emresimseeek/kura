import { useLocation, useParams } from "@tanstack/react-router";
import { type ReactNode, use } from "react";
import type { HowToTopic } from "@/components/how-to";
import { Column, ScrollArea } from "@/components/layout";
import { useKnownProject, useKnownWorkspace } from "@/features/shell/scope";
import { LoadingContext, TopBar } from "@/features/shell/top-bar";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";

interface SettingsPageProps {
  title: string;
  description?: ReactNode;
  /** The main button of the page. It stands in the top bar, as on every screen. */
  actions?: ReactNode;
  /** Optional short guide opened from the top bar's "How it works" link. */
  howTo?: HowToTopic;
  /**
   * For a page that is mostly one long table, which scrolls by itself below its head. Give what holds
   * it min-h-0. Where the area is too low for that, the whole page scrolls instead. "beside" is for a
   * table with more above it, and also lets the whole page scroll where it is narrow.
   */
  fill?: boolean | "beside";
  /** What lies between the settings and this page, usually links. */
  crumbs?: { id: string; node: ReactNode }[];
  /** Narrow, the last crumb takes the place of the title, which the content starts with. */
  back?: boolean;
  /** Renders children directly inside main, for screens that manage their own ScrollArea or SplitPage. */
  raw?: boolean;
  /** For a page below another one whose name is not known yet. */
  unplaced?: boolean;
  children: ReactNode;
}

/** One settings page. Its fields, rows and lines all end at the edges of one column, which scrolls. */
export function SettingsPage({
  title,
  description,
  actions,
  howTo,
  fill,
  crumbs = [],
  back = false,
  raw = false,
  unplaced,
  children,
}: SettingsPageProps) {
  const { slug, projectKey } = useParams({ strict: false });
  const loading = use(LoadingContext);
  const workspace = useKnownWorkspace();
  const project = useKnownProject();
  // Says whose settings these are, because several places have a page of the same name.
  const { pathname } = useLocation();
  const place =
    (projectKey ? project : workspace)?.name ??
    (pathname.startsWith("/settings/admin") ? t("settings.group.admin") : undefined);
  return (
    <>
      <TopBar
        title={title}
        inProject={false}
        back={back}
        unplaced={unplaced || (loading && slug !== undefined && !place)}
        crumbs={[
          { id: "settings", node: t("common.nav.settings") },
          ...(place ? [{ id: "place", node: place }] : []),
          ...crumbs,
        ]}
        howTo={howTo}
        actions={actions}
      />
      {raw ? (
        children
      ) : (
        <ScrollArea>
          <Column
            className={cn(
              fill === true && "flex flex-col [@container(min-height:24rem)]:h-[100cqh]",
              fill === "beside" &&
                "flex flex-col [@container(min-height:32rem)_and_(min-width:36rem)]:h-[100cqh]",
            )}
          >
            {description && (
              <div className="shrink-0 text-muted-foreground empty:hidden">{description}</div>
            )}
            {children}
          </Column>
        </ScrollArea>
      )}
    </>
  );
}
