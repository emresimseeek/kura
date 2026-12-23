import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import type { Member, MemberUser } from "@/api/types";
import { makeUser } from "@/test/fixtures";
import { mockApi, problem } from "@/test/mock-api";
import { renderWithClient } from "@/test/render";
import { MergeForm, NameOffer, RemoveAgentDialog, removalOf } from "./agent-names";
import { Modal } from "./form";

const user = (id: string, name: string, values: Partial<MemberUser> = {}): MemberUser => ({
  ...makeUser({ id, kind: "agent", name, owner_id: "user-1" }),
  paused_at: null,
  programs: [],
  suggested_name: null,
  ...values,
});
const agent = user("agent", "Agent", { programs: ["Quill"], suggested_name: "Quill" });
const scribe = user("scribe", "Scribe", { program_of: "agent" });
const plume = user("plume", "Plume", { program_of: "agent" });
const stranger = user("other", "Build bot");
const members = [agent, scribe, plume, stranger].map(
  (item): Member => ({
    user: item,
    role: "member",
    limited: false,
    project_ids: [],
    joined_at: 1,
  }),
);

describe("NameOffer", () => {
  it("asks nothing when there is nothing to offer", () => {
    renderWithClient(<NameOffer workspaceId="w" agent={stranger} alone />);
    expect(screen.queryByRole("button")).toBeNull();
  });

  it.each([
    ["Rename", { name: "Quill" }],
    ["Keep the name", { keep_name: true }],
  ])("%s answers the question", async (label, body) => {
    const calls = mockApi({ "PATCH /agents/agent": agent });
    renderWithClient(<NameOffer workspaceId="w" agent={agent} alone />);
    expect(screen.getByText("Only Quill uses this agent. Name it Quill?")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: label }));
    await waitFor(() => expect(calls).toMatchObject([{ body }]));
  });

  it("does not say that a program is alone when others came", () => {
    renderWithClient(<NameOffer workspaceId="w" agent={agent} alone={false} />);
    expect(screen.getByText("Quill works as this agent. Name it Quill?")).toBeInTheDocument();
  });
});

describe("MergeForm", () => {
  it("merges into the agent at first, and stays with its error", async () => {
    const done = vi.fn();
    const calls = mockApi({
      "POST /workspaces/w/members/scribe/merge": problem(422, "invalid", "Not possible"),
    });
    renderWithClient(
      <Modal open onOpenChange={() => {}} title="Merge Scribe">
        <MergeForm workspaceId="w" name={scribe} members={members} onDone={done} />
      </Modal>,
    );
    expect(
      screen.getByText("Scribe will work as Agent from now on. Old entries keep their name."),
    ).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Merge names" }));
    expect(await screen.findByRole("alert")).toBeInTheDocument();
    expect(calls).toMatchObject([{ body: { into: "agent" } }]);
    expect(done).not.toHaveBeenCalled();
  });
});

describe("RemoveAgentDialog", () => {
  const ask = (item: MemberUser) => {
    renderWithClient(
      <RemoveAgentDialog workspaceId="w" removal={removalOf(item, members)} onClose={() => {}} />,
    );
    return within(screen.getByRole("alertdialog", { name: `Remove ${item.name}?` }));
  };

  it("names all that go with an agent", () => {
    expect(ask(agent).getByText("This also removes Scribe and Plume.")).toBeInTheDocument();
  });

  it("says as whom a program goes on without its name", () => {
    const dialog = ask(scribe);
    expect(dialog.getByText(/The program then works as Agent/)).toBeInTheDocument();
    expect(dialog.queryByText(/keys stop working/)).toBeNull();
  });
});
