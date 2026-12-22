import { cn } from "cn";

function Skeleton({ className, ...props }: React.ComponentProps<"div">) {
  return (
    <div
      data-slot="skeleton"
      className={cn(
        "animate-pulse rounded-md motion-reduce:animate-none bg-muted [animation-delay:var(--pulse,0s)]",
        className,
      )}
      {...props}
    />
  );
}

export { Skeleton };
