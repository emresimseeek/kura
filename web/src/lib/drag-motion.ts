/** Pure math for lifted card lean and virtualized slot displacement during drag and drop. */

export const CARD_LIFT_SCALE = 1.03;
export const MAX_CARD_TILT = 3.5;
export const CARD_LIFT_SHADOW = "0 14px 30px rgb(0 0 0 / 0.24)";
export const CARD_FLAT_SHADOW = "0 0 0 rgb(0 0 0 / 0)";

const FRAME_MS = 1000 / 60;
const TILT_SMOOTHING = 0.8;
const SPEED_SCALE = 6; // px per 60 Hz frame for full lean

/**
 * Smooths card tilt toward horizontal pointer velocity, clamped to [-maxTilt, maxTilt].
 * Frame-rate-independent around 60 Hz and snaps tiny residual angles cleanly to 0.
 */
export function nextLean(
  current: number,
  dx: number,
  dtMs: number,
  maxTilt = MAX_CARD_TILT,
): number {
  if (maxTilt <= 0) return 0;
  const dt = Math.min(Math.max(dtMs, 0.5), 50);
  const frames = dt / FRAME_MS;
  const vx = dx / frames;
  const target = Math.max(-1, Math.min(1, vx / SPEED_SCALE)) * maxTilt;
  const retention = TILT_SMOOTHING ** frames;
  const next = current * retention + target * (1 - retention);
  if (Math.abs(next) < 0.01) return 0;
  return Math.max(-maxTilt, Math.min(maxTilt, next));
}

/** Total height (including gaps) of moving items located strictly before `index`. */
export function removedBefore(
  index: number,
  movingIndices: readonly number[],
  movingHeights: readonly number[],
  gap: number,
): number {
  let removed = 0;
  for (let i = 0; i < movingIndices.length; i += 1) {
    const movingIndex = movingIndices[i];
    if (movingIndex !== undefined && movingIndex < index) {
      removed += (movingHeights[i] ?? 0) + gap;
    }
  }
  return removed;
}

export interface CardShiftInput {
  index: number;
  movingIndices: readonly number[];
  movingHeights: readonly number[];
  gap: number;
  isTarget: boolean;
  slot: number;
  fieldHeight: number;
  keepSourceInPlace: boolean;
}

/**
 * Visual vertical offset (in px) for a single rendered virtual item during an ordered drag.
 * Runs in O(movingIndices.length) so large columns only shift visible items.
 */
export function cardShift({
  index,
  movingIndices,
  movingHeights,
  gap,
  isTarget,
  slot,
  fieldHeight,
  keepSourceInPlace,
}: CardShiftInput): number {
  if (keepSourceInPlace || movingIndices.includes(index)) return 0;
  const removed = removedBefore(index, movingIndices, movingHeights, gap);
  const added = isTarget && index >= slot ? fieldHeight + gap : 0;
  return added - removed;
}

export interface PlaceholderTopInput {
  count: number;
  slot: number;
  slotStart: number | undefined;
  end: number;
  movingIndices: readonly number[];
  movingHeights: readonly number[];
  gap: number;
}

/** Visual top offset (in px) of the empty soft field inside the target cell. */
export function placeholderTop({
  count,
  slot,
  slotStart,
  end,
  movingIndices,
  movingHeights,
  gap,
}: PlaceholderTopInput): number {
  if (count === 0) return 0;
  const base = slot < count && slotStart !== undefined ? slotStart : end + gap;
  return base - removedBefore(slot, movingIndices, movingHeights, gap);
}

export interface CellHeightDeltaInput {
  count: number;
  isTarget: boolean;
  movingHeights: readonly number[];
  gap: number;
  fieldHeight: number;
  keepSourceInPlace: boolean;
}

/** Extra height added to the target cell list so the placeholder and shifted tail stay unclipped. */
export function cellHeightDelta({
  count,
  isTarget,
  movingHeights,
  gap,
  fieldHeight,
  keepSourceInPlace,
}: CellHeightDeltaInput): number {
  if (keepSourceInPlace || !isTarget) return 0;
  if (count === 0) return fieldHeight;
  let removed = 0;
  for (const height of movingHeights) removed += height + gap;
  return Math.max(0, fieldHeight + gap - removed);
}

/** Maximum animation frames to wait for an optimistic target to commit into its expected place. */
export const MAX_GLIDE_WAIT_FRAMES = 12;

export type GlideKind = "drop" | "cancel" | "unchanged";

export interface GlideTargetState {
  kind: GlideKind;
  /** Whether an exact placeholder field rect was captured before ending the drag. */
  hasPlaceholder: boolean;
  /** Whether the target element currently exists in the DOM. */
  hasTargetNode: boolean;
  /**
   * Whether the target element stands inside its destination place (for "drop"),
   * or inside its original place (for "cancel" / "unchanged").
   */
  targetInExpectedCell: boolean;
  /** Number of animation frames already waited (0 on the first check). */
  framesWaited: number;
  maxWaitFrames?: number;
}

export type GlideDecision =
  | { action: "glide-placeholder" }
  | { action: "glide-node" }
  | { action: "wait" }
  | { action: "fade-in-place" };

/**
 * Decides where a released drag overlay should glide on the current frame.
 * Never aims at a stale node in the old place after a real drop.
 */
export function resolveGlideTarget({
  kind,
  hasPlaceholder,
  hasTargetNode,
  targetInExpectedCell,
  framesWaited,
  maxWaitFrames = MAX_GLIDE_WAIT_FRAMES,
}: GlideTargetState): GlideDecision {
  if (kind === "drop" && hasPlaceholder) return { action: "glide-placeholder" };
  if (hasTargetNode && targetInExpectedCell) return { action: "glide-node" };
  if (framesWaited < maxWaitFrames) return { action: "wait" };
  return { action: "fade-in-place" };
}
