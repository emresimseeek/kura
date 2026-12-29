import { mockApi, problem } from "@/test/mock-api";
import { ApiError, api, setUnauthenticatedHandler, withKeepalive, withQuery } from "./client";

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

  it("keeps small non-upload writes alive inside withKeepalive and omits it when large or busy", async () => {
    const pending: Array<(value: unknown) => void> = [];
    const calls = mockApi({
      "GET /me": {},
      "POST /me/avatar": {},
      "PATCH /projects/p-1": () => new Promise((resolve) => pending.push(resolve)),
      "PUT /issues/i-1/watch": () => new Promise((resolve) => pending.push(resolve)),
    });

    await withKeepalive(() => api.get("/me"));
    await withKeepalive(() => api.upload("/me/avatar", new File(["x"], "me.png")));
    // Over 16 KiB in UTF-8 bytes even though string length is under 16,384.
    const multiByte = withKeepalive(() => api.patch("/projects/p-1", { text: "ş".repeat(9_000) }));
    const utf8Call = calls.at(-1);
    pending.shift()?.({});
    await multiByte;

    // Outside withKeepalive, writes stay normal requests.
    const outside = api.put("/issues/i-1/watch");
    const outsideCall = calls.at(-1);
    pending.shift()?.(undefined);
    await outside;

    expect(calls[0]?.keepalive).toBeUndefined();
    expect(calls[1]?.keepalive).toBeUndefined();
    expect(utf8Call?.keepalive).toBeUndefined();
    expect(outsideCall?.keepalive).toBeUndefined();

    // Four exact 15 KiB pending writes fill the 60 KiB budget, so a fifth falls back without
    // keepalive until one settles (even with a refusal).
    const pendingRequests: Promise<unknown>[] = [];
    const chunk = "a".repeat(15 * 1024 - 11);
    for (let i = 0; i < 4; i += 1) {
      pendingRequests.push(withKeepalive(() => api.patch("/projects/p-1", { text: chunk })));
    }
    pendingRequests.push(withKeepalive(() => api.patch("/projects/p-1", { text: "ok" })));
    const byteCalls = calls.slice(-5);
    expect(byteCalls.slice(0, 4).every((call) => call.keepalive === true)).toBe(true);
    expect(byteCalls[4]?.keepalive).toBeUndefined();

    pending.shift()?.(problem(403, "forbidden"));
    await expect(pendingRequests[0]).rejects.toMatchObject({ status: 403, code: "forbidden" });
    pendingRequests.push(withKeepalive(() => api.patch("/projects/p-1", { text: "ok" })));
    expect(calls.at(-1)?.keepalive).toBe(true);

    while (pending.length > 0) pending.shift()?.({});
    await Promise.all(pendingRequests.slice(1));

    // Eight concurrent empty-body writes use all slots; the ninth falls back without keepalive
    // until one rejects, after which keepalive is available again.
    const slotPending: Promise<unknown>[] = [];
    for (let i = 0; i < 9; i += 1) {
      slotPending.push(withKeepalive(() => api.put("/issues/i-1/watch")));
    }
    const slotCalls = calls.slice(-9);
    expect(slotCalls.slice(0, 8).every((call) => call.keepalive === true)).toBe(true);
    expect(slotCalls[8]?.keepalive).toBeUndefined();

    pending.shift()?.(problem(500, "internal"));
    await expect(slotPending[0]).rejects.toMatchObject({ status: 500, code: "internal" });
    slotPending.push(withKeepalive(() => api.put("/issues/i-1/watch")));
    expect(calls.at(-1)?.keepalive).toBe(true);

    while (pending.length > 0) pending.shift()?.(undefined);
    await Promise.all(slotPending.slice(1));
  });
});
