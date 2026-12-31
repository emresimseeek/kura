import { useState } from "react";
import { useAcceptProposal, useRefuseProposal, useRunners } from "@/api/runners";
import type { AgentProposal } from "@/api/types";
import { Choice } from "@/components/choice";
import { FormError } from "@/components/error-state";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { Form, Modal } from "@/features/settings/components/form";
import { t } from "@/i18n";
import { formatEffortLabel } from "./run-steps";
import { ProgramTile, programDisplayName } from "./status";

function proposalRepairSummary(proposal: AgentProposal): string {
  return [
    proposal.repair_model,
    proposal.repair_effort ? formatEffortLabel(proposal.repair_effort) : "",
  ]
    .filter(Boolean)
    .join(" · ");
}

interface ProposalCardProps {
  projectId: string;
  proposal: AgentProposal;
  canManage: boolean;
  className?: string;
}

/** Single calm card shown inside Talk when the top agent proposes a new team agent. */
export function ProposalCard({ projectId, proposal, canManage, className }: ProposalCardProps) {
  const refuse = useRefuseProposal(projectId);
  const [acceptOpen, setAcceptOpen] = useState(false);
  const repairSummary = proposalRepairSummary(proposal);

  return (
    <div className={className} data-proposal-id={proposal.id}>
      <div className="rounded-[14px] border bg-background p-4">
        <div className="flex items-start gap-3">
          <ProgramTile program={proposal.program} size={32} />
          <div className="min-w-0 flex-1">
            <p className="font-medium text-sm">
              {t("agents.proposal.title", { role: proposal.role })}
            </p>
            <p className="mt-0.5 text-muted-foreground text-xs">
              {[programDisplayName(proposal.program), proposal.model, proposal.effort]
                .filter(Boolean)
                .join(" · ")}
            </p>
            {repairSummary && (
              <p className="mt-0.5 text-muted-foreground text-xs">
                {t("agents.proposal.repair", { choice: repairSummary })}
              </p>
            )}
            {proposal.reason && <p className="mt-2 text-sm leading-5">{proposal.reason}</p>}
          </div>
        </div>
        {canManage && (
          <div className="mt-3 flex flex-wrap items-center gap-2 pl-11">
            <Button size="sm" onClick={() => setAcceptOpen(true)}>
              {t("agents.proposal.accept")}
            </Button>
            <Button
              variant="outline"
              size="sm"
              pending={refuse.isPending}
              onClick={() => refuse.mutate(proposal.id)}
            >
              {t("agents.proposal.refuse")}
            </Button>
          </div>
        )}
        {Boolean(refuse.error) && (
          <div className="mt-2 pl-11">
            <FormError error={refuse.error} />
          </div>
        )}
      </div>
      {acceptOpen && (
        <AcceptProposalDialog
          projectId={projectId}
          proposal={proposal}
          onClose={() => setAcceptOpen(false)}
        />
      )}
    </div>
  );
}

function AcceptProposalDialog({
  projectId,
  proposal,
  onClose,
}: {
  projectId: string;
  proposal: AgentProposal;
  onClose: () => void;
}) {
  const runners = useRunners();
  const accept = useAcceptProposal(projectId);
  const [name, setName] = useState(proposal.role);
  const [runnerId, setRunnerId] = useState<string>("");
  const [worksFor, setWorksFor] = useState<"owner" | "managers" | "members">("managers");

  const list = runners.data ?? [];
  const chosenRunner = runnerId || list[0]?.id || "";
  const repairSummary = proposalRepairSummary(proposal);

  return (
    <Modal
      open
      onOpenChange={(open) => !open && onClose()}
      title={t("agents.proposal.acceptTitle", { role: proposal.role })}
    >
      <Form
        submitLabel={t("agents.proposal.accept")}
        pending={accept.isPending}
        error={accept.error}
        disabled={!chosenRunner || !name.trim()}
        onSubmit={async () => {
          await accept.mutateAsync({
            proposalId: proposal.id,
            input: {
              runner_id: chosenRunner,
              name: name.trim(),
              works_for: worksFor,
              enabled: true,
            },
          });
          onClose();
        }}
      >
        {repairSummary && (
          <p className="text-muted-foreground text-sm">
            {t("agents.proposal.repair", { choice: repairSummary })}
          </p>
        )}
        <TextField
          label={t("agents.proposal.name")}
          value={name}
          onChange={(event) => setName(event.target.value)}
        />
        {list.length > 0 ? (
          <div className="grid gap-1.5">
            <span className="font-medium text-sm">{t("agents.proposal.runner")}</span>
            <Choice
              label={t("agents.proposal.runner")}
              className="w-full"
              value={chosenRunner}
              options={list.map((runner) => ({ value: runner.id, label: runner.name }))}
              onChange={setRunnerId}
            />
          </div>
        ) : (
          <p className="text-muted-foreground text-sm">{t("agents.proposal.noRunner")}</p>
        )}
        <div className="grid gap-1.5">
          <span className="font-medium text-sm">{t("agents.proposal.worksFor")}</span>
          <Choice
            label={t("agents.proposal.worksFor")}
            className="w-full"
            value={worksFor}
            options={[
              { value: "owner", label: t("agents.settings.worksFor.owner") },
              { value: "managers", label: t("agents.settings.worksFor.managers") },
              { value: "members", label: t("agents.settings.worksFor.members") },
            ]}
            onChange={setWorksFor}
          />
        </div>
      </Form>
    </Modal>
  );
}
