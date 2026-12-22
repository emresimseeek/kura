import { Search, X } from "lucide-react";
import type { ComponentProps } from "react";
import {
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
  InputGroupInput,
} from "@/components/ui/input-group";
import { t } from "@/i18n";

interface SearchFieldProps
  extends Omit<ComponentProps<"input">, "type" | "value" | "onChange" | "className"> {
  /** Says what is searched. Shown while the field is empty, and read out. */
  label: string;
  value: string;
  onChange: (value: string) => void;
  className?: string;
}

/** A field to search or narrow a list, with a button that empties it. */
export function SearchField({ label, value, onChange, className, ...input }: SearchFieldProps) {
  return (
    <InputGroup className={className}>
      <InputGroupAddon>
        <Search aria-hidden="true" />
      </InputGroupAddon>
      <InputGroupInput
        type="search"
        aria-label={label}
        placeholder={label}
        value={value}
        onChange={(event) => onChange(event.target.value)}
        // Browsers draw a clear button of their own, each in its own color.
        className="[&::-webkit-search-cancel-button]:appearance-none"
        {...input}
      />
      {value !== "" && (
        <InputGroupAddon align="inline-end">
          <InputGroupButton
            size="icon-xs"
            aria-label={t("common.clearSearch")}
            onClick={(event) => {
              event.currentTarget
                .closest("[data-slot=input-group]")
                ?.querySelector("input")
                ?.focus();
              onChange("");
            }}
          >
            <X aria-hidden="true" />
          </InputGroupButton>
        </InputGroupAddon>
      )}
    </InputGroup>
  );
}
