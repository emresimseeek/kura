import { queryOptions, useQuery } from "@tanstack/react-query";
import { type MessageKey, t } from "@/i18n";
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

/**
 * What a provider is called where that stands alone or begins a sentence. The one that a server sets
 * up itself has the name it was given there, if it has one.
 */
export function useProviderName(): (provider: Provider) => string {
  const own = useInstance().data?.oidc_name;
  return (provider) => providerName(provider, own);
}

const providerName = (provider: Provider, own?: string) =>
  ({ google: "Google", github: "GitHub", oidc: own || t("auth.signIn.oidc") })[provider];

/** Sentences about a provider, and what they say of an own one that was given no name. */
const unnamed = {
  "auth.signIn.continueWith": "auth.signIn.continueWithUnnamed",
  "settings.security.link": "settings.security.linkUnnamed",
  "settings.security.unlink": "settings.security.unlinkUnnamed",
  "settings.security.unlinkHint": "settings.security.unlinkHintUnnamed",
  "settings.instance.oidc": "settings.instance.oidcUnnamed",
  "settings.instance.oidcJoin": "settings.instance.oidcJoinUnnamed",
} as const satisfies Partial<Record<MessageKey, MessageKey>>;

/** Says such a sentence. "Single sign-on" is no name, so it does not fit where one stands. */
export const providerText = (key: keyof typeof unnamed, provider: Provider, own?: string) =>
  provider === "oidc" && !own ? t(unnamed[key]) : t(key, { name: providerName(provider, own) });

export function useProviderText() {
  const own = useInstance().data?.oidc_name;
  return (key: keyof typeof unnamed, provider: Provider) => providerText(key, provider, own);
}
