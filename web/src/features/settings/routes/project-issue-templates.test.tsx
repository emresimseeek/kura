import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import {
  instance,
  makeAccount,
  makeIssueTemplate,
  makeProject,
  makeProjectDetail,
  makeWorkspace,
} from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { renderApp } from "@/test/render";

const small = makeIssueTemplate({ name: "Note" });
const large = makeIssueTemplate({ id: "t2", name: "Launch", sub_issues: ["One", "Two"] });

async function open(access: "manage" | "write" | "read", templates = [small, large]) {
  mockApi({
    "GET /instance": instance,
    "GET /me": makeAccount(),
    "GET /me/notifications": { unread: 0, items: [] },
    "GET /workspaces": [makeWorkspace()],
    "GET /workspaces/workspace-1/projects": [makeProject({ access })],
    "GET /projects/project-1": makeProjectDetail({ access }),
    "GET /projects/project-1/issue-templates": templates,
  });
  renderApp("/settings/w/acme/p/WEB/issue-templates");
  if (templates.length > 0) await screen.findByText("Launch");
}

async function menuOf(name: string) {
  await userEvent.click(screen.getByRole("button", { name: `Actions for ${name}` }));
  const items = (await screen.findAllByRole("menuitem")).map((item) => item.textContent);
  await userEvent.keyboard("{Escape}");
  return items;
}

it("lets a manager choose the default among those without sub-issues", async () => {
  await open("manage");
  expect(screen.getByText("2 sub-issues")).toBeInTheDocument();
  expect(await menuOf("Note")).toEqual(["Rename", "Copy link", "Make default", "Delete"]);
  expect(await menuOf("Launch")).toEqual(["Rename", "Copy link", "Delete"]);
});

it("offers the default to nobody else, and nothing to readers", async () => {
  await open("write");
  expect(await menuOf("Note")).toEqual(["Rename", "Copy link", "Delete"]);
});

it("shows readers only the list", async () => {
  await open("read");
  expect(screen.queryByRole("button", { name: /^Actions for/ })).not.toBeInTheDocument();
});

it("says in one line how to make the first one", async () => {
  await open("manage", []);
  expect(await screen.findByText(/^No templates yet\./)).toBeInTheDocument();
});
