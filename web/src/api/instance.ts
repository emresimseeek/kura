import { queryOptions, useQuery } from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import type { Instance } from "./types";

export const instanceQuery = queryOptions({
  queryKey: keys.instance,
  queryFn: ({ signal }) => api.get<Instance>("/instance", undefined, signal),
  staleTime: 5 * 60_000,
});

export function useInstance() {
  return useQuery(instanceQuery);
}
