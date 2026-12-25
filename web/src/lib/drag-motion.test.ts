import { describe, expect, it } from "vitest";
import {
  cardShift,
  cellHeightDelta,
  MAX_CARD_TILT,
  nextLean,
  placeholderTop,
  removedBefore,
} from "./drag-motion";

const frameMs = 1000 / 60;

describe("nextLean", () => {
  it("leans in the direction of pointer travel and clamps to max tilt", () => {
    let tilt = 0;
    for (let i = 0; i < 40; i += 1) tilt = nextLean(tilt, 18, frameMs);
    expect(tilt).toBeGreaterThan(3.4);
    expect(tilt).toBeLessThanOrEqual(MAX_CARD_TILT);

    tilt = 0;
    for (let i = 0; i < 40; i += 1) tilt = nextLean(tilt, -18, frameMs);
    expect(tilt).toBeLessThan(-3.4);
    expect(tilt).toBeGreaterThanOrEqual(-MAX_CARD_TILT);
  });

  it("smoothly ramps up instead of snapping on a single frame", () => {
    const first = nextLean(0, 6, frameMs);
    expect(first).toBeCloseTo(MAX_CARD_TILT * 0.2, 5);
  });

  it("decays back to zero once the pointer stops", () => {
    let tilt = 3.5;
    for (let i = 0; i < 40; i += 1) tilt = nextLean(tilt, 0, frameMs);
    expect(tilt).toBe(0);
  });

  it("stays consistent between 60 Hz and 120 Hz for the same speed", () => {
    const at60 = nextLean(0, 6, frameMs);
    const step1 = nextLean(0, 3, frameMs / 2);
    const at120 = nextLean(step1, 3, frameMs / 2);
    expect(at120).toBeCloseTo(at60, 5);
  });

  it("returns zero when max tilt is disabled", () => {
    expect(nextLean(2, 10, frameMs, 0)).toBe(0);
  });
});

describe("cardShift", () => {
  const h = 98;
  const gap = 8;
  const step = h + gap;

  it("shifts intermediate cards up when dragging down within the same cell", () => {
    const base = {
      movingIndices: [1],
      movingHeights: [h],
      gap,
      isTarget: true,
      slot: 4,
      fieldHeight: h,
      keepSourceInPlace: false,
    };
    expect(cardShift({ ...base, index: 0 })).toBe(0);
    expect(cardShift({ ...base, index: 1 })).toBe(0);
    expect(cardShift({ ...base, index: 2 })).toBe(-step);
    expect(cardShift({ ...base, index: 3 })).toBe(-step);
    expect(cardShift({ ...base, index: 4 })).toBe(0);
  });

  it("shifts intermediate cards down when dragging up within the same cell", () => {
    const base = {
      movingIndices: [3],
      movingHeights: [h],
      gap,
      isTarget: true,
      slot: 1,
      fieldHeight: h,
      keepSourceInPlace: false,
    };
    expect(cardShift({ ...base, index: 0 })).toBe(0);
    expect(cardShift({ ...base, index: 1 })).toBe(step);
    expect(cardShift({ ...base, index: 2 })).toBe(step);
    expect(cardShift({ ...base, index: 3 })).toBe(0);
    expect(cardShift({ ...base, index: 4 })).toBe(0);
  });

  it("does not shift any card when hovering the original slot", () => {
    for (const slot of [2, 3]) {
      const base = {
        movingIndices: [2],
        movingHeights: [h],
        gap,
        isTarget: true,
        slot,
        fieldHeight: h,
        keepSourceInPlace: false,
      };
      for (let index = 0; index < 5; index += 1) {
        expect(cardShift({ ...base, index })).toBe(0);
      }
    }
  });

  it("shifts target cell cards down for cross-cell drags and collapses source cell", () => {
    const targetBase = {
      movingIndices: [],
      movingHeights: [],
      gap,
      isTarget: true,
      slot: 2,
      fieldHeight: 120,
      keepSourceInPlace: false,
    };
    expect(cardShift({ ...targetBase, index: 0 })).toBe(0);
    expect(cardShift({ ...targetBase, index: 1 })).toBe(0);
    expect(cardShift({ ...targetBase, index: 2 })).toBe(128);

    const sourceBase = {
      movingIndices: [1],
      movingHeights: [90],
      gap,
      isTarget: false,
      slot: 0,
      fieldHeight: 90,
      keepSourceInPlace: false,
    };
    expect(cardShift({ ...sourceBase, index: 0 })).toBe(0);
    expect(cardShift({ ...sourceBase, index: 2 })).toBe(-98);
  });

  it("handles multi-select drags and variable card heights", () => {
    const base = {
      movingIndices: [0, 2],
      movingHeights: [80, 120],
      gap,
      isTarget: true,
      slot: 4,
      fieldHeight: 80,
      keepSourceInPlace: false,
    };
    expect(cardShift({ ...base, index: 1 })).toBe(-88);
    expect(cardShift({ ...base, index: 3 })).toBe(-216);
    expect(cardShift({ ...base, index: 4 })).toBe(88 - 216);
  });

  it("keeps everything still when there is no valid drop target", () => {
    expect(
      cardShift({
        index: 4,
        movingIndices: [1],
        movingHeights: [h],
        gap,
        isTarget: true,
        slot: 0,
        fieldHeight: h,
        keepSourceInPlace: true,
      }),
    ).toBe(0);
  });

  it("computes offsets accurately at high indices in a 500-card column", () => {
    expect(removedBefore(450, [10], [112], gap)).toBe(120);
    expect(
      cardShift({
        index: 450,
        movingIndices: [400],
        movingHeights: [100],
        gap,
        isTarget: true,
        slot: 480,
        fieldHeight: 100,
        keepSourceInPlace: false,
      }),
    ).toBe(-108);
  });
});

