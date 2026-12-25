import { Plus } from "lucide-react";
import { type ReactElement, type ReactNode, useState } from "react";
import {
  Command,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
} from "@/components/ui/command";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { type PopupProps, usePopup } from "@/hooks/use-popup";
import { t } from "@/i18n";
import { commandFilter, fold } from "@/lib/text";
import { cn } from "@/lib/utils";

export interface Option {
  value: string;
  label: string;
  icon?: ReactNode;
  group?: string;
}

interface OptionPickerProps extends PopupProps {
  /** What is chosen, for example "Status". Names the list for screen readers. */
  label: string;
  options: Option[];
  value: string[];
  /** The list stays open and every option can be switched on and off. */
  multiple?: boolean;
  onChange: (next: string[]) => void;
  /** Offers to create what was typed when nothing has that name. */
  onCreate?: (text: string) => void;
  /** Says what to do while there is nothing to choose from. */
  emptyText?: string;
  /** The list is as wide as the button, for long names. */
  wide?: boolean;
  /** The button that opens the list. It must accept a ref and click props. */
  trigger: ReactElement;
}

export function OptionPicker({
  trigger,
  label,
  wide,
  defaultOpen,
  onOpenChange,
  ...content
}: OptionPickerProps) {
  const { open, setOpen, instant } = usePopup({ defaultOpen, onOpenChange });
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>{trigger}</PopoverTrigger>
      <PopoverContent
        align="start"
        instant={instant}
        className={cn("p-0", wide ? "w-(--radix-popover-trigger-width)" : "w-60")}
        aria-label={label}
      >
        <OptionList {...content} label={label} onDone={() => setOpen(false)} />
      </PopoverContent>
    </Popover>
  );
}

/** The list without the button, for menus that already are open. */
export function OptionList({
  label,
  options,
  value,
  multiple = false,
  onChange,
  onCreate,
  emptyText,
  onDone,
}: Omit<OptionPickerProps, "trigger" | "wide" | keyof PopupProps> & { onDone: () => void }) {
  const [text, setText] = useState("");
  const name = text.trim();
  const isNew = name !== "" && !options.some((option) => fold(option.label) === fold(name));

  const choose = (chosen: string) => {
    if (!multiple) {
      onChange([chosen]);
      onDone();
      return;
    }
    onChange(value.includes(chosen) ? value.filter((item) => item !== chosen) : [...value, chosen]);
  };

  const renderOption = (option: Option) => {
    const checked = value.includes(option.value);
    return (
      <CommandItem
        key={option.value}
        value={option.value || "none"}
        keywords={[option.label]}
        data-checked={checked}
        onSelect={() => choose(option.value)}
      >
        {option.icon}
        <span className="truncate">{option.label}</span>
        {checked && <span className="sr-only">{t("issues.picker.chosen")}</span>}
      </CommandItem>
    );
  };

  const hasGroups = options.some((option) => option.group);
  const grouped: { heading?: string; items: Option[] }[] = [];
  if (hasGroups) {
    for (const option of options) {
      const last = grouped.at(-1);
      if (last && last.heading === option.group) last.items.push(option);
      else grouped.push({ heading: option.group, items: [option] });
    }
  } else {
    grouped.push({ items: options });
  }

  return (
    <Command filter={commandFilter} loop>
      <CommandInput value={text} onValueChange={setText} placeholder={label} aria-label={label} />
      <CommandList>
        {!(onCreate && isNew) && (
          <CommandEmpty>{(!name && emptyText) || t("common.noResults")}</CommandEmpty>
        )}
        {grouped.map((section, index) => (
          <CommandGroup key={section.heading ?? `__ungrouped_${index}`} heading={section.heading}>
            {section.items.map(renderOption)}
          </CommandGroup>
        ))}
        {onCreate && isNew && (
          // A group of its own: one without a match is hidden, whatever its items say.
          <CommandGroup forceMount>
            <CommandItem
              value="create"
              forceMount
              onSelect={() => {
                onCreate(name);
                setText("");
              }}
            >
              <Plus aria-hidden="true" />
              <span className="truncate">{t("issues.picker.create", { name })}</span>
            </CommandItem>
          </CommandGroup>
        )}
      </CommandList>
    </Command>
  );
}
