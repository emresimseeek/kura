/** Works out whether the colors of a theme can be told apart, by the rules of WCAG 2.2, level AA. */

type Rgb = [number, number, number];

interface Color {
  /** From 0 to 1, as a screen gets them. */
  rgb: Rgb;
  alpha: number;
  /** The same color in OKLab, for its distance to others. */
  lab: Rgb;
}

const named: Record<string, string> = {
  black: "oklch(0 0 0)",
  white: "oklch(1 0 0)",
  transparent: "oklch(0 0 0 / 0%)",
};

export function parseColor(text: string): Color {
  const value = named[text] ?? text;
  const found = /^oklch\(([\d.]+) ([\d.]+) ([\d.]+)(?: \/ ([\d.]+)%)?\)$/.exec(value);
  if (!found) throw new Error(`Not a color this can read: ${text}`);
  const [l = 0, c = 0, h = 0, alpha = 100] = found.slice(1).map((part) => Number(part ?? 100));
  const a = c * Math.cos((h * Math.PI) / 180);
  const b = c * Math.sin((h * Math.PI) / 180);
  const long = (l + 0.3963377774 * a + 0.2158037573 * b) ** 3;
  const medium = (l - 0.1055613458 * a - 0.0638541728 * b) ** 3;
  const short = (l - 0.0894841775 * a - 1.291485548 * b) ** 3;
  const linear: Rgb = [
    4.0767416621 * long - 3.3077115913 * medium + 0.2309699292 * short,
    -1.2684380046 * long + 2.6097574011 * medium - 0.3413193965 * short,
    -0.0041960863 * long - 0.7034186147 * medium + 1.707614701 * short,
  ];
  const encode = (part: number) => {
    const kept = Math.min(1, Math.max(0, part));
    return kept <= 0.0031308 ? 12.92 * kept : 1.055 * kept ** (1 / 2.4) - 0.055;
  };
  return { rgb: linear.map(encode) as Rgb, alpha: alpha / 100, lab: [l, a, b] };
}

/** What a color, or a share of it, looks like on an opaque one. */
function over(top: Color, bottom: Color, share = 1): Color {
  const alpha = top.alpha * share;
  const rgb = top.rgb.map((part, i) => part * alpha + (bottom.rgb[i] ?? 0) * (1 - alpha)) as Rgb;
  return { ...bottom, rgb, alpha: 1 };
}

function luminance({ rgb }: Color): number {
  const [r = 0, g = 0, b = 0] = rgb.map((part) =>
    part <= 0.04045 ? part / 12.92 : ((part + 0.055) / 1.055) ** 2.4,
  );
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}

export function contrast(a: Color, b: Color): number {
  const [dark = 0, light = 0] = [luminance(a), luminance(b)].sort((x, y) => x - y);
  return (light + 0.05) / (dark + 0.05);
}

/** How different two colors look. About 0.02 is the least that people notice side by side. */
export function distance(a: Color, b: Color): number {
  return Math.hypot(...a.lab.map((part, i) => part - (b.lab[i] ?? 0)));
}