describe("placeholderTop and cellHeightDelta", () => {
  const h = 98;
  const gap = 8;

  it("places the soft field at 0 in an empty column", () => {
    expect(
      placeholderTop({
        count: 0,
        slot: 0,
        slotStart: undefined,
        end: 0,
        movingIndices: [],
        movingHeights: [],
        gap,
      }),
    ).toBe(0);
    expect(
      cellHeightDelta({
        count: 0,
        isTarget: true,
        movingHeights: [],
        gap,
        fieldHeight: h,
        keepSourceInPlace: false,
      }),
    ).toBe(h);
  });

  it("accounts for removed cards before the slot and appends cleanly at the end", () => {
    expect(
      placeholderTop({
        count: 4,
        slot: 3,
        slotStart: 3 * (h + gap),
        end: 4 * h + 3 * gap,
        movingIndices: [1],
        movingHeights: [h],
        gap,
      }),
    ).toBe(2 * (h + gap));

    expect(
      placeholderTop({
        count: 3,
        slot: 3,
        slotStart: undefined,
        end: 3 * h + 2 * gap,
        movingIndices: [],
        movingHeights: [],
        gap,
      }),
    ).toBe(3 * (h + gap));
  });

  it("adds height only for target cells that gain cards", () => {
    expect(
      cellHeightDelta({
        count: 3,
        isTarget: true,
        movingHeights: [h],
        gap,
        fieldHeight: h,
        keepSourceInPlace: false,
      }),
    ).toBe(0);
    expect(
      cellHeightDelta({
        count: 3,
        isTarget: true,
        movingHeights: [],
        gap,
        fieldHeight: h,
        keepSourceInPlace: false,
      }),
    ).toBe(h + gap);
    expect(
      cellHeightDelta({
        count: 3,
        isTarget: false,
        movingHeights: [h],
        gap,
        fieldHeight: h,
        keepSourceInPlace: false,
      }),
    ).toBe(0);
  });
});
