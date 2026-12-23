const name = "kura.return-path";

/**
 * Remembers in this tab where someone wanted to go before a provider takes over, which leads back
 * to the start page. Without a path it forgets.
 */
export function keepReturnPath(path: string | undefined) {
  try {
    if (path) sessionStorage.setItem(name, path);
    else sessionStorage.removeItem(name);
  } catch {
    // Storage is blocked. The start page opens then.
  }
}

/** Gives the path once. Check it before going there. */
export function takeReturnPath(): string | null {
  try {
    const path = sessionStorage.getItem(name);
    sessionStorage.removeItem(name);
    return path;
  } catch {
    return null;
  }
}
