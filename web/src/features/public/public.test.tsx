import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { PublicPageTree, PublicWikiPage, Space } from "@/api/types";
import {
  instance,
  makeAccount,
  makeProject,
  makeProjectDetail,
  makeWorkspace,
} from "@/test/fixtures";
import { type ApiCall, mockApi } from "@/test/mock-api";
import { renderApp } from "@/test/render";

const time = Date.UTC(2026, 0, 15, 9);
const space = { id: "space-1", name: "Website" };

const node = (id: string, title: string, parent: string | null = null) => ({
  id,
  space_id: space.id,
  parent_id: parent,
  title,
  icon: "",
  kind: "markdown" as const,
  rank: id,
  updated_at: time,
});

const tree: PublicPageTree = {
  space,
  items: [node("page-1", "Guide"), node("page-2", "Setup", "page-1")],
};

const guide = (body: string): PublicWikiPage => ({
  ...node("page-1", "Guide"),
  space,
  body,
  author_name: "Mira Stone",
  files: [],
  markdown_url: "/api/v1/public/spaces/space-1/pages/page-1/markdown",
  html_url: "",
});

const signedIn = {
  "GET /instance": instance,
  "GET /me": makeAccount(),
  "GET /me/notifications": { unread: 0, items: [] },
  "GET /workspaces": [makeWorkspace()],
  "GET /workspaces/workspace-1/projects": [makeProject()],
  "GET /projects/project-1": makeProjectDetail(),
  "GET /workspaces/workspace-1/members": [],
};

/** Calls that a server would refuse to somebody without a session. */
const needSession = (calls: ApiCall[]) =>
  calls
    .map((call) => call.path)
    .filter((path) => path !== "/instance" && !path.startsWith("/public/"));

describe("a visitor", () => {
  it("reads a public wiki and is offered the sign-in where something is private", async () => {
    const calls = mockApi({
      "GET /instance": instance,
      "GET /public/spaces/space-1/pages": tree,
      "GET /public/spaces/space-1/pages/page-1": guide(
        "[The next step](/public/spaces/space-1/pages/page-2)\n\n[Sign in to view issue](/sign-in)",
      ),
    });
    renderApp("/public/spaces/space-1/pages/page-1");

    expect(await screen.findByRole("heading", { level: 1, name: "Guide" })).toBeInTheDocument();
    const pages = screen.getByRole("navigation", { name: "Pages" });
    expect(within(pages).getByRole("link", { name: "Setup" })).toHaveAttribute(
      "href",
      "/public/spaces/space-1/pages/page-2",
    );
    expect(screen.getByRole("link", { name: "The next step" })).toHaveAttribute(
      "href",
      "/public/spaces/space-1/pages/page-2",
    );
    // Signing in leads to this page as its readers see it, with the link in it.
    expect(screen.getByRole("link", { name: "Sign in to view issue" })).toHaveAttribute(
      "href",
      "/sign-in?redirect=%2Fp%2Fpage-1",
    );
    expect(screen.getByRole("link", { name: "Markdown" })).toHaveAttribute(
      "href",
      "/api/v1/public/spaces/space-1/pages/page-1/markdown",
    );
    expect(needSession(calls)).toEqual([]);
  });

  it("is offered the sign-in for a wiki that is not public", async () => {
    const calls = mockApi({ "GET /instance": instance });
    renderApp("/public/spaces/space-1/pages/page-1");

    expect(await screen.findByRole("heading", { name: "No public wiki here" })).toBeInTheDocument();
    expect(screen.getAllByRole("link", { name: "Sign in" })).not.toHaveLength(0);
    expect(needSession(calls)).toEqual([]);
  });

  it("reads the release notes", async () => {
    const markdown = "/api/v1/public/projects/project-1/releases/release-1/markdown";
    const calls = mockApi({
      "GET /instance": instance,
      "GET /public/projects/project-1/releases": {
        project: { id: "project-1", key: "WEB", name: "Website", icon: "" },
        items: [
          {
            id: "release-1",
            name: "v1.0.0",
            release_date: "2026-01-15",
            released_at: time,
            notes: "Faster search.\n\n[Sign in to view issue](/sign-in)",
            markdown_url: markdown,
          },
        ],
        total: 1,
      },
    });
    renderApp("/public/project-1/releases");

    expect(await screen.findByRole("heading", { level: 2, name: "v1.0.0" })).toBeInTheDocument();
    expect(screen.getByText("Faster search.")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "v1.0.0 as Markdown" })).toHaveAttribute(
      "href",
      markdown,
    );
    // Signing in, from the top or from what is private, leads back here.
    for (const name of ["Sign in", "Sign in to view issue"]) {
      const href = screen.getByRole("link", { name }).getAttribute("href") ?? "";
      const link = new URL(href, window.location.origin);
      expect(link.pathname).toBe("/sign-in");
      expect(link.searchParams.get("redirect")).toBe("/public/project-1/releases");
    }
    expect(needSession(calls)).toEqual([]);
  });
});

