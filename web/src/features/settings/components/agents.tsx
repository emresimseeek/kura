import { useQueries } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { KeyRound } from "lucide-react";
import { Fragment, type ReactNode, useState } from "react";
import { useAccount } from "@/api/account";
import { membersQuery } from "@/api/members";
import type { Person, Workspace } from "@/api/types";
import { useWorkspaces } from "@/api/workspaces";
import { IconButton } from "@/components/icon-button";
import { Actions, Section } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { DialogBody } from "@/components/ui/dialog";
import { UserAvatar } from "@/components/user-avatar";
import { t } from "@/i18n";
import { ApiKeys } from "./api-keys";
import { Modal } from "./form";
import { Rows, RowText } from "./layout";

/** The keys of an agent, for the person it belongs to. */
export function AgentKeysDialog({
  agent,
  onClose,
}: {
  agent: { id: string; name: string } | null;
  onClose: () => void;
}) {
  return (
    <Modal
      open={agent !== null}
      onOpenChange={onClose}
      title={t("settings.agents.keysOf", { name: agent?.name ?? "" })}
      className="sm:max-w-lg"
    >
      <DialogBody>{agent && <ApiKeys userId={agent.id} />}</DialogBody>
    </Modal>
  );
}

/** Opens the keys of an agent. */
export function AgentKeysButton({
  agent,
  named,
  onOpen,
}: {
  agent: { name: string };
  /** Says in words what it is where there is room, for the page people come to for the keys. */
  named?: boolean;
  onOpen: () => void;
}) {
  if (named) {
    return (
      <Button
        variant="ghost"
        size="sm"
        aria-label={t("settings.agents.keysOf", { name: agent.name })}
        className="@max-xl:w-7 @max-xl:px-0"
        onClick={onOpen}
      >
        <KeyRound aria-hidden="true" className="size-4" />
        <span className="@max-xl:hidden">{t("settings.page.apiKeys")}</span>
      </Button>
    );
  }
  return (
    <IconButton label={t("settings.agents.keysOf", { name: agent.name })} onClick={onOpen}>
      <KeyRound aria-hidden="true" />
    </IconButton>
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

/** The agents of the signed-in person in all workspaces, beside the person's own keys. */
export function OwnAgents() {
  const account = useAccount();
  const workspaces = useWorkspaces().data ?? [];
  const members = useQueries({ queries: workspaces.map((item) => membersQuery(item.id)) });
  const [keysOf, setKeysOf] = useState<Person | null>(null);
  const agents = new Map<string, { user: Person; places: string[] }>();
  workspaces.forEach((workspace, index) => {
    for (const { user } of members[index]?.data ?? []) {
      if (user.kind !== "agent" || user.owner_id !== account.id) continue;
      const known = agents.get(user.id);
      if (known) known.places.push(workspace.name);
      else agents.set(user.id, { user, places: [workspace.name] });
    }
  });

  return (
    <Section title={t("settings.agents.own")} description={<AgentsHint />}>
      {agents.size > 0 && (
        <Rows items={[...agents.values()]} rowKey={({ user }) => user.id} empty={{ title: "" }}>
          {({ user, places }) => (
            <>
              <UserAvatar user={user} size="sm" decorative />
              <RowText title={user.name} meta={places.join(", ")} />
              <Actions className="text-muted-foreground">
                <AgentKeysButton agent={user} onOpen={() => setKeysOf(user)} />
              </Actions>
            </>
          )}
        </Rows>
      )}
      <AgentKeysDialog agent={keysOf} onClose={() => setKeysOf(null)} />
    </Section>
  );
}
