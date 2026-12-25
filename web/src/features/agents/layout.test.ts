import { beforeEach, describe, expect, it } from "vitest";
import {
  isPhoneLayout,
  panelLimits,
  panelMinWidth,
  panelWidthStore,
  resolveLeftMode,
  resolvePanelWidth,
  teamMinWidth,
  treeSwitchMargin,
} from "./layout";
import { parseAgentsSearch } from "./search";

describe("agents split layout math", () => {
  beforeEach(() => {
    panelWidthStore.remove();
  });

  it("uses phone layout only when left and right minimums cannot both fit", () => {
    expect(teamMinWidth).toBe(240);
    expect(panelMinWidth).toBe(380);
    expect(isPhoneLayout(320)).toBe(true);
    expect(isPhoneLayout(390)).toBe(true);
    expect(isPhoneLayout(619)).toBe(true);
    expect(isPhoneLayout(620)).toBe(false);
    expect(isPhoneLayout(1024)).toBe(false);
  });

  it("computes panel bounds as at least 380 px and at most 60% while keeping 240 px left", () => {
    expect(panelLimits(620)).toEqual({ min: 380, max: 380 });
    expect(panelLimits(700)).toEqual({ min: 380, max: 420 });
    expect(panelLimits(1186)).toEqual({ min: 380, max: 711 });
    expect(panelLimits(1600)).toEqual({ min: 380, max: 960 });
  });

  it("defaults panel width to about 38% clamped to bounds and clamps stored widths", () => {
    expect(resolvePanelWidth(1186, null)).toBe(451);
    expect(resolvePanelWidth(900, null)).toBe(380);
    expect(resolvePanelWidth(1186, 520)).toBe(520);
    expect(resolvePanelWidth(1186, 200)).toBe(380);
    expect(resolvePanelWidth(1186, 999)).toBe(711);
    expect(resolvePanelWidth(700, 520)).toBe(420);
  });

  it("switches between tree and list without flickering at the boundary", () => {
    const treeWidth = 724;
    expect(resolveLeftMode(724, treeWidth, null)).toBe("tree");
    expect(resolveLeftMode(723, treeWidth, null)).toBe("list");

    // Tree stays visible until width drops below the full tree width.
    expect(resolveLeftMode(724, treeWidth, "tree")).toBe("tree");
    expect(resolveLeftMode(723, treeWidth, "tree")).toBe("list");

    // Once in list mode, it stays list across the deadband to avoid flicker.
    expect(resolveLeftMode(724, treeWidth, "list")).toBe("list");
    expect(resolveLeftMode(724 + treeSwitchMargin - 1, treeWidth, "list")).toBe("list");
    expect(resolveLeftMode(724 + treeSwitchMargin, treeWidth, "list")).toBe("tree");
  });

  it("persists the chosen panel width in localStorage", () => {
    expect(panelWidthStore.get()).toBeNull();
    panelWidthStore.set(500);
    expect(panelWidthStore.get()).toBe(500);
    panelWidthStore.remove();
    expect(panelWidthStore.get()).toBeNull();
  });
});

describe("parseAgentsSearch legacy links", () => {
  it("drops view=canvas and view=list while keeping all other params", () => {
    expect(
      parseAgentsSearch({
        view: "canvas",
        agent: "a-1",
        tab: "runs",
        job: "j-9",
        note: "n-2",
        of: "u-ada",
      }),
    ).toEqual({
      agent: "a-1",
      tab: "runs",
      job: "j-9",
      note: "n-2",
      of: "u-ada",
    });

    expect(parseAgentsSearch({ view: "list", agent: "a-2", tab: "settings" })).toEqual({
      agent: "a-2",
      tab: "settings",
      job: undefined,
      note: undefined,
      of: undefined,
    });
  });
});
