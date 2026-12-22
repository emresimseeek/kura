import { useLocation } from "@tanstack/react-router";
import { type RefObject, useEffect, useRef } from "react";
import { toast } from "sonner";
import { showHeading } from "@/components/editor/headings";
import { t } from "@/i18n";
import { copyText } from "@/lib/clipboard";
import { type Heading, headingsOf } from "./outline";

interface HeadingLinks {
  /** Those that a list can show. */
  headings: Heading[];
  jumpTo: (index: number) => void;
  /** Copies the address of a heading. It stays right when the page moves to another project. */
  copyLink: (index: number) => void;
  /** To be called when the text is on the screen. */
  onReady: () => void;
}

/** Links to the headings of a page: those in its address, in its outline and beside the headings. */
export function useHeadingLinks(
  pageId: string,
  text: string,
  content: RefObject<HTMLElement | null>,
): HeadingLinks {
  const hash = useLocation({ select: (location) => location.hash });
  const headings = headingsOf(text);
  const ready = useRef(false);
  const shown = useRef("");

  const jumpTo = (index: number) => showHeading(content.current, index);

  // Once for each address. The editor also gets ready again later, for example after a conflict.
  const showAddress = () => {
    if (!ready.current || shown.current === hash) return;
    shown.current = hash;
    const heading = headings.find(({ address }) => address === hash);
    if (heading) jumpTo(heading.index);
  };
  const latest = useRef(showAddress);
  useEffect(() => {
    latest.current = showAddress;
  });
  // biome-ignore lint/correctness/useExhaustiveDependencies: only a new address leads somewhere.
  useEffect(() => latest.current(), [hash]);

  return {
    headings: headings.filter((heading) => heading.text !== ""),
    jumpTo,
    copyLink: (index) => {
      const heading = headings[index];
      if (!heading) return;
      void copyText(`${window.location.origin}/p/${pageId}#${heading.address}`).then((copied) => {
        if (copied) toast.success(t("issues.action.linkCopied"));
        else toast.error(t("common.copyFailed"));
      });
    },
    onReady: () => {
      ready.current = true;
      latest.current();
    },
  };
}
