import { type FormEvent, useState } from "react";
import type { PageNode } from "@/api/types";
import { useMovePage, usePages, useSpaces } from "@/api/wiki";
import { LabeledChoice } from "@/components/choice";
import { FormError } from "@/components/error-state";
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
import { t } from "@/i18n";
import { useWiki } from "./space";
import { buildTree, flatten, isWithin } from "./tree-data";

const top = "top";
const last = "last";
const first = "first";

/** Moving a page with the keyboard: wiki, parent and position. */
export function MoveDialog({ page, onClose }: { page: PageNode | null; onClose: () => void }) {
  return (
    <Dialog open={page !== null} onOpenChange={(open) => !open && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("wiki.move.title")}</DialogTitle>
          <DialogDescription>
            {t("wiki.move.description", { title: page?.title ?? "" })}
          </DialogDescription>
        </DialogHeader>
        {page && <MoveForm page={page} onClose={onClose} />}
      </DialogContent>
    </Dialog>
  );
}

function MoveForm({ page, onClose }: { page: PageNode; onClose: () => void }) {
  const wiki = useWiki();
  const spaces = useSpaces(wiki.workspaceId);
  const [spaceId, setSpaceId] = useState(page.space_id);
  const [parent, setParent] = useState(page.parent_id ?? top);
  const [position, setPosition] = useState(last);
  const pages = usePages(spaceId);
  const move = useMovePage();

  const list = pages.data ?? [];
  // A page moved below a public one can become public without a switch of its own, so say it first.
  const covers = (space: string, below: PageNode | undefined) =>
    spaces.data?.find((item) => item.id === space)?.public_wiki === true ||
    below?.public_below === true;
  const own = usePages(page.space_id).data ?? [];
  const becomesPublic =
    covers(
      spaceId,
      list.find((item) => item.id === parent),
    ) &&
    !covers(
      page.space_id,
      own.find((item) => item.id === page.parent_id),
    ) &&
    own.some((item) => !item.is_public && isWithin(own, item.id, page.id));
  const parents = flatten(buildTree(list)).filter((item) => !isWithin(list, item.page.id, page.id));
  const parentId = parent === top ? null : parent;
  const siblings = list.filter((item) => item.parent_id === parentId && item.id !== page.id);

  const submit = (event: FormEvent) => {
    event.preventDefault();
    const after = position === last ? undefined : position === first ? "" : position;
    move.mutate(
      {
        id: page.id,
        space_id: spaceId === page.space_id ? undefined : spaceId,
        parent_id: parentId ?? "",
        after_id: after,
      },
      { onSuccess: onClose },
    );
  };

  return (
    <form onSubmit={submit} className="contents">
      <DialogBody>
        <LabeledChoice
          label={t("wiki.move.space")}
          value={spaceId}
          onChange={(value) => {
            setSpaceId(value);
            setParent(top);
            setPosition(last);
          }}
          options={(spaces.data ?? []).map((space) => ({ value: space.id, label: space.name }))}
        />
        <LabeledChoice
          label={t("wiki.move.parent")}
          value={parent}
          onChange={(value) => {
            setParent(value);
            setPosition(last);
          }}
          options={[
            { value: top, label: t("wiki.move.topLevel") },
            ...parents.map((item) => ({
              value: item.page.id,
              label: `${"– ".repeat(item.depth)}${item.page.title}`,
            })),
          ]}
        />
        <LabeledChoice
          label={t("wiki.move.position")}
          value={position}
          onChange={setPosition}
          options={[
            { value: last, label: t("wiki.move.last") },
            { value: first, label: t("wiki.move.first") },
            ...siblings.map((item) => ({
              value: item.id,
              label: t("wiki.move.after", { title: item.title }),
            })),
          ]}
        />
        {becomesPublic && (
          <p role="alert" className="font-medium">
            {t("wiki.move.becomesPublic")}
          </p>
        )}
      </DialogBody>
      <FormError error={spaces.error ?? pages.error ?? move.error} />
      <DialogFooter>
        <Button type="button" variant="outline" onClick={onClose}>
          {t("common.cancel")}
        </Button>
        <Button type="submit" pending={move.isPending} disabled={pages.isPending}>
          {t("wiki.move.submit")}
        </Button>
      </DialogFooter>
    </form>
  );
}
