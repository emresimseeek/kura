// Runs before the first paint so a dark theme never flashes white. Same rule as src/lib/theme.ts.
(() => {
  let theme = "system";
  try {
    theme = localStorage.getItem("kura.theme") || "system";
  } catch {
    // Storage can be blocked. The system theme is used then.
  }
  const dark =
    theme === "dark" || (theme === "system" && matchMedia("(prefers-color-scheme: dark)").matches);
  document.documentElement.classList.toggle("dark", dark);
})();
