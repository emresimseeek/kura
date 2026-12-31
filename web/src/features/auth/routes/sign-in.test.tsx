import { screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { setLocale } from "@/i18n";
import { instance } from "@/test/fixtures";
import { mockApi, problem } from "@/test/mock-api";
import { renderApp } from "@/test/render";

afterEach(() => {
  setLocale("en");
});

describe("SignIn oauth_unreachable message", () => {
  it("does not name the OIDC provider in English", async () => {
    mockApi({
      "GET /instance": { ...instance, providers: ["google", "oidc"], oidc_name: "Example ID" },
      "GET /me": () => problem(401, "unauthenticated"),
    });
    renderApp("/sign-in?error=oauth_unreachable");

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent(
      "The sign-in server cannot be reached right now. You can sign in with your password.",
    );
    expect(alert).not.toHaveTextContent("Example ID");
    expect(alert).not.toHaveTextContent("Single sign-on");
  });

  it("does not name the OIDC provider in Turkish", async () => {
    setLocale("tr");
    mockApi({
      "GET /instance": { ...instance, providers: ["google", "oidc"], oidc_name: "Example ID" },
      "GET /me": () => problem(401, "unauthenticated"),
    });
    renderApp("/sign-in?error=oauth_unreachable");

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent(
      "Giriş sunucusu şu anda yanıt vermiyor. Parolanla giriş yapabilirsin.",
    );
    expect(alert).not.toHaveTextContent("Example ID");
    expect(alert).not.toHaveTextContent("Single sign-on");
  });
});
