import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { keys } from "@/api/keys";
import { safePath } from "@/router";
import {
  instance,
  makeAccount,
  makeProject,
  makeProjectDetail,
  makeWorkspace,
} from "@/test/fixtures";
import { mockApi, problem } from "@/test/mock-api";
import { renderApp } from "@/test/render";

const signedIn = {
  "GET /instance": instance,
  "GET /me": makeAccount(),
  "GET /me/notifications": {
    unread: 2,
    unread_by_workspace: { "workspace-1": 2 },
    unread_system: 0,
    items: [],
  },
  "GET /workspaces": [makeWorkspace()],
  "GET /workspaces/workspace-1/projects": [
    makeProject(),
    makeProject({ id: "project-2", key: "OLD", name: "Old site", archived_at: 1 }),
  ],
  "GET /projects/project-1": makeProjectDetail(),
};

/** The sidebar of the workspace, not the one that stands while it loads. */
async function findSidebar() {
  await screen.findByRole("button", { name: /^Switch workspace/ });
  return screen.getByRole("navigation", { name: "Main navigation" });
}

describe("guards", () => {
  it("lead to setup on a new server, and only there", async () => {
    mockApi({ "GET /instance": { ...instance, needs_setup: true } });
    const { router } = renderApp("/w/acme/inbox");
    await waitFor(() => expect(router.state.location.pathname).toBe("/setup"));
  });

  it("lead to sign-in and remember the page", async () => {
    mockApi({ "GET /instance": instance, "GET /me": problem(401, "unauthenticated") });
    const { router } = renderApp("/w/acme/p/WEB/board?issue=WEB-1");
    expect(await screen.findByRole("heading", { name: "Sign in" })).toBeInTheDocument();
    expect(router.state.location.search).toEqual({
      redirect: "/w/acme/p/WEB/board?issue=WEB-1",
    });
  });

  it("skip sign-in with a session", async () => {
    mockApi(signedIn);
    const { router } = renderApp("/sign-in?redirect=%2Fw%2Facme%2Finbox");
    await waitFor(() => expect(router.state.location.pathname).toBe("/w/acme/inbox"));
  });

  it("lead where someone wanted to go after a provider, and only once", async () => {
    mockApi({
      "GET /instance": { ...instance, providers: ["github"] },
      "GET /me": problem(401, "unauthenticated"),
    });
    const guest = renderApp("/sign-in?redirect=%2Fw%2Facme%2Finbox");
    const button = await screen.findByRole("link", { name: /GitHub/ });
    // The browser would leave the page here.
    button.addEventListener("click", (event) => event.preventDefault());
    await userEvent.click(button);
    guest.unmount();

    mockApi(signedIn);
    const back = renderApp("/");
    await waitFor(() => expect(back.router.state.location.pathname).toBe("/w/acme/inbox"));
    back.unmount();
    const { router } = renderApp("/");
    await waitFor(() => expect(router.state.location.pathname).toBe("/w/acme"));
  });

  it("leave the app for a short link after a provider, which the server answers", async () => {
    sessionStorage.setItem("kura.return-path", "/s/Abc1234");
    mockApi(signedIn);
    const replace = vi.fn();
    const original = window.location;
    Object.defineProperty(window, "location", {
      configurable: true,
      value: { ...original, replace },
    });
    try {
      renderApp("/");
      await waitFor(() => expect(replace).toHaveBeenCalledWith("/s/Abc1234"));
      expect(screen.queryByText("Page not found")).not.toBeInTheDocument();
    } finally {
      Object.defineProperty(window, "location", { configurable: true, value: original });
    }
  });

  it("forget that place when the sign-in begins anew, and never leave the site for it", async () => {
    sessionStorage.setItem("kura.return-path", "//evil.example.com");
    mockApi(signedIn);
    const { router, unmount } = renderApp("/");
    await waitFor(() => expect(router.state.location.pathname).toBe("/w/acme"));
    unmount();
    sessionStorage.setItem("kura.return-path", "/w/acme/inbox");
    mockApi({ "GET /instance": instance, "GET /me": problem(401, "unauthenticated") });
    renderApp("/sign-in");
    await screen.findByRole("heading", { name: "Sign in" });
    expect(sessionStorage).toHaveLength(0);
  });

  it("return to sign-in when the session ends", async () => {
    const calls = mockApi(signedIn);
    const { router, queryClient } = renderApp("/w/acme/inbox");
    await findSidebar();
    expect(calls.length).toBeGreaterThan(0);
    mockApi({
      "GET /instance": instance,
      "GET /me": problem(401, "unauthenticated"),
      "GET /workspaces": problem(401, "unauthenticated"),
    });
    void queryClient.invalidateQueries({ queryKey: ["workspaces"] });
    expect(await screen.findByRole("heading", { name: "Sign in" })).toBeInTheDocument();
    expect(router.state.location.search).toEqual({ redirect: "/w/acme/inbox" });
  });

  it("hide administration from other people", async () => {
    mockApi(signedIn);
    renderApp("/settings/admin/users");
    expect(await screen.findByText("Page not found")).toBeInTheDocument();
  });

  it("show an error with a retry when the server is away", async () => {
    vi.stubGlobal("fetch", () => Promise.reject(new TypeError("Failed to fetch")));
    renderApp("/");
    expect(await screen.findByRole("alert")).toHaveTextContent("could not be reached");
    mockApi(signedIn);
    await userEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByRole("navigation", { name: "Main navigation" })).toBeInTheDocument();
  });
});

