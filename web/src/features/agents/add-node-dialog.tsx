import { useState } from "react";
import { useCreateTeamNode } from "@/api/runners";
import type { Member, TeamNode } from "@/api/types";
import { Choice } from "@/components/choice";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { TextField } from "@/components/text-field";
import { Form, Modal } from "@/features/settings/components/form";
import { t } from "@/i18n";
import { personName } from "@/lib/person";

interface AddTeamNodeDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  projectId: string;
  accountId: string;
  members: readonly Member[];
  nodes: readonly TeamNode[];
  onAdded?: (node: TeamNode) => void;
}

export function AddTeamNodeDialog({
  open,
  onOpenChange,
  projectId,
  accountId,
  members,
  nodes,
  onAdded,
}: AddTeamNodeDialogProps) {
  const create = useCreateTeamNode(projectId);
  const existingAgentIds = new Set(nodes.map((node) => node.agent_id));
  const availableAgents = members
    .map((m) => m.user)
    .filter(
      (u) =>
        u.kind === "agent" &&
        u.agent_type === "runner" &&
        !u.program_of &&
        u.owner_id === accountId &&
        !existingAgentIds.has(u.id),
    );
  const root = nodes.find((node) => node.parent_id === null);

  const [agentId, setAgentId] = useState(availableAgents[0]?.id ?? "");
  const [role, setRole] = useState(availableAgents[0]?.name ?? "");
  const [purpose, setPurpose] = useState("");
  const [duty, setDuty] = useState<"auto" | "divides" | "works">("auto");
  const [parentId, setParentId] = useState(root?.id ?? "__root__");

  const chosenAgentId = availableAgents.some((a) => a.id === agentId)
    ? agentId
    : (availableAgents[0]?.id ?? "");
  const resolvedParent = root && parentId === "__root__" ? root.id : parentId;

  return (
    <Modal open={open} onOpenChange={onOpenChange} title={t("agents.team.addTitle")}>
      <Form
        submitLabel={t("agents.team.add")}
        pending={create.isPending}
        error={create.error}
        disabled={!chosenAgentId || !role.trim()}
        onSubmit={async () => {
          const node = await create.mutateAsync({
            agent_id: chosenAgentId,
            role: role.trim(),
            purpose: purpose.trim(),
            duty,
            parent_id: resolvedParent === "__root__" ? null : resolvedParent,
            position: nodes.filter((n) => (n.parent_id ?? "__root__") === resolvedParent).length,
          });
          onOpenChange(false);
          onAdded?.(node);
        }}
      >
        <div className="grid gap-1.5">
          <span className="font-medium text-sm">{t("agents.team.agent")}</span>
          <Choice
            label={t("agents.team.agent")}
            className="w-full"
            value={chosenAgentId}
            options={availableAgents.map((agent) => ({
              value: agent.id,
              label: personName(agent),
            }))}
            onChange={(nextId) => {
              setAgentId(nextId);
              const found = availableAgents.find((a) => a.id === nextId);
              if (found && !role.trim()) setRole(found.name);
            }}
          />
        </div>
        <TextField
          label={t("agents.team.role")}
          placeholder={t("agents.team.rolePlaceholder")}
          value={role}
          onChange={(event) => setRole(event.target.value)}
        />
        <TextField
          label={t("agents.team.purpose")}
          placeholder={t("agents.team.purposePlaceholder")}
          maxLength={200}
          value={purpose}
          onChange={(event) => setPurpose(event.target.value)}
        />
        <div className="grid gap-1.5">
          <span className="font-medium text-sm">{t("agents.team.duty")}</span>
          <Choice
            label={t("agents.team.duty")}
            className="w-full"
            value={duty}
            options={[
              { value: "auto", label: t("agents.team.duty.auto") },
              { value: "divides", label: t("agents.team.duty.divides") },
              { value: "works", label: t("agents.team.duty.works") },
            ]}
            onChange={setDuty}
          />
        </div>
        <div className="grid gap-1.5">
          <span className="font-medium text-sm">{t("agents.team.parent")}</span>
          <Choice
            label={t("agents.team.parent")}
            className="w-full"
            value={resolvedParent}
            options={[
              ...(!root ? [{ value: "__root__", label: t("agents.team.root") }] : []),
              ...nodes.map((node) => ({ value: node.id, label: node.role })),
            ]}
            onChange={setParentId}
          />
        </div>
      </Form>
    </Modal>
  );
}

export function RemoveTeamNodeDialog({
  node,
  onClose,
  onConfirm,
}: {
  node: TeamNode | null;
  onClose: () => void;
  onConfirm: (nodeId: string) => Promise<unknown>;
}) {
  return (
    <ConfirmDialog
      open={node !== null}
      onOpenChange={(open) => !open && onClose()}
      title={t("agents.team.removeTitle", { role: node?.role ?? "" })}
      description={t("agents.team.removeDescription")}
      confirmLabel={t("agents.team.remove")}
      onConfirm={() => onConfirm(node?.id ?? "")}
    />
  );
}
