import { accents, grounds } from "@/lib/theme";
import css from "@/themes.css?raw";
import { measureTheme, readThemes } from "./contrast";

const themes = readThemes(css);

describe.each(grounds)("the ground %s", (ground) => {
  it.each(accents)("can be read and used with the accent %s", (accent) => {
    for (const dark of [false, true]) {
      const failed = measureTheme(themes(ground, accent, dark), dark)
        .filter(({ value, needs }) => value < needs)
        .map(({ what, value, needs }) => `${what}: ${value.toFixed(2)} of ${needs}`);
      expect(failed, dark ? "dark" : "light").toEqual([]);
    }
  });
});

it("has colors of its own for every name", () => {
  const seen = grounds.map((ground) => themes(ground, "none", true)("background"));
  expect(new Set(seen).size).toBe(grounds.length);
  const primary = accents.map((accent) => themes("kura", accent, false)("primary"));
  expect(new Set(primary).size).toBe(accents.length);
});
