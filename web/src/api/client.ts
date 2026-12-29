import { type Change, trackChange } from "./last-change";
import type { ErrorCode, StandardMissing } from "./types";

const base = "/api/v1";

export class ApiError extends Error {
  readonly status: number;
  readonly code: ErrorCode;
  /** English, for the codes that have no text of their own. */
  readonly detail: string;
  /** What a standard asks for, with the code "standard_unmet". */
  readonly missing: StandardMissing[];

  /** Status 0 with code "network" means the server could not be reached. */
  constructor(status: number, code: ErrorCode, detail: string, missing: StandardMissing[] = []) {
    super(detail || code);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
    this.detail = detail;
    this.missing = missing;
  }
}

export function isApiError(error: unknown, code?: ErrorCode): error is ApiError {
  return error instanceof ApiError && (code === undefined || error.code === code);
}

type QueryValue = string | number | boolean | readonly string[] | null | undefined;
/**
 * Empty strings, empty lists, null and undefined are left out. Lists are comma separated, and
 * commas inside the values of a custom field ("field.ID") are escaped.
 */
export type Query = { [name: string]: QueryValue };

export function withQuery(path: string, query?: object): string {
  const params = new URLSearchParams();
  for (const [name, value] of Object.entries((query ?? {}) as Query)) {
    if (value === null || value === undefined || value === "") continue;
    if (typeof value === "object" && value.length === 0) continue;
    const fieldValues = name.startsWith("field.") && typeof value === "object";
    const items = fieldValues ? value.map((item) => item.replaceAll(",", "\\,")) : value;
    params.set(name, String(items));
  }
  const text = params.toString();
  return text ? `${path}?${text}` : path;
}

let onUnauthenticated = () => {};

/** Called whenever the server says the session is missing or over. */
export function setUnauthenticatedHandler(handler: () => void) {
  onUnauthenticated = handler;
}

const textEncoder = new TextEncoder();
// Fetch caps all concurrent keepalive request bodies in a fetch group at 64 KiB, and browsers
// also cap concurrent in-flight keepalive requests. Staying below both keeps small writes alive
// across reload/navigation without letting large writes fail or starve switches.
const maxKeepaliveBodyBytes = 16 * 1024;
const maxKeepaliveInflightBytes = 60 * 1024;
const maxKeepaliveInflightCount = 8;

let keepaliveDepth = 0;
let inflightKeepaliveBytes = 0;
let inflightKeepaliveCount = 0;

/**
 * Marks small non-upload write requests started synchronously by fn with fetch keepalive so a
 * reload, navigation, or closed tab right after a click does not abort them.
 */
export function withKeepalive<T>(fn: () => Promise<T>): Promise<T> {
  keepaliveDepth += 1;
  try {
    return fn();
  } finally {
    keepaliveDepth -= 1;
  }
}

function keepaliveBytes(method: string, init: RequestInit): number | null {
  if (keepaliveDepth === 0) return null;
  if (method === "GET" || method === "HEAD") return null;
  if (init.keepalive !== undefined) return null;
  let bytes = 0;
  if (typeof init.body === "string") {
    bytes = textEncoder.encode(init.body).byteLength;
  } else if (init.body !== undefined && init.body !== null) {
    return null;
  }
  if (bytes > maxKeepaliveBodyBytes) return null;
  if (inflightKeepaliveCount >= maxKeepaliveInflightCount) return null;
  if (inflightKeepaliveBytes + bytes > maxKeepaliveInflightBytes) return null;
  return bytes;
}

async function requestWithHeaders<T>(
  method: string,
  path: string,
  init: RequestInit = {},
  part?: Change,
): Promise<{ data: T; headers: Headers }> {
  const change = method === "GET" ? null : trackChange(path, part);
  const reserved = keepaliveBytes(method, init);
  const requestInit: RequestInit = {
    ...init,
    method,
    credentials: "same-origin",
    ...(reserved !== null && { keepalive: true }),
  };
  if (reserved !== null) {
    inflightKeepaliveBytes += reserved;
    inflightKeepaliveCount += 1;
  }
  let response: Response;
  let text: string;
  try {
    response = await fetch(base + path, requestInit);
    text = response.status === 204 ? "" : await response.text();
  } catch (error) {
    change?.failed(false);
    if (init.signal?.aborted) throw error;
    throw new ApiError(0, "network", "The server could not be reached");
  } finally {
    if (reserved !== null) {
      inflightKeepaliveBytes -= reserved;
      inflightKeepaliveCount -= 1;
    }
  }
  if (response.ok) change?.saved(response.headers.get("Kura-Change"));
  else change?.failed(response.status < 500);
  let body: unknown;
  try {
    body = text ? JSON.parse(text) : undefined;
  } catch {
    // A proxy in front of the server can answer with HTML. That is never a valid answer.
    const code = response.status === 413 ? "too_large" : "bad_response";
    throw new ApiError(response.status, code, response.statusText);
  }
  if (response.ok) return { data: body as T, headers: response.headers };

  const problem = (body ?? {}) as {
    code?: ErrorCode;
    detail?: string;
    missing?: StandardMissing[];
  };
  const error = new ApiError(
    response.status,
    problem.code ?? "unknown",
    problem.detail ?? response.statusText,
    problem.missing,
  );
  if (error.code === "unauthenticated") onUnauthenticated();
  throw error;
}

async function request<T>(
  method: string,
  path: string,
  init: RequestInit = {},
  part?: Change,
): Promise<T> {
  return (await requestWithHeaders<T>(method, path, init, part)).data;
}

function send<T>(
  method: string,
  path: string,
  body?: unknown,
  change?: Change,
  signal?: AbortSignal,
): Promise<T> {
  const init: RequestInit = {
    ...(body !== undefined && {
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    }),
    ...(signal && { signal }),
  };
  return request<T>(method, path, init, change);
}

/**
 * Paths start after /api/v1, for example api.get<Workspace[]>("/workspaces"). Requests that
 * get the same change are taken back together.
 */
export const api = {
  get: <T>(path: string, query?: object, signal?: AbortSignal) =>
    request<T>("GET", withQuery(path, query), { signal }),
  getWithHeaders: <T>(path: string, query?: object, signal?: AbortSignal) =>
    requestWithHeaders<T>("GET", withQuery(path, query), { signal }),
  post: <T = void>(path: string, body?: unknown, change?: Change, signal?: AbortSignal) =>
    send<T>("POST", path, body, change, signal),
  patch: <T = void>(path: string, body: unknown, change?: Change) =>
    send<T>("PATCH", path, body, change),
  put: <T = void>(path: string, body?: unknown) => send<T>("PUT", path, body),
  delete: <T = void>(path: string, query?: object) => send<T>("DELETE", withQuery(path, query)),
  /** Sends one file as multipart field "file", with optional extra text fields. */
  upload: <T>(path: string, file: Blob, fields: Record<string, string> = {}) => {
    const form = new FormData();
    for (const [name, value] of Object.entries(fields)) form.set(name, value);
    form.set("file", file);
    return request<T>("POST", path, { body: form });
  },
};

export function fileUrl(id: string, options: { download?: boolean } = {}): string {
  return withQuery(`${base}/files/${id}`, { download: options.download ? 1 : undefined });
}

export function htmlPageUrl(id: string, revision?: number): string {
  return withQuery(`${base}/html-pages/${id}`, { r: revision });
}

/** For links the browser opens itself, such as exports and provider sign-in. */
export function apiUrl(path: string, query?: object): string {
  return base + withQuery(path, query);
}
