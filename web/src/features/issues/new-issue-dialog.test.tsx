import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ComponentProps } from "react";
import type { Editor } from "@/components/editor";
import { clearDrafts } from "@/lib/drafts";
import {
  instance,
  makeAccount,
  makeDetail,
  makeIssueTemplate,
  makeProject,
  makeProjectDetail,
  makeWorkspace,
} from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { renderApp } from "@/test/render";
import { type NewIssueOptions, openNewIssue } from "./new-issue";

// A plain field is enough to see which text the form holds.
vi.mock("@/components/editor", async (original) => ({
  ...(await original<object>()),
  Editor: ({ value, onChange }: ComponentProps<typeof Editor>) => (
    <textarea
      aria-label="Text"
      value={value}
      onChange={(event) => onChange?.(event.target.value)}
    />
  ),
}));

const bug = makeIssueTemplate({ priority: "high", sub_issues: ["Reproduce it", "Repair it"] });
const note = makeIssueTemplate({ id: "t2", name: "Note", title: "", description: "Notes:" });

const created = { ...makeDetail({ key: "WEB-9" }), sub_issues: [], left_out: [] };

function answer(templates = [bug, note], more: Parameters<typeof mockApi>[0] = {}) {
  const calls = mockApi({
    "GET /instance": instance,
    "GET /me": makeAccount(),
    "GET /me/notifications": { unread: 0, items: [] },
    "GET /workspaces": [makeWorkspace()],
    "GET /workspaces/workspace-1/projects": [makeProject()],
    "GET /workspaces/workspace-1/people": [],
    "GET /workspaces/workspace-1/members": [],
    "GET /workspaces/workspace-1/labels": [],
    "GET /workspaces/workspace-1/issues": { items: [], total: 0 },
    "GET /projects/project-1": makeProjectDetail(),
    "GET /projects/project-1/standards": [],
    "GET /projects/project-1/issue-templates": templates,
    "POST /projects/project-1/issues": created,
    ...more,
  });
  const sent = () =>
    calls
      .filter(({ method, path }) => method === "POST" && path === "/projects/project-1/issues")
      .map(({ body }) => body);
  return { calls, sent };
}

/** Opens the form over the inbox, as the key C does. */
async function open(options: NewIssueOptions = {}) {
  renderApp("/w/acme/inbox");
  await screen.findByRole("button", { name: /^Switch workspace/ });
  act(() => void openNewIssue(options));
  return form();
}

async function form() {
  const dialog = within(await screen.findByRole("dialog", { name: "New issue" }));
  const title = await dialog.findByRole("textbox", { name: "Title" });
  return { dialog, title, text: dialog.getByRole("textbox", { name: "Text" }) };
}

async function choose(name: string) {
  await userEvent.click(screen.getByRole("button", { name: /^Template: / }));
  await userEvent.click(await screen.findByRole("option", { name: new RegExp(`^${name}`) }));
}

beforeEach(() => clearDrafts());

describe("a template in the form of a new issue", () => {
  it("fills it, names the sub-issues and is sent with everything that is shown", async () => {
    const { sent } = answer();
    const { dialog, title, text } = await open();
    expect(title).toHaveValue("");
    await choose("Bug report");
    expect(title).toHaveValue("Something is broken");
    expect(text).toHaveValue("What happened, and where?");
    expect(dialog.getByRole("button", { name: "Priority: High" })).toBeInTheDocument();
    const more = dialog.getByRole("button", { name: "Also creates 2 sub-issues" });
    expect(dialog.queryByText("Repair it")).not.toBeVisible();
    await userEvent.click(more);
    expect(dialog.getByText("Repair it")).toBeVisible();

    await userEvent.clear(text);
    await userEvent.click(dialog.getByRole("button", { name: "Create issue" }));
    await waitFor(() => expect(sent()).toHaveLength(1));
    // What was emptied by hand is sent as empty, or the template would fill it again.
    expect(sent()[0]).toMatchObject({
      template: "template-1",
      title: "Something is broken",
      description: "",
      priority: "high",
      assignee_id: "",
      label_ids: [],
      estimate: 0,
    });
  });

  it("never replaces what was typed without asking", async () => {
    answer();
    const { dialog, title, text } = await open();
    await userEvent.type(title, "Mine");
    await userEvent.type(text, "My words");
    await choose("Bug report");
    expect(title).toHaveValue("Mine");
    expect(text).toHaveValue("My words");
    expect(dialog.getByText("Use the text of the template?")).toBeInTheDocument();
    await userEvent.click(dialog.getByRole("button", { name: "Use it" }));
    expect(text).toHaveValue("What happened, and where?");
    await userEvent.click(dialog.getByRole("button", { name: "Undo" }));
    expect(text).toHaveValue("My words");
    await choose("No template");
    expect(title).toHaveValue("Mine");
    expect(dialog.getByRole("button", { name: "Priority: No priority" })).toBeInTheDocument();
  });

  it("starts with the default one, and leaves no draft behind", async () => {
    answer([bug, { ...note, is_default: true }]);
    const { dialog, text } = await open();
    expect(text).toHaveValue("Notes:");
    expect(dialog.getByRole("button", { name: "Template: Note" })).toBeInTheDocument();
    expect(Object.keys(localStorage).filter((name) => name.includes("new-issue."))).toEqual([]);
  });

  it("does not start with the default one over a given text", async () => {
    answer([{ ...note, is_default: true }]);
    const { dialog, text } = await open({ title: "From a page" });
    expect(text).toHaveValue("");
    expect(dialog.getByRole("button", { name: "Template: No template" })).toBeInTheDocument();
  });

  it("names what it could not bring along, and is not offered without any", async () => {
    answer([{ ...note, is_default: true, left_out: [{ field: "label", name: "old" }] }]);
    const { dialog } = await open();
    expect(dialog.getByText("Left out: label old")).toBeInTheDocument();
  });

  it("is not there in a project without templates", async () => {
    answer([]);
    const { dialog } = await open();
    expect(dialog.queryByRole("button", { name: /^Template/ })).not.toBeInTheDocument();
  });
});

describe("an address of a filled form", () => {
  it("opens it over the list of the project, and is gone from the address", async () => {
    const { sent } = answer();
    const { router } = renderApp("/new?project=web&title=Login+fails&priority=high&labels=bgu");
    const { dialog, title } = await form();
    expect(title).toHaveValue("Login fails");
    expect(dialog.getByRole("button", { name: "Priority: High" })).toBeInTheDocument();
    expect(dialog.getByText("Left out: label bgu")).toBeInTheDocument();
    await waitFor(() => expect(router.state.location.href).toBe("/w/acme/p/WEB/list"));
    expect(sent()).toEqual([]);
  });

  it("opens over the start page without a project, and leaves the draft alone", async () => {
    answer();
    const first = await open();
    await userEvent.type(first.title, "Waiting");
    await userEvent.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    act(() => window.dispatchEvent(new Event("pagehide")));

    const { router } = renderApp("/new?title=2026");
    await waitFor(() => expect(router.state.location.href).toBe("/w/acme"));
    const { title } = await form();
    expect(title).toHaveValue("2026");
    expect(JSON.stringify(localStorage)).toContain("Waiting");
  });

  it("names the project that is not there", async () => {
    answer();
    const { router } = renderApp("/new?project=NOPE&title=A");
    const { dialog } = await form();
    expect(dialog.getByText("Left out: project NOPE")).toBeInTheDocument();
    await waitFor(() => expect(router.state.location.href).toBe("/w/acme"));
  });
});
