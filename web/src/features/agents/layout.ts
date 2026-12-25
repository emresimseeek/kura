import { persisted } from "@/lib/persisted";

export type TeamDisplayMode = "tree" | "list";

export const teamMinWidth = 240;
export const panelMinWidth = 380;
export const panelDefaultRatio = 0.38;
export const panelMaxRatio = 0.6;
export const treeSwitchMargin = 24;

/** Remembered right-side agent panel width in pixels. Null uses the default ratio. */
export const panelWidthStore = persisted<number | null>("agents-panel", null);

/** True when the container cannot fit both the team area and the agent panel side by side. */
export function isPhoneLayout(containerWidth: number): boolean {
  return containerWidth < teamMinWidth + panelMinWidth;
}

/** Allowed pixel bounds for the right-side agent panel inside a container of width `containerWidth`. */
export function panelLimits(containerWidth: number): { min: number; max: number } {
  const min = panelMinWidth;
  const max = Math.max(
    min,
    Math.min(Math.floor(containerWidth * panelMaxRatio), Math.floor(containerWidth - teamMinWidth)),
  );
  return { min, max };
}

/** Resolves the drawn width of the right-side panel, keeping the remembered width within limits. */
export function resolvePanelWidth(containerWidth: number, stored: number | null): number {
  const { min, max } = panelLimits(containerWidth);
  const wanted =
    stored !== null && Number.isFinite(stored)
      ? stored
      : Math.round(containerWidth * panelDefaultRatio);
  return Math.round(Math.min(max, Math.max(min, wanted)));
}

/**
 * Picks tree or indented list for the left area width with a deadband when switching back to the
 * tree so dragging or resizing across the boundary never flickers. The tree is never shown below
 * its full width.
 */
export function resolveLeftMode(
  leftWidth: number,
  treeWidth: number,
  previous: TeamDisplayMode | null,
  margin = treeSwitchMargin,
): TeamDisplayMode {
  if (treeWidth <= 0) return "list";
  if (previous === "tree") {
    return leftWidth >= treeWidth ? "tree" : "list";
  }
  if (previous === "list") {
    return leftWidth >= treeWidth + margin ? "tree" : "list";
  }
  return leftWidth >= treeWidth ? "tree" : "list";
}
