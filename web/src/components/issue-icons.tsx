import {
  Bookmark,
  Bug,
  FlaskConical,
  Lightbulb,
  ListTree,
  type LucideIcon,
  MessageCircleQuestion,
  Rocket,
  Shield,
  Sparkles,
  SquareCheck,
  Wrench,
  Zap,
} from "lucide-react";
import type { ReactNode } from "react";
import type { IssueType, Priority, Status } from "@/api/types";
import { t } from "@/i18n";
import { colorValue } from "@/lib/colors";
import { cn } from "@/lib/utils";

interface IconProps {
  /** Set it when the same words stand next to the icon, so they are not read twice. */
  decorative?: boolean;
  className?: string;
}

function Svg({
  label,
  decorative = false,
  className,
  color,
  children,
}: IconProps & { label: string; color?: string; children: ReactNode }) {
  return (
    <svg
      viewBox="0 0 16 16"
      fill="none"
      role={decorative ? undefined : "img"}
      aria-hidden={decorative}
      aria-label={decorative ? undefined : label}
      className={cn("size-4 shrink-0", className)}
      style={{ color }}
    >
      {!decorative && <title>{label}</title>}
      {children}
    </svg>
  );
}

const bars: Record<Exclude<Priority, "none" | "urgent">, number> = { low: 1, medium: 2, high: 3 };

/** Rising bars, a dashed line for none and a filled square for urgent. */
export function PriorityIcon({ priority, ...props }: IconProps & { priority: Priority }) {
  const label = t(`common.priority.${priority}`);
  if (priority === "none") {
    return (
      <Svg {...props} label={label} color="var(--muted-foreground)">
        <path d="M3 8h2m2 0h2m2 0h2" stroke="currentColor" strokeWidth="1.5" />
      </Svg>
    );
  }
  if (priority === "urgent") {
    return (
      <Svg {...props} label={label} color="var(--tag-orange)">
        <rect x="1.5" y="1.5" width="13" height="13" rx="3" fill="currentColor" />
        <path d="M8 4.5v4" stroke="var(--background)" strokeWidth="1.75" strokeLinecap="round" />
        <circle cx="8" cy="11.25" r="1" fill="var(--background)" />
      </Svg>
    );
  }
  return (
    <Svg {...props} label={label} color="var(--muted-foreground)">
      {[0, 1, 2].map((bar) => (
        <rect
          key={bar}
          x={2 + bar * 4.5}
          y={9.5 - bar * 3.5}
          width="3"
          height={4 + bar * 3.5}
          rx="1"
          fill="currentColor"
          opacity={bar < bars[priority] ? 1 : 0.3}
        />
      ))}
    </Svg>
  );
}

/** The shape follows the category, so it reads without the color. */
export function StatusIcon({
  status,
  ...props
}: IconProps & { status: Pick<Status, "name" | "category" | "color"> }) {
  const common = { ...props, label: status.name, color: colorValue(status.color) };
  switch (status.category) {
    case "backlog":
      return (
        <Svg {...common}>
          <circle
            cx="8"
            cy="8"
            r="6"
            stroke="currentColor"
            strokeWidth="1.5"
            strokeDasharray="2 2"
          />
        </Svg>
      );
    case "todo":
      return (
        <Svg {...common}>
          <circle cx="8" cy="8" r="6" stroke="currentColor" strokeWidth="1.5" />
        </Svg>
      );
    case "in_progress":
      return (
        <Svg {...common}>
          <circle cx="8" cy="8" r="6" stroke="currentColor" strokeWidth="1.5" />
          <path d="M8 4.5a3.5 3.5 0 0 1 0 7z" fill="currentColor" />
        </Svg>
      );
    case "done":
      return (
        <Svg {...common}>
          <circle cx="8" cy="8" r="6.75" fill="currentColor" />
          <path
            d="m5.25 8.25 2 2 3.75-4"
            stroke="var(--background)"
            strokeWidth="1.5"
            strokeLinecap="round"
            strokeLinejoin="round"
          />
        </Svg>
      );
  }
}

/** Lucide names that can be stored in IssueType.icon. */
export const issueTypeIcons: Record<string, LucideIcon> = {
  zap: Zap,
  bookmark: Bookmark,
  "square-check": SquareCheck,
  bug: Bug,
  "list-tree": ListTree,
  sparkles: Sparkles,
  wrench: Wrench,
  lightbulb: Lightbulb,
  "message-circle-question": MessageCircleQuestion,
  "flask-conical": FlaskConical,
  rocket: Rocket,
  shield: Shield,
};

const levelIcons = { epic: "zap", standard: "square-check", subtask: "list-tree" };
const iconColors: Record<string, string> = {
  zap: "purple",
  bookmark: "green",
  bug: "red",
  sparkles: "teal",
};

export function IssueTypeIcon({
  type,
  decorative = false,
  className,
}: IconProps & { type: Pick<IssueType, "name" | "icon" | "level"> }) {
  const name = type.icon in issueTypeIcons ? type.icon : levelIcons[type.level];
  const Icon = issueTypeIcons[name] ?? SquareCheck;
  return (
    <Icon
      role={decorative ? undefined : "img"}
      aria-hidden={decorative}
      aria-label={decorative ? undefined : type.name}
      className={cn("size-4 shrink-0", className)}
      strokeWidth={1.75}
      style={{ color: colorValue(iconColors[name] ?? (type.level === "epic" ? "purple" : "blue")) }}
    />
  );
}
