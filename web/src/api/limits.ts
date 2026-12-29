/** The limits in docs/api.md. The largest upload is max_upload_bytes of the instance. */
export const limits = {
  name: 80,
  statusName: 40,
  typeName: 40,
  fieldName: 60,
  keyName: 60,
  selectOption: 100,
  title: 300,
  /** The text that an address gives to a new issue, in characters. */
  linkText: 8_000,
  /** Description, body and comment, in bytes. Compare with byteLength(text). */
  textBytes: 500_000,
  /** A standalone HTML wiki page, in bytes. */
  htmlBytes: 2 * 1024 * 1024,
  /** A whole JSON request, in bytes. */
  requestBytes: 2 * 1024 * 1024,
  /** An import file, whatever max_upload_bytes is. */
  importBytes: 64 * 1024 * 1024,
  /** A ZIP of Markdown files. */
  wikiZipBytes: 256 * 1024 * 1024,
  passwordMinBytes: 10,
  passwordMaxBytes: 512,
  workspaceSlug: 40,
  icon: 40,
  /** Each part of a handover note. */
  handoverPart: 2_000,
  /** The answer to a question of an agent. */
  answer: 4_000,
  /** A question sent to a report's sender. */
  question: 1_000,
  /** The text of a project for its agents. */
  agentText: 4_000,
  bulkIssues: 500,
  /** Keys in one issue query. */
  queryKeys: 100,
  issuePage: 5_000,
  /** Lists that are paged with before. */
  page: 200,
  /** The note of a reminder. */
  reminderNote: 300,
  dueReminderMinutes: { min: 5, max: 43_200 },
} as const;

/** Upper case it first, the server does the same. */
export const projectKeyPattern = /^[A-Z][A-Z0-9]{1,9}$/;

/** The size of a text as the server counts it. */
export function byteLength(text: string): number {
  return new TextEncoder().encode(text).length;
}
