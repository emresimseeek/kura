import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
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
  "GET /me/notifications": { unread: 2, items: [] },
  "GET /workspaces": [makeWorkspace()],
  "GET /workspaces/workspace-1/projects": [
    makeProject(),
    makeProject({ id: "project-2", key: "OLD", name: "Old site", archived_at: 1 }),
  ],
  "GET /projects/project-1": makeProjectDetail(),
};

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

  it("return to sign-in when the session ends", async () => {
    const calls = mockApi(signedIn);
    const { router, queryClient } = renderApp("/w/acme/inbox");
    await screen.findByRole("navigation", { name: "Main navigation" });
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

describe("shell", () => {
  it("opens the last workspace and lists projects without archived ones", async () => {
    mockApi(signedIn);
    const { router } = renderApp("/");
    const sidebar = await screen.findByRole("navigation", { name: "Main navigation" });
    expect(router.state.location.pathname).toBe("/w/acme");
    expect(await within(sidebar).findByRole("link", { name: "Website" })).toBeInTheDocument();
    expect(within(sidebar).queryByText("Old site")).not.toBeInTheDocument();
    expect(await within(sidebar).findByText("2 unread notifications")).toBeInTheDocument();
  });

  it("switches the workspace and opens the account menu", async () => {
    mockApi({
      ...signedIn,
      "GET /workspaces": [
        makeWorkspace(),
        makeWorkspace({ id: "w2", slug: "north", name: "North" }),
      ],
      "GET /workspaces/w2/projects": [],
      "PATCH /me": makeAccount({ theme_mode: "dark" }),
    });
    const { router } = renderApp("/w/acme");
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Account menu: Mira Stone" }));
    await user.click(await screen.findByRole("menuitemradio", { name: "Dark" }));
    expect(document.documentElement).toHaveClass("dark");
    await user.click(screen.getByRole("button", { name: "Switch workspace: Acme" }));
    await user.click(await screen.findByRole("menuitemcheckbox", { name: "North" }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/w/north"));
    expect(await screen.findAllByText("No projects yet")).not.toHaveLength(0);
  });

  it("shows the four groups of settings to an administrator", async () => {
    mockApi({ ...signedIn, "GET /me": makeAccount({ is_admin: true }) });
    renderApp("/settings/w/acme/p/WEB/fields");
    const menu = await screen.findByRole("navigation", { name: "Settings menu" });
    for (const name of ["Account", "Workspace", "Project", "Administration"]) {
      expect(await within(menu).findByRole("region", { name })).toBeInTheDocument();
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
    const sidebar = await screen.findByRole("navigation", { name: "Main navigation" });
    const list = await within(sidebar).findByRole("link", { name: "List" });
    expect(list).toHaveAttribute("aria-current", "page");
    expect(within(sidebar).queryByRole("link", { name: "Sprints" })).not.toBeInTheDocument();
    const breadcrumb = await screen.findByRole("navigation", { name: "Breadcrumb" });
    expect(breadcrumb).toHaveTextContent("WebsiteList");
  });

  it("opens the command menu with the keyboard and searches", async () => {
    const calls = mockApi({
      ...signedIn,
      "GET /workspaces/workspace-1/search": [
        { kind: "page", id: "page-1", title: "Welcome guide" },
      ],
    });
    const { router } = renderApp("/w/acme");
    await screen.findByRole("navigation", { name: "Main navigation" });
    const user = userEvent.setup();
    await user.keyboard("{Control>}k{/Control}");
    await user.type(await screen.findByPlaceholderText("Search or jump to…"), "welcome");
    await user.click(await screen.findByRole("option", { name: /Welcome guide/ }));
    expect(router.state.location.pathname).toBe("/p/page-1");
    expect(calls.filter((call) => call.path.endsWith("/search"))).toHaveLength(1);
  });

  it("creates a project and opens its board", async () => {
    const created = makeProject({ id: "project-3", key: "APP", name: "App" });
    const calls = mockApi({
      ...signedIn,
      "POST /workspaces/workspace-1/projects": created,
    });
    const { router } = renderApp("/w/acme");
    const sidebar = await screen.findByRole("navigation", { name: "Main navigation" });
    const user = userEvent.setup();
    await user.click(within(sidebar).getByRole("button", { name: "New project" }));
    await user.click(screen.getByRole("button", { name: "Create project" }));
    expect(await screen.findByText("This field is required")).toBeInTheDocument();
    await user.type(screen.getByLabelText("Name"), "App");
    await user.type(screen.getByLabelText("Key"), "app");
    await user.click(screen.getByRole("button", { name: "Create project" }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/w/acme/p/APP/board"));
    expect(calls.find((call) => call.method === "POST")?.body).toEqual({ name: "App", key: "APP" });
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
