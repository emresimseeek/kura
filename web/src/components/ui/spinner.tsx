import { cn } from "cn";
import { t } from "@/i18n";

/** Decorative spinning arc with a still three-dot form when motion is reduced. */
function SpinnerIcon({ className, ...props }: React.ComponentProps<"svg">) {
  return (
    <svg
      data-slot="spinner"
      viewBox="0 0 24 24"
      fill="none"
      aria-hidden="true"
      className={cn("size-4 shrink-0 motion-safe:animate-spin", className)}
      {...props}
    >
      <path
        data-spinner="arc"
        d="M21 12a9 9 0 1 1-6.219-8.56"
        stroke="currentColor"
        strokeWidth="2"
        strokeLinecap="round"
      />
      <g data-spinner="still" fill="currentColor">
        <circle cx="6" cy="12" r="2" opacity="0.4" />
        <circle cx="12" cy="12" r="2" opacity="0.7" />
        <circle cx="18" cy="12" r="2" />
      </g>
    </svg>
  );
}

function Spinner({ className, ...props }: React.ComponentProps<"svg">) {
  return (
    <SpinnerIcon
      role="status"
      aria-hidden={undefined}
      aria-label={t("common.loading")}
      className={className}
      {...props}
    />
  );
}

export { Spinner, SpinnerIcon };
