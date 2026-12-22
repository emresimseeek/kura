import { lazyRouteComponent } from "@tanstack/react-router";
import { askBuild, isOutdated, noteMissing, ownBuild } from "@/api/app-build";
import { ApiError } from "@/api/client";

/** A file of this page is no longer on the server, which has another build of the app. */
export class MissingPart extends Error {
  constructor(cause: Error) {
    super("The server has another build of the app", { cause });
    this.name = "MissingPart";
  }
}

/** How browsers and Vite say that a script or a style could not be had. A bug in one reads differently. */
const notLoaded = /dynamically imported module|module script|MIME type|Unable to preload/i;

/** Whether the server says that there is no such file, or has a page in its place. */
async function isGone(message: string): Promise<boolean> {
  // Safari names no file, but says when it got a page.
  const url = /https?:\/\/[^\s'"]+/.exec(message)?.[0];
  if (!url) return /MIME type/i.test(message);
  try {
    const answer = await fetch(url, { method: "HEAD", cache: "no-store" });
    const type = answer.headers.get("Content-Type") ?? "";
    return answer.status === 404 || (answer.ok && !/javascript|css/.test(type));
  } catch {
    return false;
  }
}

async function findReason(cause: unknown): Promise<unknown> {
  if (!ownBuild() || !(cause instanceof Error) || !notLoaded.test(cause.message)) return cause;
  try {
    await askBuild();
  } catch {
    return new ApiError(0, "network", "The server could not be reached");
  }
  if (isOutdated() || (await isGone(cause.message))) {
    noteMissing();
    return new MissingPart(cause);
  }
  // Another message, because the router loads the page again by itself when it reads the first one.
  return new Error("A part of the app could not be loaded", { cause });
}

const reasons = new WeakMap<object, Promise<unknown>>();

/** Why a part of the app could not be loaded: MissingPart, no connection, or the error itself. */
export function whyFailed(cause: unknown): Promise<unknown> {
  if (typeof cause !== "object" || cause === null) return Promise.resolve(cause);
  const known = reasons.get(cause) ?? findReason(cause);
  reasons.set(cause, known);
  return known;
}

/** Notices every file that is missing, also where the app gets along without it, such as colored code. */
export function watchParts() {
  window.addEventListener("vite:preloadError", (event) => void whyFailed(event.payload));
}

/** Parts that failed only because the server was away. */
const unreached = new Set<{ preload?: () => Promise<unknown> | undefined }>();

/** Asks again for what failed while the server was away. The router keeps such a failure otherwise. */
export async function retryParts() {
  const parts = [...unreached];
  unreached.clear();
  await Promise.all(parts.map((part) => part.preload?.()));
}

/**
 * A component with a file of its own, loaded when it is first shown or by preload(). Use this and
 * not lazy() or lazyRouteComponent(): when the file is gone after an update it fails with
 * MissingPart, which <ErrorState> shows as "a new version is ready". The page never reloads by itself.
 */
export const lazyPart: typeof lazyRouteComponent = (load, name) => {
  const part = lazyRouteComponent(async () => {
    try {
      return await load();
    } catch (cause) {
      const reason = await whyFailed(cause);
      if (reason instanceof ApiError) unreached.add(part);
      throw reason;
    }
  }, name);
  return part;
};
