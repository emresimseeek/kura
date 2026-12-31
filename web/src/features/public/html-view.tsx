import { useCallback, useRef } from "react";
import { htmlPageUrl } from "@/api/client";
import type { PublicWikiPage } from "@/api/types";
import { HtmlPageLinks } from "@/features/wiki/html-links";
import { useDark } from "@/lib/theme";

const stay = () => {};

/** An HTML page in the same sandbox as for readers with an account. */
export function HtmlView({ page, preview }: { page: PublicWikiPage; preview: boolean }) {
  const dark = useDark();
  const frame = useRef<HTMLIFrameElement>(null);
  const frames = useCallback(() => [frame.current], []);
  return (
    <>
      <iframe
        ref={frame}
        // Safari tells a page only when it loads whether it stands on a dark ground.
        key={String(dark)}
        // While the wiki is off, only the route with a sign-in has the page. It sends the same.
        src={preview ? htmlPageUrl(page.id) : page.html_url}
        title={page.title}
        sandbox="allow-scripts"
        referrerPolicy="no-referrer"
        className="block h-[75vh] min-h-[360px] w-full rounded-lg border border-border bg-card"
      />
      <HtmlPageLinks frames={frames} onLeave={stay} />
    </>
  );
}
