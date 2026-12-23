import type { CSSProperties } from "react";
import type { Issue, Status } from "@/api/types";
import { colorValue } from "@/lib/colors";

/**
 * The color of a status as a light surface, on which text and icons stay readable. The share is how
 * much of the color it has. Finished issues step back.
 */
export function statusSurface(issue: Pick<Issue, "resolved_at">): string {
  const share =
    issue.resolved_at === null
      ? "[--share:16%] hover:[--share:24%] dark:[--share:30%] dark:hover:[--share:38%]"
      : "text-muted-foreground [--share:7%] hover:[--share:12%] dark:[--share:10%] dark:hover:[--share:15%]";
  return `bg-[color-mix(in_oklab,var(--tint)_var(--share),var(--background))] ${share}`;
}

/** The colors for statusSurface and iconOnStatus. Gray would look heavier than the others with the same share. */
export function statusTint(status: Pick<Status, "color"> | undefined): CSSProperties {
  const color = colorValue(status?.color ?? "gray");
  const gray = color === colorValue("gray");
  return {
    "--tone": color,
    "--tint": gray ? `color-mix(in oklab, ${color} 60%, var(--background))` : color,
  } as CSSProperties;
}

/** The icon of the status is a little stronger there than on the plain ground, to keep 3:1. */
export const iconOnStatus = "text-[color-mix(in_oklab,var(--tone)_85%,var(--foreground))]!";

/** On such a surface the letter of a person needs a ground of its own. */
export const avatarOnStatus =
  "[&_[data-slot=avatar-fallback]]:bg-background [&_[data-slot=avatar-fallback]]:text-foreground";
