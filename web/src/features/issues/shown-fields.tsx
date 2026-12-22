import {
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
} from "@/components/ui/dropdown-menu";
import { t } from "@/i18n";
import { DisplaySwitch } from "./display-menu";
import type { FieldChoice } from "./fields";

// What the skeletons need of it stands in a file of its own.
export * from "./fields";

/** For the display menu. */
export function FieldsMenu({ label, choice }: { label: string; choice: FieldChoice }) {
  const { shown, options, changed, toggle, reset } = choice;
  return (
    <DropdownMenuSub>
      <DropdownMenuSubTrigger>{label}</DropdownMenuSubTrigger>
      <DropdownMenuSubContent className="max-h-(--radix-dropdown-menu-content-available-height) w-56 overflow-y-auto">
        {options.map(({ name, label: text }) => (
          <DisplaySwitch
            key={name}
            label={text}
            checked={shown.has(name)}
            onChange={(on) => toggle(name, on)}
          />
        ))}
        {changed && (
          <>
            <DropdownMenuSeparator />
            <DropdownMenuItem
              onSelect={(event) => {
                event.preventDefault();
                reset();
              }}
            >
              {t("issues.display.reset")}
            </DropdownMenuItem>
          </>
        )}
      </DropdownMenuSubContent>
    </DropdownMenuSub>
  );
}
