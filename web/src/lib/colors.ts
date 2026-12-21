import type { Color } from "@/api/types";

export const colors: readonly Color[] = [
  "gray",
  "red",
  "orange",
  "amber",
  "green",
  "teal",
  "blue",
  "indigo",
  "purple",
  "pink",
];

/** A CSS color that fits the current theme. Unknown and empty names become gray. */
export function colorValue(name: string): string {
  return `var(--tag-${(colors as readonly string[]).includes(name) ? name : "gray"})`;
}
