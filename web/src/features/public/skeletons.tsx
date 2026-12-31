import { Logo } from "@/components/logo";
import { Line, Loading, range, Waiting, widthOf } from "@/components/skeletons";
import { Skeleton } from "@/components/ui/skeleton";
import { PublicPage } from "@/features/planning/skeletons";

export const visitorHeaderClass = "flex h-11 shrink-0 items-center gap-3 border-b px-(--gutter)";

export function VisitorTextSkeleton() {
  return (
    <Loading className="grid gap-3 p-(--gutter)">
      {range(8).map((row) => (
        <Line key={row} width={widthOf(row)} />
      ))}
    </Loading>
  );
}

/** The wiki and the release notes look alike until their name is there. */
export function VisitorScreenSkeleton() {
  return (
    <PublicPage>
      <header className={visitorHeaderClass}>
        <Logo className="h-5" />
        <Waiting>
          <Skeleton className="h-4 w-40 max-w-full" />
        </Waiting>
      </header>
      <VisitorTextSkeleton />
    </PublicPage>
  );
}
