import { fireEvent, screen } from "@testing-library/react";
import { type ComponentType, useState } from "react";
import type { Member, MemberUser } from "@/api/types";
import { makeUser, makeWorkspace } from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { renderWithClient } from "@/test/render";
import { PauseDialog, ResumeDialog } from "./agent-pause";

const agent: MemberUser = {
  ...makeUser({ id: "agent-1", kind: "agent", name: "Scribe" }),
  paused_at: null,
  programs: [],
  suggested_name: null,
};

type Dialog = ComponentType<{
  agent: MemberUser | null;
  members: Member[];
  onClose: () => void;
}>;

function Shown({ Dialog }: { Dialog: Dialog }) {
  const [chosen, setChosen] = useState<MemberUser | null>(agent);
  return <Dialog agent={chosen} members={[]} onClose={() => setChosen(null)} />;
}

it("counts and names the programs of the agent too", async () => {
  const name: MemberUser = { ...agent, id: "name-1", name: "Quill", program_of: agent.id };
  const member = { role: "member", limited: false, joined_at: 1 } as const;
  const members = [agent, name].map((user) => ({ ...member, project_ids: [], user }));
  const calls = mockApi({
    "GET /workspaces": [makeWorkspace()],
    "GET /workspaces/workspace-1/issues": { items: [], total: 3 },
  });
  renderWithClient(<PauseDialog agent={agent} members={members} onClose={() => {}} />);
  expect(await screen.findByText("This stops its work on 3 issues.")).toBeInTheDocument();
  expect(screen.getByText("This also stops Quill.")).toBeInTheDocument();
  expect(calls.at(-1)?.query.assignee_id).toBe("agent-1,name-1");
});

beforeEach(() => {
  // As in a browser the dialog has one animation to come and another one to go.
  const real = window.getComputedStyle.bind(window);
  vi.spyOn(window, "getComputedStyle").mockImplementation((element, pseudo) => {
    const style = real(element, pseudo);
    const get = () => element.getAttribute("data-state") ?? "none";
    return Object.defineProperty(style, "animationName", { get, configurable: true });
  });
});
afterEach(() => void vi.restoreAllMocks());

it.each([
  ["Stop all work of Scribe?", PauseDialog, 2, "This stops its work on 2 issues."],
  ["Stop all work of Scribe?", PauseDialog, 0, "It has no issue to work on at the moment."],
  ["Let Scribe work again?", ResumeDialog, 2, "Also start its 2 stopped issues again"],
  ["Let Scribe work again?", ResumeDialog, 0, "It has no stopped issue."],
])(
  "%s holds a place for the number of issues and keeps its words while it closes",
  async (title, Dialog, total, line) => {
    // The number arrives when the test says so.
    let arrive = () => {};
    const list = new Promise((resolve) => {
      arrive = () => resolve({ items: [], total });
    });
    mockApi({
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/issues": () => list,
    });
    renderWithClient(<Shown Dialog={Dialog} />);
    expect(await screen.findByRole("status", { name: "Loading" })).toBeInTheDocument();
    arrive();
    expect(await screen.findByText(line)).toBeInTheDocument();
    expect(screen.queryByRole("status", { name: "Loading" })).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    const dialog = screen.getByRole("alertdialog", { name: title });
    expect(dialog).toHaveAttribute("data-state", "closed");
    expect(dialog).toHaveTextContent(line);
  },
);
