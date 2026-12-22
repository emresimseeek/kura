import type { TextPart } from "@/api/types";

/** A text with the words that a search found. What stands in the text stays text. */
export function Marked({ parts }: { parts: TextPart[] }) {
  return parts.map((part, index) =>
    part.match ? (
      // biome-ignore lint/suspicious/noArrayIndexKey: the parts of a text have nothing but their order.
      <mark key={index} className="bg-transparent font-semibold text-foreground">
        {part.text}
      </mark>
    ) : (
      part.text
    ),
  );
}
