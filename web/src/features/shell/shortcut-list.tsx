import { useId, useState } from "react";
import { ShortcutKeys } from "@/components/shortcut-keys";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { t } from "@/i18n";
import {
  characterKeys,
  type ShortcutId,
  shortcutGroups,
  shortcutIds,
  shortcuts,
  shownKeys,
} from "@/lib/shortcuts";
import { fold } from "@/lib/text";

type Opener = () => void;

let opener: Opener = () => {};

/** Shows every keyboard shortcut, as "?" does. */
export function openShortcuts() {
  opener();
}

/** The frame answers openShortcuts for as long as it is on screen. */
export function serveShortcuts(next: Opener): () => void {
  opener = next;
  return () => {
    if (opener === next) opener = () => {};
  };
}

export function ShortcutList({
  open,
  onOpenChange,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        instant
        className="max-h-[min(40rem,calc(100dvh-2rem))] grid-rows-[auto_auto_minmax(0,1fr)_auto] overflow-hidden sm:max-w-lg"
      >
        <Content />
      </DialogContent>
    </Dialog>
  );
}

function Content() {
  const [text, setText] = useState("");
  const switchId = useId();
  const on = characterKeys.use();
  const words = fold(text).split(/\s+/).filter(Boolean);
  const matches = (id: ShortcutId) => {
    const group = t(`shortcuts.group.${shortcuts[id].group}`);
    const keys = shownKeys(id, t("shortcuts.space")).join(" ");
    const content = fold(`${group} ${t(`shortcuts.${id}`)} ${keys}`);
    return words.every((word) => content.includes(word));
  };
  const groups = shortcutGroups
    .map((group) => ({
      group,
      ids: shortcutIds.filter((id) => shortcuts[id].group === group && matches(id)),
    }))
    .filter(({ ids }) => ids.length > 0);

  return (
    <>
      <DialogHeader>
        <DialogTitle>{t("shortcuts.title")}</DialogTitle>
        <DialogDescription className="sr-only">{t("shortcuts.description")}</DialogDescription>
      </DialogHeader>
      <Input
        type="search"
        value={text}
        placeholder={t("shortcuts.search")}
        aria-label={t("shortcuts.search")}
        onChange={(event) => setText(event.target.value)}
      />
      {/* Focusable, so that the arrow keys can scroll it. */}
      <section
        aria-label={t("shortcuts.title")}
        // biome-ignore lint/a11y/noNoninteractiveTabindex: a scrolling region needs the keyboard
        tabIndex={0}
        className="-mx-(--gutter) grid content-start gap-5 overflow-y-auto px-(--gutter) outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset"
      >
        {groups.map(({ group, ids }) => (
          <div key={group}>
            <h3 className="pb-1 font-medium">{t(`shortcuts.group.${group}`)}</h3>
            <dl className="divide-y">
              {ids.map((id) => (
                <div key={id} className="flex min-h-8 items-center justify-between gap-4 py-1">
                  <dt className="text-muted-foreground">{t(`shortcuts.${id}`)}</dt>
                  <dd>
                    <ShortcutKeys id={id} always />
                  </dd>
                </div>
              ))}
            </dl>
          </div>
        ))}
        {groups.length === 0 && (
          <p role="status" className="py-6 text-center text-muted-foreground">
            {t("shortcuts.none")}
          </p>
        )}
      </section>
      <div className="flex items-center justify-between gap-4 border-t pt-4">
        <div>
          <label htmlFor={switchId} className="font-medium">
            {t("shortcuts.character")}
          </label>
          <p id={`${switchId}-hint`} className="text-muted-foreground text-xs">
            {t("shortcuts.characterHint")}
          </p>
        </div>
        <Switch
          id={switchId}
          aria-describedby={`${switchId}-hint`}
          checked={on}
          onCheckedChange={characterKeys.set}
        />
      </div>
    </>
  );
}
