import type { Page } from "@/api/types";

/** Whether somebody confirmed the page and whether it changed since. Nothing while nobody has. */
export function PageState(_: { page: Page }) {
  return null;
}

/** Leads to the page that took the place of this one. */
export function ReplacedNotice(_: { page: Page }) {
  return null;
}
