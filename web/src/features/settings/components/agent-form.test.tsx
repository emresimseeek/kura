import { fireEvent, screen, waitFor } from "@testing-library/react";
import type { MemberUser } from "@/api/types";
import { WorkspaceContext } from "@/features/shell/scope";
import { makeUser, makeWorkspace } from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { renderWithClient } from "@/test/render";
import { CreateAgentForm, EditAgentForm, nextAgentName } from "./agent-form";
import { Modal } from "./form";

const made = makeUser({ id: "agent", kind: "agent", name: "Codex", program: "codex" });
const agent: MemberUser = { ...made, paused_at: null, programs: [], suggested_name: null };
const workspace = makeWorkspace({ id: "w" });
const at = (form: React.ReactNode) =>
  renderWithClient(
    <WorkspaceContext value={workspace}>
      <Modal open onOpenChange={() => {}} title="Agent">
        {form}
      </Modal>
    </WorkspaceContext>,
  );

it("counts names that are taken", () => {
  expect(nextAgentName("Codex", ["Ada"])).toBe("Codex");
  expect(nextAgentName("Codex", ["codex ", "Codex 2"])).toBe("Codex 3");
});

describe("CreateAgentForm", () => {
  it("needs no name for a program", async () => {
    const done = vi.fn();
    const calls = mockApi({ "POST /workspaces/w/agents": { user: agent } });
    at(<CreateAgentForm existingNames={["Codex"]} onDone={done} />);
    expect(screen.queryByRole("textbox")).toBeNull();
    fireEvent.click(screen.getByRole("radio", { name: "Codex" }));
    fireEvent.click(screen.getByRole("button", { name: "Create agent" }));
    await waitFor(() => expect(done).toHaveBeenCalled());
    expect(calls).toMatchObject([{ body: { name: "Codex 2", program: "codex" } }]);
  });

  it("asks for a name last, for any other one", async () => {
    const done = vi.fn();
    const calls = mockApi({ "POST /workspaces/w/agents": { user: agent } });
    at(<CreateAgentForm existingNames={[]} onDone={done} />);
    expect(screen.getAllByRole("radio").at(-1)).toHaveAccessibleName("Enter manually");
    fireEvent.click(screen.getByRole("radio", { name: "Enter manually" }));
    expect(screen.getByRole("button", { name: "Create agent" })).toBeDisabled();
    fireEvent.change(screen.getByRole("textbox"), { target: { value: "Ada" } });
    fireEvent.click(screen.getByRole("button", { name: "Create agent" }));
    await waitFor(() => expect(done).toHaveBeenCalled());
    expect(calls[0]?.body).toEqual({ name: "Ada" });
  });
});

it("EditAgentForm keeps the program when only the name changes", async () => {
  const done = vi.fn();
  const calls = mockApi({ "PATCH /agents/agent": agent });
  at(<EditAgentForm agent={agent} onDone={done} />);
  fireEvent.change(screen.getByRole("textbox"), { target: { value: "Reviewer" } });
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(done).toHaveBeenCalled());
  expect(calls).toMatchObject([{ body: { name: "Reviewer", program: "codex" } }]);
});