describe("the preview", () => {
  it("shows the visitor's screen with what the manager can open while the wiki is off", async () => {
    const calls = mockApi({
      ...signedIn,
      "GET /spaces/space-1/public-preview": tree,
      "GET /spaces/space-1/public-preview/pages/page-1": guide(
        "![diagram](/api/v1/public/spaces/space-1/files/file-1)\n\n[The next step](/public/spaces/space-1/pages/page-2)",
      ),
    });
    renderApp("/preview/wiki/space-1/pages/page-1");

    expect(await screen.findByRole("img", { name: "diagram" })).toHaveAttribute(
      "src",
      "/api/v1/files/file-1",
    );
    expect(screen.getByRole("link", { name: "The next step" })).toHaveAttribute(
      "href",
      "/preview/wiki/space-1/pages/page-2",
    );
    expect(
      screen.getByText("Preview: this is what somebody without an account gets."),
    ).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Markdown" })).not.toBeInTheDocument();
    expect(calls.filter((call) => call.path.startsWith("/public/"))).toEqual([]);
  });
});

describe("the switch", () => {
  const access = "/settings/w/acme/p/WEB/access";

  it("says how much becomes readable and asks before it switches on", async () => {
    const user = userEvent.setup();
    let wiki: Space = {
      id: "space-1",
      workspace_id: "workspace-1",
      project_id: "project-1",
      name: "Website",
      public_wiki: false,
    };
    const calls = mockApi({
      ...signedIn,
      "GET /workspaces/workspace-1/spaces": () => [wiki],
      "GET /spaces/space-1/pages": [],
      "GET /spaces/space-1/public-preview": {
        space,
        items: [node("page-1", "Guide"), { ...node("page-2", "Chart"), kind: "html" }],
      },
      "GET /projects/project-1/public-releases-preview": {
        project: { id: "project-1", key: "WEB", name: "Website", icon: "" },
        items: [],
        total: 0,
      },
      "PATCH /spaces/space-1": () => {
        wiki = { ...wiki, public_wiki: true };
        return wiki;
      },
    });
    renderApp(access);

    expect(
      await screen.findByText(
        "Switching this on makes 2 pages readable. 1 of them is an HTML page.",
      ),
    ).toBeInTheDocument();
    await user.click(screen.getByRole("switch", { name: /^Public wiki/ }));
    const question = await screen.findByRole("alertdialog", { name: "Make the wiki public?" });
    expect(question).toHaveTextContent("Hidden: drafts");
    expect(calls.filter((call) => call.method === "PATCH")).toEqual([]);

    await user.click(within(question).getByRole("button", { name: "Make public" }));
    expect(
      await screen.findByText("2 pages are readable now. 1 of them is an HTML page."),
    ).toBeInTheDocument();
    await waitFor(() =>
      expect(screen.getByRole("textbox", { name: "Public address" })).toHaveValue(
        `${window.location.origin}/public/spaces/space-1`,
      ),
    );
    expect(calls.find((call) => call.method === "PATCH")?.body).toEqual({ public_wiki: true });
  });

  it.each([
    ["asks first, naming them, while pages are public by themselves", 2],
    ["goes off at once while no page is public by itself", 0],
  ])("switched off %s", async (_, alone) => {
    const user = userEvent.setup();
    let wiki: Space = {
      id: "space-1",
      workspace_id: "workspace-1",
      project_id: "project-1",
      name: "Website",
      public_wiki: true,
    };
    const calls = mockApi({
      ...signedIn,
      "GET /workspaces/workspace-1/spaces": () => [wiki],
      "GET /spaces/space-1/pages": [
        { ...node("page-1", "Guide"), public_by_switch: alone > 0 },
        { ...node("page-2", "Setup"), public_by_switch: alone > 1 },
      ],
      "GET /spaces/space-1/public-preview": tree,
      "PATCH /spaces/space-1": () => {
        wiki = { ...wiki, public_wiki: false };
        return wiki;
      },
    });
    renderApp(access);

    await screen.findByText("2 pages are readable now.");
    const toggle = screen.getByRole("switch", { name: /^Public wiki/ });
    await waitFor(() => expect(toggle).toBeEnabled());
    const patches = () => calls.filter((call) => call.method === "PATCH");
    await user.click(toggle);
    if (alone > 0) {
      const question = await screen.findByRole("alertdialog", {
        name: "Switch the public wiki off?",
      });
      expect(question).toHaveTextContent("2 pages stay public by themselves.");
      expect(patches()).toEqual([]);
      await user.click(within(question).getByRole("button", { name: "Switch off" }));
      expect(
        await screen.findByText("2 pages are public by themselves.", { exact: false }),
      ).toBeInTheDocument();
    }
    await waitFor(() => expect(patches()).toHaveLength(1));
    if (alone === 0) {
      expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
      expect(screen.queryByText(/public by (itself|themselves)/)).not.toBeInTheDocument();
    }
  });

  it("is not there for who does not manage the project", async () => {
    const calls = mockApi({
      ...signedIn,
      "GET /projects/project-1": makeProjectDetail({ access: "write" }),
      "GET /workspaces/workspace-1/projects": [makeProject({ access: "write" })],
    });
    renderApp(access);

    expect(await screen.findByRole("heading", { name: "Project members" })).toBeInTheDocument();
    expect(screen.queryByText("Read without sign-in")).not.toBeInTheDocument();
    expect(calls.filter((call) => call.path.includes("public"))).toEqual([]);
  });
});
