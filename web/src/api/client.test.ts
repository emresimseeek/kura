import { mockApi, problem } from "@/test/mock-api";
import { ApiError, api, setUnauthenticatedHandler, withQuery } from "./client";

afterEach(() => setUnauthenticatedHandler(() => {}));

describe("withQuery", () => {
  it("joins lists and leaves out empty values", () => {
    expect(
      withQuery("/issues", {
        status_id: ["a", "b"],
        label_id: [],
        q: "",
        limit: 0,
        archived: false,
      }),
    ).toBe("/issues?status_id=a%2Cb&limit=0&archived=false");
    expect(withQuery("/issues", { q: undefined })).toBe("/issues");
  });
});

describe("api", () => {
  it("sends and reads JSON", async () => {
    const calls = mockApi({ "POST /workspaces": { id: "1" } });
    await expect(api.post("/workspaces", { name: "Acme" })).resolves.toEqual({ id: "1" });
    expect(calls[0]).toMatchObject({ method: "POST", body: { name: "Acme" } });
  });

  it("accepts an answer without a body", async () => {
    mockApi({ "DELETE /labels/1": undefined });
    await expect(api.delete("/labels/1")).resolves.toBeUndefined();
  });

  it("uploads a file as form data", async () => {
    const calls = mockApi({ "POST /me/avatar": {} });
    await api.upload("/me/avatar", new File(["x"], "me.png"), { note: "hello" });
    const form = calls[0]?.body as FormData;
    expect((form.get("file") as File).name).toBe("me.png");
    expect(form.get("note")).toBe("hello");
  });

  it("turns a problem into an ApiError", async () => {
    mockApi({ "PATCH /issues/1": problem(409, "stale", "Changed") });
    const error = await api.patch("/issues/1", {}).catch((failure: unknown) => failure);
    expect(error).toBeInstanceOf(ApiError);
    expect(error).toMatchObject({ status: 409, code: "stale", detail: "Changed" });
  });

  it("reports a server that cannot be reached", async () => {
    vi.stubGlobal("fetch", () => Promise.reject(new TypeError("Failed to fetch")));
    await expect(api.get("/me")).rejects.toMatchObject({ status: 0, code: "network" });
  });

  it("does not take an HTML page for an answer", async () => {
    vi.stubGlobal("fetch", async () => new Response("<html>", { status: 502 }));
    await expect(api.get("/me")).rejects.toMatchObject({ status: 502, code: "bad_response" });
  });

  it("announces a missing session, but not a wrong password", async () => {
    const handler = vi.fn();
    setUnauthenticatedHandler(handler);
    mockApi({
      "GET /me": problem(401, "unauthenticated"),
      "POST /auth/login": problem(401, "bad_credentials"),
    });
    await expect(api.post("/auth/login", {})).rejects.toThrow();
    expect(handler).not.toHaveBeenCalled();
    await expect(api.get("/me")).rejects.toThrow();
    expect(handler).toHaveBeenCalledOnce();
  });
});
