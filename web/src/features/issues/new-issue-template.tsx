import { ChevronDown, LayoutTemplate } from "lucide-react";
import { useId, useState } from "react";
import type { IssueTemplate, LeftOut } from "@/api/types";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { OptionPicker } from "./picker";

/** Something that was left out, with what it is, such as "label bug". A deleted account has no name. */
export const leftOutName = ({ field, name }: LeftOut) =>
  `${t(`issues.leftOut.${field}`)} ${name || t("common.unknownUser")}`;

/** One sentence about all that was left out, or null. */
export const leftOutText = (items: LeftOut[]) =>
  items.length > 0
    ? t("issues.template.leftOut", { names: items.map(leftOutName).join(", ") })
    : null;

/** Chooses what the form is filled with. "" is no template. */
export function TemplatePicker({
  templates,
  value,
  onChange,
}: {
  templates: IssueTemplate[];
  value: IssueTemplate | undefined;
  onChange: (id: string) => void;
}) {
  const name = value?.name ?? t("issues.template.none");
  return (
    <OptionPicker
      label={t("issues.template.label")}
      options={[
        { value: "", label: t("issues.template.none") },
        ...templates.map((item) => ({ value: item.id, label: item.name })),
      ]}
      value={[value?.id ?? ""]}
      onChange={([next = ""]) => onChange(next)}
      trigger={
        <Button
          type="button"
          variant="outline"
          className="min-w-0 border-input font-normal"
          aria-label={`${t("issues.template.label")}: ${name}`}
        >
          <LayoutTemplate aria-hidden="true" className="text-muted-foreground" />
          <span className={cn("truncate", !value && "text-muted-foreground")}>
            {value?.name ?? t("issues.template.label")}
          </span>
        </Button>
      }
    />
  );
}

/** Says how many issues come along. Their titles are behind it. */
export function AlsoCreates({ titles }: { titles: string[] }) {
  const [open, setOpen] = useState(false);
  const id = useId();
  if (titles.length === 0) return null;
  return (
    <div className="shrink-0 text-muted-foreground">
      <Button
        type="button"
        variant="ghost"
        size="sm"
        edge="start"
        aria-expanded={open}
        aria-controls={id}
        className="font-normal text-muted-foreground"
        onClick={() => setOpen(!open)}
      >
        {t("issues.template.alsoCreates", { count: titles.length })}
        <ChevronDown
          aria-hidden="true"
          className={cn(
            "transition-transform duration-(--motion-menu) ease-(--motion-ease)",
            open && "rotate-180",
          )}
        />
      </Button>
      {/* The names of several can be the same, and their order never changes. */}
      <ul id={id} hidden={!open} className="mt-1 max-h-32 overflow-y-auto">
        {titles.map((title, index) => (
          // biome-ignore lint/suspicious/noArrayIndexKey: two titles can be the same
          <li key={index} className="truncate py-0.5">
            {title}
          </li>
        ))}
      </ul>
    </div>
  );
}
