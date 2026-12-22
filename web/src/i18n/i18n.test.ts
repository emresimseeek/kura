import { en } from "./en";
import { getLocale, setLocale, t, translateDetail } from "./index";
import { tr } from "./tr";
import type { Plural } from "./types";

const variablesIn = (message: string | Plural) => {
  const text = typeof message === "string" ? message : `${message.one} ${message.other}`;
  return [...new Set(text.match(/\{\w+\}/g))].sort();
};

describe("t", () => {
  it("fills in variables", () => {
    expect(t("common.project.progress", { done: 3, total: 12 })).toBe("3 of 12 issues done");
  });

  it("picks the plural form and formats the number", () => {
    expect(t("common.nav.unread", { count: 1 })).toBe("1 unread notification");
    expect(t("common.nav.unread", { count: 1200 })).toBe("1,200 unread notifications");
  });

  it("follows the chosen language", () => {
    setLocale("tr");
    expect(t("common.save")).toBe("Kaydet");
    expect(t("common.nav.unread", { count: 1200 })).toBe("1.200 okunmamış bildirim");
  });

  it("ignores a language it does not have", () => {
    setLocale("de");
    expect(getLocale()).toBe("en");
  });
});

describe("Turkish texts", () => {
  for (const [area, english] of Object.entries(en)) {
    it(`use the same variables as English in ${area}`, () => {
      const turkish = tr[area as keyof typeof tr] as Record<string, string | Plural>;
      for (const [key, message] of Object.entries(english as Record<string, string | Plural>)) {
        expect({ key, variables: variablesIn(turkish[key] ?? "") }).toEqual({
          key,
          variables: variablesIn(message),
        });
      }
    });
  }
});

describe("details of the server", () => {
  const sources = import.meta.glob<string>("../../../internal/service/*.go", {
    query: "?raw",
    import: "default",
    eager: true,
  });

  it("stay as they are in English", () => {
    expect(translateDetail("Name is required")).toBe("Name is required");
  });

  it("are translated with the names in them", () => {
    setLocale("tr");
    expect(translateDetail("Sprint name is required")).toBe("Sprint adı gerekli");
    expect(translateDetail("Severity is required")).toBe("Severity gerekli");
    expect(translateDetail("This URL cannot be used: URL must use https")).toBe(
      "Bu URL kullanılamaz: URL https ile başlamalı",
    );
    expect(translateDetail("body.title: expected string")).toBeUndefined();
  });

  it("all have a Turkish text", () => {
    setLocale("tr");
    const missing: string[] = [];
    let count = 0;
    for (const source of Object.values(sources)) {
      for (const [, argument = ""] of source.matchAll(/ invalid\((.*"[^"\n]*".*)\)$/gm)) {
        // Whatever stands between the texts is a name or a value.
        const detail = argument.replace(/"([^"]*)"|[^"]+/g, (_, text?: string) => text ?? "Xyz");
        count++;
        if (translateDetail(detail) === undefined) missing.push(detail);
      }
    }
    expect(missing).toEqual([]);
    expect(count).toBeGreaterThan(100);
  });
});