describe("a screen that loads", () => {
  it("looks like itself from the first moment, and is only a picture until then", async () => {
    // The workspaces never come.
    mockApi({ ...signedIn, "GET /workspaces": () => new Promise(() => {}) });
    renderApp("/w/acme/inbox");
    const picture = { hidden: true };
    const title = await screen.findByRole("heading", { level: 1, name: "Inbox", ...picture });
    const sidebar = screen.getByRole("navigation", { name: "Main navigation", ...picture });
    const link = within(sidebar).getByRole("link", { name: "My issues", ...picture });
    // Nothing in it can be read out or used. What is said is that the screen loads.
    for (const part of [title, link]) expect(part.closest("[inert]")).not.toBeNull();
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveTextContent("Loading");
  });
});

describe("shell", () => {
  it("opens the last workspace and lists projects without archived ones", async () => {
    mockApi(signedIn);
    const { router } = renderApp("/");
    const sidebar = await findSidebar();
    expect(router.state.location.pathname).toBe("/w/acme");
    expect(await within(sidebar).findByRole("link", { name: "Website" })).toBeInTheDocument();
    expect(within(sidebar).queryByText("Old site")).not.toBeInTheDocument();
    expect(await within(sidebar).findByText("2 unread notifications")).toBeInTheDocument();
  });

  it("switches the workspace", async () => {
    mockApi({
      ...signedIn,
      "GET /workspaces": [
        makeWorkspace(),
        makeWorkspace({ id: "w2", slug: "north", name: "North" }),
      ],
      "GET /workspaces/w2/projects": [],
    });
    const { router } = renderApp("/w/acme");
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Switch workspace: Acme" }));
    await user.click(await screen.findByRole("menuitemcheckbox", { name: "North" }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/w/north"));
    expect(await screen.findAllByText("No projects yet")).not.toHaveLength(0);
  });

  it("shows the four groups of settings to an administrator", async () => {
    mockApi({ ...signedIn, "GET /me": makeAccount({ is_admin: true }) });
    renderApp("/settings/w/acme/p/WEB/fields");
    for (const name of ["Account", "Workspace", "Project", "Administration"]) {
      expect(await screen.findByRole("region", { name })).toBeInTheDocument();
    }
    expect(
      await screen.findByRole("heading", { level: 1, name: "Custom fields" }),
    ).toBeInTheDocument();
  });

  it("speaks the language of the account", async () => {
    mockApi({ ...signedIn, "GET /me": makeAccount({ locale: "tr" }) });
    renderApp("/w/acme/my-issues");
    expect(await screen.findByRole("link", { name: "Issue'larım" })).toBeInTheDocument();
    expect(document.documentElement).toHaveAttribute("lang", "tr");
  });

  it("expands the open project and shows sprints only when they are on", async () => {
    mockApi(signedIn);
    renderApp("/w/acme/p/web/list");
    const sidebar = await findSidebar();
    const list = await within(sidebar).findByRole("link", { name: "List" });
    expect(list).toHaveAttribute("aria-current", "page");
    expect(within(sidebar).queryByRole("link", { name: "Sprints" })).not.toBeInTheDocument();
    await waitFor(() =>
      expect(screen.getByRole("navigation", { name: "Breadcrumb" })).toHaveTextContent(
        "WebsiteList",
      ),
    );
  });

  it("creates a project and opens its board", async () => {
    const created = makeProject({ id: "project-3", key: "APP", name: "App" });
    const calls = mockApi({
      ...signedIn,
      "POST /workspaces/workspace-1/projects": created,
    });
    const { router } = renderApp("/w/acme");
    const sidebar = await findSidebar();
    const user = userEvent.setup();
    await user.click(within(sidebar).getByRole("button", { name: "New project" }));
    await user.click(screen.getByRole("button", { name: "Create project" }));
    expect(await screen.findByText("This field is required")).toBeInTheDocument();
    await user.type(screen.getByLabelText("Name"), "App");
    await user.type(screen.getByLabelText("Key"), "app");
    await user.click(screen.getByRole("button", { name: "Create project" }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/w/acme/p/APP/board"));
    // The first click also tells the server that the person is here, with a POST of its own.
    const sent = calls.filter(
      ({ method, path }) => method === "POST" && path === "/workspaces/workspace-1/projects",
    );
    expect(sent.map(({ body }) => body)).toEqual([{ name: "App", key: "APP" }]);
  });
});

describe("safePath", () => {
  it("only lets paths on this site through", () => {
    expect(safePath("/w/acme?issue=WEB-1")).toBe("/w/acme?issue=WEB-1");
    for (const bad of ["//evil.example", "/\\evil.example", "https://evil.example", "", 3]) {
      expect(safePath(bad)).toBeUndefined();
    }
  });
});

describe("the text for the agents of a project", () => {
  it("follows what others save until somebody types", async () => {
    mockApi({ ...signedIn, "GET /projects/project-1": makeProjectDetail({ agent_text: "Old" }) });
    const { queryClient } = renderApp("/settings/w/acme/p/WEB/agents");
    const text = await screen.findByRole("textbox", { name: "What agents have to know here" });
    await waitFor(() => expect(text).toHaveValue("Old"));
    const save = screen.getByRole("button", { name: "Save text" });

    const saved = (agent_text: string) =>
      queryClient.setQueryData(keys.project("project-1"), makeProjectDetail({ agent_text }));
    saved("New");
    await waitFor(() => expect(text).toHaveValue("New"));
    expect(save).toBeDisabled();

    await userEvent.type(text, " and mine");
    saved("Newer");
    await waitFor(() => expect(save).toBeEnabled());
    expect(text).toHaveValue("New and mine");
  });
});
