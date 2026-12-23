/** The outside of the editor, shared with what stands in for it while it loads. */
export function frameClass(compact: boolean | undefined): string {
  return compact
    ? "relative min-w-0 rounded-lg border border-input bg-transparent transition-colors focus-within:border-ring keyboard:has-[[contenteditable]:focus-visible]:ring-1 keyboard:has-[[contenteditable]:focus-visible]:ring-ring keyboard:has-[[contenteditable]:focus-visible]:ring-inset dark:bg-input/30"
    : "relative min-w-0";
}

/** A small field keeps room for a few words, a text is as high as what is written. */
export function contentClass(compact: boolean | undefined): string {
  return compact ? "rich-text compact min-h-16 px-2.5 py-2" : "rich-text";
}
