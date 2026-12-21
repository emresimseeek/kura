import { ApiError } from "@/api/client";
import { type MessageKey, t } from "@/i18n";

const known: Record<string, MessageKey> = {
  network: "common.error.network",
  unauthenticated: "common.error.unauthenticated",
  stale: "common.error.stale",
  not_found: "common.error.not_found",
  forbidden: "common.error.forbidden",
  rate_limited: "common.error.rate_limited",
  bad_credentials: "common.error.bad_credentials",
  bad_code: "common.error.bad_code",
  bad_password: "common.error.bad_password",
  expired: "common.error.expired",
  archived: "common.error.archived",
};

/** What to show for any failure. Known codes are translated, the rest is the server's own text. */
export function errorMessage(error: unknown): string {
  if (!(error instanceof ApiError)) return t("common.error.unknown");
  const key = known[error.code];
  // Known messages take no variables, which the general key type cannot tell.
  if (key) return t(key as "common.error.unknown");
  return error.detail || t("common.error.unknown");
}
