import { vi } from "vitest";

export interface ApiCall {
  method: string;
  /** Without /api/v1 and the query. */
  path: string;
  query: Record<string, string>;
  body: unknown;
  signal?: AbortSignal;
  keepalive?: boolean;
}

/** An answer: any JSON value, undefined for 204, undoable(...), or problem(...) for an error. */
type Answer = unknown | ((call: ApiCall) => unknown);

class Problem {
  readonly status: number;
  readonly code: string;
  readonly detail: string;

  constructor(status: number, code: string, detail: string) {
    this.status = status;
    this.code = code;
    this.detail = detail;
  }
}

export function problem(status: number, code: string, detail = code) {
  return new Problem(status, code, detail);
}

class Undoable {
  readonly action: string;
  readonly answer: unknown;

  constructor(action: string, answer: unknown) {
    this.action = action;
    this.answer = answer;
  }
}

/** An answer that names the change, so that it can be taken back. */
export const undoable = (action: string, answer: unknown) => new Undoable(action, answer);

/**
 * Replaces fetch for one test. Routes are "METHOD /path" without /api/v1 and the query:
 * mockApi({ "GET /workspaces": [workspace] }). Anything else answers 404. Returns the calls made.
 */
export function mockApi(routes: Record<string, Answer>): ApiCall[] {
  const calls: ApiCall[] = [];
  const answer = async (input: string, init: RequestInit = {}) => {
    const url = new URL(input, "http://kura.test");
    const call: ApiCall = {
      method: init.method ?? "GET",
      path: url.pathname.replace("/api/v1", ""),
      query: Object.fromEntries(url.searchParams),
      body: typeof init.body === "string" ? JSON.parse(init.body) : init.body,
      signal: init.signal ?? undefined,
      keepalive: init.keepalive,
    };
    calls.push(call);
    const name = `${call.method} ${call.path}`;
    const route = name in routes ? routes[name] : problem(404, "not_found");
    const given = typeof route === "function" ? await route(call) : route;
    if (given instanceof Response) return given;
    const result = given instanceof Undoable ? given.answer : given;
    const headers = given instanceof Undoable ? { "Kura-Change": given.action } : undefined;
    if (result === undefined) return new Response(null, { status: 204, headers });
    return Response.json(result, {
      status: result instanceof Problem ? result.status : 200,
      headers,
    });
  };
  vi.stubGlobal("fetch", vi.fn(answer));
  return calls;
}
