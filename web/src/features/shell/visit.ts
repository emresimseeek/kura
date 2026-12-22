import { useQueryClient } from "@tanstack/react-query";
import { useEffect } from "react";
import { noteVisit } from "@/api/activity";
import { keys } from "@/api/keys";

const minute = 60_000;
/** How often the server is told at most, and what it takes for an absence. */
const every = 5 * minute;
const away = 4 * 60 * minute;

/**
 * Tells about input of a person, but not for each of it. send gets whether they come back after an
 * absence in which the page stayed open.
 */
export function visits(send: (back: boolean) => void, now: () => number = Date.now) {
  let last: number | undefined;
  return () => {
    const time = now();
    if (last !== undefined && time - last < every) return;
    const back = last !== undefined && time - last >= away;
    last = time;
    send(back);
  };
}

// Not the pointer that only moves: a browser also reports that when the page moves below it.
const inputs = ["pointerdown", "keydown", "wheel"] as const;

/** Tells the server that the person is here, after a real key or pointer and not too often. */
export function useVisits(workspaceId: string) {
  const client = useQueryClient();
  useEffect(() => {
    const note = visits((back) => {
      void noteVisit(workspaceId).then(
        // What the report showed until now began with the visit before.
        () => {
          if (back) void client.invalidateQueries({ queryKey: keys.reports(workspaceId) });
        },
        // The next input after a while tells it again.
        () => {},
      );
    });
    const options = { capture: true, passive: true };
    for (const name of inputs) window.addEventListener(name, note, options);
    return () => {
      for (const name of inputs) window.removeEventListener(name, note, options);
    };
  }, [workspaceId, client]);
}
