import { useQuery } from "@tanstack/react-query";
import { Link, Navigate } from "@tanstack/react-router";
import { ListTree } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { isApiError } from "@/api/client";
import { type PreviewMark, publicPageQuery, publicPagesQuery } from "@/api/public";
import type { PublicPageNode, PublicWikiPage } from "@/api/types";
import { Markdown } from "@/components/editor";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { ScrollArea, SplitPage } from "@/components/layout";
import { RelativeTime } from "@/components/relative-time";
import { Button } from "@/components/ui/button";
import { focusContent } from "@/components/ui/return-focus";
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from "@/components/ui/sheet";
import { PublicPage } from "@/features/planning/skeletons";
import {
  pageColumnClass,
  statusLineClass,
  statusTextClass,
  statusWrapClass,
  treeButtonClass,
  treeHeadClass,
  treeListClass,
  treeNavClass,
  treeRowClass,
} from "@/features/wiki/measures";
import { OutlineList } from "@/features/wiki/outline-list";
import { PageIcon } from "@/features/wiki/page-icon";
import { PageSkeleton } from "@/features/wiki/skeletons";
import { TreeColumn } from "@/features/wiki/tree-column";
import { useHeadingLinks } from "@/features/wiki/use-heading-links";
import { useDocumentTitle } from "@/hooks/use-document-title";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { wikiShow } from "./address";
import { NotPublic, VisitorHeader } from "./frame";
import { HtmlView } from "./html-view";
import { VisitorScreenSkeleton } from "./skeletons";

interface Wiki {
  spaceId: string;
  /** Shows the wiki to who may switch it on, as a visitor would get it. */
  preview: boolean;
  /** For a preview of the switch of one page. */
  mark?: PreviewMark;
}

/** Link props of a page of the wiki. */
function pageLink({ spaceId, preview, mark }: Wiki, pageId: string) {
  const params = { spaceId, pageId };
  return preview
    ? ({ to: "/preview/wiki/$spaceId/pages/$pageId", params, search: mark ?? {} } as const)
    : ({ to: "/public/spaces/$spaceId/pages/$pageId", params } as const);
}

/** A wiki for reading without an account. */
export function VisitorWiki({ spaceId, preview, mark, pageId }: Wiki & { pageId?: string }) {
  const tree = useQuery(publicPagesQuery(spaceId, preview, mark));
  // The drawer belongs to the page it was opened on, so following a link closes it.
  const [drawer, setDrawer] = useState<string | null>(null);
  const here = pageId ?? "";
  const open = tree.data?.items.find((page) => page.id === pageId);
  useDocumentTitle(open?.title ?? tree.data?.space.name ?? "");
  const back = pageId ? `/p/${pageId}` : undefined;

  if (tree.isPending) return <VisitorScreenSkeleton />;
  if (!tree.data) {
    return (
      <PublicPage>
        <VisitorHeader back={back} />
        {isApiError(tree.error, "not_found") ? (
          <NotPublic title={t("wiki.public.missingWiki")} back={back} />
        ) : (
          <ErrorState error={tree.error} onRetry={() => void tree.refetch()} />
        )}
      </PublicPage>
    );
  }

  const wiki = { spaceId, preview, mark };
  // Where only single pages are public, the server does not say what the wiki is called. One such
  // page stands alone, without a list of pages.
  const name = tree.data.space.name || undefined;
  const alone = name === undefined && tree.data.items.length === 1;
  const list = <Tree wiki={wiki} pages={tree.data.items} currentId={pageId} />;
  return (
    <PublicPage>
      <VisitorHeader title={name} heading={pageId === undefined} back={back} preview={preview}>
        {pageId && !alone && (
          <Button
            variant="ghost"
            size="sm"
            className={treeButtonClass}
            onClick={() => setDrawer(here)}
          >
            <ListTree aria-hidden="true" />
            <span className="@max-xl:sr-only">{t("wiki.tree.title")}</span>
          </Button>
        )}
      </VisitorHeader>
      <div className="flex min-h-0 flex-1">
        {!alone && <TreeColumn withPage={pageId !== undefined}>{list}</TreeColumn>}
        <div className={pageColumnClass(alone || pageId !== undefined)}>
          {pageId ? (
            <Page key={`${pageId}:${mark?.with_page}`} wiki={wiki} pageId={pageId} />
          ) : (
            <Start wiki={wiki} pages={tree.data.items} alone={alone} />
          )}
        </div>
      </div>
      <Sheet open={drawer === here} onOpenChange={(open) => setDrawer(open ? here : null)}>
        <SheetContent
          side="left"
          showCloseButton={false}
          className="w-72 gap-0 p-0"
          onOpenAutoFocus={focusContent}
        >
          <SheetHeader className="sr-only">
            <SheetTitle>{t("wiki.tree.title")}</SheetTitle>
            <SheetDescription>{t("wiki.tree.title")}</SheetDescription>
          </SheetHeader>
          {list}
        </SheetContent>
      </Sheet>
    </PublicPage>
  );
}

