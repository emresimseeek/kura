import type { ReactNode } from "react";
import { Table, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";

/* The tables of keys and of what a key did, without their rows. */

/**
 * A table whose scroll bar lies in the free room right of it, so that its rows end at the edge of the
 * page. Its columns follow its own width.
 */
export function WideTable({ children, label }: { children: ReactNode; label: string }) {
  return (
    <div className="@container -mr-3 -ml-1 flex min-h-0 shrink flex-col">
      <Table
        aria-label={label}
        boxClassName="min-h-0"
        className="ml-1 w-[calc(100cqw-1rem)] table-fixed"
      >
        {children}
      </Table>
    </div>
  );
}

export const fromMedium = "hidden @2xl:table-cell";
export const fromWide = "hidden @4xl:table-cell";
/** On a phone the table has one column, which then ends where the page ends. */
export const onlyColumn = "@max-2xl:px-0";

export const keyRowClass = "h-13";
export const callRowClass = "h-10";

/** Grid columns shared by the single column header and every key row under an owner or agent. */
export const groupedKeyGrid =
  "grid min-w-0 grid-cols-[minmax(0,1fr)_1.75rem] items-center gap-x-3 @2xl:grid-cols-[minmax(0,1fr)_22%_32%_6.5rem_1.75rem] @4xl:grid-cols-[minmax(0,1fr)_17%_28%_18%_6.5rem_1.75rem]";
export const groupedKeyFromMedium = "hidden min-w-0 @2xl:block";
export const groupedKeyFromWide = "hidden min-w-0 @4xl:block";

export function GroupedKeyHead() {
  return (
    <div
      className={cn(groupedKeyGrid, "border-b pb-2 pl-7 font-medium text-muted-foreground text-xs")}
    >
      <div className="truncate">{t("keys.key")}</div>
      <div className={groupedKeyFromMedium}>{t("keys.access")}</div>
      <div className={groupedKeyFromMedium}>{t("keys.lastAction")}</div>
      <div className={groupedKeyFromWide}>{t("keys.from")}</div>
      <div className={groupedKeyFromMedium}>{t("keys.expires")}</div>
      <div>
        <span className="sr-only">{t("keys.menu")}</span>
      </div>
    </div>
  );
}

export function KeyTableHead() {
  return (
    <TableHeader>
      <TableRow className="hover:bg-transparent">
        <TableHead>{t("keys.key")}</TableHead>
        <TableHead className={cn(fromWide, "w-[14%]")}>{t("keys.owner")}</TableHead>
        <TableHead className={cn(fromMedium, "w-[27%] @4xl:w-[17%]")}>{t("keys.access")}</TableHead>
        <TableHead className={cn(fromMedium, "w-[32%] @4xl:w-[24%]")}>
          {t("keys.lastAction")}
        </TableHead>
        <TableHead className={cn(fromWide, "w-[14%]")}>{t("keys.from")}</TableHead>
        <TableHead className={cn(fromMedium, "w-28")}>{t("keys.expires")}</TableHead>
        <TableHead className="w-9">
          <span className="sr-only">{t("keys.menu")}</span>
        </TableHead>
      </TableRow>
    </TableHeader>
  );
}

export function CallTableHead() {
  return (
    <TableHeader>
      <TableRow className="hover:bg-transparent">
        <TableHead className={cn(fromMedium, "w-34")}>{t("keys.time")}</TableHead>
        <TableHead className={onlyColumn}>{t("keys.action")}</TableHead>
        <TableHead className={cn(fromWide, "w-[26%]")}>{t("keys.about")}</TableHead>
        <TableHead className={cn(fromMedium, "w-[22%] @4xl:w-[18%]")}>{t("keys.result")}</TableHead>
        <TableHead className={cn(fromMedium, "w-[22%] @4xl:w-[17%]")}>{t("keys.from")}</TableHead>
      </TableRow>
    </TableHeader>
  );
}

/** Above the record of a key: what is known of it. */
export const keyFactsClass =
  "grid shrink-0 grid-cols-2 gap-x-6 gap-y-4 @2xl:grid-cols-3 @4xl:grid-cols-6";

export function KeyFact({
  label,
  detail,
  children,
}: {
  label: string;
  detail?: string;
  children: ReactNode;
}) {
  return (
    <div className="min-w-0">
      <dt className="text-muted-foreground text-xs">{label}</dt>
      <dd className="pt-1">
        {children}
        {detail && (
          <span className="block truncate text-muted-foreground text-xs" title={detail}>
            {detail}
          </span>
        )}
      </dd>
    </div>
  );
}
