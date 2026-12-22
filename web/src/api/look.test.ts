import { QueryClient } from "@tanstack/react-query";
import { waitFor } from "@testing-library/react";
import { getLook, setLook } from "@/lib/theme";
import { makeAccount } from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { accountQuery, startSession } from "./account";

const root = document.documentElement;

describe("the theme of the account", () => {
  it("replaces that of whoever was here before", async () => {
    setLook({ mode: "dark", ground: "stone", accent: "blue" });
    mockApi({ "GET /me": makeAccount({ theme_ground: "olive", theme_accent: "teal" }) });
    await new QueryClient().fetchQuery(accountQuery);
    expect(getLook()).toEqual({ mode: "system", ground: "olive", accent: "teal" });
    expect(root).toHaveAttribute("data-ground", "olive");
    expect(root).not.toHaveClass("dark");
  });

  it("takes over once what the browser kept", async () => {
    localStorage.setItem("kura.theme", "dark");
    const calls = mockApi({ "PATCH /me": makeAccount({ theme_mode: "dark" }) });
    startSession(new QueryClient(), makeAccount());
    expect(root).toHaveClass("dark");
    await waitFor(() => expect(localStorage.getItem("kura.theme")).toBeNull());
    expect(calls).toMatchObject([{ method: "PATCH", body: { theme_mode: "dark" } }]);

    startSession(new QueryClient(), makeAccount());
    expect(calls).toHaveLength(1);
    expect(getLook().mode).toBe("system");
  });

  it("wins over what the browser kept", () => {
    localStorage.setItem("kura.theme", "dark");
    const calls = mockApi({});
    startSession(new QueryClient(), makeAccount({ theme_mode: "light" }));
    expect(getLook().mode).toBe("light");
    expect(calls).toEqual([]);
  });
});
