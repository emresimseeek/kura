import { useSyncExternalStore } from "react";
import { api } from "./client";
import type { Instance } from "./types";

// Whether the server has another build of the web app than this page. The server says it on every
// live connection, and is asked when the tab is looked at again. A build is named after its files
// (see vite.config.ts), so the same version built from other files is another one.

/** The build this page came with. Empty in development and in tests, where nothing is compared. */
export const ownBuild = () =>
  document.querySelector<HTMLMetaElement>('meta[name="app-build"]')?.content ?? "";

/** What the server said last. */
let served = "";
/** How often it said something. An answer that was asked for before the last one is old. */
let count = 0;
/** A file of this page is gone, whatever build the server names. Another server may have answered. */
let missing = false;
/** Screens that say it themselves, in place of what they cannot show. */
let saying = 0;
const listeners = new Set<() => void>();

const tell = () => {
  for (const listener of listeners) listener();
};

export function heardBuild(build: string | undefined) {
  if (!build) return;
  count += 1;
  served = build;
  tell();
}

export function noteMissing() {
  missing = true;
  tell();
}

/** True when a reload would bring another build. It can end again, when the server goes back. */
export function isOutdated(): boolean {
  const own = ownBuild();
  return own !== "" && (missing || (served !== "" && served !== own));
}

/** Fails when the server cannot be reached. */
export async function askBuild() {
  const asked = count;
  const { build } = await api.get<Instance>("/instance");
  if (count === asked) heardBuild(build);
}

/** Asks whenever the tab is looked at again. The live connection tells everything in between. */
export function watchBuild() {
  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState === "visible" && ownBuild()) askBuild().catch(() => {});
  });
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

export const useOutdated = () => useSyncExternalStore(subscribe, isOutdated);

/** Whether the line at the end of the window has to say it, because no screen does. */
export const useVersionLine = () =>
  useSyncExternalStore(subscribe, () => isOutdated() && saying === 0);

/** For an effect: a screen says it until the returned function runs. */
export function sayInPlace() {
  saying += 1;
  tell();
  return () => {
    saying -= 1;
    tell();
  };
}

/** For tests. */
export function forgetBuild() {
  served = "";
  missing = false;
  tell();
}
