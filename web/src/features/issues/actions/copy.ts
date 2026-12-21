import type { Issue, IssueDetail } from "@/api/types";
import { fold } from "@/lib/text";

/** Letters that have no accent to drop. */
const letters: Record<string, string> = {
  ß: "ss",
  æ: "ae",
  œ: "oe",
  ø: "o",
  ł: "l",
  đ: "d",
  ð: "d",
  þ: "th",
};

const branchLength = 48;

/** For example "nova-12-giris-ekrani": lower case ASCII, whole words, and short. */
export function branchName(issue: Pick<Issue, "key" | "title">): string {
  const words = fold(issue.title)
    .replace(/[ßæœøłđðþ]/g, (letter) => letters[letter] ?? "")
    .replace(/['’`]/g, "")
    .split(/[^a-z0-9]+/)
    .filter(Boolean);
  let name = issue.key.toLowerCase();
  for (const word of words) {
    const longer = `${name}-${word}`;
    if (longer.length > branchLength) {
      // A single endless word is cut instead of leaving only the key.
      if (word === words[0]) name = longer.slice(0, branchLength);
      break;
    }
    name = longer;
  }
  return name;
}

/** The whole issue as text for a chat, a mail or an agent. */
export function issueMarkdown(issue: IssueDetail, link: string): string {
  const title = issue.title.replace(/[\\`*_[\]<]/g, "\\$&");
  return [`# ${issue.key} ${title}`, `<${link}>`, issue.description.trim()]
    .filter(Boolean)
    .join("\n\n");
}
