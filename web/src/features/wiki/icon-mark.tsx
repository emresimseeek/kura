import type { LucideIcon } from "lucide-react";

/** An icon only, because the row is narrow and the title needs the room. */
export function IconMark({ icon: Icon, label }: { icon: LucideIcon; label: string }) {
  return (
    <span title={label} className="flex h-5 shrink-0 items-center text-muted-foreground">
      <Icon aria-hidden="true" className="size-3.5" />
      <span className="sr-only">{label}</span>
    </span>
  );
}
