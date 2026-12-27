import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { type ApiCall, mockApi, problem } from "@/test/mock-api";
import { copyShortLink, currentSharePath, resolveShortLink, resolveShortLinks } from "./short-link";

class FakeClipboardItem {
  readonly items: Record<string, Blob | PromiseLike<Blob>>;
  constructor(items: Record<string, Blob | PromiseLike<Blob>>) {
    this.items = items;
  }
}

beforeEach(() => {
  vi.stubGlobal("ClipboardItem", FakeClipboardItem);
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it("returns the short link from the server", async () => {
  const calls = mockApi({
    "POST /short-links": { code: "Abc1234", url: `${window.location.origin}/s/Abc1234` },
  });
  await expect(resolveShortLink("/w/acme/issue/WEB-1")).resolves.toBe(
    `${window.location.origin}/s/Abc1234`,
  );
  expect(calls).toHaveLength(1);
  expect(calls[0]?.body).toEqual({ path: "/w/acme/issue/WEB-1" });
});

it("hands a pending promise straight to ClipboardItem before the server answers", async () => {
  let finish = () => {};
  const waiting = new Promise<void>((resolve) => {
    finish = resolve;
  });
  mockApi({
    "POST /short-links": async () => {
      await waiting;
      return { code: "Fast123", url: `${window.location.origin}/s/Fast123` };
    },
  });
  const write = vi.fn().mockResolvedValue(undefined);
  Object.defineProperty(navigator, "clipboard", {
    configurable: true,
    value: { write },
  });

  const pending = copyShortLink("/w/acme/issue/WEB-2");
  expect(write).toHaveBeenCalledTimes(1);
  const item = write.mock.calls[0]?.[0]?.[0] as FakeClipboardItem;
  expect(item).toBeInstanceOf(FakeClipboardItem);
  const blobPromise = item.items["text/plain"] as Promise<Blob>;

  finish();
  await expect(pending).resolves.toBe(true);
  await expect(blobPromise.then((blob) => blob.text())).resolves.toBe(
    `${window.location.origin}/s/Fast123`,
  );
});

it.each([
  ["network failure", () => Response.error()],
  ["rate limit", problem(429, "rate_limited")],
  ["refusal", problem(403, "forbidden")],
])("falls back to the long address on %s", async (_name, answer) => {
  mockApi({ "POST /short-links": answer });
  await expect(resolveShortLink("/w/acme/issue/WEB-3")).resolves.toBe(
    `${window.location.origin}/w/acme/issue/WEB-3`,
  );
});

it("falls back to the long address when the server times out", async () => {
  vi.useFakeTimers();
  vi.stubGlobal(
    "fetch",
    vi.fn((_input: string, init?: RequestInit) => {
      return new Promise<Response>((_resolve, reject) => {
        init?.signal?.addEventListener("abort", () => {
          reject(new DOMException("aborted", "AbortError"));
        });
      });
    }),
  );

  const pending = resolveShortLink("/w/acme/issue/WEB-4", { timeoutMs: 250 });
  await vi.advanceTimersByTimeAsync(250);
  await expect(pending).resolves.toBe(`${window.location.origin}/w/acme/issue/WEB-4`);
});

it("resolves several issues one per line and falls back per issue", async () => {
  mockApi({
    "POST /short-links": (call: ApiCall) => {
      const { path } = call.body as { path: string };
      if (path.endsWith("WEB-2")) return problem(500, "internal");
      const code = path.endsWith("WEB-1") ? "One1111" : "Thr3333";
      return { code, url: `${window.location.origin}/s/${code}` };
    },
  });

  await expect(
    resolveShortLinks(["/w/acme/issue/WEB-1", "/w/acme/issue/WEB-2", "/w/acme/issue/WEB-3"]),
  ).resolves.toBe(
    [
      `${window.location.origin}/s/One1111`,
      `${window.location.origin}/w/acme/issue/WEB-2`,
      `${window.location.origin}/s/Thr3333`,
    ].join("\n"),
  );
});

it("requests the page without fragment and appends the heading hash", async () => {
  const calls = mockApi({
    "POST /short-links": { code: "Page123", url: `${window.location.origin}/s/Page123` },
  });
  await expect(resolveShortLink("/p/page-1", { hash: "setup-steps" })).resolves.toBe(
    `${window.location.origin}/s/Page123#setup-steps`,
  );
  expect(calls[0]?.body).toEqual({ path: "/p/page-1" });

  mockApi({ "POST /short-links": problem(429, "rate_limited") });
  await expect(resolveShortLink("/p/page-1", { hash: "#setup-steps" })).resolves.toBe(
    `${window.location.origin}/p/page-1#setup-steps`,
  );
});

it("strips omitted query parameters such as issue while keeping filters", () => {
  expect(
    currentSharePath("/w/acme/p/WEB/board", "?filters=priority%3Ahigh&issue=WEB-9", ["issue"]),
  ).toBe("/w/acme/p/WEB/board?filters=priority%3Ahigh");
  expect(currentSharePath("/w/acme/p/WEB/list", "?issue=WEB-9", ["issue"])).toBe(
    "/w/acme/p/WEB/list",
  );
  expect(currentSharePath("/w/acme/conversations", "?tab=all&id=q-1")).toBe(
    "/w/acme/conversations?tab=all&id=q-1",
  );
});
