/** Shared motion helpers that read the CSS tokens defined in index.css. */

const defaultEase = "cubic-bezier(0.32, 0.72, 0, 1)";

export function prefersReducedMotion(): boolean {
  return (
    typeof window !== "undefined" &&
    typeof window.matchMedia === "function" &&
    window.matchMedia("(prefers-reduced-motion: reduce)").matches
  );
}

function readToken(name: string): string {
  if (typeof document === "undefined") return "";
  return getComputedStyle(document.documentElement).getPropertyValue(name).trim();
}

export function motionEase(): string {
  return readToken("--motion-ease") || defaultEase;
}

export function motionLiftShadow(fallback: string): string {
  return readToken("--motion-lift-shadow") || fallback;
}

/** Reads a CSS time token (`120ms`, `0.2s`) in milliseconds. Returns 0 under reduced motion. */
export function motionDuration(name: string, fallback: number): number {
  if (prefersReducedMotion()) return 0;
  const raw = readToken(name);
  if (!raw) return fallback;
  const value = Number.parseFloat(raw);
  if (!Number.isFinite(value)) return fallback;
  return raw.endsWith("ms") ? value : raw.endsWith("s") ? value * 1000 : value;
}
