import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { AgentProposal, Runner } from "@/api/types";
import { setLocale, t } from "@/i18n";
import { renderWithClient } from "@/test/render";
import { ProposalCard } from "./proposal-card";

const runner = {
  id: "run-1",
  name: "Box 1",
} as Runner;

vi.mock("@/api/runners", () => ({
  useAcceptProposal: () => ({ mutateAsync: vi.fn(), isPending: false, error: null }),
  useRefuseProposal: () => ({ mutate: vi.fn(), isPending: false, error: null }),
  useRunners: () => ({ data: [runner], isLoading: false }),
}));

function makeProposal(overrides: Partial<AgentProposal> = {}): AgentProposal {
  return {
    id: "prop-1",
    project_id: "p-1",
    proposed_by: "a-lead",
    role: "Helper",
    program: "codex",
    model: "gpt-5",
    effort: "xhigh",
    fallback_program: "",
    fallback_model: "",
    fallback_effort: "",
    fallback_signed_out: false,
    repair_model: "",
    repair_effort: "",
    instructions: "",
    reason: "Handles smaller fixes",
    state: "open",
    decided_by: null,
    decided_at: null,
    node_id: null,
    agent_id: null,
    created_at: 1,
    ...overrides,
  };
}

describe("ProposalCard", () => {
  beforeEach(() => {
    setLocale("en");
  });

  it("shows repair_model and repair_effort on the card and in the accept dialog", async () => {
    const user = userEvent.setup();
    renderWithClient(
      <ProposalCard
        projectId="p-1"
        proposal={makeProposal({ repair_model: "gpt-5-mini", repair_effort: "low" })}
        canManage
      />,
    );

    const expected = t("agents.proposal.repair", { choice: "gpt-5-mini · Low" });
    expect(screen.getByText(expected)).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: t("agents.proposal.accept") }));
    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent(expected);
  });

  it("hides the repair line when repair fields are empty", async () => {
    const user = userEvent.setup();
    renderWithClient(<ProposalCard projectId="p-1" proposal={makeProposal()} canManage />);

    expect(screen.queryByText(/For conflicts\/CI:/)).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: t("agents.proposal.accept") }));
    const dialog = await screen.findByRole("dialog");
    expect(dialog).not.toHaveTextContent(/For conflicts\/CI:/);
  });
});
