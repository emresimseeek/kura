import { mockApi } from "@/test/mock-api";
import {
  askBuild,
  forgetBuild,
  heardBuild,
  isOutdated,
  noteMissing,
  watchBuild,
} from "./app-build";

/** What the build writes into index.html. */
function setOwnBuild(name: string) {
  const meta = document.createElement("meta");
  meta.name = "app-build";
  meta.content = name;
  document.head.append(meta);
}

afterEach(() => {
  document.querySelector('meta[name="app-build"]')?.remove();
  forgetBuild();
});

describe("isOutdated", () => {
  it("compares nothing in development", () => {
    heardBuild("b");
    noteMissing();
    expect(isOutdated()).toBe(false);
  });

  it("follows the server, also when it goes back to the build of the page", () => {
    setOwnBuild("a");
    expect(isOutdated()).toBe(false);
    heardBuild("a");
    expect(isOutdated()).toBe(false);
    heardBuild("b");
    expect(isOutdated()).toBe(true);
    heardBuild(undefined);
    expect(isOutdated()).toBe(true);
    heardBuild("a");
    expect(isOutdated()).toBe(false);
  });

  it("stays true once a file is missing, whichever of two servers answers", () => {
    setOwnBuild("a");
    noteMissing();
    heardBuild("a");
    expect(isOutdated()).toBe(true);
  });
});

describe("askBuild", () => {
  it("drops an answer that comes after newer news from the live connection", async () => {
    setOwnBuild("a");
    let answer = (_: unknown) => {};
    mockApi({ "GET /instance": () => new Promise((resolve) => (answer = resolve)) });
    const asked = askBuild();
    heardBuild("b");
    answer({ build: "a" });
    await asked;
    expect(isOutdated()).toBe(true);
  });

  it("runs when the tab is looked at again, not when it is left", async () => {
    setOwnBuild("a");
    const calls = mockApi({ "GET /instance": { build: "b" } });
    watchBuild();
    const visible = vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
    document.dispatchEvent(new Event("visibilitychange"));
    expect(calls).toHaveLength(0);
    visible.mockReturnValue("visible");
    document.dispatchEvent(new Event("visibilitychange"));
    expect(calls).toHaveLength(1);
    await vi.waitFor(() => expect(isOutdated()).toBe(true));
    visible.mockRestore();
  });
});
