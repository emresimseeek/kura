import type { Project } from "@/api/types";
import { cn } from "@/lib/utils";

/** The project's emoji, or the first letter of its key. */
export function ProjectIcon({
  project,
  className,
}: {
  project: Pick<Project, "icon" | "key">;
  className?: string;
}) {
  return (
    <span
      aria-hidden="true"
      className={cn(
        "flex size-4 shrink-0 items-center justify-center rounded-[4px] text-[10px] leading-none",
        !project.icon && "bg-foreground/10 font-semibold text-muted-foreground",
        project.icon && "text-sm",
        className,
      )}
    >
      {project.icon || project.key.slice(0, 1)}
    </span>
  );
}
