// Runs before the first paint so that no other theme flashes up. Same rules as src/lib/theme.ts.
(() => {
  let look = "";
  try {
    // Before there were grounds and accents, only the mode was kept, in "kura.theme".
    look = localStorage.getItem("kura.look") || localStorage.getItem("kura.theme") || "";
  } catch {
    // Storage can be blocked. Everything is as usual then.
  }
  const [mode, ground, accent] = look.split(" ");
  const root = document.documentElement;
  const dark =
    mode === "dark" || (mode !== "light" && matchMedia("(prefers-color-scheme: dark)").matches);
  root.classList.toggle("dark", dark);
  if (ground) root.dataset.ground = ground;
  if (accent) root.dataset.accent = accent;
})();