/** Beside the list the wiki starts with its first page. On a phone the list is the start. */
function Start({ wiki, pages, alone }: { wiki: Wiki; pages: PublicPageNode[]; alone: boolean }) {
  const beside = window.matchMedia("(min-width: 64rem)").matches;
  const first = pages.find((page) => page.parent_id === null);
  return (alone || beside) && first ? <Navigate {...pageLink(wiki, first.id)} replace /> : null;
}

function Tree({
  wiki,
  pages,
  currentId,
}: {
  wiki: Wiki;
  pages: PublicPageNode[];
  currentId?: string;
}) {
  // The pages below each page. The server sends them in their order.
  const below = useMemo(() => {
    const found = new Map<string | null, PublicPageNode[]>();
    for (const page of pages) {
      const beside = found.get(page.parent_id);
      if (beside) beside.push(page);
      else found.set(page.parent_id, [page]);
    }
    return found;
  }, [pages]);
  const branch = (parent: string | null) => (
    <ul className={parent === null ? treeListClass : "grid grid-cols-1 gap-px pl-4"}>
      {below.get(parent)?.map((page) => (
        <li key={page.id}>
          <Link
            {...pageLink(wiki, page.id)}
            aria-current={page.id === currentId ? "page" : undefined}
            className={cn(
              treeRowClass,
              "gap-2 px-2 outline-none hover:bg-muted/60 focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset",
              page.id === currentId && "bg-muted font-medium",
            )}
          >
            <PageIcon icon={page.icon} />
            <span className="truncate" title={page.title}>
              {page.title}
            </span>
          </Link>
          {below.has(page.id) && branch(page.id)}
        </li>
      ))}
    </ul>
  );
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div data-edges="" className={treeHeadClass}>
        <h2 className="min-w-0 flex-1 truncate font-medium">{t("wiki.tree.title")}</h2>
      </div>
      <ScrollArea tabIndex={-1}>
        <nav aria-label={t("wiki.tree.title")} data-edges="" className={treeNavClass}>
          {pages.length === 0 ? <EmptyState title={t("wiki.tree.empty")} /> : branch(null)}
        </nav>
      </ScrollArea>
    </div>
  );
}

function Page({ wiki, pageId }: { wiki: Wiki; pageId: string }) {
  const page = useQuery(publicPageQuery(wiki.spaceId, pageId, wiki.preview, wiki.mark));
  if (page.data) return <Text page={page.data} preview={wiki.preview} mark={wiki.mark} />;
  if (page.isPending) return <PageSkeleton />;
  return isApiError(page.error, "not_found") ? (
    <NotPublic title={t("wiki.public.missingPage")} back={`/p/${pageId}`} />
  ) : (
    <ErrorState error={page.error} onRetry={() => void page.refetch()} />
  );
}

function Text({ page, preview, mark }: Pick<Wiki, "preview" | "mark"> & { page: PublicWikiPage }) {
  const content = useRef<HTMLDivElement>(null);
  const { headings, jumpTo, onReady } = useHeadingLinks(page.id, page.body, content);
  const show = useMemo(
    () => wikiShow(page.space_id, page.id, preview, mark),
    [page.space_id, page.id, preview, mark],
  );
  // biome-ignore lint/correctness/useExhaustiveDependencies: once is enough.
  useEffect(() => onReady(), []);

  return (
    <SplitPage
      sideWhenWide
      side={headings.length > 0 && <OutlineList headings={headings} onJump={jumpTo} />}
    >
      <div className="min-w-0">
        <div className="flex items-start">
          <PageIcon icon={page.icon} className="mt-2 mr-2" />
          <h1 className="min-w-0 flex-1 break-words py-0.5 font-semibold text-lg">{page.title}</h1>
        </div>
        <div className={statusLineClass}>
          <div className={cn(statusTextClass, statusWrapClass)}>
            <span className="min-w-0 truncate">
              {t("wiki.page.updatedBy", { name: page.author_name || t("common.unknownUser") })}{" "}
              <RelativeTime value={page.updated_at} />
            </span>
            {/* It answers only while the wiki is public. */}
            {!preview && page.markdown_url && (
              <a
                href={page.markdown_url}
                target="_blank"
                rel="noopener"
                className="shrink-0 rounded-sm underline underline-offset-4 outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring"
              >
                {t("wiki.public.markdown")}
              </a>
            )}
          </div>
        </div>
        <div ref={content}>
          {page.kind === "html" ? (
            <HtmlView page={page} preview={preview} />
          ) : page.body ? (
            <Markdown value={page.body} show={show} />
          ) : (
            <p className="text-muted-foreground">{t("wiki.page.noText")}</p>
          )}
        </div>
      </div>
    </SplitPage>
  );
}
