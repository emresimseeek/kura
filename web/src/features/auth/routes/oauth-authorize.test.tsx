import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { isStored } from "@/api/stored";
import type { OAuthRequest } from "@/api/types";
import { instance, makeAccount, makeWorkspace } from "@/test/fixtures";
import { mockApi, problem } from "@/test/mock-api";
import { renderApp } from "@/test/render";

const query = "client_id=c1&redirect_uri=http%3A%2F%2F127.0.0.1%3A9999%2Fcb&state=xyz";

function makeRequest(values: Partial<OAuthRequest> = {}): OAuthRequest {
  return {
    client: { name: "Claude Code", program: "claude code" },
    redirect: { host: "127.0.0.1", local: true },
    scopes: ["read", "write"],
    workspaces: [
      { id: "w1", name: "Acme", slug: "acme" },
      { id: "w2", name: "North", slug: "north" },
    ],
    computer: "Mac",
    connected: [],
    ...values,
  };
}

const signedIn = {
  "GET /instance": instance,
  "GET /me": makeAccount({ name: "Nora" }),
};

function mockLocationAssign() {
  const assign = vi.fn();
  const original = window.location;
  Object.defineProperty(window, "location", {
    configurable: true,
    value: { ...original, assign },
  });
  return {
    assign,
    restore: () => {
      Object.defineProperty(window, "location", {
        configurable: true,
        value: original,
      });
    },
  };
}

let restoreLocation: (() => void) | undefined;

afterEach(() => {
  restoreLocation?.();
  restoreLocation = undefined;
  sessionStorage.clear();
  localStorage.clear();
});

