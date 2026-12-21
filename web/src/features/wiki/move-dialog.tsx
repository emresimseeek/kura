import { type FormEvent, useId, useState } from "react";
import type { PageNode } from "@/api/types";
import { useMovePage, usePages, useSpaces } from "@/api/wiki";
import { FormError } from "@/components/error-state";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Label } from "@/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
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
    <form onSubmit={submit} className="grid gap-4">
      <Choice
        label={t("wiki.move.space")}
        value={spaceId}
        onChange={(value) => {
          setSpaceId(value);
          setParent(top);
          setPosition(last);
        }}
        options={(spaces.data ?? []).map((space) => ({ value: space.id, label: space.name }))}
      />
      <Choice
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
      <Choice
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

interface ChoiceProps {
  label: string;
  value: string;
  onChange: (value: string) => void;
  options: { value: string; label: string }[];
}

function Choice({ label, value, onChange, options }: ChoiceProps) {
  const id = useId();
  return (
    <div className="grid gap-2">
      <Label htmlFor={id}>{label}</Label>
      <Select value={value} onValueChange={onChange}>
        <SelectTrigger id={id} className="w-full">
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          {options.map((option) => (
            <SelectItem key={option.value} value={option.value}>
              {option.label}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
    </div>
  );
}
