import type { SearchResult, TextPart } from "@/api/types";
import { t } from "@/i18n";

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

/** The title of what was found. A page that another one replaced says so. */
export function HitTitle({ hit }: { hit: SearchResult }) {
  return (
    <span className="flex gap-2">
      <span className="min-w-0 truncate">
        {hit.title_parts ? <Marked parts={hit.title_parts} /> : hit.title}
      </span>
      {hit.replaced_by && (
        <span className="shrink-0 text-muted-foreground text-xs/5">{t("wiki.state.replaced")}</span>
      )}
    </span>
  );
}
