import { screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { setLocale } from "@/i18n";
import { instance, makeAccount, makeWorkspace } from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { renderApp } from "@/test/render";

afterEach(() => {
  window.history.replaceState({}, "", "/");
  setLocale("en");
});

describe("Security oauth_unreachable message", () => {
  it("does not name the OIDC provider in English", async () => {
    mockApi({
      "GET /instance": { ...instance, providers: ["google", "oidc"], oidc_name: "Example ID" },
      "GET /me": makeAccount({ providers: [] }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /me/sessions": [],
    });
    window.history.replaceState({}, "", "/settings/security?error=oauth_unreachable");
    renderApp("/settings/security?error=oauth_unreachable");

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent(
      "The sign-in server cannot be reached right now. Try again later.",
    );
    expect(alert).not.toHaveTextContent("Example ID");
    expect(alert).not.toHaveTextContent("Single sign-on");
  });

  it("does not name the OIDC provider in Turkish", async () => {
    setLocale("tr");
    mockApi({
      "GET /instance": { ...instance, providers: ["google", "oidc"], oidc_name: "Example ID" },
      "GET /me": makeAccount({ locale: "tr", providers: [] }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /me/sessions": [],
    });
    window.history.replaceState({}, "", "/settings/security?error=oauth_unreachable");
    renderApp("/settings/security?error=oauth_unreachable");

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent(
      "Giriş sunucusu şu anda yanıt vermiyor. Daha sonra tekrar dene.",
    );
    expect(alert).not.toHaveTextContent("Example ID");
    expect(alert).not.toHaveTextContent("Single sign-on");
  });
});
