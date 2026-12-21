import type { LucideIcon } from "lucide-react";
import { type ReactNode, useId } from "react";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { ListSkeleton } from "@/components/skeletons";
import { cn } from "@/lib/utils";

/** A titled part of a settings page. Parts are separated by one line. */
export function Section({
  title,
  description,
  actions,
  children,
}: {
  title: string;
  description?: ReactNode;
  actions?: ReactNode;
  children?: ReactNode;
}) {
  const id = useId();
  return (
    <section
      aria-labelledby={id}
      className="border-t py-6 first-of-type:border-t-0 first-of-type:pt-0"
    >
      <div className="mb-3 flex flex-wrap items-start justify-between gap-2">
        <div className="min-w-0">
          <h2 id={id} className="font-medium">
            {title}
          </h2>
          {description && <p className="max-w-prose text-muted-foreground">{description}</p>}
        </div>
        {actions}
      </div>
      {children}
    </section>
  );
}

interface QueryLike<T> {
  data: T | undefined;
  error: unknown;
  isError: boolean;
  refetch: () => unknown;
}

/** Loading and failure of one query, then its data. */
export function Loaded<T>({
  query,
  skeleton,
  children,
}: {
  query: QueryLike<T>;
  skeleton?: ReactNode;
  children: (data: T) => ReactNode;
}) {
  if (query.data !== undefined) return children(query.data);
  if (query.isError) {
    return <ErrorState error={query.error} onRetry={() => void query.refetch()} />;
  }
  return skeleton ?? <ListSkeleton rows={3} />;
}

/** Rows divided by lines, or what to do when there are none. */
export function Rows<T>({
  items,
  rowKey,
  empty,
  children,
}: {
  items: readonly T[];
  rowKey: (item: T) => string;
  empty: { title: string; description?: string; icon?: LucideIcon; action?: ReactNode };
  children: (item: T) => ReactNode;
}) {
  if (items.length === 0) return <EmptyState className="py-8" {...empty} />;
  return (
    <ul className="divide-y border-y">
      {items.map((item) => (
        <Row key={rowKey(item)}>{children(item)}</Row>
      ))}
    </ul>
  );
}

export function Row({ children, className }: { children: ReactNode; className?: string }) {
  return (
    <li className={cn("flex min-h-10 flex-wrap items-center gap-x-3 gap-y-1 py-1.5", className)}>
      {children}
    </li>
  );
}

/** Name and, below it, quieter facts. Takes the free width of a row. */
export function RowText({ title, meta }: { title: ReactNode; meta?: ReactNode }) {
  return (
    <div className="min-w-40 flex-1">
      <div className="truncate font-medium">{title}</div>
      {meta && <div className="text-muted-foreground text-xs tabular-nums">{meta}</div>}
    </div>
  );
}

export function Facts({ items }: { items: [label: string, value: ReactNode][] }) {
  return (
    <dl className="divide-y border-y">
      {items.map(([label, value]) => (
        <div key={label} className="flex min-h-9 items-center justify-between gap-4 py-1.5">
          <dt className="text-muted-foreground">{label}</dt>
          <dd className="min-w-0 break-words text-right tabular-nums">{value}</dd>
        </div>
      ))}
    </dl>
  );
}
