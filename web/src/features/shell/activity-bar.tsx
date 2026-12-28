import { useIsMutating } from "@tanstack/react-query";
import { useRouterState } from "@tanstack/react-router";
import { useEffect, useState, useSyncExternalStore } from "react";
import { getWaitingCompletions, subscribeWaitingCompletions } from "@/api/completion";
import { t } from "@/i18n";
import { getActiveCount, subscribeActivity } from "@/lib/activity";

const showDelayMs = 150;

let pendingScreenCount = 0;
const listeners = new Set<() => void>();

function emit() {
  for (const listener of listeners) listener();
}

function subscribePendingScreen(listener: () => void) {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

function getPendingScreenShown() {
  return pendingScreenCount > 0;
}

/** Tells the top activity bar that a full PendingScreen skeleton is currently visible. */
export function useRegisterPendingScreen() {
  useEffect(() => {
    pendingScreenCount += 1;
    if (pendingScreenCount === 1) emit();
    return () => {
      pendingScreenCount -= 1;
      if (pendingScreenCount === 0) emit();
    };
  }, []);
}

/** True after about 150 ms of a foreground write or a route change without a PendingScreen. */
export function useActivityBusy(): boolean {
  const mutating = useIsMutating({
    predicate: (mutation) => !mutation.meta?.background,
  });
  const navigating = useRouterState({
    select: (state) => state.isLoading,
  });
  const pendingScreenShown = useSyncExternalStore(
    subscribePendingScreen,
    getPendingScreenShown,
    () => false,
  );
  const waitingForCompletion = useSyncExternalStore(
    subscribeWaitingCompletions,
    getWaitingCompletions,
    () => 0,
  );
  const trackedActive = useSyncExternalStore(subscribeActivity, getActiveCount, () => 0);
  const active =
    mutating > waitingForCompletion || trackedActive > 0 || (navigating && !pendingScreenShown);
  const [shown, setShown] = useState(false);

  useEffect(() => {
    if (!active) {
      setShown(false);
      return;
    }
    const timer = window.setTimeout(() => setShown(true), showDelayMs);
    return () => window.clearTimeout(timer);
  }, [active]);

  return shown;
}

/** Thin indeterminate bar at the top edge of the content panel. */
export function ActivityBar({ busy }: { busy: boolean }) {
  if (!busy) return null;
  return (
    <div
      data-slot="activity-bar"
      role="status"
      aria-label={t("common.loading")}
      className="pointer-events-none absolute inset-x-0 top-0 z-40 h-0.5 overflow-hidden bg-primary/15"
    >
      <span
        aria-hidden="true"
        className="block h-full w-full bg-primary/70 motion-safe:w-1/3 motion-safe:animate-[kura-activity-slide_1.1s_var(--motion-ease)_infinite] motion-safe:bg-primary"
      />
    </div>
  );
}
