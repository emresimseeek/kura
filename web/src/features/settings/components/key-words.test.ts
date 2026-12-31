import type { ApiKey, ApiKeyCall } from "@/api/types";
import { setLocale } from "@/i18n";
import { actionText, groupCalls, keyState, refusal, wordsFor } from "./key-words";

const issue = { issue_id: "i", page_id: null, key: "APP-12", title: "Fix the door" };
const page = { issue_id: null, page_id: "p", key: "", title: "How we ship" };

describe("actionText", () => {
  it("says what was done to what", () => {
    expect(actionText({ action: "update_task_status", about: issue })).toBe(
      "Changed the status of APP-12",
    );
    expect(actionText({ action: "GET /issues/{issue}", about: issue })).toBe("Read APP-12");
    expect(actionText({ action: "list_tasks", project: "Shop" })).toBe("Read the issues of Shop");
    expect(actionText({ action: "update_page", about: page })).toBe(
      "Changed the page “How we ship”",
    );
    expect(actionText({ action: "update_page", about: page, short: true })).toBe("Changed a page");
  });

  it("does not claim what was refused", () => {
    expect(actionText({ action: "delete_task", status: "forbidden", about: issue })).toBe(
      "Tried to delete APP-12",
    );
    expect(actionText({ action: "delete_task", status: "forbidden" })).toBe(
      "Tried to delete an issue",
    );
  });

  it("has words for the tokens that a program reports by itself", () => {
    const texts = () => [
      actionText({ action: "PUT /usage" }),
      actionText({ action: "PUT /usage", status: "invalid" }),
      actionText({ action: "GET /projects/{id}/usage", project: "Shop" }),
      actionText({ action: "GET /workspaces/{id}/usage" }),
    ];
    expect(texts()).toEqual([
      "Reported tokens",
      "Tried to report tokens",
      "Read the tokens of Shop",
      "Read the tokens of the workspace",
    ]);
    setLocale("tr");
    expect(texts()).toEqual([
      "Token'ları bildirdi",
      "Token'ları bildirmek istedi",
      "Shop projesinin token'larını okudu",
      "Workspace'in token'larını okudu",
    ]);
  });

  it("shows the name of what it has no words for", () => {
    expect(actionText({ action: "paint_shed" })).toBe("Used the tool paint_shed");
    expect(actionText({ action: "POST /sheds" })).toBe("Called POST /sheds");
    expect(actionText({ action: "(unknown)" })).toBe("Called something that does not exist");
  });

  it("declines names in Turkish and keeps their first letter", () => {
    setLocale("tr");
    expect(actionText({ action: "update_task_status", about: issue })).toBe(
      "APP-12 issue'sunun durumunu değiştirdi",
    );
    expect(actionText({ action: "delete_task", status: "forbidden" })).toBe(
      "Bir issue'yu silmek istedi",
    );
    expect(actionText({ action: "list_tasks", project: "imece" })).toBe(
      "imece projesinin issue'larını okudu",
    );
  });
});

describe("refusal", () => {
  it("gives the reason, or the code when it has no words", () => {
    expect(refusal("ok")).toBeNull();
    expect(refusal("forbidden")).toBe("Refused: no access");
    expect(refusal("odd_code")).toBe("Refused: odd_code");
  });
});

describe("words", () => {
  const read = (sources: Record<string, string>, pattern: RegExp) =>
    Object.values(sources).flatMap((source) => [...source.matchAll(pattern)]);

  it("cover every tool", () => {
    const sources = import.meta.glob<string>("../../../../../internal/mcp/*.go", {
      query: "?raw",
      import: "default",
      eager: true,
    });
    const names = read(sources, /\badd\(t, "(\w+)"/g).map((match) => match[1] ?? "");
    expect(names.length).toBeGreaterThan(40);
    expect(names.filter((name) => !wordsFor(name))).toEqual([]);
  });

  it("only name paths that exist", () => {
    const sources = import.meta.glob<string>("../../../../../internal/api/*.go", {
      query: "?raw",
      import: "default",
      eager: true,
    });
    const paths = read(sources, /\(r, "([A-Z]+)", "([^"]+)"/g).map((m) => `${m[1]} ${m[2]}`);
    for (const path of ["GET /issues/{issue}", "POST /projects/{id}/releases/publish"]) {
      expect(paths).toContain(path);
    }
    expect(paths.filter((path) => path.endsWith("/usage") && !wordsFor(path))).toEqual([]);
    // What changes issues, pages and comments has words, because people look for that first.
    const important = paths.filter((path) =>
      /^(POST|PUT|PATCH|DELETE) \/(issues|pages|comments|sprints|releases)\b/.test(path),
    );
    const without = important.filter((path) => !wordsFor(path));
    expect(without).toEqual([
      "PUT /pages/{id}/skill",
      "DELETE /pages/{id}/skill",
      "POST /pages/{id}/skill/approve",
      "POST /issues/{issue}/agent/approve",
      "POST /issues/{issue}/agent/resend",
      "POST /issues/{issue}/accept",
      // Only people decide about texts of GitHub. A key is refused.
      "POST /issues/{issue}/github/text",
      "DELETE /issues/{issue}/github",
      "POST /issues/{issue}/review",
      // Nor is a program reminded, and it never says that it read a page.
      "PUT /pages/{id}/confirmation",
      "DELETE /pages/{id}/confirmation",
      "PUT /issues/{issue}/reminder",
      "DELETE /issues/{issue}/reminder",
      "PUT /pages/{id}/reminder",
      "DELETE /pages/{id}/reminder",
      // Only people decide what can be read without an account.
      "PUT /pages/{id}/public",
    ]);
  });
});

describe("groupCalls", () => {
  const call = (id: number, change: Partial<ApiKeyCall> = {}): ApiKeyCall => ({
    ...issue,
    id: String(id),
    via: "mcp",
    action: "get_task",
    writes: false,
    status: "ok",
    ip: "10.0.0.1",
    client: "desk 1",
    workspace_id: "w",
    project_id: "a",
    created_at: id,
    ...change,
  });

  it("puts equal calls in a row into one line", () => {
    const groups = groupCalls([
      call(9),
      call(8),
      call(7),
      call(6, { status: "forbidden" }),
      call(5, { ip: "10.0.0.2" }),
      call(4),
    ]);
    expect(groups.map(({ call: { id }, count, since }) => [id, count, since])).toEqual([
      ["9", 3, 7],
      ["6", 1, 6],
      ["5", 1, 5],
      ["4", 1, 4],
    ]);
  });
});

describe("keyState", () => {
  const day = 86_400_000;
  const state = (expires_at: number | null, revoked_at: number | null = null) =>
    keyState({ expires_at, revoked_at } as ApiKey, 100 * day);

  it("warns in the last week", () => {
    expect(state(null)).toBe("active");
    expect(state(108 * day)).toBe("active");
    expect(state(106 * day)).toBe("soon");
    expect(state(100 * day)).toBe("expired");
    expect(state(106 * day, 1)).toBe("revoked");
  });
});
