import { useRouter } from "@tanstack/react-router";
import type { MouseEvent } from "react";
import { isSafeHref, isScreenPath } from "./references";

/** Opens an address: screens of this app in place, everything else in a new tab. */
export function useFollow() {
  const router = useRouter();
  return (href: string) => {
    if (!isSafeHref(href)) return;
    if (isScreenPath(href)) router.history.push(href);
    else window.open(href, "_blank", "noopener,noreferrer");
  };
}

/** False for clicks that the browser should handle, such as opening in a new tab. */
export function isPlainClick(event: MouseEvent): boolean {
  const modified = event.metaKey || event.ctrlKey || event.shiftKey || event.altKey;
  return !event.defaultPrevented && event.button === 0 && !modified;
}
