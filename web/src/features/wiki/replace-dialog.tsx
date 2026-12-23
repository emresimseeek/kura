import { CircleSlash } from "lucide-react";
import { useState } from "react";
import { useSearchResults } from "@/api/planning";
import type { PageNode } from "@/api/types";
import { usePages, useUpdatePage } from "@/api/wiki";
import { FormError } from "@/components/error-state";
import { ListSkeleton } from "@/components/skeletons";
import {
  Command,
  CommandEmpty,
  CommandInput,
  CommandItem,
  CommandList,
} from "@/components/ui/command";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { useActiveItem } from "@/hooks/use-active-item";
import { useDebounced } from "@/hooks/use-debounced";
import { t } from "@/i18n";
import { PageIcon } from "./page-icon";
import { useWiki } from "./space";
import { buildTree, flatten } from "./tree-data";

/** Names the page to read instead of this one, from any wiki of the workspace. */
export function ReplaceDialog({ page, onClose }: { page: PageNode | null; onClose: () => void }) {
  return (
    <Dialog open={page !== null} onOpenChange={(open) => !open && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("wiki.state.replacedBy")}</DialogTitle>
          <DialogDescription>
            {t("wiki.state.replaceDescription", { title: page?.title ?? "" })}
          </DialogDescription>
        </DialogHeader>
        {page && <Pages page={page} onClose={onClose} />}
      </DialogContent>
    </Dialog>
  );
}

const none = "none";

function Pages({ page, onClose }: { page: PageNode; onClose: () => void }) {
  const wiki = useWiki();
  const update = useUpdatePage(page.id, { silent: true });
  const [text, setText] = useState("");
  const q = useDebounced(text.trim());
  // Those of this wiki are likely, so they are there before anything is typed.
  const own = usePages(page.space_id);
  const search = useSearchResults(wiki.workspaceId, { q, kind: "page" });
  const drafts = new Set(own.data?.filter((item) => item.state === "draft").map(({ id }) => id));
  const icons = new Map(own.data?.map((item) => [item.id, item.icon]));

  const source = q ? search : own;
  const listed: { id: string; title: string }[] = q
    ? (search.data ?? [])
    : flatten(buildTree(own.data ?? [])).map((item) => item.page);
  const offered = listed.filter((item) => item.id !== page.id && !drafts.has(item.id));
  const withNone = !q && page.replaced_by !== null;
  const active = useActiveItem([...(withNone ? [none] : []), ...offered.map(({ id }) => id)]);

  const choose = (id: string) => update.mutate({ replaced_by: id }, { onSuccess: onClose });

  return (
    <>
      {/* The field and the rows stand on the edges of the dialog. */}
      <Command
        {...active}
        shouldFilter={false}
        loop
        className="-mx-1 h-auto w-auto rounded-none! p-0"
      >
        <CommandInput
          value={text}
          onValueChange={setText}
          placeholder={t("wiki.state.searchPages")}
          aria-label={t("wiki.state.searchPages")}
        />
        <CommandList className="h-72 max-h-[50dvh] px-1 pt-2">
          {source.isPending && <ListSkeleton rows={4} />}
          {!source.isPending && <CommandEmpty>{t("common.noResults")}</CommandEmpty>}
          {withNone && (
            <CommandItem value={none} onSelect={() => choose("")}>
              <CircleSlash aria-hidden="true" className="text-muted-foreground" />
              {t("wiki.state.replacedByNone")}
            </CommandItem>
          )}
          {offered.map((item) => (
            <CommandItem
              key={item.id}
              value={item.id}
              data-checked={item.id === page.replaced_by?.id}
              onSelect={() => choose(item.id)}
            >
              <PageIcon icon={icons.get(item.id) ?? ""} />
              <span className="truncate">{item.title}</span>
            </CommandItem>
          ))}
        </CommandList>
      </Command>
      <FormError error={source.error ?? update.error} />
    </>
  );
}
