import { ChevronLeft, ChevronRight } from "lucide-react";
import { ScrollArea, Toolbar } from "@/components/layout";
import { Line, Loading, TextSkeleton, Waiting } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { TopBar } from "@/features/shell/top-bar";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { boxColumn } from "./measures";

/** Compare BoxIssue. */
export function BoxIssueSkeleton() {
  return (
    <>
      <ScrollArea tabIndex={-1}>
        <Loading className={cn(boxColumn, "grid grid-cols-1 gap-4 py-(--gutter)")}>
          <div className="grid gap-1">
            <div className="flex h-7 items-center">
              <Skeleton className="h-5 w-3/5" />
            </div>
            <Line width={240} />
          </div>
          <TextSkeleton lines={6} />
        </Loading>
      </ScrollArea>
      <div className="shrink-0 border-t">
        <div inert aria-hidden="true" className={cn(boxColumn, "flex justify-end gap-2 py-2")}>
          <Button variant="outline">{t("git.box.decline")}</Button>
          <Button variant="outline">{t("git.box.duplicate")}</Button>
          <Button>{t("git.box.accept")}</Button>
        </div>
      </div>
    </>
  );
}

/** Compare Pager. */
export function PagerSkeleton() {
  return (
    <div inert aria-hidden="true" className="flex items-center gap-1">
      <Waiting className="mr-2 @max-xl:hidden">
        <Line width={40} />
      </Waiting>
      <Button variant="ghost" size="icon">
        <ChevronLeft aria-hidden="true" />
      </Button>
      <Button variant="ghost" size="icon">
        <ChevronRight aria-hidden="true" />
      </Button>
    </div>
  );
}

export function FromGitHubScreenSkeleton() {
  return (
    <>
      <TopBar title={t("git.box.title")} />
      <Toolbar end={<PagerSkeleton />}>
        <ToggleGroup type="single" variant="outline" spacing={0} value="waiting">
          <ToggleGroupItem value="waiting">{t("git.box.waiting")}</ToggleGroupItem>
          <ToggleGroupItem value="declined">{t("git.box.declined")}</ToggleGroupItem>
        </ToggleGroup>
      </Toolbar>
      <BoxIssueSkeleton />
    </>
  );
}
