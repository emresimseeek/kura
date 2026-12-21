import { persisted } from "./persisted";

export const themes = ["system", "light", "dark"] as const;
export type Theme = (typeof themes)[number];

const stored = persisted<Theme>("theme", "system");
const systemDark = window.matchMedia("(prefers-color-scheme: dark)");

function isDark(): boolean {
  const theme = stored.get();
  return theme === "dark" || (theme !== "light" && systemDark.matches);
}

/** Keeps the class on <html> in step. public/theme.js does the same before the first paint. */
function apply() {
  document.documentElement.classList.toggle("dark", isDark());
}

export function setTheme(theme: Theme) {
  stored.set(theme);
  apply();
}

export function useTheme(): Theme {
  return stored.use();
}

systemDark.addEventListener("change", apply);
