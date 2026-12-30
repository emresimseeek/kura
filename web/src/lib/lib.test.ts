import { setLocale } from "@/i18n";
import {
  formatBytes,
  formatCompact,
  formatDateTime,
  formatDateTimeInZone,
  formatGroupedInt,
  formatRelative,
  parseDay,
  parseGroupedInt,
  toDay,
  today,
} from "./format";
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

describe("formatDateTimeInZone", () => {
  afterEach(() => {
    setLocale("en");
    vi.restoreAllMocks();
  });

  function mockBrowserZone(zone: string) {
    const Real = Intl.DateTimeFormat;
    function FakeDateTimeFormat(
      locales?: Intl.LocalesArgument,
      options?: Intl.DateTimeFormatOptions,
    ) {
      return new Real(locales, options?.timeZone ? options : { ...options, timeZone: zone });
    }
    return vi
      .spyOn(Intl, "DateTimeFormat")
      .mockImplementation(FakeDateTimeFormat as unknown as typeof Intl.DateTimeFormat);
  }

  it("uses the target zone and names it when different from the browser zone", () => {
    const ts = Date.UTC(2027, 0, 4, 6, 0);
    mockBrowserZone("UTC");
    expect(formatDateTimeInZone(ts, "Europe/Istanbul")).toBe(
      "Jan 4, 2027, 9:00 AM (Europe/Istanbul)",
    );
    setLocale("tr");
    expect(formatDateTimeInZone(ts, "Europe/Istanbul")).toBe("4 Oca 2027 09:00 (Europe/Istanbul)");
  });

  it("omits the zone name when it matches the browser zone, including aliases", () => {
    const ts = Date.UTC(2027, 0, 4, 6, 0);
    const spy = mockBrowserZone("Europe/Istanbul");
    expect(formatDateTimeInZone(ts, "Europe/Istanbul")).toBe("Jan 4, 2027, 9:00 AM");
    spy.mockRestore();
    mockBrowserZone("UTC");
    expect(formatDateTimeInZone(ts, "Etc/UTC")).toBe("Jan 4, 2027, 6:00 AM");
  });

  it("falls back to browser time without throwing or naming an unknown zone", () => {
    const ts = Date.UTC(2027, 0, 4, 6, 0);
    expect(formatDateTimeInZone(ts, "Mars/Olympus")).toBe(formatDateTime(ts));
    expect(formatDateTimeInZone(ts, null)).toBe(formatDateTime(ts));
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

describe("formatCompact and grouped integers", () => {
  afterEach(() => {
    setLocale("en");
  });

  it("formats Turkish thousands with bin instead of ambiguous B", () => {
    setLocale("en");
    expect(formatCompact(337_000)).toBe("337K");
    setLocale("tr");
    expect(formatCompact(337_000)).toBe("337 bin");
    expect(formatCompact(1_200)).toBe("1,2 bin");
    expect(formatCompact(2_000_000)).toBe("2\u00a0Mn");
  });

  it("formats and parses grouped integer values across locales", () => {
    setLocale("en");
    expect(formatGroupedInt(2_000_000)).toBe("2,000,000");
    expect(parseGroupedInt("2,000,000")).toBe(2_000_000);
    setLocale("tr");
    expect(formatGroupedInt(2_000_000)).toBe("2.000.000");
    expect(parseGroupedInt("2.000.000")).toBe(2_000_000);
    expect(parseGroupedInt("0")).toBe(0);
    expect(parseGroupedInt("")).toBe(0);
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
