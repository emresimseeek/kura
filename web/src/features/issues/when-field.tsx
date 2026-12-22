import { type FormEvent, type ReactElement, type ReactNode, useId, useState } from "react";
import { DatePicker } from "@/components/date-picker";
import { Button } from "@/components/ui/button";
import { InputGroup, InputGroupAddon, InputGroupInput } from "@/components/ui/input-group";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { fieldPlace } from "@/features/standards/jump";
import { useToday } from "@/hooks/use-today";
import { t } from "@/i18n";
import { formatDay } from "@/lib/format";
import { cn } from "@/lib/utils";
import { ChoiceButton } from "./choice-button";
import { Property } from "./detail/parts";
import {
  daysOf,
  daysText,
  isSameWhen,
  maxDays,
  type When,
  whenText,
  withDays,
  withDue,
  withStart,
} from "./when";

/** What most work takes, in days. */
const usual = [1, 3, 7, 14];

interface DurationChoiceProps {
  /** Null while a date is missing. */
  days: number | null;
  onChange: (days: number) => void;
  /** Takes what is typed, for as long as that is not a choice yet. */
  onType?: (days: number) => void;
}

/** The usual durations, each one click, and a field for any other number of days. */
export function DurationChoice({ days, onChange, onType = onChange }: DurationChoiceProps) {
  // What is typed, until the field is left. An unfinished number is not a duration yet.
  const [typed, setTyped] = useState<string | null>(null);
  const read = (text: string) => (/^\d{1,4}$/.test(text.trim()) ? Number(text) : 0);
  const isDuration = (count: number) => count >= 1 && count <= maxDays;
  return (
    <div className="@container">
      <div className="grid grid-cols-2 gap-x-2 gap-y-1 @min-[15rem]:grid-cols-3 @min-[15rem]:gap-y-2 @sm:grid-cols-5">
        <ToggleGroup
          type="single"
          variant="outline"
          aria-label={t("issues.when.duration")}
          className="contents"
          value={days === null ? "" : String(days)}
          onValueChange={(value) => {
            setTyped(null);
            if (value) onChange(Number(value));
          }}
        >
          {usual.map((count) => (
            <ToggleGroupItem key={count} value={String(count)} className="min-w-0 px-1 font-normal">
              {daysText(count)}
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
        <InputGroup className="col-span-2 @sm:col-span-1">
          <InputGroupInput
            inputMode="numeric"
            maxLength={4}
            aria-label={t("issues.when.inDays")}
            aria-invalid={typed !== null && typed.trim() !== "" && !isDuration(read(typed))}
            className="min-w-0 tabular-nums"
            value={typed ?? days ?? ""}
            onChange={(event) => {
              setTyped(event.target.value);
              const count = read(event.target.value);
              if (isDuration(count)) onType(count);
            }}
            onBlur={() => setTyped(null)}
          />
          <InputGroupAddon align="inline-end" className="font-normal">
            {t("issues.when.unit")}
          </InputGroupAddon>
        </InputGroup>
      </div>
    </div>
  );
}

interface WhenFieldProps {
  value: When;
  /** The second one has only the dates that this choice is about, also those that stay the same. */
  onChange: (next: When, changed: Partial<When>) => void;
  /** "beside" puts three cells into the two columns of a form; "above" is a block of its own. */
  names?: "beside" | "above";
  /** Dates worth taking over, such as those of the parent. */
  offer?: { label: string; value: When };
}

/**
 * When an issue happens: its start, its due date, and a duration that fills them. The duration is
 * not stored. It is the distance between the two dates, and both days count.
 */
export function WhenField({ value, onChange, names = "above", offer }: WhenFieldProps) {
  const today = useToday();
  /** A duration was chosen here, so it outlasts another start. */
  const [keepDays, setKeepDays] = useState(false);

  const date = (label: string, day: string | null, choose: (day: string | null) => void) => (
    <DatePicker
      label={label}
      value={day}
      onChange={choose}
      trigger={<ChoiceButton label={label} text={day ? formatDay(day) : undefined} />}
    />
  );
  const start = date(t("issues.field.start"), value.start, (day) => {
    const next = withStart(value, day, keepDays);
    onChange(next, next.due === value.due ? { start: next.start } : next);
  });
  const due = date(t("issues.field.due"), value.due, (day) => {
    const next = withDue(value, day);
    setKeepDays(false);
    onChange(next, next.start === value.start ? { due: next.due } : next);
  });
  const offered = offer && whenText(offer.value) && !isSameWhen(offer.value, value) && offer;
  const duration = (
    <div className="grid grid-cols-1 gap-1">
      <DurationChoice
        days={daysOf(value)}
        onChange={(days) => {
          const next = withDays(value, days, today);
          setKeepDays(true);
          onChange(next, next);
        }}
      />
      {offered && (
        <Button
          type="button"
          variant="ghost"
          size="sm"
          edge="start"
          className="h-auto min-h-7 max-w-full justify-self-start whitespace-normal py-1 text-left font-normal text-muted-foreground"
          onClick={() => {
            setKeepDays(false);
            onChange(offered.value, offered.value);
          }}
        >
          {offered.label}: {whenText(offered.value)}
        </Button>
      )}
    </div>
  );

  if (names === "beside") {
    return (
      <>
        <Property label={t("issues.field.start")} field="start_date">
          {start}
        </Property>
        <Property label={t("issues.field.due")} field="due_date">
          {due}
        </Property>
        <div className="sm:col-span-2">
          <Property label={t("issues.when.duration")}>{duration}</Property>
        </div>
      </>
    );
  }
  return (
    <div className="grid grid-cols-2 gap-x-2 gap-y-4">
      <Named label={t("issues.field.start")} field="start_date">
        {start}
      </Named>
      <Named label={t("issues.field.due")} field="due_date">
        {due}
      </Named>
      <Named label={t("issues.when.duration")} className="col-span-2">
        {duration}
      </Named>
    </div>
  );
}

/** A control with its name above it. */
function Named({
  label,
  field,
  className,
  children,
}: {
  label: string;
  field?: string;
  className?: string;
  children: ReactNode;
}) {
  return (
    <div
      className={cn("grid min-w-0 grid-cols-1 gap-1.5", className)}
      {...(field && fieldPlace(field))}
    >
      <span aria-hidden="true" className="font-medium">
        {label}
      </span>
      {children}
    </div>
  );
}

/** The duration alone, behind a value that says it. Choosing one changes the dates. */
export function DurationPicker({
  value,
  onChange,
  trigger,
}: {
  value: When;
  onChange: (next: When) => void;
  trigger: ReactElement;
}) {
  const today = useToday();
  const id = useId();
  const [open, setOpen] = useState(false);
  const days = daysOf(value);
  /** Nothing is saved while a number is being typed. */
  const [typed, setTyped] = useState<number | null>(null);
  const save = (count: number | null) => {
    setOpen(false);
    if (count !== null && count !== days) onChange(withDays(value, count, today));
  };
  return (
    <Popover
      open={open}
      onOpenChange={(now) => {
        setTyped(null);
        setOpen(now);
      }}
    >
      <PopoverTrigger asChild>{trigger}</PopoverTrigger>
      <PopoverContent align="start" aria-labelledby={id} className="w-72 p-3">
        <form
          className="grid grid-cols-1 gap-3"
          onSubmit={(event: FormEvent) => {
            event.preventDefault();
            event.stopPropagation();
            save(typed);
          }}
        >
          <span id={id} className="font-medium">
            {t("issues.when.duration")}
          </span>
          <DurationChoice days={typed ?? days} onChange={save} onType={setTyped} />
          <div className="flex min-h-8 items-center justify-between gap-2">
            <p aria-live="polite" className="min-w-0 text-muted-foreground">
              {typed === null
                ? t(value.start || value.due ? "issues.when.both" : "issues.when.fromToday")
                : whenText(withDays(value, typed, today))}
            </p>
            {typed !== null && <Button type="submit">{t("common.save")}</Button>}
          </div>
        </form>
      </PopoverContent>
    </Popover>
  );
}
