import { Link } from "@tanstack/react-router";
import { Fragment, type ReactNode } from "react";
import type { Workspace } from "@/api/types";
import { useWorkspaces } from "@/api/workspaces";
import { Line, Waiting } from "@/components/skeletons";
import { t } from "@/i18n";

function AgentsLink({ slug, children }: { slug: string; children: ReactNode }) {
  return (
    <Link
      to="/settings/w/$slug/agents"
      params={{ slug }}
      className="rounded-sm underline underline-offset-2 outline-none focus-visible:ring-2 focus-visible:ring-ring"
    >
      {children}
    </Link>
  );
}

/** Leads to the agents from where people look for them and their keys. */
export function AgentsHint({ workspace }: { workspace?: Workspace }) {
  const { data: workspaces = [], isPending } = useWorkspaces();
  if (workspace) {
    return (
      <>
        {t("settings.agents.where")}{" "}
        <AgentsLink slug={workspace.slug}>{t("settings.agents.open")}</AgentsLink>
      </>
    );
  }
  if (isPending) {
    return (
      <Waiting>
        <Line width="60%" />
      </Waiting>
    );
  }
  if (workspaces.length === 0) return null;
  return (
    <>
      {t("settings.agents.whereIn")}{" "}
      {workspaces.map((item, index) => (
        <Fragment key={item.id}>
          {index > 0 && ", "}
          <AgentsLink slug={item.slug}>{item.name}</AgentsLink>
        </Fragment>
      ))}
    </>
  );
}
