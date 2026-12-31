import { Link } from "@tanstack/react-router";
import { Globe } from "lucide-react";
import { t } from "@/i18n";
import { useWiki } from "./space";

/**
 * Says to readers with an account that everyone can read this, and leads to what others see. With a
 * page, put it only where visitors can read that page. Without one it is about the whole wiki.
 */
export function PublicMark({ pageId }: { pageId?: string }) {
  const { isPublic, spaceId } = useWiki();
  if (!pageId && !isPublic) return null;
  return (
    <Link
      {...(pageId
        ? { to: "/public/spaces/$spaceId/pages/$pageId", params: { spaceId, pageId } }
        : { to: "/public/spaces/$spaceId", params: { spaceId } })}
      data-slot="badge"
      title={t("wiki.public.markHint")}
      className="flex h-5 shrink-0 items-center gap-1 rounded-md border px-1.5 text-foreground text-xs outline-none hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring"
    >
      <Globe aria-hidden="true" className="size-3" />
      {t("wiki.public.mark")}
    </Link>
  );
}
