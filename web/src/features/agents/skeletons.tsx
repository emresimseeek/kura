import { Line, range, Waiting } from "@/components/skeletons";
import { Skeleton } from "@/components/ui/skeleton";

/** Placeholder matching the team + side panel layout while agent data loads. */
export function AgentsScreenSkeleton() {
  return (
    <Waiting className="flex min-h-0 flex-1">
      <div className="flex min-w-0 flex-1 flex-col">
        <div className="grid gap-1 px-2.5 py-3">
          {range(4).map((row) => (
            <div key={row} className="flex h-[58px] items-center gap-3 px-3">
              <Skeleton className="size-9 rounded-[9px]" />
              <div className="grid flex-1 gap-1.5">
                <Line width={row % 2 === 0 ? "45%" : "36%"} />
                <Line width="68%" />
              </div>
            </div>
          ))}
        </div>
      </div>
      <div className="flex w-[clamp(380px,38%,60%)] shrink-0 flex-col border-l max-md:hidden">
        <div className="flex h-[52px] items-center justify-between border-b px-(--gutter)">
          <Line width={120} />
          <div className="flex gap-1.5">
            {range(4).map((tab) => (
              <Skeleton key={tab} className="h-[30px] w-12 rounded-lg" />
            ))}
          </div>
        </div>
        <div className="flex w-full flex-1 flex-col justify-end gap-5 px-(--gutter) py-5">
          <Skeleton className="ml-auto h-10 w-48 rounded-[14px]" />
          <div className="grid gap-2">
            <Line width="92%" />
            <Line width="68%" />
          </div>
        </div>
        <div className="px-(--gutter) pt-3 pb-(--gutter)">
          <Skeleton className="h-[104px] w-full rounded-[16px]" />
        </div>
      </div>
    </Waiting>
  );
}
