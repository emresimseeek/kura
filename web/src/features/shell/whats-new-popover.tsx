import { Link } from "@tanstack/react-router";
import { type RefObject, useEffect, useRef, useState } from "react";
import { useAccount } from "@/api/account";
import { useMarkNewsSeen, useReleaseNews } from "@/api/news";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { Popover, PopoverAnchor, PopoverContent } from "@/components/ui/popover";
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from "@/components/ui/sheet";
import { t, useLocale } from "@/i18n";
import { NewsEntryList, NewsSkeleton } from "./whats-new-list";

interface WhatsNewPopoverProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  slug: string;
  anchorRef: RefObject<HTMLButtonElement | null>;
}

const mobileQuery = "(max-width: 767px)";

function useIsMobile() {
  const [mobile, setMobile] = useState(() =>
    typeof window !== "undefined" ? window.matchMedia(mobileQuery).matches : false,
  );
  useEffect(() => {
    const media = window.matchMedia(mobileQuery);
    const update = () => setMobile(media.matches);
    media.addEventListener("change", update);
    return () => media.removeEventListener("change", update);
  }, []);
  return mobile;
}

export default function WhatsNewPopover({
  open,
  onOpenChange,
  slug,
  anchorRef,
}: WhatsNewPopoverProps) {
  const account = useAccount();
  const locale = useLocale();
  const isMobile = useIsMobile();
  const news = useReleaseNews(locale, open);
  const markSeen = useMarkNewsSeen();
  const markedRef = useRef(false);

  useEffect(() => {
    if (!open) {
      markedRef.current = false;
      return;
    }
    if (account.has_unseen_news && !markedRef.current) {
      markedRef.current = true;
      markSeen.mutate();
    }
  }, [open, account.has_unseen_news, markSeen]);

  const items = news.data?.items.slice(0, 3) ?? [];

  const body = (
    <div className="min-h-0 flex-1 overflow-y-auto">
      {news.isPending && <NewsSkeleton rows={3} compact />}
      {news.isError && (
        <ErrorState error={news.error} onRetry={() => void news.refetch()} className="px-5 py-8" />
      )}
      {news.data && items.length === 0 && (
        <EmptyState
          title={t("common.news.emptyTitle")}
          description={t("common.news.emptyDescription")}
          className="px-5 py-8"
        />
      )}
      {items.length > 0 && <NewsEntryList items={items} locale={locale} compact />}
    </div>
  );

  const footer = (
    <div className="flex shrink-0 items-center justify-end border-t px-5 py-2.5">
      <Link
        to="/w/$slug/whats-new"
        params={{ slug }}
        onClick={() => onOpenChange(false)}
        className="flex min-h-8 items-center rounded-sm font-medium text-primary text-sm underline underline-offset-4 outline-none hover:text-primary/80 focus-visible:ring-2 focus-visible:ring-ring pointer-coarse:min-h-11"
      >
        {t("common.news.seeAll")}
      </Link>
    </div>
  );

  if (isMobile) {
    return (
      <Sheet open={open} onOpenChange={onOpenChange}>
        <SheetContent
          side="bottom"
          className="flex max-h-[85dvh] flex-col gap-0 overflow-hidden rounded-t-xl p-0"
        >
          <SheetHeader className="shrink-0 border-b px-5 py-3.5 pr-12 text-left">
            <SheetTitle className="font-semibold text-[15px]">
              {t("common.nav.whatsNew")}
            </SheetTitle>
            <SheetDescription className="sr-only">{t("common.nav.whatsNew")}</SheetDescription>
          </SheetHeader>
          {body}
          {footer}
        </SheetContent>
      </Sheet>
    );
  }

  return (
    <Popover open={open} onOpenChange={onOpenChange}>
      <PopoverAnchor virtualRef={anchorRef} />
      <PopoverContent
        side="right"
        align="end"
        sideOffset={8}
        aria-label={t("common.nav.whatsNew")}
        className="flex w-[27rem] max-w-[calc(100vw-1rem)] flex-col gap-0 overflow-hidden p-0"
        onPointerDownOutside={(event) => {
          if (anchorRef.current?.contains(event.target as Node)) event.preventDefault();
        }}
        onFocusOutside={(event) => {
          if (anchorRef.current?.contains(event.target as Node)) event.preventDefault();
        }}
      >
        <div className="shrink-0 border-b px-5 py-3.5">
          <h2 className="font-semibold text-[15px] text-popover-foreground leading-none">
            {t("common.nav.whatsNew")}
          </h2>
        </div>
        {body}
        {footer}
      </PopoverContent>
    </Popover>
  );
}