const tags = [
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

export interface Finding {
  what: string;
  value: number;
  needs: number;
}

/** Measures every pair of colors that the app puts together. */
export function measureTheme(token: (name: string) => string, dark: boolean): Finding[] {
  const color = (name: string) => parseColor(token(name));
  const findings: Finding[] = [];
  const need = (what: string, value: number, needs: number) =>
    findings.push({ what, value, needs });

  const background = color("background");
  const muted = color("muted");
  const primary = color("primary");
  const foreground = color("foreground");
  const surfaces: Record<string, Color> = {
    background,
    card: color("card"),
    popover: color("popover"),
    sidebar: color("sidebar"),
    // Columns of a board and boxes with code, and the foot of a dialog.
    column: over(muted, background, 0.5),
    foot: over(muted, color("popover"), 0.5),
    "row under the pointer": over(muted, background, 0.6),
  };
  const filled: Record<string, Color> = {
    muted,
    "sidebar-accent": color("sidebar-accent"),
    "selected row": over(primary, background, 0.1),
    "selected card": over(primary, color("card"), 0.1),
  };

  for (const [name, surface] of Object.entries({ ...surfaces, ...filled })) {
    need(`text on ${name}`, contrast(foreground, surface), 4.5);
    need(`quiet text on ${name}`, contrast(color("muted-foreground"), surface), 4.5);
    need(`focus on ${name}`, contrast(color("ring"), surface), 3);
  }
  for (const [name, surface] of Object.entries(surfaces)) {
    need(`link on ${name}`, contrast(primary, surface), 4.5);
    need(`destructive on ${name}`, contrast(color("destructive"), surface), 4.5);
    for (const share of dark ? [0.15, 0.2] : [0.1, 0.15]) {
      const tint = over(color("destructive"), surface, share);
      need(
        `destructive on its tint ${share} on ${name}`,
        contrast(color("destructive"), tint),
        4.5,
      );
    }
    need(`field on ${name}`, contrast(over(color("input"), surface), surface), 3);
    const edge = color("button-border");
    const button = contrast(color("button"), surface);
    need(`button on ${name}`, Math.max(button, contrast(over(edge, surface), surface)), 3);
    for (const tag of tags)
      need(`tag ${tag} on ${name}`, contrast(color(`tag-${tag}`), surface), 3);
  }
  need("progress on its track", contrast(primary, muted), 3);
  for (const share of [0.1, 0.18]) {
    need(`mention ${share}`, contrast(primary, over(primary, background, share)), 4.5);
  }
  need("text on primary", contrast(color("primary-foreground"), primary), 4.5);
  need("text on secondary", contrast(color("secondary-foreground"), color("secondary")), 4.5);
  need("text on accent", contrast(color("accent-foreground"), color("accent")), 4.5);
  for (const share of [1, 0.9, 0.8]) {
    const button = over(color("button"), color("button-shade"), share);
    need(`text on button ${share}`, contrast(color("button-foreground"), button), 4.5);
  }
  need("destructive beside primary", distance(color("destructive"), primary), 0.08);
  need("destructive beside button", distance(color("destructive"), color("button")), 0.08);
  for (const tag of tags) {
    need(`tag ${tag} beside primary`, distance(color(`tag-${tag}`), primary), 0.04);
  }
  return findings;
}

/** Reads the colors of themes.css. Asks for a ground, an accent and dark, answers with a token. */
export function readThemes(css: string) {
  const rules = [
    ...css.replace(/\/\*[\s\S]*?\*\//g, "").matchAll(/([^{};]+)\{([^{}]*)(?:\{([^{}]*)\})?/g),
  ].map(([, selector = "", first = "", night = ""]) => ({
    selectors: selector.split(",").map((part) => part.trim()),
    day: declarations(first),
    night: declarations(night),
  }));
  return (ground: string, accent: string, dark: boolean) => {
    const wanted = [
      ":root",
      "[data-ground]",
      `[data-ground="${ground}"]`,
      `[data-accent="${accent}"]`,
    ];
    const values = new Map<string, string>();
    for (const rule of rules) {
      if (!rule.selectors.some((selector) => wanted.includes(selector))) continue;
      for (const [name, value] of [...rule.day, ...(dark ? rule.night : [])])
        values.set(name, value);
    }
    return (name: string): string => {
      let value = values.get(name);
      while (value?.startsWith("var(--")) value = values.get(value.slice(6, -1));
      if (value === undefined) throw new Error(`No such color: ${name}`);
      return value;
    };
  };
}

function declarations(text: string): [string, string][] {
  return [...text.matchAll(/--([\w-]+): ([^;]+);/g)].map(([, name = "", value = ""]) => [
    name,
    value,
  ]);
}
