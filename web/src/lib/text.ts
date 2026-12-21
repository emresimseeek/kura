/** Lower case without accents, and with every Turkish i the same, so "ISIK" finds "Işık". */
export function fold(text: string): string {
  return text.toLowerCase().normalize("NFD").replace(/\p{M}/gu, "").replaceAll("ı", "i");
}

/**
 * Filter for <Command filter={commandFilter}>: every typed word must appear in the keywords, or in
 * the value when there are none. So a value can be an ID.
 */
export function commandFilter(value: string, search: string, keywords: string[] = []): number {
  const text = fold(keywords.length > 0 ? keywords.join(" ") : value);
  const words = fold(search).split(/\s+/).filter(Boolean);
  if (!words.every((word) => text.includes(word))) return 0;
  return words[0] && text.startsWith(words[0]) ? 1 : 0.5;
}

/** Up to two letters for an avatar. */
export function initials(name: string, locale?: string): string {
  const words = name.trim().split(/\s+/);
  const letters = [words[0], words.length > 1 ? words.at(-1) : undefined];
  return letters
    .map((word) => [...(word ?? "")][0] ?? "")
    .join("")
    .toLocaleUpperCase(locale);
}
