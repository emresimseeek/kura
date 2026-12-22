import css from "@/fonts.css?raw";
import { codeFonts, fonts } from "@/lib/theme";

interface Face {
  family: string;
  weight: string;
  file: string;
  ranges: string;
}

const value = (block: string, name: string) =>
  new RegExp(`[^-]${name}:\\s*([^;]+);`).exec(block)?.[1]?.replaceAll('"', "").trim() ?? "";

const faces: Face[] = [...css.matchAll(/@font-face \{([^}]+)\}/g)].map(([, block = ""]) => ({
  family: value(block, "font-family"),
  weight: value(block, "font-weight"),
  file: /url\("([^"]+)"\)/.exec(block)?.[1] ?? "",
  ranges: value(block, "unicode-range"),
}));

/** The families of a font in their order, the best first. */
function familiesOf(attribute: string, name: string): string[] {
  const rule = new RegExp(`\\[${attribute}="${name}"\\] \\{([^}]+)\\}`).exec(css)?.[1] ?? "";
  return (/--font-(?:text|code):\s*([^;]+);/.exec(rule)?.[1] ?? "")
    .replaceAll('"', "")
    .split(/,\s*/);
}

const holds = (ranges: string, letter: string) =>
  ranges.split(/,\s*/).some((range) => {
    const [from = "", to = from] = range.replace("U+", "").split("-");
    const code = letter.codePointAt(0) ?? 0;
    return code >= Number.parseInt(from, 16) && code <= Number.parseInt(to, 16);
  });

describe.each([
  ...fonts.map((name) => ["data-font", name] as const),
  ...codeFonts.map((name) => ["data-code-font", name] as const),
])("%s %s", (attribute, name) => {
  const [first = "", second = ""] = familiesOf(attribute, name);

  it("has a rule", () => expect(first).not.toBe(""));

  if (name === "system") return;

  it("is replaced by one of the same width while it loads", () => {
    expect(faces.map((face) => face.family)).toContain(second);
    expect(second).toMatch(/ Fallback$/);
  });

  // The first ones are taken from their packages as they are.
  if (name.startsWith("geist")) return;

  it("has every Turkish letter in the weights in use", () => {
    for (const weight of [400, 600]) {
      const own = faces.filter(({ family, weight: range }) => {
        const [from, to = from] = range.split(" ").map(Number);
        return family === first && from !== undefined && from <= weight && weight <= Number(to);
      });
      for (const letter of "ğĞıİşŞçÇöÖüÜ") {
        const face = own.find(({ ranges }) => holds(ranges, letter));
        expect(face?.file, `${letter} in ${weight}`).toContain(`${name}/files/${name}-latin`);
      }
    }
  });
});
