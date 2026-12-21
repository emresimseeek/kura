import { t } from "@/i18n";

/** "2 h 15 min". Anything below a minute counts as one, so tracked time never reads as nothing. */
export function formatDuration(seconds: number): string {
  if (seconds <= 0) return t("issues.time.minutes", { count: 0 });
  const minutes = Math.max(1, Math.round(seconds / 60));
  const hours = Math.floor(minutes / 60);
  const rest = minutes % 60;
  const parts = [
    hours > 0 && t("issues.time.hours", { count: hours }),
    rest > 0 && t("issues.time.minutes", { count: rest }),
  ];
  return parts.filter(Boolean).join(" ");
}

/** A running clock such as "1:04:09". */
export function formatClock(seconds: number): string {
  const whole = Math.max(0, Math.floor(seconds));
  const pad = (value: number) => String(value).padStart(2, "0");
  return `${Math.floor(whole / 3600)}:${pad(Math.floor(whole / 60) % 60)}:${pad(whole % 60)}`;
}

/** Reads "1h 30m", "1 sa 30 dk", "1:30", "1.5h" or plain minutes. Null when it is none of them. */
export function parseDuration(text: string): number | null {
  const value = text.trim().toLowerCase().replaceAll(",", ".");
  const clock = /^(\d{1,3}):([0-5]\d)$/.exec(value);
  if (clock) return Number(clock[1]) * 3600 + Number(clock[2]) * 60;
  if (/^\d+$/.test(value)) return positive(Number(value) * 60);
  const units =
    /^(?:(\d+(?:\.\d+)?)\s*(?:h|hours?|sa|saat))?\s*(?:(\d+)\s*(?:m|min|minutes?|dk|dakika))?$/;
  const match = units.exec(value);
  if (!match) return null;
  return positive(Number(match[1] ?? 0) * 3600 + Number(match[2] ?? 0) * 60);
}

const positive = (seconds: number) => (seconds > 0 ? Math.round(seconds) : null);
