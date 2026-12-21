/** The limits in docs/api.md. The largest upload is max_upload_bytes of the instance. */
export const limits = {
  name: 80,
  statusName: 40,
  typeName: 40,
  fieldName: 60,
  keyName: 60,
  selectOption: 100,
  title: 300,
  /** Description, body and comment, in bytes. Compare with byteLength(text). */
  textBytes: 500_000,
  /** A whole JSON request, in bytes. */
  requestBytes: 2 * 1024 * 1024,
  passwordMinBytes: 10,
  passwordMaxBytes: 512,
  workspaceSlug: 40,
  icon: 40,
  bulkIssues: 500,
  /** Keys in one issue query. */
  queryKeys: 100,
  issuePage: 5_000,
  /** Lists that are paged with before. */
  page: 200,
  dueReminderMinutes: { min: 5, max: 43_200 },
} as const;

/** Upper case it first, the server does the same. */
export const projectKeyPattern = /^[A-Z][A-Z0-9]{1,9}$/;
export const workspaceSlugPattern = /^[a-z0-9-]{1,40}$/;
/** 1d, 2w, 1m, 1y or 1w:mon,thu, with a number from 1 to 999. */
export const recurrencePattern =
  /^[1-9]\d{0,2}(?:[dwmy]|w:(?:mon|tue|wed|thu|fri|sat|sun)(?:,(?:mon|tue|wed|thu|fri|sat|sun))*)$/;

/** The size of a text as the server counts it. */
export function byteLength(text: string): number {
  return new TextEncoder().encode(text).length;
}
