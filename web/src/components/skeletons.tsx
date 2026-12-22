import type { ReactNode } from "react";
import { Skeleton } from "@/components/ui/skeleton";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";

const range = (count: number) => Array.from({ length: count }, (_, index) => index);

/** Keeps what only says that something loads out of sight at first. Most of it is there sooner. */
export const lateClass = "fade-in animate-in fill-mode-both delay-200 duration-150";

function Loading({ className, children }: { className?: string; children: ReactNode }) {
  return (
    <div role="status" aria-label={t("common.loading")} className={cn(lateClass, className)}>
      {children}
    </div>
  );
}

/** Rows over the whole width. In a column or a dialog they end where its other content ends. */
export function ListSkeleton({ rows = 8, className }: { rows?: number; className?: string }) {
  return (
    <Loading className={cn("divide-y", className)}>
      {range(rows).map((row) => (
        <div key={row} className="flex h-9 items-center gap-2 px-(--gutter)">
          <Skeleton className="size-4 rounded-full" />
          <Skeleton className="h-3" style={{ width: `${30 + ((row * 17) % 35)}%` }} />
          <Skeleton className="ml-auto h-3 w-16" />
        </div>
      ))}
    </Loading>
  );
}

/** Columns with cards, where those of the board will be. */
export function BoardSkeleton({ columns = 4 }: { columns?: number }) {
  return (
    <Loading className="flex min-h-0 flex-1 gap-2 overflow-hidden p-(--gutter)">
      {range(columns).map((column) => (
        <div
          key={column}
          className="flex min-w-68 flex-1 flex-col gap-2 overflow-hidden rounded-lg bg-muted/50 px-2"
        >
          <div className="-mb-1 flex h-9 shrink-0 items-center">
            <Skeleton className="h-4 w-24" />
          </div>
          {range(4 - (column % 3)).map((card) => (
            <Skeleton key={card} className="h-24 w-full shrink-0 rounded-lg" />
          ))}
        </div>
      ))}
    </Loading>
  );
}

export function FormSkeleton({ fields = 4 }: { fields?: number }) {
  return (
    <Loading className="flex flex-col gap-5">
      {range(fields).map((field) => (
        <div key={field} className="flex flex-col gap-2">
          <Skeleton className="h-3 w-24" />
          <Skeleton className="h-8 w-full" />
        </div>
      ))}
    </Loading>
  );
}

interface TextSkeletonProps {
  lines?: number;
  /** False for a text without a title of its own. */
  heading?: boolean;
  className?: string;
}

export function TextSkeleton({ lines = 6, heading = true, className }: TextSkeletonProps) {
  return (
    <Loading className={cn("flex flex-col gap-3 px-(--gutter) py-6", className)}>
      {heading && <Skeleton className="mb-2 h-6 w-1/2" />}
      {range(lines).map((line) => (
        <Skeleton key={line} className="h-3" style={{ width: `${70 + ((line * 13) % 30)}%` }} />
      ))}
    </Loading>
  );
}
