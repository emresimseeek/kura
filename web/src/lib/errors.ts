import { ApiError } from "@/api/client";
import type { ErrorCode } from "@/api/types";
import { t, translateDetail } from "@/i18n";
import { doneGapText, standardFieldName } from "./standard-fields";

const shown = new WeakSet<object>();

/** Notes that a screen shows this error, so that no toast repeats it. */
export function markErrorShown(error: unknown) {
  if (typeof error === "object" && error !== null) shown.add(error);
}

export function isErrorShown(error: unknown): boolean {
  return typeof error === "object" && error !== null && shown.has(error);
}

/** Texts for one place that say more than the general ones, by code. */
export type ErrorMessages = Partial<Record<ErrorCode, string>>;

/** What to show for a code, for example of an issue that a bulk change left out. */
export function codeMessage(code: ErrorCode, detail = ""): string {
  switch (code) {
    case "internal":
    case "bad_response":
      return t("common.error.unknown");
    case "invalid": {
      const known = translateDetail(detail);
      return known ? t("common.error.invalid", { detail: known }) : t("common.error.invalidInput");
    }
    case "limit_reached": {
      const known = detail ? translateDetail(detail) : undefined;
      return known ?? t("common.error.limit_reached");
    }
    case "mail_failed":
      // Only administrators see this, and need what the mail server said.
      return t("common.error.mail_failed", { detail });
    case "unknown":
      return detail || t("common.error.unknown");
    default:
      // A newer server can send a code that has no text here.
      return code in texts ? texts[code]() : detail || t("common.error.unknown");
  }
}

/** What to show for any failure. */
export function errorMessage(error: unknown, messages: ErrorMessages = {}): string {
  if (!(error instanceof ApiError)) return t("common.error.app");
  if (error.code === "done_unmet" && !messages.done_unmet && error.missing.length > 0) {
    return error.missing.map(doneGapText).join(" ");
  }
  const names = error.missing.flatMap((item) =>
    item.kind === "section" ? item.name : (standardFieldName(item.name) ?? []),
  );
  if (names.length > 0) return t("common.error.standard_missing", { names: names.join(", ") });
  return messages[error.code] ?? codeMessage(error.code, error.detail);
}

const texts: Record<
  Exclude<
    ErrorCode,
    "internal" | "bad_response" | "invalid" | "limit_reached" | "mail_failed" | "unknown"
  >,
  () => string
> = {
  network: () => t("common.error.network"),
  unauthenticated: () => t("common.error.unauthenticated"),
  two_factor_required: () => t("common.error.two_factor_required"),
  bad_credentials: () => t("common.error.bad_credentials"),
  bad_code: () => t("common.error.bad_code"),
  bad_key: () => t("common.error.bad_key"),
  forbidden: () => t("common.error.forbidden"),
  session_required: () => t("common.error.session_required"),
  bad_origin: () => t("common.error.bad_origin"),
  bad_password: () => t("common.error.bad_password"),
  registration_closed: () => t("common.error.registration_closed"),
  email_unverified: () => t("common.error.email_unverified"),
  wrong_email: () => t("common.error.wrong_email"),
  not_linked: () => t("common.error.not_linked"),
  disabled: () => t("common.error.disabled"),
  imported_work: () => t("common.error.imported_work"),
  not_found: () => t("common.error.not_found"),
  stale: () => t("common.error.stale"),
  exists: () => t("common.error.exists"),
  ambiguous: () => t("common.error.ambiguous"),
  archived: () => t("common.error.archived"),
  deleted: () => t("common.error.deleted"),
  not_deleted: () => t("common.error.not_deleted"),
  parent_deleted: () => t("common.error.parent_deleted"),
  in_use: () => t("common.error.in_use"),
  needed: () => t("common.error.needed"),
  transition: () => t("common.error.transition"),
  standard_unmet: () => t("common.error.standard_unmet"),
  done_unmet: () => t("common.error.done_unmet"),
  wrong_state: () => t("common.error.wrong_state"),
  duplicate_circle: () => t("common.error.duplicate_circle"),
  held: () => t("common.error.held"),
  none_ready: () => t("common.error.none_ready"),
  approval_needed: () => t("common.error.approval_needed"),
  stopped: () => t("common.error.stopped"),
  plan_needed: () => t("common.error.plan_needed"),
  job_running: () => t("common.error.job_running"),
  agent_paused: () => t("common.error.agent_paused"),
  pinned: () => t("common.error.pinned"),
  last_owner: () => t("common.error.last_owner"),
  last_admin: () => t("common.error.last_admin"),
  last_sign_in: () => t("common.error.last_sign_in"),
  already_on: () => t("common.error.already_on"),
  already_linked: () => t("common.error.already_linked"),
  already_set_up: () => t("common.error.already_set_up"),
  no_email: () => t("common.error.no_email"),
  expired: () => t("common.error.expired"),
  too_large: () => t("common.error.too_large"),
  no_space: () => t("common.error.no_space"),
  rate_limited: () => t("common.error.rate_limited"),
  too_many_codes: () => t("common.error.too_many_codes"),
  oauth_expired: () => t("common.error.oauth_expired"),
  oauth_failed: () => t("common.error.oauth_failed"),
  oauth_unreachable: () => t("common.error.oauth_unreachable"),
  busy: () => t("common.error.busy"),
  database_unavailable: () => t("common.error.database_unavailable"),
  git_sign_in: () => t("git.error.sign_in"),
  git_no_access: () => t("git.error.no_access"),
  git_limited: () => t("git.error.limited"),
  git_missing: () => t("git.error.missing"),
  git_down: () => t("git.error.down"),
  git_connected: () => t("git.error.connected"),
  git_expired: () => t("git.error.expired"),
  git_token: () => t("git.error.token"),
  git_token_classic: () => t("git.error.token_classic"),
  git_no_repos: () => t("git.error.no_repos"),
  git_branch: () => t("git.error.branch"),
  git_releases_taken: () => t("git.error.releases_taken"),
  git_issues_taken: () => t("git.error.issues_taken"),
  git_issues_off: () => t("git.error.issues_off"),
  git_issues_running: () => t("git.error.issues_running"),
  git_account_gone: () => t("git.error.account_gone"),
  git_permissions: () => t("git.error.permissions"),
  from_github: () => t("git.error.from_github"),
  not_on_github: () => t("git.error.not_on_github"),
  not_connected: () => t("git.error.not_connected"),
  import_token_missing: () => t("common.error.import_token_missing"),
  import_no_connection: () => t("common.error.import_no_connection"),
  import_active: () => t("common.error.import_active"),
  import_done: () => t("common.error.import_done"),
  import_finished: () => t("common.error.import_finished"),
  import_unreachable: () => t("common.error.import_unreachable"),
  import_bad_response: () => t("common.error.import_bad_response"),
  issues_limit: () => t("common.error.issues_limit"),
  items_limit: () => t("common.error.items_limit"),
  wrong_project: () => t("common.error.wrong_project"),
  reports_disabled: () => t("common.error.reports_disabled"),
};
