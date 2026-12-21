import {
  Book,
  Box,
  Bug,
  Cloud,
  Code,
  Database,
  Folder,
  Globe,
  type LucideIcon,
  Megaphone,
  Palette,
  Rocket,
  Server,
  Shield,
  Smartphone,
  Wrench,
} from "lucide-react";
import type { Project } from "@/api/types";
import { cn } from "@/lib/utils";

/** Lucide names that can be stored in Project.icon. */
export const projectIcons: Record<string, LucideIcon> = {
  book: Book,
  box: Box,
  bug: Bug,
  cloud: Cloud,
  code: Code,
  database: Database,
  folder: Folder,
  globe: Globe,
  megaphone: Megaphone,
  palette: Palette,
  rocket: Rocket,
  server: Server,
  shield: Shield,
  smartphone: Smartphone,
  wrench: Wrench,
};

/** The project's icon, or the first letter of its key. */
export function ProjectIcon({
  project,
  className,
}: {
  project: Pick<Project, "icon" | "key">;
  className?: string;
}) {
  const Icon = projectIcons[project.icon];
  return (
    <span
      aria-hidden="true"
      className={cn(
        "flex size-4 shrink-0 items-center justify-center rounded-sm text-xs leading-none",
        !Icon && "bg-foreground/10 font-semibold text-muted-foreground",
        className,
      )}
    >
      {Icon ? <Icon className="size-full" /> : project.key.slice(0, 1)}
    </span>
  );
}
