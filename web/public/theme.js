// Runs before the first paint so that no other theme or font flashes up. Same rules as
// src/lib/theme.ts.
(() => {
  let look = "";
  let locale = "";
  try {
    // Before there were grounds and accents, only the mode was kept, in "kura.theme".
    look = localStorage.getItem("kura.look") || localStorage.getItem("kura.theme") || "";
    locale = localStorage.getItem("kura.locale") || "";
  } catch {
    // Storage can be blocked. Everything is as usual then.
  }
  const [mode, ground, accent, font = "geist", codeFont] = look.split(" ");
  const root = document.documentElement;
  const dark =
    mode === "dark" || (mode !== "light" && matchMedia("(prefers-color-scheme: dark)").matches);
  root.classList.toggle("dark", dark);
  if (ground) root.dataset.ground = ground;
  if (accent) root.dataset.accent = accent;
  root.dataset.font = font;
  if (codeFont) root.dataset.codeFont = codeFont;

  // The build says here where the files of the fonts are: { inter: { latin, "latin-ext" } }.
  const files = JSON.parse(document.currentScript.dataset.fonts || "{}")[font] || {};
  // Turkish has letters in both. For other languages the second one waits until it is needed.
  const turkish = /^tr/i.test(locale || navigator.language);
  for (const file of [files.latin, turkish && files["latin-ext"]]) {
    if (!file) continue;
    const link = document.createElement("link");
    Object.assign(link, { rel: "preload", as: "font", type: "font/woff2", href: file });
    link.crossOrigin = "anonymous";
    document.head.append(link);
  }
})();
