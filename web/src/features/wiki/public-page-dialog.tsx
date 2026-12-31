import { Link } from "@tanstack/react-router";
import { Eye } from "lucide-react";
import { useState } from "react";
import type { Page, PageNode, PageVisitors } from "@/api/types";
import { usePage, usePages, useSetPagePublic } from "@/api/wiki";
import { ErrorState, FormError } from "@/components/error-state";
import { Line, Loading } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { CopyField, SwitchRow } from "@/features/settings/components/form";
import { t } from "@/i18n";
import { usePageLink, useWiki } from "./space";
import { buildTree, flatten, type TreeNode } from "./tree-data";

/** The switch that lets people without an account read one page. Only for who may turn it. */
export function PublicPageDialog({
  page,
  onClose,
}: {
  page: PageNode | null;
  onClose: () => void;
}) {
  return (
    <Dialog open={page !== null} onOpenChange={(open) => !open && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("wiki.public.page.title")}</DialogTitle>
          <DialogDescription>
            {t("wiki.public.page.description", { title: page?.title ?? "" })}
          </DialogDescription>
        </DialogHeader>
        {page && <Switches id={page.id} onClose={onClose} />}
      </DialogContent>
    </Dialog>
  );
}

function findNode(nodes: TreeNode[], id: string): TreeNode | undefined {
  for (const node of nodes) {
    const found = node.page.id === id ? node : findNode(node.children, id);
    if (found) return found;
  }
  return undefined;
}

/** What visitors could read of a page and of the pages below it: what is published. */
function published(pages: PageNode[]) {
  return pages.filter((item) => item.state === "published" && item.archived_at === null);
}

function Switches({ id, onClose }: { id: string; onClose: () => void }) {
  const wiki = useWiki();
  const page = usePage(id);
  // With the archived ones, so that nothing between a page and those below it is missing.
  const pages = usePages(wiki.spaceId, true);
  const error = page.error ?? pages.error;

  if (!page.data?.public || !pages.data) {
    return (
      <DialogBody>
        {error ? (
          <ErrorState
            error={error}
            onRetry={() => void Promise.all([page.refetch(), pages.refetch()])}
          />
        ) : (
          <Loading className="grid gap-3 py-2">
            <Line width="80%" />
            <Line width="60%" />
          </Loading>
        )}
      </DialogBody>
    );
  }
  return <Form page={page.data} visitors={page.data.public} pages={pages.data} onClose={onClose} />;
}

interface FormProps {
  page: Page;
  visitors: PageVisitors;
  pages: PageNode[];
  onClose: () => void;
}

function Form({ page, visitors, pages, onClose }: FormProps) {
  const wiki = useWiki();
  const set = useSetPagePublic(page.id);
  const on = visitors.own !== null;
  // Before the page is switched on, this is only a choice.
  const [chosen, setChosen] = useState(false);
  const withChildren = visitors.own ? visitors.own.with_children : chosen;

  const node = findNode(buildTree(pages), page.id);
  const branch = node ? flatten([node]).map((item) => item.page) : [];
  const alone = published(branch.slice(0, 1));
  const all = published(branch);
  const shown = withChildren ? all : alone;
  const html = shown.filter((item) => item.kind === "html").length;
  const amount = t(on ? "wiki.public.readable" : "wiki.public.becomes", { count: shown.length });
  // A draft has no page for visitors yet, so its preview starts where the wiki starts.
  const preview =
    page.state === "published" && page.archived_at === null
      ? ({
          to: "/preview/wiki/$spaceId/pages/$pageId",
          params: { spaceId: wiki.spaceId, pageId: page.id },
        } as const)
      : ({ to: "/preview/wiki/$spaceId", params: { spaceId: wiki.spaceId } } as const);

  return (
    <>
      <DialogBody className="gap-3">
        {visitors.wiki && <WholeWiki />}
        {visitors.above && <Above above={visitors.above} onFollow={onClose} />}
        <SwitchRow
          label={t("wiki.public.page.switch")}
          checked={on}
          disabled={set.isPending}
          onChange={(next) => set.mutate({ public: next, with_children: next && withChildren })}
        />
        <SwitchRow
          label={t("wiki.public.page.children")}
          description={t("wiki.public.page.childrenHint", { count: all.length })}
          checked={withChildren}
          disabled={set.isPending}
          onChange={(next) => {
            if (on) set.mutate({ public: true, with_children: next });
            else setChosen(next);
          }}
        />
        <p className="font-medium">
          {html > 0 ? `${amount} ${t("wiki.public.htmlCount", { count: html })}` : amount}
        </p>
        {page.state === "draft" && <p>{t("wiki.public.page.draft")}</p>}
        {page.archived_at !== null && <p>{t("wiki.public.page.archived")}</p>}
        <p className="text-muted-foreground">{t("wiki.public.page.hidden")}</p>
        <p className="text-muted-foreground">{t("wiki.public.unfiltered")}</p>
        <Button variant="outline" size="sm" asChild className="shrink-0 self-start">
          <Link
            {...preview}
            search={{ with_page: page.id, with_children: withChildren || undefined }}
          >
            <Eye aria-hidden="true" />
            {t("wiki.public.previewOpen")}
          </Link>
        </Button>
        {(on || visitors.readable) && (
          <CopyField
            label={t("wiki.public.address")}
            value={`${window.location.origin}/public/spaces/${wiki.spaceId}/pages/${page.id}`}
          />
        )}
        <FormError error={set.error} />
      </DialogBody>
      <DialogFooter>
        <Button type="button" variant="outline" onClick={onClose}>
          {t("common.close")}
        </Button>
      </DialogFooter>
    </>
  );
}

const linkClass =
  "rounded-sm underline underline-offset-4 outline-none focus-visible:ring-2 focus-visible:ring-ring";

/** The switch of the whole wiki is in the settings of its project or workspace. */
function WholeWiki() {
  const { slug, projectKey } = useWiki();
  return (
    <p>
      {t("wiki.public.page.wholeWiki")}{" "}
      <Link
        {...(projectKey
          ? ({
              to: "/settings/w/$slug/p/$projectKey/access",
              params: { slug, projectKey },
            } as const)
          : ({ to: "/settings/w/$slug/general", params: { slug } } as const))}
        className={linkClass}
      >
        {t("wiki.public.page.wikiSettings")}
      </Link>
    </p>
  );
}

function Above({
  above,
  onFollow,
}: {
  above: NonNullable<PageVisitors["above"]>;
  onFollow: () => void;
}) {
  const link = usePageLink();
  if (above.id === null) return <p>{t("wiki.public.page.aboveHidden")}</p>;
  return (
    <p>
      {t("wiki.public.page.above")}{" "}
      <Link {...link(above.id)} onClick={onFollow} className={linkClass}>
        {above.title}
      </Link>
    </p>
  );
}