describe("/oauth/authorize", () => {
  it("does not choose deleting for a program that asks for it", async () => {
    mockApi({
      ...signedIn,
      "GET /oauth/request": makeRequest({ scopes: ["read", "write", "delete"] }),
    });
    renderApp(`/oauth/authorize?${query}`);

    expect(await screen.findByRole("combobox", { name: "It may" })).toHaveTextContent(
      "Read and write",
    );
  });

  it("shows a card that loads while the session is not known yet", async () => {
    let answerSession: (account: unknown) => void = () => {};
    mockApi({
      "GET /instance": instance,
      "GET /me": () =>
        new Promise((resolve) => {
          answerSession = resolve;
        }),
      "GET /oauth/request": makeRequest(),
    });
    renderApp(`/oauth/authorize?${query}`);

    expect(await screen.findByRole("status")).toHaveTextContent("Loading");
    answerSession(makeAccount({ name: "Nora" }));
    expect(
      await screen.findByRole("heading", { name: "Connect Claude Code to Kura?" }),
    ).toBeInTheDocument();
  });

  it("renders a known local request, hides the query from the tab title, and stores nothing", async () => {
    mockApi({
      ...signedIn,
      "GET /oauth/request": makeRequest(),
    });
    renderApp(`/oauth/authorize?${query}`);

    expect(
      await screen.findByRole("heading", { name: "Connect Claude Code to Kura?" }),
    ).toBeInTheDocument();
    expect(screen.getByText("On this computer, as Nora")).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Workspace" })).toHaveTextContent(
      "All my workspaces",
    );
    expect(screen.getByRole("combobox", { name: "It may" })).toHaveTextContent("Read and write");
    expect(screen.getByLabelText("Computer")).toHaveValue("Mac");
    expect(document.title).toBe("Connect a program · Kura");
    expect(document.title).not.toContain("client_id");
    expect(document.title).not.toContain("xyz");
    const stored = [
      ...Object.keys(localStorage).map((key) => `${key}=${localStorage.getItem(key)}`),
      ...Object.keys(sessionStorage).map((key) => `${key}=${sessionStorage.getItem(key)}`),
    ].join("\n");
    expect(stored).not.toMatch(/oauth|client_id|redirect_uri|xyz/i);
    expect(sessionStorage).toHaveLength(0);
    expect(
      isStored({
        queryKey: ["oauth-request", query],
        state: { status: "success", data: makeRequest() } as never,
      }),
    ).toBe(false);
  });

  it("quotes unknown programs and warns that they are not known", async () => {
    mockApi({
      ...signedIn,
      "GET /oauth/request": makeRequest({
        client: { name: "Mystery CLI", program: null },
      }),
    });
    renderApp(`/oauth/authorize?${query}`);

    expect(
      await screen.findByRole("heading", { name: "Connect “Mystery CLI” to Kura?" }),
    ).toBeInTheDocument();
    expect(screen.getByText("This program is not known to Kura.")).toBeInTheDocument();
  });

  it("warns when the redirect host is not local", async () => {
    mockApi({
      ...signedIn,
      "GET /oauth/request": makeRequest({
        redirect: { host: "app.example.org", local: false },
      }),
    });
    renderApp(`/oauth/authorize?${query}`);

    expect(
      await screen.findByText(
        "Sends you back to app.example.org, as Nora. Go on only if you started this yourself.",
      ),
    ).toBeInTheDocument();
  });

  it("shows a single workspace as plain text and submits its id", async () => {
    const loc = mockLocationAssign();
    restoreLocation = loc.restore;
    const calls = mockApi({
      ...signedIn,
      "GET /oauth/request": makeRequest({
        workspaces: [{ id: "w-only", name: "Solo", slug: "solo" }],
      }),
      "POST /oauth/decision": { redirect_to: "http://127.0.0.1:9999/cb?code=1" },
    });
    renderApp(`/oauth/authorize?${query}`);

    expect(await screen.findByText("Solo")).toBeInTheDocument();
    expect(screen.queryByRole("combobox", { name: "Workspace" })).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Allow" }));
    await waitFor(() => expect(loc.assign).toHaveBeenCalledWith("http://127.0.0.1:9999/cb?code=1"));
    const posted = calls.find((call) => call.path === "/oauth/decision");
    expect(posted?.body).toEqual({
      request: query,
      allow: true,
      workspace_id: "w-only",
      scopes: ["read", "write"],
      computer: "Mac",
    });
    expect(await screen.findByText("You can close this tab.")).toBeInTheDocument();
  });

  it("says that a computer is connected already until it gets another name", async () => {
    mockApi({ ...signedIn, "GET /oauth/request": makeRequest({ connected: ["Mac"] }) });
    renderApp(`/oauth/authorize?${query}`);

    expect(await screen.findByText(/“Mac” is connected already/)).toBeInTheDocument();
    await userEvent.type(screen.getByLabelText("Computer"), " 2");
    expect(screen.queryByText(/is connected already/)).not.toBeInTheDocument();
  });

  it("disables Allow when the user has no workspace", async () => {
    mockApi({
      ...signedIn,
      "GET /oauth/request": makeRequest({ workspaces: [] }),
    });
    renderApp(`/oauth/authorize?${query}`);

    expect(
      await screen.findByText("You have no workspace where you can connect a program."),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Allow" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Cancel" })).toBeEnabled();
  });

  it("shows error text and a link to Kura without buttons on request error", async () => {
    const loc = mockLocationAssign();
    restoreLocation = loc.restore;
    mockApi({
      ...signedIn,
      "GET /oauth/request": problem(400, "invalid", "Invalid redirect URI"),
    });
    renderApp(`/oauth/authorize?${query}`);

    expect(await screen.findByRole("alert")).toHaveTextContent("Invalid redirect URI");
    expect(screen.getByRole("link", { name: "Back to Kura" })).toHaveAttribute("href", "/");
    expect(screen.queryByRole("button", { name: "Allow" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Cancel" })).not.toBeInTheDocument();
    expect(loc.assign).not.toHaveBeenCalled();
  });

  it("prevents double pressing Allow and sends exactly one decision request", async () => {
    const loc = mockLocationAssign();
    restoreLocation = loc.restore;
    let resolveDecision: (value: unknown) => void = () => {};
    const calls = mockApi({
      ...signedIn,
      "GET /oauth/request": makeRequest(),
      "POST /oauth/decision": () =>
        new Promise((resolve) => {
          resolveDecision = resolve;
        }),
    });
    renderApp(`/oauth/authorize?${query}`);

    const allow = await screen.findByRole("button", { name: "Allow" });
    allow.click();
    allow.click();

    await waitFor(() =>
      expect(calls.filter((call) => call.path === "/oauth/decision")).toHaveLength(1),
    );
    expect(allow).toBeDisabled();
    expect(screen.getByRole("button", { name: "Cancel" })).toBeDisabled();

    resolveDecision({ redirect_to: "http://127.0.0.1:9999/cb?code=ok" });
    expect(await screen.findByText("You can close this tab.")).toBeInTheDocument();
    expect(loc.assign).toHaveBeenCalledWith("http://127.0.0.1:9999/cb?code=ok");
  });

  it("shows error text and no way on if POST /oauth/decision fails or returns an unsafe redirect", async () => {
    const loc = mockLocationAssign();
    restoreLocation = loc.restore;
    mockApi({
      ...signedIn,
      "GET /oauth/request": makeRequest(),
      "POST /oauth/decision": { redirect_to: "javascript:alert(1)" },
    });
    renderApp(`/oauth/authorize?${query}`);

    await userEvent.click(await screen.findByRole("button", { name: "Allow" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "The server returned an address that cannot be opened.",
    );
    expect(screen.getByRole("link", { name: "Back to Kura" })).toHaveAttribute("href", "/");
    expect(loc.assign).not.toHaveBeenCalled();
  });

  it("redirects unauthenticated users to sign-in and returns with the full query after 2FA", async () => {
    let signedInNow = false;
    let firstLogin = true;
    mockApi({
      "GET /instance": instance,
      "GET /me": () =>
        signedInNow ? makeAccount({ name: "Nora" }) : problem(401, "unauthenticated"),
      "POST /auth/login": () => {
        if (firstLogin) {
          firstLogin = false;
          return problem(401, "two_factor_required");
        }
        signedInNow = true;
        return makeAccount({ name: "Nora" });
      },
      "GET /oauth/request": makeRequest(),
    });
    const { router } = renderApp(`/oauth/authorize?${query}`);

    expect(await screen.findByRole("heading", { name: "Sign in" })).toBeInTheDocument();
    expect(router.state.location.search).toEqual({
      redirect: `/oauth/authorize?${query}`,
    });

    await userEvent.type(screen.getByLabelText("Email"), "nora@example.com");
    await userEvent.type(screen.getByLabelText("Password"), "secretpassword");
    await userEvent.click(screen.getByRole("button", { name: "Sign in" }));

    const codeInput = await screen.findByLabelText("Two-factor code");
    await userEvent.type(codeInput, "123456");
    await userEvent.click(screen.getByRole("button", { name: "Sign in" }));

    expect(
      await screen.findByRole("heading", { name: "Connect Claude Code to Kura?" }),
    ).toBeInTheDocument();
    expect(router.state.location.searchStr).toBe(`?${query}`);
  });

  it("preserves the full /oauth/authorize query through OIDC return path", async () => {
    mockApi({
      "GET /instance": { ...instance, providers: ["oidc"], oidc_name: "SSO" },
      "GET /me": problem(401, "unauthenticated"),
    });
    const guest = renderApp(`/oauth/authorize?${query}`);
    const sso = await screen.findByRole("link", { name: /SSO/ });
    sso.addEventListener("click", (event) => event.preventDefault());
    await userEvent.click(sso);
    guest.unmount();

    mockApi({
      ...signedIn,
      "GET /workspaces": [makeWorkspace()],
      "GET /oauth/request": makeRequest(),
    });
    const { router } = renderApp("/");
    expect(
      await screen.findByRole("heading", { name: "Connect Claude Code to Kura?" }),
    ).toBeInTheDocument();
    expect(router.state.location.searchStr).toBe(`?${query}`);
  });
});
