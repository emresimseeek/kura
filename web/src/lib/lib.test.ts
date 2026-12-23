import { setLocale } from "@/i18n";
import { formatBytes, formatRelative, parseDay, toDay, today } from "./format";
import { persisted } from "./persisted";
import { commandFilter, fold, initials } from "./text";

describe("calendar dates", () => {
  it("survive a round trip without shifting a day", () => {
    for (const day of ["2026-01-01", "2026-03-29", "2026-12-31"]) {
      expect(toDay(parseDay(day))).toBe(day);
    }
  });

  it("begin when midnight reaches the zone", () => {
    vi.useFakeTimers({ now: Date.UTC(2026, 2, 8, 2) });
    try {
      // The browser of the tests is still at half past ten in the evening.
      expect(toDay(new Date())).toBe("2026-03-07");
      expect(today("UTC")).toBe("2026-03-08");
      expect(today("Pacific/Pago_Pago")).toBe("2026-03-07");
    } finally {
      vi.useRealTimers();
    }
  });
});

describe("formatRelative", () => {
  it("picks the largest fitting unit in the current language", () => {
    const now = Date.UTC(2026, 0, 15);
    expect(formatRelative(now - 5 * 60_000, now)).toBe("5 minutes ago");
    expect(formatRelative(now - 5 * 60_000, now, true)).toBe("5 min. ago");
    expect(formatRelative(now - 7 * 86_400_000, now, true)).toBe("last week");
    expect(formatRelative(now, now, true)).toBe("now");
    expect(formatRelative(now + 2 * 86_400_000, now)).toBe("in 2 days");
    setLocale("tr");
    expect(formatRelative(now - 86_400_000, now)).toBe("dün");
  });
});

describe("formatBytes", () => {
  it("scales the unit", () => {
    expect(formatBytes(512)).toBe("512 bytes");
    expect(formatBytes(25 * 1024 * 1024)).toBe("25 MB");
  });
});

describe("text", () => {
  it("folds Turkish letters", () => {
    expect(fold("IŞIK")).toBe(fold("ışık"));
    expect(fold("İstanbul")).toBe("istanbul");
  });

  it("filters by keywords and never by an ID", () => {
    expect(commandFilter("abc-1", "gul", ["Gül Işık"])).toBeGreaterThan(0);
    expect(commandFilter("abc-1", "abc", ["Gül Işık"])).toBe(0);
  });

  it("makes initials", () => {
    expect(initials("Mira van der Stone")).toBe("MS");
    expect(initials("  ada ")).toBe("A");
    expect(initials("")).toBe("");
  });
});

describe("persisted", () => {
  it("falls back when the stored text is broken", () => {
    localStorage.setItem("kura.test", "{broken");
    expect(persisted<Record<string, boolean>>("test", {}).get()).toEqual({});
  });
});
