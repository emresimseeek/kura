import { Link } from "@tanstack/react-router";
import { KeyRound } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { t } from "@/i18n";
import { personName } from "@/lib/person";

/** Leads to the keys of an agent, for the person it belongs to. */
export function AgentKeysLink({
  agent,
}: {
  agent: { id: string; kind?: string | null; name: string; owner_name?: string | null };
}) {
  const label = t("settings.agents.keysOf", { name: personName(agent) });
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
