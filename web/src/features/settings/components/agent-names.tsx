import { Merge, Pencil, Trash2 } from "lucide-react";
import { useState } from "react";
import { useMergeName } from "@/api/agents";
import { namesOf, useKeepAgentName, useRemoveMember, useRenameAgent } from "@/api/members";
import type { Member, MemberUser } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Actions } from "@/components/layout";
import { RowMenu } from "@/components/row-menu";
import { Button } from "@/components/ui/button";
import { DropdownMenuItem, DropdownMenuSeparator } from "@/components/ui/dropdown-menu";
import { UserAvatar } from "@/components/user-avatar";
import { useKept } from "@/hooks/use-kept";
import { t } from "@/i18n";
import { listText } from "@/lib/format";
import { personName } from "@/lib/person";
import { cn } from "@/lib/utils";
import { Form, SelectField } from "./form";
import { RowText, rowClass } from "./layout";

/** Below the agent, where its own name begins: 20 px of picture and 8 of gap. */
const under = "pl-7";

/** The programs that work with an account, without one that it is named after. */
export const otherPrograms = (user: MemberUser) =>
  user.programs.filter((program) => program !== user.name).join(", ");

/** Asks once whether an agent that is only called "Agent" gets the name of its first program. */
export function NameOffer({
  workspaceId,
  agent,
  alone,
}: {
  workspaceId: string;
  agent: MemberUser;
  /** No other program works with this agent. */
  alone: boolean;
}) {
  const rename = useRenameAgent(workspaceId);
  const keep = useKeepAgentName(workspaceId);
  const program = agent.suggested_name;
  if (!program) return null;
  const pending = rename.isPending || keep.isPending;
  return (
    <div className={cn(rowClass, under, "flex-wrap justify-between gap-y-1")}>
      <p className="text-muted-foreground">
        {t(alone ? "settings.agents.offerOnly" : "settings.agents.offerFirst", { program })}
      </p>
      <Actions>
        <Button
          variant="ghost"
          size="sm"
          className="text-muted-foreground"
          pending={keep.isPending}
          disabled={pending}
          onClick={() => keep.mutate(agent.id)}
        >
          {t("settings.agents.offerKeep")}
        </Button>
        <Button
          variant="outline"
          size="sm"
          pending={rename.isPending}
          disabled={pending}
          onClick={() => rename.mutate({ id: agent.id, name: program })}
        >
          {t("settings.rename")}
        </Button>
      </Actions>
    </div>
  );
}

/** The names of the programs of an agent. Role, keys and projects are those of the agent. */
export function NameRows({
  agent,
  names,
  own,
  manage,
  onRename,
  onMerge,
  onRemove,
}: {
  agent: MemberUser;
  names: MemberUser[];
  /** The agent belongs to the signed-in person. */
  own: boolean;
  /** The signed-in person may remove it. */
  manage: boolean;
  onRename: (user: MemberUser) => void;
  onMerge: (user: MemberUser) => void;
  onRemove: (user: MemberUser) => void;
}) {
  if (names.length === 0) return null;
  return (
    <ul aria-label={t("settings.agents.programsOf", { name: agent.name })}>
      {names.map((user) => (
        <li key={user.id} className={cn(rowClass, under)}>
          <UserAvatar user={user} size="sm" decorative />
          <RowText title={user.name} meta={otherPrograms(user)} />
          {manage && (
            <Actions className="text-muted-foreground">
              <RowMenu label={t("common.actionsFor", { name: user.name })}>
                {own && (
                  <>
                    <DropdownMenuItem onSelect={() => onRename(user)}>
                      <Pencil aria-hidden="true" />
                      {t("settings.rename")}
                    </DropdownMenuItem>
                    <DropdownMenuItem onSelect={() => onMerge(user)}>
                      <Merge aria-hidden="true" />
                      {t("settings.agents.merge")}
                    </DropdownMenuItem>
                    <DropdownMenuSeparator />
                  </>
                )}
                <DropdownMenuItem variant="destructive" onSelect={() => onRemove(user)}>
                  <Trash2 aria-hidden="true" />
                  {t("settings.remove")}
                </DropdownMenuItem>
              </RowMenu>
            </Actions>
          )}
        </li>
      ))}
    </ul>
  );
}

/** Lets a program go on as its agent or under another of its names. */
export function MergeForm({
  workspaceId,
  name,
  members,
  onDone,
}: {
  workspaceId: string;
  name: MemberUser;
  members: Member[];
  onDone: () => void;
}) {
  const merge = useMergeName(workspaceId);
  const agent = members.find((member) => member.user.id === name.program_of)?.user;
  const others = [
    ...(agent ? [agent] : []),
    ...namesOf(members, agent?.id).filter((user) => user.id !== name.id),
  ];
  const [into, setInto] = useState(others[0]?.id ?? "");
  const other = others.find((user) => user.id === into);
  return (
    <Form
      onSubmit={async () => {
        await merge.mutateAsync({ id: name.id, into });
        onDone();
      }}
      submitLabel={t("settings.agents.mergeNames")}
      pending={merge.isPending}
      error={merge.error}
      disabled={!other}
    >
      <SelectField
        label={t("settings.agents.mergeInto")}
        value={into}
        onChange={setInto}
        options={others.map((user) => ({ value: user.id, label: personName(user) }))}
        description={
          other &&
          t("settings.agents.mergeHint", { name: personName(name), other: personName(other) })
        }
      />
    </Form>
  );
}

/** What is about to be removed, as it was when somebody asked for it. */
export interface Removal {
  user: MemberUser;
  /** The agent, when the user is the name of one of its programs. */
  agent?: MemberUser;
  /** Those that go with it. */
  names: MemberUser[];
}

export const removalOf = (user: MemberUser, members: Member[]): Removal => ({
  user,
  agent: members.find((member) => member.user.id === user.program_of)?.user,
  names: namesOf(members, user.id),
});

const isClosed = (_: Removal | null, next: Removal | null) => next === null;

/** Asks before an agent with all its names, or one of these, leaves the workspace. */
export function RemoveAgentDialog({
  workspaceId,
  removal,
  onClose,
}: {
  workspaceId: string;
  /** The dialog is open while there is one. */
  removal: Removal | null;
  onClose: () => void;
}) {
  const remove = useRemoveMember(workspaceId);
  // While the dialog fades out it still says what it said.
  const shown = useKept(removal, isClosed);
  const names = shown?.names ?? [];
  return (
    <ConfirmDialog
      open={removal !== null}
      onOpenChange={onClose}
      title={t("settings.members.removeTitle", { name: shown ? personName(shown.user) : "" })}
      description={
        shown?.agent ? (
          t("settings.agents.removeNameHint", { agent: shown.agent.name })
        ) : (
          <div className="grid gap-2">
            {names.length > 0 && (
              <p>
                {t("settings.agents.removesNames", {
                  names: listText(names.map((user) => personName(user))),
                })}
              </p>
            )}
            <p>{t("settings.agents.removeHint")}</p>
          </div>
        )
      }
      confirmLabel={t("settings.remove")}
      onConfirm={() => remove.mutateAsync(shown?.user.id ?? "")}
    />
  );
}
