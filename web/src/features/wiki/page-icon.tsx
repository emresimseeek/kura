import {
  Book,
  Bug,
  Calendar,
  ChartColumn,
  CircleCheck,
  Compass,
  FileText,
  FlaskConical,
  Lightbulb,
  Lock,
  type LucideIcon,
  Map as MapIcon,
  MessageCircle,
  NotebookPen,
  Pin,
  Rocket,
  Scale,
  Star,
  Target,
  Users,
  Wrench,
} from "lucide-react";
import { useState } from "react";
import { Button } from "@/components/ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";

/** Lucide names that can be stored as the icon of a page or template. */
const choices = {
  "file-text": { Icon: FileText, label: "wiki.icon.name.fileText" },
  "notebook-pen": { Icon: NotebookPen, label: "wiki.icon.name.notebookPen" },
  book: { Icon: Book, label: "wiki.icon.name.book" },
  pin: { Icon: Pin, label: "wiki.icon.name.pin" },
  lightbulb: { Icon: Lightbulb, label: "wiki.icon.name.lightbulb" },
  rocket: { Icon: Rocket, label: "wiki.icon.name.rocket" },
  target: { Icon: Target, label: "wiki.icon.name.target" },
  "circle-check": { Icon: CircleCheck, label: "wiki.icon.name.circleCheck" },
  compass: { Icon: Compass, label: "wiki.icon.name.compass" },
  map: { Icon: MapIcon, label: "wiki.icon.name.map" },
  wrench: { Icon: Wrench, label: "wiki.icon.name.wrench" },
  bug: { Icon: Bug, label: "wiki.icon.name.bug" },
  lock: { Icon: Lock, label: "wiki.icon.name.lock" },
  "chart-column": { Icon: ChartColumn, label: "wiki.icon.name.chartColumn" },
  calendar: { Icon: Calendar, label: "wiki.icon.name.calendar" },
  "message-circle": { Icon: MessageCircle, label: "wiki.icon.name.messageCircle" },
  users: { Icon: Users, label: "wiki.icon.name.users" },
  "flask-conical": { Icon: FlaskConical, label: "wiki.icon.name.flaskConical" },
  scale: { Icon: Scale, label: "wiki.icon.name.scale" },
  star: { Icon: Star, label: "wiki.icon.name.star" },
} as const satisfies Record<string, { Icon: LucideIcon; label: string }>;

const isChoice = (icon: string): icon is keyof typeof choices => Object.hasOwn(choices, icon);

export function PageIcon({ icon, className }: { icon: string; className?: string }) {
  const Icon = isChoice(icon) ? choices[icon].Icon : FileText;
  return (
    <Icon aria-hidden="true" className={cn("size-4 shrink-0 text-muted-foreground", className)} />
  );
}

interface IconPickerProps {
  value: string;
  onChange: (icon: string) => void;
  /** Outlined next to a field of a form. */
  variant?: "ghost" | "outline";
  edge?: "start";
}

export function IconPicker({ value, onChange, variant = "ghost", edge }: IconPickerProps) {
  const [open, setOpen] = useState(false);

  const choose = (icon: string) => {
    onChange(icon);
    setOpen(false);
  };

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <Button
          type="button"
          variant={variant}
          size="icon"
          edge={edge}
          aria-label={t("wiki.icon.change")}
        >
          <PageIcon icon={value} />
        </Button>
      </PopoverTrigger>
      <PopoverContent align="start" className="w-auto">
        <div className="grid grid-cols-5 gap-1">
          {Object.entries(choices).map(([name, { Icon, label }]) => (
            <Button
              key={name}
              variant="ghost"
              size="icon"
              aria-label={t(label)}
              title={t(label)}
              aria-pressed={name === value}
              className="aria-pressed:bg-muted"
              onClick={() => choose(name)}
            >
              <Icon aria-hidden="true" />
            </Button>
          ))}
        </div>
        {value !== "" && (
          <Button type="button" variant="ghost" onClick={() => choose("")}>
            {t("wiki.icon.remove")}
          </Button>
        )}
      </PopoverContent>
    </Popover>
  );
}
