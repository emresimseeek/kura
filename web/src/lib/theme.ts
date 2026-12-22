import { useSyncExternalStore } from "react";
import type { ThemeAccent, ThemeCodeFont, ThemeFont, ThemeGround, ThemeMode } from "@/api/types";
import { persisted } from "./persisted";

export const modes: readonly ThemeMode[] = ["system", "light", "dark"];

/** The shades of surfaces and texts. The colors of all of them are in themes.css. */
export const grounds: readonly ThemeGround[] = [
  "kura",
  "neutral",
  "stone",
  "zinc",
  "mauve",
  "olive",
  "mist",
  "taupe",
];

/** The colors of buttons, links and marks. Without one they have that of the ground. */
export const accents: readonly ThemeAccent[] = [
  "none",
  "red",
  "orange",
  "amber",
  "yellow",
  "lime",
  "green",
  "emerald",
  "teal",
  "cyan",
  "sky",
  "blue",
  "pink",
  "rose",
];

/** The fonts for texts. All of them are in fonts.css. */
export const fonts: readonly ThemeFont[] = [
  "geist",
  "inter",
  "ibm-plex-sans",
  "source-sans-3",
  "figtree",
  "nunito-sans",
  "atkinson-hyperlegible-next",
  "source-serif-4",
  "system",
];

export const codeFonts: readonly ThemeCodeFont[] = [
  "geist-mono",
  "jetbrains-mono",
  "ibm-plex-mono",
  "system",
];

export interface Look {
  mode: ThemeMode;
  ground: ThemeGround;
  accent: ThemeAccent;
  font: ThemeFont;
  codeFont: ThemeCodeFont;
}

export const defaultLook: Look = {
  mode: "system",
  ground: "kura",
  accent: "none",
  font: "geist",
  codeFont: "geist-mono",
};

// The account holds the choice. The browser keeps a copy for the first paint and for sign-in.
const storedName = "look";
const stored = persisted<string>(storedName, "");
/** Where the mode was kept when it belonged to the browser. */
const older = persisted<string>("theme", "");
const systemDark = window.matchMedia("(prefers-color-scheme: dark)");

function known<T extends string>(names: readonly T[], name: string | undefined, usual: T): T {
  return names.find((item) => item === name) ?? usual;
}

function parse(text: string): Look {
  const [mode, ground, accent, font, codeFont] = text.split(" ");
  return {
    mode: known(modes, mode, defaultLook.mode),
    ground: known(grounds, ground, defaultLook.ground),
    accent: known(accents, accent, defaultLook.accent),
    font: known(fonts, font, defaultLook.font),
    codeFont: known(codeFonts, codeFont, defaultLook.codeFont),
  };
}

export function getLook(): Look {
  return parse(stored.get() || older.get());
}

function isDark(): boolean {
  const { mode } = getLook();
  return mode === "dark" || (mode === "system" && systemDark.matches);
}

/** Keeps <html> in step. public/theme.js does the same before the first paint. */
function apply() {
  const { ground, accent, font, codeFont } = getLook();
  const root = document.documentElement;
  root.classList.toggle("dark", isDark());
  root.dataset.ground = ground;
  root.dataset.accent = accent;
  root.dataset.font = font;
  root.dataset.codeFont = codeFont;
}

/** Only for what is shown. To keep a choice with the account, use useChangeLook. */
export function setLook({ mode, ground, accent, font, codeFont }: Look) {
  stored.set(`${mode} ${ground} ${accent} ${font} ${codeFont}`);
  apply();
}

export function useLook(): Look {
  stored.use();
  return getLook();
}

/** The mode that somebody chose in this browser before it belonged to the account. */
export function olderMode(): ThemeMode | null {
  const mode = older.get();
  return modes.find((item) => item === mode) ?? null;
}

export function forgetOlderMode() {
  older.remove();
}

const onSystemChange = (listener: () => void) => {
  systemDark.addEventListener("change", listener);
  return () => systemDark.removeEventListener("change", listener);
};

/** Whether the page is dark now, by choice or because the system is. */
export function useDark(): boolean {
  stored.use();
  return useSyncExternalStore(onSystemChange, isDark);
}

systemDark.addEventListener("change", apply);
// The other tabs change at the same time. They only read what is stored: if they wrote it too, two
// quick changes would send two tabs after each other for ever.
window.addEventListener("storage", (event) => {
  if (event.key !== `kura.${storedName}` || !event.newValue) return;
  stored.changed();
  apply();
});
