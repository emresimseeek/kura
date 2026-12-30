import { Repeat } from "lucide-react";
import { type FormEvent, type ReactElement, useState } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { useWeekStart } from "@/hooks/use-week-start";
import { getLocale, t } from "@/i18n";
import { Property, Value } from "./parts";

const units = ["d", "w", "m", "y"] as const;
type Unit = (typeof units)[number];

const weekdays: readonly string[] = ["mon", "tue", "wed", "thu", "fri", "sat", "sun"];

interface Rule {
  count: number;
  unit: Unit;
  /** Only with weeks. */
  days: string[];
}

/** Reads "2w" or "1w:mon,thu". */
function readRule(rule: string | null): Rule | null {
  const match = /^(\d+)([dwmy])(?::(.+))?$/.exec(rule ?? "");
  const unit = units.find((item) => item === match?.[2]);
  if (!match || !unit) return null;
  return { count: Number(match[1]), unit, days: match[3]?.split(",") ?? [] };
}

/** The name of a weekday. 2 January 2023 was a Monday. */
function dayName(day: string, weekday: "short" | "long"): string {
  const index = weekdays.indexOf(day);
  return new Date(2023, 0, 2 + index).toLocaleDateString(getLocale(), { weekday });
}

export function repeatText(rule: string | null): string | null {
  const read = readRule(rule);
  if (!read) return null;
  const text = t(`issues.repeat.every.${read.unit}`, { count: read.count });
  if (read.days.length === 0) return text;
  return `${text}: ${read.days.map((day) => dayName(day, "short")).join(", ")}`;
}

export function RepeatProperty({
  value,
  editable,
  onChange,
}: {
  value: string | null;
  editable: boolean;
  onChange: (rule: string) => void;
}) {
  const label = t("issues.field.repeat");
  const button = (
    <Value
      label={label}
      text={repeatText(value)}
      icon={value ? <Repeat aria-hidden="true" /> : undefined}
      editable={editable}
    />
  );
  return (
    <Property label={label}>
      {editable ? <RepeatPicker value={value} onChange={onChange} trigger={button} /> : button}
    </Property>
  );
}

/** Sets the rule in a popover. An empty rule stops the repeating. */
export function RepeatPicker({
  value,
  onChange,
  trigger,
  label = t("issues.field.repeat"),
  hint,
  allowStop = true,
}: {
  value: string | null;
  onChange: (rule: string) => void;
  /** A button. It must accept a ref and click props. */
  trigger: ReactElement;
  label?: string;
  hint?: string;
  allowStop?: boolean;
}) {
  const [open, setOpen] = useState(false);
  const save = (rule: string) => {
    onChange(rule);
    setOpen(false);
  };
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>{trigger}</PopoverTrigger>
      <PopoverContent align="start" className="w-80" aria-label={label}>
        <RepeatForm value={value} onSave={save} hint={hint} allowStop={allowStop} />
      </PopoverContent>
    </Popover>
  );
}

function RepeatForm({
  value,
  onSave,
  hint = t("issues.repeat.hint"),
  allowStop = true,
}: {
  value: string | null;
  onSave: (rule: string) => void;
  hint?: string;
  allowStop?: boolean;
}) {
  const current = readRule(value) ?? { count: 1, unit: "w", days: [] };
  const [count, setCount] = useState(String(current.count));
  const [unit, setUnit] = useState<Unit>(current.unit);
  const [days, setDays] = useState<string[]>(current.days);
  // Shown from the first day of the person's week. Monday is 1 and the first name here.
  const first = (useWeekStart() + 6) % 7;
  const ordered = [...weekdays.slice(first), ...weekdays.slice(0, first)];
  const valid = /^[1-9]\d{0,2}$/.test(count);

  const submit = (event: FormEvent) => {
    event.preventDefault();
    // The form is in a portal, but its events still reach a form around the button.
    event.stopPropagation();
    if (!valid) return;
    const chosen = unit === "w" ? weekdays.filter((day) => days.includes(day)) : [];
    onSave(chosen.length > 0 ? `${count}${unit}:${chosen.join()}` : count + unit);
  };

  return (
    <form onSubmit={submit} className="grid gap-3">
      <p className="text-muted-foreground">{hint}</p>
      <div className="flex items-center gap-2">
        <Input
          className="w-16"
          inputMode="numeric"
          aria-label={t("issues.repeat.count")}
          aria-invalid={!valid}
          value={count}
          onChange={(event) => setCount(event.target.value)}
        />
        <Select value={unit} onValueChange={(next) => setUnit(next as Unit)}>
          <SelectTrigger className="flex-1" aria-label={t("issues.repeat.unit")}>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {units.map((item) => (
              <SelectItem key={item} value={item}>
                {t(`issues.repeat.unit.${item}`)}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </div>
      {unit === "w" && (
        <ToggleGroup
          type="multiple"
          variant="outline"
          size="sm"
          spacing={0}
          value={days}
          onValueChange={setDays}
          aria-label={t("issues.repeat.days")}
          className="w-full"
        >
          {ordered.map((day) => (
            <ToggleGroupItem
              key={day}
              value={day}
              aria-label={dayName(day, "long")}
              className="flex-1 px-0 text-xs"
            >
              {dayName(day, "short")}
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
      )}
      <div className="flex justify-end gap-2">
        {allowStop && value && (
          <Button type="button" variant="ghost" onClick={() => onSave("")}>
            {t("issues.repeat.stop")}
          </Button>
        )}
        <Button type="submit" variant="outline" disabled={!valid}>
          {t("issues.repeat.set")}
        </Button>
      </div>
    </form>
  );
}
