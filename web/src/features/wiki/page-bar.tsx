import { Link } from "@tanstack/react-router";
import { Bell, BellOff, BookUp, History } from "lucide-react";
import type { ReactNode } from "react";
import type { Page, PageNode } from "@/api/types";
import { usePages, useWatchPage } from "@/api/wiki";
import { IconButton } from "@/components/icon-button";
import { ShareButton } from "@/components/share-button";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { TopBar } from "@/features/shell";
import { t } from "@/i18n";
import { wikiName } from "./measures";
import { PageActions } from "./page-actions";
import { usePageLink, useWiki } from "./space";
import { ancestors } from "./tree-data";

/** More pages above than this are folded in the middle of the path. */
const shownParents = 3;

interface PageBarProps {
  page: Page;
  /** Opens the list of pages where it has no place beside the page. */
  treeButton: ReactNode;
  onHistory: () => void;
  /** For a draft that can be published. */
  onPublish?: () => void;
  publishing: boolean;
}

/** The bar of an open page: where the page lies, and what can be done with all of it. */
export function PageBar({ page, treeButton, onHistory, onPublish, publishing }: PageBarProps) {
  const watch = useWatchPage(page.id);
  return (
    <TopBar
      title={page.title}
      heading={false}
      crumbs={usePath(page)}
      actions={
        <>
          {treeButton}
          <IconButton
            label={t(page.watching ? "wiki.page.unwatch" : "wiki.page.watch")}
            pending={watch.isPending}
            onClick={() => watch.mutate(!page.watching)}
          >
            {page.watching ? <Bell aria-hidden="true" /> : <BellOff aria-hidden="true" />}
          </IconButton>
          <IconButton label={t("wiki.history.open")} onClick={onHistory}>
            <History aria-hidden="true" />
          </IconButton>
          <ShareButton path={`/p/${page.id}`} className="bar-extra" />
          {page.deleted_at === null && <PageActions page={page} current size="icon-sm" />}
          {onPublish && (
            // Narrow, the title needs that room more.
            <Button className="@xl:ml-2" pending={publishing} onClick={onPublish}>
              <BookUp aria-hidden="true" className="bar-icon" />
              {t("wiki.page.publish")}
            </Button>
          )}
        </>
      }
    />
  );
}

/**
 * The wiki and the pages above this one. Those in the middle of a long path are folded, on a tablet
 * all but the nearest.
 */
function usePath(page: Page) {
  const wiki = useWiki();
  const link = usePageLink();
  const parents = ancestors(usePages(wiki.spaceId, true).data ?? [], page.id).reverse();
  const last = parents.length - 1;
  const inMiddle = (index: number) =>
    parents.length > shownParents && index > 0 && index < parents.length + 1 - shownParents;

  const steps = parents.flatMap((parent, index) => {
    const className = index < last ? "@max-4xl:hidden" : undefined;
    if (!inMiddle(index)) {
      return [{ id: parent.id, node: <ParentLink page={parent} />, className }];
    }
    const middle = parents.filter((_, at) => inMiddle(at));
    return index === 1 ? [folded("middle", middle, "@max-4xl:hidden")] : [];
  });
  return [
    {
      id: wiki.spaceId,
      node: <Link {...link()}>{wikiName(wiki.projectId !== undefined)}</Link>,
      className: "shrink-0",
    },
    ...(last > 0 ? [folded("all", parents.slice(0, last), "@4xl:hidden")] : []),
    ...steps,
  ];
}

function ParentLink({ page }: { page: PageNode }) {
  const link = usePageLink();
  return (
    <Link {...link(page.id)} title={page.title}>
      {page.title}
    </Link>
  );
}

const folded = (id: string, pages: PageNode[], className: string) => ({
  id,
  node: <FoldedPages pages={pages} />,
  className: `shrink-0 ${className}`,
});

function FoldedPages({ pages }: { pages: PageNode[] }) {
  const link = usePageLink();
  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        aria-label={t("wiki.page.above")}
        className="rounded-sm px-1 outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset"
      >
        …
      </DropdownMenuTrigger>
      <DropdownMenuContent className="w-60">
        {pages.map((page) => (
          <DropdownMenuItem key={page.id} asChild>
            <Link {...link(page.id)}>
              <span className="truncate">{page.title}</span>
            </Link>
          </DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
