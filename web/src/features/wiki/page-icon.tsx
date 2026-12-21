import { FileText } from "lucide-react";
import { type FormEvent, useId, useState } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";

/** An icon name from the server, such as the one of a built-in template, is not an emoji. */
const isEmoji = (icon: string) => icon !== "" && !/^[a-z0-9-]+$/.test(icon);

export function PageIcon({ icon, className }: { icon: string; className?: string }) {
  if (!isEmoji(icon)) {
    return (
      <FileText aria-hidden="true" className={cn("size-4 text-muted-foreground", className)} />
    );
  }
  return (
    <span
      aria-hidden="true"
      className={cn("flex size-4 shrink-0 items-center justify-center leading-none", className)}
    >
      {icon}
    </span>
  );
}

const choices = [
  "📄",
  "📝",
  "📚",
  "📌",
  "💡",
  "🚀",
  "🎯",
  "✅",
  "🧭",
  "🗺️",
  "🔧",
  "🐛",
  "🔒",
  "📊",
  "📅",
  "💬",
  "👥",
  "🧪",
  "⚙️",
  "⭐",
];

export function IconPicker({
  value,
  onChange,
}: {
  value: string;
  onChange: (icon: string) => void;
}) {
  const [open, setOpen] = useState(false);
  const [own, setOwn] = useState("");
  const inputId = useId();

  const choose = (icon: string) => {
    onChange(icon);
    setOpen(false);
    setOwn("");
  };
  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (own.trim()) choose(own.trim());
  };

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <Button variant="ghost" size="icon" aria-label={t("wiki.icon.change")}>
          <PageIcon icon={value} className="size-5 text-lg" />
        </Button>
      </PopoverTrigger>
      <PopoverContent align="start" className="w-64">
        <div className="grid grid-cols-5 gap-1">
          {choices.map((icon) => (
            <Button
              key={icon}
              variant="ghost"
              size="icon"
              aria-pressed={icon === value}
              className="text-base aria-pressed:bg-muted"
              onClick={() => choose(icon)}
            >
              {icon}
            </Button>
          ))}
        </div>
        <form onSubmit={submit} className="grid gap-1.5">
          <Label htmlFor={inputId}>{t("wiki.icon.own")}</Label>
          <div className="flex gap-1.5">
            <Input
              id={inputId}
              value={own}
              maxLength={8}
              onChange={(event) => setOwn(event.target.value)}
            />
            <Button type="submit" variant="outline" disabled={!own.trim()}>
              {t("wiki.icon.use")}
            </Button>
          </div>
        </form>
        {value !== "" && (
          <Button variant="ghost" onClick={() => choose("")}>
            {t("wiki.icon.remove")}
          </Button>
        )}
      </PopoverContent>
    </Popover>
  );
}
