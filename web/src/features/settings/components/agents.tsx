import { Link } from "@tanstack/react-router";
import { KeyRound } from "lucide-react";
import { Fragment, type ReactNode } from "react";
import type { Workspace } from "@/api/types";
import { useWorkspaces } from "@/api/workspaces";
import { Button } from "@/components/ui/button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { t } from "@/i18n";

/** Leads to the keys of an agent, for the person it belongs to. */
export function AgentKeysLink({ agent }: { agent: { id: string; name: string } }) {
  const label = t("settings.agents.keysOf", { name: agent.name });
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button asChild variant="ghost" size="icon-sm">
          <Link to="/settings/api-keys" search={{ of: agent.id }} aria-label={label}>
            <KeyRound aria-hidden="true" />
          </Link>
        </Button>
      </TooltipTrigger>
      <TooltipContent>{label}</TooltipContent>
    </Tooltip>
  );
}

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
  const workspaces = useWorkspaces().data ?? [];
  if (workspace) {
    return (
      <>
        {t("settings.agents.where")}{" "}
        <AgentsLink slug={workspace.slug}>{t("settings.agents.open")}</AgentsLink>
      </>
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
