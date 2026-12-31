import { Link } from "@tanstack/react-router";
import { isPlainClick } from "@/components/editor/use-follow";
import { Section } from "@/components/layout";
import { t } from "@/i18n";
import type { Heading } from "./outline";

/** The headings of a page beside its text. */
export function OutlineList({
  headings,
  onJump,
}: {
  headings: Heading[];
  onJump: (index: number) => void;
}) {
  // The top level stands on the edge, whichever level a text starts with.
  const top = Math.min(...headings.map((heading) => heading.level));
  return (
    <div className="print:hidden">
      <Section title={t("wiki.outline.title")}>
        <ul>
          {headings.map((heading) => (
            <li key={heading.index} style={{ paddingLeft: (heading.level - top) * 24 }}>
              <Link
                to="."
                search
                hash={heading.address}
                // The page finds the heading itself, also in a folded part.
                hashScrollIntoView={false}
                preload={false}
                title={heading.text}
                activeOptions={{ includeHash: true }}
                // Also when the address leads there already.
                onClick={(event) => isPlainClick(event) && onJump(heading.index)}
                className="block truncate rounded-sm py-1 text-left text-muted-foreground outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset"
              >
                {heading.text}
              </Link>
            </li>
          ))}
        </ul>
      </Section>
    </div>
  );
}
