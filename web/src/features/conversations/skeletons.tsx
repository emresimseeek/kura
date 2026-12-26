import { Line, Loading } from "@/components/skeletons";
import { Skeleton } from "@/components/ui/skeleton";

export function ConversationsScreenSkeleton() {
  return (
    <Loading className="flex min-h-0 flex-1">
      <div className="flex w-full shrink-0 flex-col border-r lg:w-[23.5rem] xl:w-[25rem]">
        <div className="flex h-11 items-center gap-1 border-b px-3">
          <Skeleton className="h-8 w-28 rounded-full" />
          <Skeleton className="h-8 w-32 rounded-full" />
          <Skeleton className="h-8 w-16 rounded-full" />
        </div>
        <div className="grid gap-1 px-2 py-2">
          {[0, 1, 2, 3].map((row) => (
            <div key={row} className="flex items-start gap-3 rounded-lg px-3 py-2.5">
              <Skeleton className="mt-0.5 size-6 shrink-0 rounded-full" />
              <div className="grid min-w-0 flex-1 gap-2">
                <Line width={row % 2 === 0 ? "82%" : "68%"} />
                <Line width="46%" />
              </div>
            </div>
          ))}
        </div>
      </div>
      <div className="hidden min-w-0 flex-1 flex-col lg:flex">
        <div className="flex h-11 items-center border-b px-(--gutter)">
          <Line width={220} />
        </div>
        <div className="mx-auto grid w-full max-w-[44rem] gap-4 px-(--gutter) py-8">
          <div className="flex items-center gap-2.5">
            <Skeleton className="size-6 rounded-full" />
            <Line width={180} />
          </div>
          <Line width="75%" />
          <Line width="55%" />
        </div>
      </div>
    </Loading>
  );
}
