import { useEffect } from "react";
import type { Persisted } from "@/lib/persisted";

/**
 * Writes down how something was as soon as it is known, so that its skeleton keeps the right place
 * the next time. Undefined while it is not known.
 */
export function useRemember<T>(
  store: Persisted<Record<string, T>>,
  name: string,
  value: T | undefined,
) {
  useEffect(() => {
    const before = store.get();
    if (value !== undefined && before[name] !== value) store.set({ ...before, [name]: value });
  }, [store, name, value]);
}
