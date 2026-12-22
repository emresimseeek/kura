import { useSyncExternalStore } from "react";
import { formatDateTime, formatRelative } from "@/lib/format";

const minute = 60_000;
const listeners = new Set<() => void>();
let timer: ReturnType<typeof setInterval> | undefined;

// One timer serves every timestamp on the page.
function subscribe(listener: () => void) {
  listeners.add(listener);
  timer ??= setInterval(() => {
    for (const notify of listeners) notify();
  }, minute);
  return () => {
    listeners.delete(listener);
    if (listeners.size > 0) return;
    clearInterval(timer);
    timer = undefined;
  };
}

const currentMinute = () => Math.floor(Date.now() / minute);

/** Draws the component again every minute, for a text that counts with the clock. */
export function useMinute() {
  useSyncExternalStore(subscribe, currentMinute);
}

/** "5 min. ago", with the exact time on hover. */
export function RelativeTime({ value, className }: { value: number; className?: string }) {
  useMinute();
  return (
    <time
      dateTime={new Date(value).toISOString()}
      title={formatDateTime(value)}
      className={className}
    >
      {formatRelative(value)}
    </time>
  );
}
