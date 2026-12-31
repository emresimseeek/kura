import { api } from "@/api/client";
import type { ShortLink } from "@/api/types";
import { trackActivity } from "./activity";
import { copyText } from "./clipboard";

/** Maximum wait for the server before copying the long address instead. */
export const shortLinkTimeoutMs = 3000;

export interface ShortLinkOptions {
  /** Optional fragment appended to the short (or fallback) URL. */
  hash?: string;
  timeoutMs?: number;
}

/** Returns pathname and query without the listed search parameters (for example "issue"). */
export function currentSharePath(
  pathname: string,
  searchStr: string,
  omit: readonly string[] = [],
): string {
  if (omit.length === 0 || !searchStr) return `${pathname}${searchStr}`;
  const params = new URLSearchParams(searchStr);
  for (const key of omit) params.delete(key);
  const query = params.toString();
  return query ? `${pathname}?${query}` : pathname;
}

function formatHash(hash: string | undefined): string {
  if (!hash) return "";
  return hash.startsWith("#") ? hash : `#${hash}`;
}

async function fetchShortLink(path: string, options: ShortLinkOptions = {}): Promise<string> {
  const { timeoutMs = shortLinkTimeoutMs } = options;
  const suffix = formatHash(options.hash);
  const fallback = `${window.location.origin}${path}${suffix}`;
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), timeoutMs);
  try {
    const result = await api.post<ShortLink>(
      "/short-links",
      { path },
      undefined,
      controller.signal,
    );
    const url = typeof result?.url === "string" && result.url ? result.url : null;
    return url ? `${url}${suffix}` : fallback;
  } catch {
    return fallback;
  } finally {
    clearTimeout(timer);
  }
}

/**
 * Asks the server for a short link to a Kura path, falling back to the long URL on any error or
 * timeout so callers always get a usable address without surfacing an error.
 */
export function resolveShortLink(path: string, options: ShortLinkOptions = {}): Promise<string> {
  return trackActivity(fetchShortLink(path, options));
}

/** Resolves several paths independently, one URL per line. */
export function resolveShortLinks(
  paths: readonly string[],
  options: Omit<ShortLinkOptions, "hash"> = {},
): Promise<string> {
  return Promise.all(paths.map((path) => resolveShortLink(path, options))).then((urls) =>
    urls.join("\n"),
  );
}

/**
 * Copies the short link for a Kura path. Hands the unresolved promise straight to copyText so
 * Safari keeps the clipboard permission from the click gesture.
 */
export function copyShortLink(path: string, options?: ShortLinkOptions): Promise<boolean> {
  return copyText(resolveShortLink(path, options));
}

/** The server answers a short link, so the app leaves itself to go to one. */
export const isShortLink = (path: string | undefined) => path?.startsWith("/s/") === true;
