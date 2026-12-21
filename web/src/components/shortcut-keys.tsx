import { Fragment } from "react";
import { Kbd } from "@/components/ui/kbd";
import { t } from "@/i18n";
import { characterKeys, isCharacterKey, type ShortcutId, shownKeys } from "@/lib/shortcuts";
import { cn } from "@/lib/utils";

interface ShortcutKeysProps {
  id: ShortcutId;
  /** Hides the keys from screen readers, next to a control that names them in aria-keyshortcuts. */
  decorative?: boolean;
  /** Shows the keys also when they are switched off or the device has no keyboard of its own. */
  always?: boolean;
  className?: string;
}

/** The keys of a shortcut, for menus, tooltips and search results. */
export function ShortcutKeys({ id, decorative, always = false, className }: ShortcutKeysProps) {
  const characters = characterKeys.use();
  if (!always && !characters && isCharacterKey(id)) return null;
  return (
    <span
      aria-hidden={decorative}
      className={cn(
        "inline-flex shrink-0 items-center gap-1 text-xs",
        !always && "pointer-coarse:hidden",
        className,
      )}
    >
      {shownKeys(id, t("shortcuts.space")).map((press, index) => (
        <Fragment key={press}>
          {index > 0 && <span className="text-muted-foreground">{t("shortcuts.sequence")}</span>}
          <Kbd>{press}</Kbd>
        </Fragment>
      ))}
    </span>
  );
}
