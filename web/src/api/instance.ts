import { queryOptions, useQuery } from "@tanstack/react-query";
import { t } from "@/i18n";
import { api } from "./client";
import { keys } from "./keys";
import type { Instance, Provider } from "./types";

export const instanceQuery = queryOptions({
  queryKey: keys.instance,
  queryFn: ({ signal }) => api.get<Instance>("/instance", undefined, signal),
  staleTime: 5 * 60_000,
});

export function useInstance() {
  return useQuery(instanceQuery);
}

/** What a provider is called. The one that a server sets up itself has the name it was given there. */
export function useProviderName(): (provider: Provider) => string {
  const own = useInstance().data?.oidc_name || t("auth.signIn.oidc");
  return (provider) => ({ google: "Google", github: "GitHub", oidc: own })[provider];
}
