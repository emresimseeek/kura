import { TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";

/* What of the list of releases also stands while it loads. */

export const fromSmall = "@max-xl:hidden";
export const fromMedium = "@max-2xl:hidden";
export const releaseTableClass =
  "table-fixed [&_:is(th,td):first-child]:pl-(--gutter) [&_:is(th,td):last-child]:pr-(--gutter)";
export const releaseRowClass = "[&_td]:py-1";

export function ReleasesAbout() {
  return <p className="px-(--gutter) py-3 text-muted-foreground">{t("planning.release.about")}</p>;
}

export function ReleaseTableHead({ writable }: { writable: boolean }) {
  return (
    <TableHeader className="z-10 [&_th]:h-9 [&_th]:border-t [&_th]:bg-muted [&_th]:font-normal [&_th]:text-muted-foreground">
      <TableRow className="hover:bg-transparent">
        <TableHead>{t("planning.name")}</TableHead>
        <TableHead className={cn("w-32", fromSmall)}>{t("planning.release.state")}</TableHead>
        <TableHead className={cn("w-32 text-right", fromSmall)}>
          {t("planning.release.date")}
        </TableHead>
        <TableHead className={cn("w-32 pl-6", fromMedium)}>
          {t("planning.release.progress")}
        </TableHead>
        <TableHead className={cn("w-44 text-right", fromSmall)}>
          {t("planning.release.issues")}
        </TableHead>
        {writable && (
          <TableHead className="w-16">
            <span className="sr-only">{t("common.actions")}</span>
          </TableHead>
        )}
      </TableRow>
    </TableHeader>
  );
}
