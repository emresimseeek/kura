import { QueryClient } from "@tanstack/react-query";
import { waitFor } from "@testing-library/react";
import { defaultLook, getLook, setLook } from "@/lib/theme";
import { makeAccount } from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { accountQuery, startSession } from "./account";

const root = document.documentElement;

describe("the theme of the account", () => {
  it("replaces that of whoever was here before", async () => {
    setLook({ ...defaultLook, mode: "dark", ground: "stone", accent: "blue", font: "inter" });
    mockApi({
      "GET /me": makeAccount({
        theme_ground: "olive",
        theme_accent: "teal",
        theme_code_font: "ibm-plex-mono",
      }),
    });
    await new QueryClient().fetchQuery(accountQuery);
    expect(getLook()).toEqual({
      mode: "system",
      ground: "olive",
      accent: "teal",
      font: "geist",
      codeFont: "ibm-plex-mono",
    });
    expect(root).toHaveAttribute("data-ground", "olive");
    expect(root).toHaveAttribute("data-font", "geist");
    expect(root).toHaveAttribute("data-code-font", "ibm-plex-mono");
    expect(root).not.toHaveClass("dark");
  });

  it("keeps the fonts of a browser that knew only themes as usual", () => {
    localStorage.setItem("kura.look", "dark olive teal");
    expect(getLook()).toEqual({ ...defaultLook, mode: "dark", ground: "olive", accent: "teal" });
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

  it("follows another tab without writing what that one wrote", () => {
    setLook({ ...defaultLook, mode: "light", ground: "stone", accent: "blue" });
    localStorage.setItem("kura.look", "dark olive teal");
    const write = vi.spyOn(Storage.prototype, "setItem");
    const newValue = "light mist none"; // The other tab has gone on already.
    window.dispatchEvent(new StorageEvent("storage", { key: "kura.look", newValue }));
    expect(root).toHaveAttribute("data-ground", "olive");
    expect(root).toHaveClass("dark");
    expect(write).not.toHaveBeenCalled();
    write.mockRestore();
  });

  it("wins over what the browser kept", () => {
    localStorage.setItem("kura.theme", "dark");
    const calls = mockApi({});
    startSession(new QueryClient(), makeAccount({ theme_mode: "light" }));
    expect(getLook().mode).toBe("light");
    expect(calls).toEqual([]);
  });
});
