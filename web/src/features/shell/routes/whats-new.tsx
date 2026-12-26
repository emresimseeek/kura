import { Sparkles } from "lucide-react";
import { useEffect, useRef } from "react";
import { useAccount } from "@/api/account";
import { useMarkNewsSeen, useReleaseNews } from "@/api/news";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { ScrollArea } from "@/components/layout";
import { t, useLocale } from "@/i18n";
import { TopBar } from "../top-bar";
import { NewsEntryList, NewsSkeleton } from "../whats-new-list";

export default function WhatsNewRoute() {
  const account = useAccount();
  const locale = useLocale();
  const news = useReleaseNews(locale);
  const markSeen = useMarkNewsSeen();
  const markedRef = useRef(false);

  useEffect(() => {
    if (account.has_unseen_news && !markedRef.current) {
      markedRef.current = true;
      markSeen.mutate();
    }
  }, [account.has_unseen_news, markSeen]);

  const items = news.data?.items ?? [];

  return (
    <>
      <TopBar title={t("common.nav.whatsNew")} />
      <ScrollArea tabIndex={-1} className="pb-(--gutter)">
        <div className="max-w-3xl px-(--gutter) py-6">
          {news.isPending && <NewsSkeleton rows={4} />}
          {news.isError && <ErrorState error={news.error} onRetry={() => void news.refetch()} />}
          {news.data && items.length === 0 && (
            <EmptyState
              icon={Sparkles}
              title={t("common.news.emptyTitle")}
              description={t("common.news.emptyDescription")}
            />
          )}
          {items.length > 0 && <NewsEntryList items={items} locale={locale} />}
        </div>
      </ScrollArea>
    </>
  );
}
