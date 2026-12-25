import { Line, range, Waiting } from "@/components/skeletons";
import { Skeleton } from "@/components/ui/skeleton";

/** Placeholder matching the team list + talk layout while agent data loads. */
export function AgentsScreenSkeleton() {
  return (
    <Waiting className="flex min-h-0 flex-1">
      <div className="flex w-[272px] shrink-0 flex-col border-r max-md:w-full">
        <div className="flex h-[52px] items-center px-6">
          <Line width={72} />
        </div>
        <div className="grid gap-1 px-2.5 pt-1.5">
          {range(5).map((row) => (
            <div key={row} className="flex h-14 items-center gap-2.5 px-2.5">
              <Skeleton className="size-8 rounded-[10px]" />
              <div className="grid flex-1 gap-1.5">
                <Line width={row % 2 === 0 ? "55%" : "42%"} />
                <Line width="75%" />
              </div>
              <Skeleton className="size-[7px] rounded-full" />
            </div>
          ))}
        </div>
      </div>
      <div className="flex min-w-0 flex-1 flex-col max-md:hidden">
        <div className="flex h-[52px] items-center justify-between border-b px-6">
          <Line width={140} />
          <div className="flex gap-2">
            {range(4).map((tab) => (
              <Skeleton key={tab} className="h-8 w-14 rounded-lg" />
            ))}
          </div>
        </div>
        <div className="mx-auto flex w-full max-w-[640px] flex-1 flex-col gap-5 px-6 pt-6">
          <Skeleton className="ml-auto h-10 w-64 rounded-[14px]" />
          <div className="grid gap-2">
            <Line width="92%" />
            <Line width="68%" />
          </div>
          <Skeleton className="h-24 w-full rounded-[14px]" />
        </div>
      </div>
    </Waiting>
  );
}
